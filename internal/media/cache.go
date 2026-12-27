package media

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/squall-chua/p2p-hls/internal/library"
)

type cacheEntry struct {
	path     string
	size     int64
	accessed time.Time
}

// EvictCache enforces an idle TTL then an LRU size budget over the content dirs
// directly under root. Each rendition is evicted whole; posters are tiny and
// needed for browsing, so they stay. Dirs for which keep reports true are spared
// but still count toward the budget.
func EvictCache(root string, budgetBytes int64, ttl time.Duration, keep func(contentID string, accessed time.Time) bool) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	var dirs []cacheEntry
	var total int64
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		dir := filepath.Join(root, e.Name())
		size := renditionSize(dir)
		if size == 0 {
			continue // poster only
		}
		spared := keep(e.Name(), info.ModTime())
		if !spared && time.Since(info.ModTime()) > ttl {
			errs = append(errs, clearRendition(dir))
			continue
		}
		total += size
		if !spared {
			dirs = append(dirs, cacheEntry{path: dir, size: size, accessed: info.ModTime()})
		}
	}

	// Evict least-recently-accessed first until under budget.
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].accessed.Before(dirs[j].accessed) })
	for _, d := range dirs {
		if total <= budgetBytes {
			break
		}
		errs = append(errs, clearRendition(d.path))
		total -= d.size
	}
	return errors.Join(errs...)
}

// renditionFiles lists everything in a content dir except its poster.
func renditionFiles(dir string) []fs.DirEntry {
	entries, _ := os.ReadDir(dir)
	out := entries[:0]
	for _, e := range entries {
		if e.Name() != filepath.Base(library.ThumbPath("", "")) {
			out = append(out, e)
		}
	}
	return out
}

func renditionSize(dir string) int64 {
	var total int64
	for _, e := range renditionFiles(dir) {
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// clearRendition deletes a rendition, marker first so that a partial delete is
// never mistaken for a finished rendition.
func clearRendition(dir string) error {
	errs := []error{}
	if err := os.Remove(filepath.Join(dir, completeMarker)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range renditionFiles(dir) {
		errs = append(errs, os.RemoveAll(filepath.Join(dir, e.Name())))
	}
	return errors.Join(errs...)
}
