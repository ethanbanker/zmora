#!/usr/bin/env bash
# Size and memory under load: 200 tasks, 3 commands each, one printing 9 KB.
set -euo pipefail
cd "$(dirname "$0")/.."
port() { python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; } # a fixed one may be taken
HAND_PORT=$(port)
H=${ZMORA_BIN:-$PWD/bin/zmora}
D=$(mktemp -d "${TMPDIR:-/tmp}/load.XXXX")
export ZMORA_DATA=$D/data ZMORA_PROFILE=me
trap 'kill ${DP:-} ${HP:-} 2>/dev/null || true; rm -rf "$D"' EXIT
"$H" hand --dir "$D/hand" --work "$D/work" --addr 127.0.0.1:$HAND_PORT >/dev/null & HP=$!
sleep 1
"$H" daemon --hand http://127.0.0.1:$HAND_PORT --hand-token-file "$D/hand/token" --fake-model >/dev/null & DP=$!
sleep 1
cat > "$D/b" <<'EOF'
{"turns":[{"action":{"kind":"tool","tool":"shell","input":{"command":"seq 1 2000"}}},
{"action":{"kind":"tool","tool":"shell","input":{"command":"echo b"}}},
{"action":{"kind":"tool","tool":"shell","input":{"command":"echo c"}}},
{"action":{"kind":"complete","summary":"ok","evidence":"abc"}}]}
EOF
brief() { # goal, script file -> a brief whose script the fake model follows
  python3 -I -c 'import json,sys; print(json.dumps(dict(goal=sys.argv[1], brief=open(sys.argv[2]).read(), tier="orchestrator", scope=["."], output="read-only", verification="by eye")))' "$@"
}
brief load "$D/b" > "$D/b.json"
T0=$SECONDS
for _ in $(seq 200); do "$H" task create "$D/b.json" >/dev/null; done
until [ "$("$H" task list | grep -c ' done ' || true)" = 200 ]; do sleep 0.2; done
echo "200 tasks in $((SECONDS-T0)) s"
echo "daemon $(grep VmRSS /proc/$DP/status)"; echo "hand   $(grep VmRSS /proc/$HP/status)"
kill $DP; wait $DP 2>/dev/null || true
echo "events: $(sqlite3 "$D/data/zmora.db" 'select count(*) from events')"
sqlite3 "$D/data/zmora.db" 'pragma wal_checkpoint(truncate)' >/dev/null
echo "db bytes: $(stat -c %s "$D/data/zmora.db")"
echo "artifact bytes: $(du -sb "$D/data/artifacts" | cut -f1)"
