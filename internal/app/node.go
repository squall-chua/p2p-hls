package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/catalog"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/party"
	"github.com/squall-chua/p2p-hls/internal/peer"
	"github.com/squall-chua/p2p-hls/internal/signaling"
	peerv1 "github.com/squall-chua/p2p-hls/proto/peer/v1"
)

// localMedia is the owner-playback subset of the media service (no access policy).
type localMedia interface {
	LocalPlaylist(contentID, name string) ([]byte, string, bool, error)
	LocalSegment(contentID, name string) ([]byte, error)
	LocalThumbnail(contentID string) ([]byte, error)
}

// Node is a running app instance: a signaling client plus its peer sessions.
type Node struct {
	self        *identity.Identity
	displayName string
	inviteURL   func(token string) string
	sharedToken string // of a server without a member list
	client      *signaling.Client
	rtcCfg      webrtc.Configuration
	rtcAPI      *webrtc.API

	mu       sync.Mutex
	sessions map[identity.NodeID]*peer.Session // live or connecting; dead ones remove themselves
	closed   bool
	catalog  *catalog.Service
	media    peer.MediaHandler
	indexer  *library.Scanner
	party    *partyCoordinator
	hub      *hub
	finder   *partyFinder
	stop     context.CancelFunc // ends the background work
}

// relaySignaler adapts the signaling client to peer.Signaler.
type relaySignaler struct {
	client *signaling.Client
}

func (r relaySignaler) SendSignal(to identity.NodeID, s peer.SignedSignal) error {
	payload, err := s.Encode()
	if err != nil {
		return err
	}
	wrapped, err := peer.EncodeRelay(peer.RelayKindSignal, json.RawMessage(payload))
	if err != nil {
		return err
	}
	return r.client.SendRelay(to, wrapped)
}

// firstConnectWait bounds how long an unreachable server holds up startup.
const firstConnectWait = 5 * time.Second

// NewNode connects to signaling and starts routing inbound relays. If the server
// can't be reached the Node starts offline and keeps trying.
func NewNode(ctx context.Context, self *identity.Identity, displayName string, cfg Config) (*Node, error) {
	if err := cfg.checkSignalingURL(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, firstConnectWait)
	defer cancel()
	client := signaling.Open(ctx, cfg.SignalingURL, self, displayName, cfg.SignalingToken)
	rtcCfg := webrtc.Configuration{}
	for _, s := range cfg.STUNServers {
		rtcCfg.ICEServers = append(rtcCfg.ICEServers, webrtc.ICEServer{URLs: []string{s}})
	}
	for _, t := range cfg.TURNServers {
		rtcCfg.ICEServers = append(rtcCfg.ICEServers, webrtc.ICEServer{
			URLs: []string{t.URL}, Username: t.Username, Credential: t.Credential,
		})
	}
	// Give up on a vanished peer after ~15s (pion's default is 30s) so the next
	// request redials instead of hanging on a dead session.
	var se webrtc.SettingEngine
	se.SetICETimeouts(5*time.Second, 10*time.Second, 2*time.Second)
	n := &Node{
		rtcAPI:      webrtc.NewAPI(webrtc.WithSettingEngine(se)),
		self:        self,
		displayName: displayName,
		client:      client,
		inviteURL:   cfg.inviteURL,
		sharedToken: cfg.SignalingToken,
		rtcCfg:      rtcCfg,
		sessions:    make(map[identity.NodeID]*peer.Session),
	}
	n.party = newPartyCoordinator(n, self.NodeID(), party.RealClock(), party.DefaultConfig())
	n.hub = newHub()
	n.party.onAudience = func() { n.hub.publish(Event{Type: "audience"}) }
	n.finder = newPartyFinder()
	n.party.onPartyEnded = func() {
		n.hub.publish(Event{Type: "party-ended"})
		n.finder.lookNow()
	}
	client.SetOnPresenceChange(func() {
		n.rememberNames(n.Presence())
		n.hub.publish(Event{Type: "presence"})
		n.finder.lookNow()
	})
	client.SetOnRemoved(n.dropPeer)
	go n.routeRelays()
	background, stop := context.WithCancel(context.Background())
	n.stop = stop
	go n.watchParties(background)
	return n, nil
}

