package media_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/media"
	"github.com/squall-chua/p2p-hls/internal/peer"
	"github.com/stretchr/testify/require"
)

type runnerFunc func(ctx context.Context, args []string) error

func (f runnerFunc) Run(ctx context.Context, args []string) error { return f(ctx, args) }

func storeWith(t *testing.T, ids ...string) *library.Store {
	t.Helper()
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	for _, id := range ids {
		src := filepath.Join(t.TempDir(), id+".mp4")
		require.NoError(t, os.WriteFile(src, []byte("x"), 0o600))
		require.NoError(t, store.Upsert(library.Title{ContentID: id, Path: src, VideoCodec: "h264", AudioCodecs: []string{"aac"}, Height: 720, Width: 1280}))
	}
	return store
}

func waitIndex(t *testing.T, e *media.Engine, id string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, complete, err := e.File(context.Background(), id, "index.m3u8")
		return err == nil && complete
	}, 3*time.Second, 5*time.Millisecond)
}

func TestFinishedRenditionSurvivesRestartInterruptedOneDoesNot(t *testing.T) {
	store, cache := storeWith(t, "cid"), t.TempDir()
	var runs atomic.Int32
	run := runnerFunc(func(ctx context.Context, args []string) error {
		runs.Add(1)
		return (&fakeRunner{}).Run(ctx, args)
	})
	e := media.NewEngine(store, run, cache)
	waitIndex(t, e, "cid")
	e.Close()
	e = media.NewEngine(store, run, cache)
	waitIndex(t, e, "cid")
	e.Close()
	require.Equal(t, int32(1), runs.Load(), "restart reuses the finished rendition")

	// An interrupted run leaves segments but no marker; they must not be served.
	require.NoError(t, os.Remove(filepath.Join(cache, "cid", ".complete")))
	release := make(chan struct{})
	e = media.NewEngine(store, runnerFunc(func(context.Context, []string) error { <-release; return nil }), cache)
	_, _, err := e.File(context.Background(), "cid", "seg00000.ts")
	require.ErrorIs(t, err, peer.ErrUnavailable)
	close(release)
	e.Close()
}

func TestFailedJobReportsErrorAndIsNotMarkedFinished(t *testing.T) {
	store, cache := storeWith(t, "cid"), t.TempDir()
	e := media.NewEngine(store, runnerFunc(func(context.Context, []string) error { return errors.New("boom /secret/path") }), cache)
	defer e.Close()
	require.Eventually(t, func() bool {
		_, _, err := e.File(context.Background(), "cid", "index.m3u8")
		return err != nil && strings.Contains(err.Error(), "transcode failed") && !strings.Contains(err.Error(), "secret")
	}, 3*time.Second, 5*time.Millisecond)
	require.NoFileExists(t, filepath.Join(cache, "cid", ".complete"))
}

func TestJobsAreCappedAndCloseCancelsThem(t *testing.T) {
	ids := []string{"a", "b", "c", "d"}
	store := storeWith(t, ids...)
	var running atomic.Int32
	e := media.NewEngine(store, runnerFunc(func(ctx context.Context, _ []string) error {
		running.Add(1)
		defer running.Add(-1)
		<-ctx.Done()
		return ctx.Err()
	}), t.TempDir())
	for _, id := range ids {
		_, _, err := e.File(context.Background(), id, "index.m3u8")
		require.ErrorIs(t, err, peer.ErrUnavailable)
	}
	require.Eventually(t, func() bool { return running.Load() == 2 }, time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, int32(2), running.Load())
	e.Close()
	require.Zero(t, running.Load())
}

func TestDeletedOrUnsharedTitleStopsBeingServed(t *testing.T) {
	store := storeWith(t, "gone", "unshared")
	e := media.NewEngine(store, &fakeRunner{}, t.TempDir())
	defer e.Close()
	waitIndex(t, e, "gone")
	waitIndex(t, e, "unshared")
	title, _, _ := store.Get("gone")
	require.NoError(t, os.Remove(title.Path))
	require.NoError(t, store.Delete("unshared"))
	for _, id := range []string{"gone", "unshared"} {
		_, _, err := e.File(context.Background(), id, "seg00000.ts")
		require.ErrorIs(t, err, peer.ErrNotFound, id)
	}
}

