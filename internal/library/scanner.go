package library

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// eligibleExts are the video container extensions the Scanner indexes.
var eligibleExts = map[string]bool{
	".mp4": true, ".mkv": true, ".mov": true, ".m4v": true, ".webm": true,
	".avi": true, ".ts": true, ".mpg": true, ".mpeg": true, ".wmv": true, ".flv": true,
}

// IsVideo reports whether the Scanner would index a file with this name.
func IsVideo(name string) bool { return eligibleExts[strings.ToLower(filepath.Ext(name))] }

// Scanner indexes Shared folders into a Store.
type Scanner struct {
	store    *Store
	prober   Prober
	roots    []string
	cacheDir string
	thumber  Thumbnailer
	onChange func()

	mu sync.Mutex // one scan at a time

	queueMu sync.Mutex
	queue   []*job // files still to be read; the first is being read now
}

// job is a file that has to be read before it can be watched.
type job struct {
	path          string
	size, modUnix int64
	done          chan struct{} // closed when it has been dealt with
}

// PendingFile is a video that was found but not yet read, so has no Content ID.
type PendingFile struct {
	Path         string
	DisplayTitle string
}

// NewScanner constructs a Scanner over the given roots.
func NewScanner(store *Store, prober Prober, roots []string) *Scanner {
	return &Scanner{store: store, prober: prober, roots: roots}
}

// SetThumbnailer enables poster generation into cacheDir. Without it, the
// Scanner indexes metadata only (no thumbnails).
func (sc *Scanner) SetThumbnailer(cacheDir string, thumber Thumbnailer) *Scanner {
	sc.cacheDir = cacheDir
	sc.thumber = thumber
	return sc
}

// OnChange registers fn to run after the index changes. Set it before scanning.
func (sc *Scanner) OnChange(fn func()) *Scanner {
	sc.onChange = fn
	return sc
}

func (sc *Scanner) changed() {
	if sc.onChange != nil {
		sc.onChange()
	}
}

// rootOf returns the Shared folder containing path, or "".
func (sc *Scanner) rootOf(path string) string {
	for _, root := range sc.roots {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			return root
		}
	}
	return ""
}

// Prune drops Titles that are no longer shared: outside every Shared folder, or
// deleted. It only stats files, so callers run it before serving anything. If a
// Shared folder itself is missing (an unplugged drive), its Titles are kept to
// avoid re-hashing them all later; missing sources are never served anyway.
func (sc *Scanner) Prune() error {
	titles, err := sc.store.All()
	if err != nil {
		return err
	}
	removed := false
	for _, t := range titles {
		if root := sc.rootOf(t.Path); root != "" {
			if _, err := os.Stat(t.Path); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if _, err := os.Stat(root); err != nil {
				continue
			}
		}
		if err := sc.store.Delete(t.ContentID); err != nil {
			return err
		}
		removed = true
	}
	if removed {
		sc.changed()
	}
	return nil
}

// ensureThumb generates {cacheDir}/{contentID}/thumb.jpg if missing. No-op when
// thumbnails are disabled or the title has no video stream. Failures are logged,
// never fatal — a missing thumbnail just falls back to the UI placeholder.
func (sc *Scanner) ensureThumb(ctx context.Context, contentID, path string, durationMS int64, height int) {
	if sc.thumber == nil || sc.cacheDir == "" || contentID == "" || height == 0 {
		return
	}
	out := ThumbPath(sc.cacheDir, contentID)
	if _, err := os.Stat(out); err == nil {
		return // already present
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		slog.Warn("thumbnail dir failed", "path", path, "err", err)
		return
	}
	// Aside first: the Title is in the Library already, so someone may be looking.
	tmp := filepath.Join(filepath.Dir(out), "new-thumb.jpg")
	err := sc.thumber.Thumbnail(ctx, path, tmp, durationMS)
	if err == nil {
		err = os.Rename(tmp, out)
	}
	if err != nil {
		os.Remove(tmp)
		if ctx.Err() == nil {
			slog.Warn("thumbnail failed", "path", path, "err", err)
		}
	}
}

