package signalserver_test

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/signaling"
	"github.com/squall-chua/p2p-hls/internal/signalserver"
	"github.com/stretchr/testify/require"
)

// dialAndRegister connects a raw WS client, completes challenge/register, and
// returns the connection plus the first presence snapshot.
func dialAndRegister(t *testing.T, wsURL string, id *identity.Identity, name string) (*websocket.Conn, *signaling.PresenceSnapshot) {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)

	_, msg, err := conn.ReadMessage()
	require.NoError(t, err)
	typ, env, err := signaling.Unmarshal(msg)
	require.NoError(t, err)
	require.Equal(t, signaling.TypeChallenge, typ)
	ch := env.(*signaling.Challenge)

	reg, err := signaling.Marshal(signaling.Register{
		NodeID:      string(id.NodeID()),
		PublicKey:   id.PublicKey(),
		DisplayName: name,
		Signature:   id.Sign(identity.DomainRegister, ch.Nonce),
	})
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, reg))

	_, msg, err = conn.ReadMessage()
	require.NoError(t, err)
	typ, env, err = signaling.Unmarshal(msg)
	require.NoError(t, err)
	require.Equal(t, signaling.TypePresenceSnapshot, typ)
	return conn, env.(*signaling.PresenceSnapshot)
}

func newServer(t *testing.T) string {
	t.Helper()
	if base := os.Getenv("SIGNALING_WORKER_URL"); base != "" { // see make worker-test
		return base + "/ws?room=" + rand.Text()
	}
	srv := httptest.NewServer(http.HandlerFunc(signalserver.New().HandleWS))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
}

func TestRegisterThenPresenceJoinSeenByExistingPeer(t *testing.T) {
	wsURL := newServer(t)
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()

	connA, snapA := dialAndRegister(t, wsURL, idA, "alice")
	require.Empty(t, snapA.Peers, "first peer sees nobody")

	_, snapB := dialAndRegister(t, wsURL, idB, "bob")
	require.Len(t, snapB.Peers, 1)
	require.Equal(t, string(idA.NodeID()), snapB.Peers[0].NodeID)

	// A should receive a PresenceJoin for B.
	connA.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := connA.ReadMessage()
	require.NoError(t, err)
	typ, env, err := signaling.Unmarshal(msg)
	require.NoError(t, err)
	require.Equal(t, signaling.TypePresenceJoin, typ)
	require.Equal(t, string(idB.NodeID()), env.(*signaling.PresenceJoin).Peer.NodeID)
}

func TestRelayForwardsPayloadWithFromSet(t *testing.T) {
	wsURL := newServer(t)
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	connA, _ := dialAndRegister(t, wsURL, idA, "alice")
	connB, _ := dialAndRegister(t, wsURL, idB, "bob")

	out, err := signaling.Marshal(signaling.Relay{
		To:      string(idB.NodeID()),
		Payload: []byte("ping-payload"),
	})
	require.NoError(t, err)
	require.NoError(t, connA.WriteMessage(websocket.TextMessage, out))

	connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, msg, err := connB.ReadMessage()
		require.NoError(t, err)
		typ, env, err := signaling.Unmarshal(msg)
		require.NoError(t, err)
		if typ == signaling.TypeRelay {
			r := env.(*signaling.Relay)
			require.Equal(t, string(idA.NodeID()), r.From)
			require.Equal(t, []byte("ping-payload"), r.Payload)
			return
		}
	}
}

func TestPresenceLeaveBroadcastOnDisconnect(t *testing.T) {
	wsURL := newServer(t)
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()

	connA, _ := dialAndRegister(t, wsURL, idA, "alice")
	connB, _ := dialAndRegister(t, wsURL, idB, "bob")

	connA.Close() // A disconnects

	connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, msg, err := connB.ReadMessage()
		require.NoError(t, err)
		typ, env, err := signaling.Unmarshal(msg)
		require.NoError(t, err)
		if typ == signaling.TypePresenceLeave {
			require.Equal(t, string(idA.NodeID()), env.(*signaling.PresenceLeave).NodeID)
			return
		}
	}
}

