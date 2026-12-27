package library_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/stretchr/testify/require"
)

// gate is a prober that reports each file and waits to be let through.
type gate struct {
	at      chan string
	proceed chan error
}

func (g gate) Probe(ctx context.Context, path string) (library.Probe, error) {
	g.at <- filepath.Base(path)
	if err := <-g.proceed; err != nil {
		return library.Probe{}, err
	}
	return fakeProber{}.Probe(ctx, path)
}

func TestFilesAreListedAtOnceAndAskedForOnesGoFirst(t *testing.T) {
	root := t.TempDir()
	for i, name := range []string{"oldest.mkv", "old.mkv", "new.mkv", "newest.mkv"} {
		p := write(t, filepath.Join(root, name), name)
		at := time.Unix(int64(1e9+i), 0)
		require.NoError(t, os.Chtimes(p, at, at))
	}
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	defer store.Close()
	g := gate{make(chan string), make(chan error)}
	sc := library.NewScanner(store, g, []string{root})
	scanned := make(chan error, 1)
	go func() { scanned <- sc.ScanOnce(t.Context()) }()

	require.Equal(t, "newest.mkv", <-g.at)
	require.Len(t, sc.Pending(), 4, "all are listed before the first is done")
	require.Equal(t, "newest", sc.Pending()[0].DisplayTitle)

	type answer struct {
		id  string
		err error
	}
	ask := func(name string) chan answer {
		ch := make(chan answer, 1)
		go func() {
			id, err := sc.Prepare(t.Context(), filepath.Join(root, name))
			ch <- answer{id, err}
		}()
		return ch
	}
	oldest := ask("oldest.mkv")
	require.Eventually(t, func() bool { return sc.Pending()[1].DisplayTitle == "oldest" }, time.Second, time.Millisecond)
	g.proceed <- nil
	require.Equal(t, "oldest.mkv", <-g.at, "the one asked for is next")
	require.Len(t, sc.Pending(), 3)
	g.proceed <- nil
	got := <-oldest
	require.NoError(t, got.err)
	title, ok, err := store.Get(got.id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "oldest", title.DisplayTitle)

	require.Equal(t, "new.mkv", <-g.at)
	broken := ask("new.mkv")
	require.Eventually(t, func() bool { return len(sc.Pending()) == 2 }, time.Second, time.Millisecond)
	g.proceed <- errors.New("not a video")
	require.ErrorContains(t, (<-broken).err, "couldn't be read")
	require.Equal(t, "old.mkv", <-g.at)
	g.proceed <- nil
	require.NoError(t, <-scanned)
	require.Empty(t, sc.Pending())
	_, err = sc.Prepare(t.Context(), "/etc/passwd")
	require.Error(t, err)
}

func TestFilesAreReadOnlyOnce(t *testing.T) {
	root := t.TempDir()
	a := write(t, filepath.Join(root, "a.mkv"), "same")
	b := write(t, filepath.Join(root, "b.mkv"), "same")
	at := time.Unix(1e9, 0)
	db := filepath.Join(t.TempDir(), "i.db")
	scan := func(roots ...string) []string {
		store, err := library.OpenStore(db) // as after starting the app again
		require.NoError(t, err)
		defer store.Close()
		sc := library.NewScanner(store, fakeProber{}, roots)
		require.NoError(t, sc.ScanOnce(t.Context()))
		all, err := store.All()
		require.NoError(t, err)
		ids := []string{}
		for _, x := range all {
			ids = append(ids, x.ContentID)
		}
		return ids
	}
	require.NoError(t, os.Chtimes(a, at, at))
	require.NoError(t, os.Chtimes(b, at, at))
	first := scan(root)
	require.Len(t, first, 1)

	// Same size and time but other bytes: reading either again would show.
	for _, p := range []string{a, b} {
		require.NoError(t, os.WriteFile(p, []byte("diff"), 0o600))
		require.NoError(t, os.Chtimes(p, at, at))
	}
	require.Equal(t, first, scan(root), "nor the copy, after a restart")
	require.Empty(t, scan(t.TempDir()), "no longer shared")
	require.Equal(t, first, scan(root), "nor when it is shared again")

	require.NoError(t, os.Remove(b))
	later := at.Add(time.Minute)
	require.NoError(t, os.Chtimes(a, later, later))
	second := scan(root)
	require.NotEqual(t, first, second, "a new time means new content")
	require.NoError(t, os.WriteFile(a, []byte("longer"), 0o600))
	require.NoError(t, os.Chtimes(a, later, later))
	require.NotEqual(t, second, scan(root), "and so does a new size")
}

func TestCutShortScanLetsGoOfWaiters(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.mkv"), "a")
	b := write(t, filepath.Join(root, "b.mkv"), "b")
	require.NoError(t, os.Chtimes(b, time.Unix(1e9, 0), time.Unix(1e9, 0)))
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	defer store.Close()
	g := gate{make(chan string), make(chan error)}
	sc := library.NewScanner(store, g, []string{root})
	ctx, cancel := context.WithCancel(t.Context())
	scanned, asked := make(chan error, 1), make(chan error, 1)
	go func() { scanned <- sc.ScanOnce(ctx) }()
	<-g.at
	go func() { _, err := sc.Prepare(t.Context(), b); asked <- err }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	g.proceed <- nil
	require.ErrorIs(t, <-scanned, context.Canceled)
	select {
	case err := <-asked:
		require.Error(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("still waiting")
	}
}

// lateThumber fails the test if a video is still waiting when it makes a thumbnail.
type lateThumber struct {
	t  *testing.T
	sc *library.Scanner
	n  int
}

func (l *lateThumber) Thumbnail(_ context.Context, _, out string, _ int64) error {
	require.Empty(l.t, l.sc.Pending())
	l.n++
	return os.WriteFile(out, nil, 0o600)
}

func TestThumbnailsDontHoldVideosUp(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.mkv"), "a")
	write(t, filepath.Join(root, "b.mkv"), "b")
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	defer store.Close()
	l := &lateThumber{t: t, sc: library.NewScanner(store, fakeProber{}, []string{root})}
	require.NoError(t, l.sc.SetThumbnailer(t.TempDir(), l).ScanOnce(t.Context()))
	require.Equal(t, 2, l.n)
}
