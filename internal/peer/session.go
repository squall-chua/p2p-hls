package peer

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/squall-chua/p2p-hls/internal/identity"
	peerv1 "github.com/squall-chua/p2p-hls/proto/peer/v1"
	"google.golang.org/protobuf/proto"
)

// ProtocolVersion is the wire-protocol version exchanged at handshake.
// 2: paged Catalog, thumbnails fetched separately.
const ProtocolVersion = 2

const (
	answerTimeout = 15 * time.Second // bounds the answerer's ICE gathering
	callTimeout   = 30 * time.Second // bounds an RPC whose peer never answers

	// maxControlMessage keeps control messages well under the SCTP receive buffer
	// (1 MiB in pion). A message larger than that buffer never completes and
	// wedges the whole association.
	maxControlMessage = 512 * 1024
	catalogPageBytes  = 256 * 1024
)

// Signaler ships a signed signal to a remote Node (over the signaling server).
type Signaler interface {
	SendSignal(to identity.NodeID, s SignedSignal) error
}

// Session is one identity-verified WebRTC connection to a remote Node.
type Session struct {
	self     *identity.Identity
	remote   identity.NodeID
	signaler Signaler

	pc *webrtc.PeerConnection

	ids     requestIDs
	mu      sync.Mutex
	control *webrtc.DataChannel
	pending map[uint64]chan *peerv1.Envelope

	readyOnce sync.Once
	ready     chan struct{}

	handler         RequestHandler
	onAccessGranted func(identity.NodeID)

	bulk         *webrtc.DataChannel
	bulkSinks    map[uint64]*bulkSink
	mediaHandler MediaHandler
	lowWater     chan struct{} // closed and replaced each time the bulk buffer drains

	partyHandler PartyHandler
	swarmHandler SwarmHandler
	remoteCaps   []string
	onClose      func(identity.NodeID)

	initiated atomic.Bool // we sent the offer
	closeOnce sync.Once
	done      chan struct{}
}

// NewSession builds a Session and its underlying PeerConnection.
func NewSession(api *webrtc.API, self *identity.Identity, remote identity.NodeID, cfg webrtc.Configuration, sig Signaler) (*Session, error) {
	pc, err := api.NewPeerConnection(cfg)
	if err != nil {
		return nil, fmt.Errorf("new peer connection: %w", err)
	}
	s := &Session{
		self:      self,
		remote:    remote,
		signaler:  sig,
		pc:        pc,
		pending:   make(map[uint64]chan *peerv1.Envelope),
		ready:     make(chan struct{}),
		bulkSinks: make(map[uint64]*bulkSink),
		lowWater:  make(chan struct{}),
		done:      make(chan struct{}),
	}
	// Answerer receives channels created by the initiator.
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		switch dc.Label() {
		case "control":
			s.bindControl(dc)
		case "bulk":
			s.bindBulk(dc)
		}
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		// Disconnected is not terminal: ICE either recovers or moves on to Failed.
		if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed {
			s.shutdown()
		}
	})
	return s, nil
}

// Start drives the offer/answer exchange. initiator=true creates channels + offer.
func (s *Session) Start(ctx context.Context, initiator bool) error {
	if !initiator {
		return nil // answerer acts on the incoming offer in HandleSignal
	}
	s.initiated.Store(true)
	control, err := s.pc.CreateDataChannel("control", nil)
	if err != nil {
		return err
	}
	s.bindControl(control)
	bulk, err := s.pc.CreateDataChannel("bulk", nil)
	if err != nil {
		return err
	}
	s.bindBulk(bulk)
	offer, err := s.pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	return s.setLocalAndSend(ctx, offer)
}

// HandleSignal processes an inbound offer or answer.
func (s *Session) HandleSignal(sig SignedSignal) error {
	if sig.From != string(s.remote) {
		return fmt.Errorf("peer: signal from unexpected node %s", sig.From)
	}
	desc, err := VerifySignal(s.self.NodeID(), sig)
	if err != nil {
		return err
	}
	if err := s.pc.SetRemoteDescription(desc); err != nil {
		return err
	}
	if desc.Type == webrtc.SDPTypeOffer {
		answer, err := s.pc.CreateAnswer(nil)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
		defer cancel()
		return s.setLocalAndSend(ctx, answer)
	}
	return nil
}

