package media

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/squall-chua/p2p-hls/internal/library"
)

// quotable makes s safe inside a quoted playlist attribute. Languages come from
// file names and media tags, which can contain anything.
func quotable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '"' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// MasterPlaylist builds the master playlist that references the video media
// playlist (index.m3u8) and a SUBTITLES group of text tracks. Tracks are named by
// position, since several can share a language.
func MasterPlaylist(title library.Title) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n")

	texts := TextSubtitleTracks(title.Subtitles)
	used := map[string]int{}
	for i, sub := range texts {
		lang := quotable(sub.Language)
		name := lang
		if used[lang]++; used[lang] > 1 { // NAME must be unique within the group
			name = fmt.Sprintf("%s %d", lang, used[lang])
		}
		def := "NO"
		if i == 0 {
			def = "YES"
		}
		fmt.Fprintf(&b,
			"#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID=\"subs\",NAME=\"%s\",LANGUAGE=\"%s\",DEFAULT=%s,AUTOSELECT=YES,URI=\"sub_%d.m3u8\"\n",
			name, lang, def, i)
	}

	b.WriteString("#EXT-X-STREAM-INF:BANDWIDTH=6000000")
	if title.Width > 0 && title.Height > 0 {
		fmt.Fprintf(&b, ",RESOLUTION=%dx%d", title.Width, title.Height)
	}
	if len(texts) > 0 {
		b.WriteString(",SUBTITLES=\"subs\"")
	}
	b.WriteString("\nindex.m3u8\n")
	return b.String()
}

// SubtitlePlaylist is a single-segment VOD playlist wrapping the n-th text track.
func SubtitlePlaylist(n int, durationMS int64) string {
	secs := float64(durationMS) / 1000
	if secs <= 0 {
		secs = 99999 // unknown duration
	}
	return fmt.Sprintf(
		"#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXTINF:%.3f,\nsub_%d.vtt\n#EXT-X-ENDLIST\n",
		int(secs)+1, secs, n)
}
