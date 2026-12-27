package app

import (
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"golang.org/x/sys/windows"
)

// userFolders returns the User's own folders, wherever they have moved them to.
func userFolders(string) []bridge.FolderEntry {
	var out []bridge.FolderEntry
	for _, f := range []struct {
		name string
		id   *windows.KNOWNFOLDERID
	}{
		{"Videos", windows.FOLDERID_Videos}, {"Downloads", windows.FOLDERID_Downloads}, {"Desktop", windows.FOLDERID_Desktop},
	} {
		if path, err := windows.KnownFolderPath(f.id, 0); err == nil {
			out = append(out, bridge.FolderEntry{Name: f.name, Path: path})
		}
	}
	return existing(out...)
}

// drives lists them without touching them: a sleeping disk or a network drive that is
// away would take many seconds to answer.
func drives() []bridge.FolderEntry {
	mask, _ := windows.GetLogicalDrives()
	out := []bridge.FolderEntry{}
	for i := range 26 {
		root := string(rune('A'+i)) + `:\`
		if mask&(1<<i) == 0 || windows.GetDriveType(windows.StringToUTF16Ptr(root)) == windows.DRIVE_CDROM {
			continue
		}
		out = append(out, bridge.FolderEntry{Name: root, Path: root})
	}
	return out
}
