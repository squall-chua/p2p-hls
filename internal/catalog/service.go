package catalog

import (
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/peer"
	peerv1 "github.com/squall-chua/p2p-hls/proto/peer/v1"
)

// PartyProvider reports live Watch Party state for a Title so Browse can annotate
// it. Optional: a nil provider means "no parties".
type PartyProvider interface {
	LiveParty(contentID string) (live bool, viewers int)
}

// Service answers browse RPCs from Viewers, enforcing the access Policy.
// It implements peer.RequestHandler.
type Service struct {
	store      *library.Store
	policy     *Policy
	reqs       *Requests
	party      PartyProvider
	roots      []string
	rootLabels map[string]string
}

// SetPartyProvider installs the source of live-party annotations for Browse.
func (s *Service) SetPartyProvider(p PartyProvider) { s.party = p }

// NewService wires the Store, Policy, Requests and the Shared folder roots (used
// to derive each Title's Folder).
func NewService(store *library.Store, policy *Policy, reqs *Requests, roots []string) *Service {
	return &Service{
		store:      store,
		policy:     policy,
		reqs:       reqs,
		roots:      roots,
		rootLabels: buildRootLabels(roots),
	}
}

// Browse returns the Catalog visible to remote, or peer.ErrDenied.
func (s *Service) Browse(remote identity.NodeID) ([]*peerv1.TitleMeta, error) {
	if !s.policy.Allowed(remote) {
		return nil, peer.ErrDenied
	}
	titles, err := s.store.All()
	if err != nil {
		return nil, err
	}
	out := make([]*peerv1.TitleMeta, 0, len(titles))
	for _, t := range titles {
		out = append(out, s.toMeta(t))
	}
	return out, nil
}

// Library returns every Title in the owner's Library, annotated (no access filter).
func (s *Service) Library() ([]*peerv1.TitleMeta, error) {
	titles, err := s.store.All()
	if err != nil {
		return nil, err
	}
	out := make([]*peerv1.TitleMeta, 0, len(titles))
	for _, t := range titles {
		out = append(out, s.toMeta(t))
	}
	return out, nil
}

// Folder returns where the Library shows a file: under which Shared folder's label, and
// in which directory below it.
func (s *Service) Folder(path string) (rootLabel, relDir string) {
	return folderFor(path, s.roots, s.rootLabels)
}

// GetMetadata returns one Title's metadata, or peer.ErrDenied/peer.ErrNotFound.
func (s *Service) GetMetadata(remote identity.NodeID, contentID string) (*peerv1.TitleMeta, error) {
	if !s.policy.Allowed(remote) {
		return nil, peer.ErrDenied
	}
	t, ok, err := s.store.Get(contentID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, peer.ErrNotFound
	}
	return s.toMeta(t), nil
}

// LiveParties lists the Titles that currently have a live Watch Party, for an
// access-granted remote (same gate as Browse). Reuses the PartyProvider so it
// stays consistent with Browse's per-Title annotation; a nil provider yields none.
func (s *Service) LiveParties(remote identity.NodeID) ([]*peerv1.LivePartyMeta, error) {
	if !s.policy.Allowed(remote) {
		return nil, peer.ErrDenied
	}
	if s.party == nil {
		return nil, nil
	}
	titles, err := s.store.All()
	if err != nil {
		return nil, err
	}
	var out []*peerv1.LivePartyMeta
	for _, t := range titles {
		if live, viewers := s.party.LiveParty(t.ContentID); live {
			out = append(out, &peerv1.LivePartyMeta{ContentId: t.ContentID, Viewers: int32(viewers)})
		}
	}
	return out, nil
}

// RequestAccess records a pending access request from remote.
func (s *Service) RequestAccess(remote identity.NodeID, message string) error {
	s.reqs.Add(remote, message)
	return nil
}

// Requests exposes the pending-request register.
func (s *Service) Requests() *Requests { return s.reqs }

// Allowed reports whether node passes this catalog's access policy. Exposed so
// other subsystems (e.g. watch-party admission) reuse the same decision.
func (s *Service) Allowed(node identity.NodeID) bool { return s.policy.Allowed(node) }

// LoadApprovals restores access granted in earlier runs.
func (s *Service) LoadApprovals() error {
	ids, err := s.store.Approvals()
	for _, id := range ids {
		s.policy.SetApproved(identity.NodeID(id), true)
	}
	return err
}

// Approve allows the Node, now and after a restart, and clears its pending request.
func (s *Service) Approve(node identity.NodeID) error {
	if err := s.store.AddApproval(string(node)); err != nil {
		return err
	}
	s.reqs.Take(node)
	s.policy.SetApproved(node, true)
	return nil
}

// Revoke withdraws an approval. Nodes on the config's allow_list stay allowed.
func (s *Service) Revoke(node identity.NodeID) error {
	s.policy.SetApproved(node, false) // first: a storage error must not leave access open
	return s.store.RemoveApproval(string(node))
}

// RememberName keeps a Node's display name for when it is offline.
func (s *Service) RememberName(node, name string) error { return s.store.RememberName(node, name) }

// Names returns the last known display name of every Node seen so far.
func (s *Service) Names() (map[string]string, error) { return s.store.Names() }

// Approvals lists the Nodes approved from the UI.
func (s *Service) Approvals() ([]string, error) { return s.store.Approvals() }

// Reject clears a pending request without granting access. It does not block the
// Node, so it may request again later.
func (s *Service) Reject(node identity.NodeID) {
	s.reqs.Take(node)
}

func (s *Service) toMeta(t library.Title) *peerv1.TitleMeta {
	m := &peerv1.TitleMeta{
		ContentId:     t.ContentID,
		DisplayTitle:  t.DisplayTitle,
		DurationMs:    t.DurationMS,
		Container:     t.Container,
		VideoCodec:    t.VideoCodec,
		AudioCodecs:   t.AudioCodecs,
		Width:         int32(t.Width),
		Height:        int32(t.Height),
		SizeBytes:     t.Size,
		HlsCompatible: t.HLSCompatible,
	}
	m.RootLabel, m.RelDir = folderFor(t.Path, s.roots, s.rootLabels)
	for _, sub := range t.Subtitles {
		m.Subtitles = append(m.Subtitles, &peerv1.SubtitleTrack{
			Id: sub.ID, Language: sub.Language, Label: sub.Label, Kind: sub.Kind,
		})
	}
	if s.party != nil {
		if live, viewers := s.party.LiveParty(t.ContentID); live {
			m.PartyLive = true
			m.PartyViewers = int32(viewers)
		}
	}
	return m
}
