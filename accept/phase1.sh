#!/usr/bin/env bash
# Phase 1 against the real models: the local server and Claude login of this install.
# Uses a little of the plan's limit. The rest of B, D1 and E4 is in `make test`.
set -euo pipefail
cd "$(dirname "$0")/.."
port() { python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; } # a fixed one may be taken
HAND_PORT=$(port)
H=${ZMORA_BIN:-$PWD/bin/zmora}
D=$(mktemp -d "${TMPDIR:-/tmp}/p1.XXXX")
export ZMORA_DATA=$D/data
trap 'kill ${DP:-} ${HP:-} 2>/dev/null || true; [ -n "${KEEP:-}" ] && echo "kept $D" || rm -rf "$D"' EXIT
fail() { echo "FAIL $1"; FAILED=1; }
# A signed-out login comes first, so every Claude call has to pass over it.
python3 -I accept/config.py "$D/config.json" --signed-out-first
"$H" hand --dir "$D/hand" --work "$D/work" --addr 127.0.0.1:$HAND_PORT >/dev/null & HP=$!
sleep 1
"$H" daemon --hand http://127.0.0.1:$HAND_PORT --hand-token-file "$D/hand/token" --config "$D/config.json" >"$D/log" 2>&1 & DP=$!
for _ in $(seq 60); do "$H" providers >/dev/null 2>&1 && break; sleep 0.5; done
"$H" providers
mkdir -p "$D/work"
python3 -I - "$D/work/orders.log" <<'EOF'
import sys
with open(sys.argv[1], "w") as f:
    for i in range(400):
        f.write(f"2026-12-{i%28+1:02d} order={1000+i} status={'FAILED' if i%37==5 else 'ok'} amount={i*3%97}\n")
EOF
q() { sqlite3 "$D/data/zmora.db" "$1"; }
show() { q "SELECT '   '||tier||' '||model||' provider='||coalesce(provider,'')||' billing='||billing||' max_tokens='||max_tokens||' temp='||coalesce(temperature,'-')||' out='||tokens_out||' '||latency_ms||'ms '||state||' '||coalesce(error,'') FROM model_calls WHERE task_id='$1'"; }
run() { ID=$("$H" task create "$1" --wait | grep -o 't_[0-9a-f]*' | head -1); T=$(q "SELECT run_tier FROM tasks WHERE id='$ID'"); S=$(q "SELECT state FROM tasks WHERE id='$ID'"); show "$ID"; }
expect() { [ "$T" = "$2" ] && [ "$S" = "${3:-done}" ] && echo "PASS $1: $S at $T, $(q "SELECT tier_reason FROM tasks WHERE id='$ID'")" || fail "$1: $S at $T; $(q "SELECT state||' '||coalesce(result_summary,'') FROM tasks WHERE id='$ID'")"; }

echo "== C1 mechanical, tier auto"
cat > "$D/c1.json" <<'EOF'
{"goal": "Write the order numbers of all FAILED orders to failed.txt", "brief": "orders.log has one order per line, e.g. '2026-12-01 order=1000 status=ok amount=0'. Write only the numbers of orders with status=FAILED to failed.txt, one per line, in file order. Do not change orders.log.",
 "playbook": "extraction", "scope": ["orders.log", "failed.txt"], "output": "failed.txt",
 "verification": "$ grep status=FAILED orders.log | sed 's/.*order=\\([0-9]*\\).*/\\1/' | diff - failed.txt"}
EOF
run "$D/c1.json"; expect C1 local
[ "$(q "SELECT count(*) FROM model_calls WHERE task_id='$ID' AND tier='helpers' AND (max_tokens<4096 OR temperature NOT BETWEEN 0.1 AND 0.2 OR billing<>'free')")" = 0 ] || fail "C1: wrong settings"

echo "== C2 judgment, tier auto"
cat > "$D/c2.json" <<'EOF'
{"goal": "Review this function for bugs", "brief": "def mean(xs): return sum(xs) / len(xs)\nReport the one most important bug in two sentences. Everything you need is here; no tool is needed.", "scope": ["."], "output": "read-only", "verification": "the bug named is real"}
EOF
run "$D/c2.json"; expect C2 worker

echo "== C3 deep-reasoning tag, then the uncertain flag"
cat > "$D/c3.json" <<'EOF'
{"goal": "DEEP-REASONING: is 2^61-1 prime?", "brief": "Answer yes or no with one sentence of reason. No tool is needed.", "scope": ["."], "output": "read-only", "verification": "the answer is right"}
EOF
run "$D/c3.json"; expect C3b deep
sed 's/DEEP-REASONING: //; s/"scope"/"uncertain": true, "scope"/' "$D/c3.json" > "$D/c3c.json"
run "$D/c3c.json"; expect C3c deep

echo "== a real tree: orchestrator delegates to Cascade"
cat > "$D/tree.json" <<'EOF'
{"goal": "Get two files made: counts.txt and total.txt", "brief": "orders.log has lines like '2026-12-01 order=1000 status=ok amount=0'. Delegate two extraction tasks in one go: (1) write the number of status=ok lines to counts.txt; (2) write the sum of all amounts to total.txt. Give each a shell verification that recomputes the value from orders.log. When both are done, complete.",
 "tier": "orchestrator", "scope": ["."], "output": "read-only", "verification": "$ test $(grep -c status=ok orders.log) = $(cat counts.txt) && test $(awk -F= '{s+=$NF} END {print s}' orders.log) = $(cat total.txt)"}
EOF
run "$D/tree.json"; expect tree orchestrator
q "SELECT '   child '||goal||' | '||run_tier||' '||state||' | '||tier_reason FROM tasks WHERE parent_id='$ID'"

echo "== the pool: nothing ran on the signed-out login"
[ "$(q "SELECT count(*) FROM model_calls WHERE provider='signed-out'")" = 0 ] && [ "$(q "SELECT count(*) FROM model_calls WHERE provider<>'signed-out' AND billing='subscription'")" -gt 0 ] && echo "PASS pool" || fail pool
"$H" costs
cat "$D/log" | tail -5
exit ${FAILED:-0}
