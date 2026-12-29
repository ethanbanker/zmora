#!/usr/bin/env bash
# Acceptance: a fresh systemd container, installed with the one command from a stand-in
# GitHub, set up from the browser, and then put on the web by the agent itself from the
# chat. The person only answers what the chat puts in front of them: approval cards,
# always-allow, the Cloudflare sign-in card, the passkey card. Then an update from the
# chat, which restarts Zmora under the task, and the task goes on by itself.
#
# Stand-ins: GitHub (fakegithub.py), Cloudflare's account, tunnel and DNS
# (fakecloudflared, after the real cloudflared package is installed from Cloudflare's
# package server and checked against the pinned key). Nothing outward is changed.
#
# Usage: deploy/test/accept-cards.sh RELEASES MODELURL OUT
#   RELEASES  what make-two.sh wrote;  MODELURL  an OpenAI-compatible server for the agent
set -uo pipefail
rel=$(realpath "$1"); murl=$2; out=$(realpath -m "$3")
img=${E2E_IMAGE:-zmora-fakect:trixie}; port=${E2E_PORT:-7797}; hostip=${E2E_HOST:-172.17.0.1}; ct=${E2E_NAME:-zcards}
repo=ethanbanker/zmora; gh="http://$hostip:$port"
here=$(cd "$(dirname "$0")" && pwd); PY=${PW_PYTHON:-$HOME/.cache/zmora-pw/bin/python}
mkdir -p "$out"; : > "$out/result.txt"
pass=0; fail=0
ok()  { pass=$((pass+1)); echo "PASS $*" | tee -a "$out/result.txt"; }
bad() { fail=$((fail+1)); echo "FAIL $*" | tee -a "$out/result.txt"; }
check() { local what=$1; shift; if "$@" >/dev/null 2>&1; then ok "$what"; else bad "$what"; fi; }
D() { sudo -n docker "$@"; }
X() { D exec "$ct" bash -c "$*"; }
Z() { X "runuser -u zmora -- env HOME=/home/zmora XDG_RUNTIME_DIR=/run/user/\$(id -u zmora) $*"; }
publish() { python3 -I -c 'import json,sys; json.dump([{"tag_name":t,"prerelease":False,"draft":False} for t in sys.argv[2:]], open(sys.argv[1],"w"))' "$rel/releases.json" "$@"; }

