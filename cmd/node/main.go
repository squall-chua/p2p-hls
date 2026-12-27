// Command node runs a P2P HLS Node: it connects to signaling and serves the
// loopback browser UI control plane (REST + SSE) from an embedded SPA.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/catalog"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/media"
)

const cacheIdleTTL = 6 * time.Hour

var version = "dev" // set with -ldflags "-X main.version=..."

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
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			slog.Warn(bin + " not found on PATH; your library can't be indexed or streamed")
		}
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
	fmt.Println("Node ID:", id.NodeID())

	cfg, err := app.LoadConfig(filepath.Join(configDir, "config.toml"))
	if err != nil {
		fatal(err)
	}

	if *name != "" {
		cfg.DisplayName = *name
	}
	// Absolute paths keep the index valid whatever directory we're started from.
	for i, dir := range cfg.SharedFolders {
		if cfg.SharedFolders[i], err = filepath.Abs(dir); err != nil {
			fatal(err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	node, err := app.NewNode(dialCtx, id, cfg.DisplayName, cfg)
	if err != nil {
		fatal(err)
	}
	defer node.Close()

	// Library + catalog + media: make this node serve its own content.
	dataDir := cfg.DataDir
	if dataDir == "" {
		dataDir = configDir
	}
	store, err := library.OpenStore(filepath.Join(dataDir, "library.db"))
	if err != nil {
		fatal(err)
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
		fatal(err)
	}

	catalogSvc := catalog.NewService(store, policy, catalog.NewRequests(), cfg.SharedFolders)
	if err := catalogSvc.LoadApprovals(); err != nil {
		fatal(err)
	}

	// Drop anything no longer shared before peers can reach the library, then index
	// in the background: hashing a large library takes far too long to wait for.
	scanner := library.NewScanner(store, library.FFProbe{}, cfg.SharedFolders).
		SetThumbnailer(cacheDir, library.FFThumbnailer{}).
		OnChange(node.LibraryChanged)
	if err := scanner.Prune(); err != nil {
		fatal(err)
	}
	engine := media.NewEngine(store, media.ExecRunner{}, cacheDir)
	defer engine.Close()
	go engine.RunEviction(int64(cfg.CacheMaxGB*(1<<30)), cacheIdleTTL)
	node.SetCatalog(catalogSvc)
	node.SetMedia(media.NewService(engine, policy))

	if len(cfg.SharedFolders) > 0 {
		fmt.Printf("Library: indexing %v in the background\n", cfg.SharedFolders)
		watching := make(chan struct{})
		go func() {
			defer close(watching)
			if werr := scanner.Watch(ctx); werr != nil && ctx.Err() == nil {
				slog.Warn("library watch stopped", "err", werr)
			}
		}()
		defer func() { stop(); <-watching }() // before the store closes
	}

	token := app.NewToken()
	br := bridge.New(node, token)
	br.SetControl(node)
	br.SetEvents(node.Events())
	br.SetBootstrap(string(id.NodeID()), cfg.DisplayName)
	br.SetPartyHandler(node.PartyWS())
	if err := br.Start(*bridgeAddr); err != nil {
		fatal(err)
	}
	defer br.Close()

	// Open the bare URL: the served page injects window.__P2P__ (carrying the
	// token) same-origin, so the token stays out of browser history. The
	// ?token= URL is the dev fallback for `nuxt dev` proxy mode; print it.
	fmt.Println("UI ready:", br.BaseURL())
	fmt.Println("Dev URL (nuxt dev):", br.BaseURL()+"/?token="+token)
	if !*noOpen {
		_ = openBrowser(br.BaseURL())
	}
	<-ctx.Done() // serve until interrupted; the deferred closes then clean up
	stop()       // a second interrupt kills us immediately
	slog.Info("shutting down")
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
	os.Exit(1)
}
