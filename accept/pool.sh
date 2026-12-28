#!/usr/bin/env bash
# Failover between real logins, in both directions. For each pair, a wrapper
# makes the first login look limit-reached; the second answers for real.
# Usage: accept/pool.sh CONFIG_DIR_1 CONFIG_DIR_2   (two logins of one person)
set -euo pipefail
cd "$(dirname "$0")/.."
[ $# = 2 ] || { sed -n 2,4p "$0"; exit 2; }
H=${ZMORA_BIN:-$PWD/bin/zmora}; REAL=$(command -v claude); RC=0
one() { # limited-login working-login
  local D; D=$(mktemp -d "${TMPDIR:-/tmp}/pool.XXXX"); export ZMORA_DATA=$D/data
  cat > "$D/claude" <<EOF
#!/bin/sh
if [ "\$1" != auth ] && [ "\$CLAUDE_CONFIG_DIR" = "$1" ]; then
  cat >/dev/null
  echo '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","resetsAt":$(($(date +%s)+3600))}}'
  echo '{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You have hit your 5-hour limit"}'; exit 1
fi
exec "$REAL" "\$@"
EOF
  chmod +x "$D/claude"
  python3 -I accept/config.py "$D/config.json" --claude "$D/claude" --logins "$1" "$2"
  "$H" hand --dir "$D/hand" --work "$D/work" --addr 127.0.0.1:7796 >/dev/null & local HP=$!
  sleep 1
  "$H" daemon --hand http://127.0.0.1:7796 --hand-token-file "$D/hand/token" --config "$D/config.json" >"$D/log" 2>&1 & local DP=$!
  for _ in $(seq 60); do "$H" providers >/dev/null 2>&1 && break; sleep 0.5; done
  echo '{"goal":"Review this function for bugs","brief":"def mean(xs): return sum(xs) / len(xs)\nReport the one most important bug in one sentence. Everything you need is here; no tool is needed.","scope":["."],"output":"read-only","verification":"by eye"}' > "$D/t.json"
  "$H" task create "$D/t.json" --wait | cut -c1-200 || true
  "$H" providers
  sqlite3 "$D/data/zmora.db" "SELECT '   '||provider||' '||model||' '||state||' '||latency_ms||'ms '||substr(coalesce(error,''),1,80) FROM model_calls"
  local got; got=$(sqlite3 "$D/data/zmora.db" "SELECT (SELECT group_concat(state) FROM tasks)||' '||(SELECT provider FROM model_calls ORDER BY rowid DESC LIMIT 1)||' '||(SELECT count(*) FROM events WHERE type='login.rested')")
  local want; want=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["providers"][1]["id"])' "$D/config.json")
  if [ "$got" = "done $want 1" ]; then echo "PASS $1 limited -> $2 answered"; else echo "FAIL $1 -> $2: $got"; tail -5 "$D/log"; RC=1; fi
  kill $DP $HP 2>/dev/null || true; wait 2>/dev/null || true; rm -rf "$D"
}
one "$1" "$2"; one "$2" "$1"
exit $RC
