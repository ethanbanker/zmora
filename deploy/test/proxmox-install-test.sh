#!/usr/bin/env bash
# Mock-Proxmox test for deploy/proxmox-install.sh: fake pct/pveam/pvesm/pvesh/
# vzdump on PATH record every call; the signed installer download is the real
# latest release, so signature verification runs for real. Needs network for
# that download; without it, only the dry-run and refusal checks run.
set -euo pipefail
cd "$(dirname "$0")/../.."
SCRIPT=$PWD/deploy/proxmox-install.sh
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
BIN=$TMP/bin STATE=$TMP/state LOG=$TMP/calls.log
mkdir -p "$BIN" "$STATE" "$TMP/cron" "$TMP/srv"
: > "$LOG"
export MOCK_STATE=$STATE MOCK_LOG=$LOG

cat > "$BIN/pct" <<'EOF'
#!/usr/bin/env bash
echo "pct $*" >> "$MOCK_LOG"
case "$1" in
  status) [ -f "$MOCK_STATE/ct-$2" ] && echo "status: running" || exit 1 ;;
  create) touch "$MOCK_STATE/ct-$2" ;;
  config) echo "mp0: /srv/zmora,mp=/mnt/zmora,backup=0" ;;
  push) [ -s "$3" ] || { echo "push: $3 missing" >&2; exit 1; } ;;
  exec)
    shift 2; [ "$1" = -- ] && shift
    case "$*" in
      "hostname -I") echo "203.0.113.99 " ;;
      *"zmora-install.sh"*)
        [ -f "$MOCK_STATE/fail-install" ] && { echo "inner installer failed" >&2; exit 1; }
        echo "Zmora is running. Open http://203.0.113.99:7790/start/#code=TEST-CODE" ;;
      *) echo "mock pct exec: $*" ;;
    esac ;;
  stop) ;;
  destroy) rm -f "$MOCK_STATE/ct-$2" ;;
esac
EOF
cat > "$BIN/pveam" <<'EOF'
#!/usr/bin/env bash
echo "pveam $*" >> "$MOCK_LOG"
case "$1" in
  update) ;;
  available) echo "system debian-12-standard_12.7-1_amd64.tar.zst"
             echo "system debian-13-standard_13.1-2_amd64.tar.zst" ;;
  list) echo "local:vztmpl/debian-13-standard_13.1-2_amd64.tar.zst" ;;
  download) ;;
esac
EOF
cat > "$BIN/pvesm" <<'EOF'
#!/usr/bin/env bash
echo "pvesm $*" >> "$MOCK_LOG"
echo "Name Type Status Total Used Available %"
echo "local-lvm lvmthin active 100 10 90 10%"
EOF
cat > "$BIN/pvesh" <<'EOF'
#!/usr/bin/env bash
echo "pvesh $*" >> "$MOCK_LOG"
[ "$*" = "get /cluster/nextid" ] && echo 115
EOF
cat > "$BIN/vzdump" <<'EOF'
#!/usr/bin/env bash
echo "vzdump $*" >> "$MOCK_LOG"
EOF
cat > "$BIN/id" <<'EOF'
#!/usr/bin/env bash
[ "$1" = -u ] && echo 0 || /usr/bin/id "$@"
EOF
chmod +x "$BIN"/*
export PATH="$BIN:$PATH"
export ZMORA_HOST_STORE="$TMP/srv/zmora" ZMORA_CRON_DIR="$TMP/cron"

fail() { echo "FAIL: $*" >&2; echo "--- calls:" >&2; cat "$LOG" >&2; exit 1; }
has() { grep -qF -- "$1" "$LOG" || fail "expected call: $1"; }
out_has() { grep -qF -- "$1" "$TMP/out" || fail "expected output: $1"; }

# 1. Dry run changes nothing and shows the whole plan.
"$SCRIPT" --dry-run --yes > "$TMP/out" 2>&1 || fail "dry run exited $?"
out_has "[dry-run] pct create"
[ ! -s "$LOG" ] || fail "dry run called host tools"
echo "ok dry-run"

# 2. Manage commands.
touch "$STATE/ct-114"
"$SCRIPT" update 114 > "$TMP/out" 2>&1 || fail "update"
has "pct exec 114 -- /usr/local/bin/zmora-ctl update --yes"
"$SCRIPT" rollback 114 > "$TMP/out" 2>&1 || fail "rollback"
has "pct exec 114 -- /usr/local/bin/zmora-ctl rollback"
"$SCRIPT" backup 114 > "$TMP/out" 2>&1 || fail "backup"
has "vzdump 114 --storage local"
echo "ok update/rollback/backup"

# 3. Refuses an id that already exists.
if ZMORA_CTID=114 "$SCRIPT" --yes > "$TMP/out" 2>&1; then fail "create over existing 114 succeeded"; fi
out_has "already exists"
echo "ok refuses existing id"

# 4. Full create against the mock host + real signed download.
if curl -fsSI https://github.com/ethanbanker/zmora/releases/latest/download/SHA256SUMS >/dev/null 2>&1; then
  : > "$LOG"
  "$SCRIPT" --yes > "$TMP/out" 2>&1 || { cat "$TMP/out" >&2; fail "create"; }
  has "pct create 115 local:vztmpl/debian-13-standard_13.1-2_amd64.tar.zst"
  has "--unprivileged 1 --features nesting=1 --onboot 1 --start 1"
  has "--mp0 $TMP/srv/zmora,mp=/mnt/zmora,backup=0"
  has "pct push 115"
  has "pct exec 115 -- env ZMORA_STORE=/mnt/zmora ZMORA_CHANNEL=stable bash /root/zmora-install.sh"
  out_has "signature and checksum check out"
  out_has "TEST-CODE"
  [ -f "$TMP/cron/zmora-backup-115" ] || fail "backup cron not written"
  grep -q "vzdump 115" "$TMP/cron/zmora-backup-115" || fail "backup cron content"
  echo "ok create (mock host, real signed installer)"

  # 5. Inner-install failure destroys the half-made container, keeps storage.
  touch "$STATE/fail-install"; : > "$LOG"
  if ZMORA_CTID=116 "$SCRIPT" --yes > "$TMP/out" 2>&1; then fail "failing install succeeded"; fi
  has "pct destroy 116 --purge"
  [ -d "$TMP/srv/zmora" ] || fail "host storage was deleted on failure"
  rm -f "$STATE/fail-install"
  echo "ok failure cleanup"
else
  echo "skip create: no network for the signed download"
fi

# 6. Uninstall destroys the container, keeps host storage by default.
: > "$LOG"
"$SCRIPT" uninstall 114 --yes > "$TMP/out" 2>&1 || fail "uninstall"
has "pct destroy 114 --purge"
out_has "host storage kept at /srv/zmora"
echo "ok uninstall"

echo "proxmox-install-test: all passed"
