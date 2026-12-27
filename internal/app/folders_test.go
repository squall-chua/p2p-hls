package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/stretchr/testify/require"
)

func TestSaveSharedFolders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	before := "# mine\ndisplay_name = \"A\"\nsignaling_token = \"tok\"\nshared_folders = [\"/old\"]\n[[turn_servers]]\nurl = \"turn:x\"\n"
	require.NoError(t, os.WriteFile(path, []byte(before), 0o600))
	a, b := t.TempDir(), t.TempDir()

	require.Error(t, app.SaveSharedFolders(path, []string{a, "/does/not/exist"}))
	raw, _ := os.ReadFile(path)
	require.Equal(t, before, string(raw), "a bad folder changes nothing")

	require.NoError(t, app.SaveSharedFolders(path, []string{a, b, a}))
	cfg, err := app.LoadConfig(path)
	require.NoError(t, err)
	require.Equal(t, []string{a, b}, cfg.SharedFolders)
	require.Equal(t, "tok", cfg.SignalingToken)
	require.Equal(t, "turn:x", cfg.TURNServers[0].URL)
	bak, err := os.ReadFile(path + ".bak")
	require.NoError(t, err)
	require.Equal(t, before, string(bak), "comments survive in the backup")

	require.NoError(t, app.SaveSharedFolders(path, nil))
	cfg, err = app.LoadConfig(path)
	require.NoError(t, err)
	require.Empty(t, cfg.SharedFolders)
}

func TestListFolders(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"Films", "anime", ".hidden"} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o755))
	}
	for _, name := range []string{"a.mp4", "b.MKV", "notes.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	got, err := app.ListFolders(dir)
	require.NoError(t, err)
	require.Len(t, got.Folders, 2)
	require.Equal(t, filepath.Join(dir, "anime"), got.Folders[0].Path, "in the order people read, not capitals first")
	require.Equal(t, 2, got.Videos)
	require.Empty(t, got.Places)
	last := got.Trail[len(got.Trail)-1]
	require.Equal(t, filepath.Base(dir), last.Name)
	require.Equal(t, dir, last.Path)
	require.Equal(t, filepath.Dir(dir), got.Trail[len(got.Trail)-2].Path)

	got, err = app.ListFolders(filepath.Join(dir, "a.mp4"))
	require.NoError(t, err)
	require.Equal(t, dir, got.Path, "a video stands for its folder")

	_, err = app.ListFolders(".")
	require.Error(t, err)
	_, err = app.ListFolders(filepath.Join(dir, "nope"))
	require.Error(t, err)

	links := t.TempDir()
	if os.Symlink(dir, filepath.Join(links, "linked")) == nil { // Windows may not let us
		got, err = app.ListFolders(links)
		require.NoError(t, err)
		require.Len(t, got.Folders, 1, "a link to a folder is a folder")
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	require.NoError(t, os.Mkdir(filepath.Join(home, "Videos"), 0o755))
	got, err = app.ListFolders("")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, "Videos"), got.Path)
	require.Equal(t, "Videos", got.Places[0].Name)
	require.Equal(t, home, got.Places[1].Path, "folders that don't exist aren't offered")
}
