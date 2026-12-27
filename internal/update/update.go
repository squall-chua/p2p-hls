// Package update finds newer releases of the program, downloads them and puts them
// in place of the running one.
//
// Every release has an update.json that names its version and files, signed with a key
// only the release workflow has. Nothing is installed without that signature: a
// checksum alone could be replaced together with the file.
package update

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// releases is where they are published. A variable so that a test build can set it.
var releases = "https://github.com/squall-chua/p2p-hls/releases"

// The public half of the release key, from deploy/update-key.sh. Empty means there is
// none yet, and the program doesn't look for updates.
//
//go:embed release.pub
var releaseKey string

const (
	firstCheck  = 10 * time.Second // after starting, which is busy enough
	checkEvery  = 24 * time.Hour
	retryAfter  = time.Hour
	fetchTime   = 15 * time.Minute
	maxManifest = 64 << 10
	maxProgram  = 256 << 20
)

// Manifest is update.json.
type Manifest struct {
	Version string `json:"version"`
	// Files are the programs to swap in, by platform ("windows-amd64"). One that is
	// missing has to be installed by hand, say because it needs a newer ffmpeg too.
	Files map[string]File `json:"files"`
}

// File is a gzipped program attached to the release.
type File struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"` // of the program itself
}

// Updater looks for a newer version than the running one.
type Updater struct {
	version  string
	platform string
	exe      string // to replace; empty if the User has to do that
	failed   string // file with the version that didn't start
	releases string
	key      ed25519.PublicKey

	mu     sync.Mutex
	latest string
	staged string
}

// New returns an Updater for the running version. exe is the program file to replace,
// or empty to only tell that there is a newer one. stateDir is for its notes.
func New(version, platform, exe, stateDir string) *Updater {
	key, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(releaseKey))
	return &Updater{
		version: version, platform: platform, exe: exe,
		failed: filepath.Join(stateDir, "update-failed"), releases: releases, key: key,
	}
}

// Latest returns the newer version, if there is one, and whether it is downloaded.
func (u *Updater) Latest() (version string, ready bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.latest, u.staged != ""
}

// Program returns the program file that updates replace, or "".
func (u *Updater) Program() string { return u.exe }

// Staged returns the downloaded program.
func (u *Updater) Staged() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.staged
}

// Notes is the page about version.
func (u *Updater) Notes(version string) string { return u.releases + "/tag/" + version }

// Run checks now and then until ctx ends, whenever enabled says so.
func (u *Updater) Run(ctx context.Context, enabled func() bool) {
	if _, ok := parse(u.version); !ok || len(u.key) != ed25519.PublicKeySize {
		return // not a release
	}
	for wait := firstCheck; ; {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = retryAfter
		if u.exe != "" {
			_ = os.Remove(oldPath(u.exe)) // was still running when we started
		}
		if !enabled() {
			continue
		}
		if err := u.Check(ctx); err != nil {
			slog.Warn("can't check for updates", "err", err)
			continue
		}
		wait = checkEvery
	}
}

// Check looks for a newer release and downloads it.
func (u *Updater) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTime)
	defer cancel()
	m, err := u.manifest(ctx)
	if err != nil {
		return err
	}
	if !newer(m.Version, u.version) {
		return nil
	}
	staged := ""
	if f, ok := m.Files[u.platform]; ok && u.exe != "" && !u.didFail(m.Version) {
		if staged, err = u.download(ctx, m.Version, f); err != nil {
			slog.Warn("can't download the update", "version", m.Version, "err", err)
			staged = "" // they can still get it by hand
		}
	}
	u.mu.Lock()
	u.latest, u.staged = m.Version, staged
	u.mu.Unlock()
	return nil
}

func (u *Updater) manifest(ctx context.Context) (Manifest, error) {
	var m Manifest
	raw, err := fetch(ctx, u.releases+"/latest/download/update.json")
	if err != nil {
		return m, err
	}
	sig64, err := fetch(ctx, u.releases+"/latest/download/update.json.sig")
	if err != nil {
		return m, err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig64)))
	if err != nil || len(u.key) != ed25519.PublicKeySize || !ed25519.Verify(u.key, raw, sig) {
		return m, errors.New("update.json isn't signed with the release key")
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, err
	}
	if _, ok := parse(m.Version); !ok {
		return m, fmt.Errorf("bad version %q", m.Version)
	}
	return m, nil
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	body, err := open(ctx, url)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, maxManifest))
}

