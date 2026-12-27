// Package bridge runs the loopback HTTP server that hls.js plays from, pulling
// media over P2P sessions and hiding the P2P layer from the player.
package bridge

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/squall-chua/p2p-hls/internal/identity"
)

// Streamer fetches playlists and segments from a remote Host session.
type Streamer interface {
	Playlist(ctx context.Context, host identity.NodeID, contentID, name string) (data []byte, contentType string, err error)
	Segment(ctx context.Context, host identity.NodeID, contentID, name string) (data []byte, contentType string, err error)
	Thumbnail(ctx context.Context, host identity.NodeID, contentID string) (data []byte, contentType string, err error)
}

// Bridge is the loopback HTTP server.
type Bridge struct {
	streamer Streamer
	token    string
	srv      *http.Server
	ln       net.Listener

	mu           sync.Mutex
	partyHandler func(*websocket.Conn)
	upgrader     websocket.Upgrader
	control      Control
	events       Subscriber
	selfNodeID   string
	selfName     string
	shell        Shell
	setup        func(context.Context, SetupRequest) error // set only during first run
}

// New constructs a Bridge that requires the given session token.
func New(streamer Streamer, token string) *Bridge {
	b := &Bridge{streamer: streamer, token: token}
	b.upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return b.originOK(r) }}
	return b
}

// Start binds addr (use "127.0.0.1:0" for an ephemeral port) and serves. It
// refuses to bind a non-loopback address so the bridge can never be exposed
// off-host.
func (b *Bridge) Start(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if !isLoopbackHost(host) {
		return fmt.Errorf("bridge: refusing to bind non-loopback address %q", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	b.ln = ln
	mux := http.NewServeMux()
	mux.HandleFunc("/s/", b.handleStream)
	mux.HandleFunc("/party/", b.handleParty)
	mux.HandleFunc("/api/events", b.handleSSE)
	mux.HandleFunc("/api/", b.handleAPI)
	mux.HandleFunc("/", b.handleStatic)
	b.srv = &http.Server{Handler: b.checkHost(mux), ReadHeaderTimeout: 10 * time.Second}
	go b.srv.Serve(ln)
	return nil
}

// checkHost rejects requests addressed to a non-loopback name. Without it, a web
// page could point its own domain at 127.0.0.1 (DNS rebinding) and read the
// session token out of the served page as a same-origin request.
func (b *Bridge) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if !isLoopbackHost(strings.Trim(host, "[]")) {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHost reports whether host resolves to the loopback interface.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// BaseURL returns the http://127.0.0.1:PORT base.
func (b *Bridge) BaseURL() string { return "http://" + b.ln.Addr().String() }

// Shutdown stops the server after letting requests in progress finish.
func (b *Bridge) Shutdown(ctx context.Context) error { return b.srv.Shutdown(ctx) }

// Close stops the server.
func (b *Bridge) Close() error { return b.srv.Close() }

// handleStream serves /s/{token}/{node}/{cid}/{name}.
func (b *Bridge) handleStream(w http.ResponseWriter, r *http.Request) {
	if !b.originOK(r) {
		http.Error(w, "bad origin", http.StatusForbidden)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/s/"), "/", 4)
	if len(parts) != 4 {
		http.NotFound(w, r)
		return
	}
	token, node, cid, name := parts[0], parts[1], parts[2], parts[3]
	if token != b.token || b.streamer == nil { // no streamer during first run
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	var (
		data []byte
		ct   string
		err  error
	)
	switch {
	case name == "thumb.jpg":
		data, ct, err = b.streamer.Thumbnail(r.Context(), identity.NodeID(node), cid)
	case strings.HasSuffix(name, ".m3u8"):
		data, ct, err = b.streamer.Playlist(r.Context(), identity.NodeID(node), cid, name)
	default:
		data, ct, err = b.streamer.Segment(r.Context(), identity.NodeID(node), cid, name)
	}
	if err != nil {
		http.Error(w, err.Error(), statusForErr(err))
		return
	}
	// The remote Host picks ct for playlists; never let it make this origin serve HTML.
	if strings.HasSuffix(name, ".m3u8") {
		ct = "application/vnd.apple.mpegurl"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", ct)
	_, _ = w.Write(data)
}

// originOK allows same-origin/no-origin requests (the embedded UI is same-origin).
func (b *Bridge) originOK(r *http.Request) bool {
	port := ""
	if b.ln != nil {
		_, port, _ = net.SplitHostPort(b.ln.Addr().String())
	}
	return originAllowed(r.Header.Get("Origin"), port)
}

// originAllowed reports whether origin is an exact loopback origin bound to port.
// An empty origin is allowed (hls.js segment/playlist fetches are same-origin and
// send no Origin header). Host is matched exactly against the loopback set so a
// spoof like http://127.0.0.1.evil.com is rejected.
func originAllowed(origin, port string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || !isLoopbackHost(u.Hostname()) {
		return false
	}
	return port == "" || u.Port() == port
}
