// Package signalserver implements the trust-minimized WebRTC signaling server:
// presence tracking and opaque relay routing. It never inspects relay payloads.
package signalserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/signaling"
	"golang.org/x/time/rate"
)

const (
	handshakeTimeout = 10 * time.Second
	writeTimeout     = 10 * time.Second

	maxClientMessage   = 64 * 1024 // a relayed SDP is a few KB
	maxDisplayName     = 64        // runes
	defaultMaxClients  = 1000
	relaysPerSecond    = 20
	relayBurst         = 100
	perClientSendQueue = 256
)

type client struct {
	info signaling.PeerInfo
	send chan []byte
	conn *websocket.Conn
}

// Server tracks online clients and routes relays. Set the exported fields before
// serving.
type Server struct {
	Token      string // when set, clients must send it as a bearer token
	MaxClients int    // open connections, registered or not

	conns    atomic.Int64
	upgrader websocket.Upgrader
	mu       sync.Mutex
	clients  map[string]*client // keyed by NodeID
}

// New constructs an empty Server.
func New() *Server {
	return &Server{
		upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		clients:  make(map[string]*client),

		MaxClients: defaultMaxClients,
	}
}

func (s *Server) authorized(r *http.Request) bool {
	if s.Token == "" {
		return true
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) == 1
}

// HandleWS upgrades and serves one Node connection.
func (s *Server) HandleWS(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	defer s.conns.Add(-1)
	if s.conns.Add(1) > int64(s.MaxClients) {
		http.Error(w, "server full", http.StatusServiceUnavailable)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(maxClientMessage)
	_ = conn.SetReadDeadline(time.Now().Add(handshakeTimeout))

	// 1. Challenge.
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return
	}
	if err := writeMsg(conn, signaling.Challenge{Nonce: nonce}); err != nil {
		return
	}

	// 2. Await Register and verify.
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return
	}
	typ, env, err := signaling.Unmarshal(raw)
	if err != nil || typ != signaling.TypeRegister {
		_ = writeMsg(conn, signaling.Error{Message: "expected register"})
		return
	}
	reg := env.(*signaling.Register)
	if !validRegister(reg, nonce) {
		_ = writeMsg(conn, signaling.Error{Message: "invalid registration"})
		return
	}

	c := &client{
		info: signaling.PeerInfo{NodeID: reg.NodeID, PublicKey: reg.PublicKey, DisplayName: truncate(reg.DisplayName, maxDisplayName)},
		send: make(chan []byte, perClientSendQueue),
		conn: conn,
	}

	// 3. Register: snapshot to this client, join broadcast to others.
	snapshot := s.add(c)
	_ = writeMsg(conn, signaling.PresenceSnapshot{Peers: snapshot})
	s.broadcastExcept(c.info.NodeID, signaling.PresenceJoin{Peer: c.info})
	defer func() {
		if s.remove(c) {
			s.broadcastExcept(c.info.NodeID, signaling.PresenceLeave{NodeID: c.info.NodeID})
		}
	}()

	// 4. Writer goroutine.
	done := make(chan struct{})
	go func() {
		defer conn.Close() // a failed write must also end the read loop
		ping := time.NewTicker(signaling.PingInterval)
		defer ping.Stop()
		for {
			select {
			case <-done:
				return
			case <-ping.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
					return
				}
			case b := <-c.send:
				_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
				if err := conn.WriteMessage(websocket.TextMessage, b); err != nil {
					return
				}
			}
		}
	}()
	defer close(done)

	// 5. Read loop: only Relay is accepted post-register.
	extend := func(string) error { return conn.SetReadDeadline(time.Now().Add(signaling.ReadTimeout)) }
	_ = extend("")
	conn.SetPongHandler(extend)
	limiter := rate.NewLimiter(relaysPerSecond, relayBurst)
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = extend("")
		if !limiter.Allow() {
			slog.Warn("disconnecting client: too many messages", "node", c.info.NodeID)
			return
		}
		typ, env, err := signaling.Unmarshal(raw)
		if err != nil {
			continue
		}
		if typ != signaling.TypeRelay {
			continue
		}
		rel := env.(*signaling.Relay)
		rel.From = c.info.NodeID // server authoritatively stamps the sender
		s.routeRelay(*rel)
	}
}

func truncate(s string, maxRunes int) string {
	if r := []rune(s); len(r) > maxRunes {
		return string(r[:maxRunes])
	}
	return s
}

func validRegister(reg *signaling.Register, nonce []byte) bool {
	pub := ed25519.PublicKey(reg.PublicKey)
	if len(pub) != ed25519.PublicKeySize {
		return false
	}
	if identity.NodeIDFromPublicKey(pub) != identity.NodeID(reg.NodeID) {
		return false
	}
	return identity.Verify(pub, identity.DomainRegister, nonce, reg.Signature)
}

func (s *Server) add(c *client) []signaling.PeerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A new connection for the same identity supersedes the old one: close the
	// prior connection so its read loop exits and cleans up.
	if prior, ok := s.clients[c.info.NodeID]; ok {
		_ = prior.conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(signaling.CloseSuperseded, "superseded"), time.Now().Add(time.Second))
		prior.conn.Close()
	}
	others := make([]signaling.PeerInfo, 0, len(s.clients))
	for _, existing := range s.clients {
		if existing.info.NodeID == c.info.NodeID {
			continue // skip the superseded prior
		}
		others = append(others, existing.info)
	}
	s.clients[c.info.NodeID] = c
	return others
}

func (s *Server) remove(c *client) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clients[c.info.NodeID] == c {
		delete(s.clients, c.info.NodeID)
		return true
	}
	return false
}

func (s *Server) broadcastExcept(exceptNodeID string, msg any) {
	b, err := signaling.Marshal(msg)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.clients {
		if id == exceptNodeID {
			continue
		}
		// Non-blocking: safe under the lock. A client that misses a presence update
		// would show stale peers forever, so disconnect it; it gets a fresh snapshot
		// when it reconnects.
		select {
		case c.send <- b:
		default:
			slog.Warn("disconnecting slow client", "node", id)
			c.conn.Close()
		}
	}
}

func (s *Server) routeRelay(rel signaling.Relay) {
	b, err := signaling.Marshal(rel)
	if err != nil {
		return
	}
	s.mu.Lock()
	target, ok := s.clients[rel.To]
	s.mu.Unlock()
	if !ok {
		return
	}
	// Relay delivery is best-effort (no ack); the sender relies on WebRTC/ICE timeouts.
	select {
	case target.send <- b:
	default:
		slog.Warn("dropping relay to slow client", "node", rel.To)
	}
}

func writeMsg(conn *websocket.Conn, msg any) error {
	b, err := signaling.Marshal(msg)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return conn.WriteMessage(websocket.TextMessage, b)
}
