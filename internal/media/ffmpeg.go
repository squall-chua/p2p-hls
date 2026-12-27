// Package media produces HLS renditions of Titles via ffmpeg and serves them.
package media

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/squall-chua/p2p-hls/internal/library"
	"github.com/squall-chua/p2p-hls/internal/proc"
)

// Runner executes an ffmpeg invocation. Implemented by ExecRunner; faked in tests.
type Runner interface {
	Run(ctx context.Context, args []string) error
}

// videoCopyable / audioCopyable encode the strict ADR codec rule.
func videoCopyable(codec string) bool {
	c := strings.ToLower(codec)
	return c == "h264" || c == "avc1"
}
func audioCopyable(codec string) bool {
	c := strings.ToLower(codec)
	return c == "aac" || c == "mp3"
}

// ffmpeg starts MPEG-TS at 1.4s, and later still if the first frames are out of order,
// unless there is room for those before it. With a second of room, a moment in the
// source is always exactly sourceStart later in the Segments. Subtitles need to know.
const (
	outputOffset = 1.0
	sourceStart  = 1.4 + outputOffset
)

// FFmpegArgs builds the ffmpeg argument vector to produce an HLS rendition of
// title into outDir, writing the media playlist at playlistPath. Per-stream:
// copy H.264 video / AAC-MP3 audio, transcode otherwise (1080p cap, CRF 23,
// veryfast, 4s keyframe-aligned segments).
func FFmpegArgs(title library.Title, outDir, playlistPath string) ([]string, error) {
	args := []string{"-y", "-i", title.Path}

	if videoCopyable(title.VideoCodec) {
		args = append(args, "-c:v", "copy")
	} else {
		args = append(args,
			"-c:v", "libx264",
			"-profile:v", "high",
			"-pix_fmt", "yuv420p", // High profile and browsers are 8-bit only; sources may be 10-bit
			"-preset", "veryfast",
			"-crf", "23",
			"-maxrate", "8M", "-bufsize", "16M",
			"-vf", "scale=-2:'min(1080,ih)'",
			// 4s segments at typical frame rates need keyframes every ~96 frames;
			// force a keyframe every 4s so segments cut cleanly.
			"-force_key_frames", "expr:gte(t,n_forced*4)",
		)
	}

	primaryAudio := ""
	if len(title.AudioCodecs) > 0 {
		primaryAudio = title.AudioCodecs[0]
	}
	if audioCopyable(primaryAudio) {
		args = append(args, "-c:a", "copy")
	} else {
		args = append(args, "-c:a", "aac", "-ac", "2", "-b:a", "160k")
	}

	args = append(args,
		"-output_ts_offset", strconv.FormatFloat(outputOffset, 'f', -1, 64),
		"-f", "hls",
		"-hls_time", "4",
		"-hls_playlist_type", "event",
		"-hls_segment_filename", filepath.Join(outDir, "seg%05d.ts"),
		playlistPath,
	)
	return args, nil
}

// ExecRunner runs the real ffmpeg binary.
type ExecRunner struct {
	Binary string // defaults to "ffmpeg"
}

// Run executes ffmpeg with args.
func (e ExecRunner) Run(ctx context.Context, args []string) error {
	bin := e.Binary
	if bin == "" {
		bin = "ffmpeg"
	}
	args = append([]string{"-nostdin", "-hide_banner", "-loglevel", "error"}, args...)
	cmd := proc.Quiet(exec.CommandContext(ctx, bin, args...))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := bytes.TrimSpace(stderr.Bytes())
		if len(msg) > 2048 { // the last lines name the actual failure
			msg = msg[len(msg)-2048:]
		}
		return fmt.Errorf("%s: %w: %s", bin, err, msg)
	}
	return nil
}