// setLocalAndSend sets the local description, waits for non-trickle ICE gathering,
// then signs and relays the complete SDP.
func (s *Session) setLocalAndSend(ctx context.Context, desc webrtc.SessionDescription) error {
	gatherComplete := webrtc.GatheringCompletePromise(s.pc)
	if err := s.pc.SetLocalDescription(desc); err != nil {
		return err
	}
	select {
	case <-gatherComplete:
	case <-ctx.Done():
		return ctx.Err()
	}
	signed, err := SignSignal(s.self, s.remote, *s.pc.LocalDescription())
	if err != nil {
		return err
	}
	return s.signaler.SendSignal(s.remote, signed)
}

// bindControl wires the control channel: send a Handshake on open, dispatch
// inbound Envelopes (Handshake -> ready, Ping -> Pong, Pong -> pending).
func (s *Session) bindControl(dc *webrtc.DataChannel) {
	s.mu.Lock()
	s.control = dc
	s.mu.Unlock()
	dc.OnOpen(func() {
		_ = s.send(&peerv1.Envelope{
			Body: &peerv1.Envelope_Handshake{Handshake: &peerv1.Handshake{
				ProtocolVersion: ProtocolVersion,
				Capabilities:    []string{CapParty},
			}},
		})
	})
	dc.OnClose(s.shutdown) // the remote closed cleanly
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		env, err := decodeEnvelope(msg.Data)
		if err != nil {
			return
		}
		switch body := env.Body.(type) {
		case *peerv1.Envelope_Handshake:
			s.mu.Lock()
			s.remoteCaps = body.Handshake.GetCapabilities()
			s.mu.Unlock()
			if body.Handshake.GetProtocolVersion() == ProtocolVersion {
				s.readyOnce.Do(func() { close(s.ready) })
			} else {
				slog.Warn("peer runs an incompatible version", "peer", s.remote,
					"theirs", body.Handshake.GetProtocolVersion(), "ours", ProtocolVersion)
				s.shutdown()
			}
		case *peerv1.Envelope_Ping:
			_ = s.send(&peerv1.Envelope{
				RequestId: env.RequestId,
				Body:      &peerv1.Envelope_Pong{Pong: &peerv1.Pong{Nonce: body.Ping.GetNonce()}},
			})
		case *peerv1.Envelope_Browse:
			s.handleBrowse(env.RequestId, body.Browse.GetAfterContentId())
		case *peerv1.Envelope_GetMetadata:
			s.handleGetMetadata(env.RequestId, body.GetMetadata.GetContentId())
		case *peerv1.Envelope_GetLiveParties:
			s.handleGetLiveParties(env.RequestId)
		case *peerv1.Envelope_RequestAccess:
			s.handleRequestAccess(env.RequestId, body.RequestAccess.GetMessage())
		case *peerv1.Envelope_AccessGranted:
			s.mu.Lock()
			fn := s.onAccessGranted
			s.mu.Unlock()
			if fn != nil {
				fn(s.remote)
			}
		case *peerv1.Envelope_GetPlaylist:
			s.handleGetPlaylist(env.RequestId, body.GetPlaylist)
		case *peerv1.Envelope_GetSegment:
			s.handleGetSegment(env.RequestId, body.GetSegment)
		case *peerv1.Envelope_Download:
			s.handleDownload(env.RequestId, body.Download)
		case *peerv1.Envelope_Error:
			s.mu.Lock()
			sink := s.bulkSinks[env.RequestId]
			s.mu.Unlock()
			if sink != nil {
				s.signalSink(sink, statusErr(body.Error))
			} else {
				s.deliver(env)
			}
		case *peerv1.Envelope_JoinParty:
			s.handleJoinParty(env.RequestId, body.JoinParty.GetContentId())
		case *peerv1.Envelope_LeaveParty:
			if h := s.currentPartyHandler(); h != nil {
				h.OnLeaveParty(s.remote, body.LeaveParty.GetPartyId())
			}
		case *peerv1.Envelope_PartyState:
			if h := s.currentPartyHandler(); h != nil {
				h.OnPartyState(s.remote, body.PartyState)
			}
		case *peerv1.Envelope_PartyAudience:
			if h := s.currentPartyHandler(); h != nil {
				h.OnPartyAudience(s.remote, body.PartyAudience)
			}
		case *peerv1.Envelope_PartyInvite:
			if h := s.currentPartyHandler(); h != nil {
				h.OnPartyInvite(s.remote, body.PartyInvite)
			}
		case *peerv1.Envelope_PartyEnded:
			if h := s.currentPartyHandler(); h != nil {
				h.OnPartyEnded(s.remote, body.PartyEnded)
			}
		case *peerv1.Envelope_PartyDanmaku:
			if h := s.currentPartyHandler(); h != nil {
				h.OnPartyDanmaku(s.remote, body.PartyDanmaku)
			}
		case *peerv1.Envelope_SwarmHave:
			if h := s.currentSwarmHandler(); h != nil {
				h.OnSwarmHave(s.remote, body.SwarmHave)
			}
		case *peerv1.Envelope_GetSwarmSegment:
			s.handleGetSwarmSegment(env.RequestId, body.GetSwarmSegment)
		case *peerv1.Envelope_Pong, *peerv1.Envelope_Catalog,
			*peerv1.Envelope_TitleMeta, *peerv1.Envelope_Ack, *peerv1.Envelope_Playlist_,
			*peerv1.Envelope_PartyWelcome, *peerv1.Envelope_LiveParties_:
			s.deliver(env)
		}
	})
}

