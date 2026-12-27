package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/squall-chua/p2p-hls/internal/app"
	"github.com/squall-chua/p2p-hls/internal/catalog"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/signalserver"
	"github.com/stretchr/testify/require"
)

// slowProber waits to be let through.
type slowProber struct{ at, proceed chan struct{} }

func (p slowProber) Probe(ctx context.Context, path string) (library.Probe, error) {
	p.at <- struct{}{}
	<-p.proceed
	return stubProber{}.Probe(ctx, path)
}

func TestLibraryListsVideosThatAreNotReadyYet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(signalserver.New().HandleWS))
	defer srv.Close()
	id, err := identity.Generate()
	require.NoError(t, err)
	node, err := app.NewNode(t.Context(), id, "me", app.Config{SignalingURL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"})
	require.NoError(t, err)
	defer node.Close()

	root := filepath.Join(t.TempDir(), "media")
	film := filepath.Join(root, "Trips", "Film.mp4")
	require.NoError(t, os.MkdirAll(filepath.Dir(film), 0o755))
	require.NoError(t, os.WriteFile(film, []byte("bytes"), 0o600))
	store, err := library.OpenStore(filepath.Join(t.TempDir(), "i.db"))
	require.NoError(t, err)
	defer store.Close()
	prober := slowProber{make(chan struct{}), make(chan struct{})}
	sc := library.NewScanner(store, prober, []string{root})
	node.SetCatalog(catalog.NewService(store, catalog.NewPolicy(catalog.VisibilityPublic), catalog.NewRequests(), []string{root}))
	node.SetIndexer(sc)
	scanned := make(chan error, 1)
	go func() { scanned <- sc.ScanOnce(t.Context()) }()

	<-prober.at
	titles, err := node.Library()
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Equal(t, film, titles[0].PendingID)
	require.Empty(t, titles[0].ContentID)
	require.Equal(t, "Film", titles[0].DisplayTitle)
	require.Equal(t, "media", titles[0].RootLabel)
	require.Equal(t, "Trips", titles[0].RelDir)

	close(prober.proceed)
	require.NoError(t, <-scanned)
	titles, err = node.Library()
	require.NoError(t, err)
	require.Len(t, titles, 1)
	require.Empty(t, titles[0].PendingID)
	contentID, err := node.PrepareTitle(t.Context(), film)
	require.NoError(t, err, "asking just as it became ready is fine")
	require.Equal(t, titles[0].ContentID, contentID)
}
