// Command signal-server runs the trust-minimized WebRTC signaling server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/squall-chua/p2p-hls/internal/signalserver"
)

var version = "dev" // set with -ldflags "-X main.version=..."

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	maxClients := flag.Int("max-clients", 1000, "maximum open connections")
	tlsCert := flag.String("tls-cert", "", "TLS certificate file (omit when a reverse proxy terminates TLS)")
	tlsKey := flag.String("tls-key", "", "TLS key file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		slog.Error("-tls-cert and -tls-key must be set together")
		os.Exit(2)
	}

	srv := signalserver.New()
	srv.MaxClients = *maxClients
	srv.Token = os.Getenv("SIGNAL_TOKEN") // env, not a flag, so it stays out of `ps`

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", srv.HandleWS)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	hs := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		// Shutdown ignores upgraded WebSockets; they drop at exit and clients reconnect.
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()

	slog.Info("signaling server listening", "addr", *addr, "version", version, "token_required", srv.Token != "", "tls", *tlsCert != "")
	var err error
	if *tlsCert != "" {
		err = hs.ListenAndServeTLS(*tlsCert, *tlsKey)
	} else {
		err = hs.ListenAndServe()
	}
	if !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server exited", "err", err)
		os.Exit(1)
	}
}
