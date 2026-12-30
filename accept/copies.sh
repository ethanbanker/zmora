#!/usr/bin/env bash
# Several local workers change one file at the same time, with and without their own
# copy of the files. Counts what got lost. Runs N rounds of 4 workers; the local
# server only, so it costs nothing.
set -euo pipefail
cd "$(dirname "$0")/.."
N=${1:-4}
port() { python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; } # a fixed one may be taken
HAND_PORT=$(port)
H=${ZMORA_BIN:-$PWD/bin/zmora}
LOST=
D=$(mktemp -d "${TMPDIR:-/tmp}/cop.XXXX")
export ZMORA_DATA=$D/data
trap 'kill ${DP:-} ${HP:-} 2>/dev/null || true; [ -n "${KEEP:-}${LOST:-}" ] && echo "kept $D" || rm -rf "$D"' EXIT
python3 -I accept/config.py "$D/config.json" --free-only
"$H" hand --dir "$D/hand" --work "$D/work" --addr 127.0.0.1:$HAND_PORT >"$D/hand.log" 2>&1 & HP=$!
sleep 1; kill -0 $HP 2>/dev/null || { echo "FAIL the hand did not start: $(cat "$D/hand.log")"; exit 1; }
"$H" daemon --hand http://127.0.0.1:$HAND_PORT --hand-token-file "$D/hand/token" --config "$D/config.json" >"$D/log" 2>&1 & DP=$!
for _ in $(seq 60); do "$H" providers >/dev/null 2>&1 && break; sleep 0.5; done
q() { sqlite3 -cmd '.timeout 3000' "$D/data/zmora.db" "$1"; }
python3 -I - "$D" "$N" <<'EOF'
import json, os, sys
d, n = sys.argv[1], int(sys.argv[2])
facts = {"Ports": ("web on 8080", "database on 5432"), "Owners": ("Ann owns billing", "Bo owns search"), "Backups": ("nightly at 03:00", "kept for 30 days"), "Limits": ("200 requests a minute", "uploads up to 25 MB")}
for own in (0, 1):
    for r in range(n):
        w = f"{'own' if own else 'shared'}{r}"; os.makedirs(f"{d}/work/{w}")
        open(f"{d}/work/{w}/handbook.md", "w").write("# Handbook\n\n" + "".join(f"## {t}\n\nTBD\n\n" for t in facts) + "## Contact\n\nAsk at the front desk.\n")
        for i, (t, f) in enumerate(facts.items()):
            b = dict(goal=f"Fill in the section {t} of {w}/handbook.md",
                     brief=f"In {w}/handbook.md, replace the line TBD under '## {t}' with these two bullet points: '- {f[0]}' and '- {f[1]}'. Leave every other line as it is. Other people fill in the other sections." + ("" if own else f" Then write the word done to {w}/done-{i}.txt."),
                     playbook="extraction", tier="helpers", scope=[w], output=f"{w}/handbook.md" if own else f"{w}/done-{i}.txt",
                     verification=f"$ grep -qxF -- '- {f[0]}' {w}/handbook.md && grep -qxF -- '- {f[1]}' {w}/handbook.md && ! sed -n '/^## {t}$/,/^## /p' {w}/handbook.md | grep -q TBD")
            if own: b["own_copy"] = True
            json.dump(b, open(f"{d}/{w}-{i}.json", "w"))
EOF
for kind in shared own; do T0=$SECONDS
  for r in $(seq 0 $((N-1))); do ids=()
    for i in 0 1 2 3; do ids+=("$("$H" task create "$D/$kind$r-$i.json" | grep -o 't_[0-9a-f]*' | head -1)"); done
    in=$(printf "'%s'," "${ids[@]}"); in=${in%,}
    for _ in $(seq 600); do [ "$(q "SELECT count(*) FROM tasks WHERE id IN ($in) AND state IN ('queued','running')")" = 0 ] && break; sleep 0.5; done
  done
  python3 -I - "$D" "$kind" "$N" $((SECONDS-T0)) "$(q "SELECT json_group_array(json_object('goal',goal,'state',state,'failed',(SELECT count(*) FROM events WHERE task_id=tasks.id AND type='attempt.failed'))) FROM tasks WHERE goal LIKE '% of $kind%/handbook.md'")" <<'EOF' || LOST=1
import json, re, sys
d, kind, n, secs, ts = sys.argv[1], sys.argv[2], int(sys.argv[3]), sys.argv[4], json.loads(sys.argv[5])
done = lost = told = whole = 0
for t in ts:
    sec, w = re.match(r"Fill in the section (\w+) of (\w+)/", t["goal"]).groups()
    body = open(f"{d}/work/{w}/handbook.md").read()
    part = re.search(rf"## {sec}\n(.*?)(?=\n## |\Z)", body, re.S)
    there = bool(part) and "TBD" not in part[1] and part[1].count("- ") == 2
    told += t["failed"]
    if t["state"] == "done":
        done += 1; lost += not there
        if kind == "own" and not there: print(f"   {w} {sec}, said to be done: {part and part[0]!r}")
    elif kind == "own": print(f"   {w} {sec}: {t['state']}")
for r in range(n):
    b = open(f"{d}/work/{kind}{r}/handbook.md").read()
    whole += b.count("## ") == 5 and "TBD" not in b and "front desk" in b and b.count("- ") == 8
name = "own copies " if kind == "own" else "shared files"
print(f"   {name}: {done} of {len(ts)} workers said done, {lost} of those lost their section, {whole} of {n} handbooks complete, {told} failed checks, {secs} s")
sys.exit(kind == "own" and (lost > 0 or done < 0.8 * len(ts)))
EOF
done
[ -z "$LOST" ] && echo "PASS own copies lose nothing" || { echo "FAIL own copies"; exit 1; }