func TestRegisterRejectsBadSignature(t *testing.T) {
	wsURL := newServer(t)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	_, _, err = conn.ReadMessage() // challenge
	require.NoError(t, err)
	id, _ := identity.Generate()
	reg, _ := signaling.Marshal(signaling.Register{
		NodeID:      string(id.NodeID()),
		PublicKey:   id.PublicKey(),
		DisplayName: "mallory",
		Signature:   []byte("not-a-valid-signature"),
	})
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, reg))
	_, msg, err := conn.ReadMessage()
	require.NoError(t, err)
	typ, _, err := signaling.Unmarshal(msg)
	require.NoError(t, err)
	require.Equal(t, signaling.TypeError, typ)
}

func TestTokenRequiredWhenSet(t *testing.T) {
	if os.Getenv("SIGNALING_WORKER_URL") != "" {
		t.Skip("the Worker checks membership instead; see TestWorkerMembership")
	}
	s := signalserver.New()
	s.Token = "s3cret"
	srv := httptest.NewServer(http.HandlerFunc(s.HandleWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	for tok, want := range map[string]int{"": 401, "wrong": 401, "s3cret": 101} {
		conn, resp, _ := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + tok}})
		require.Equal(t, want, resp.StatusCode, "token %q", tok)
		if conn != nil {
			conn.Close()
		}
	}
}

func TestMaxClientsCountsUnregisteredConnections(t *testing.T) {
	s := signalserver.New()
	s.MaxClients = 1
	srv := httptest.NewServer(http.HandlerFunc(s.HandleWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	if base := os.Getenv("SIGNALING_WORKER_URL"); base != "" {
		wsURL = base + "/ws?room=max1-" + rand.Text()
	}
	first, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.Error(t, err)
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	first.Close()
	require.Eventually(t, func() bool {
		c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err == nil {
			c.Close()
		}
		return err == nil
	}, 2*time.Second, 20*time.Millisecond, "a closed connection frees its slot")
}

func requireDropped(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			require.NotContains(t, err.Error(), "i/o timeout", "server should have dropped the connection")
			return
		}
	}
}

func TestOversizeMessageAndFloodAreDisconnected(t *testing.T) {
	wsURL := newServer(t)
	idA, _ := identity.Generate()
	big, _ := dialAndRegister(t, wsURL, idA, "big")
	_ = big.WriteMessage(websocket.TextMessage, make([]byte, 65*1024))
	requireDropped(t, big)

	idB, _ := identity.Generate()
	flood, _ := dialAndRegister(t, wsURL, idB, "flood")
	for i := 0; i < 500; i++ {
		if flood.WriteMessage(websocket.TextMessage, []byte("{}")) != nil {
			break
		}
	}
	requireDropped(t, flood)
}

// A valid signature from your own key must not let you register as someone else.
func TestRegisterRejectsAnotherNodesID(t *testing.T) {
	conn, _, err := websocket.DefaultDialer.Dial(newServer(t), nil)
	require.NoError(t, err)
	defer conn.Close()
	_, raw, err := conn.ReadMessage()
	require.NoError(t, err)
	_, env, err := signaling.Unmarshal(raw)
	require.NoError(t, err)
	mallory, _ := identity.Generate()
	victim, _ := identity.Generate()
	reg, _ := signaling.Marshal(signaling.Register{
		NodeID:    string(victim.NodeID()),
		PublicKey: mallory.PublicKey(),
		Signature: mallory.Sign(identity.DomainRegister, env.(*signaling.Challenge).Nonce),
	})
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, reg))
	_, raw, err = conn.ReadMessage()
	require.NoError(t, err)
	typ, _, err := signaling.Unmarshal(raw)
	require.NoError(t, err)
	require.Equal(t, signaling.TypeError, typ)
}