// dropPeer ends our direct connection to a Node that was removed from the group. It
// can't come back: a new connection needs the signaling server.
func (n *Node) dropPeer(node identity.NodeID) {
	n.mu.Lock()
	s := n.sessions[node]
	n.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func (n *Node) routeRelays() {
	for rel := range n.client.Relays() {
		from := identity.NodeID(rel.From)
		kind, data, err := peer.DecodeRelay(rel.Payload)
		if err != nil {
			continue
		}
		switch kind {
		case peer.RelayKindSignal:
			sig, derr := peer.DecodeSignedSignal(data)
			if derr != nil {
				continue
			}
			n.handleSignal(from, sig)
		case peer.RelayKindSwarmDial:
			// A peer wants us to dial it. We are the lower NodeID for this edge.
			if shouldDial(n.self.NodeID(), from) {
				go func(to identity.NodeID) {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_, _ = n.Dial(ctx, to)
				}(from)
			}
		}
	}
}

// handleSignal routes a verified offer or answer. Answers go to the session that
// made the offer. An offer always means the remote has no usable session with us,
// so it replaces whatever we have, except when both sides dialed at once: then
// the lower NodeID's offer wins on both ends.
func (n *Node) handleSignal(from identity.NodeID, sig peer.SignedSignal) {
	desc, err := peer.VerifySignal(n.self.NodeID(), sig)
	if err != nil || sig.From != string(from) {
		slog.Warn("rejected signal", "from", from, "err", err)
		return
	}
	n.mu.Lock()
	sess := n.sessions[from]
	if desc.Type == webrtc.SDPTypeOffer {
		if sess != nil && sess.Dialing() && shouldDial(n.self.NodeID(), from) {
			n.mu.Unlock()
			return
		}
		old := sess
		if sess, err = n.newSessionLocked(from); err != nil {
			n.mu.Unlock()
			slog.Warn("failed to create session for inbound offer", "from", from, "err", err)
			return
		}
		n.mu.Unlock()
		if old != nil {
			_ = old.Close()
		}
	} else {
		n.mu.Unlock()
		if sess == nil {
			return // answer to a dial we gave up on
		}
	}
	// Answering gathers ICE candidates, which can take seconds; don't hold up
	// signals from other peers meanwhile.
	go func() {
		if err := sess.HandleSignal(sig); err != nil {
			slog.Warn("signal handling failed", "from", from, "err", err)
			if desc.Type == webrtc.SDPTypeOffer {
				_ = sess.Close()
			}
		}
	}()
}

// shouldDial implements the glare rule: the lower NodeID is the initiator.
func shouldDial(self, peer identity.NodeID) bool { return self < peer }

// ensurePeer makes sure a session to node exists, applying glare resolution. If we
// are the lower NodeID we dial; otherwise we send a dial nudge so the peer
// (the lower NodeID) dials us. Non-blocking for the nudge path.
func (n *Node) ensurePeer(node identity.NodeID) error {
	n.mu.Lock()
	_, have := n.sessions[node]
	n.mu.Unlock()
	if have {
		return nil
	}
	if shouldDial(n.self.NodeID(), node) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, _ = n.Dial(ctx, node)
		}()
		return nil
	}
	payload, err := peer.EncodeRelay(peer.RelayKindSwarmDial, nil)
	if err != nil {
		return err
	}
	return n.client.SendRelay(node, payload)
}

// peerSession returns a ready session to a swarm peer without ever blocking. A
// mesh edge is symmetric (only the lower NodeID dials), so when no session is up
// yet we kick off establishment in the background — ensurePeer dials when we're
// the dialer, else nudges the peer to dial us — and report ErrUnavailable so the
// caller (a periodic, idempotent gossip/pull) skips this round and retries once
// the edge is ready. Never blocking on Dial keeps one unreachable peer from
// stalling a whole gossip round.
func (n *Node) peerSession(node identity.NodeID) (*peer.Session, error) {
	n.mu.Lock()
	s, ok := n.sessions[node]
	n.mu.Unlock()
	if ok {
		select {
		case <-s.Ready():
			return s, nil
		default:
			return nil, peer.ErrUnavailable
		}
	}
	if err := n.ensurePeer(node); err != nil {
		return nil, err
	}
	return nil, peer.ErrUnavailable
}

// sendTo implements sender: sends an Envelope to a remote node.
func (n *Node) sendTo(node identity.NodeID, env *peerv1.Envelope) error {
	s, err := n.peerSession(node)
	if err != nil {
		return err
	}
	return s.SendControl(env)
}

