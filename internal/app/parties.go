package app

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/peer"
)

const (
	partyPoll      = 10 * time.Second
	partyRedial    = time.Minute // before trying again to connect to someone we couldn't reach
	partyIdleCheck = time.Second // how soon we notice that the UI was opened
)

// partyFinder keeps track of the Watch Parties the User could join, by asking everyone
// who is online.
//
// ponytail: this connects to every online Peer, which is fine for a group of friends.
// With dozens online, have Hosts push a message when a party starts instead.
type partyFinder struct {
	kick chan struct{} // presence changed: look now

	mu      sync.Mutex
	found   map[identity.NodeID][]bridge.PartyView
	asking  map[identity.NodeID]bool
	retryAt map[identity.NodeID]time.Time
}

func newPartyFinder() *partyFinder {
	return &partyFinder{
		kick:    make(chan struct{}, 1),
		found:   map[identity.NodeID][]bridge.PartyView{},
		asking:  map[identity.NodeID]bool{},
		retryAt: map[identity.NodeID]time.Time{},
	}
}

func (f *partyFinder) lookNow() {
	select {
	case f.kick <- struct{}{}:
	default:
	}
}

// Parties lists the live Watch Parties of the Peers who let us see their Library.
func (n *Node) Parties() []bridge.PartyView {
	n.finder.mu.Lock()
	defer n.finder.mu.Unlock()
	out := []bridge.PartyView{}
	for _, ps := range n.finder.found {
		out = append(out, ps...)
	}
	slices.SortFunc(out, func(a, b bridge.PartyView) int {
		return cmp.Or(cmp.Compare(a.HostName, b.HostName), cmp.Compare(a.Host, b.Host))
	})
	return out
}

// watchParties looks for parties for as long as someone has the UI open.
func (n *Node) watchParties(ctx context.Context) {
	for ctx.Err() == nil {
		wait := partyIdleCheck
		if n.hub.listening() {
			n.findParties(ctx)
			wait = partyPoll
		}
		select {
		case <-ctx.Done():
		case <-n.finder.kick:
		case <-time.After(wait):
		}
	}
}

// findParties asks everyone online, without waiting: one Peer who is slow to reach
// mustn't delay the others.
func (n *Node) findParties(ctx context.Context) {
	f := n.finder
	online := map[identity.NodeID]bool{}
	for _, p := range n.Presence() {
		id := identity.NodeID(p.NodeID)
		online[id] = true
		f.mu.Lock()
		skip := f.asking[id] || time.Now().Before(f.retryAt[id])
		if !skip {
			f.asking[id] = true
		}
		f.mu.Unlock()
		if !skip {
			go n.askParties(ctx, id, p.DisplayName)
		}
	}
	f.mu.Lock()
	var left []identity.NodeID
	for id := range f.found {
		if !online[id] {
			left = append(left, id)
		}
	}
	for id := range f.retryAt { // someone who comes back gets a fresh try
		if !online[id] {
			delete(f.retryAt, id)
		}
	}
	f.mu.Unlock()
	for _, id := range left {
		n.setParties(id, nil)
	}
}

func (n *Node) askParties(ctx context.Context, id identity.NodeID, name string) {
	f := n.finder
	defer func() {
		f.mu.Lock()
		delete(f.asking, id)
		f.mu.Unlock()
	}()
	sess, err := n.Dial(ctx, id)
	if err != nil {
		f.mu.Lock()
		f.retryAt[id] = time.Now().Add(partyRedial)
		f.mu.Unlock()
		n.setParties(id, nil)
		return
	}
	live, err := sess.LiveParties(ctx)
	if errors.Is(err, peer.ErrDenied) {
		n.setParties(id, nil)
		return
	}
	if err != nil {
		return // keep what we know; the next round asks again
	}
	f.mu.Lock()
	before := f.found[id]
	f.mu.Unlock()
	var now []bridge.PartyView
	for _, p := range live {
		v := bridge.PartyView{Host: string(id), HostName: name, ContentID: p.GetContentId(), Viewers: int(p.GetViewers())}
		for _, b := range before {
			if b.ContentID == v.ContentID {
				v.Title = b.Title
			}
		}
		if v.Title == "" {
			if m, err := sess.GetMetadata(ctx, v.ContentID); err == nil {
				v.Title = m.GetDisplayTitle()
			}
		}
		now = append(now, v)
	}
	if n.Sees(id) { // they may have left while we asked
		n.setParties(id, now)
	}
}

func (n *Node) setParties(id identity.NodeID, now []bridge.PartyView) {
	f := n.finder
	f.mu.Lock()
	changed := !slices.Equal(f.found[id], now)
	if len(now) == 0 {
		delete(f.found, id)
	} else {
		f.found[id] = now
	}
	f.mu.Unlock()
	if changed {
		n.hub.publish(Event{Type: "parties"})
	}
}
