package app_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/signalserver"
	"github.com/stretchr/testify/require"
)

const secret = "0123456789abcdef0123456789abcdef"

func TestParseInvite(t *testing.T) {
	t.Setenv("P2P_HLS_SERVER", "https://ours.example/")
	for in, want := range map[string][2]string{
		"https://s.example.com/join#abc":          {"wss://s.example.com/ws", "abc"},
		"  https://s.example.com/join/#abc ":      {"wss://s.example.com/ws", "abc"},
		"https://s.example.com:8443/x/join":       {"wss://s.example.com:8443/x/ws", ""},
		"http://127.0.0.1:8080/join#a%20b":        {"ws://127.0.0.1:8080/ws", "a b"},
		"https://o.example/g/abcdefgh23/join#abc": {"wss://o.example/g/abcdefgh23/ws", "abc"},
		" abcdefgh23-" + secret + "\n":            {"wss://ours.example/g/abcdefgh23/ws", secret},
		secret:                                    {"wss://ours.example/ws", secret},
	} {
		url, token, err := app.ParseInvite(in)
		require.NoError(t, err, in)
		require.Equal(t, want, [2]string{url, token}, in)
	}
	for _, in := range []string{
		"", "hello", "abc-" + secret, "ABCDEFGH23-" + secret, "abcdefgh23-", "../../g/x-" + secret, "https://s.example.com/#abc", "https:///join#abc", "ftp://x/join#abc",
		"https://user:pw@s.example.com/join#abc",
		"http://s.example.com/join#abc", // would send the token in the clear
	} {
		_, _, err := app.ParseInvite(in)
		require.Error(t, err, in)
	}
}

func TestSharedInvite(t *testing.T) {
	s := signalserver.New()
	s.Token = "t#k"
	srv := httptest.NewServer(http.HandlerFunc(s.HandleWS))
	defer srv.Close()
	id, _ := identity.Generate()
	for path, want := range map[string]string{"/ws": srv.URL + "/join#t%23k", "/custom": ""} {
		cfg := app.Config{SignalingURL: "ws" + strings.TrimPrefix(srv.URL, "http") + path, SignalingToken: "t#k"}
		n, err := app.NewNode(t.Context(), id, "n", cfg)
		require.NoError(t, err)
		got, err := n.Invite(t.Context())
		require.NoError(t, err)
		require.Equal(t, bridge.InviteView{Link: want}, got, "no code: other apps wouldn't know this server")
		require.Equal(t, bridge.StatusView{Online: true, CanInvite: want != ""}, n.Status())
		require.NoError(t, n.Close())
	}
	_, token, err := app.ParseInvite(srv.URL + "/join#t%23k")
	require.NoError(t, err)
	require.Equal(t, "t#k", token)
}

func TestSetup(t *testing.T) {
	s := signalserver.New()
	s.Token = "good"
	srv := httptest.NewServer(http.HandlerFunc(s.HandleWS))
	defer srv.Close()
	id, _ := identity.Generate()
	path := filepath.Join(t.TempDir(), "config.toml")
	media := t.TempDir()
	old := httptest.NewServer(http.NotFoundHandler())
	defer old.Close()
	ok := bridge.SetupRequest{GroupRequest: bridge.GroupRequest{Invite: srv.URL + "/join#good"}, DisplayName: " Alice ", SharedFolder: `"` + media + `"`}

	for _, tc := range []struct {
		edit func(*bridge.SetupRequest)
		want string
	}{
		{func(r *bridge.SetupRequest) { r.Invite = srv.URL + "/join#bad" }, "refused this invite"},
		{func(r *bridge.SetupRequest) { r.Invite = "http://127.0.0.1:1/join#good" }, "couldn't connect"},
		{func(r *bridge.SetupRequest) { r.Invite = old.URL + "/g/abcdefgh23/join#good" }, "needs to update it"},
		{func(r *bridge.SetupRequest) { r.Invite = "nope" }, "look like an invite"},
		{func(r *bridge.SetupRequest) { r.DisplayName = "  " }, "enter a name"},
		{func(r *bridge.SetupRequest) { r.SharedFolder = media + "/missing" }, "no folder"},
		{func(r *bridge.SetupRequest) { r.SharedFolder = "movies" }, "full path"},
	} {
		req := ok
		tc.edit(&req)
		require.ErrorContains(t, app.Setup(t.Context(), id, path, req), tc.want)
		require.NoFileExists(t, path, "a failed setup must be repeatable")
	}

	require.NoError(t, app.Setup(t.Context(), id, path, ok))
	cfg, err := app.LoadConfig(path)
	require.NoError(t, err)
	require.Equal(t, "Alice", cfg.DisplayName)
	require.Equal(t, "good", cfg.SignalingToken)
	require.Equal(t, []string{media}, cfg.SharedFolders)
	require.Equal(t, "restricted", cfg.DefaultVisibility)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "it holds the token")

	require.ErrorIs(t, app.Setup(t.Context(), id, path, ok), os.ErrExist, "never overwrite a config")
}

func TestNodeStartsOfflineAndReportsWhy(t *testing.T) {
	s := signalserver.New()
	s.Token = "good"
	srv := httptest.NewServer(http.HandlerFunc(s.HandleWS))
	defer srv.Close()
	invite := func(token string) app.Config {
		url, _, err := app.ParseInvite(srv.URL + "/join")
		require.NoError(t, err)
		return app.Config{SignalingURL: url, SignalingToken: token}
	}
	id, _ := identity.Generate()

	n, err := app.NewNode(t.Context(), id, "n", invite("old"))
	require.NoError(t, err)
	require.False(t, n.Status().Online)
	require.Contains(t, n.Status().Error, "refused your invite")
	require.NoError(t, n.Close())

	down, err := app.NewNode(t.Context(), id, "n", app.Config{SignalingURL: "ws://127.0.0.1:1/ws"})
	require.NoError(t, err)
	require.Contains(t, down.Status().Error, "Can't reach")
	closed := make(chan error)
	go func() { closed <- down.Close() }()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("closing an offline node hung")
	}

	up, err := app.NewNode(t.Context(), id, "n", invite("good"))
	require.NoError(t, err)
	defer up.Close()
	require.True(t, up.Status().Online)
}
