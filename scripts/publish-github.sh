#!/usr/bin/env bash
# Pushes the public repository and makes the GitHub release of dist/TAG. This is the
# only script that changes anything outside this machine, so it asks for the owner's
# yes in a form that cannot be given by accident: ZMORA_PUBLISH_YES=TAG.
# Run it in the public repository that scripts/cut.sh made.
# Usage: ZMORA_PUBLISH_YES=TAG scripts/publish-github.sh TAG
set -euo pipefail
die() { echo "publish-github.sh: $*" >&2; exit 2; }
[ $# = 1 ] || die "usage: ZMORA_PUBLISH_YES=TAG scripts/publish-github.sh TAG"
tag=$1; dir=dist/$tag
cd "$(dirname "$0")/.."
[ "${ZMORA_PUBLISH_YES:-}" = "$tag" ] || die "not published: this needs the owner's yes, given as ZMORA_PUBLISH_YES=$tag"
[ -f "$dir/RELEASE" ] || die "$dir is not a release (scripts/release.sh $tag makes one)"
repo=$(sed -n 's/^repo=//p' "$dir/RELEASE"); channel=$(sed -n 's/^channel=//p' "$dir/RELEASE")
[ "$(git rev-parse "$tag^{commit}")" = "$(sed -n 's/^commit=//p' "$dir/RELEASE")" ] || die "the tag $tag is not the commit the release was built from"
scripts/verify-release.sh "$dir"
command -v gh >/dev/null || die "gh is not installed"
vis=$(gh repo view "$repo" --json visibility --jq .visibility 2>/dev/null) || die "$repo does not exist on GitHub yet (gh repo create $repo --public, with the owner's yes)"
[ "$vis" = PUBLIC ] || echo "publish-github.sh: warning: $repo is $vis; installed copies cannot download from it without a key" >&2
git push "https://github.com/$repo.git" "$tag^{commit}:refs/heads/main" "refs/tags/$tag"
pre=(); [ "$channel" = dev ] && pre=(--prerelease)
gh release create "$tag" --repo "$repo" --verify-tag "${pre[@]}" --title "Zmora $tag" --notes-file "$dir/CHANGES.md" \
  "$dir"/zmora-linux-amd64 "$dir"/zmora-linux-arm64 "$dir"/install.sh "$dir"/proxmox-install.sh "$dir"/zmora-ctl "$dir"/RELEASE \
  "$dir"/CHANGES.md "$dir"/SHA256SUMS "$dir"/SHA256SUMS.sig "$dir"/LICENSE "$dir"/NOTICE "$dir"/THIRD_PARTY_NOTICES
echo "published $tag ($channel): https://github.com/$repo/releases/tag/$tag"