// fetchSwarmSegment pulls a Segment from a peer Viewer over its bulk channel.
func (n *Node) fetchSwarmSegment(ctx context.Context, node identity.NodeID, req *peerv1.GetSwarmSegment) ([]byte, error) {
	s, err := n.peerSession(node)
	if err != nil {
		return nil, err
	}
	return s.GetSwarmSegment(ctx, req)
}

// hostPlaylist fetches a playlist directly from the Host (the integrity trust anchor).
func (n *Node) hostPlaylist(ctx context.Context, host identity.NodeID, contentID, name string) ([]byte, error) {
	s, err := n.Dial(ctx, host)
	if err != nil {
		return nil, err
	}
	data, _, _, err := s.GetPlaylist(ctx, contentID, name)
	return data, err
}

// hostSegment fetches a Segment directly from the Host (last-resort source).
func (n *Node) hostSegment(ctx context.Context, host identity.NodeID, contentID, name string) ([]byte, error) {
	s, err := n.Dial(ctx, host)
	if err != nil {
		return nil, err
	}
	return s.GetSegment(ctx, contentID, name)
}

// measureRTT implements sender: times a Ping round trip to a remote node.
func (n *Node) measureRTT(ctx context.Context, node identity.NodeID) (time.Duration, error) {
	s, err := n.peerSession(node)
	if err != nil {
		return 0, err
	}
	return s.MeasureRTT(ctx)
}

// newSessionLocked creates a session for remote and makes it the current one.
// Caller holds n.mu.
func (n *Node) newSessionLocked(remote identity.NodeID) (*peer.Session, error) {
	if n.closed {
		return nil, peer.ErrUnavailable
	}
	s, err := peer.NewSession(n.rtcAPI, n.self, remote, n.rtcCfg, relaySignaler{client: n.client})
	if err != nil {
		return nil, err
	}
	n.sessions[remote] = s
	if n.catalog != nil {
		s.SetHandler(n.catalog)
	}
	if n.media != nil {
		s.SetMediaHandler(n.media)
	}
	if n.party != nil {
		s.SetPartyHandler(n.party)
		s.SetSwarmHandler(n.party)
	}
	s.SetOnClose(func(node identity.NodeID) {
		n.mu.Lock()
		if n.sessions[node] == s { // it may already have been replaced
			delete(n.sessions, node)
		}
		n.mu.Unlock()
		n.party.peerGone(node)
	})
	return s, nil
}

// sessionFor returns the current session for remote, or creates one that the
// caller must Start. The bool reports whether this call created it.
func (n *Node) sessionFor(remote identity.NodeID) (*peer.Session, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if s, ok := n.sessions[remote]; ok {
		return s, false, nil
	}
	s, err := n.newSessionLocked(remote)
	return s, err == nil, err
}

// Sees reports whether remote is currently in presence.
func (n *Node) Sees(remote identity.NodeID) bool {
	for _, p := range n.client.Peers() {
		if p.NodeID == string(remote) {
			return true
		}
	}
	return false
}

const (
	dialTimeout  = 20 * time.Second
	dialAttempts = 3
)

func noConnection(ctx context.Context) error {
	return fmt.Errorf("%w: no connection to peer (offline, or the network needs a TURN server): %w", peer.ErrUnavailable, ctx.Err())
}

// Dial returns a ready session to remote, connecting if necessary. Concurrent
// Dials share one session: only the caller that created it sends the offer. If
// the session dies while connecting (e.g. replaced because remote dialed us at
// the same moment), Dial picks up its successor.
func (n *Node) Dial(ctx context.Context, remote identity.NodeID) (*peer.Session, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	for range dialAttempts {
		sess, created, err := n.sessionFor(remote)
		if err != nil {
			return nil, err
		}
		if created {
			if err := sess.Start(ctx, true); err != nil {
				select {
				case <-sess.Done():
					continue // replaced while we prepared the offer
				default:
				}
				_ = sess.Close()
				if ctx.Err() != nil {
					return nil, noConnection(ctx)
				}
				return nil, err
			}
		}
		select {
		case <-sess.Ready():
			return sess, nil
		case <-sess.Done():
		case <-ctx.Done():
			if created {
				_ = sess.Close() // or every later request would wait on it too
			}
			return nil, noConnection(ctx)
		}
	}
	return nil, fmt.Errorf("%w: connection to peer keeps failing", peer.ErrUnavailable)
}