func (s *Session) send(env *peerv1.Envelope) error {
	raw, err := encodeEnvelope(env)
	if err != nil {
		return err
	}
	s.mu.Lock()
	dc := s.control
	s.mu.Unlock()
	if dc == nil {
		return fmt.Errorf("peer: control channel not open")
	}
	if len(raw) > maxControlMessage {
		return fmt.Errorf("peer: control message too large (%d bytes)", len(raw))
	}
	return dc.Send(raw)
}

// reply sends a response whose size depends on data, reporting a failure to the
// requester instead of leaving it to time out.
func (s *Session) reply(env *peerv1.Envelope) {
	if err := s.send(env); err != nil {
		_ = s.send(errEnvelope(env.RequestId, err))
	}
}

// Dialing reports whether we sent an offer that hasn't led to a connection yet.
func (s *Session) Dialing() bool {
	select {
	case <-s.ready:
		return false
	default:
		return s.initiated.Load()
	}
}

// Ready is closed once the version handshake succeeds.
func (s *Session) Ready() <-chan struct{} { return s.ready }

// Ping sends a ping and returns the echoed nonce.
func (s *Session) Ping(ctx context.Context, nonce string) (string, error) {
	resp, err := s.call(ctx, &peerv1.Envelope{Body: &peerv1.Envelope_Ping{Ping: &peerv1.Ping{Nonce: nonce}}})
	if err != nil {
		return "", err
	}
	if e := resp.GetError(); e != nil {
		return "", statusErr(e)
	}
	return resp.GetPong().GetNonce(), nil
}

// Done is closed once the session is dead; it never becomes usable again.
func (s *Session) Done() <-chan struct{} { return s.done }

// shutdown marks the session dead: in-flight requests fail and onClose fires once.
func (s *Session) shutdown() {
	s.closeOnce.Do(func() {
		close(s.done)
		s.mu.Lock()
		fn := s.onClose
		s.mu.Unlock()
		if fn != nil {
			fn(s.remote)
		}
		go s.pc.Close() // pion may be calling us from one of its own callbacks
	})
}

// Close tears down the connection.
func (s *Session) Close() error {
	s.shutdown()
	return s.pc.Close()
}

