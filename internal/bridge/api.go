package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/squall-chua/p2p-hls/internal/peer"
)

type SelfView struct {
	NodeID      string `json:"nodeId"`
	DisplayName string `json:"displayName"`
}

// StatusView is the Node's connection to the signaling server. Error says why it
// is offline, in words for the User.
type StatusView struct {
	Online     bool   `json:"online"`
	Error      string `json:"error"`
	Role       string `json:"role"` // "admin" | "member" | "" if the server keeps no member list
	CanInvite  bool   `json:"canInvite"`
	OneTimeUse bool   `json:"oneTimeUse"` // each invite link works once
}

// MembersView is the group as an admin sees it.
type MembersView struct {
	Members        []MemberView `json:"members"`
	PendingInvites int          `json:"pendingInvites"` // unused invite links
}
type MemberView struct {
	NodeID      string `json:"nodeId"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
	Online      bool   `json:"online"`
	Self        bool   `json:"self"`
}
type PeerView struct {
	NodeID      string `json:"nodeId"`
	DisplayName string `json:"displayName"`
	Online      bool   `json:"online"`
}

// RequestView is one pending library-access request shown to the owner.
type RequestView struct {
	NodeID      string `json:"nodeId"`
	DisplayName string `json:"displayName"` // resolved from presence; "" when unknown
	Message     string `json:"message"`     // optional message the requester attached
}
type TitleView struct {
	ContentID    string `json:"contentId"`
	DisplayTitle string `json:"displayTitle"`
	DurationMs   int64  `json:"durationMs"`
	PartyLive    bool   `json:"partyLive"`
	PartyViewers int    `json:"partyViewers"`
	RelDir       string `json:"relDir"`    // Title's dir relative to its Shared-folder root; "" = root level
	RootLabel    string `json:"rootLabel"` // disambiguated basename of that Shared folder
	// PendingID is set, and ContentID isn't, until this Node has read the file. Only in
	// its own Library.
	PendingID string `json:"pendingId,omitempty"`
}

// LivePartyView is one live Watch Party on a peer's Library: which Title and its
// current Viewer count. Returned by the lightweight live-parties poll so a browsing
// Viewer can surface "Join" without re-fetching the whole Catalog.
type LivePartyView struct {
	ContentID string `json:"contentId"`
	Viewers   int    `json:"viewers"`
}

// PartyView is a live Watch Party the User could join.
type PartyView struct {
	Host      string `json:"host"`
	HostName  string `json:"hostName"`
	ContentID string `json:"contentId"`
	Title     string `json:"title"`
	Viewers   int    `json:"viewers"`
}

// CurrentPartyView is the node's active watch party for the "Now watching" panel.
// Active is false when the node is not in a party (other fields zero).
type CurrentPartyView struct {
	Active    bool   `json:"active"`
	Role      string `json:"role"` // "host" | "viewer"
	Host      string `json:"host"` // host nodeId; powers the /watch/{host}/{contentId} link
	ContentID string `json:"contentId"`
	Title     string `json:"title"` // display title when locally known (host side); else ""
	Viewers   int    `json:"viewers"`
}

// Control is the set of Node operations the API exposes. Bridge depends on this
// interface, not on *app.Node, so handlers unit-test against a fake.
type Control interface {
	Self() SelfView
	Status() StatusView
	Invite(ctx context.Context) (InviteView, error)
	CancelInvites(ctx context.Context) error
	Members(ctx context.Context) (MembersView, error)
	RemoveMember(ctx context.Context, nodeID string) error
	Presence() []PeerView
	Names() map[string]string // by Node ID, also of those who are offline
	Library() ([]TitleView, error)
	// PrepareTitle reads a pending Title ahead of the others and returns its Content ID.
	PrepareTitle(ctx context.Context, pendingID string) (contentID string, err error)
	Catalog(ctx context.Context, peer string) ([]TitleView, error)         // ErrDenied -> 403
	LiveParties(ctx context.Context, peer string) ([]LivePartyView, error) // ErrDenied -> 403
	RequestAccess(ctx context.Context, peer, message string) error
	PendingRequests() []RequestView
	Approve(peer string) error
	Reject(peer string) error
	Approvals() ([]PeerView, error)
	Revoke(peer string) error
	StartParty(contentID string) string
	JoinParty(ctx context.Context, host, contentID string) error
	LeaveParty()
	EndParty(reason string)
	Audience() []PeerView
	CurrentParty() CurrentPartyView
	Parties() []PartyView // that others host and we may join
}

// SetControl installs the Node adapter that backs the /api/* command handlers.
func (b *Bridge) SetControl(c Control) {
	b.mu.Lock()
	b.control = c
	b.mu.Unlock()
}

// apiAuthOK checks the bearer token (Authorization header) and origin.
func (b *Bridge) apiAuthOK(r *http.Request) bool {
	if !b.originOK(r) {
		return false
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return tok == b.token
}

// writeJSON encodes v as JSON with status 200.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// statusForErr maps domain errors to HTTP status codes.
func statusForErr(err error) int {
	switch {
	case errors.Is(err, peer.ErrDenied):
		return http.StatusForbidden
	case errors.Is(err, peer.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, peer.ErrUnavailable), errors.Is(err, peer.ErrBusy):
		return http.StatusServiceUnavailable // retryable
	default:
		return http.StatusBadGateway
	}
}

// splitPeerPath returns the path segment after prefix, and the trailing action (or "").
// e.g. peers/n9/catalog -> ("n9", "catalog").
func splitPeerPath(path, prefix string) (id, action string, ok bool) {
	rest := strings.TrimPrefix(path, prefix)
	if rest == path {
		return "", "", false
	}
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 1 {
		return parts[0], "", true
	}
	return parts[0], parts[1], true
}

func (b *Bridge) handleAPI(w http.ResponseWriter, r *http.Request) {
	if !b.apiAuthOK(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	b.mu.Lock()
	c, setup, shell := b.control, b.setup, b.shell
	b.mu.Unlock()
	if shell != nil && handleShell(w, r, path, shell) {
		return
	}
	if setup != nil && path == "setup" && r.Method == http.MethodPost {
		handleSetup(w, r, setup)
		return
	}
	if c == nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case path == "status" && r.Method == http.MethodGet:
		writeJSON(w, c.Status())
	case path == "invites" && r.Method == http.MethodPost:
		invite, err := c.Invite(r.Context())
		if err != nil {
			http.Error(w, err.Error(), statusForErr(err))
			return
		}
		writeJSON(w, invite)
	case path == "invites/cancel" && r.Method == http.MethodPost:
		if err := c.CancelInvites(r.Context()); err != nil {
			http.Error(w, err.Error(), statusForErr(err))
			return
		}
		w.WriteHeader(http.StatusOK)
	case path == "members" && r.Method == http.MethodGet:
		members, err := c.Members(r.Context())
		if err != nil {
			http.Error(w, err.Error(), statusForErr(err))
			return
		}
		writeJSON(w, members)
	case strings.HasPrefix(path, "members/") && r.Method == http.MethodPost:
		id, action, _ := splitPeerPath(path, "members/")
		if action != "remove" {
			http.NotFound(w, r)
			return
		}
		if err := c.RemoveMember(r.Context(), id); err != nil {
			http.Error(w, err.Error(), statusForErr(err))
			return
		}
		w.WriteHeader(http.StatusOK)
	case path == "self" && r.Method == http.MethodGet:
		writeJSON(w, c.Self())
	case path == "names" && r.Method == http.MethodGet:
		writeJSON(w, c.Names())
	case path == "presence" && r.Method == http.MethodGet:
		writeJSON(w, c.Presence())
	case path == "library" && r.Method == http.MethodGet:
		lib, err := c.Library()
		if err != nil {
			http.Error(w, err.Error(), statusForErr(err))
			return
		}
		writeJSON(w, lib)
	case path == "library/prepare" && r.Method == http.MethodPost:
		var body struct {
			PendingID string `json:"pendingId"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		id, err := c.PrepareTitle(r.Context(), body.PendingID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		writeJSON(w, map[string]string{"contentId": id})
	case path == "requests" && r.Method == http.MethodGet:
		writeJSON(w, c.PendingRequests())
	case path == "approvals" && r.Method == http.MethodGet:
		peers, err := c.Approvals()
		if err != nil {
			http.Error(w, err.Error(), statusForErr(err))
			return
		}
		writeJSON(w, peers)
	case strings.HasPrefix(path, "approvals/") && r.Method == http.MethodPost:
		id, action, _ := splitPeerPath(path, "approvals/")
		if action != "revoke" {
			http.NotFound(w, r)
			return
		}
		if err := c.Revoke(id); err != nil {
			http.Error(w, err.Error(), statusForErr(err))
			return
		}
		w.WriteHeader(http.StatusOK)
	case strings.HasPrefix(path, "peers/"):
		id, action, _ := splitPeerPath(path, "peers/")
		switch {
		case action == "catalog" && r.Method == http.MethodGet:
			cat, err := c.Catalog(r.Context(), id)
			if err != nil {
				http.Error(w, err.Error(), statusForErr(err))
				return
			}
			writeJSON(w, cat)
		case action == "live-parties" && r.Method == http.MethodGet:
			parties, err := c.LiveParties(r.Context(), id)
			if err != nil {
				http.Error(w, err.Error(), statusForErr(err))
				return
			}
			writeJSON(w, parties)
		case action == "request-access" && r.Method == http.MethodPost:
			var body struct {
				Message string `json:"message"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if err := c.RequestAccess(r.Context(), id, body.Message); err != nil {
				http.Error(w, err.Error(), statusForErr(err))
				return
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			http.NotFound(w, r)
		}
	case strings.HasPrefix(path, "requests/") && r.Method == http.MethodPost:
		id, action, _ := splitPeerPath(path, "requests/")
		var err error
		switch action {
		case "approve":
			err = c.Approve(id)
		case "reject":
			err = c.Reject(id)
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), statusForErr(err))
			return
		}
		w.WriteHeader(http.StatusOK)
	case path == "party/audience" && r.Method == http.MethodGet:
		writeJSON(w, c.Audience())
	case path == "parties" && r.Method == http.MethodGet:
		writeJSON(w, c.Parties())
	case path == "party/current" && r.Method == http.MethodGet:
		writeJSON(w, c.CurrentParty())
	case strings.HasPrefix(path, "party/") && r.Method == http.MethodPost:
		switch strings.TrimPrefix(path, "party/") {
		case "start":
			var body struct {
				ContentID string `json:"contentId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			writeJSON(w, map[string]string{"partyId": c.StartParty(body.ContentID)})
		case "join":
			var body struct {
				HostNodeID string `json:"hostNodeId"`
				ContentID  string `json:"contentId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if err := c.JoinParty(r.Context(), body.HostNodeID, body.ContentID); err != nil {
				http.Error(w, err.Error(), statusForErr(err))
				return
			}
			w.WriteHeader(http.StatusOK)
		case "leave":
			c.LeaveParty()
			w.WriteHeader(http.StatusOK)
		case "end":
			c.EndParty("host ended the party")
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}
