#!/bin/sh
# Builds P2P-HLS-Windows.zip: extract it, double-click P2P-HLS.exe. ffmpeg is included.
# Run `make webui` first. Usage: deploy/windows/package.sh VERSION OUTDIR
set -eu
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/../.."

ff=ffmpeg-9.1-essentials_build
ff_sha=b9bbbb3acece000cbeec994f856649354e52c773807841e78908374b24d658fd
work=$(mktemp -d)
trap 'rm -rf "$work" cmd/node/rsrc_windows_amd64.syso' EXIT
app="$work/P2P-HLS"
mkdir -p "$app/ffmpeg"

[ -d internal/bridge/dist/_nuxt ] || { echo "run 'make webui' first" >&2; exit 1; }

# FFMPEG_ZIP points at an already downloaded copy.
zip=${FFMPEG_ZIP:-$work/ffmpeg.zip}
[ -f "$zip" ] || curl -fsSL --retry 3 -o "$zip" \
  "https://github.com/GyanD/codexffmpeg/releases/download/9.1/$ff.zip"
echo "$ff_sha  $zip" | sha256sum -c - >/dev/null
unzip -qj "$zip" "$ff/bin/ffmpeg.exe" "$ff/bin/ffprobe.exe" "$ff/LICENSE" "$ff/README.txt" -d "$app/ffmpeg"
cat > "$app/ffmpeg/ABOUT.txt" <<'EOF'
ffmpeg.exe and ffprobe.exe are FFmpeg 9.1, a separate program by the FFmpeg
developers, licensed under the GNU GPL version 3 (see LICENSE). They are an unmodified
copy of the "essentials" build from https://www.gyan.dev/ffmpeg/builds/.
README.txt lists the exact source revision and the libraries included.
Source code: https://github.com/FFmpeg/FFmpeg and https://ffmpeg.org/download.html
EOF

# Icon, version details and a manifest, linked in by `go build`.
go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --out cmd/node/rsrc \
  --icon cmd/node/icon.ico --manifest gui --product-name "P2P HLS" \
  --file-description "P2P HLS" --original-filename P2P-HLS.exe --product-version "$version" --file-version "$version"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -H windowsgui -X main.windowed=1 -X main.version=$version" \
  -o "$app/P2P-HLS.exe" ./cmd/node

cp LICENSE "$app/LICENSE.txt"
cat > "$app/README.txt" <<'EOF'
P2P HLS

1. Extract this whole folder somewhere, for example your Documents folder.
   Don't run the app from inside the zip.
2. Double-click P2P-HLS.exe. Windows may say it protected your PC, because the app
   isn't signed. Choose "More info", then "Run anyway".
3. Paste your invite code, type your name, and join.

Closing the window quits the app. Minimize it instead to let others go on watching
your videos. Keep the "ffmpeg" folder next to P2P-HLS.exe.
EOF
sed -i 's/$/\r/' "$app/README.txt" "$app/LICENSE.txt" "$app/ffmpeg/ABOUT.txt"

rm -f "$out/P2P-HLS-Windows.zip"
(cd "$work" && zip -qr "$out/P2P-HLS-Windows.zip" P2P-HLS)
echo "$out/P2P-HLS-Windows.zip"
