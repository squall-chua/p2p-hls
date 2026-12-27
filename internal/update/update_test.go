package update

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

type release struct {
	version  string
	program  string
	sum      string // of another program, if set
	signer   ed25519.PrivateKey
	manifest []byte // sent instead of the signed one, if set
}

// publish serves r as the latest release and returns an Updater at v0.2.2 for it.
func publish(t *testing.T, r release) *Updater {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	if r.signer == nil {
		r.signer = priv
	}
	if r.sum == "" {
		r.sum = r.program
	}
	sum := sha256.Sum256([]byte(r.sum))
	m, err := json.Marshal(Manifest{Version: r.version, Files: map[string]File{"windows-amd64": {Name: "app.gz", SHA256: hex.EncodeToString(sum[:])}}})
	require.NoError(t, err)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(r.signer, m))
	if r.manifest != nil {
		m = r.manifest
	}
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	_, _ = z.Write([]byte(r.program))
	require.NoError(t, z.Close())
	mux := http.NewServeMux()
	mux.HandleFunc("/latest/download/update.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(m) })
	mux.HandleFunc("/latest/download/update.json.sig", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(sig + "\n")) })
	mux.HandleFunc("/download/"+r.version+"/app.gz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(zipped.Bytes()) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	exe := filepath.Join(t.TempDir(), "P2P-HLS.exe")
	require.NoError(t, os.WriteFile(exe, []byte("old"), 0o755))
	u := New("v0.2.2", "windows-amd64", exe, t.TempDir())
	u.releases, u.key = srv.URL, pub
	return u
}

func files(t *testing.T, u *Updater) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(u.exe))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestDownloadsAndSwapsInANewerRelease(t *testing.T) {
	u := publish(t, release{version: "v0.10.0", program: "new"})
	require.NoError(t, u.Check(t.Context()))
	version, ready := u.Latest()
	require.Equal(t, "v0.10.0", version)
	require.True(t, ready)

	// The next start finds it too.
	path, version := New("v0.2.2", "windows-amd64", u.exe, t.TempDir()).Waiting()
	require.Equal(t, u.Staged(), path)
	require.Equal(t, "v0.10.0", version)

	undo, err := Swap(u.exe, path)
	require.NoError(t, err)
	got, _ := os.ReadFile(u.exe)
	require.Equal(t, "new", string(got))
	require.NoError(t, undo())
	got, _ = os.ReadFile(u.exe)
	require.Equal(t, "old", string(got))
	require.Equal(t, []string{"P2P-HLS.exe"}, files(t, u))
}

func TestRefusesWhatTheReleaseKeyDidNotSign(t *testing.T) {
	_, stranger, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	for name, r := range map[string]release{
		"other key":        {version: "v0.3.0", program: "evil", signer: stranger},
		"changed manifest": {version: "v0.3.0", program: "evil", manifest: []byte(`{"version":"v0.3.0"}`)},
	} {
		u := publish(t, r)
		require.ErrorContains(t, u.Check(t.Context()), "isn't signed", name)
		version, ready := u.Latest()
		require.Empty(t, version, name)
		require.False(t, ready, name)
	}
}

func TestDoesNotInstallAProgramThatIsNotTheSignedOne(t *testing.T) {
	u := publish(t, release{version: "v0.3.0", program: "evil", sum: "good"})
	require.NoError(t, u.Check(t.Context()))
	version, ready := u.Latest()
	require.Equal(t, "v0.3.0", version, "they can still get it by hand")
	require.False(t, ready)
	require.Equal(t, []string{"P2P-HLS.exe"}, files(t, u))
}

func TestIgnoresOlderAndSameReleases(t *testing.T) {
	for _, v := range []string{"v0.2.2", "v0.2.1", "v0.1.9"} {
		u := publish(t, release{version: v, program: "x"})
		require.NoError(t, u.Check(t.Context()))
		version, _ := u.Latest()
		require.Empty(t, version, v)
	}
}

func TestDoesNotTryAVersionThatFailedAgain(t *testing.T) {
	u := publish(t, release{version: "v0.3.0", program: "new"})
	u.MarkFailed("v0.3.0")
	require.NoError(t, u.Check(t.Context()))
	version, ready := u.Latest()
	require.Equal(t, "v0.3.0", version)
	require.False(t, ready)
}

// Someone who installed v0.4.0 by hand mustn't be taken back to a v0.3.0 that was
// downloaded earlier.
func TestWaitingDropsDownloadsThatAreNotNewer(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "P2P-HLS.exe")
	for _, v := range []string{"v0.3.0", "v0.4.0"} {
		require.NoError(t, os.WriteFile(stagedPath(exe, v), nil, 0o755))
	}
	path, _ := New("v0.4.0", "windows-amd64", exe, t.TempDir()).Waiting()
	require.Empty(t, path)
	entries, _ := os.ReadDir(filepath.Dir(exe))
	require.Empty(t, entries)
}

func TestVersions(t *testing.T) {
	require.True(t, newer("v0.10.0", "v0.9.9"))
	require.True(t, newer("v1.0.0", "v0.99.99"))
	require.False(t, newer("v0.2.2", "v0.2.2"))
	for _, v := range []string{"dev", "v0.2.2-dev", "0.2.2", "v1.2", "v1.2.3.4", "v1.2.3 ", "v../..", ""} {
		_, ok := parse(v)
		require.False(t, ok, v)
	}
}
