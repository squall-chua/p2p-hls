package bridge

import (
	"context"
	"net/http"
)

// GroupRequest is an invite to a group, or what it takes to start one.
type GroupRequest struct {
	Invite    string `json:"invite"`    // a link or a code
	OwnerKey  string `json:"ownerKey"`  // set to start a group instead
	GroupName string `json:"groupName"` // of the group to start
}

// InviteView lets one more person into the group. Code is the short form, or "" if
// only the link will do.
type InviteView struct {
	Link string `json:"link"`
	Code string `json:"code"`
}

// SetupRequest is what the User enters on first run.
type SetupRequest struct {
	GroupRequest
	DisplayName  string `json:"displayName"`
	SharedFolder string `json:"sharedFolder"` // optional
}

// SetSetup makes the UI show the first-run screen and send its answers to fn. An
// error from fn is shown to the User, who can try again.
func (b *Bridge) SetSetup(fn func(context.Context, SetupRequest) error) {
	b.mu.Lock()
	b.setup = fn
	b.mu.Unlock()
}

func handleSetup(w http.ResponseWriter, r *http.Request, fn func(context.Context, SetupRequest) error) {
	handleChange(w, r, func(req SetupRequest) error { return fn(r.Context(), req) })
}
