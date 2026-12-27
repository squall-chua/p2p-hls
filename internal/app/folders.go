package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/library"
)

// SaveSharedFolders replaces shared_folders in the config file.
func SaveSharedFolders(configPath string, folders []string) error {
	clean := make([]string, 0, len(folders))
	for _, f := range folders {
		dir, err := cleanFolder(f)
		if err != nil {
			return err
		}
		if !slices.Contains(clean, dir) {
			clean = append(clean, dir)
		}
	}
	return editConfig(configPath, func(settings map[string]any) { settings["shared_folders"] = clean })
}

// editConfig changes some settings in the config file. The others are kept, but
// comments are not, so the previous file stays next to it as config.toml.bak.
func editConfig(configPath string, edit func(settings map[string]any)) error {
	old, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	settings := map[string]any{}
	if err := toml.Unmarshal(old, &settings); err != nil {
		return err
	}
	edit(settings)
	raw, err := toml.Marshal(settings)
	if err != nil {
		return err
	}
	if err := os.WriteFile(configPath+".bak", old, 0o600); err != nil {
		return err
	}
	tmp := configPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, configPath)
}

// driveList stands for the level above C:\ on Windows.
const driveList = "drives"

var thisComputer = bridge.FolderEntry{Name: "This computer", Path: driveList}

// ListFolders returns the folders inside path, for the folder chooser. An empty path
// starts at the User's videos.
func ListFolders(path string) (bridge.FolderListing, error) {
	if path == driveList && runtime.GOOS == "windows" {
		return bridge.FolderListing{Path: path, Folders: drives(), Trail: []bridge.FolderEntry{thisComputer}}, nil
	}
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return bridge.FolderListing{}, err
		}
		places := append(userFolders(home), bridge.FolderEntry{Name: "Home", Path: home})
		out, err := ListFolders(places[0].Path) // the videos, if there is such a folder
		out.Places = append(places, drives()...)
		return out, err
	}
	if !filepath.IsAbs(path) {
		return bridge.FolderListing{}, errors.New("not a full path")
	}
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		path = filepath.Dir(path) // the path of a video in it does too
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return bridge.FolderListing{}, fmt.Errorf("can't open %s", path)
	}
	out := bridge.FolderListing{Path: path, Folders: []bridge.FolderEntry{}}
	for dir := path; ; dir = filepath.Dir(dir) {
		parent := filepath.Dir(dir)
		if parent == dir {
			out.Trail = append(out.Trail, bridge.FolderEntry{Name: dir, Path: dir})
			break
		}
		out.Trail = append(out.Trail, bridge.FolderEntry{Name: filepath.Base(dir), Path: dir})
	}
	if runtime.GOOS == "windows" {
		out.Trail = append(out.Trail, thisComputer)
	}
	slices.Reverse(out.Trail)
	for _, e := range entries {
		full := filepath.Join(path, e.Name())
		if strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "$") {
			continue
		}
		if info, err := os.Stat(full); err == nil && info.IsDir() { // Stat: follow links
			out.Folders = append(out.Folders, bridge.FolderEntry{Name: e.Name(), Path: full})
		} else if err == nil && library.IsVideo(full) {
			out.Videos++
		}
	}
	slices.SortStableFunc(out.Folders, func(a, b bridge.FolderEntry) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// existing keeps the entries that are folders.
func existing(entries ...bridge.FolderEntry) []bridge.FolderEntry {
	return slices.DeleteFunc(entries, func(e bridge.FolderEntry) bool {
		info, err := os.Stat(e.Path)
		return err != nil || !info.IsDir()
	})
}
