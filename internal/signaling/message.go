// Package signaling defines the JSON messages exchanged between a Node and the
// signaling server, plus a client to speak them.
package signaling

import (
	"encoding/json"
	"fmt"
)

// MsgType identifies a signaling message.
type MsgType string

const (
	TypeChallenge        MsgType = "challenge"
	TypeRegister         MsgType = "register"
	TypePresenceSnapshot MsgType = "presence_snapshot"
	TypePresenceJoin     MsgType = "presence_join"
	TypePresenceLeave    MsgType = "presence_leave"
	TypeRelay            MsgType = "relay"
	TypeError            MsgType = "error"
	TypeAdminRequest     MsgType = "admin_request"
	TypeAdminResponse    MsgType = "admin_response"
)

// PeerInfo describes an online Node as seen via presence.
type PeerInfo struct {
	NodeID      string `json:"node_id"`
	PublicKey   []byte `json:"public_key"`
	DisplayName string `json:"display_name"`
}

// Challenge is sent by the server on connect; the client must sign Nonce.
type Challenge struct {
	Nonce []byte `json:"nonce"`
}

// Register is the client's reply: identity plus a signature over the challenge nonce.
type Register struct {
	NodeID      string `json:"node_id"`
	PublicKey   []byte `json:"public_key"`
	DisplayName string `json:"display_name"`
	Signature   []byte `json:"signature"` // Sign(nonce)
}

// PresenceSnapshot is the full set of other online Nodes, sent right after register.
type PresenceSnapshot struct {
	Peers []PeerInfo `json:"peers"`
	// Role is RoleAdmin or RoleMember on servers that keep a member list, else "".
	Role string `json:"role,omitempty"`
	// Group is what the group's admin named it, if anything.
	Group string `json:"group,omitempty"`
}

const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// PresenceJoin / PresenceLeave are incremental presence updates.
type PresenceJoin struct {
	Peer PeerInfo `json:"peer"`
}
type PresenceLeave struct {
	NodeID  string `json:"node_id"`
	Removed bool   `json:"removed,omitempty"` // an admin removed it from the group
}

// Relay carries an opaque payload from one Node to another. The server sets From.
type Relay struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Payload []byte `json:"payload"`
}

// Error is a server-reported failure.
type Error struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

// CodeNotMember is the Error code for a Node that is not in the group and brought
// no valid invite.
const CodeNotMember = "not_member"

// AdminAction is something only an admin may ask of the server.
type AdminAction string

const (
	ActionCreateInvite  AdminAction = "create_invite"
	ActionCancelInvites AdminAction = "cancel_invites"
	ActionListMembers   AdminAction = "list_members"
	ActionRemoveMember  AdminAction = "remove_member"
	ActionSetGroupName  AdminAction = "set_group_name"
)

// AdminRequest asks for Action. The AdminResponse carries the same ID.
type AdminRequest struct {
	ID     uint64      `json:"id"`
	Action AdminAction `json:"action"`
	NodeID string      `json:"node_id,omitempty"` // for ActionRemoveMember
	Name   string      `json:"name,omitempty"`    // for ActionSetGroupName
}

// AdminResponse is the result; which fields are set depends on the action.
type AdminResponse struct {
	ID             uint64   `json:"id"`
	Error          string   `json:"error,omitempty"`
	Code           string   `json:"code,omitempty"`
	ExpiresAt      int64    `json:"expires_at,omitempty"` // Unix ms
	Members        []Member `json:"members,omitempty"`
	PendingInvites int      `json:"pending_invites,omitempty"`
}

// Member is one Node that belongs to the group, online or not.
type Member struct {
	NodeID      string `json:"node_id"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	JoinedAt    int64  `json:"joined_at"` // Unix ms
}

type envelope struct {
	Type MsgType         `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Marshal wraps a message value into a typed envelope.
func Marshal(msg any) ([]byte, error) {
	var typ MsgType
	switch msg.(type) {
	case Challenge, *Challenge:
		typ = TypeChallenge
	case Register, *Register:
		typ = TypeRegister
	case PresenceSnapshot, *PresenceSnapshot:
		typ = TypePresenceSnapshot
	case PresenceJoin, *PresenceJoin:
		typ = TypePresenceJoin
	case PresenceLeave, *PresenceLeave:
		typ = TypePresenceLeave
	case Relay, *Relay:
		typ = TypeRelay
	case Error, *Error:
		typ = TypeError
	case AdminRequest, *AdminRequest:
		typ = TypeAdminRequest
	case AdminResponse, *AdminResponse:
		typ = TypeAdminResponse
	default:
		return nil, fmt.Errorf("signaling: cannot marshal unknown message %T", msg)
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{Type: typ, Data: data})
}

// Unmarshal decodes an envelope into its concrete message (returned as a pointer).
func Unmarshal(raw []byte) (MsgType, any, error) {
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", nil, err
	}
	var dst any
	switch env.Type {
	case TypeChallenge:
		dst = &Challenge{}
	case TypeRegister:
		dst = &Register{}
	case TypePresenceSnapshot:
		dst = &PresenceSnapshot{}
	case TypePresenceJoin:
		dst = &PresenceJoin{}
	case TypePresenceLeave:
		dst = &PresenceLeave{}
	case TypeRelay:
		dst = &Relay{}
	case TypeError:
		dst = &Error{}
	case TypeAdminRequest:
		dst = &AdminRequest{}
	case TypeAdminResponse:
		dst = &AdminResponse{}
	default:
		return "", nil, fmt.Errorf("signaling: unknown message type %q", env.Type)
	}
	if err := json.Unmarshal(env.Data, dst); err != nil {
		return "", nil, err
	}
	return env.Type, dst, nil
}
