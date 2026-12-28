#!/usr/bin/env bash
# Checks a release the way an installed copy does (signature by a key in
# deploy/keys/release-keys.txt, every file in SHA256SUMS), then builds both programs
# again from the checked-out commit and compares them byte for byte.
# Usage: scripts/verify-release.sh DIR     DIR holds the release's files
set -euo pipefail
die() { echo "verify-release.sh: $*" >&2; exit 1; }
[ $# = 1 ] || die "usage: scripts/verify-release.sh DIR"
dir=$(realpath "$1")
cd "$(dirname "$0")/.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
base64 -d "$dir/SHA256SUMS.sig" > "$tmp/sig" || die "SHA256SUMS.sig is not readable"
ok=""
while IFS= read -r k; do
  printf -- '-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n' "${k#*:}" > "$tmp/k.pem"
  openssl pkeyutl -verify -pubin -inkey "$tmp/k.pem" -rawin -in "$dir/SHA256SUMS" -sigfile "$tmp/sig" >/dev/null 2>&1 && { ok=${k%%:*}; break; }
done < <(grep -E '^[0-9a-f]{16}:' deploy/keys/release-keys.txt)
[ -n "$ok" ] || die "the signature matches no key in deploy/keys/release-keys.txt"
(cd "$dir" && sha256sum -c --quiet SHA256SUMS) || die "a file differs from SHA256SUMS"
tag=$(sed -n 's/^version=//p' "$dir/RELEASE"); commit=$(sed -n 's/^commit=//p' "$dir/RELEASE")
[ "$(git rev-parse HEAD)" = "$commit" ] || die "this checkout is $(git rev-parse --short=12 HEAD), the release says ${commit:0:12}"
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
    -ldflags="-s -w -buildid= -X main.version=$tag -X main.commit=${commit:0:12}" -o "$tmp/zmora-linux-$arch" ./cmd/zmora
  cmp -s "$tmp/zmora-linux-$arch" "$dir/zmora-linux-$arch" || die "zmora-linux-$arch built again differs from the release"
done
echo "release $tag: signed by key $ok, files match, both programs rebuilt byte for byte"
