#!/usr/bin/env bash
# Phase 5: the record stays small, backups come back, the service comes back after a
# crash, own copies of the files, side questions, rules in the browser. First with a
# scripted model, then the real service manager, then local models (nothing billed).
# KEEP=1 keeps the data. SCRIPTED_ONLY=1 and LIVE_ONLY=1 run one half.
set -euo pipefail
cd "$(dirname "$0")/.."
H=${ZMORA_BIN:-$PWD/bin/zmora}
D=$(mktemp -d "${TMPDIR:-/tmp}/p5.XXXX")
export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}
U=zmora-accept5.service UF=$XDG_RUNTIME_DIR/systemd/user/$U
clean() { systemctl --user stop $U 2>/dev/null || true; rm -f "$UF"; systemctl --user daemon-reload 2>/dev/null || true
  [ -n "${KEEP:-}" ] && echo "kept $D" || rm -rf "$D"; }
trap clean EXIT
fail() { echo "FAIL $1"; FAILED=1; }
# A name that matches no test must not look like a pass.
tests() { local want got; want=$(tr '|' '\n' <<<"$2" | wc -l)
  if go test -count=1 -timeout 20m -v ./cmd/zmora ./internal/... -run "^($2)\$" >"$D/out" 2>&1; then
    got=$(grep -c '^--- PASS' "$D/out" || true)
    [ "$got" = "$want" ] && echo "PASS $1" || fail "$1: $got of $want tests ran"
  else fail "$1"; grep -E '^ *(--- FAIL|[a-z_]+\.go)' "$D/out" | head -20; fi; }

if [ -z "${LIVE_ONLY:-}" ]; then
  echo "== with a scripted model"
  tests "old tasks move to the archive; no answer changes; a kill or a full disk loses nothing" 'TestTidyChangesNoAnswer|TestTidySurvivesEveryKill|TestTidyWithoutRoomRemovesNothing'
  tests "a backup brings everything back and repeats no command; old ones go" 'TestBackupAndRestore|TestOldBackupsGo|TestUpLeavesNoHandBehind|TestServiceFile'
  tests "own copies: only what passed arrives; edits of two helpers are merged" 'TestAnOwnCopyArrivesOnlyWhenItPassed|TestTwoHelpersOnOneFile|TestEditsInDifferentPlacesAreMerged|TestAMergeThatFailsTheCheckIsNotKept|TestARewriteFromMemoryKeepsWhatWasMergedIn|TestAnOldLineDoesNotSettleAClash|TestMerge3'
  tests "of several attempts one is kept, killed at any point" 'TestOfSeveralAttemptsOneIsKept|TestTheOthersEndWithTheRace|TestAttemptsNeedACheck|TestARaceSurvivesEveryKill'
  tests "finished tasks become facts, repeated trouble a finding, killed at any point" 'TestFinishedTasksBecomeFacts|TestRepeatedTroubleBecomesAFinding|TestAFindingIsAnsweredInTheBrowser|TestUpkeepSurvivesAKillAnywhere|TestFactsThatSayTheSameAreJoined|TestFoundByMeaning'
  tests "the full text of a long result can be read; a loop over it is stopped" 'TestAFirstLongOutputCanBeReadLater|TestAStuckModelIsStopped'
  tests "side questions hold nothing up, killed at any point" 'TestSideQuestions|TestAUselessSummaryIsGivenUp|TestSideQuestionsSurviveAKillAnywhere'
  tests "every role, limit and rule is set in the browser" 'TestRolesAreSetInTheBrowser|TestRulesInTheBrowser|TestMemoryIsReadLocallyIfThatIsGoodEnough'
  tests "a model reads for memory only after three good rounds in a row" 'TestMemoryTakesThreeGoodRoundsInARow|TestAPlanNotedAsAFactIsUntrue|TestASilentReaderIsNotFit|TestEachFactStandsOnItsRecord'
fi
[ -z "${SCRIPTED_ONLY:-}" ] || { [ -z "${FAILED:-}" ] && echo "ALL PASS (scripted half)" && exit 0; exit 1; }

echo "== the service, under the real service manager and a name of its own"
mkdir -p "$D/bin" "$(dirname "$UF")"; printf '#!/bin/sh\nexit 0\n' > "$D/bin/systemctl"; chmod +x "$D/bin/systemctl"
PATH=$D/bin:$PATH XDG_CONFIG_HOME=$D/conf "$H" service install --data "$D/data" --work "$D/work" --web 127.0.0.1:7794 --hand 127.0.0.1:7795 >/dev/null
cp "$D/conf/systemd/user/zmora.service" "$UF"; systemctl --user daemon-reload; systemctl --user start $U
main() { systemctl --user show $U -p MainPID --value; }
up() { for _ in $(seq 60); do curl -s -o /dev/null --max-time 2 http://127.0.0.1:7794/ && "$H" events --data "$D/data" >/dev/null 2>&1 && return; sleep 0.5; done; return 1; }
hand() { pgrep -f -- " hand --dir $D/data/hand" || true; }
if up; then
  P=$(main) K=$(hand); kill -9 "$P"; T=$(date +%s%N); sleep 0.5
  if up && [ "$(main)" != "$P" ] && [ -n "$K" ] && [ "$(hand)" = "$K" ]; then echo "PASS killed with -9: back after $(( ($(date +%s%N)-T)/1000000 )) ms, the hand was left alone"; else fail "after kill -9: main $P -> $(main), hand $K -> $(hand)"; fi
  K=$(hand); systemctl --user stop $U
  [ -n "$K" ] && [ -z "$(hand)" ] && [ "$(main)" = 0 ] && echo "PASS stopped: no process left" || fail "after stop: main $(main), hand $(hand)"
else fail "the service did not come up: $(journalctl --user -u $U -n 5 --no-pager -o cat)"; fi

echo "== size of the record"
bash accept/load.sh | sed 's/^/   /' || fail "load"

echo "== four local workers on one file, shared and with own copies"
bash accept/copies.sh "${ROUNDS:-4}" || FAILED=1
[ -z "${FAILED:-}" ] && echo "ALL PASS" || exit 1
