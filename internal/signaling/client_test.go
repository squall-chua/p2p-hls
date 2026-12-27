package signaling_test

import (
	"context"
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/signaling"
	"github.com/squall-chua/p2p-hls/internal/signalserver"
	"github.com/stretchr/testify/require"
)

func TestClientOnPresenceChangeSettable(t *testing.T) {
	var c signaling.Client
	c.OnPresenceChange = func() {}
	if c.OnPresenceChange == nil {
		t.Fatal("field not wired")
	}
}

func clientServerURL(t *testing.T) string {
	t.Helper()
	if base := os.Getenv("SIGNALING_WORKER_URL"); base != "" { // see make worker-test
		return base + "/ws?room=" + rand.Text()
	}
	srv := httptest.NewServer(http.HandlerFunc(signalserver.New().HandleWS))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
}

// Servers that can't ping rely on the client doing it.
func TestClientPings(t *testing.T) {
	defer signaling.SetClientPingInterval(10 * time.Millisecond)()
	got := make(chan string, 1)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		ch, _ := signaling.Marshal(signaling.Challenge{Nonce: []byte("n")})
		_ = conn.WriteMessage(websocket.TextMessage, ch)
		_, _, _ = conn.ReadMessage() // register
		snap, _ := signaling.Marshal(signaling.PresenceSnapshot{})
		_ = conn.WriteMessage(websocket.TextMessage, snap)
		_, raw, _ := conn.ReadMessage()
		got <- string(raw)
	}))
	defer srv.Close()
	id, _ := identity.Generate()
	c, err := signaling.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), id, "a", "")
	require.NoError(t, err)
	defer c.Close()
	select {
	case raw := <-got:
		require.Equal(t, `{"type":"ping"}`, raw, "worker/src/room.ts matches these exact bytes")
	case <-time.After(2 * time.Second):
		t.Fatal("client never pinged")
	}
}

func TestClientConnectsRegistersAndRelays(t *testing.T) {
	wsURL := clientServerURL(t)
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ca, err := signaling.Dial(ctx, wsURL, idA, "alice", "")
	require.NoError(t, err)
	defer ca.Close()

	cb, err := signaling.Dial(ctx, wsURL, idB, "bob", "")
	require.NoError(t, err)
	defer cb.Close()

	// B should appear in A's presence within a moment.
	require.Eventually(t, func() bool {
		for _, p := range ca.Peers() {
			if p.NodeID == string(idB.NodeID()) {
				return true
			}
		}
		return false
	}, 2*time.Second, 20*time.Millisecond)

	// A relays a payload to B.
	require.NoError(t, ca.SendRelay(idB.NodeID(), []byte("hi-bob")))
	select {
	case rel := <-cb.Relays():
		require.Equal(t, string(idA.NodeID()), rel.From)
		require.Equal(t, []byte("hi-bob"), rel.Payload)
	case <-time.After(2 * time.Second):
		t.Fatal("B never received the relay")
	}
}

func TestRelaysClosesOnDisconnect(t *testing.T) {
	wsURL := clientServerURL(t)
	id, _ := identity.Generate()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := signaling.Dial(ctx, wsURL, id, "alice", "")
	require.NoError(t, err)
	require.NoError(t, c.Close())
	select {
	case _, ok := <-c.Relays():
		require.False(t, ok, "relays channel must be closed after Close()")
	case <-time.After(2 * time.Second):
		t.Fatal("relays channel did not close after Close()")
	}
}

func TestPresenceLeaveRemovesPeer(t *testing.T) {
	wsURL := clientServerURL(t)
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ca, err := signaling.Dial(ctx, wsURL, idA, "alice", "")
	require.NoError(t, err)
	defer ca.Close()
	cb, err := signaling.Dial(ctx, wsURL, idB, "bob", "")
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		for _, p := range ca.Peers() {
			if p.NodeID == string(idB.NodeID()) {
				return true
			}
		}
		return false
	}, 2*time.Second, 20*time.Millisecond)

	require.NoError(t, cb.Close())

	require.Eventually(t, func() bool {
		for _, p := range ca.Peers() {
			if p.NodeID == string(idB.NodeID()) {
				return false
			}
		}
		return true
	}, 2*time.Second, 20*time.Millisecond)
}

