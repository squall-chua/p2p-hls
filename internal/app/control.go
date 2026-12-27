package app

import (
	"context"

	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/identity"
	peerv1 "github.com/squall-chua/p2p-hls/proto/peer/v1"
)

// Compile-time proof that *Node satisfies bridge.Control.
var _ bridge.Control = (*Node)(nil)
var _ bridge.Subscriber = (*hub)(nil)

// Events returns the node's event source for the bridge SSE handler.
func (n *Node) Events() bridge.Subscriber { return n.hub }

func (n *Node) Self() bridge.SelfView {
	return bridge.SelfView{NodeID: string(n.self.NodeID()), DisplayName: n.displayName}
}

func (n *Node) Presence() []bridge.PeerView {
	peers := n.client.Peers()
	out := make([]bridge.PeerView, 0, len(peers))
	for _, p := range peers {
		out = append(out, bridge.PeerView{NodeID: p.NodeID, DisplayName: p.DisplayName, Online: true})
	}
	return out
}

func (n *Node) Library() ([]bridge.TitleView, error) {
	n.mu.Lock()
	svc := n.catalog
	n.mu.Unlock()
	if svc == nil {
		return nil, nil
	}
	metas, err := svc.Library()
	if err != nil {
		return nil, err
	}
	return toTitleViews(metas), nil
}

func (n *Node) Catalog(ctx context.Context, peerID string) ([]bridge.TitleView, error) {
	metas, err := n.Browse(ctx, identity.NodeID(peerID))
	if err != nil {
		return nil, err
	}
	return toTitleViews(metas), nil
}

// LiveParties fetches the remote Host's currently-live Watch Parties for the peer
// library page's lightweight poll.
func (n *Node) LiveParties(ctx context.Context, peerID string) ([]bridge.LivePartyView, error) {
	sess, err := n.Dial(ctx, identity.NodeID(peerID))
	if err != nil {
		return nil, err
	}
	metas, err := sess.LiveParties(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]bridge.LivePartyView, 0, len(metas))
	for _, m := range metas {
		out = append(out, bridge.LivePartyView{ContentID: m.GetContentId(), Viewers: int(m.GetViewers())})
	}
	return out, nil
}

func (n *Node) Approve(peerID string) error { return n.ApproveAccess(identity.NodeID(peerID)) }

func (n *Node) Reject(peerID string) error { return n.RejectAccess(identity.NodeID(peerID)) }

func (n *Node) Revoke(peerID string) error { return n.RevokeAccess(identity.NodeID(peerID)) }

// Approvals lists the Nodes approved from the UI.
func (n *Node) Approvals() ([]bridge.PeerView, error) {
	n.mu.Lock()
	svc := n.catalog
	n.mu.Unlock()
	if svc == nil {
		return nil, nil
	}
	ids, err := svc.Approvals()
	if err != nil {
		return nil, err
	}
	online := make(map[string]bridge.PeerView)
	for _, p := range n.Presence() {
		online[p.NodeID] = p
	}
	out := make([]bridge.PeerView, 0, len(ids))
	for _, id := range ids {
		p := online[id]
		p.NodeID = id
		out = append(out, p)
	}
	return out, nil
}

func (n *Node) LeaveParty() { n.party.LeaveParty() }

func (n *Node) EndParty(reason string) { n.party.EndParty(reason) }

func (n *Node) Audience() []bridge.PeerView {
	members := n.party.audienceView()
	out := make([]bridge.PeerView, 0, len(members))
	for _, m := range members {
		out = append(out, bridge.PeerView{NodeID: m.GetNodeId(), DisplayName: m.GetDisplayName(), Online: true})
	}
	return out
}

func (n *Node) CurrentParty() bridge.CurrentPartyView {
	cp := n.party.currentParty()
	if !cp.active {
		return bridge.CurrentPartyView{}
	}
	return bridge.CurrentPartyView{
		Active:    true,
		Role:      cp.role,
		Host:      string(cp.host),
		ContentID: cp.contentID,
		Title:     n.titleFor(cp.contentID),
		Viewers:   cp.viewers,
	}
}

// titleFor returns the local library display title for contentID, or "" when not
// found (e.g. a viewer watching a remote host's content this node doesn't hold).
func (n *Node) titleFor(contentID string) string {
	if contentID == "" {
		return ""
	}
	lib, err := n.Library()
	if err != nil {
		return ""
	}
	for _, t := range lib {
		if t.ContentID == contentID {
			return t.DisplayTitle
		}
	}
	return ""
}

func toTitleViews(metas []*peerv1.TitleMeta) []bridge.TitleView {
	out := make([]bridge.TitleView, 0, len(metas))
	for _, m := range metas {
		out = append(out, bridge.TitleView{
			ContentID:    m.GetContentId(),
			DisplayTitle: m.GetDisplayTitle(),
			DurationMs:   m.GetDurationMs(),
			PartyLive:    m.GetPartyLive(),
			PartyViewers: int(m.GetPartyViewers()),
			RelDir:       m.GetRelDir(),
			RootLabel:    m.GetRootLabel(),
		})
	}
	return out
}
