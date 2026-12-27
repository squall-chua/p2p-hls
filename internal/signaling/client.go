package signaling

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/squall-chua/p2p-hls/internal/identity"
)

// CloseSuperseded is the WebSocket close code the server uses when a newer
// connection registered with the same identity. The older client must not
// reconnect, or the two would evict each other forever.
const CloseSuperseded = 4001

// CloseRemoved is the close code for a Node an admin removed from the group.
const CloseRemoved = 4003

// Ping is what a client sends every PingInterval so that servers unable to send
// WebSocket pings can tell it is alive. The Cloudflare one (worker/) answers these
// exact bytes without waking up; the Go one ignores them and pings by itself.
const Ping = `{"type":"ping"}`

// PingInterval is how often each side pings; either gives up on a connection that
// has been silent for ReadTimeout.
const (
	PingInterval = 25 * time.Second
	ReadTimeout  = 60 * time.Second
	writeTimeout = 10 * time.Second
	dialTimeout  = 15 * time.Second

	maxServerMessage = 8 << 20 // the presence snapshot is the largest message
	maxBackoff       = 30 * time.Second
)

var clientPingInterval = PingInterval // shortened in tests

// ErrOffline is returned while the signaling connection is down.
var ErrOffline = errors.New("signaling: not connected")

// ErrBadToken means the server refused the access token.
var ErrBadToken = errors.New("signaling server rejected the access token (check signaling_token)")

// ErrNotMember means the server doesn't know this Node and the invite it brought,
// if any, was already used or has expired. The Client stops trying.
var ErrNotMember = errors.New("not a member of this group")

// ErrNoSuchGroup means there is no signaling at this address. Servers from before
// there were groups answer like this too.
var ErrNoSuchGroup = errors.New("no signaling server at this address")

// ErrSuperseded means another running Node took over this identity.
var ErrSuperseded = errors.New("signaling: another node is running with this identity")

// Client is a Node's connection to the signaling server. It reconnects by
// itself until Close.
type Client struct {
	url         string
	token       string
	id          *identity.Identity
	displayName string

	relays chan Relay
	done   chan struct{}
	ctx    context.Context // cancelled by Close; bounds reconnect attempts
	cancel context.CancelFunc

	mu        sync.RWMutex
	conn      *websocket.Conn // nil while disconnected
	peers     map[string]PeerInfo
	err       error // why conn is nil
	role      string
	group     string
	onRemoved func(identity.NodeID)
	adminID   uint64
	pending   map[uint64]chan AdminResponse // admin requests awaiting an answer
	writeMu   sync.Mutex
	closeOnce sync.Once

	OnPresenceChange func() // optional; fired (outside the lock) on any presence change
}

// SetOnPresenceChange installs the presence-change callback. Guarded by c.mu
// because the read loop is already running and reads the field under the lock.
func (c *Client) SetOnPresenceChange(fn func()) {
	c.mu.Lock()
	c.OnPresenceChange = fn
	c.mu.Unlock()
}

func newClient(url string, id *identity.Identity, displayName, token string) *Client {
	c := &Client{
		url:         url,
		token:       token,
		id:          id,
		displayName: displayName,
		relays:      make(chan Relay, 32),
		done:        make(chan struct{}),
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	return c
}

// Dial connects, completes challenge/register, and keeps the connection up until
// Close. token is the server's access token, or "" if it doesn't require one.
func Dial(ctx context.Context, url string, id *identity.Identity, displayName, token string) (*Client, error) {
	c := newClient(url, id, displayName, token)
	conn, err := c.connect(ctx)
	if err != nil {
		c.cancel()
		return nil, err
	}
	go c.run(conn)
	return c, nil
}

// Open is Dial for a client that should exist even while the server can't be
// reached: if connecting fails within ctx, it keeps trying in the background.
func Open(ctx context.Context, url string, id *identity.Identity, displayName, token string) *Client {
	c := newClient(url, id, displayName, token)
	conn, err := c.connect(ctx)
	if err != nil {
		slog.Warn("can't connect to signaling; retrying in the background", "err", err)
		c.err = err
	}
	go c.run(conn)
	return c
}

// SetOnRemoved installs a callback for Nodes that an admin removed from the group.
func (c *Client) SetOnRemoved(fn func(identity.NodeID)) {
	c.mu.Lock()
	c.onRemoved = fn
	c.mu.Unlock()
}

// Role returns this Node's role as of the last connection: RoleAdmin, RoleMember,
// or "" if the server doesn't keep a member list.
func (c *Client) Role() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.role
}

// Group returns the group's name as of the last connection, or "" if it has none.
func (c *Client) Group() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.group
}

