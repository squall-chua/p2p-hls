package media

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"

	"github.com/squall-chua/p2p-hls/internal/library"
)

// TextSubtitleTracks returns only the convertible (text) subtitle tracks.
func TextSubtitleTracks(subs []library.SubtitleTrack) []library.SubtitleTrack {
	var out []library.SubtitleTrack
	for _, s := range subs {
		if s.Kind == "text" {
			out = append(out, s)
		}
	}
	return out
}

// extractVTTArgs builds ffmpeg args to convert one subtitle track to WebVTT.
// Embedded tracks map by stream index; sidecar tracks read the sidecar file.
func extractVTTArgs(title library.Title, track library.SubtitleTrack, outVTT string) []string {
	if track.Index >= 0 {
		return []string{"-y", "-i", title.Path, "-map", fmt.Sprintf("0:%d", track.Index), "-c:s", "webvtt", "-f", "webvtt", outVTT}
	}
	return []string{"-y", "-i", track.Source, "-c:s", "webvtt", "-f", "webvtt", outVTT}
}

// timed adds the header that tells players which moment of the Segments the times in
// vtt count from. Without it they assume the very start, and show every line early.
func timed(vtt []byte) []byte {
	header := fmt.Sprintf("WEBVTT\nX-TIMESTAMP-MAP=MPEGTS:%d,LOCAL:00:00:00.000\n", int(math.Round(sourceStart*90000)))
	return append([]byte(header), bytes.TrimPrefix(vtt, []byte("WEBVTT\n"))...)
}

// extractVTT runs ffmpeg to produce a WebVTT file for one text track.
func extractVTT(ctx context.Context, runner Runner, title library.Title, track library.SubtitleTrack, outVTT string) error {
	// Write aside and rename, so a player never caches a half-extracted track.
	tmp := outVTT + ".tmp"
	if err := runner.Run(ctx, extractVTTArgs(title, track, tmp)); err != nil {
		return err
	}
	vtt, err := os.ReadFile(tmp)
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, timed(vtt), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, outVTT)
}