// SetCatalog installs the Service that answers inbound browse RPCs. Existing and
// future sessions use it as their request handler.
func (n *Node) SetCatalog(svc *catalog.Service) {
	n.mu.Lock()
	n.catalog = svc
	// Set OnAdd before installing handlers below: the SetHandler ordering under
	// n.mu establishes happens-before with any session goroutine that calls
	// Requests.Add, so this cross-mutex write is race-free.
	svc.Requests().OnAdd = func(identity.NodeID) { n.hub.publish(Event{Type: "request"}) }
	for _, s := range n.sessions {
		s.SetHandler(svc)
	}
	n.mu.Unlock()
	svc.SetPartyProvider(n.party)
	n.party.setAllowed(svc.Allowed)
	n.rememberNames(n.Presence()) // of those who were here before the catalog
}

// SetIndexer lets the UI see and hurry what is still being indexed.
func (n *Node) SetIndexer(sc *library.Scanner) {
	n.mu.Lock()
	n.indexer = sc
	n.mu.Unlock()
}

// SetMedia installs the streaming handler on existing and future sessions.
func (n *Node) SetMedia(svc peer.MediaHandler) {
	n.mu.Lock()
	n.media = svc
	for _, s := range n.sessions {
		s.SetMediaHandler(svc)
	}
	n.mu.Unlock()
}

// Playlist implements bridge.Streamer.
func (n *Node) Playlist(ctx context.Context, host identity.NodeID, contentID, name string) ([]byte, string, error) {
	if host == n.self.NodeID() {
		n.mu.Lock()
		lm, ok := n.media.(localMedia)
		n.mu.Unlock()
		if ok {
			data, ct, _, err := lm.LocalPlaylist(contentID, name)
			return data, ct, err
		}
	}
	sess, err := n.Dial(ctx, host)
	if err != nil {
		return nil, "", err
	}
	data, ct, _, err := sess.GetPlaylist(ctx, contentID, name)
	return data, ct, err
}

// Segment implements bridge.Streamer.
func (n *Node) Segment(ctx context.Context, host identity.NodeID, contentID, name string) ([]byte, string, error) {
	if host == n.self.NodeID() {
		n.mu.Lock()
		lm, ok := n.media.(localMedia)
		n.mu.Unlock()
		if ok {
			data, err := lm.LocalSegment(contentID, name)
			if err != nil {
				return nil, "", err
			}
			return data, contentTypeFor(name), nil
		}
	}
	if ss := n.party.swarmFor(host, contentID); ss != nil {
		data, err := ss.FetchSegment(ctx, name)
		if err != nil {
			return nil, "", err
		}
		return data, contentTypeFor(name), nil
	}
	sess, err := n.Dial(ctx, host)
	if err != nil {
		return nil, "", err
	}
	data, err := sess.GetSegment(ctx, contentID, name)
	if err != nil {
		return nil, "", err
	}
	return data, contentTypeFor(name), nil
}

// Thumbnail serves a Title's poster JPEG, from our own library or a remote Host.
func (n *Node) Thumbnail(ctx context.Context, host identity.NodeID, contentID string) ([]byte, string, error) {
	if host == n.self.NodeID() {
		n.mu.Lock()
		lm, ok := n.media.(localMedia)
		n.mu.Unlock()
		if ok {
			data, err := lm.LocalThumbnail(contentID)
			if err != nil {
				return nil, "", err
			}
			return data, "image/jpeg", nil
		}
		return nil, "", peer.ErrNotFound
	}
	sess, err := n.Dial(ctx, host)
	if err != nil {
		return nil, "", err
	}
	data, err := sess.GetSegment(ctx, contentID, "thumb.jpg")
	return data, "image/jpeg", err
}

func contentTypeFor(name string) string {
	switch {
	case strings.HasSuffix(name, ".ts"):
		return "video/mp2t"
	case strings.HasSuffix(name, ".vtt"):
		return "text/vtt"
	default:
		return "application/octet-stream"
	}
}

// Browse returns the remote Host's Catalog.
func (n *Node) Browse(ctx context.Context, remote identity.NodeID) ([]*peerv1.TitleMeta, error) {
	sess, err := n.Dial(ctx, remote)
	if err != nil {
		return nil, err
	}
	return sess.Browse(ctx)
}

