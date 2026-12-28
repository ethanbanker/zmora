#!/usr/bin/env bash
# Cuts a release from what is committed here, in a separate public repository:
#   1. scripts/public.sh writes a copy without the owner's own papers (it refuses on a
#      private address, a person's path, a listed word, or code that does not build);
#   2. that copy becomes the next commit of PUBDIR, tagged TAG (PUBDIR is made if new);
#   3. PUBDIR's scripts/release.sh builds and signs PUBDIR/dist/TAG from that commit.
# The private history never goes public: PUBDIR has one commit per release.
# Nothing is pushed or uploaded; scripts/publish-github.sh does that, when told to.
# Usage: scripts/cut.sh [--words FILE] [--no-workflows] TAG PUBDIR
#   --no-workflows  leave .github/workflows out (a token without the workflow scope
#                   cannot push them)
set -euo pipefail
die() { echo "cut.sh: $*" >&2; exit 2; }
words=()
noflows=""
while :; do
  case "${1:-}" in
    --words) words=(--words "$2"); shift 2;;
    --no-workflows) noflows=1; shift;;
    *) break;;
  esac
done
[ $# = 2 ] || die "usage: scripts/cut.sh [--words FILE] TAG PUBDIR"
tag=$1; pub=$(realpath -m "$2")
cd "$(dirname "$0")/.."
[ -z "$(git status --porcelain)" ] || die "there are changes that are not committed"
grep -qE "^## $tag( |\$)" CHANGELOG.md || die "CHANGELOG.md has no \"## $tag\" section"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
bash scripts/public.sh "${words[@]}" "$tmp/copy" >/dev/null
if [ ! -d "$pub/.git" ]; then
  mkdir -p "$pub"; git -C "$pub" init -q -b main
fi
[ -z "$(git -C "$pub" status --porcelain)" ] || die "$pub has changes that are not committed"
git -C "$pub" rev-parse -q --verify "refs/tags/$tag" >/dev/null && die "$pub has a tag $tag already"
find "$pub" -mindepth 1 -maxdepth 1 ! -name .git ! -name dist -exec rm -rf {} +
[ -n "$noflows" ] && rm -rf "$tmp/copy/.github/workflows"
cp -a "$tmp/copy/." "$pub/"
git -C "$pub" add -A
git -C "$pub" -c user.name="${ZMORA_AUTHOR_NAME:-Zmora}" -c user.email="${ZMORA_AUTHOR_EMAIL:-release@zmora.invalid}" \
  commit -q --allow-empty -m "Zmora $tag" -m "Built from the private tree at $(git rev-parse --short=12 HEAD)."
git -C "$pub" -c user.name="${ZMORA_AUTHOR_NAME:-Zmora}" -c user.email="${ZMORA_AUTHOR_EMAIL:-release@zmora.invalid}" tag -a "$tag" -m "Zmora $tag"
(cd "$pub" && scripts/release.sh "$tag")
