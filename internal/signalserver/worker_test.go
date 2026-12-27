package signalserver_test

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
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
	t.Parallel() // mostly waiting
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
	t.Parallel() // mostly waiting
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

func TestWorkerJoinPage(t *testing.T) {
	base := os.Getenv("SIGNALING_WORKER_URL")
	if base == "" {
		t.Skip("needs the Worker; run make worker-test")
	}
	base = "http" + strings.TrimPrefix(base, "ws")
	for _, path := range []string{"/g/abcdefgh23/join/x", "/g/short/join", "/g/abcdefgh23", "/x"} {
		resp, err := http.Get(base + path)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusNotFound, resp.StatusCode, path)
	}
	resp, err := http.Get(base + "/g/abcdefgh23/join")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, string(body), "Copy invite")
	// The page can read the token, so it must not be able to load or send anything.
	require.Contains(t, resp.Header.Get("Content-Security-Policy"), "default-src 'none'")
}

const ownerKey = "s3cret" // see worker/test/run.sh

func dial(t *testing.T, url string, id *identity.Identity, name, token string) (*signaling.Client, error) {
	t.Helper()
	c, err := signaling.Dial(t.Context(), url, id, name, token)
	if err == nil {
		t.Cleanup(func() { c.Close() })
	}
	return c, err
}

func newInvite(t *testing.T, admin *signaling.Client) string {
	t.Helper()
	resp, err := admin.Admin(t.Context(), signaling.ActionCreateInvite, "")
	require.NoError(t, err)
	require.Len(t, resp.Code, 32)
	return resp.Code
}

func TestWorkerMembership(t *testing.T) {
	url := workerURL(t, "members-")
	owner, _ := identity.Generate()
	bob, _ := identity.Generate()
	carol, _ := identity.Generate()

	for _, token := range []string{"", "junk"} {
		_, err := dial(t, url, bob, "bob", token)
		require.ErrorIs(t, err, signaling.ErrNotMember, "token %q", token)
	}

	first, err := dial(t, url, owner, "olive", ownerKey)
	require.NoError(t, err)
	require.Equal(t, signaling.RoleAdmin, first.Role())
	first.Close()
	admin, err := dial(t, url, owner, "olive", "") // remembered, no key needed
	require.NoError(t, err)
	require.Equal(t, signaling.RoleAdmin, admin.Role())

	code := newInvite(t, admin)
	b, err := dial(t, url, bob, "bob", code)
	require.NoError(t, err)
	require.Equal(t, signaling.RoleMember, b.Role())
	_, err = dial(t, url, carol, "carol", code)
	require.ErrorIs(t, err, signaling.ErrNotMember, "an invite works once")
	b.Close()
	b, err = dial(t, url, bob, "bobby", code)
	require.NoError(t, err, "a member may retry with a used invite")

	require.ErrorContains(t, b.SetGroupName(t.Context(), "mine"), "only an admin")
	for _, action := range []signaling.AdminAction{signaling.ActionCreateInvite, signaling.ActionListMembers, signaling.ActionCancelInvites, signaling.ActionRemoveMember} {
		_, err := b.Admin(t.Context(), action, owner.NodeID())
		require.ErrorContains(t, err, "only an admin", action)
	}

	code = newInvite(t, admin)
	list, err := admin.Admin(t.Context(), signaling.ActionListMembers, "")
	require.NoError(t, err)
	require.Equal(t, 1, list.PendingInvites)
	require.Len(t, list.Members, 2)
	require.Equal(t, string(bob.NodeID()), list.Members[1].NodeID)
	require.Equal(t, "bobby", list.Members[1].DisplayName, "names follow the member")
	require.Equal(t, signaling.RoleMember, list.Members[1].Role)

	_, err = admin.Admin(t.Context(), signaling.ActionCancelInvites, "")
	require.NoError(t, err)
	_, err = dial(t, url, carol, "carol", code)
	require.ErrorIs(t, err, signaling.ErrNotMember, "cancelled")
}