// ScanOnce drops Titles that are gone, then finds and reads new or changed files.
// Finding them takes moments, but reading them for their Content IDs and details takes
// a few minutes for a large library on a hard disk. So all are listed as pending first,
// then read one at a time, newest first unless Prepare asks for another. Thumbnails
// come last: they take longest, and one that someone looks at is made on request.
func (sc *Scanner) ScanOnce(ctx context.Context) error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if err := sc.Prune(); err != nil {
		return err
	}
	var found []*job
	var titles []Title // to have a thumbnail
	for _, root := range sc.roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				slog.Warn("can't scan", "path", path, "err", err)
				return nil
			}
			if d.IsDir() || !IsVideo(path) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			j := &job{path: path, size: info.Size(), modUnix: info.ModTime().Unix(), done: make(chan struct{})}
			if t, ok := sc.indexed(j); ok {
				titles = append(titles, t)
			} else {
				found = append(found, j)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	slices.SortStableFunc(found, func(a, b *job) int { return cmp.Compare(b.modUnix, a.modUnix) })

	sc.setQueue(found)
	defer sc.setQueue(nil)
	for j := sc.next(); j != nil && ctx.Err() == nil; j = sc.next() {
		if t, ok := sc.indexFile(ctx, j); ok {
			titles = append(titles, t)
		}
		sc.finish(j)
	}
	for _, t := range titles {
		if ctx.Err() == nil {
			sc.ensureThumb(ctx, t.ContentID, t.Path, t.DurationMS, t.Height)
		}
	}
	return ctx.Err()
}

func (sc *Scanner) setQueue(jobs []*job) {
	sc.queueMu.Lock()
	for _, j := range sc.queue {
		close(j.done) // only if the scan was cut short
	}
	changed := len(sc.queue)+len(jobs) > 0
	sc.queue = jobs
	sc.queueMu.Unlock()
	if changed {
		sc.changed()
	}
}

func (sc *Scanner) next() *job {
	sc.queueMu.Lock()
	defer sc.queueMu.Unlock()
	if len(sc.queue) == 0 {
		return nil
	}
	return sc.queue[0]
}

func (sc *Scanner) finish(j *job) {
	sc.queueMu.Lock()
	sc.queue = sc.queue[1:]
	close(j.done)
	sc.queueMu.Unlock()
	sc.changed()
}

// Pending lists the videos that were found but can't be watched yet.
func (sc *Scanner) Pending() []PendingFile {
	sc.queueMu.Lock()
	defer sc.queueMu.Unlock()
	out := make([]PendingFile, 0, len(sc.queue))
	for _, j := range sc.queue {
		out = append(out, PendingFile{Path: j.path, DisplayTitle: displayTitleFromPath(j.path)})
	}
	return out
}