// RequestHandler answers inbound RPCs. Installed per Session by the app layer.
type RequestHandler interface {
	Browse(remote identity.NodeID) ([]*peerv1.TitleMeta, error)
	GetMetadata(remote identity.NodeID, contentID string) (*peerv1.TitleMeta, error)
	LiveParties(remote identity.NodeID) ([]*peerv1.LivePartyMeta, error)
	RequestAccess(remote identity.NodeID, message string) error
}

// SetHandler installs the inbound-request handler.
func (s *Session) SetHandler(h RequestHandler) {
	s.mu.Lock()
	s.handler = h
	s.mu.Unlock()
}

// currentHandler returns the installed handler under lock.
func (s *Session) currentHandler() RequestHandler {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handler
}

// OnAccessGranted registers a callback fired when the remote grants us access.
func (s *Session) OnAccessGranted(fn func(identity.NodeID)) {
	s.mu.Lock()
	s.onAccessGranted = fn
	s.mu.Unlock()
}

// call sends a request envelope and waits for the correlated response.
func (s *Session) call(ctx context.Context, env *peerv1.Envelope) (*peerv1.Envelope, error) {
	select {
	case <-s.done:
		return nil, errClosed
	default:
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	id := s.ids.next()
	env.RequestId = id
	ch := make(chan *peerv1.Envelope, 1)
	s.mu.Lock()
	s.pending[id] = ch
	s.mu.Unlock()
	if err := s.send(env); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, err
	}
	select {
	case resp := <-ch:
		return resp, nil
	case <-s.done:
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, errClosed
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (s *Session) deliver(env *peerv1.Envelope) {
	s.mu.Lock()
	ch, ok := s.pending[env.RequestId]
	delete(s.pending, env.RequestId)
	s.mu.Unlock()
	if ok {
		ch <- env
	}
}

// Browse fetches the remote's Catalog.
func (s *Session) Browse(ctx context.Context) ([]*peerv1.TitleMeta, error) {
	var titles []*peerv1.TitleMeta
	after := ""
	for {
		resp, err := s.call(ctx, &peerv1.Envelope{Body: &peerv1.Envelope_Browse{Browse: &peerv1.Browse{AfterContentId: after}}})
		if err != nil {
			return nil, err
		}
		if e := resp.GetError(); e != nil {
			return nil, statusErr(e)
		}
		page := resp.GetCatalog().GetTitles()
		titles = append(titles, page...)
		if !resp.GetCatalog().GetMore() || len(page) == 0 {
			return titles, nil
		}
		// The cursor must advance, or a misbehaving Host could loop us forever.
		next := page[len(page)-1].GetContentId()
		if next <= after {
			return nil, fmt.Errorf("peer: catalog pages out of order")
		}
		after = next
	}
}

// GetMetadata fetches one Title's metadata.
func (s *Session) GetMetadata(ctx context.Context, contentID string) (*peerv1.TitleMeta, error) {
	resp, err := s.call(ctx, &peerv1.Envelope{Body: &peerv1.Envelope_GetMetadata{GetMetadata: &peerv1.GetMetadata{ContentId: contentID}}})
	if err != nil {
		return nil, err
	}
	if e := resp.GetError(); e != nil {
		return nil, statusErr(e)
	}
	return resp.GetTitleMeta(), nil
}

// LiveParties fetches the remote Host's currently-live Watch Parties (access-gated).
func (s *Session) LiveParties(ctx context.Context) ([]*peerv1.LivePartyMeta, error) {
	resp, err := s.call(ctx, &peerv1.Envelope{Body: &peerv1.Envelope_GetLiveParties{GetLiveParties: &peerv1.GetLiveParties{}}})
	if err != nil {
		return nil, err
	}
	if e := resp.GetError(); e != nil {
		return nil, statusErr(e)
	}
	return resp.GetLiveParties_().GetParties(), nil
}

// RequestAccess asks the remote Host to allow this Node.
func (s *Session) RequestAccess(ctx context.Context, message string) error {
	resp, err := s.call(ctx, &peerv1.Envelope{Body: &peerv1.Envelope_RequestAccess{RequestAccess: &peerv1.RequestAccess{Message: message}}})
	if err != nil {
		return err
	}
	if e := resp.GetError(); e != nil {
		return statusErr(e)
	}
	return nil // Ack
}

// SendAccessGranted notifies the remote Viewer that access was approved.
func (s *Session) SendAccessGranted() error {
	return s.send(&peerv1.Envelope{Body: &peerv1.Envelope_AccessGranted{AccessGranted: &peerv1.AccessGranted{}}})
}

// catalogPage returns the Titles after the cursor, in Content ID order, up to
// catalogPageBytes, and whether more remain.
func catalogPage(titles []*peerv1.TitleMeta, after string) (page []*peerv1.TitleMeta, more bool) {
	sorted := slices.Clone(titles)
	slices.SortFunc(sorted, func(a, b *peerv1.TitleMeta) int { return cmp.Compare(a.GetContentId(), b.GetContentId()) })
	size := 0
	for _, t := range sorted {
		if t.GetContentId() <= after {
			continue
		}
		size += proto.Size(t)
		if len(page) > 0 && size > catalogPageBytes {
			return page, true
		}
		page = append(page, t)
	}
	return page, false
}

func (s *Session) handleBrowse(reqID uint64, after string) {
	h := s.currentHandler()
	if h == nil {
		_ = s.send(errEnvelope(reqID, ErrUnavailable))
		return
	}
	titles, err := h.Browse(s.remote)
	if err != nil {
		_ = s.send(errEnvelope(reqID, err))
		return
	}
	page, more := catalogPage(titles, after)
	s.reply(&peerv1.Envelope{RequestId: reqID, Body: &peerv1.Envelope_Catalog{Catalog: &peerv1.Catalog{Titles: page, More: more}}})
}

func (s *Session) handleGetMetadata(reqID uint64, contentID string) {
	h := s.currentHandler()
	if h == nil {
		_ = s.send(errEnvelope(reqID, ErrUnavailable))
		return
	}
	meta, err := h.GetMetadata(s.remote, contentID)
	if err != nil {
		_ = s.send(errEnvelope(reqID, err))
		return
	}
	_ = s.send(&peerv1.Envelope{RequestId: reqID, Body: &peerv1.Envelope_TitleMeta{TitleMeta: meta}})
}

func (s *Session) handleGetLiveParties(reqID uint64) {
	h := s.currentHandler()
	if h == nil {
		_ = s.send(errEnvelope(reqID, ErrUnavailable))
		return
	}
	parties, err := h.LiveParties(s.remote)
	if err != nil {
		_ = s.send(errEnvelope(reqID, err))
		return
	}
	_ = s.send(&peerv1.Envelope{RequestId: reqID, Body: &peerv1.Envelope_LiveParties_{LiveParties_: &peerv1.LiveParties{Parties: parties}}})
}

func (s *Session) handleRequestAccess(reqID uint64, message string) {
	h := s.currentHandler()
	if h == nil {
		_ = s.send(errEnvelope(reqID, ErrUnavailable))
		return
	}
	if err := h.RequestAccess(s.remote, message); err != nil {
		_ = s.send(errEnvelope(reqID, err))
		return
	}
	_ = s.send(&peerv1.Envelope{RequestId: reqID, Body: &peerv1.Envelope_Ack{Ack: &peerv1.Ack{}}})
}

// bulkSink accumulates an inbound bulk transfer (segment buffer or download writer).
type bulkSink struct {
	w    io.Writer
	done chan error
}

// signalSink delivers a terminal result to a bulk sink without ever blocking the
// readLoop (done is cap-1; only one terminal result is expected per request).
func (s *Session) signalSink(sink *bulkSink, err error) {
	select {
	case sink.done <- err:
	default:
	}
}

// failSink unregisters the sink and signals it with an error.
func (s *Session) failSink(id uint64, sink *bulkSink, err error) {
	s.mu.Lock()
	delete(s.bulkSinks, id)
	s.mu.Unlock()
	s.signalSink(sink, err)
}

func (s *Session) bindBulk(dc *webrtc.DataChannel) {
	s.mu.Lock()
	s.bulk = dc
	s.mu.Unlock()
	dc.SetBufferedAmountLowThreshold(bulkLowWater)
	dc.OnBufferedAmountLow(func() {
		// Broadcast: every waiting transfer must wake, since the buffer only
		// crosses the threshold again if someone refills it.
		s.mu.Lock()
		close(s.lowWater)
		s.lowWater = make(chan struct{})
		s.mu.Unlock()
	})
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		// payload aliases msg.Data; consume it synchronously here.
		//
		// Late-frame safety: a bulk frame arriving after its sink was torn down by
		// a control-channel Error (or ctx cancel) is harmless. On success, this
		// goroutine sends the terminal signal only AFTER its final write and the
		// host emits no frames past `last`, so the caller's fetchBulk buffer read
		// happens-after all writes. On error, fetchBulk returns nil WITHOUT reading
		// the buffer, and the download path's writer is an *os.File whose Write/Close
		// are internally synchronized — so a straggler frame can never race an
		// observable read. Once cleanup deletes the sink, the lookup below returns nil.
		id, _, last, payload, ok := decodeBulkFrame(msg.Data)
		if !ok {
			return
		}
		s.mu.Lock()
		sink := s.bulkSinks[id]
		s.mu.Unlock()
		if sink == nil {
			return
		}
		if len(payload) > 0 {
			if _, werr := sink.w.Write(payload); werr != nil {
				s.failSink(id, sink, werr)
				return
			}
		}
		if last {
			s.signalSink(sink, nil)
		}
	})
}

