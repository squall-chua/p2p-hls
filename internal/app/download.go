package app

import (
	"context"
	"fmt"
	"os"

	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/library"
)

// Download streams the original file from host to destPath, then verifies that it has
// that Content ID (rejecting and deleting on mismatch). That catches a wrong or
// incomplete file, but not damage between the samples a Content ID covers (ADR 0009);
// send a full hash along before offering downloads in the UI.
func (n *Node) Download(ctx context.Context, host identity.NodeID, contentID, destPath string) error {
	sess, err := n.Dial(ctx, host)
	if err != nil {
		return err
	}
	tmp := destPath + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if derr := sess.DownloadTo(ctx, contentID, f); derr != nil {
		f.Close()
		os.Remove(tmp)
		return derr
	}
	if cerr := f.Close(); cerr != nil {
		os.Remove(tmp)
		return cerr
	}

	got, err := library.ContentID(tmp)
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if got != contentID {
		os.Remove(tmp)
		return fmt.Errorf("app: download integrity check failed (got %s, want %s)", got, contentID)
	}
	if rerr := os.Rename(tmp, destPath); rerr != nil {
		os.Remove(tmp)
		return rerr
	}
	return nil
}