// Admin asks the server to perform an action reserved for admins.
func (c *Client) Admin(ctx context.Context, action AdminAction, nodeID identity.NodeID) (AdminResponse, error) {
	return c.admin(ctx, AdminRequest{Action: action, NodeID: string(nodeID)})
}

// SetGroupName names the group. Only admins may.
func (c *Client) SetGroupName(ctx context.Context, name string) error {
	_, err := c.admin(ctx, AdminRequest{Action: ActionSetGroupName, Name: name})
	return err
}

func (c *Client) admin(ctx context.Context, req AdminRequest) (AdminResponse, error) {
	reply := make(chan AdminResponse, 1)
	c.mu.Lock()
	conn := c.conn
	if conn == nil {
		c.mu.Unlock()
		return AdminResponse{}, ErrOffline
	}
	c.adminID++
	id := c.adminID
	req.ID = id
	if c.pending == nil {
		c.pending = make(map[uint64]chan AdminResponse)
	}
	c.pending[id] = reply
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	b, err := Marshal(req)
	if err != nil {
		return AdminResponse{}, err
	}
	if err := c.write(conn, b); err != nil {
		return AdminResponse{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	select {
	case resp := <-reply:
		if resp.Error != "" {
			return resp, errors.New(resp.Error)
		}
		return resp, nil
	case <-ctx.Done():
		return AdminResponse{}, fmt.Errorf("signaling server didn't answer: %w", ctx.Err())
	}
}

// Err returns nil while connected, otherwise the reason for being offline.
func (c *Client) Err() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.err
}

// connect dials and registers, then publishes the connection and its snapshot.
func (c *Client) connect(ctx context.Context) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var header http.Header
	if c.token != "" {
		header = http.Header{"Authorization": {"Bearer " + c.token}}
	}
	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, c.url, header)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return nil, ErrBadToken
		}
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, ErrNoSuchGroup
		}
		return nil, fmt.Errorf("dial signaling: %w", err)
	}
	peers, snap, err := c.register(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done: // Close ran while we were dialing
		conn.Close()
		return nil, ErrOffline
	default:
	}
	c.conn, c.peers, c.role, c.group, c.err = conn, peers, snap.Role, snap.Group, nil
	return conn, nil
}