func sees(c *signaling.Client, id *identity.Identity) func() bool {
	return func() bool {
		for _, p := range c.Peers() {
			if p.NodeID == string(id.NodeID()) {
				return true
			}
		}
		return false
	}
}

// proxy forwards TCP to target and can cut every live connection, standing in
// for a server restart or a network drop.
type proxy struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func newProxy(t *testing.T, target string) *proxy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &proxy{Listener: l}
	t.Cleanup(func() { l.Close(); p.cut() })
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				in.Close()
				continue
			}
			p.mu.Lock()
			p.conns = append(p.conns, in, out)
			p.mu.Unlock()
			go func() { _, _ = io.Copy(in, out); in.Close() }()
			go func() { _, _ = io.Copy(out, in); out.Close() }()
		}
	}()
	return p
}

func (p *proxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		c.Close()
	}
	p.conns = nil
}

func TestClientReconnectsAfterConnectionDrop(t *testing.T) {
	direct := clientServerURL(t)
	u, err := url.Parse(direct)
	require.NoError(t, err)
	px := newProxy(t, u.Host)
	u.Host = px.Addr().String()
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	ctx := context.Background()

	ca, err := signaling.Dial(ctx, u.String(), idA, "alice", "")
	require.NoError(t, err)
	defer ca.Close()
	cb, err := signaling.Dial(ctx, direct, idB, "bob", "")
	require.NoError(t, err)
	defer cb.Close()
	require.Eventually(t, sees(ca, idB), 2*time.Second, 10*time.Millisecond)

	px.cut()
	require.Eventually(t, func() bool { return !sees(ca, idB)() }, 2*time.Second, time.Millisecond, "presence is cleared while offline")
	require.ErrorIs(t, ca.SendRelay(idB.NodeID(), nil), signaling.ErrOffline)

	require.Eventually(t, sees(ca, idB), 5*time.Second, 10*time.Millisecond, "alice reconnects")
	require.Eventually(t, sees(cb, idA), 5*time.Second, 10*time.Millisecond)
	require.NoError(t, cb.SendRelay(idA.NodeID(), []byte("again")))
	select {
	case rel := <-ca.Relays():
		require.Equal(t, "again", string(rel.Payload))
	case <-time.After(2 * time.Second):
		t.Fatal("relays must keep flowing on the same channel after a reconnect")
	}
}

// Two nodes sharing an identity must not evict each other in a loop.
func TestSupersededClientStaysOffline(t *testing.T) {
	wsURL := clientServerURL(t)
	id, _ := identity.Generate()
	old, err := signaling.Dial(context.Background(), wsURL, id, "old", "")
	require.NoError(t, err)
	defer old.Close()
	cur, err := signaling.Dial(context.Background(), wsURL, id, "new", "")
	require.NoError(t, err)
	defer cur.Close()
	select {
	case _, ok := <-old.Relays():
		require.False(t, ok, "superseded client gives up")
	case <-time.After(3 * time.Second):
		t.Fatal("superseded client kept running")
	}
	require.NoError(t, cur.SendRelay(id.NodeID(), nil), "newer client is unaffected")
}

// A node opened before its server is up must come online by itself.
func TestOpenConnectsOnceServerIsUp(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	id, _ := identity.Generate()
	c := signaling.Open(context.Background(), "ws://"+addr+"/ws", id, "a", "")
	defer c.Close()
	require.Error(t, c.Err())
	changed := make(chan struct{}, 10)
	c.SetOnPresenceChange(func() { changed <- struct{}{} })

	l, err = net.Listen("tcp", addr)
	require.NoError(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(signalserver.New().HandleWS)}
	defer srv.Close()
	go srv.Serve(l)
	require.Eventually(t, func() bool { return c.Err() == nil }, 5*time.Second, 10*time.Millisecond)
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("coming online must notify the UI")
	}
}
