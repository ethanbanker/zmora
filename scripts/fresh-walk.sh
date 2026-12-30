#!/usr/bin/env bash
# Walk a fresh install the way a person with a phone meets it, as far as
# a script honestly can: boot a scratch instance, open it with a phone's
# browser identity, and do the setup steps over the same calls the page
# makes — wrong code first, then the real one, claim the owner, read the
# provider and connection catalogues, set approvals, finish.
#
#   scripts/fresh-walk.sh [ZMORA]
#
# What this cannot prove, and a person still owes on a real phone before
# calling first run done: making a passkey at the site's https address,
# signing in to a subscription provider, the first task on a real model,
# and whether the pages feel right at phone width. The walk prints that
# list at the end rather than pretending.
set -euo pipefail
die() { echo "fresh-walk: $*" >&2; exit 2; }
bin=${1:-}
if [ -z "$bin" ]; then
  if [ -x ./bin/zmora ]; then bin=./bin/zmora; else bin=$(command -v zmora || true); fi
fi
[ -n "$bin" ] && [ -x "$bin" ] || die "no zmora binary: build one (make build) or pass its path"
bin=$(cd "$(dirname "$bin")" && pwd)/$(basename "$bin")
command -v python3 >/dev/null || die "python3 is needed for the walk"

scratch=$(mktemp -d "${TMPDIR:-/tmp}/zmora-fresh-walk.XXXXXX")
webport=$(( (RANDOM % 20000) + 20000 ))
handport=$(( webport + 1 ))
"$bin" up --data "$scratch/data" --work "$scratch/work" \
  --web "127.0.0.1:$webport" --hand "127.0.0.1:$handport" --browser none \
  >"$scratch/up.log" 2>&1 &
pid=$!
cleanup() { kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; rm -rf "$scratch"; }
trap cleanup EXIT

for i in $(seq 1 100); do
  if python3 -c "import socket,sys; s=socket.socket(); sys.exit(0 if s.connect_ex(('127.0.0.1',$webport))==0 else 1)"; then break; fi
  if ! kill -0 "$pid" 2>/dev/null; then
    cat "$scratch/up.log" >&2
    if grep -qi 'sandbox does not work\|AppArmor' "$scratch/up.log"; then
      echo "fresh-walk: NOT RUN — this machine cannot run Zmora's sandbox yet (see above and docs/guide/getting-started.md). The walk itself was not tested here; run it where an installed copy runs." >&2
      exit 3
    fi
    die "the scratch instance did not start"
  fi
  sleep 0.2
done

ZMORA_BIN="$bin" ZMORA_DATA="$scratch/data" ZMORA_WEB="http://127.0.0.1:$webport" python3 - <<'PY'
import http.cookiejar, json, os, re, subprocess, sys, time, urllib.request, urllib.error

base = os.environ["ZMORA_WEB"]
jar = http.cookiejar.CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar),
    urllib.request.HTTPRedirectHandler())
phone = {"User-Agent": "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"}
t0 = time.time()
step = 0
def say(what):
    global step; step += 1
    print(f"fresh-walk: step {step} ok ({time.time()-t0:.1f}s) — {what}")
def req(method, path, body=None, redirect=True):
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(base + path, data=data, method=method, headers=dict(phone))
    if body is not None:
        r.add_header("Content-Type", "application/json")
        r.add_header("Origin", base)
        r.add_header("Sec-Fetch-Site", "same-origin")
    op = opener
    if not redirect:
        op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar),
            type("NoRedir", (urllib.request.HTTPRedirectHandler,), {"redirect_request": lambda *a, **k: None})())
    try:
        with op.open(r, timeout=20) as resp:
            return resp.status, resp.headers.get("Location", ""), resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.headers.get("Location", ""), e.read().decode("utf-8", "replace")
def call(method, path, body=None):
    code, _, text = req(method, "/start/api" + path, body)
    try: return code, json.loads(text)
    except Exception: return code, {"error": text}
def must(cond, what, extra=""):
    if not cond:
        print(f"fresh-walk: FAIL — {what} {extra}", file=sys.stderr); sys.exit(1)
    say(what)

code, loc, _ = req("GET", "/", redirect=False)
must(code in (301, 302, 303, 307, 308) and loc == "/start/", "home sends a fresh install to setup", f"{code} {loc}")
code, _, page = req("GET", "/start/")
must(code == 200 and 'name="viewport"' in page, "setup page answers, phone viewport set", str(code))
for asset in ("onboarding.js", "api.js", "onboarding.css", "theme.css"):
    code, _, _ = req("GET", "/start/" + asset)
    must(code == 200, f"setup asset {asset}", str(code))
code, st = call("GET", "/setup/state")
must(code == 200 and st.get("fresh") is True and st["steps"]["owner"] == "todo", "state says fresh, owner to do", str(st))
code, _ = call("GET", "/setup/providers/catalog")
must(code == 401, "catalogue is shut before there is an owner", str(code))
code, x = call("POST", "/setup/owner/claim", {"code": "AAAA-BBBB", "name": "Walker"})
must(code == 403, "a wrong setup code is refused plainly", f"{code} {x}")
out = subprocess.run([os.environ["ZMORA_BIN"], "code", "--data", os.environ["ZMORA_DATA"]],
                     capture_output=True, text=True, timeout=20)
m = re.search(r"[A-Z2-9]{4}-[A-Z2-9]{4}", out.stdout)
must(m is not None, "the machine prints a setup code", out.stdout + out.stderr)
code, claim = call("POST", "/setup/owner/claim", {"code": m.group(0), "name": "Walker"})
must(code == 200 and claim.get("claim_token"), "the real code claims", f"{code} {claim}")
code, x = call("POST", "/setup/owner/passkey", {"claim_token": claim["claim_token"], "credential": None})
must(code == 200, "owner made (no passkey at a bare local address, as the page says)", f"{code} {x}")
code, _ = call("PUT", "/setup/steps/owner", {"status": "done", "data": {"name": "Walker"}})
must(code == 200, "owner step kept for resume", str(code))
code, _ = call("PUT", "/setup/steps/models", {"status": "skipped"})
must(code == 400, "the models step cannot be skipped", str(code))
code, cat = call("GET", "/setup/providers/catalog")
must(code == 200 and len(cat.get("kinds", [])) > 0, "provider catalogue lists kinds", str(code))
code, conns = call("GET", "/setup/connections/catalog")
must(code == 200 and len(conns.get("connections", [])) > 0, "connection catalogue is not empty", str(code))
code, _ = call("PUT", "/setup/approvals", {"ask": {"shell": True}, "budgets": {"task_usd": 1, "day_usd": 3}})
must(code == 200, "approvals and budgets saved", str(code))
code, x = call("POST", "/setup/finish", {})
must(code == 200 and x.get("home") == "/", "finish hands back home", f"{code} {x}")
code, loc, _ = req("GET", "/", redirect=False)
must(not loc.startswith("/start"), "home is home again after finish", f"{code} {loc}")
print(f"fresh-walk: PASS — {step} phone-first steps in {time.time()-t0:.1f}s on a scratch instance")
print("fresh-walk: still owed by a person on a real phone: passkey at the https site address,")
print("fresh-walk: subscription provider sign-in, first task on a real model, and the feel at phone width")
PY
