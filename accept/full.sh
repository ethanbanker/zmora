#!/bin/bash
# Every test, on a copy of what is committed, so that work going on meanwhile does not
# change what is tested. It takes about 25 minutes; go's own limit is 10, hence the longer
# one. The last line names the commit
# and says "all passed" or "NOT passed"; accept/upgrade.sh reads it.
# Usage: accept/full.sh [FILE FOR THE OUTPUT]
cd "$(dirname "$0")/.." || exit 1
out=$(realpath -m "${1:-full-tests.txt}")
copy=$(mktemp -d) || exit 1
trap 'git worktree remove --force "$copy/zmora"; rm -rf "$copy"' EXIT
git worktree add -q --detach "$copy/zmora" HEAD || exit 1
at=$(git rev-parse HEAD)
(cd "$copy/zmora" && go vet ./... && go test ./... -count=1 -timeout 60m) >"$out" 2>&1
code=$?
if [ $code -eq 0 ]; then echo "$at: all passed" | tee -a "$out"; exit 0; fi
grep -E '^\s*--- FAIL|^panic|^FAIL' "$out"
echo "$at: NOT passed" | tee -a "$out"
exit 1