// RequestAccess asks the remote Host to allow this Node.
func (n *Node) RequestAccess(ctx context.Context, peerID, message string) error {
	sess, err := n.Dial(ctx, identity.NodeID(peerID))
	if err != nil {
		return err
	}
	return sess.RequestAccess(ctx, message)
}

// PendingRequests lists access requests awaiting our approval, resolving each
// requester's display name from presence (falling back to the node ID).
func (n *Node) PendingRequests() []bridge.RequestView {
	n.mu.Lock()
	svc := n.catalog
	n.mu.Unlock()
	if svc == nil {
		return nil
	}
	names := n.Names()
	pend := svc.Requests().Pending()
	out := make([]bridge.RequestView, 0, len(pend))
	for _, pr := range pend {
		id := string(pr.Node)
		out = append(out, bridge.RequestView{NodeID: id, DisplayName: names[id], Message: pr.Message})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

// ApproveAccess allows remote, then notifies it via AccessGranted.
func (n *Node) ApproveAccess(remote identity.NodeID) error {
	n.mu.Lock()
	svc := n.catalog
	sess := n.sessions[remote]
	n.mu.Unlock()
	if svc == nil {
		return fmt.Errorf("app: no catalog installed")
	}
	if err := svc.Approve(remote); err != nil {
		return err
	}
	if sess != nil {
		return sess.SendAccessGranted()
	}
	return nil
}

// RevokeAccess withdraws an earlier approval and drops remote from our party.
func (n *Node) RevokeAccess(remote identity.NodeID) error {
	n.mu.Lock()
	svc := n.catalog
	n.mu.Unlock()
	if svc == nil {
		return fmt.Errorf("app: no catalog installed")
	}
	err := svc.Revoke(remote)
	if !svc.Allowed(remote) {
		n.party.kick(remote)
	}
	return err
}

// RejectAccess clears remote's pending request without granting access.
func (n *Node) RejectAccess(remote identity.NodeID) error {
	n.mu.Lock()
	svc := n.catalog
	n.mu.Unlock()
	if svc == nil {
		return fmt.Errorf("app: no catalog installed")
	}
	svc.Reject(remote)
	return nil
}

// StartParty opens a Watch Party for contentID and returns the party_id.
func (n *Node) StartParty(contentID string) string { return n.party.StartParty(contentID) }

// JoinParty dials host (if needed) and joins the party for contentID.
func (n *Node) JoinParty(ctx context.Context, host, contentID string) error {
	hostID := identity.NodeID(host)
	s, err := n.Dial(ctx, hostID)
	if err != nil {
		return err
	}
	return n.party.JoinParty(ctx, hostID, contentID, func(ctx context.Context) (*peerv1.PartyWelcome, error) {
		return s.JoinParty(ctx, contentID)
	})
}

// PartyViewerDecide exposes the viewer correction for tests/e2e (a Go actuator).
func (n *Node) PartyViewerDecide(posMS int64, playing bool) party.Action {
	return n.party.viewerDecide(posMS, playing, party.RealClock().Now())
}

// IngestHostPlayer feeds host player events from a Go actuator (tests/e2e).
func (n *Node) IngestHostPlayer(kind string, posMS int64) {
	now := party.RealClock().Now()
	n.party.mu.Lock()
	h := n.party.host
	n.party.mu.Unlock()
	if h == nil {
		return
	}
	switch kind {
	case "play":
		h.OnPlay(posMS, now)
	case "pause":
		h.OnPause(posMS, now)
	case "seek":
		h.OnSeek(posMS, now)
	case "report":
		h.OnReport(posMS, now)
	}
}

// PartyWS returns the loopback WebSocket handler for external bridge wiring.
func (n *Node) PartyWS() func(*websocket.Conn) { return n.party.serveWS }

// LibraryChanged tells the UI to refetch the Library.
func (n *Node) LibraryChanged() { n.hub.publish(Event{Type: "library"}) }

// Close shuts the node down.
func (n *Node) Close() error {
	n.stop()
	n.party.close() // stop heartbeat + gossip before tearing down their sessions
	n.mu.Lock()
	n.closed = true
	sessions := slices.Collect(maps.Values(n.sessions))
	n.mu.Unlock()
	for _, s := range sessions { // unlocked: closing calls back into the node
		_ = s.Close()
	}
	return n.client.Close()
}
