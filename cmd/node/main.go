// Command node runs a P2P HLS Node: it connects to signaling and serves the
// loopback browser UI control plane (REST + SSE) from an embedded SPA.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/catalog"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/media"
	"github.com/squall-chua/p2p-hls/internal/update"
)

const cacheIdleTTL = 6 * time.Hour

var version = "dev" // set with -ldflags "-X main.version=..."

// windowed is set at build time for the Windows package, which has no console: logs
// go to a file, errors to a message box, and a tray icon stands in for the terminal.
var windowed = ""

func main() {
	name := flag.String("name", "", "display name (overrides display_name in config.toml)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	noOpen := flag.Bool("no-open", false, "do not open the browser")
	bridgeAddr := flag.String("bridge-addr", "127.0.0.1:0", "loopback bridge bind address")
	configFlag := flag.String("config-dir", "", "base dir for identity, config.toml, library db + cache (default: OS config dir)")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}

	configDir := *configFlag
	if configDir == "" {
		var err error
		configDir, err = app.ConfigDir()
		if err != nil {
			fatal(err)
		}
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		fatal(err)
	}
	id, err := identity.LoadOrCreate(filepath.Join(configDir, "identity.key"))
	if err != nil {
		fatal(err)
	}
	instance := filepath.Join(configDir, "running")
	if url, err := claimInstance(instance, string(id.NodeID())); err != nil {
		fatal(err)
	} else if url != "" {
		fmt.Println("Already running:", url)
		if !*noOpen {
			showInstance(url)
		}
		return
	}
	if windowed != "" {
		logToFile(filepath.Join(configDir, "log.txt"))
	}
	updater := newUpdater(configDir)
	exe := updater.Program()
	if staged, v := updater.Waiting(); staged != "" { // downloaded last time
		if installUpdate(exe, staged, instance, os.Args[1:], startLimit) {
			return // leaving instance: it is the new one's now
		}
		updater.MarkFailed(v)
		if url, err := claimInstance(instance, string(id.NodeID())); err != nil || url != "" {
			fatal(errors.Join(errors.New("can't go on after a failed update"), err))
		}
	}
	defer func() { os.Remove(instance) }()
	useBundledTools()
	if !canShare() {
		slog.Warn("ffmpeg or ffprobe not found; your library can't be indexed or streamed")
	}
	fmt.Println("Node ID:", id.NodeID())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	p := &program{
		ctx:          ctx,
		quit:         stop,
		id:           id,
		nameOverride: *name,
		token:        app.NewToken(),
		addr:         *bridgeAddr,
		openPage:     !*noOpen,
		configDir:    configDir,
		configPath:   filepath.Join(configDir, "config.toml"),
		instance:     instance,
		updater:      updater,
	}
	go updater.Run(ctx, p.checkUpdates)
	if windowed != "" {
		startTray(p.showUI, stop)
	}
	stopped := make(chan struct{})
	context.AfterFunc(ctx, func() {
		// Closing takes a moment. If something is stuck, don't stay behind unseen.
		select {
		case <-stopped:
			return
		case <-time.After(quitTimeout):
		}
		slog.Error("something didn't stop in time; quitting anyway")
		os.Remove(instance)
		os.Exit(1)
	})
	err = p.main()
	close(stopped)
	stop() // a second interrupt kills us immediately
	if err != nil {
		os.Remove(instance) // fatal skips the deferred calls
		fatal(err)
	}
	if p.updating.Load() {
		v, _ := updater.Latest()
		if installUpdate(exe, updater.Staged(), instance, os.Args[1:], startLimit) {
			instance = "" // the file is the new one's now; leave it
			return
		}
		updater.MarkFailed(v)
		os.Remove(instance)
		instance = "" // likewise
		if err := exec.Command(exe, os.Args[1:]...).Start(); err != nil {
			fatal(err)
		}
	}
}

const quitTimeout = 5 * time.Second

// program runs the Node, restarting it in place when its settings change.
type program struct {
	ctx          context.Context
	quit         func()
	id           *identity.Identity
	nameOverride string
	token        string // stays the same across restarts, so an open page keeps working
	addr         string // likewise, once the first bridge has picked a port
	openPage     bool
	configDir    string
	configPath   string
	instance     string
	updater      *update.Updater
	updating     atomic.Bool // quit to start the new version

	mu      sync.Mutex
	run     int64
	url     string
	node    *app.Node // nil during first run
	media   *media.Service
	folders []string
	restart context.CancelFunc
}

func (p *program) main() error {
	if _, err := os.Stat(p.configPath); errors.Is(err, fs.ErrNotExist) {
		if err := p.runSetup(); err != nil {
			return err
		}
	}
	for p.ctx.Err() == nil {
		if err := p.runNode(); err != nil {
			return err
		}
	}
	slog.Info("shut down")
	return nil
}

