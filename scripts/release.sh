#!/usr/bin/env bash
# Builds and signs one release into dist/TAG, ready to be attached to a GitHub release.
# Nothing is uploaded; scripts/publish-github.sh does that, and only when told to.
#
# Usage: scripts/release.sh TAG
#   TAG              vMAJOR.MINOR.PATCH (stable) or vMAJOR.MINOR.PATCH-dev.N (dev channel);
#                    CHANGELOG.md has to have a "## TAG" section, which becomes the notes
#   ZMORA_REPO       owner/name on GitHub (default: deploy/REPO)
#   ZMORA_RELEASE_KEY  Ed25519 private key, PEM (default ~/.config/zmora-release/release-key.pem);
#                    its public half has to be listed in deploy/keys/release-keys.txt
#
# What comes out, all in SHA256SUMS, which SHA256SUMS.sig signs:
#   zmora-linux-amd64 zmora-linux-arm64   static programs, built reproducibly from the commit
#   install.sh                            the one-command installer, for exactly this release
#   proxmox-install.sh                    run on a Proxmox host: makes the container, installs this release in it
#   zmora-ctl                             updates, rollback, status (install.sh carries it too)
#   RELEASE                               version, channel, commit, date, repository
#   CHANGES.md                            this release's section of CHANGELOG.md
#   LICENSE NOTICE THIRD_PARTY_NOTICES    they go wherever the program goes
set -euo pipefail
die() { echo "release.sh: $*" >&2; exit 2; }
[ $# = 1 ] || die "usage: scripts/release.sh TAG"
tag=$1
[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-dev\.[0-9]+)?$ ]] || die "$tag is not vX.Y.Z or vX.Y.Z-dev.N"
case "$tag" in *-dev.*) channel=dev ;; *) channel=stable ;; esac
cd "$(dirname "$0")/.."
repo=${ZMORA_REPO:-$(cat deploy/REPO)}
[[ "$repo" =~ ^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$ ]] || die "the repository \"$repo\" is not owner/name"
key=${ZMORA_RELEASE_KEY:-$HOME/.config/zmora-release/release-key.pem}
[ -r "$key" ] || die "cannot read the signing key $key (scripts/release-key.sh makes one)"
[ -z "$(git status --porcelain)" ] || die "there are changes that are not committed; a release is built from a commit"
commit=$(git rev-parse HEAD)
date=$(git show -s --format=%cI HEAD)

# The notes: the "## TAG" section of CHANGELOG.md, up to the next "## ".
notes=$(awk -v h="## $tag" '$0==h || index($0, h" ")==1 {on=1; print; next} on && /^## / {exit} on {print}' CHANGELOG.md)
[ -n "$notes" ] || die "CHANGELOG.md has no \"## $tag\" section"

# The signing key has to be one that installed copies trust.
pub=$(openssl pkey -in "$key" -pubout -outform DER 2>/dev/null | base64 -w0) || die "$key is not a private key openssl can read"
grep -qxF "$pub" <<<"$(grep -E '^[0-9a-f]{16}:' deploy/keys/release-keys.txt | cut -d: -f2-)" || die "the public half of $key is not in deploy/keys/release-keys.txt"
keys=$(grep -E '^[0-9a-f]{16}:' deploy/keys/release-keys.txt)

out=dist/$tag
rm -rf "$out"; mkdir -p "$out"
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
    -ldflags="-s -w -buildid= -X main.version=$tag -X main.commit=${commit:0:12}" \
    -o "$out/zmora-linux-$arch" ./cmd/zmora
done
grep -qF "$tag" <<<"$("$out/zmora-linux-amd64" version)" || die "the program does not call itself $tag"

printf 'version=%s\nchannel=%s\ncommit=%s\ndate=%s\nrepo=%s\n' "$tag" "$channel" "$commit" "$date" "$repo" > "$out/RELEASE"
printf '# Zmora %s\n\n%s\n' "$tag" "$notes" > "$out/CHANGES.md"
cp deploy/zmora-ctl "$out/zmora-ctl"
python3 -I - deploy/install.sh deploy/zmora-ctl deploy/zmora-host "$out/install.sh" "$repo" "$tag" \
  "$(sha256sum "$out/zmora-linux-amd64" | cut -d' ' -f1)" "$(sha256sum "$out/zmora-linux-arm64" | cut -d' ' -f1)" "$keys" <<'PY'
import sys
tpl, ctl, helper, dst, repo, tag, amd, arm, keys = sys.argv[1:]
s = open(tpl).read()
c = open(ctl).read().rstrip("\n")
h = open(helper).read().rstrip("\n")
for word in ("CTL", "KEYS", "HOSTHELPER"):
    for name, text in (("zmora-ctl", c), ("zmora-host", h)):
        assert "\n" + word + "\n" not in "\n" + text + "\n", name + " has a line that ends a heredoc: " + word
for k, v in (("@HOST@", h), ("@REPO@", repo), ("@VERSION@", tag), ("@SHA256_AMD64@", amd), ("@SHA256_ARM64@", arm), ("@KEYS@", keys), ("@CTL@", c)):
    n = s.count(k)
    assert n >= 1, k
    s = s.replace(k, v)
assert "@" + "REPO@" not in s
open(dst, "w").write(s)
PY
bash -n "$out/install.sh" || die "the installer does not parse"
sed -e "s|@REPO@|$repo|g" -e "s|@VERSION@|$tag|g" deploy/proxmox-install.sh > "$out/proxmox-install.sh"
chmod +x "$out/proxmox-install.sh"
bash -n "$out/proxmox-install.sh" || die "the Proxmox installer does not parse"
grep -q "@REPO@\|@VERSION@" "$out/proxmox-install.sh" && die "proxmox-install.sh still has a placeholder"
cp LICENSE NOTICE THIRD_PARTY_NOTICES "$out/" # they go wherever the program goes
(cd "$out" && sha256sum zmora-linux-amd64 zmora-linux-arm64 install.sh proxmox-install.sh zmora-ctl RELEASE CHANGES.md \
  LICENSE NOTICE THIRD_PARTY_NOTICES > SHA256SUMS)
openssl pkeyutl -sign -inkey "$key" -rawin -in "$out/SHA256SUMS" | base64 -w0 > "$out/SHA256SUMS.sig"
# Check it the way an installed copy will.
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
base64 -d "$out/SHA256SUMS.sig" > "$tmp/sig"
printf -- '-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n' "$pub" > "$tmp/pub.pem"
openssl pkeyutl -verify -pubin -inkey "$tmp/pub.pem" -rawin -in "$out/SHA256SUMS" -sigfile "$tmp/sig" >/dev/null || die "the signature does not check out"
(cd "$out" && sha256sum -c --quiet SHA256SUMS) || die "SHA256SUMS does not match"
echo "release $tag ($channel) of $repo at ${commit:0:12} in $out:"
(cd "$out" && ls -l --time-style=+ | awk 'NR>1{printf "  %-22s %10d\n", $NF, $5}')
