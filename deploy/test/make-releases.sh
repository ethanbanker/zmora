#!/usr/bin/env bash
# Makes a set of test releases for the update test, from a clone of REPO, signed with a
# throwaway key of their own (never the real release key):
#   v0.1.0 v0.2.0-dev.1 v0.2.0 v0.2.2 v0.3.0-dev.1   good ones
#   v0.2.1        signed and well-formed, but its program does not start (`up` fails)
#   v0.3.0        signed with a key no installed copy trusts
#   v0.3.1        signed, but its program was changed after signing
#   v0.3.2        not signed at all
# Usage: deploy/test/make-releases.sh REPO OUT     (OUT: one folder per tag)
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
rogue=$work/rogue-key.pem
openssl genpkey -algorithm ed25519 -out "$rogue" 2>/dev/null
printf '# test key only\n%s\n' "$line" > deploy/keys/release-keys.txt
git commit -qam "test key"
section() { # TAG TEXT: puts a "## TAG" section first in CHANGELOG.md
  python3 -I - "$1" "$2" <<'PY'
import sys
tag, text = sys.argv[1:]
s = open("CHANGELOG.md").read()
i = s.index("\n## ") + 1
open("CHANGELOG.md", "w").write(s[:i] + "## " + tag + "\n\n- " + text + "\n\n" + s[i:])
PY
}
build() { # TAG TEXT
  if ! grep -q "^## $1\$" CHANGELOG.md; then section "$1" "$2"; git commit -qam "$1"; fi
  ZMORA_RELEASE_KEY=$key scripts/release.sh "$1" >/dev/null
  rm -rf "${out:?}/$1"; mv "dist/$1" "$out/$1"; echo "built $1"
}
build v0.1.0 "first"
build v0.2.0-dev.1 "a test release"
# v0.2.0 has notes over a pipe buffer (64 KB) long, in many lines: zmora-ctl must print
# a part of them and go on (it once stopped there on SIGPIPE).
build v0.2.0 "second, with long notes:$(printf '\n- line %s of the notes, long enough that a writer outlives its reader' $(seq 1 1200))"
# v0.2.1: the program refuses to start.
section v0.2.1 "broken on purpose"
python3 -I - <<'PY'
p = "cmd/zmora/main.go"
s = open(p).read()
a = '\tif cmd == "land" {\n'
assert s.count(a) == 1
s = s.replace(a, '\tif cmd == "up" {\n\t\treturn fmt.Errorf("this test release does not start")\n\t}\n' + a)
open(p, "w").write(s)
PY
grep -q '"fmt"' cmd/zmora/main.go || sed -i '0,/^import (/s//import (\n\t"fmt"/' cmd/zmora/main.go
git commit -qam v0.2.1
build v0.2.1 "broken on purpose"
git revert --no-edit HEAD >/dev/null
build v0.2.2 "third"
build v0.3.0-dev.1 "a newer test release"
# The bad ones, made from v0.2.2's files with the version changed.
bad() { # TAG: a copy of v0.2.2 that calls itself TAG, signed by the test key
  rm -rf "${out:?}/$1"; cp -a "$out/v0.2.2" "$out/$1"
  sed -i "s/^version=.*/version=$1/" "$out/$1/RELEASE"
  (cd "$out/$1" && sha256sum zmora-linux-amd64 zmora-linux-arm64 install.sh zmora-ctl RELEASE CHANGES.md LICENSE NOTICE THIRD_PARTY_NOTICES > SHA256SUMS)
  openssl pkeyutl -sign -inkey "${2:-$key}" -rawin -in "$out/$1/SHA256SUMS" | base64 -w0 > "$out/$1/SHA256SUMS.sig"
}
bad v0.3.0 "$rogue"; echo "made v0.3.0 (rogue key)"
bad v0.3.1; printf 'x' >> "$out/v0.3.1/zmora-linux-amd64"; echo "made v0.3.1 (changed after signing)"
bad v0.3.2; rm -f "$out/v0.3.2/SHA256SUMS.sig"; echo "made v0.3.2 (unsigned)"
