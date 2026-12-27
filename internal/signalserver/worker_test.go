package signalserver_test

import (
	"crypto/rand"
	"os"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/signaling"
	"github.com/stretchr/testify/require"
)

// Behaviour specific to the Cloudflare server (worker/).

func workerURL(t *testing.T, room string) string {
	t.Helper()
	base := os.Getenv("SIGNALING_WORKER_URL")
	if base == "" {
		t.Skip("needs the Worker; run make worker-test")
	}
	return base + "/ws?room=" + room + rand.Text()
}

func readType(t *testing.T, conn *websocket.Conn, want signaling.MsgType, within time.Duration) any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(within))
	for {
		_, raw, err := conn.ReadMessage()
		require.NoError(t, err, "waiting for %s", want)
		if typ, msg, err := signaling.Unmarshal(raw); err == nil && typ == want {
			return msg
		}
	}
}

// A client that vanishes without closing must not stay online forever, and one
// that only pings must not be dropped.
func TestWorkerDropsSilentClients(t *testing.T) {
	url := workerURL(t, "fast-")
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	alive, _ := dialAndRegister(t, url, idA, "alive")
	defer alive.Close()
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for alive.WriteMessage(websocket.TextMessage, []byte(signaling.Ping)) == nil {
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	}()
	silent, _ := dialAndRegister(t, url, idB, "silent")
	defer silent.Close()
	unregistered, _, err := websocket.DefaultDialer.Dial(url, nil)
	require.NoError(t, err)
	defer unregistered.Close()

	leave := readType(t, alive, signaling.TypePresenceLeave, 5*time.Second)
	require.Equal(t, string(idB.NodeID()), leave.(*signaling.PresenceLeave).NodeID)
	requireDropped(t, silent)
	requireDropped(t, unregistered)

	time.Sleep(2 * time.Second) // well past the limit for silence
	close(stop)
	<-stopped
	out, _ := signaling.Marshal(signaling.Relay{To: string(idA.NodeID()), Payload: []byte("me")})
	require.NoError(t, alive.WriteMessage(websocket.TextMessage, out))
	readType(t, alive, signaling.TypeRelay, 2*time.Second)
}

// Idle objects are evicted from memory after about 10 seconds. Connections and
// presence have to survive that.
func TestWorkerSurvivesHibernation(t *testing.T) {
	url := workerURL(t, "sleepy-")
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	a, _ := dialAndRegister(t, url, idA, "a")
	defer a.Close()
	b, _ := dialAndRegister(t, url, idB, "b")
	defer b.Close()
	time.Sleep(13 * time.Second)

	out, _ := signaling.Marshal(signaling.Relay{To: string(idB.NodeID()), Payload: []byte("awake?")})
	require.NoError(t, a.WriteMessage(websocket.TextMessage, out))
	rel := readType(t, b, signaling.TypeRelay, 5*time.Second).(*signaling.Relay)
	require.Equal(t, string(idA.NodeID()), rel.From)
	idC, _ := identity.Generate()
	c, snap := dialAndRegister(t, url, idC, "c")
	defer c.Close()
	require.Len(t, snap.Peers, 2)
}