func open(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp.Body, nil
}

// download puts the new program next to the running one, where it can be renamed over
// it. It only gets its name once it is complete and is what the manifest promised.
func (u *Updater) download(ctx context.Context, version string, f File) (string, error) {
	out := stagedPath(u.exe, version)
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	want, err := hex.DecodeString(f.SHA256)
	if err != nil {
		return "", err
	}
	body, err := open(ctx, u.releases+"/download/"+version+"/"+f.Name)
	if err != nil {
		return "", err
	}
	defer body.Close()
	unzipped, err := gzip.NewReader(body)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(u.exe), "update-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(unzipped, maxProgram))
	err = errors.Join(err, tmp.Chmod(0o755), tmp.Sync(), tmp.Close())
	if err != nil {
		return "", err
	}
	if !bytes.Equal(sum.Sum(nil), want) {
		return "", errors.New("the download doesn't match its checksum")
	}
	return out, os.Rename(tmp.Name(), out)
}

// MarkFailed remembers that version didn't start, so it isn't tried again.
func (u *Updater) MarkFailed(version string) {
	if err := os.WriteFile(u.failed, []byte(version), 0o600); err != nil {
		slog.Warn("can't record the failed update", "err", err)
	}
}

func (u *Updater) didFail(version string) bool {
	raw, err := os.ReadFile(u.failed)
	return err == nil && string(raw) == version
}

// Waiting returns a newer program downloaded in an earlier run, if any, and deletes
// those that aren't newer: the User may have installed a later one by hand.
func (u *Updater) Waiting() (path, version string) {
	if u.exe == "" {
		return "", ""
	}
	if _, ok := parse(u.version); !ok {
		return "", ""
	}
	prefix, suffix := stagedParts(u.exe)
	entries, _ := os.ReadDir(filepath.Dir(u.exe))
	for _, e := range entries {
		v, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok {
			continue
		}
		if v, ok = strings.CutSuffix(v, suffix); !ok {
			continue
		}
		if _, ok := parse(v); !ok {
			continue
		}
		p := filepath.Join(filepath.Dir(u.exe), e.Name())
		if !newer(v, u.version) || u.didFail(v) || version != "" && !newer(v, version) {
			_ = os.Remove(p)
			continue
		}
		if path != "" {
			_ = os.Remove(path)
		}
		path, version = p, v
	}
	return path, version
}

// Swap puts staged in the place of exe, which may be running: Windows doesn't let us
// overwrite it then, but does let us rename it. undo puts the old one back.
func Swap(exe, staged string) (undo func() error, err error) {
	old := oldPath(exe)
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return nil, err
	}
	if err := os.Rename(staged, exe); err != nil {
		return nil, errors.Join(err, os.Rename(old, exe))
	}
	return func() error {
		if err := os.Remove(exe); err != nil {
			return err
		}
		return os.Rename(old, exe)
	}, nil
}

func oldPath(exe string) string {
	ext := filepath.Ext(exe)
	return strings.TrimSuffix(exe, ext) + ".old" + ext
}

func stagedPath(exe, version string) string {
	prefix, suffix := stagedParts(exe)
	return filepath.Join(filepath.Dir(exe), prefix+version+suffix)
}

func stagedParts(exe string) (prefix, suffix string) {
	ext := filepath.Ext(exe)
	return strings.TrimSuffix(filepath.Base(exe), ext) + ".", ".new" + ext
}

// parse reads a release's version, "v1.2.3". Others, like "dev", aren't releases.
func parse(v string) (n [3]int, ok bool) {
	var rest string
	c, _ := fmt.Sscanf(v+" ", "v%d.%d.%d%s", &n[0], &n[1], &n[2], &rest)
	return n, c == 3 && v == fmt.Sprintf("v%d.%d.%d", n[0], n[1], n[2])
}

func newer(a, b string) bool {
	x, okA := parse(a)
	y, okB := parse(b)
	if !okA || !okB {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}
