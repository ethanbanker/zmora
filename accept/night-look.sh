#!/usr/bin/env bash
# The look test of the night, with its pictures: starts the preview server on a free port,
# runs accept/night.py against it, and stops it. Usage: accept/night-look.sh FOLDER-FOR-PICTURES
set -euo pipefail
cd "$(dirname "$0")/.."
shots=$(realpath -m "${1:?a folder for the pictures}")
mkdir -p "$shots"
port=$(python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
bin=$(mktemp -d)
pid=
trap '[ -n "$pid" ] && kill $pid 2>/dev/null; rm -rf "$bin"' EXIT
go build -o "$bin/uidev" ./cmd/uidev
"$bin/uidev" -addr 127.0.0.1:$port >"$bin/log" 2>&1 & pid=$!
for _ in $(seq 50); do curl -s -o /dev/null http://127.0.0.1:$port/ && break; sleep 0.2; done
UIDEV=http://127.0.0.1:$port "${ZMORA_PW_PYTHON:-$HOME/.cache/zmora-pw/bin/python}" accept/night.py "$shots"
