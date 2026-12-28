#!/usr/bin/env bash
# Writes THIRD_PARTY_NOTICES: the licence of every Go module linked into the
# program, of the Go standard library, and of the fonts it carries.
# Usage: scripts/notices.sh [FILE]     (default THIRD_PARTY_NOTICES)
set -euo pipefail
cd "$(dirname "$0")/.."
out=${1:-THIRD_PARTY_NOTICES}
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT

# What is linked can differ by machine, so both release builds are asked.
modules() {
  for arch in amd64 arm64; do
    GOOS=linux GOARCH=$arch CGO_ENABLED=0 go list -deps \
      -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{if .Replace}}{{.Replace.Dir}}{{else}}{{.Dir}}{{end}}{{end}}{{end}}' ./cmd/zmora
  done | sort -u
}

section() { # title, file
  printf '%s\n%s\n%s\n\n' "================================================================================" "$1" "--------------------------------------------------------------------------------"
  cat "$2"
  printf '\n'
}

{
  printf 'Third-party notices\n\n'
  printf 'The program is built from the parts below. Each comes with its own licence,\n'
  printf 'which is given here in full. This file is made by scripts/notices.sh.\n\n'
  root=$(go env GOROOT)
  for f in LICENSE PATENTS; do
    [ -f "$root/$f" ] && section "Go standard library $(go env GOVERSION): $f" "$root/$f"
  done
  [ -f "$root/LICENSE" ] || { echo "no licence for the Go standard library in $root" >&2; exit 1; }
  modules | while read -r path version dir; do
    if [ -z "$dir" ] || [ ! -d "$dir" ]; then
      echo "$path $version is not in the module cache; run: go mod download" >&2
      exit 1
    fi
    found=
    for f in "$dir"/*; do
      case "$(basename "$f" | tr '[:upper:]' '[:lower:]')" in
        licen[cs]e* | copying* | notice* | patents*)
          [ -f "$f" ] || continue
          section "Module: $path $version: $(basename "$f")" "$f"
          found=1 ;;
      esac
    done
    if [ -z "$found" ]; then
      echo "$path $version has no licence file in $dir" >&2
      exit 1
    fi
  done
  section "Fonts: Atkinson Hyperlegible Next, Atkinson Hyperlegible Mono and Grenze Gotisch (SIL Open Font License)" internal/daemon/web/ui/OFL.txt
} > "$tmp"
chmod 644 "$tmp"
mv "$tmp" "$out"
trap - EXIT
echo "wrote $out"
