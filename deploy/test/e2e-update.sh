#!/usr/bin/env bash
# End-to-end test of install and updates against a stand-in GitHub, in a throwaway
# systemd container (deploy/test/Dockerfile.fakect). Needs docker (through sudo -n).
# Usage: deploy/test/e2e-update.sh RELEASES [LEGACY_URL]
#   RELEASES    what deploy/test/make-releases.sh wrote
#   LEGACY_URL  optional: an older installer served from the network (install.sh there),
#               installed first, to test moving such an install over to GitHub releases
# Env: E2E_IMAGE (zmora-fakect:trixie), E2E_PORT (7796), E2E_HOST (172.17.0.1), E2E_NAME (zcte2e)
set -uo pipefail
rel=$(realpath "$1"); legacy=${2:-}
img=${E2E_IMAGE:-zmora-fakect:trixie}; port=${E2E_PORT:-7796}; hostip=${E2E_HOST:-172.17.0.1}; ct=${E2E_NAME:-zcte2e}
repo=ethanbanker/zmora; gh="http://$hostip:$port"
here=$(cd "$(dirname "$0")" && pwd)
pass=0; fail=0
ok()  { pass=$((pass+1)); echo "PASS $*"; }
bad() { fail=$((fail+1)); echo "FAIL $*"; }
check() { local what=$1; shift; if "$@" >/dev/null 2>&1; then ok "$what"; else bad "$what"; fi; }
D() { sudo -n docker "$@"; }
X() { D exec "$ct" bash -c "$*"; }
publish() { # TAG[:pre] ... newest first
  python3 -I - "$rel/releases.json" "$@" <<'PY'
import json, sys
out = []
for a in sys.argv[2:]:
    tag, _, pre = a.partition(":")
    out.append({"tag_name": tag, "prerelease": pre == "pre", "draft": False})
json.dump(out, open(sys.argv[1], "w"))
PY
}
version() { X cat /usr/local/lib/zmora/version 2>/dev/null; }
answers() { grep -qE '^(200|303)$' <<<"$(X "curl -s -o /dev/null -w '%{http_code}' --max-time 3 http://127.0.0.1:7791/")"; }
GHENV="ZMORA_GITHUB=$gh ZMORA_GITHUB_API=$gh"

publish v0.1.0
python3 -I "$here/fakegithub.py" "$rel" "0.0.0.0:$port" "$repo" 2>"$rel/fakegithub.log" &
srv=$!
trap 'kill $srv 2>/dev/null; D rm -f "$ct" >/dev/null 2>&1; D volume rm "$ct-home" >/dev/null 2>&1' EXIT
D rm -f "$ct" >/dev/null 2>&1
D run -d --name "$ct" --hostname "$ct" --privileged --cgroupns=private --tmpfs /run --tmpfs /run/lock -v "$ct-home:/home" "$img" >/dev/null
for _ in $(seq 30); do grep -qE 'running|degraded' <<<"$(X 'systemctl is-system-running 2>/dev/null')" && break; sleep 1; done

echo "== 0. the older network install, if given"
if [ -n "$legacy" ]; then
  X "ZMORA_PORT=7791 ZMORA_CLAUDE=no bash -c \"\$(curl -fsSL $legacy/install.sh)\"" > "$rel/e2e-0.txt" 2>&1
  check "older install from the network works" answers
  X "echo kept > /home/zmora/.zmora/e2e-marker && chown zmora: /home/zmora/.zmora/e2e-marker"
fi

echo "== 1. install from the stand-in GitHub (latest stable)"
X "ZMORA_PORT=7791 ZMORA_CLAUDE=no $GHENV bash -c \"\$(curl -fsSL $gh/$repo/releases/latest/download/install.sh)\"" > "$rel/e2e-1.txt" 2>&1
check "install exit 0" grep -q "Zmora is running" "$rel/e2e-1.txt"
check "version is v0.1.0" test "$(version)" = v0.1.0
check "answers on the port given once (7791)" answers
check "options saved" X "grep -qx port=7791 /usr/local/lib/zmora/install.env && grep -qx channel=stable /usr/local/lib/zmora/install.env && grep -qx auto=no /usr/local/lib/zmora/install.env"
check "no address of the old network source left" X "! test -e /usr/local/lib/zmora/source"
check "trusted key installed" X "ls /usr/local/lib/zmora/keys/*.pem"
check "automatic updates off by default" X "! systemctl is-enabled -q zmora-update.timer"
[ -n "$legacy" ] && check "data of the older install kept" X "grep -qx kept /home/zmora/.zmora/e2e-marker"
X "zmora-ctl status" > "$rel/e2e-status1.txt" 2>&1; check "status runs" grep -q "updates:" "$rel/e2e-status1.txt"
out=$(X "zmora-ctl update check" 2>&1); code=$?
check "check: up to date" test "$code" = 0 -a -n "$(echo "$out" | grep 'up to date')"

echo "== 2. a dev release is not offered on stable; on dev it is"
publish v0.2.0-dev.1:pre v0.1.0
out=$(X "zmora-ctl update check" 2>&1); check "stable ignores v0.2.0-dev.1" grep -q "up to date" <<<"$out"
X "zmora-ctl channel dev" >/dev/null
out=$(X "zmora-ctl update check" 2>&1); code=$?
check "dev: check says v0.2.0-dev.1 is available (exit 10)" test "$code" = 10
check "dev: check shows its changes" grep -q "a test release" <<<"$out"
out=$(X "zmora-ctl update download" 2>&1)
check "download checks it" grep -q "nothing installed" <<<"$out"
check "download installs nothing" test "$(version)" = v0.1.0
X "zmora-ctl update --yes" > "$rel/e2e-2.txt" 2>&1
check "dev: updated to v0.2.0-dev.1" test "$(version)" = v0.2.0-dev.1
check "dev: backup before the update" grep -q "Backing up before the update" "$rel/e2e-2.txt"
check "dev: still answers on 7791" answers

echo "== 3. back to stable; the newer stable is taken"
publish v0.2.0 v0.2.0-dev.1:pre v0.1.0
X "zmora-ctl channel stable" >/dev/null
X "zmora-ctl update --yes" > "$rel/e2e-3.txt" 2>&1
check "stable: updated to v0.2.0" test "$(version)" = v0.2.0
out=$(X "zmora-ctl update --to v0.1.0 --yes" 2>&1)
check "an older release is not installed" grep -q "is older than" <<<"$out"
check "still v0.2.0" test "$(version)" = v0.2.0
check "changelog of the installed release" X "zmora-ctl changelog | grep -qE \"second|Always allow\""

echo "== 4. bad releases are refused, nothing changes"
for t in "v0.3.0:does not match any trusted key" "v0.3.1:differs from its signed checksum" "v0.3.2:an unsigned release is not installed"; do
  tag=${t%%:*}; want=${t#*:}
  publish "$tag" v0.2.0 v0.2.0-dev.1:pre v0.1.0
  out=$(X "zmora-ctl update --yes" 2>&1); code=$?
  echo "   $tag: $(echo "$out" | tail -1)"
  check "$tag refused (exit $code)" test "$code" != 0
  check "$tag: says why ($want)" grep -q "$want" <<<"$out"
  check "$tag: still v0.2.0" test "$(version)" = v0.2.0
  check "$tag: still answers" answers
  check "$tag: nothing of it kept" X "! test -e /usr/local/lib/zmora/staged/$tag && ! test -e /usr/local/lib/zmora/zmora-$tag"
done

echo "== 5. automatic updates: a release that does not start is undone by itself"
publish v0.2.1 v0.2.0 v0.2.0-dev.1:pre v0.1.0
X "zmora-ctl auto on" >/dev/null
check "timer on" X "systemctl is-enabled -q zmora-update.timer && systemctl is-active -q zmora-update.timer"
X "systemctl start zmora-update.service" >/dev/null 2>&1
check "broken v0.2.1 undone: still v0.2.0" test "$(version)" = v0.2.0
check "broken v0.2.1 undone: answers" answers
check "the failure is in update.log" X "tail -1 /usr/local/lib/zmora/update.log | grep -q 'FAILED v0.2.0 -> v0.2.1'"
check "no broken program left behind" X "! test -e /usr/local/lib/zmora/zmora-v0.2.1"
check "rollback target still the one before v0.2.0" X "grep -q zmora-v0.2.0-dev.1 /usr/local/lib/zmora/previous"

echo "== 6. automatic update to a good release"
publish v0.2.2 v0.2.1 v0.2.0 v0.2.0-dev.1:pre v0.1.0
X "systemctl start zmora-update.service" >/dev/null 2>&1
check "auto: updated to v0.2.2" test "$(version)" = v0.2.2
check "auto: answers on 7791 (port kept)" answers
check "auto: ok in update.log" X "tail -1 /usr/local/lib/zmora/update.log | grep -q 'ok v0.2.0 -> v0.2.2'"
[ -n "$legacy" ] && check "data still kept after four updates" X "grep -qx kept /home/zmora/.zmora/e2e-marker"
X "zmora-ctl auto off" >/dev/null

echo "== 7. rollback"
X "zmora-ctl rollback" > "$rel/e2e-7.txt" 2>&1
check "rollback to v0.2.0" test "$(version)" = v0.2.0
check "rollback: answers" answers
X "zmora-ctl rollback --data" > "$rel/e2e-7b.txt" 2>&1
check "rollback --data forward again to v0.2.2 with the backup from before it" test "$(version)" = v0.2.2
check "rollback --data: answers" answers

echo "== 8. a fresh install on the dev channel goes to the newest test release"
D rm -f "$ct" >/dev/null; D volume rm "$ct-home" >/dev/null
publish v0.3.0-dev.1:pre v0.2.2 v0.2.0 v0.2.0-dev.1:pre v0.1.0
D run -d --name "$ct" --hostname "$ct" --privileged --cgroupns=private --tmpfs /run --tmpfs /run/lock -v "$ct-home:/home" "$img" >/dev/null
for _ in $(seq 30); do grep -qE 'running|degraded' <<<"$(X 'systemctl is-system-running 2>/dev/null')" && break; sleep 1; done
X "ZMORA_PORT=7791 ZMORA_CLAUDE=no ZMORA_CHANNEL=dev ZMORA_AUTO_UPDATE=yes $GHENV bash -c \"\$(curl -fsSL $gh/$repo/releases/latest/download/install.sh)\"" > "$rel/e2e-8.txt" 2>&1
check "fresh dev install ends on v0.3.0-dev.1" test "$(version)" = v0.3.0-dev.1
check "fresh dev install answers" answers
check "fresh dev install printed the setup link" grep -q "/start/#code=" "$rel/e2e-8.txt"
check "automatic updates on when asked at install" X "systemctl is-enabled -q zmora-update.timer"

echo "== $pass passed, $fail failed"
[ "$fail" = 0 ]
