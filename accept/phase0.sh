#!/usr/bin/env bash
# ACCEPTANCE A1 and A5 against the real binary. Takes about 75 seconds.
# A1: a 60 s command, daemon killed with -9 at 10 s, restarted.
# A5: view tables deleted, rebuilt from the event log, compared.
set -euo pipefail
cd "$(dirname "$0")/.."
H=${ZMORA_BIN:-$PWD/bin/zmora}
D=$(mktemp -d "${TMPDIR:-/tmp}/a0.XXXX")
PORT=${PORT:-7799}
brief() { # goal, script file -> a brief whose script the fake model follows
  python3 -I -c 'import json,sys; print(json.dumps(dict(goal=sys.argv[1], brief=open(sys.argv[2]).read(), tier="orchestrator", scope=["."], output="ends", verification="by eye")))' "$@"
}
export ZMORA_DATA=$D/data
fail() { echo "FAIL: $*"; exit 1; }
trap 'kill -9 ${DP:-} ${HP:-} 2>/dev/null || true; rm -rf "$D"' EXIT

"$H" hand --dir "$D/hand" --work "$D/work" --addr 127.0.0.1:$PORT & HP=$!
sleep 1
daemon() {
  "$H" daemon --hand http://127.0.0.1:$PORT --hand-token-file "$D/hand/token" --fake-model & DP=$!
  for _ in $(seq 50); do "$H" recovery >/dev/null 2>&1 && return; sleep 0.1; done
  fail "daemon did not start"
}
daemon

cat > "$D/brief" <<'EOF'
{"turns":[
 {"action":{"kind":"tool","tool":"shell","input":{"command":"date +%s.%N >> starts; sleep 60; date +%s.%N >> ends; echo finished-ok"}}},
 {"action":{"kind":"complete","summary":"60 s command ran","evidence":{"command":"sleep 60","result":"finished-ok"},"artifacts":["ends"]}}]}
EOF
ID=$(brief "A1: 60 s command" "$D/brief" | "$H" task create - --profile me)
sleep 10
echo "== kill -9 daemon at 10 s"
kill -9 $DP; wait $DP 2>/dev/null || true
sleep 3
daemon
echo "== recovery report"
"$H" recovery | tee "$D/rec"
grep -q "$ID" "$D/rec" || fail "A1: task not in the recovery report"
grep -q reattached "$D/rec" || fail "A1: command not reattached"
for _ in $(seq 120); do "$H" task list | grep -q " done " && break; sleep 0.5; done
"$H" task list
"$H" task list | grep -q " done " || fail "A1: task did not finish"
[ "$(wc -l < "$D/work/starts")" = 1 ] || fail "A1: command ran more than once"
[ "$(wc -l < "$D/work/ends")" = 1 ] || fail "A1: command did not end exactly once"
[ "$("$H" events --task "$ID" | grep -c ' tool.finished ')" = 1 ] || fail "A1: result not recorded exactly once"
echo "PASS A1: started once, ended once, recorded once, ran $(paste "$D/work/starts" "$D/work/ends" | awk '{printf "%.1f", $2-$1}') s"

echo "== A5: delete the view tables, rebuild from events"
kill -9 $DP; wait $DP 2>/dev/null || true
dump() { for t in tasks model_calls; do sqlite3 "$ZMORA_DATA/zmora.db" ".mode quote" "SELECT * FROM $t ORDER BY id"; done; }
dump > "$D/before"
[ -s "$D/before" ] || fail "A5: nothing to compare"
sqlite3 "$ZMORA_DATA/zmora.db" "DROP TABLE tasks; DROP TABLE model_calls;"
"$H" rebuild || true   # reports a difference: the tables were just deleted
dump > "$D/after"
cmp "$D/before" "$D/after" || fail "A5: rebuilt views differ"
echo "PASS A5: $(sqlite3 "$ZMORA_DATA/zmora.db" "SELECT (SELECT count(*) FROM tasks)+(SELECT count(*) FROM model_calls)") rows identical"
