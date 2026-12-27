package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/signalserver"
	"github.com/stretchr/testify/require"
)

func TestNodeFindsPartiesOfThoseWhoAllowIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(signalserver.New().HandleWS))
	defer srv.Close()
	cfg := app.Config{SignalingURL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()

	idHost, _ := identity.Generate()
	idViewer, _ := identity.Generate()
	host, err := app.NewNode(ctx, idHost, "host", cfg)
	require.NoError(t, err)
	defer host.Close()
	host.SetCatalog(hostLibrary(t))
	titles, err := host.Library()
	require.NoError(t, err)
	cid := titles[0].ContentID
	host.StartParty(cid)

	viewer, err := app.NewNode(ctx, idViewer, "viewer", cfg)
	require.NoError(t, err)
	defer viewer.Close()
	events, stop := viewer.Events().Subscribe() // the UI is open
	defer stop()
	require.Eventually(t, func() bool { return viewer.Sees(idHost.NodeID()) }, 5*time.Second, 25*time.Millisecond)

	// Not allowed to see their videos: what they are watching stays private.
	_, err = viewer.LiveParties(ctx, string(idHost.NodeID()))
	require.Error(t, err)
	require.Never(t, func() bool { return len(viewer.Parties()) > 0 }, 2*time.Second, 50*time.Millisecond)

	require.NoError(t, host.ApproveAccess(idViewer.NodeID()))
	want := []bridge.PartyView{{Host: string(idHost.NodeID()), HostName: "host", ContentID: cid, Title: "Film"}}
	require.Eventually(t, func() bool { return len(viewer.Parties()) == 1 }, 15*time.Second, 50*time.Millisecond)
	require.Equal(t, want, viewer.Parties())
	announced := func() bool {
		for {
			select {
			case e := <-events:
				if strings.Contains(e, `"parties"`) {
					return true
				}
			default:
				return false
			}
		}
	}
	require.Eventually(t, announced, 2*time.Second, 25*time.Millisecond)

	require.NoError(t, host.Close())
	require.Eventually(t, func() bool { return len(viewer.Parties()) == 0 }, 15*time.Second, 50*time.Millisecond)
	require.Eventually(t, announced, 2*time.Second, 25*time.Millisecond)
}

// A Node is in one party at a time, or the one it left would go on without anyone
// at the controls, or count a Viewer who isn't there.
func TestJoiningEndsTheOtherParty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(signalserver.New().HandleWS))
	defer srv.Close()
	cfg := app.Config{SignalingURL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var nodes []*app.Node
	var ids []identity.NodeID
	var cids []string
	for _, name := range []string{"a", "b", "me"} {
		id, _ := identity.Generate()
		n, err := app.NewNode(ctx, id, name, cfg)
		require.NoError(t, err)
		defer n.Close()
		n.SetCatalog(hostLibrary(t))
		lib, err := n.Library()
		require.NoError(t, err)
		nodes, ids, cids = append(nodes, n), append(ids, id.NodeID()), append(cids, lib[0].ContentID)
	}
	a, b, me := nodes[0], nodes[1], nodes[2]
	for i, host := range nodes[:2] {
		require.NoError(t, host.ApproveAccess(ids[2]))
		host.StartParty(cids[i])
		require.Eventually(t, func() bool { return me.Sees(ids[i]) }, 5*time.Second, 25*time.Millisecond)
	}

	me.StartParty(cids[2])
	require.NoError(t, me.JoinParty(ctx, string(ids[0]), cids[0]))
	require.Equal(t, "viewer", me.CurrentParty().Role)
	require.Len(t, a.Audience(), 1)

	require.NoError(t, me.JoinParty(ctx, string(ids[1]), cids[1]))
	require.Equal(t, string(ids[1]), me.CurrentParty().Host)
	require.Len(t, b.Audience(), 1)
	require.Eventually(t, func() bool { return len(a.Audience()) == 0 }, 5*time.Second, 25*time.Millisecond)

	me.StartParty(cids[2])
	require.Eventually(t, func() bool { return len(b.Audience()) == 0 }, 5*time.Second, 25*time.Millisecond)
}
