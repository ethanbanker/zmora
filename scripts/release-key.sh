#!/usr/bin/env bash
# Makes the Ed25519 key that signs releases, and prints the line for
# deploy/keys/release-keys.txt. The private key never goes into the repository.
# Usage: scripts/release-key.sh [FILE]   (default ~/.config/zmora-release/release-key.pem)
set -euo pipefail
key=${1:-$HOME/.config/zmora-release/release-key.pem}
[ -e "$key" ] && { echo "release-key.sh: $key exists already; it is not overwritten" >&2; exit 2; }
mkdir -p "$(dirname "$key")"; chmod 700 "$(dirname "$key")"
(umask 077 && openssl genpkey -algorithm ed25519 -out "$key")
der=$(openssl pkey -in "$key" -pubout -outform DER | base64 -w0)
id=$(printf '%s' "$der" | base64 -d | sha256sum | cut -c1-16)
echo "made $key (keep a copy somewhere safe and offline; without it no update can be signed)" >&2
echo "$id:$der"
