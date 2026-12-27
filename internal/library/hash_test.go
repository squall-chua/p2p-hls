package library_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/stretchr/testify/require"
)

func TestContentIDFollowsTheContents(t *testing.T) {
	dir := t.TempDir()
	id := func(name string, content []byte) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, content, 0o600))
		got, err := library.ContentID(p)
		require.NoError(t, err)
		require.Len(t, got, 64) // 32-byte BLAKE3 hex
		return got
	}
	with := func(b []byte, at int) []byte {
		b = bytes.Clone(b)
		b[at] ^= 1
		return b
	}
	for name, size := range map[string]int{"small": 1000, "just covered whole": 1 << 20, "sampled": 1<<20 + 1, "large": 5 << 20} {
		t.Run(name, func(t *testing.T) {
			content := bytes.Repeat([]byte("0123456789abcde"), size/15+1)[:size]
			a := id("a", content)
			require.Equal(t, a, id("b", content), "same content, same Content ID")
			require.NotEqual(t, a, id("b", with(content, 0)))
			require.NotEqual(t, a, id("b", with(content, size-1)))
			middle := size / 2
			if size > 1<<20 {
				middle = (size-64<<10)*7/15 + 100 // inside the eighth sample
			}
			require.NotEqual(t, a, id("b", with(content, middle)))
			require.NotEqual(t, a, id("b", content[:size-1]))
			require.NotEqual(t, a, id("b", append(bytes.Clone(content), 0)))
		})
	}
	require.NotEqual(t, id("a", make([]byte, 2<<20)), id("b", make([]byte, 3<<20)), "samples alike, but not the size")
	_, err := library.ContentID(filepath.Join(dir, "nope"))
	require.Error(t, err)
}