// Prepare makes a pending video the next to be read, waits for that, and returns its
// Content ID.
func (sc *Scanner) Prepare(ctx context.Context, path string) (string, error) {
	sc.queueMu.Lock()
	i := slices.IndexFunc(sc.queue, func(j *job) bool { return j.path == path })
	var j *job
	if i >= 0 {
		j = sc.queue[i]
		if i > 1 { // the first is already being read
			sc.queue = slices.Insert(slices.Delete(sc.queue, i, i+1), 1, j)
		}
	}
	sc.queueMu.Unlock()
	if j != nil {
		select {
		case <-j.done:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if t, ok, err := sc.store.GetByPath(path); err != nil {
		return "", err
	} else if ok {
		return t.ContentID, nil
	}
	if j != nil { // it may be a copy of a Title at another path
		if t, ok := sc.indexed(j); ok {
			return t.ContentID, nil
		}
	}
	return "", errors.New("this video couldn't be read; the file may be damaged")
}

// indexed returns the Title that j's file is, if it is in the index already.
// Identical files share one Title. It keeps the path it has while that file exists,
// or every scan would flip it between the copies.
func (sc *Scanner) indexed(j *job) (Title, bool) {
	if t, ok, _ := sc.store.GetByPath(j.path); ok && t.Size == j.size && t.ModUnix == j.modUnix {
		return t, true
	}
	if id := sc.store.hashOf(j.path, j.size, j.modUnix); id != "" {
		if t, ok, _ := sc.store.Get(id); ok && t.Path != j.path && sc.rootOf(t.Path) != "" {
			if _, err := os.Stat(t.Path); err == nil {
				return t, true
			}
		}
	}
	return Title{}, false
}

// indexFile adds j's file to the index and returns its Title, unless it can't be read
// or is a copy of another one.
func (sc *Scanner) indexFile(ctx context.Context, j *job) (Title, bool) {
	contentID := sc.store.hashOf(j.path, j.size, j.modUnix)
	var probe Probe
	var probeErr error
	if contentID != "" {
		if _, ok := sc.indexed(j); ok {
			return Title{}, false
		}
		probe, probeErr = sc.prober.Probe(ctx, j.path)
	} else {
		// Together, which is faster than one after the other even on a hard disk.
		var wg sync.WaitGroup
		wg.Go(func() { probe, probeErr = sc.prober.Probe(ctx, j.path) })
		var err error
		contentID, err = ContentID(j.path)
		wg.Wait()
		if err != nil {
			slog.Warn("can't read a video", "path", j.path, "err", err)
			return Title{}, false
		}
		if err := sc.store.saveHash(j.path, j.size, j.modUnix, contentID); err != nil {
			slog.Warn("can't remember a Content ID", "path", j.path, "err", err)
		}
		if _, ok := sc.indexed(j); ok {
			return Title{}, false
		}
	}
	if probeErr != nil {
		if ctx.Err() == nil {
			slog.Warn("probe failed", "path", j.path, "err", probeErr)
		}
		return Title{}, false
	}
	title, err := BuildTitle(j.path, probe, contentID, FileInfo{Size: j.size, ModUnix: j.modUnix})
	if err != nil {
		return Title{}, false
	}
	if err := sc.store.Upsert(title); err != nil {
		slog.Warn("index upsert failed", "path", j.path, "err", err)
		return Title{}, false
	}
	return title, true
}

// Watch scans once, then re-scans (debounced) whenever a root changes, until ctx
// is cancelled.
func (sc *Scanner) Watch(ctx context.Context) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()

	addTree := func(dir string) {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = w.Add(p)
			}
			return nil
		})
	}
	for _, root := range sc.roots {
		addTree(root)
	}

	// Scans run on their own goroutine so a long one never blocks draining events.
	// Changes made during a scan leave one more scan queued.
	trigger := make(chan struct{}, 1)
	request := func() {
		select {
		case trigger <- struct{}{}:
		default:
		}
	}
	request() // the watches are in place, so nothing is missed in between
	scans := make(chan struct{})
	go func() {
		defer close(scans)
		for {
			select {
			case <-ctx.Done():
				return
			case <-trigger:
				if err := sc.ScanOnce(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("library scan failed", "err", err)
				}
			}
		}
	}()
	defer func() { <-scans }()

	timer := time.AfterFunc(time.Hour, request)
	timer.Stop()
	defer timer.Stop()
	debounce := func() { timer.Reset(500 * time.Millisecond) }

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-w.Events:
			if !ok {
				return errors.New("file watcher closed")
			}
			// A newly-created subdirectory must itself become watched, or files
			// later added inside it would go unnoticed.
			if ev.Op&fsnotify.Create != 0 {
				if info, serr := os.Stat(ev.Name); serr == nil && info.IsDir() {
					addTree(ev.Name)
				}
			}
			debounce()
		case err, ok := <-w.Errors:
			if !ok {
				return errors.New("file watcher closed")
			}
			slog.Warn("watcher error", "err", err)
		}
	}
}