// fetchBulkTo issues a bulk request and streams the response into w.
func (s *Session) fetchBulkTo(ctx context.Context, env *peerv1.Envelope, w io.Writer) error {
	id := s.ids.next()
	env.RequestId = id
	sink := &bulkSink{w: w, done: make(chan error, 1)}
	s.mu.Lock()
	s.bulkSinks[id] = sink
	s.mu.Unlock()
	cleanup := func() {
		s.mu.Lock()
		delete(s.bulkSinks, id)
		s.mu.Unlock()
	}
	if err := s.send(env); err != nil {
		cleanup()
		return err
	}
	select {
	case err := <-sink.done:
		cleanup()
		return err
	case <-s.done:
		cleanup()
		return errClosed
	case <-ctx.Done():
		cleanup()
		return ctx.Err()
	}
}

// fetchBulk buffers a bulk response in memory (for segments).
func (s *Session) fetchBulk(ctx context.Context, env *peerv1.Envelope) ([]byte, error) {
	var buf cappedBuffer
	if err := s.fetchBulkTo(ctx, env, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// maxSegment caps what a peer can make us hold in memory for one Segment.
const maxSegment = 128 << 20

type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxSegment {
		return 0, fmt.Errorf("peer: segment exceeds %d bytes", maxSegment)
	}
	return b.Buffer.Write(p)
}

func (s *Session) sendBulkReader(reqID uint64, r io.Reader) error {
	buf := make([]byte, payloadMax)
	var seq uint32
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if werr := s.sendFrameFlow(reqID, seq, false, buf[:n]); werr != nil {
				return werr
			}
			seq++
		}
		if err == io.EOF {
			return s.sendFrameFlow(reqID, seq, true, nil)
		}
		if err != nil {
			return err
		}
	}
}