func TestEvictSparesRecentAndRebuildsEvicted(t *testing.T) {
	store, cache := storeWith(t, "old", "recent"), t.TempDir()
	e := media.NewEngine(store, &fakeRunner{}, cache)
	defer e.Close()
	waitIndex(t, e, "old")
	waitIndex(t, e, "recent")
	thumb := library.ThumbPath(cache, "old")
	require.NoError(t, os.WriteFile(thumb, []byte("JPEG"), 0o600))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(cache, "old"), past, past))

	require.NoError(t, e.Evict(1, 6*time.Hour))
	require.NoFileExists(t, filepath.Join(cache, "old", "seg00000.ts"))
	require.FileExists(t, thumb, "posters are kept")
	require.FileExists(t, filepath.Join(cache, "recent", "seg00000.ts"), "being watched")
	waitIndex(t, e, "old")
}

// Real ffmpeg: a 10-bit HEVC source with two same-language subtitle tracks.
func TestRealFFmpegTenBitSourceWithSubtitles(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	ctx := t.Context()
	dir := t.TempDir()
	srt := filepath.Join(dir, "s.srt")
	require.NoError(t, os.WriteFile(srt, []byte("1\n00:00:00,500 --> 00:00:01,500\nhello subtitle\n"), 0o600))
	src := filepath.Join(dir, "movie.mkv")
	require.NoError(t, media.ExecRunner{}.Run(ctx, []string{"-y",
		"-f", "lavfi", "-i", "testsrc=duration=3:size=320x240:rate=10", "-f", "lavfi", "-i", "sine=duration=3",
		"-i", srt, "-i", srt, "-map", "0", "-map", "1", "-map", "2", "-map", "3",
		"-c:v", "libx265", "-pix_fmt", "yuv420p10le", "-c:a", "ac3", "-c:s", "srt",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:1", "language=eng", src}))

	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	defer store.Close()
	require.NoError(t, library.NewScanner(store, library.FFProbe{}, []string{dir}).ScanOnce(ctx))
	all, err := store.All()
	require.NoError(t, err)
	require.Len(t, all, 1)
	require.Equal(t, "hevc", all[0].VideoCodec)

	cache := t.TempDir()
	e := media.NewEngine(store, media.ExecRunner{}, cache)
	defer e.Close()
	id := all[0].ContentID
	require.Eventually(t, func() bool {
		data, complete, err := e.File(ctx, id, "index.m3u8")
		return err == nil && complete && strings.Contains(string(data), "#EXT-X-ENDLIST")
	}, 30*time.Second, 50*time.Millisecond)
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,pix_fmt", "-of", "csv=p=0", filepath.Join(cache, id, "seg00000.ts")).Output()
	require.NoError(t, err)
	require.Contains(t, string(out), "h264,yuv420p\n")
	// The picture starts at 0 in the source; where that is in the Segments is what the
	// subtitles have to say they count from (in 1/90000 s), or they show early or late.
	out, err = exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=start_pts", "-of", "csv=p=0", filepath.Join(cache, id, "seg00000.ts")).Output()
	require.NoError(t, err)
	first, _, _ := strings.Cut(string(out), "\n")
	start, err := strconv.Atoi(first)
	require.NoError(t, err)
	for _, name := range []string{"sub_0.vtt", "sub_1.vtt"} {
		vtt, _, err := e.File(ctx, id, name)
		require.NoError(t, err)
		require.Contains(t, string(vtt), "hello subtitle")
		var from int
		_, err = fmt.Sscanf(string(vtt), "WEBVTT\nX-TIMESTAMP-MAP=MPEGTS:%d,LOCAL:00:00:00.000\n\n", &from)
		require.NoError(t, err)
		require.InDelta(t, start, from, 90*20, "within 20ms")
	}
	thumb, err := e.Thumbnail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "\xff\xd8", string(thumb[:2]), "JPEG magic")
}
