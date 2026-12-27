package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/signaling"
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

// Status reports whether we are connected to signaling and, if not, why.
func (n *Node) Status() bridge.StatusView {
	switch err := n.client.Err(); {
	case err == nil:
		role := n.client.Role()
		return bridge.StatusView{
			Online:     true,
			Role:       role,
			CanInvite:  (role == "" || role == signaling.RoleAdmin) && n.inviteURL(n.sharedToken) != "",
			OneTimeUse: role != "",
		}
	case errors.Is(err, signaling.ErrBadToken):
		return bridge.StatusView{Error: "The server refused your invite. Ask for a new one."}
	case errors.Is(err, signaling.ErrNotMember):
		return bridge.StatusView{Error: "You're not in this group. Ask an admin for a new invite."}
	case errors.Is(err, signaling.ErrSuperseded):
		return bridge.StatusView{Error: "This app is already open somewhere else with the same identity."}
	default:
		return bridge.StatusView{Error: "Can't reach the server. Trying again…"}
	}
}

// Invite returns what lets someone else join this group: a new one-time invite if
// the server keeps a member list, otherwise the one the whole group shares.
func (n *Node) Invite(ctx context.Context) (bridge.InviteView, error) {
	view := func(token string) bridge.InviteView {
		link := n.inviteURL(token)
		return bridge.InviteView{Link: link, Code: codeFor(link)}
	}
	if n.client.Role() == "" {
		return view(n.sharedToken), nil
	}
	resp, err := n.client.Admin(ctx, signaling.ActionCreateInvite, "")
	if err != nil {
		return bridge.InviteView{}, err
	}
	n.hub.publish(Event{Type: "presence"}) // the count of unused invites changed
	return view(resp.Code), nil
}

// CancelInvites makes every unused one-time link stop working.
func (n *Node) CancelInvites(ctx context.Context) error {
	_, err := n.client.Admin(ctx, signaling.ActionCancelInvites, "")
	return err
}

// Members lists everyone in the group, for admins.
func (n *Node) Members(ctx context.Context) (bridge.MembersView, error) {
	resp, err := n.client.Admin(ctx, signaling.ActionListMembers, "")
	if err != nil {
		return bridge.MembersView{}, err
	}
	known := make([]bridge.PeerView, 0, len(resp.Members))
	for _, m := range resp.Members {
		known = append(known, bridge.PeerView{NodeID: m.NodeID, DisplayName: m.DisplayName})
	}
	n.rememberNames(known)
	out := bridge.MembersView{PendingInvites: resp.PendingInvites, Members: make([]bridge.MemberView, 0, len(resp.Members))}
	for _, m := range resp.Members {
		self := m.NodeID == string(n.self.NodeID())
		out.Members = append(out.Members, bridge.MemberView{
			NodeID: m.NodeID, DisplayName: m.DisplayName, Role: m.Role, Self: self,
			Online: self || n.Sees(identity.NodeID(m.NodeID)),
		})
	}
	return out, nil
}

// RemoveMember puts someone out of the group.
func (n *Node) RemoveMember(ctx context.Context, nodeID string) error {
	_, err := n.client.Admin(ctx, signaling.ActionRemoveMember, identity.NodeID(nodeID))
	return err
}

func (n *Node) Library() ([]bridge.TitleView, error) {
	n.mu.Lock()
	svc, indexer := n.catalog, n.indexer
	n.mu.Unlock()
	if svc == nil {
		return nil, nil
	}
	// Before the Titles: a file read in between is then listed twice for a moment,
	// rather than not at all.
	var pending []library.PendingFile
	if indexer != nil {
		pending = indexer.Pending()
	}
	metas, err := svc.Library()
	if err != nil {
		return nil, err
	}
	out := toTitleViews(metas)
	for _, p := range pending {
		v := bridge.TitleView{DisplayTitle: p.DisplayTitle, PendingID: p.Path}
		v.RootLabel, v.RelDir = svc.Folder(p.Path)
		out = append(out, v)
	}
	return out, nil
}

// PrepareTitle reads a pending Title ahead of the others.
func (n *Node) PrepareTitle(ctx context.Context, pendingID string) (string, error) {
	n.mu.Lock()
	indexer := n.indexer
	n.mu.Unlock()
	if indexer == nil {
		return "", errors.New("nothing is shared")
	}
	return indexer.Prepare(ctx, pendingID)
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
	names := n.Names()
	out := make([]bridge.PeerView, 0, len(ids))
	for _, id := range ids {
		out = append(out, bridge.PeerView{NodeID: id, DisplayName: names[id], Online: n.Sees(identity.NodeID(id))})
	}
	return out, nil
}

// Names returns the last known display name of everyone seen so far, since presence
// only has those of who is online.
func (n *Node) Names() map[string]string {
	n.mu.Lock()
	svc := n.catalog
	n.mu.Unlock()
	names := map[string]string{}
	if svc != nil {
		known, err := svc.Names()
		if err != nil {
			slog.Warn("can't read the names of people who are offline", "err", err)
		} else {
			names = known
		}
	}
	for _, p := range n.Presence() {
		if p.DisplayName != "" {
			names[p.NodeID] = p.DisplayName
		}
	}
	return names
}

func (n *Node) rememberNames(people []bridge.PeerView) {
	n.mu.Lock()
	svc := n.catalog
	n.mu.Unlock()
	if svc == nil {
		return
	}
	for _, p := range people {
		if p.DisplayName == "" {
			continue
		}
		if err := svc.RememberName(p.NodeID, p.DisplayName); err != nil {
			slog.Warn("can't remember a name", "err", err)
			return
		}
	}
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
