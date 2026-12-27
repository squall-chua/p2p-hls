package media

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/peer"
)

const (
	maxJobs         = 2                // simultaneous HLS renditions; more are queued
	maxThumbs       = 2                // simultaneous on-demand poster renders
	retryFailedJob  = 30 * time.Second // don't hammer a source ffmpeg can't handle
	thumbTimeout    = 30 * time.Second
	evictInterval   = 10 * time.Minute
	evictIdleGrace  = 30 * time.Minute // never evict what someone may still be watching
	completeMarker  = ".complete"      // written once a rendition finished successfully
	renditionFormat = "1"              // marker contents; bump when FFmpegArgs output changes
)

var (
	producedName = regexp.MustCompile(`^(index\.m3u8|seg\d+\.ts|sub_\d+\.vtt)$`)
	subPlaylist  = regexp.MustCompile(`^sub_(\d+)\.m3u8$`)
)

// Engine produces and serves HLS renditions, one cache dir per Content ID.
type Engine struct {
	store    *library.Store
	runner   Runner
	cacheDir string

	ctx    context.Context // cancelled by Close; kills running ffmpeg processes
	cancel context.CancelFunc
	wg     sync.WaitGroup
	slots  chan struct{}
	thumbs chan struct{}

	mu   sync.Mutex
	jobs map[string]*job
}

type job struct {
	dir      string
	title    library.Title
	complete bool // no longer running, successfully or not
	err      error
	ended    time.Time
	hashes   *SegmentHashes
}

// NewEngine constructs an Engine writing renditions under cacheDir.
func NewEngine(store *library.Store, runner Runner, cacheDir string) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{
		store: store, runner: runner, cacheDir: cacheDir,
		ctx: ctx, cancel: cancel,
		slots:  make(chan struct{}, maxJobs),
		thumbs: make(chan struct{}, maxThumbs),
		jobs:   map[string]*job{},
	}
}

// Close stops running jobs and waits for them to exit.
func (e *Engine) Close() {
	e.mu.Lock() // no new job can start once we hold the lock and cancel
	e.cancel()
	e.mu.Unlock()
	e.wg.Wait()
}

// lookup returns the Title if it is still shared and its source still exists, so
// deleting or unsharing a file also stops its cached rendition being served.
func (e *Engine) lookup(contentID string) (library.Title, error) {
	title, ok, err := e.store.Get(contentID)
	if err != nil {
		return library.Title{}, err
	}
	if !ok {
		return library.Title{}, peer.ErrNotFound
	}
	if _, err := os.Stat(title.Path); errors.Is(err, fs.ErrNotExist) {
		return library.Title{}, peer.ErrNotFound
	}
	return title, nil
}

// File returns the bytes of a named file (playlist or segment) for a Content ID,
// starting the ffmpeg job on first request. `complete` is meaningful for playlists.
// The job outlives the request that started it.
func (e *Engine) File(_ context.Context, contentID, name string) ([]byte, bool, error) {
	title, err := e.lookup(contentID)
	if err != nil {
		return nil, false, err
	}
	j, err := e.ensureJob(title)
	if err != nil {
		return nil, false, err
	}

	// Statically-generated playlists.
	if name == "playlist.m3u8" {
		return []byte(MasterPlaylist(title)), true, nil
	}
	if m := subPlaylist.FindStringSubmatch(name); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n >= len(TextSubtitleTracks(title.Subtitles)) {
			return nil, true, peer.ErrNotFound
		}
		return []byte(SubtitlePlaylist(n, title.DurationMS)), true, nil
	}
	if !producedName.MatchString(name) { // also rules out path traversal
		return nil, true, peer.ErrNotFound
	}

	data, rerr := os.ReadFile(filepath.Join(j.dir, name))
	if rerr == nil {
		if name == "index.m3u8" {
			data = InjectHashes(data, j.hashes)
		}
		complete, _ := e.status(j)
		return data, complete, nil
	}
	if errors.Is(rerr, fs.ErrNotExist) {
		complete, jerr := e.status(j)
		switch {
		case !complete: // not produced yet: signal "retry"
			return nil, false, peer.ErrUnavailable
		case jerr != nil:
			return nil, true, jerr
		default:
			return nil, true, peer.ErrNotFound
		}
	}
	return nil, false, rerr
}