publish v0.2.0
python3 -I "$here/fakegithub.py" "$rel" "0.0.0.0:$port" "$repo" 2>"$out/fakegithub.log" &
srv=$!
trap 'kill $srv 2>/dev/null' EXIT
D rm -f "$ct" >/dev/null 2>&1; D volume rm "$ct-home" >/dev/null 2>&1
D run -d --name "$ct" --hostname "$ct" --privileged --cgroupns=private --tmpfs /run --tmpfs /run/lock -v "$ct-home:/home" "$img" >/dev/null
for _ in $(seq 30); do grep -qE 'running|degraded' <<<"$(X 'systemctl is-system-running 2>/dev/null')" && break; sleep 1; done
ctip=$(D inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$ct")
echo "container $ct at $ctip" | tee -a "$out/result.txt"

echo "== 1. the one command, from the stand-in GitHub"
X "ZMORA_PORT=7791 ZMORA_CLAUDE=no ZMORA_GITHUB=$gh ZMORA_GITHUB_API=$gh bash -c \"\$(curl -fsSL $gh/$repo/releases/latest/download/install.sh)\"" > "$out/install.txt" 2>&1
check "install exit 0, Zmora is running" grep -q "Zmora is running" "$out/install.txt"
check "version v0.2.0" X "test \"\$(cat /usr/local/lib/zmora/version)\" = v0.2.0"
grep -q "Zmora is running" "$out/install.txt" || { tail -20 "$out/install.txt"; echo "== the install failed; stopping here" | tee -a "$out/result.txt"; exit 1; }

echo "== 2. the helper: root-only socket, fixed list"
check "socket is root:zmora 0660" X "test \"\$(stat -c '%U:%G %a' /run/zmora-host.sock)\" = 'root:zmora 660'"
check "helper answers status" X "python3 -I -c 'import socket;s=socket.socket(socket.AF_UNIX);s.connect(\"/run/zmora-host.sock\");s.sendall(b\"a status\\n\");print(s.makefile().read())' | grep -q 'state done'"
X "useradd -m other 2>/dev/null; true"
check "another user cannot open it" X "! runuser -u other -- python3 -I -c 'import socket;s=socket.socket(socket.AF_UNIX);s.connect(\"/run/zmora-host.sock\")'"
ask_helper() { X "python3 -I -c 'import socket,sys;s=socket.socket(socket.AF_UNIX);s.connect(\"/run/zmora-host.sock\");s.sendall(sys.argv[1].encode()+b\"\\n\");print(s.makefile().read())' \"$1\""; }
check "an action not on the list is refused" grep -q "no such action" <<<"$(ask_helper 'c1 shell id')"
check "a bad argument is refused" grep -q "version looks like" <<<"$(ask_helper 'c2 update_apply v1;id')"
check "too much is refused" grep -q "too much" <<<"$(ask_helper 'c3 restart now please')"
check "nothing was run for them" X "! ls /var/lib/zmora-host/c1 /var/lib/zmora-host/c2 /var/lib/zmora-host/c3"
check "the zmora user may restart only through it (no sudo)" X "! runuser -u zmora -- sudo -n true"

echo "== 3. the stand-in Cloudflare: its CA trusted as a real one would be, the name points here"
cadir=$(mktemp -d)
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj "/CN=stand-in CA" -keyout "$cadir/ca.key" -out "$cadir/ca.crt" 2>/dev/null
openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=zmora.test" -keyout "$cadir/tls.key" -out "$cadir/tls.csr" 2>/dev/null
printf 'subjectAltName=DNS:zmora.test\nextendedKeyUsage=serverAuth\n' > "$cadir/ext"
openssl x509 -req -in "$cadir/tls.csr" -CA "$cadir/ca.crt" -CAkey "$cadir/ca.key" -CAcreateserial -days 2 -extfile "$cadir/ext" -out "$cadir/tls.crt" 2>/dev/null
openssl x509 -in "$cadir/tls.crt" -pubkey -noout | openssl pkey -pubin -outform der | openssl dgst -sha256 -binary | base64 > "$out/spki"
X "mkdir -p /var/lib/fakecf /usr/local/share/ca-certificates"
D cp "$cadir/tls.crt" "$ct:/var/lib/fakecf/tls.crt"; D cp "$cadir/tls.key" "$ct:/var/lib/fakecf/tls.key"
D cp "$cadir/ca.crt" "$ct:/usr/local/share/ca-certificates/standin.crt"
X "update-ca-certificates >/dev/null 2>&1; echo '127.0.0.1 zmora.test' >> /etc/hosts"
# The moment Cloudflare's real package is installed, the stand-in goes in front of it
# (/usr/local/sbin comes first in the helper's PATH): the real one never signs in.
D cp "$here/fakecloudflared" "$ct:/var/lib/fakecf/fakecloudflared"
cat > "$cadir/99zmora-standin" <<'APT'
DPkg::Post-Invoke { "if [ -x /usr/bin/cloudflared ] || [ -x /usr/local/bin/cloudflared ]; then install -m 755 /var/lib/fakecf/fakecloudflared /usr/local/sbin/cloudflared; fi"; };
APT
D cp "$cadir/99zmora-standin" "$ct:/etc/apt/apt.conf.d/99zmora-standin"
# Guard: nothing in the container reaches Cloudflare's account side, only its package server.
X "printf '0.0.0.0 %s\\n' api.cloudflare.com login.cloudflareaccess.org dash.cloudflare.com region1.v2.argotunnel.com region2.v2.argotunnel.com update.argotunnel.com >> /etc/hosts"
check "the container cannot reach Cloudflare's account side" X "! curl -s --max-time 5 https://api.cloudflare.com/ -o /dev/null"
rm -rf "$cadir"

echo "== 4. setup in the browser, from the link the installer printed"
link=$(grep -oE 'https?://[0-9.]+:7791/[^ ]*#code=[^ ]+' "$out/install.txt" | head -1)
[ -n "$link" ] || link=$(grep -oE 'https?://[0-9.]+:7791/[^ ]+' "$out/install.txt" | grep -m1 code)
echo "setup link: ${link%%#*}#code=..." >> "$out/result.txt"
"$PY" -I "$here/claim.py" "$link" "$murl" "$out/claim" > "$out/claim.json" 2> "$out/claim.err"
check "setup walked to Zmora is ready" grep -q '"after_finish_url"' "$out/claim.json"
base=$(grep -oE 'https?://[0-9.]+:7791' <<<"$link")

echo "== 5. the first chat: Zmora asks for a passkey itself, puts itself on the web for it, and answers"
SPKI="$out/spki" CARDS_MINUTES=${CARDS_MINUTES:-45} "$PY" -I "$here/cards.py" "$base" "$out/claim/state.json" "$ct" "$out/web" \
  "${WEB_ASK:-Hello! In one sentence: what can you do for me?}" > "$out/web.json" 2> "$out/web.err"
check "the web task ended done" grep -q '"end": "done"' "$out/web.json"
check "the first card was Zmora's own passkey card, unasked" "$PY" -I -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(not d["cards"] or "Make your passkey" not in d["cards"][0]["text"])' "$out/web.json"
check "the person typed only the web name" grep -q '"button": "web card: zmora.test"' "$out/web.json"
check "the passkey link opened at https://zmora.test" grep -q '"passkey_link_origin": "https://zmora.test"' "$out/web.json"
check "the question was answered after the passkey" "$PY" -I -c 'import json,sys; d=json.load(open(sys.argv[1])); s=d.get("task_show",""); sys.exit("done" not in s)' "$out/web.json"
check "cloudflared installed from Cloudflare's packages, key checked" X "dpkg -s cloudflared | grep -q 'Status: install ok installed' && grep -q signed-by /etc/apt/sources.list.d/cloudflared.list"
check "a passkey card was shown in the chat" grep -q '"button": "Make my passkey"' "$out/web.json"
check "the real cloudflared never ran a login, tunnel or route" X "! grep -l 'cloudflared' /var/lib/zmora-host/*/out | xargs grep -l 'Waiting for login' 2>/dev/null | grep -q ."
check "the stand-in Cloudflare saw the sign-in, a tunnel and the DNS route" X "test -s /root/.cloudflared/cert.pem && grep -q '\"zmora\"' /var/lib/fakecf/tunnels.json && grep -q zmora.test /var/lib/fakecf/dns.json"
check "the tunnel runs as a service" X "systemctl is-active -q zmora-tunnel.service"
check "Zmora's address is https://zmora.test" Z "/usr/local/bin/zmora site | grep -q 'https://zmora.test'"
check "from the internet, the sign-in page answers at the new name" X "curl -sf --max-time 10 -H 'X-Standin-Client: 203.0.113.9' https://zmora.test/login | grep -qi passkey"
check "from the internet, nothing else without a passkey" X "test \"\$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -H 'X-Standin-Client: 203.0.113.9' https://zmora.test/settings)\" != 200"
check "a passkey was made at the new name" grep -qE '"passkeys_made": [1-9]' "$out/web.json"
check "no approval card offered always-allow for a web step" "$PY" -I -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(any(c["always"] and "host_web" in c["text"] for c in d["cards"]))' "$out/web.json"

echo "== 5b. lost the phone: a new passkey from the chat, on a card; the old one stays"
site="https://zmora.test"; ss="$out/web/state-site.json"
SITE_IP=$ctip SPKI="$out/spki" CARDS_MINUTES=15 "$PY" -I "$here/cards.py" "$site" "$ss" "$ct" "$out/lost" \
  "${LOST_ASK:-I lost my phone. Give me a card to make a new passkey.}" > "$out/lost.json" 2> "$out/lost.err"
check "the lost-phone task ended done" grep -q '"end": "done"' "$out/lost.json"
check "a card for another passkey was shown" grep -q 'Make another passkey' "$out/lost.json"
check "a second passkey was made" grep -qE '"passkeys_made": [1-9]' "$out/lost.json"
[ -s "$out/lost/state-site.json" ] && ss="$out/lost/state-site.json"

echo "== 6. an update from the chat, which restarts Zmora under the task"
publish v0.2.1 v0.2.0
SITE_IP=$ctip SPKI="$out/spki" CARDS_MINUTES=20 "$PY" -I "$here/cards.py" "$site" "$ss" "$ct" "$out/update" \
  "${UPDATE_ASK:-Check whether there is an update for Zmora, and if there is, install it.}" > "$out/update.json" 2> "$out/update.err"
check "the update task ended done" grep -q '"end": "done"' "$out/update.json"
check "now v0.2.1" X "test \"\$(cat /usr/local/lib/zmora/version)\" = v0.2.1"
check "the program itself is v0.2.1" X "/usr/local/bin/zmora version | grep -qx 'zmora v0.2.1'"
check "no update attempt failed" X "for d in /var/lib/zmora-host/*/; do if grep -q '^update_apply' \$d/asked; then test \"\$(cat \$d/rc)\" = 0 || exit 1; fi; done"
check "the update ran once" X "test \"\$(grep -l '^update_apply' /var/lib/zmora-host/*/asked | wc -l)\" = 1"
check "always allowed: the update check" grep -q '"button": "always allow"' "$out/update.json"
SITE_IP=$ctip SPKI="$out/spki" CARDS_MINUTES=10 "$PY" -I "$here/cards.py" "$site" "$ss" "$ct" "$out/again" "Check whether there is an update for Zmora. Do not install anything." > "$out/again.json" 2> "$out/again.err"
check "the second check went on without a card" "$PY" -I -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(d["end"] != "done" or any("update_check" in c["text"] for c in d["cards"]))' "$out/again.json"
check "the always-allow and its uses are on the Rules page record" Z "/usr/local/bin/zmora events | grep -c grant.used | grep -qv '^0$'"

echo "== 7. state kept"
X "journalctl -u 'zmora-host@*' --no-pager -n 200" > "$out/helper-journal.txt" 2>&1
Z "journalctl --user -u zmora --no-pager -n 400" > "$out/zmora-journal.txt" 2>&1
X "cat /var/lib/fakecf/calls.log" > "$out/fakecf-calls.txt" 2>&1
X "for d in /var/lib/zmora-host/*/; do echo \"\$d \$(cat \$d/asked) rc=\$(cat \$d/rc 2>/dev/null)\"; done" > "$out/helper-jobs.txt" 2>&1
echo "== $pass passed, $fail failed" | tee -a "$out/result.txt"
[ "$fail" = 0 ]
