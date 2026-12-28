#!/bin/sh
# The check for a change Zmora makes to itself. It runs inside a task's sandbox: no network,
# and the Go toolchain and its module cache are only readable (`up --show`).
# Usage: accept/self.sh [TEST-PATTERN]   also runs the tests of that name, of which there has to be one
set -eu
cd "$(dirname "$0")/.."
go=${ZMORA_GO:-$(command -v go || ls /home/*/.local/go-dist/go/bin/go /usr/local/go/bin/go 2>/dev/null | head -n 1)}
[ -x "$go" ] || { echo "no Go here; start Zmora with --show and the folder of the toolchain"; exit 1; }
export PATH="$(dirname "$go"):$PATH" GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-mod=readonly GOCACHE="$HOME/.cache/go-build"
export GOMODCACHE="${GOMODCACHE:-$HOME/go/pkg/mod}"
bad=$(gofmt -l cmd internal)
[ -z "$bad" ] || { echo "not formatted: $bad"; exit 1; }
go vet ./...
go test ./internal/core ./internal/daemon ./internal/model ./internal/memory ./internal/store
if [ $# -gt 0 ]; then # a pattern that finds no test is a failure, not a pass
	out=$(go test ./cmd/... ./internal/daemon -count=1 -v -run "$1" 2>&1) || { echo "$out" | tail -n 80; exit 1; }
	echo "$out" | grep -E '^--- PASS' || { echo "no test is named like $1"; exit 1; }
fi
echo "all passed"