// ensureJob returns the job for title, starting it on first request. The mutex is
// held across dir creation so two concurrent requests can't launch two ffmpeg jobs.
func (e *Engine) ensureJob(title library.Title) (*job, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if j, ok := e.jobs[title.ContentID]; ok {
		if j.err == nil || time.Since(j.ended) < retryFailedJob {
			return j, nil
		}
	}
	if e.ctx.Err() != nil {
		return nil, peer.ErrUnavailable
	}
	dir := filepath.Join(e.cacheDir, title.ContentID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	j := &job{dir: dir, title: title, hashes: NewSegmentHashes(dir)}
	if marker, err := os.ReadFile(filepath.Join(dir, completeMarker)); err == nil && string(marker) == renditionFormat {
		j.complete = true // finished in an earlier run
		e.jobs[title.ContentID] = j
		return j, nil
	}
	// Leftovers of an interrupted run would be served, and hashed, while ffmpeg
	// overwrites them.
	if err := clearRendition(dir); err != nil {
		return nil, err
	}
	e.jobs[title.ContentID] = j
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		err := e.runJob(j)
		if err != nil && e.ctx.Err() == nil {
			slog.Error("transcode failed", "title", title.DisplayTitle, "path", title.Path, "err", err)
			err = errors.New("transcode failed; see the host's log") // peers don't need local paths
		}
		e.mu.Lock()
		j.complete, j.err, j.ended = true, err, time.Now()
		e.mu.Unlock()
	}()
	return j, nil
}

func (e *Engine) runJob(j *job) error {
	select {
	case e.slots <- struct{}{}:
		defer func() { <-e.slots }()
	case <-e.ctx.Done():
		return e.ctx.Err()
	}

	// Subtitles are best-effort and extracted alongside the video: reading them
	// means scanning the whole source, which must not delay the first segment.
	var subs sync.WaitGroup
	subs.Add(1)
	go func() {
		defer subs.Done()
		for i, sub := range TextSubtitleTracks(j.title.Subtitles) {
			out := filepath.Join(j.dir, fmt.Sprintf("sub_%d.vtt", i))
			if err := extractVTT(e.ctx, e.runner, j.title, sub, out); err != nil && e.ctx.Err() == nil {
				slog.Warn("subtitle extraction failed", "path", j.title.Path, "track", sub.ID, "err", err)
			}
		}
	}()
	defer subs.Wait()

	args, err := FFmpegArgs(j.title, j.dir, filepath.Join(j.dir, "index.m3u8"))
	if err != nil {
		return err
	}
	if err := e.runner.Run(e.ctx, args); err != nil {
		return err
	}
	subs.Wait()
	if e.ctx.Err() != nil {
		return e.ctx.Err()
	}
	return os.WriteFile(filepath.Join(j.dir, completeMarker), []byte(renditionFormat), 0o600)
}

func (e *Engine) status(j *job) (complete bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return j.complete, j.err
}

// RunEviction enforces the cache limits periodically until Close.
func (e *Engine) RunEviction(budgetBytes int64, ttl time.Duration) {
	t := time.NewTicker(evictInterval)
	defer t.Stop()
	for {
		if err := e.Evict(budgetBytes, ttl); err != nil {
			slog.Warn("cache eviction failed", "err", err)
		}
		select {
		case <-e.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Evict applies the cache limits once, sparing renditions that are being
// produced or were watched recently.
func (e *Engine) Evict(budgetBytes int64, ttl time.Duration) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	keep := func(contentID string, accessed time.Time) bool {
		j, ok := e.jobs[contentID]
		return ok && !j.complete || time.Since(accessed) < evictIdleGrace
	}
	err := EvictCache(e.cacheDir, budgetBytes, ttl, keep)
	for id, j := range e.jobs {
		// Forget finished jobs whose files are gone, so the next request rebuilds them.
		if j.complete && j.err == nil {
			if _, serr := os.Stat(filepath.Join(j.dir, completeMarker)); errors.Is(serr, fs.ErrNotExist) {
				delete(e.jobs, id)
			}
		}
	}
	return err
}

// Thumbnail returns the poster JPEG bytes for contentID, generating it from the
// source file on first request and caching it under {cacheDir}/{contentID}/thumb.jpg.
func (e *Engine) Thumbnail(ctx context.Context, contentID string) ([]byte, error) {
	title, err := e.lookup(contentID)
	if err != nil {
		return nil, err
	}
	out := library.ThumbPath(e.cacheDir, contentID)
	if data, err := os.ReadFile(out); err == nil {
		return data, nil
	}
	if title.Height == 0 {
		return nil, peer.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, thumbTimeout)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()
	select {
	case e.thumbs <- struct{}{}:
		defer func() { <-e.thumbs }()
	case <-ctx.Done():
		return nil, peer.ErrBusy
	}
	if data, err := os.ReadFile(out); err == nil { // rendered while we waited
		return data, nil
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return nil, err
	}
	// Render aside and rename, so nobody reads a half-written image.
	tmp, err := os.CreateTemp(filepath.Dir(out), "thumb-*.jpg")
	if err != nil {
		return nil, err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if err := e.runner.Run(ctx, library.ThumbnailArgs(title.Path, tmp.Name(), title.DurationMS)); err != nil {
		slog.Warn("thumbnail failed", "path", title.Path, "err", err)
		return nil, peer.ErrNotFound
	}
	if err := os.Rename(tmp.Name(), out); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}
