#!/bin/sh
# Adds what the app's own updater reads to a release: the program without ffmpeg, and a
# signed update.json (see internal/update). Run deploy/windows/package.sh first.
# Usage: deploy/sign-update.sh VERSION OUTDIR KEY.pem
set -eu
version=$1 out=$2 key=$3
pub=$(openssl pkey -in "$key" -pubout -outform DER | tail -c 32 | base64)
[ "$pub" = "$(cat "$(dirname "$0")/../internal/update/release.pub")" ] || {
  echo "this isn't the key the app expects; see deploy/update-key.sh" >&2
  exit 1
}
name=P2P-HLS-Windows-update.gz
unzip -p "$out/P2P-HLS-Windows.zip" P2P-HLS/P2P-HLS.exe > "$out/app.tmp"
sum=$(sha256sum "$out/app.tmp" | cut -d' ' -f1)
gzip -9nc "$out/app.tmp" > "$out/$name"
rm "$out/app.tmp"
# Leave "files" empty for a release that people have to install by hand, for example
# because it needs a newer ffmpeg too.
printf '{"version":"%s","files":{"windows-amd64":{"name":"%s","sha256":"%s"}}}\n' "$version" "$name" "$sum" > "$out/update.json"
openssl pkeyutl -sign -rawin -inkey "$key" -in "$out/update.json" -out "$out/sig.tmp"
base64 -w0 "$out/sig.tmp" > "$out/update.json.sig"
rm "$out/sig.tmp"
