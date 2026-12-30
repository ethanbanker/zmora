#!/usr/bin/env bash
# Phase 3: A2, B8, C6, C7, E1-E3, F2, F4.
# First with stand-in providers, then against the real ones of this install:
# the daemon is killed while a real model is answering. Uses a little of the
# plan's limit. With IDLE=1 it also takes 26 minutes to see that health checks
# let a sleeping server stay asleep (C7); nothing else may use it meanwhile.
set -euo pipefail
cd "$(dirname "$0")/.."
port() { python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; } # a fixed one may be taken
HAND_PORT=$(port)
H=${ZMORA_BIN:-$PWD/bin/zmora}
D=$(mktemp -d "${TMPDIR:-/tmp}/p3.XXXX")
export ZMORA_DATA=$D/data
trap 'kill ${DP:-} ${HP:-} 2>/dev/null || true; [ -n "${KEEP:-}" ] && echo "kept $D" || rm -rf "$D"' EXIT
fail() { echo "FAIL $1"; FAILED=1; }
tests() { # what it shows, test names
  if go test -count=1 ./cmd/zmora -run "^($2)\$" >"$D/out" 2>&1; then echo "PASS $1"; else fail "$1"; grep -E '^ *(---|[a-z_]+\.go)' "$D/out" | head -20; fi; }

if [ -z "${LIVE_ONLY:-}" ]; then
  echo "== with stand-in providers"
  tests "A2 a model call cut off is asked again and logged as a duplicate, no orphan" 'TestModelCallCutOffIsLoggedAsDuplicate|TestKilledDaemonLeavesNoModelProcess'
  tests "B8 board and one-off tasks: same gates, same accounting, any crash" 'TestD1CompletionGate|TestE4CostsAddUp|TestDelegationSurvivesEveryKill'
  tests "C6 C7 a lent machine is waited for; asking how it is does not wake it" TestALentMachineIsWaitedFor
  tests "E1 a fallback is made as configured and always said" 'TestFallbackIsNeverSilent|TestPoolFailsOverWithinOneOwnerOnly'
  tests "E2 a sign-in about to end is announced once" TestExpiringSignInIsAnnouncedOnce
  tests "E3 the daily budget holds, also for calls at the same time" TestDailyBudgetHolds
  tests "F2 a heartbeat with nothing to say is silent" TestHeartbeatSpeaksOnlyWhenNeeded
  tests "F4 a schedule runs once, on time, over a restart; pause works" TestScheduleStartsOnTimeAcrossRestarts
  tests "setup in the browser from nothing; people kept apart" 'TestAStrangerSetsItUpInTheBrowser|TestPeopleAreKeptApart'
fi

echo "== A2 with a real model"
python3 -I accept/config.py "$D/config.json" --notify "$D/notify"
printf '#!/bin/sh\ncat >> "%s/notes"; echo >> "%s/notes"\n' "$D" "$D" > "$D/notify"; chmod +x "$D/notify"
"$H" hand --dir "$D/hand" --work "$D/work" --addr 127.0.0.1:$HAND_PORT >/dev/null & HP=$!
sleep 1
daemon() { "$H" daemon --hand http://127.0.0.1:$HAND_PORT --hand-token-file "$D/hand/token" --config "$D/config.json" >>"$D/log" 2>&1 & DP=$!
  for _ in $(seq 60); do "$H" providers >/dev/null 2>&1 && return; sleep 0.5; done; fail "the daemon does not start"; exit 1; }
q() { sqlite3 -cmd '.timeout 3000' "$D/data/zmora.db" "$1"; }
daemon
cat > "$D/a2.json" <<'EOF'
{"goal": "Write a short story to story.txt", "brief": "Write a story of about 600 words about a lighthouse keeper to story.txt.",
 "tier": "orchestrator", "lifetime": "board", "scope": ["story.txt"], "output": "story.txt", "verification": "$ test $(wc -w < story.txt) -gt 300"}
EOF
ID=$("$H" task create "$D/a2.json" | grep -o 't_[0-9a-f]*' | head -1)
for _ in $(seq 120); do [ "$(q "SELECT count(*) FROM events WHERE type='model.requested' AND task_id='$ID'")" -gt 0 ] && break; sleep 0.25; done
sleep 3
KIDS=$(pgrep -P $DP | tr '\n' ' ' || true)
kill -9 $DP; wait $DP 2>/dev/null || true
echo "   killed the daemon 3 s into the answer; model processes it had: ${KIDS:-none}"
sleep 2
for k in $KIDS; do kill -0 "$k" 2>/dev/null && fail "A2 orphan process $k"; done
daemon
for _ in $(seq 480); do S=$(q "SELECT state FROM tasks WHERE id='$ID'"); [[ $S == done || $S == blocked || $S == failed ]] && break; sleep 0.5; done
q "SELECT '   call '||step||'.'||attempt||' '||provider||' '||state||' duplicate='||duplicate||' out='||coalesce(tokens_out,0) FROM model_calls WHERE task_id='$ID' ORDER BY rowid"
[ "$S" = done ] && [ "$(q "SELECT count(*) FROM model_calls WHERE task_id='$ID' AND duplicate=1")" -ge 1 ] && echo "PASS A2 finished after the kill, duplicate on record" || fail "A2 $S; $(q "SELECT detail FROM tasks WHERE id='$ID'" 2>/dev/null)"

if [ -n "${IDLE:-}" ]; then
  echo "== C7 26 minutes of nothing but health checks"
  kill $DP; wait $DP 2>/dev/null || true; daemon
  state() { "$H" providers | awk '$3=="free" {print $4; exit}'; }
  echo "   start: $(state)"; N=$(q "SELECT count(*) FROM model_calls"); sleep 1560
  E=$(state); echo "   end: $E"
  [ "$N" = "$(q "SELECT count(*) FROM model_calls")" ] && [[ $E == asleep* ]] && echo "PASS C7" || fail "C7 it is $E"
fi
[ -z "${FAILED:-}" ] && echo "ALL PASS" || exit 1
