package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/stretchr/testify/require"
)

// One-time invites end to end: real Nodes, set up as a User would, against the
// Cloudflare server.
func TestWorkerInviteJoinAndRemove(t *testing.T) {
	base := os.Getenv("SIGNALING_WORKER_URL")
	if base == "" {
		t.Skip("needs the Worker; run make worker-test")
	}
	t.Setenv("P2P_HLS_SERVER", "http"+strings.TrimPrefix(base, "ws"))
	join := func(name string, req bridge.GroupRequest) (*app.Node, *identity.Identity, error) {
		id, err := identity.Generate()
		require.NoError(t, err)
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := app.Setup(t.Context(), id, path, bridge.SetupRequest{GroupRequest: req, DisplayName: name}); err != nil {
			return nil, nil, err
		}
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "s3cret", "the owner key must not be stored")
		_, code, _ := strings.Cut(req.Invite, "-")
		require.True(t, code == "" || !strings.Contains(string(raw), code), "nor used codes")
		cfg, err := app.LoadConfig(path)
		require.NoError(t, err)
		require.Equal(t, "Film club", cfg.Groups[0].Name, "everyone learns the group's name")
		n, err := app.NewNode(t.Context(), id, name, cfg)
		require.NoError(t, err)
		t.Cleanup(func() { n.Close() })
		return n, id, nil
	}

	_, _, err := join("mallory", bridge.GroupRequest{OwnerKey: "guess", GroupName: "Film club"})
	require.ErrorContains(t, err, "isn't the server's owner key")
	_, _, err = join("olive", bridge.GroupRequest{OwnerKey: "s3cret"})
	require.ErrorContains(t, err, "give the group a name")
	start := bridge.GroupRequest{OwnerKey: " s3cret ", GroupName: "Film club"}
	admin, _, err := join("olive", start)
	require.NoError(t, err)
	require.Equal(t, bridge.StatusView{Online: true, Role: "admin", CanInvite: true, OneTimeUse: true}, admin.Status())
	invite, err := admin.Invite(t.Context())
	require.NoError(t, err)
	require.Regexp(t, `^[a-z0-9]{10}-[0-9a-f]{32}$`, invite.Code)

	other, otherID, err := join("other", start)
	require.NoError(t, err)
	stolen, err := other.Invite(t.Context())
	require.NoError(t, err)
	group, _, _ := strings.Cut(invite.Code, "-")
	_, secret, _ := strings.Cut(stolen.Code, "-")
	_, _, err = join("eve", bridge.GroupRequest{Invite: group + "-" + secret})
	require.ErrorContains(t, err, "already been used", "an invite is for one group")

	bob, bobID, err := join("bob", bridge.GroupRequest{Invite: invite.Code})
	require.NoError(t, err)
	require.Equal(t, bridge.StatusView{Online: true, Role: "member", OneTimeUse: true}, bob.Status())
	_, _, err = join("carol", bridge.GroupRequest{Invite: invite.Link})
	require.ErrorContains(t, err, "already been used")
	require.False(t, admin.Sees(otherID.NodeID()), "groups don't see each other")

	require.Eventually(t, func() bool { return admin.Sees(bobID.NodeID()) }, 2*time.Second, 10*time.Millisecond)
	sess, err := admin.Dial(t.Context(), bobID.NodeID())
	require.NoError(t, err)
	members, err := admin.Members(t.Context())
	require.NoError(t, err)
	require.Len(t, members.Members, 2)
	require.True(t, members.Members[0].Self)
	require.True(t, members.Members[1].Online)

	require.NoError(t, admin.RemoveMember(t.Context(), string(bobID.NodeID())))
	select {
	case <-sess.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("removing a member must end the direct connection too")
	}
	require.Eventually(t, func() bool { return strings.Contains(bob.Status().Error, "not in this group") }, 3*time.Second, 10*time.Millisecond)
}
