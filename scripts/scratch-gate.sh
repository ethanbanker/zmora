#!/usr/bin/env bash
# Prove a backup restores, or a new version replays a real log, without
# touching the live instance. Everything happens in a throwaway folder
# that is deleted at the end; the source is only read.
#
#   scripts/scratch-gate.sh restore BACKUP.tgz [ZMORA]
#       Restore the backup into scratch and read the whole record back
#       (zmora rebuild: refold the log, compare the views). This is the
#       restore proof to run before you need it, and after making a
#       backup you mean to rely on.
#   scripts/scratch-gate.sh replay SOURCE [ZMORA]
#       SOURCE is a backup file or a data folder. The same restore and
#       rebuild, with the ZMORA binary given — run it with the new
#       version's binary against a copy of the real log before updating,
#       so a replay that would crash-loop the update fails here instead.
#       It deliberately does not start the daemon on the copied log:
#       schedules, notices and unfinished tasks in it would really run.
#       Booting is the update's own job, with its automatic rollback.
#
# ZMORA defaults to ./bin/zmora, then zmora on PATH. A backup whose
# settings start programs needs --trust as the last argument, exactly
# like zmora restore, and only if you made the backup yourself.
set -euo pipefail
die() { echo "scratch-gate: $*" >&2; exit 2; }
[ $# -ge 2 ] || die "usage: scratch-gate.sh restore|replay SOURCE [ZMORA] [--trust]"
mode=$1; src=$2; shift 2
bin=""; trust=""
for a in "$@"; do
  case "$a" in
    --trust) trust=--trust ;;
    *) [ -z "$bin" ] || die "one binary at most"; bin=$a ;;
  esac
done
case "$mode" in restore|replay) ;; *) die "mode is restore or replay" ;; esac
[ -e "$src" ] || die "no such file or folder: $src"
if [ -z "$bin" ]; then
  if [ -x ./bin/zmora ]; then bin=./bin/zmora; else bin=$(command -v zmora || true); fi
fi
[ -n "$bin" ] && [ -x "$bin" ] || die "no zmora binary: build one (make build) or pass its path"
bin=$(cd "$(dirname "$bin")" && pwd)/$(basename "$bin")
src=$(cd "$(dirname "$src")" && pwd)/$(basename "$src")

scratch=$(mktemp -d "${TMPDIR:-/tmp}/zmora-scratch-gate.XXXXXX")
trap 'rm -rf "$scratch"' EXIT
echo "scratch-gate: $mode of $src with $("$bin" version 2>/dev/null | head -1)"
echo "scratch-gate: scratch folder $scratch (deleted at the end; the source is only read)"

if [ -d "$src" ]; then
  [ "$mode" = replay ] || die "restore takes a backup file; a data folder is replay"
  [ -f "$src/zmora.db" ] || die "$src holds no zmora.db, so it is not a data folder"
  mkdir -p "$scratch/data"
  # The log and settings only: what a version change replays. Keys are
  # copied because settings name them; nothing here can send or spend,
  # because the daemon is never started on this copy.
  for f in zmora.db config.json keys.json accounts.json; do
    [ -f "$src/$f" ] && cp "$src/$f" "$scratch/data/$f"
  done
else
  "$bin" restore "$src" --data "$scratch/data" $trust
fi
"$bin" rebuild --data "$scratch/data"
echo "scratch-gate: PASS — the record refolds cleanly under this binary; nothing live was touched"
if [ "$mode" = replay ]; then
  echo "scratch-gate: note — this proves replay and restore, not booting; the update itself rolls back if the new version does not start"
fi