// serve starts br on the program's address and opens the page the first time.
func (p *program) serve(br *bridge.Bridge) error {
	br.SetShell(p)
	if err := br.Start(p.addr); err != nil {
		return err
	}
	p.addr = strings.TrimPrefix(br.BaseURL(), "http://")
	p.mu.Lock()
	p.url = br.BaseURL()
	p.mu.Unlock()
	if err := os.WriteFile(p.instance, []byte(br.BaseURL()), 0o600); err != nil {
		slog.Warn("can't record that we are running", "err", err)
	}
	if p.openPage {
		p.openPage = false
		p.showUI()
	}
	return nil
}

func (p *program) showUI() {
	p.mu.Lock()
	url := p.url
	p.mu.Unlock()
	if url == "" {
		return
	}
	if windowed == "" || !showWindow(url, filepath.Join(p.configDir, "window"), p.quit) {
		_ = openBrowser(url)
	}
}

// Show implements bridge.Shell.
func (p *program) Show() { p.showUI() }

// Run implements bridge.Shell.
func (p *program) Run() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.run
}

// Folders implements bridge.Shell.
func (p *program) Folders() bridge.FoldersView {
	p.mu.Lock()
	defer p.mu.Unlock()
	return bridge.FoldersView{Folders: append([]string{}, p.folders...), CanShare: canShare()}
}

// SetFolders implements bridge.Shell.
func (p *program) SetFolders(folders []string) error {
	return p.change(func() error { return app.SaveSharedFolders(p.configPath, folders) })
}

// Groups implements bridge.Shell.
func (p *program) Groups() ([]bridge.GroupView, error) {
	cfg, err := app.LoadConfig(p.configPath)
	if err != nil {
		return nil, err
	}
	var out []bridge.GroupView
	for _, g := range cfg.JoinedGroups() {
		out = append(out, bridge.GroupView{ID: g.SignalingURL, Name: g.Label(), Current: g.SignalingURL == cfg.SignalingURL})
	}
	return out, nil
}

// JoinGroup implements bridge.Shell.
func (p *program) JoinGroup(ctx context.Context, req bridge.GroupRequest) error {
	if err := p.canChange(); err != nil { // before the invite is used up
		return err
	}
	cfg, err := app.LoadConfig(p.configPath)
	if err != nil {
		return err
	}
	if p.nameOverride != "" {
		cfg.DisplayName = p.nameOverride
	}
	g, err := app.EnterGroup(ctx, p.id, cfg.DisplayName, req)
	if err != nil {
		return err
	}
	return p.change(func() error { return app.AddGroup(p.configPath, g) })
}

// SwitchGroup implements bridge.Shell.
func (p *program) SwitchGroup(id string) error {
	return p.change(func() error { return app.SwitchGroup(p.configPath, id) })
}

// ForgetGroup implements bridge.Shell. The Node isn't in that group, so it can go on.
func (p *program) ForgetGroup(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return app.ForgetGroup(p.configPath, id)
}

func (p *program) canChange() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.canChangeLocked()
}

func (p *program) canChangeLocked() error {
	if p.node == nil {
		return errors.New("finish setting up first")
	}
	if p.node.CurrentParty().Active {
		return errors.New("leave the watch party first; this restarts the app")
	}
	return nil
}

// change saves new settings and restarts the Node to apply them.
func (p *program) change(save func() error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.canChangeLocked(); err != nil {
		return err
	}
	if err := save(); err != nil {
		return err
	}
	soon(p.restart)
	return nil
}

// ListFolders implements bridge.Shell.
func (p *program) ListFolders(path string) (bridge.FolderListing, error) {
	return app.ListFolders(path)
}

// Quit implements bridge.Shell.
func (p *program) Quit() { soon(p.quit) }

// soon runs fn once the request that asked for it has had time to be answered.
func soon(fn func()) { time.AfterFunc(200*time.Millisecond, fn) }