func TestWorkerRemoveMember(t *testing.T) {
	url := workerURL(t, "members-")
	owner, _ := identity.Generate()
	bob, _ := identity.Generate()
	carol, _ := identity.Generate()
	admin, err := dial(t, url, owner, "olive", ownerKey)
	require.NoError(t, err)
	b, err := dial(t, url, bob, "bob", newInvite(t, admin))
	require.NoError(t, err)
	c, err := dial(t, url, carol, "carol", newInvite(t, admin))
	require.NoError(t, err)
	removed := make(chan identity.NodeID, 1)
	c.SetOnRemoved(func(id identity.NodeID) { removed <- id })

	_, err = admin.Admin(t.Context(), signaling.ActionRemoveMember, owner.NodeID())
	require.ErrorContains(t, err, "yourself")
	_, err = admin.Admin(t.Context(), signaling.ActionRemoveMember, bob.NodeID())
	require.NoError(t, err)

	select {
	case id := <-removed:
		require.Equal(t, bob.NodeID(), id)
	case <-time.After(2 * time.Second):
		t.Fatal("others must learn about it, to drop their direct connections")
	}
	select {
	case _, ok := <-b.Relays():
		require.False(t, ok)
	case <-time.After(3 * time.Second):
		t.Fatal("a removed client must stop")
	}
	require.ErrorIs(t, b.Err(), signaling.ErrNotMember)
	_, err = dial(t, url, bob, "bob", "")
	require.ErrorIs(t, err, signaling.ErrNotMember)
	_, err = dial(t, url, bob, "bob", newInvite(t, admin))
	require.NoError(t, err, "a new invite lets them back in")
}

func TestWorkerInviteRaceAndExpiry(t *testing.T) {
	url := workerURL(t, "members-brief-") // invites last one second
	owner, _ := identity.Generate()
	admin, err := dial(t, url, owner, "olive", ownerKey)
	require.NoError(t, err)

	code := newInvite(t, admin)
	var joined atomic.Int32
	done := make(chan error)
	for range 4 {
		go func() {
			id, _ := identity.Generate()
			c, err := signaling.Dial(context.Background(), url, id, "x", code)
			if err == nil {
				joined.Add(1)
				c.Close()
				err = signaling.ErrNotMember
			}
			done <- err
		}()
	}
	for range 4 {
		require.ErrorIs(t, <-done, signaling.ErrNotMember)
	}
	require.EqualValues(t, 1, joined.Load(), "one invite, one member")

	code = newInvite(t, admin)
	time.Sleep(1200 * time.Millisecond)
	late, _ := identity.Generate()
	_, err = dial(t, url, late, "late", code)
	require.ErrorIs(t, err, signaling.ErrNotMember, "expired")
}

// Anyone on the internet can open a connection. Without registering they must not
// be able to take up the members' places.
func TestWorkerLimitsStrangers(t *testing.T) {
	url := workerURL(t, "members-")
	owner, _ := identity.Generate()
	_, err := dial(t, url, owner, "olive", ownerKey)
	require.NoError(t, err)
	for range 5 {
		conn, _, err := websocket.DefaultDialer.Dial(url, nil)
		require.NoError(t, err)
		defer conn.Close()
	}
	_, resp, err := websocket.DefaultDialer.Dial(url, nil)
	require.Error(t, err)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
}

// Every made-up address gets its own storage, so it has to go again.
func TestWorkerForgetsEmptyGroups(t *testing.T) {
	t.Parallel() // mostly waiting
	stored := func(url string) string {
		resp, err := http.Get("http" + strings.TrimPrefix(url, "ws") + "&stored")
		require.NoError(t, err)
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(b)
	}
	id, _ := identity.Generate()
	made, real := workerURL(t, "members-fast-"), workerURL(t, "members-fast-")
	_, err := dial(t, made, id, "x", "")
	require.ErrorIs(t, err, signaling.ErrNotMember)
	require.Equal(t, "true", stored(made))
	c, err := dial(t, real, id, "x", ownerKey)
	require.NoError(t, err)
	c.Close()
	require.Eventually(t, func() bool { return stored(made) == "false" }, 5*time.Second, 100*time.Millisecond)
	time.Sleep(time.Second)
	c, err = dial(t, real, id, "x", "")
	require.NoError(t, err, "a group with members stays")
	c.Close()
	_, err = dial(t, made, id, "x", ownerKey)
	require.NoError(t, err, "and an empty one can still be started")
}
