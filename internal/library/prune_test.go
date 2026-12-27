package library_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/stretchr/testify/require"
)

func paths(t *testing.T, s *library.Store) []string {
	t.Helper()
	all, err := s.All()
	require.NoError(t, err)
	out := []string{}
	for _, x := range all {
		out = append(out, x.Path)
	}
	return out
}

func write(t *testing.T, p, content string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

func TestUnsharedDeletedAndReplacedFilesLeaveTheIndex(t *testing.T) {
	base := t.TempDir()
	rootA, rootB := filepath.Join(base, "media"), filepath.Join(base, "media2") // shared name prefix
	deleted := write(t, filepath.Join(rootA, "deleted.mkv"), "1")
	replaced := write(t, filepath.Join(rootA, "replaced.mkv"), "2")
	kept := write(t, filepath.Join(rootB, "kept.mkv"), "3")
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	require.NoError(t, library.NewScanner(store, fakeProber{}, []string{rootA, rootB}).ScanOnce(ctx))
	require.ElementsMatch(t, []string{deleted, replaced, kept}, paths(t, store))

	require.NoError(t, os.Remove(deleted))
	write(t, replaced, "longer content")
	require.NoError(t, library.NewScanner(store, fakeProber{}, []string{rootA, rootB}).ScanOnce(ctx))
	require.ElementsMatch(t, []string{replaced, kept}, paths(t, store))

	// Unsharing a folder takes effect without a scan, even though the file exists.
	require.NoError(t, library.NewScanner(store, fakeProber{}, []string{rootB}).Prune())
	require.Equal(t, []string{kept}, paths(t, store))

	// An unplugged drive isn't a deletion.
	require.NoError(t, os.Rename(rootB, rootB+".away"))
	require.NoError(t, library.NewScanner(store, fakeProber{}, []string{rootB}).Prune())
	require.Equal(t, []string{kept}, paths(t, store))
}

func TestIdenticalCopyTakesOverWhenOriginalIsDeleted(t *testing.T) {
	root := t.TempDir()
	a := write(t, filepath.Join(root, "a.mkv"), "same")
	b := write(t, filepath.Join(root, "b.mkv"), "same")
	require.NoError(t, os.Chtimes(b, time.Unix(1e9, 0), time.Unix(1e9, 0))) // newest first
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	defer store.Close()
	sc := library.NewScanner(store, fakeProber{}, []string{root})
	for range 3 { // stable: rescans must not flip between the copies
		require.NoError(t, sc.ScanOnce(context.Background()))
		require.Equal(t, []string{a}, paths(t, store))
	}
	require.NoError(t, os.Remove(a))
	require.NoError(t, sc.ScanOnce(context.Background()))
	require.Equal(t, []string{b}, paths(t, store))
}

func TestCancelledScanStops(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.mkv"), "x")
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	defer store.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, library.NewScanner(store, fakeProber{}, []string{root}).ScanOnce(ctx), context.Canceled)
	require.Empty(t, paths(t, store))
}
