package library

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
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

// Scanner indexes Shared folders into a Store.
type Scanner struct {
	store    *Store
	prober   Prober
	roots    []string
	cacheDir string
	thumber  Thumbnailer
	onChange func()

	mu     sync.Mutex            // one scan at a time
	hashed map[string]hashedFile // path -> last hash, so duplicate files aren't re-read every scan
}

type hashedFile struct {
	size, modUnix int64
	contentID     string
}

// NewScanner constructs a Scanner over the given roots.
func NewScanner(store *Store, prober Prober, roots []string) *Scanner {
	return &Scanner{store: store, prober: prober, roots: roots, hashed: map[string]hashedFile{}}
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
	if err := sc.thumber.Thumbnail(ctx, path, out, durationMS); err != nil {
		slog.Warn("thumbnail failed", "path", path, "err", err)
	}
}

// ScanOnce drops Titles that are gone, then walks every root and indexes new or
// changed eligible files.
func (sc *Scanner) ScanOnce(ctx context.Context) error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if err := sc.Prune(); err != nil {
		return err
	}
	for _, root := range sc.roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				slog.Warn("can't scan", "path", path, "err", err)
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !eligibleExts[strings.ToLower(filepath.Ext(path))] {
				return nil
			}
			sc.indexFile(ctx, path, d)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (sc *Scanner) indexFile(ctx context.Context, path string, d fs.DirEntry) {
	info, err := d.Info()
	if err != nil {
		return
	}
	// mtime cache: skip re-indexing if an existing entry matches path+size+mtime,
	// but still backfill a missing thumbnail for libraries indexed before this feature.
	if existing, ok, _ := sc.store.GetByPath(path); ok &&
		existing.Size == info.Size() && existing.ModUnix == info.ModTime().Unix() {
		sc.ensureThumb(ctx, existing.ContentID, path, existing.DurationMS, existing.Height)
		return
	}
	size, mod := info.Size(), info.ModTime().Unix()
	seen, ok := sc.hashed[path]
	if !ok || seen.size != size || seen.modUnix != mod {
		contentID, err := HashFile(ctx, path)
		if err != nil {
			slog.Warn("hash failed", "path", path, "err", err)
			return
		}
		seen = hashedFile{size, mod, contentID}
		sc.hashed[path] = seen
	}
	contentID := seen.contentID
	// Identical files share one Title. Keep the path it already has while that
	// file exists, or every scan would flip it between the copies.
	if t, ok, _ := sc.store.Get(contentID); ok && t.Path != path && sc.rootOf(t.Path) != "" {
		if _, err := os.Stat(t.Path); err == nil {
			return
		}
	}
	probe, err := sc.prober.Probe(ctx, path)
	if err != nil {
		slog.Warn("probe failed", "path", path, "err", err)
		return
	}
	title, err := BuildTitle(path, probe, contentID, FileInfo{Size: info.Size(), ModUnix: info.ModTime().Unix()})
	if err != nil {
		return
	}
	if err := sc.store.Upsert(title); err != nil {
		slog.Warn("index upsert failed", "path", path, "err", err)
		return
	}
	sc.changed()
	sc.ensureThumb(ctx, title.ContentID, path, title.DurationMS, title.Height)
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
