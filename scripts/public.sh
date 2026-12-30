#!/usr/bin/env bash
# Writes a public copy of what is committed into DIR, without the owner's own papers.
# It refuses, and leaves nothing behind, when the copy has no licence, still has
# the placeholder of SECURITY.md, holds a private address, a /home/ or /mnt/ path
# of a real person or a word listed in the --words file, or when its Go tests do
# not build. Every finding is listed.
# Usage: scripts/public.sh [--words FILE] DIR      FILE has one word or name a line
set -euo pipefail
die() { echo "public.sh: $*" >&2; exit 2; }
words=
while [ $# -gt 0 ]; do
  case $1 in
    --words) [ $# -ge 2 ] || die "--words needs a file"; words=$2; shift 2 ;;
    --words=*) words=${1#*=}; shift ;;
    -*) die "unknown option $1" ;;
    *) break ;;
  esac
done
[ $# = 1 ] || die "usage: scripts/public.sh [--words FILE] DIR"
dir=$(realpath -m "$1")
if [ -n "$words" ]; then
  [ -r "$words" ] || die "cannot read $words"
  words=$(realpath "$words")
fi
cd "$(dirname "$0")/.."
root=$(pwd)
case "$dir/" in "$root"/*) die "DIR has to be outside the repository" ;; esac
if [ -e "$dir" ] && [ -n "$(ls -A "$dir")" ]; then die "$dir is not empty"; fi

# Papers that only make sense to the owner of this copy.
private=(REPORT.md DECISIONS.md QUESTIONS.md docs/SPEC.md docs/ADDENDUM.md docs/ACCEPTANCE.md
  docs/SHADOW-PLAN.md docs/LIVE-TEST.md docs/N8N-AUDIT.md docs/SKILLS-MEMORY.md docs/ROADMAP.md docs/MOVING.md accept/compare.py accept/briefs.py accept/clock.sh accept/trial.py accept/upgrade.sh)
# Made-up places the code and the guide use as examples.
homes='you|user|worker|example|zmora|someone'   # zmora: the service user the installer makes
mounts='backup|big|data|example|knowledgebase|zmora'   # zmora: the installer's own default mount

mkdir -p "$(dirname "$dir")"
tmp=$(mktemp -d "$(dirname "$dir")/.public-XXXXXX")
found=$(mktemp)
list=$(mktemp)
trap 'rm -rf "$tmp" "$found" "$list"' EXIT
ex=()
for p in "${private[@]}"; do ex+=(":(exclude)$p"); done
git archive --format=tar HEAD -- . "${ex[@]}" | tar -x -C "$tmp"

report() { printf '%s\n' "$*" >> "$found"; }
# matches LABEL REGEX ALLOWED [FILES TO SKIP]: each match that is not allowed.
matches() {
  local skip=${4:-^$}
  { grep -rnoIE "$2" "$tmp" || true; } | sed "s|^$tmp/||" | { grep -vE "$skip" || true; } |
    while IFS= read -r m; do
      local v=${m#*:*:}
      [[ ${v,,} =~ ^($3)$ ]] || report "$1: $m"
    done
}

licence=
for f in "$tmp"/*; do
  case "$(basename "$f" | tr '[:upper:]' '[:lower:]')" in licen[cs]e* | copying*) licence=1 ;; esac
done
[ -n "$licence" ] || report "no LICENSE file"
matches "placeholder still there" "REPLACE""-ME" "^$"
matches "private address" '\b(10(\.[0-9]{1,3}){3}|172\.(1[6-9]|2[0-9]|3[01])(\.[0-9]{1,3}){2}|192\.168(\.[0-9]{1,3}){2}|100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])(\.[0-9]{1,3}){2})\b' \
  '10\.0\.0\.[0-9]{1,3}|100\.64\.0\.[0-9]{1,3}|172\.16\.0\.0|172\.17\.0\.1|192\.168\.0\.0|192\.168\.1\.1'
matches "path of a person" '/(home|mnt)/[A-Za-z0-9._-]+' "/home/($homes)|/mnt/($mounts)"
# Upstream licences name their authors, and module versions look like addresses.
matches "mail address" '[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+' \
  '[^@]+@(([A-Za-z0-9-]+\.)*(example\.(com|org|net)|example|test|invalid)|v?[0-9][0-9.]*)' '^(THIRD_PARTY_NOTICES|go\.sum):'
if [ -n "${HOME:-}" ] && [ "$HOME" != / ]; then
  { grep -rnoIF "$HOME" "$tmp" || true; } | sed "s|^$tmp/||" | while IFS= read -r m; do report "home folder of whoever runs this: $m"; done
fi
if [ -n "$words" ]; then
  { grep -vE '^[[:space:]]*(#|$)' "$words" || true; } | sed 's/^[[:space:]]*//; s/[[:space:]]*$//' > "$list"
  if [ -s "$list" ]; then
    { grep -rnoiwIF -f "$list" "$tmp" || true; } | sed "s|^$tmp/||" | while IFS= read -r m; do report "listed word: $m"; done
    (cd "$tmp" && find . -type f | sed 's|^\./||' | { grep -iwF -f "$list" || true; }) | while IFS= read -r f; do report "listed word in a file name: $f"; done
  fi
fi
if [ -f "$tmp/go.mod" ]; then
  if ! out=$(cd "$tmp" && go vet ./... 2>&1); then
    report "the Go code or its tests do not build without the papers left out:"
    report "$out"
  fi
fi

if [ -s "$found" ]; then
  cat "$found"
  echo "public.sh: refused; nothing was written to $dir" >&2
  exit 1
fi
[ -d "$dir" ] && rmdir "$dir"
mv "$tmp" "$dir"
echo "wrote $dir"