// runNode runs the Node until the program quits or its settings change.
func (p *program) runNode() error {
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	id := p.id
	cfg, err := app.LoadConfig(p.configPath)
	if err != nil {
		return err
	}
	if p.nameOverride != "" {
		cfg.DisplayName = p.nameOverride
	}
	// Absolute paths keep the index valid whatever directory we're started from.
	for i, dir := range cfg.SharedFolders {
		if cfg.SharedFolders[i], err = filepath.Abs(dir); err != nil {
			return err
		}
	}

	node, err := app.NewNode(ctx, id, cfg.DisplayName, cfg)
	if err != nil {
		return err
	}
	defer node.Close()

	// Library + catalog + media: make this node serve its own content.
	dataDir := cfg.DataDir
	if dataDir == "" {
		dataDir = p.configDir
	}
	store, err := library.OpenStore(filepath.Join(dataDir, "library.db"))
	if err != nil {
		return err
	}
	defer store.Close()

	vis := catalog.VisibilityRestricted
	if cfg.DefaultVisibility == "public" {
		vis = catalog.VisibilityPublic
	}
	policy := catalog.NewPolicy(vis)
	for _, a := range cfg.AllowList {
		policy.AddAllow(identity.NodeID(a))
	}
	for _, b := range cfg.BlockList {
		policy.AddBlock(identity.NodeID(b))
	}
	cacheDir := filepath.Join(dataDir, "cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return err
	}

	catalogSvc := catalog.NewService(store, policy, catalog.NewRequests(), cfg.SharedFolders)
	if err := catalogSvc.LoadApprovals(); err != nil {
		return err
	}

	// Drop anything no longer shared before peers can reach the library, then index
	// in the background: hashing a large library takes far too long to wait for.
	scanner := library.NewScanner(store, library.FFProbe{}, cfg.SharedFolders).
		SetThumbnailer(cacheDir, library.FFThumbnailer{}).
		OnChange(node.LibraryChanged)
	if err := scanner.Prune(); err != nil {
		return err
	}
	engine := media.NewEngine(store, media.ExecRunner{}, cacheDir)
	defer engine.Close()
	go engine.RunEviction(int64(cfg.CacheMaxGB*(1<<30)), cacheIdleTTL)
	node.SetCatalog(catalogSvc)
	node.SetIndexer(scanner)
	mediaSvc := media.NewService(engine, policy)
	node.SetMedia(mediaSvc)

	if len(cfg.SharedFolders) > 0 {
		fmt.Printf("Library: indexing %v in the background\n", cfg.SharedFolders)
		watching := make(chan struct{})
		go func() {
			defer close(watching)
			if werr := scanner.Watch(ctx); werr != nil && ctx.Err() == nil {
				slog.Warn("library watch stopped", "err", werr)
			}
		}()
		defer func() { cancel(); <-watching }() // before the store closes
	}

	p.mu.Lock()
	p.run = time.Now().UnixNano() / 1000 // microseconds fit a JavaScript number
	p.node, p.media, p.folders, p.restart = node, mediaSvc, cfg.SharedFolders, cancel
	p.mu.Unlock()

	br := bridge.New(node, p.token)
	br.SetControl(node)
	br.SetEvents(node.Events())
	br.SetBootstrap(string(id.NodeID()), cfg.DisplayName)
	br.SetPartyHandler(node.PartyWS())
	if err := p.serve(br); err != nil {
		return err
	}
	defer br.Close()

	// The bare URL is enough: the served page injects window.__P2P__ (carrying the
	// token) same-origin, so the token stays out of browser history. The
	// ?token= URL is the dev fallback for `nuxt dev` proxy mode; print it.
	fmt.Println("UI ready:", br.BaseURL())
	fmt.Println("Dev URL (nuxt dev):", br.BaseURL()+"/?token="+p.token)
	<-ctx.Done() // serve until interrupted; the deferred closes then clean up
	slog.Info("stopping")
	return nil
}

// runSetup serves the first-run screen until it has written the config file or the
// program quits. The Node then takes over the same address, and with it the open page.
func (p *program) runSetup() error {
	done := make(chan struct{})
	br := bridge.New(nil, p.token)
	br.SetBootstrap(string(p.id.NodeID()), p.nameOverride)
	br.SetSetup(func(ctx context.Context, req bridge.SetupRequest) error {
		if err := app.Setup(ctx, p.id, p.configPath, req); err != nil {
			return err
		}
		close(done) // once only: Setup refuses to write the file twice
		return nil
	})
	if err := p.serve(br); err != nil {
		return err
	}
	fmt.Println("Setup needed, open:", br.BaseURL())
	select {
	case <-p.ctx.Done():
	case <-done:
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = br.Shutdown(stopCtx) // lets the page receive its answer
	return br.Close()
}

// useBundledTools puts the ffmpeg that ships next to the program, if any, first.
func useBundledTools() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Join(filepath.Dir(exe), "ffmpeg")
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
}

// canShare reports whether the tools for indexing and streaming are installed.
func canShare() bool {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			return false
		}
	}
	return true
}

// logToFile sends logs and crashes to path, replacing the previous run's.
func logToFile(path string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(f, nil)))
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
}

// openBrowser opens url in the default browser (best-effort).
func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func fatal(err error) {
	slog.Error("node failed", "err", err)
	if windowed != "" {
		showError(err.Error())
	}
	os.Exit(1)
}
