#!/usr/bin/env bash
# How much mechanical work does the local model finish by itself? Runs N rounds
# of 4 small tasks at tier auto. Every login is left out, so a task that leaves
# the helpers tier stops there and costs nothing.
set -euo pipefail
cd "$(dirname "$0")/.."
N=${1:-6}
port() { python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; } # a fixed one may be taken
HAND_PORT=$(port)
H=${ZMORA_BIN:-$PWD/bin/zmora}
D=$(mktemp -d "${TMPDIR:-/tmp}/loc.XXXX")
export ZMORA_DATA=$D/data
trap 'kill ${DP:-} ${HP:-} 2>/dev/null || true; [ -n "${KEEP:-}" ] && echo "kept $D" || rm -rf "$D"' EXIT
python3 -I accept/config.py "$D/config.json" --free-only
"$H" hand --dir "$D/hand" --work "$D/work" --addr 127.0.0.1:$HAND_PORT >/dev/null & HP=$!
sleep 1
"$H" daemon --hand http://127.0.0.1:$HAND_PORT --hand-token-file "$D/hand/token" --config "$D/config.json" >"$D/log" 2>&1 & DP=$!
for _ in $(seq 60); do "$H" providers >/dev/null 2>&1 && break; sleep 0.5; done
python3 -I - "$D" "$N" <<'EOF'
import json, os, sys
d, n = sys.argv[1], int(sys.argv[2])
def put(p, s): os.makedirs(os.path.dirname(p), exist_ok=True); open(p, "w").write(s)
for r in range(n):
    w = f"{d}/work/r{r}"
    put(f"{w}/orders.log", "".join(f"2026-12-{i%28+1:02d} order={1000+i} status={'FAILED' if i%37==5 else 'ok'} amount={i*3%97}\n" for i in range(400)))
    put(f"{w}/contacts.md", "# People\n- Ann, Ann.Lee@Example.com, sales\n- Bo (bo@example.org)\n* Cy: cy_1@mail.example.net / ann.lee@example.com\n- Di, no address yet\n")
    put(f"{w}/settings.ini", "[net]\nport=8080\nhost=example.local\n\n[log]\nlevel=info\npath=/var/log/x=y.log\n")
    want = {"net": {"port": "8080", "host": "example.local"}, "log": {"level": "info", "path": "/var/log/x=y.log"}}
    tasks = [
      ("Write the order numbers of all FAILED orders to {w}/failed.txt", "{w}/orders.log has one order per line, e.g. '2026-12-01 order=1000 status=ok amount=0'. Write only the numbers of orders with status=FAILED, one per line, in file order.", "failed.txt",
       "grep status=FAILED {w}/orders.log | sed 's/.*order=\\([0-9]*\\).*/\\1/' | diff - {w}/failed.txt"),
      ("Write the sum of all order amounts to {w}/total.txt", "{w}/orders.log has lines like '2026-12-01 order=1000 status=ok amount=0'. Write the sum of all amounts, digits only.", "total.txt",
       "test \"$(awk -F= '{{s+=$NF}} END {{print s}}' {w}/orders.log)\" = \"$(cat {w}/total.txt)\""),
      ("Extract the email addresses from {w}/contacts.md into {w}/emails.csv", "One address per line, lowercase, sorted, no duplicates, nothing else in the file.", "emails.csv",
       "printf 'ann.lee@example.com\\nbo@example.org\\ncy_1@mail.example.net\\n' | diff - {w}/emails.csv"),
      ("Convert {w}/settings.ini to {w}/settings.json", "Write the same data as nested objects, one per section, all values as strings.", "settings.json",
       "python3 -I -c 'import json; assert json.load(open(\"{w}/settings.json\")) == " + json.dumps(want).replace("{", "{{").replace("}", "}}") + "'"),
    ]
    for i, (goal, brief, out, check) in enumerate(tasks):
        rel = f"r{r}"
        json.dump(dict(goal=goal.format(w=rel), brief=brief.format(w=rel), playbook="extraction", scope=[rel], output=f"{rel}/{out}",
                       verification="$ " + check.format(w=rel)), open(f"{d}/b-{r}-{i}.json", "w"))
EOF
T0=$SECONDS
for f in "$D"/b-*.json; do "$H" task create "$f" >/dev/null; done
for _ in $(seq 900); do [ "$(sqlite3 "$D/data/zmora.db" "SELECT count(*) FROM tasks WHERE state IN ('queued','running')")" = 0 ] && break; sleep 0.5; done
q() { sqlite3 "$D/data/zmora.db" "$1"; }
q "SELECT f||': '||sum(ok)||' of '||count(*)||' done locally' FROM (SELECT substr(output, instr(output,'/')+1) f, state='done' AND run_tier='helpers' ok FROM tasks) GROUP BY f"
q "SELECT 'total: '||sum(state='done' AND run_tier='helpers')||' of '||count(*)||' done locally in $((SECONDS-T0)) s' FROM tasks"
q "SELECT 'model calls: '||count(*)||', tokens out '||sum(tokens_out) FROM model_calls"
q "SELECT 'refused replies: '||count(*) FROM events WHERE type='gate.refused'"
q "SELECT '  left local: '||task_id||' '||json_extract(payload,'$.reason')||': '||substr(json_extract(payload,'$.detail'),1,300) FROM events WHERE type='task.blocked' AND json_extract(payload,'$.reason')<>'model_unavailable'"