// register answers the server's challenge and returns the presence snapshot,
// with its peers by Node ID.
func (c *Client) register(conn *websocket.Conn) (map[string]PeerInfo, *PresenceSnapshot, error) {
	conn.SetReadLimit(maxServerMessage)
	_ = conn.SetReadDeadline(time.Now().Add(dialTimeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return nil, nil, fmt.Errorf("read challenge: %w", err)
	}
	typ, env, err := Unmarshal(raw)
	if err != nil || typ != TypeChallenge {
		return nil, nil, fmt.Errorf("expected challenge, got %q", typ)
	}
	reg, err := Marshal(Register{
		NodeID:      string(c.id.NodeID()),
		PublicKey:   c.id.PublicKey(),
		DisplayName: c.displayName,
		Signature:   c.id.Sign(identity.DomainRegister, env.(*Challenge).Nonce),
	})
	if err != nil {
		return nil, nil, err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := conn.WriteMessage(websocket.TextMessage, reg); err != nil {
		return nil, nil, err
	}
	_, raw, err = conn.ReadMessage()
	if err != nil {
		return nil, nil, fmt.Errorf("read snapshot: %w", err)
	}
	typ, env, err = Unmarshal(raw)
	if err == nil && typ == TypeError {
		if e := env.(*Error); e.Code != CodeNotMember {
			return nil, nil, fmt.Errorf("signaling server: %s", e.Message)
		}
		return nil, nil, ErrNotMember
	}
	if err != nil || typ != TypePresenceSnapshot {
		return nil, nil, fmt.Errorf("expected snapshot, got %q", typ)
	}
	peers := make(map[string]PeerInfo)
	snap := env.(*PresenceSnapshot)
	for _, p := range snap.Peers {
		peers[p.NodeID] = p
	}
	return peers, snap, nil
}

// run owns the connection: it reads until the connection drops, then reconnects
// with jittered backoff until Close. A nil conn means not connected yet.
func (c *Client) run(conn *websocket.Conn) {
	defer close(c.relays)
	for {
		if conn == nil {
			if conn = c.reconnect(); conn == nil {
				return
			}
			slog.Info("signaling connected")
			c.notify()
		}
		err := c.readLoop(conn)
		conn.Close()
		if websocket.IsCloseError(err, CloseSuperseded) {
			err = ErrSuperseded
		}
		if websocket.IsCloseError(err, CloseRemoved) {
			err = ErrNotMember
		}
		c.mu.Lock()
		c.conn, c.err = nil, err
		c.peers = nil // presence is unknown while offline
		c.mu.Unlock()
		if c.ctx.Err() != nil {
			return
		}
		c.notify()
		if err == ErrSuperseded {
			slog.Error("signaling: another node is running with this identity; staying offline. Use a separate --config-dir per node and restart")
			return
		}
		if err == ErrNotMember {
			slog.Error("signaling: an admin removed this node from the group")
			return
		}
		slog.Warn("signaling connection lost; reconnecting", "err", err)
		conn = nil
	}
}

func (c *Client) reconnect() *websocket.Conn {
	for backoff := 500 * time.Millisecond; ; backoff = min(backoff*2, maxBackoff) {
		// Jitter spreads out a whole network reconnecting after a server restart.
		select {
		case <-c.ctx.Done():
			return nil
		case <-time.After(backoff/2 + rand.N(backoff/2)):
		}
		conn, err := c.connect(c.ctx)
		if err == nil {
			return conn
		}
		slog.Debug("signaling reconnect failed", "err", err)
		c.mu.Lock()
		changed := c.err == nil || c.err.Error() != err.Error()
		c.err = err
		c.mu.Unlock()
		if changed {
			c.notify()
		}
		if err == ErrNotMember {
			slog.Error("signaling: this node isn't in the group; it needs a new invite")
			return nil
		}
	}
}

func (c *Client) notify() {
	c.mu.RLock()
	cb := c.OnPresenceChange
	c.mu.RUnlock()
	if cb != nil {
		cb()
	}
}

func (c *Client) readLoop(conn *websocket.Conn) error {
	extend := func() { _ = conn.SetReadDeadline(time.Now().Add(ReadTimeout)) }
	extend()
	conn.SetPingHandler(func(data string) error {
		extend()
		_ = conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(writeTimeout))
		return nil // a failed pong surfaces as a read error soon enough
	})
	stop := make(chan struct{})
	defer close(stop)
	go c.pingLoop(conn, stop)
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		extend()
		typ, env, err := Unmarshal(raw)
		if err != nil {
			continue
		}
		switch typ {
		case TypePresenceJoin:
			p := env.(*PresenceJoin).Peer
			c.mu.Lock()
			c.peers[p.NodeID] = p
			c.mu.Unlock()
			c.notify()
		case TypePresenceLeave:
			c.mu.Lock()
			leave := env.(*PresenceLeave)
			delete(c.peers, leave.NodeID)
			onRemoved := c.onRemoved
			c.mu.Unlock()
			c.notify()
			if leave.Removed && onRemoved != nil {
				onRemoved(identity.NodeID(leave.NodeID))
			}
		case TypeAdminResponse:
			resp := *env.(*AdminResponse)
			c.mu.Lock()
			if reply, ok := c.pending[resp.ID]; ok {
				delete(c.pending, resp.ID)
				reply <- resp // buffered
			}
			c.mu.Unlock()
		case TypeRelay:
			select {
			case c.relays <- *env.(*Relay):
			case <-c.done:
				return ErrOffline // shutting down; abandon the in-flight relay
			}
		}
	}
}

func (c *Client) pingLoop(conn *websocket.Conn, stop <-chan struct{}) {
	t := time.NewTicker(clientPingInterval)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if c.write(conn, []byte(Ping)) != nil {
				return // the read loop notices the broken connection
			}
		}
	}
}

func (c *Client) write(conn *websocket.Conn, b []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return conn.WriteMessage(websocket.TextMessage, b)
}

// Peers returns a snapshot of currently-online Nodes (empty while disconnected).
func (c *Client) Peers() []PeerInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]PeerInfo, 0, len(c.peers))
	for _, p := range c.peers {
		out = append(out, p)
	}
	return out
}

// Relays delivers incoming relay messages across reconnects. Closed after Close.
func (c *Client) Relays() <-chan Relay { return c.relays }

// SendRelay sends an opaque payload to another Node.
func (c *Client) SendRelay(to identity.NodeID, payload []byte) error {
	b, err := Marshal(Relay{To: string(to), Payload: payload})
	if err != nil {
		return err
	}
	c.mu.RLock()
	conn := c.conn
	c.mu.RUnlock()
	if conn == nil {
		return ErrOffline
	}
	return c.write(conn, b)
}

// Close shuts the connection for good. Safe to call multiple times.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		close(c.done)
		conn := c.conn
		c.mu.Unlock()
		c.cancel()
		if conn != nil {
			conn.Close()
		}
	})
	return nil
}
