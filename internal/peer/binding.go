package peer

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/squall-chua/p2p-hls/internal/identity"
)

// SignedSignal is a WebRTC SDP carried over the (untrusted) signaling server,
// signed by the sender's Ed25519 key. Signing the SDP binds the Node identity to
// the DTLS fingerprint inside it (ADR 0003). The signature also covers the
// recipient and a timestamp, so a signal can't be redirected or replayed later.
type SignedSignal struct {
	From      string `json:"from"`       // sender NodeID
	To        string `json:"to"`         // recipient NodeID
	Timestamp int64  `json:"timestamp"`  // unix seconds at signing
	PublicKey []byte `json:"public_key"` // sender Ed25519 public key
	SDP       []byte `json:"sdp"`        // json-encoded webrtc.SessionDescription
	Signature []byte `json:"signature"`  // Sign(DomainSignal, signedBytes)
}

// maxSignalAge bounds how far a signal's timestamp may be from our clock. It is
// generous because home machines' clocks drift.
const maxSignalAge = 5 * time.Minute

// signedBytes is the unambiguous encoding of the fields the signature covers.
func (s SignedSignal) signedBytes() []byte {
	b := binary.BigEndian.AppendUint64(nil, uint64(s.Timestamp))
	b = binary.BigEndian.AppendUint32(b, uint32(len(s.To)))
	b = append(b, s.To...)
	return append(b, s.SDP...)
}

// SignSignal serializes a session description and signs it for one recipient.
func SignSignal(id *identity.Identity, to identity.NodeID, desc webrtc.SessionDescription) (SignedSignal, error) {
	sdp, err := json.Marshal(desc)
	if err != nil {
		return SignedSignal{}, err
	}
	s := SignedSignal{
		From:      string(id.NodeID()),
		To:        string(to),
		Timestamp: time.Now().Unix(),
		PublicKey: id.PublicKey(),
		SDP:       sdp,
	}
	s.Signature = id.Sign(identity.DomainSignal, s.signedBytes())
	return s, nil
}

// VerifySignal checks the identity binding, that the signal is addressed to self
// and that it is recent, then returns the session description.
func VerifySignal(self identity.NodeID, s SignedSignal) (webrtc.SessionDescription, error) {
	pub := ed25519.PublicKey(s.PublicKey)
	if len(pub) != ed25519.PublicKeySize {
		return webrtc.SessionDescription{}, fmt.Errorf("peer: bad public key length")
	}
	if identity.NodeIDFromPublicKey(pub) != identity.NodeID(s.From) {
		return webrtc.SessionDescription{}, fmt.Errorf("peer: From does not match public key fingerprint")
	}
	if !identity.Verify(pub, identity.DomainSignal, s.signedBytes(), s.Signature) {
		return webrtc.SessionDescription{}, fmt.Errorf("peer: signature verification failed")
	}
	if s.To != string(self) {
		return webrtc.SessionDescription{}, fmt.Errorf("peer: signal is addressed to another node")
	}
	if age := time.Since(time.Unix(s.Timestamp, 0)); age.Abs() > maxSignalAge {
		return webrtc.SessionDescription{}, fmt.Errorf("peer: signal timestamp is off by %s; check both machines' clocks", age.Round(time.Second))
	}
	var desc webrtc.SessionDescription
	if err := json.Unmarshal(s.SDP, &desc); err != nil {
		return webrtc.SessionDescription{}, err
	}
	return desc, nil
}

// Encode serializes a SignedSignal to JSON for relay transport.
func (s SignedSignal) Encode() ([]byte, error) { return json.Marshal(s) }

// DecodeSignedSignal deserializes a SignedSignal from relay JSON.
func DecodeSignedSignal(raw []byte) (SignedSignal, error) {
	var s SignedSignal
	err := json.Unmarshal(raw, &s)
	return s, err
}