func (s *Session) sendBulk(reqID uint64, data []byte) error {
	return s.sendBulkReader(reqID, bytes.NewReader(data))
}

func (s *Session) sendFrameFlow(reqID uint64, seq uint32, last bool, payload []byte) error {
	s.mu.Lock()
	bulk := s.bulk
	s.mu.Unlock()
	if bulk == nil {
		return fmt.Errorf("peer: bulk channel not open")
	}
	for {
		// Take the channel before checking the level, so a drain in between is seen.
		s.mu.Lock()
		drained := s.lowWater
		s.mu.Unlock()
		if bulk.BufferedAmount() <= bulkHighWater {
			break
		}
		timer := time.NewTimer(10 * time.Second)
		select {
		case <-drained:
			timer.Stop()
		case <-s.done:
			timer.Stop()
			return errClosed
		case <-timer.C:
			return fmt.Errorf("peer: bulk backpressure timeout")
		}
	}
	return bulk.Send(encodeBulkFrame(reqID, seq, last, payload))
}

// MediaHandler answers streaming RPCs. Installed per Session by the app layer.
type MediaHandler interface {
	Playlist(remote identity.NodeID, contentID, name string) (data []byte, contentType string, complete bool, err error)
	Segment(remote identity.NodeID, contentID, name string) ([]byte, error)
	OpenFile(remote identity.NodeID, contentID string) (io.ReadCloser, int64, error)
}

