package e2e_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/squall-chua/p2p-hls/internal/catalog"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/peer"
	"github.com/squall-chua/p2p-hls/internal/signalserver"
	"github.com/stretchr/testify/require"
)

func startNode(t *testing.T, id *identity.Identity, wsURL string) *app.Node {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.mkv"), []byte("v"), 0o600))
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "l.db"))
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	require.NoError(t, library.NewScanner(store, e2eProber{}, []string{root}).ScanOnce(t.Context()))
	n, err := app.NewNode(t.Context(), id, "n", app.Config{SignalingURL: wsURL})
	require.NoError(t, err)
	n.SetCatalog(catalog.NewService(store, catalog.NewPolicy(catalog.VisibilityPublic), catalog.NewRequests(), nil))
	t.Cleanup(func() { n.Close() })
	return n
}

func signalURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(signalserver.New().HandleWS))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
}

func requireBrowse(t *testing.T, from *app.Node, to identity.NodeID) {
	t.Helper()
	require.Eventually(t, func() bool { return from.Sees(to) }, 5*time.Second, 10*time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	titles, err := from.Browse(ctx, to)
	require.NoError(t, err)
	require.Len(t, titles, 1)
}

// Either side restarting must not leave the other stuck on the dead session.
func TestBrowseAfterPeerRestart(t *testing.T) {
	t.Parallel()
	wsURL := signalURL(t)
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	a, b := startNode(t, idA, wsURL), startNode(t, idB, wsURL)
	requireBrowse(t, b, idA.NodeID())

	a.Close()
	require.Eventually(t, func() bool { return !b.Sees(idA.NodeID()) }, 5*time.Second, 10*time.Millisecond)
	a = startNode(t, idA, wsURL)
	requireBrowse(t, b, idA.NodeID())
	requireBrowse(t, a, idB.NodeID())
}

// A replaced process never says goodbye: its successor's offer must displace the
// session the other side still believes is healthy.
func TestNewOfferReplacesSessionThatLooksAlive(t *testing.T) {
	t.Parallel()
	wsURL := signalURL(t)
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	_, b := startNode(t, idA, wsURL), startNode(t, idB, wsURL)
	requireBrowse(t, b, idA.NodeID())
	successor := startNode(t, idA, wsURL) // the first A is still running
	requireBrowse(t, successor, idB.NodeID())
	requireBrowse(t, b, idA.NodeID())
}

func TestSimultaneousDialsConverge(t *testing.T) {
	t.Parallel()
	wsURL := signalURL(t)
	for range 5 {
		idA, _ := identity.Generate()
		idB, _ := identity.Generate()
		a, b := startNode(t, idA, wsURL), startNode(t, idB, wsURL)
		require.Eventually(t, func() bool { return a.Sees(idB.NodeID()) && b.Sees(idA.NodeID()) }, 5*time.Second, 5*time.Millisecond)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		var wg sync.WaitGroup
		var errA, errB error
		wg.Go(func() { _, errA = a.Browse(ctx, idB.NodeID()) })
		wg.Go(func() { _, errB = b.Browse(ctx, idA.NodeID()) })
		wg.Wait()
		cancel()
		require.NoError(t, errA)
		require.NoError(t, errB)
	}
}

// A dial that times out must not poison later ones.
func TestDialRecoversAfterTimeout(t *testing.T) {
	t.Parallel()
	wsURL := signalURL(t)
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	b := startNode(t, idB, wsURL)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := b.Browse(ctx, idA.NodeID()) // A isn't running yet
	require.ErrorIs(t, err, peer.ErrUnavailable)
	startNode(t, idA, wsURL)
	requireBrowse(t, b, idA.NodeID())
}
