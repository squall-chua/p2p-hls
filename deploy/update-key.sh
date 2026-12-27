#!/bin/sh
# Makes the key that signs updates, once. The app installs nothing that isn't signed
# with it. The private key goes to a GitHub secret, for the release workflow, and to a
# file for you to back up; the public key goes into the source.
# Usage: deploy/update-key.sh [BACKUP.pem]
set -eu
cd "$(dirname "$0")/.."
backup=${1:-$HOME/p2p-hls-update-key.pem}
if [ -s internal/update/release.pub ]; then
  echo "There is a key already. Apps out there only accept updates signed with that one," >&2
  echo "so a new key means everyone has to update by hand. To do it anyway, empty" >&2
  echo "internal/update/release.pub first." >&2
  exit 1
fi
[ ! -e "$backup" ] || { echo "$backup exists; move it away first" >&2; exit 1; }
gh auth status >/dev/null 2>&1 || { echo "sign in to GitHub first: gh auth login" >&2; exit 1; }
(umask 077 && openssl genpkey -algorithm ed25519 -out "$backup")
gh secret set UPDATE_SIGNING_KEY < "$backup"
openssl pkey -in "$backup" -pubout -outform DER | tail -c 32 | base64 > internal/update/release.pub
echo
echo "Done. Now:"
echo "  1. Copy $backup into your password manager, then delete the file."
echo "     If it is lost, everyone has to update by hand once. Anyone who has it can"
echo "     sign programs that your friends' apps will install."
echo "  2. Commit internal/update/release.pub (it isn't secret)."