// SetMediaHandler installs the streaming handler.
func (s *Session) SetMediaHandler(h MediaHandler) {
	s.mu.Lock()
	s.mediaHandler = h
	s.mu.Unlock()
}

// currentMediaHandler returns the installed media handler under lock.
func (s *Session) currentMediaHandler() MediaHandler {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mediaHandler
}

// GetPlaylist fetches a named playlist.
func (s *Session) GetPlaylist(ctx context.Context, contentID, name string) ([]byte, string, bool, error) {
	resp, err := s.call(ctx, &peerv1.Envelope{Body: &peerv1.Envelope_GetPlaylist{GetPlaylist: &peerv1.GetPlaylist{ContentId: contentID, Name: name}}})
	if err != nil {
		return nil, "", false, err
	}
	if e := resp.GetError(); e != nil {
		return nil, "", false, statusErr(e)
	}
	p := resp.GetPlaylist_()
	return p.GetData(), p.GetContentType(), p.GetComplete(), nil
}

// GetSegment fetches a named segment over the bulk channel.
func (s *Session) GetSegment(ctx context.Context, contentID, name string) ([]byte, error) {
	return s.fetchBulk(ctx, &peerv1.Envelope{Body: &peerv1.Envelope_GetSegment{GetSegment: &peerv1.GetSegment{ContentId: contentID, Name: name}}})
}

// DownloadTo streams the original file bytes into w.
func (s *Session) DownloadTo(ctx context.Context, contentID string, w io.Writer) error {
	return s.fetchBulkTo(ctx, &peerv1.Envelope{Body: &peerv1.Envelope_Download{Download: &peerv1.Download{ContentId: contentID}}}, w)
}

func (s *Session) handleGetPlaylist(reqID uint64, req *peerv1.GetPlaylist) {
	h := s.currentMediaHandler()
	if h == nil {
		_ = s.send(errEnvelope(reqID, ErrUnavailable))
		return
	}
	data, ct, complete, err := h.Playlist(s.remote, req.GetContentId(), req.GetName())
	if err != nil {
		_ = s.send(errEnvelope(reqID, err))
		return
	}
	s.reply(&peerv1.Envelope{RequestId: reqID, Body: &peerv1.Envelope_Playlist_{Playlist_: &peerv1.Playlist{
		Data: data, ContentType: ct, Complete: complete,
	}}})
}

func (s *Session) handleGetSegment(reqID uint64, req *peerv1.GetSegment) {
	h := s.currentMediaHandler()
	if h == nil {
		_ = s.send(errEnvelope(reqID, ErrUnavailable))
		return
	}
	go func() {
		data, err := h.Segment(s.remote, req.GetContentId(), req.GetName())
		if err != nil {
			_ = s.send(errEnvelope(reqID, err))
			return
		}
		if serr := s.sendBulk(reqID, data); serr != nil {
			_ = s.send(errEnvelope(reqID, serr))
		}
	}()
}

func (s *Session) handleDownload(reqID uint64, req *peerv1.Download) {
	h := s.currentMediaHandler()
	if h == nil {
		_ = s.send(errEnvelope(reqID, ErrUnavailable))
		return
	}
	go func() {
		rc, _, err := h.OpenFile(s.remote, req.GetContentId())
		if err != nil {
			_ = s.send(errEnvelope(reqID, err))
			return
		}
		defer rc.Close()
		if serr := s.sendBulkReader(reqID, rc); serr != nil {
			_ = s.send(errEnvelope(reqID, serr))
		}
	}()
}
