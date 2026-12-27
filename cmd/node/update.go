package main

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/update"
)

const startLimit = time.Minute // for an updated program to open its UI

// newUpdater only lets the Windows package replace itself. Elsewhere the program may
// belong to a package manager, and macOS blocks programs that aren't notarized.
func newUpdater(configDir string) *update.Updater {
	exe := ""
	if windowed != "" {
		if p, err := os.Executable(); err == nil {
			if exe, err = filepath.EvalSymlinks(p); err != nil {
				exe = p
			}
		}
	}
	return update.New(version, runtime.GOOS+"-"+runtime.GOARCH, exe, configDir)
}

// checkUpdates reports whether config.toml allows it. Before the first setup there is
// no config, and nobody has had a chance to say no.
func (p *program) checkUpdates() bool {
	if _, err := os.Stat(p.configPath); err != nil {
		return false
	}
	cfg, err := app.LoadConfig(p.configPath)
	return err == nil && cfg.CheckUpdates
}

// Update implements bridge.Shell.
func (p *program) Update() bridge.UpdateView {
	v, ready := p.updater.Latest()
	if v == "" {
		return bridge.UpdateView{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	watched := p.node != nil && p.node.CurrentParty().Role == "host" && p.node.CurrentParty().Viewers > 0
	if p.media != nil && p.media.Watched() {
		watched = true
	}
	return bridge.UpdateView{Version: v, Ready: ready, Notes: p.updater.Notes(v), Watched: watched}
}

// InstallUpdate implements bridge.Shell. The program quits as usual; main then starts
// the new one.
func (p *program) InstallUpdate() bool {
	if _, ready := p.updater.Latest(); !ready {
		return false
	}
	p.updating.Store(true)
	soon(p.quit)
	return true
}

// installUpdate replaces exe with staged, starts it, and stays until its UI is up. If
// that doesn't happen it puts the old program back and returns false. Nothing of ours
// may be running any more: both would use the same identity and library.
func installUpdate(exe, staged, instance string, args []string, limit time.Duration) bool {
	undo, err := update.Swap(exe, staged)
	if err != nil {
		slog.Error("can't install the update", "err", err)
		_ = os.Remove(staged)
		return false
	}
	_ = os.Remove(instance) // the new one takes over
	letOthersTakeFocus()
	cmd := exec.Command(exe, args...)
	if err = cmd.Start(); err == nil {
		exited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(exited) }()
		if waitForUI(instance, exited, limit) {
			return true
		}
		_ = cmd.Process.Kill()
		<-exited
		_ = os.Remove(instance)
	}
	slog.Error("the update didn't start; going back to this version", "err", err)
	if err := undo(); err != nil {
		slog.Error("can't put the old version back", "err", err)
	}
	return false
}

// waitForUI waits until the program has written its address to instance.
func waitForUI(instance string, exited <-chan struct{}, limit time.Duration) bool {
	deadline := time.After(limit)
	for {
		if raw, err := os.ReadFile(instance); err == nil && strings.HasPrefix(string(raw), "http://") {
			return true
		}
		select {
		case <-exited:
			return false
		case <-deadline:
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}
