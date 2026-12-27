// Package library scans Shared folders into an indexed set of Titles.
package library

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/zeebo/blake3"
)

// A Content ID covers this many blocks, spread evenly from the first byte to the last.
// Changing either number changes every Content ID.
const (
	idBlocks    = 16
	idBlockSize = 64 << 10
)

// ContentID returns the Content ID of the file at path: the BLAKE3 hash, hex-encoded,
// of its size and of samples of its contents (ADR 0009). A file no larger than the
// samples is covered whole.
func ContentID(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()

	h := blake3.New()
	_ = binary.Write(h, binary.LittleEndian, size)
	if size <= idBlocks*idBlockSize {
		if _, err := io.Copy(h, f); err != nil {
			return "", fmt.Errorf("read %s: %w", path, err)
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	// All at once, so that a hard disk can fetch them in the order that suits it.
	var blocks [idBlocks][idBlockSize]byte
	var errs [idBlocks]error
	var wg sync.WaitGroup
	for i := range blocks {
		wg.Go(func() {
			at := (size - idBlockSize) * int64(i) / (idBlocks - 1)
			if n, err := f.ReadAt(blocks[i][:], at); n < idBlockSize {
				errs[i] = err
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs[:]...); err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	for i := range blocks {
		_, _ = h.Write(blocks[i][:])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
