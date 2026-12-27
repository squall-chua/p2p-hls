package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/stretchr/testify/require"
)

func TestGroupList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	load := func() app.Config {
		cfg, err := app.LoadConfig(path)
		require.NoError(t, err)
		return cfg
	}
	// From before there was a list.
	require.NoError(t, os.WriteFile(path, []byte("display_name = \"A\"\nsignaling_url = \"wss://one.example/ws\"\nsignaling_token = \"t1\"\n"), 0o600))
	one := app.Group{SignalingURL: "wss://one.example/ws", SignalingToken: "t1"}
	require.Equal(t, []app.Group{one}, load().JoinedGroups())
	require.Equal(t, "one.example", one.Label())

	two := app.Group{Name: "Film club", SignalingURL: "wss://two.example/ws"}
	require.NoError(t, app.AddGroup(path, two))
	cfg := load()
	require.Equal(t, []app.Group{one, two}, cfg.JoinedGroups(), "joining keeps the group we were in")
	require.Equal(t, two.SignalingURL, cfg.SignalingURL)
	require.Empty(t, cfg.SignalingToken, "one group's token must not go to another's server")
	require.Equal(t, "A", cfg.DisplayName)
	require.Equal(t, "Film club", two.Label())

	require.NoError(t, app.SwitchGroup(path, one.SignalingURL))
	require.Equal(t, "t1", load().SignalingToken)
	require.Error(t, app.SwitchGroup(path, "wss://evil.example/ws"))

	two.Name = "Films"
	require.NoError(t, app.AddGroup(path, two))
	require.Equal(t, []app.Group{one, two}, load().JoinedGroups(), "joining again replaces the entry")

	require.Error(t, app.ForgetGroup(path, two.SignalingURL), "it is the current one")
	require.NoError(t, app.ForgetGroup(path, one.SignalingURL))
	require.Equal(t, []app.Group{two}, load().JoinedGroups())
	require.Equal(t, two.SignalingURL, load().SignalingURL)
}
