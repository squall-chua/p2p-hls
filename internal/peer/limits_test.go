package peer

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	peerv1 "github.com/squall-chua/p2p-hls/proto/peer/v1"
	"github.com/stretchr/testify/require"
)

// Transfers larger than the send buffer share one drain signal; none may starve.
func TestConcurrentLargeTransfersAllComplete(t *testing.T) {
	viewer, host, _ := connectPair(t)
	seg := bytes.Repeat([]byte("S"), 4<<20)
	host.SetMediaHandler(&fakeMedia{segment: seg})
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second) // under the 10s stall timeout
	defer cancel()
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() {
			got, err := viewer.GetSegment(ctx, "cid", "seg00000.ts")
			if err == nil && !bytes.Equal(got, seg) {
				err = fmt.Errorf("corrupt transfer")
			}
			errs[i] = err
		})
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
}

// One message above the SCTP receive buffer (1 MiB) wedges the connection.
func TestBrowseCatalogLargerThanReceiveBuffer(t *testing.T) {
	viewer, _, h := connectPair(t)
	var titles []*peerv1.TitleMeta
	for i := range 3000 {
		titles = append(titles, &peerv1.TitleMeta{ContentId: fmt.Sprintf("%064d", 2999-i), DisplayTitle: strings.Repeat("x", 600)})
	}
	h.allow(titles...)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got, err := viewer.Browse(ctx)
	require.NoError(t, err)
	require.Len(t, got, 3000)
	for i, m := range got {
		require.Equal(t, fmt.Sprintf("%064d", i), m.GetContentId())
	}
	_, err = viewer.Ping(ctx, "still alive")
	require.NoError(t, err)
}

func TestOversizeReplyIsReportedNotDropped(t *testing.T) {
	viewer, host, _ := connectPair(t)
	host.SetMediaHandler(&fakeMedia{playlist: make([]byte, maxControlMessage+1)})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, _, err := viewer.GetPlaylist(ctx, "cid", "index.m3u8")
	require.ErrorContains(t, err, "too large")
}

func TestRemoteCloseEndsSession(t *testing.T) {
	viewer, host, _ := connectPair(t)
	require.NoError(t, host.Close())
	select {
	case <-viewer.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("viewer never noticed the host closing")
	}
	_, err := viewer.Browse(context.Background())
	require.ErrorIs(t, err, ErrUnavailable)
}
