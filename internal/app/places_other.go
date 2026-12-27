//go:build !windows

package app

import (
	"os"
	"path/filepath"

	"github.com/squall-chua/p2p-hls/internal/bridge"
)

// userFolders returns the User's own folders.
func userFolders(home string) []bridge.FolderEntry {
	var out []bridge.FolderEntry
	for _, name := range []string{"Videos", "Movies", "Downloads", "Desktop"} {
		out = append(out, bridge.FolderEntry{Name: name, Path: filepath.Join(home, name)})
	}
	return existing(out...)
}

// drives lists the disks that are plugged in, where macOS and Linux desktops put them.
func drives() []bridge.FolderEntry {
	var out []bridge.FolderEntry
	user := os.Getenv("USER")
	for _, dir := range []string{"/Volumes", "/mnt", filepath.Join("/media", user), filepath.Join("/run/media", user)} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() {
				out = append(out, bridge.FolderEntry{Name: e.Name(), Path: filepath.Join(dir, e.Name())})
			}
		}
	}
	return out
}
