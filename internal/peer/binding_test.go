package peer

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/stretchr/testify/require"
)

func TestSignVerifySignalRoundTrip(t *testing.T) {
	id, _ := identity.Generate()
	desc := webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: "v=0\r\na=fingerprint:sha-256 AA:BB\r\n"}

	s, err := SignSignal(id, "bob", desc)
	require.NoError(t, err)
	require.Equal(t, string(id.NodeID()), s.From)

	gotDesc, err := VerifySignal("bob", s)
	require.NoError(t, err)
	require.Equal(t, desc.SDP, gotDesc.SDP)
	require.Equal(t, desc.Type, gotDesc.Type)
}

func TestVerifyRejectsTamperedSDP(t *testing.T) {
	id, _ := identity.Generate()
	desc := webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: "original"}
	s, _ := SignSignal(id, "bob", desc)
	s.SDP = []byte(`{"type":"offer","sdp":"tampered"}`)
	_, err := VerifySignal("bob", s)
	require.Error(t, err)
}

func TestVerifyRejectsMismatchedNodeID(t *testing.T) {
	id, _ := identity.Generate()
	desc := webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: "x"}
	s, _ := SignSignal(id, "bob", desc)
	s.From = "not-the-real-fingerprint"
	_, err := VerifySignal("bob", s)
	require.Error(t, err)
}

// A malicious signaling server can choose the login challenge. Signing it must
// not yield something peers accept as a signed SDP.
func TestLoginChallengeSignatureIsNotAValidSignal(t *testing.T) {
	victim, _ := identity.Generate()
	sdp, _ := json.Marshal(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: "attacker"})
	s := SignedSignal{From: string(victim.NodeID()), To: "bob", Timestamp: time.Now().Unix(), PublicKey: victim.PublicKey(), SDP: sdp}
	for _, challenge := range [][]byte{sdp, s.signedBytes()} {
		s.Signature = victim.Sign(identity.DomainRegister, challenge)
		_, err := VerifySignal("bob", s)
		require.ErrorContains(t, err, "signature verification failed")
	}
}

func TestVerifyRejectsRedirectedAndStaleSignals(t *testing.T) {
	id, _ := identity.Generate()
	s, _ := SignSignal(id, "bob", webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: "x"})
	_, err := VerifySignal("carol", s)
	require.ErrorContains(t, err, "another node")

	s.Timestamp = time.Now().Add(-time.Hour).Unix()
	_, err = VerifySignal("bob", s)
	require.ErrorContains(t, err, "signature verification failed", "timestamp is covered by the signature")
	s.Signature = id.Sign(identity.DomainSignal, s.signedBytes())
	_, err = VerifySignal("bob", s)
	require.ErrorContains(t, err, "timestamp")
}
