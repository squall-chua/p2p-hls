package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAskToShow(t *testing.T) {
	var auth string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/show" {
			auth = r.Header.Get("Authorization")
			w.WriteHeader(status)
			return
		}
		_, _ = w.Write([]byte(`<script>window.__P2P__={"name":"","token":"tok"}</script><script>x={}</script>`))
	}))
	defer srv.Close()
	require.NoError(t, askToShow(srv.URL))
	require.Equal(t, "Bearer tok", auth)
	status = http.StatusNotFound // an older version
	require.Error(t, askToShow(srv.URL))
	srv.Close()
	require.Error(t, askToShow(srv.URL), "so that the browser is opened instead")
}

func TestClaimInstance(t *testing.T) {
	path := filepath.Join(t.TempDir(), "running")
	url, err := claimInstance(path, "node-a")
	require.NoError(t, err)
	require.Empty(t, url, "first one runs")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<script>window.__P2P__={"nodeId":"node-a"}</script>`))
	}))
	defer srv.Close()
	// The first one is still starting when the second looks.
	time.AfterFunc(300*time.Millisecond, func() { _ = os.WriteFile(path, []byte(srv.URL), 0o600) })
	url, err = claimInstance(path, "node-a")
	require.NoError(t, err)
	require.Equal(t, srv.URL, url, "second one is sent to the first")

	url, err = claimInstance(path, "node-b")
	require.NoError(t, err)
	require.Empty(t, url, "something else answering there doesn't count")

	require.NoError(t, os.WriteFile(path, []byte("http://127.0.0.1:1"), 0o600))
	url, err = claimInstance(path, "node-a")
	require.NoError(t, err)
	require.Empty(t, url, "a crash must not lock us out")

	// Started again while the last one is still quitting.
	require.NoError(t, os.WriteFile(path, []byte("http://127.0.0.1:1"), 0o600))
	time.AfterFunc(200*time.Millisecond, func() { _ = os.Remove(path) })
	began := time.Now()
	url, err = claimInstance(path, "node-a")
	require.NoError(t, err)
	require.Empty(t, url)
	require.Less(t, time.Since(began), time.Second, "no need to wait any longer")
}
