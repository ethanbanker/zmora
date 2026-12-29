#!/usr/bin/env bash
# Two test releases of what is committed now, for the acceptance test of the in-chat
# setup: v0.2.0 to install, v0.2.1 to update to from a chat. Signed with a throwaway key
# of their own, never the real release key.
# Usage: deploy/test/make-two.sh REPO OUT
set -euo pipefail
repo=$(realpath "$1"); out=$(realpath -m "$2")
mkdir -p "$out"
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
git clone -q "$repo" "$work/src"
cd "$work/src"
git -c advice.detachedHead=false checkout -q "$(git -C "$repo" rev-parse HEAD)"
git config user.name test; git config user.email test@zmora.invalid
key=$work/test-key.pem
line=$(bash scripts/release-key.sh "$key" 2>/dev/null)
printf '# test key only\n%s\n' "$line" > deploy/keys/release-keys.txt
git commit -qam "test key"
for tag in v0.2.0 v0.2.1; do
  python3 -I - "$tag" <<'PY'
import sys
tag = sys.argv[1]
s = open("CHANGELOG.md").read()
i = s.index("\n## ") + 1
open("CHANGELOG.md", "w").write(s[:i] + "## " + tag + "\n\n- acceptance test release " + tag + "\n\n" + s[i:])
PY
  git commit -qam "$tag"
  ZMORA_RELEASE_KEY=$key scripts/release.sh "$tag" >/dev/null
  rm -rf "${out:?}/$tag"; mv "dist/$tag" "$out/$tag"; echo "built $tag"
done
