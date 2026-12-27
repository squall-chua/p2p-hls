package app

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/peer"
	"github.com/squall-chua/p2p-hls/internal/swarm"
	peerv1 "github.com/squall-chua/p2p-hls/proto/peer/v1"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/blake3"
)

// fakeTransport records sends and serves canned peer/host segments.
type fakeTransport struct {
	peerSeg  map[string][]byte // node|segName -> bytes
	hostSeg  map[string][]byte // segName -> bytes
	playlist []byte
	unavail  map[string]bool // node -> transiently unavailable
}

func (f *fakeTransport) sendTo(identity.NodeID, *peerv1.Envelope) error { return nil }
func (f *fakeTransport) measureRTT(context.Context, identity.NodeID) (time.Duration, error) {
	return 10 * time.Millisecond, nil
}
func (f *fakeTransport) fetchSwarmSegment(_ context.Context, node identity.NodeID, req *peerv1.GetSwarmSegment) ([]byte, error) {
	if f.unavail[string(node)] {
		return nil, peer.ErrUnavailable
	}
	b, ok := f.peerSeg[string(node)+"|"+req.GetSegName()]
	if !ok {
		return nil, peer.ErrNotFound
	}
	return b, nil
}
func (f *fakeTransport) ensurePeer(identity.NodeID) error { return nil }
func (f *fakeTransport) hostPlaylist(context.Context, identity.NodeID, string, string) ([]byte, error) {
	return f.playlist, nil
}
func (f *fakeTransport) hostSegment(_ context.Context, _ identity.NodeID, _, name string) ([]byte, error) {
	b, ok := f.hostSeg[name]
	if !ok {
		return nil, peer.ErrNotFound
	}
	return b, nil
}

func plHash(seg []byte, name string) []byte {
	sum := blake3.Sum256(seg)
	return []byte("#EXTINF:4.0,\n#EXT-X-P2P-HASH:" + hex.EncodeToString(sum[:]) + "\n" + name + "\n")
}

func TestFetchSegmentPrefersVerifiedPeerThenCaches(t *testing.T) {
	seg := []byte("good-segment-bytes")
	ft := &fakeTransport{
		peerSeg:  map[string][]byte{"peerX|seg00002.ts": seg},
		hostSeg:  map[string][]byte{},
		playlist: plHash(seg, "seg00002.ts"),
	}
	ss := newSwarmSession(ft, "self", "host", "cid", swarm.RealClock(), swarm.DefaultConfig())
	ss.setPeers([]identity.NodeID{"peerX"})
	ss.eng.OnPeerHave("peerX", 2, []byte{0x01}, 1, time.Now())

	got, err := ss.FetchSegment(context.Background(), "seg00002.ts")
	require.NoError(t, err)
	require.Equal(t, seg, got)

	require.True(t, ss.eng.Have(2))
	cached, ok := ss.cache.get(2)
	require.True(t, ok)
	require.Equal(t, seg, cached)
}

func TestFetchSegmentRejectsPoisonAndDemotesThenHostFallback(t *testing.T) {
	good := []byte("the-real-bytes")
	ft := &fakeTransport{
		peerSeg:  map[string][]byte{"liar|seg00002.ts": []byte("POISON")},
		hostSeg:  map[string][]byte{"seg00002.ts": good},
		playlist: plHash(good, "seg00002.ts"),
	}
	ss := newSwarmSession(ft, "self", "host", "cid", swarm.RealClock(), swarm.DefaultConfig())
	ss.setPeers([]identity.NodeID{"liar"})
	ss.eng.OnPeerHave("liar", 2, []byte{0x01}, 1, time.Now())

	got, err := ss.FetchSegment(context.Background(), "seg00002.ts")
	require.NoError(t, err)
	require.Equal(t, good, got)
	_, ok := ss.eng.PeerHasForTest("liar", 2)
	require.False(t, ok)
}

func TestFetchSegmentTransientUnavailableDoesNotDemote(t *testing.T) {
	good := []byte("host-bytes")
	ft := &fakeTransport{
		peerSeg:  map[string][]byte{},
		hostSeg:  map[string][]byte{"seg00002.ts": good},
		playlist: plHash(good, "seg00002.ts"),
		unavail:  map[string]bool{"flaky": true},
	}
	ss := newSwarmSession(ft, "self", "host", "cid", swarm.RealClock(), swarm.DefaultConfig())
	ss.setPeers([]identity.NodeID{"flaky"})
	ss.eng.OnPeerHave("flaky", 2, []byte{0x01}, 1, time.Now())

	got, err := ss.FetchSegment(context.Background(), "seg00002.ts")
	require.NoError(t, err)
	require.Equal(t, good, got) // fell back to Host this round
	// The transiently-unavailable peer must NOT be permanently demoted.
	_, ok := ss.eng.PeerHasForTest("flaky", 2)
	require.True(t, ok, "transiently-unavailable peer must remain a candidate (not demoted)")
}

func TestFetchSegmentSkipsPeersWhenHashUnknown(t *testing.T) {
	good := []byte("real-host-bytes")
	ft := &fakeTransport{
		peerSeg:  map[string][]byte{"liar|seg00002.ts": []byte("POISON")},
		hostSeg:  map[string][]byte{"seg00002.ts": good},
		playlist: nil, // Host playlist/hash unavailable -> want == ""
	}
	ss := newSwarmSession(ft, "self", "host", "cid", swarm.RealClock(), swarm.DefaultConfig())
	ss.setPeers([]identity.NodeID{"liar"})
	ss.eng.OnPeerHave("liar", 2, []byte{0x01}, 1, time.Now())

	got, err := ss.FetchSegment(context.Background(), "seg00002.ts")
	require.NoError(t, err)
	require.Equal(t, good, got) // never served the peer's POISON; fell back to Host
}

func TestSwarmServesOnlyAudienceMembers(t *testing.T) {
	ss := newSwarmSession(&fakeTransport{}, "me", "host", "cid", swarm.RealClock(), swarm.DefaultConfig())
	ss.setPartyID("p1")
	ss.setPeers([]identity.NodeID{"me", "bob"})
	ss.store(0, []byte("SEG"))
	req := &peerv1.GetSwarmSegment{PartyId: "p1", SegName: "seg00000.ts"}

	b, release, err := ss.SwarmSegment("bob", req)
	require.NoError(t, err)
	require.Equal(t, "SEG", string(b))
	release()
	_, _, err = ss.SwarmSegment("stranger", req)
	require.ErrorIs(t, err, peer.ErrDenied)
	_, _, err = ss.SwarmSegment("bob", &peerv1.GetSwarmSegment{PartyId: "other", SegName: "seg00000.ts"})
	require.ErrorIs(t, err, peer.ErrDenied)

	ss.OnSwarmHave("stranger", &peerv1.SwarmHave{Bitmap: []byte{1}, Epoch: 1})
	_, known := ss.eng.PeerHasForTest("stranger", 0)
	require.False(t, known, "a stranger can't make itself a source")
}
