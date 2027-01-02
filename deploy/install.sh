#!/usr/bin/env bash
# Zmora installer for a fresh Debian or Ubuntu machine or container, run as root:
#
#   bash -c "$(curl -fsSL https://github.com/@REPO@/releases/latest/download/install.sh)"
#
# Running it again is safe: it updates to its own version (with a backup first and a
# way back), repairs what is missing, and prints the address again. Later updates:
# zmora-ctl update (it checks the release's signature first).
# Options, as environment variables (none are needed; what was given once is kept):
#   ZMORA_PORT=7790        the web page's port
#   ZMORA_STORE=/mnt/zmora where notes and backups go; a host bind mount, so they outlive the container
#   ZMORA_SITE=https://... a name with HTTPS that already reaches this machine (for passkeys)
#   ZMORA_CLAUDE=no        do not install Claude Code (it is used to sign in to a Claude subscription)
#   ZMORA_BROWSER=no       do not install Chromium (tasks then have no browser operator)
#   ZMORA_CHANNEL=dev      follow test releases too (default stable)
#   ZMORA_AUTO_UPDATE=yes  update by itself once a day (default no; zmora-ctl auto on|off)
set -Eeuo pipefail
umask 022
export DEBIAN_FRONTEND=noninteractive LC_ALL=C.UTF-8 PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

ZVERSION="@VERSION@"
# shellcheck disable=SC2034  # read as ${!SHA256_var}
SHA256_amd64="@SHA256_AMD64@"
# shellcheck disable=SC2034
SHA256_arm64="@SHA256_ARM64@"
SVC_USER=zmora
HOME_DIR=/home/$SVC_USER
DATA=$HOME_DIR/.zmora
LIB=/usr/local/lib/zmora
BIN=/usr/local/bin/zmora
LOG=/var/log/zmora-install.log
# What was chosen at the first install stays, so an update brings no surprises.
OPTS=$LIB/install.env
saved() { if [ -f "$OPTS" ]; then sed -n "s/^$1=//p" "$OPTS" | tail -1; fi; }
REPO="${ZMORA_REPO:-$(saved repo)}"; REPO="${REPO:-@REPO@}"
GH_WEB="${ZMORA_GITHUB:-$(saved web)}"; GH_WEB="${GH_WEB:-https://github.com}"
GH_API="${ZMORA_GITHUB_API:-$(saved api)}"; GH_API="${GH_API:-https://api.github.com}"
PORT="${ZMORA_PORT:-$(saved port)}"
if [ -z "$PORT" ] && [ -f "$HOME_DIR/.config/systemd/user/zmora.service" ]; then
  PORT="$(grep -oE -- '--web [^ ]+' "$HOME_DIR/.config/systemd/user/zmora.service" | grep -oE '[0-9]+$' || true)"
fi
PORT="${PORT:-7790}"
STORE="${ZMORA_STORE:-$(saved store)}"; STORE="${STORE:-/mnt/zmora}"
SITE="${ZMORA_SITE:-$(saved site)}"
CLAUDE_WANT="${ZMORA_CLAUDE:-$(saved claude)}"; CLAUDE_WANT="${CLAUDE_WANT:-yes}"
BROWSER_WANT="${ZMORA_BROWSER:-$(saved browser)}"; BROWSER_WANT="${BROWSER_WANT:-yes}"
CHANNEL="${ZMORA_CHANNEL:-$(saved channel)}"; CHANNEL="${CHANNEL:-stable}"
AUTO="${ZMORA_AUTO_UPDATE:-$(saved auto)}"; AUTO="${AUTO:-no}"
FROM="${ZMORA_FROM:-}"   # a folder zmora-ctl has already checked; then nothing is downloaded

# ---- output -----------------------------------------------------------------------
if [ -t 1 ]; then B=$'\e[1m'; G=$'\e[32m'; Y=$'\e[33m'; R=$'\e[31m'; N=$'\e[0m'; else B='' G='' Y='' R='' N=''; fi
STEP=""
step() { STEP="$*"; printf '%s==>%s %s\n' "$B" "$N" "$*"; { echo "== $(date -Is) $*" >>"$LOG"; } 2>/dev/null || true; }
ok()   { printf '    %sok%s %s\n' "$G" "$N" "$*"; }
warn() { printf '    %s!!%s %s\n' "$Y" "$N" "$*"; WARNINGS+=("$*"); }
FAILMSG=""
die()  { FAILMSG="$*"; return 1; }   # goes through on_error, which puts back what this run changed
WARNINGS=()
as_zmora() { runuser -u "$SVC_USER" -- env HOME="$HOME_DIR" XDG_RUNTIME_DIR="/run/user/$(id -u $SVC_USER)" "$@"; }
user_ctl() { as_zmora systemctl --user "$@"; }
# A backup is named by the second, so two in one second meet: the second waits a moment.
backup_with() {
  local out
  for _ in 1 2 3; do
    out="$(as_zmora "$1" backup 2>&1)" && { echo "$out" | tail -1; return 0; }
    echo "$out" >>"$LOG"
    grep -q "exists already" <<<"$out" || return 1
    sleep 1
  done
  return 1
}

# On any failure: say which step, put back what this run changed, leave the rest alone.
ROLLBACK=()
on_error() {
  local code=$?
  trap - ERR
  if [ -n "$FAILMSG" ]; then printf '\n%sZmora was not installed: %s%s\n' "$R" "$FAILMSG" "$N" >&2
  else printf '\n%sThe step "%s" failed (exit %s).%s\n' "$R" "$STEP" "$code" "$N" >&2; fi
  if [ ${#ROLLBACK[@]} -gt 0 ]; then
    echo "Putting back what this run changed..." >&2
    for ((i=${#ROLLBACK[@]}-1; i>=0; i--)); do eval "${ROLLBACK[$i]}" >>"$LOG" 2>&1 || true; done
  fi
  echo "Details: $LOG. Nothing of your data was deleted. Running the same command again is safe." >&2
  exit "$code"
}
trap on_error ERR

# ---- 1. checks --------------------------------------------------------------------
step "Checking this machine"
[ "$(id -u)" = 0 ] || die "run it as root (in a Proxmox container, the console logs you in as root)."
# One install or update at a time; zmora-ctl holds the lock already when it runs this.
if [ -z "${ZMORA_LOCKED:-}" ]; then
  install -d -m 755 "$LIB"
  exec 9>"$LIB/.lock"
  flock -n 9 || die "another install or update is running; wait for it, then run this again."
fi
case "$CHANNEL" in stable|dev) ;; *) die "ZMORA_CHANNEL must be stable or dev.";; esac
case "$AUTO" in yes|no) ;; *) die "ZMORA_AUTO_UPDATE must be yes or no.";; esac
case "$CLAUDE_WANT" in yes|no) ;; *) die "ZMORA_CLAUDE must be yes or no.";; esac
case "$BROWSER_WANT" in yes|no) ;; *) die "ZMORA_BROWSER must be yes or no.";; esac
[ -d /run/systemd/system ] || die "this machine does not run systemd, which keeps Zmora running."
. /etc/os-release 2>/dev/null || true
case "${ID:-}${ID_LIKE:-}" in *debian*|*ubuntu*) ;; *) die "this installer is for Debian or Ubuntu; this is ${PRETTY_NAME:-unknown}.";; esac
case "$(uname -m)" in x86_64) ARCH=amd64;; aarch64|arm64) ARCH=arm64;; *) die "Zmora is built for x86_64 and arm64; this is $(uname -m).";; esac
SHA256_var="SHA256_$ARCH"; SHA256="${!SHA256_var}"
[ "$(df -Pm / | awk 'NR==2{print $4}')" -ge 1024 ] || die "less than 1 GB is free on /."
[[ "$PORT" =~ ^[0-9]+$ ]] && [ "$PORT" -ge 1024 ] && [ "$PORT" -le 65535 ] || die "ZMORA_PORT must be a number from 1024 to 65535."
ok "${PRETTY_NAME:-Linux}, $ARCH, $(nproc) cores, $(free -m | awk '/Mem:/{print $2}') MB memory"

# ---- 2. what it needs ------------------------------------------------------------
step "Installing what Zmora needs"
# poppler/tesseract read PDFs and pictures' words; espeak-ng is the
# always-there local voice for speak (a piper voice sounds better).
NEED=(ca-certificates curl openssl git python3 poppler-utils tesseract-ocr espeak-ng dbus-user-session libpam-systemd iproute2)
# The browser operator: headless Chromium tasks drive, sign-ins persisting per person.
# Debian ships a real package; Ubuntu's is a snap wrapper, so there Chrome must already exist.
if [ "$BROWSER_WANT" = yes ] && [ "${ID:-}" = debian ]; then
  NEED+=(chromium fonts-liberation)
fi
MISSING=()
for p in "${NEED[@]}"; do [[ "$(dpkg-query -W -f='${Status}' "$p" 2>/dev/null || true)" == *"ok installed"* ]] || MISSING+=("$p"); done
if [ ${#MISSING[@]} -gt 0 ]; then
  apt-get -qq update >>"$LOG" 2>&1 || die "apt-get update failed; is there internet here? Details: $LOG"
  apt-get -qq -y install --no-install-recommends "${MISSING[@]}" >>"$LOG" 2>&1 \
    || die "could not install ${MISSING[*]}. Details: $LOG"
  ok "installed ${MISSING[*]}"
else ok "all there"; fi

# ---- 3. the program ----------------------------------------------------------------
step "Installing Zmora $ZVERSION"
id "$SVC_USER" >/dev/null 2>&1 || { useradd -m -s /bin/bash "$SVC_USER"; ok "made the user $SVC_USER (no sudo)"; }
chmod 700 "$HOME_DIR"
install -d -m 755 "$LIB" "$LIB/keys"
# Where updates come from, and the keys their signatures must match.
# Below: the public half of each key that may sign a release, as id:base64 DER.
rm -f "$LIB/keys/"*.pem "$LIB/source"
while IFS= read -r k; do
  [ -n "$k" ] || continue
  printf -- '-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n' "${k#*:}" > "$LIB/keys/${k%%:*}.pem"
done <<'KEYS'
@KEYS@
KEYS
ls "$LIB/keys/"*.pem >/dev/null 2>&1 || die "this installer carries no release key, so updates could not be checked."
cat > "$OPTS.new" <<EOF
repo=$REPO
web=$GH_WEB
api=$GH_API
channel=$CHANNEL
auto=$AUTO
port=$PORT
store=$STORE
site=$SITE
claude=$CLAUDE_WANT
browser=$BROWSER_WANT
EOF
mv -f "$OPTS.new" "$OPTS"
# A copy of zmora-ctl, which does updates, rollback and status later.
install -m 755 /dev/stdin /usr/local/sbin/zmora-ctl <<'CTL'
@CTL@
CTL
# /usr/local/sbin is not on everyone's PATH (a user's shell, su without -): a link in
# /usr/local/bin is. Updates run this file too, so an older install gets it then.
ln -sfn /usr/local/sbin/zmora-ctl /usr/local/bin/zmora-ctl
# Following test releases: go straight on to the newest one, checked like any update.
if [ "$CHANNEL" = dev ] && [ -z "$FROM" ] && [ -z "${ZMORA_RESOLVED:-}" ]; then
  NEWEST="$(/usr/local/sbin/zmora-ctl newest 2>>"$LOG" || true)"
  if [ -n "$NEWEST" ] && [ "$(/usr/local/sbin/zmora-ctl vercmp "$NEWEST" "$ZVERSION")" = 1 ]; then
    ok "the newest test release is $NEWEST; installing that instead"
    ZMORA_LOCKED=1 ZMORA_RESOLVED=1 exec /usr/local/sbin/zmora-ctl update --to "$NEWEST" --yes
  fi
fi

CURRENT=""; [ -L "$BIN" ] && CURRENT="$(readlink -f "$BIN")"
TARGET="$LIB/zmora-$ZVERSION"
if [ "$CURRENT" = "$TARGET" ] && echo "$SHA256  $TARGET" | sha256sum -c --status; then
  ok "already this version"
  UPDATING=""
else
  TMP="$(mktemp "$LIB/.download.XXXXXX")"; ROLLBACK+=("rm -f '$TMP'")
  if [ -n "$FROM" ]; then
    cp "$FROM/zmora-linux-$ARCH" "$TMP" || die "$FROM/zmora-linux-$ARCH is missing."
  else
    URL="$GH_WEB/$REPO/releases/download/$ZVERSION/zmora-linux-$ARCH"
    curl -fsSL --retry 3 -o "$TMP" "$URL" || die "could not download the program from $URL."
  fi
  echo "$SHA256  $TMP" | sha256sum -c --status || die "the downloaded program is not the one this installer expects (checksum differs)."
  chmod 755 "$TMP"; "$TMP" version >/dev/null || die "the downloaded program does not run here."
  mv -f "$TMP" "$TARGET"
  [ -n "$CURRENT" ] && ROLLBACK+=("rm -f '$TARGET'")   # a failed update leaves no program behind
  UPDATING="$CURRENT"
  if [ -n "$CURRENT" ]; then ok "update from $(basename "$CURRENT") to $(basename "$TARGET")"; else ok "downloaded and checked"; fi
fi
# ---- 3b. Claude Code, for signing in to a Claude subscription ----------------------
# Zmora signs in to a subscription through Claude Code (link and code, on the setup
# page), so no API key is needed. Without it everything else still works.
step "Claude Code"
claude_for_zmora() { as_zmora bash -c 'export PATH="$HOME/.local/bin:$PATH"; command -v claude' 2>/dev/null; }
CLAUDE_STATE=none
if CL="$(claude_for_zmora)"; then
  ok "found $CL ($(as_zmora "$CL" --version 2>/dev/null | sed -n 1p))"; CLAUDE_STATE=found
elif [ "$CLAUDE_WANT" = no ]; then
  ok "left out (ZMORA_CLAUDE=no)"
else
  # Anthropic's own installer, as the user zmora: it goes into ~zmora/.local and keeps itself up to date.
  if as_zmora bash -c 'cd ~ && curl -fsSL --retry 3 https://claude.ai/install.sh -o .claude-install.sh && bash .claude-install.sh; r=$?; rm -f .claude-install.sh; exit $r' >>"$LOG" 2>&1 && CL="$(claude_for_zmora)"; then
    ok "installed $CL ($(as_zmora "$CL" --version 2>/dev/null | sed -n 1p))"; CLAUDE_STATE=found
  else
    warn "Claude Code could not be installed (see $LOG), so a Claude subscription cannot be signed in to yet. Everything else works; run the install command again later to retry."
  fi
fi
if [ "$CLAUDE_STATE" = found ]; then
  WHO="$(as_zmora "$CL" auth status 2>/dev/null | python3 -I -c 'import json,sys
try: d=json.load(sys.stdin)
except Exception: d={}
print((d.get("email") or "") if d.get("loggedIn") else "")' 2>/dev/null || true)"
  if [ -n "$WHO" ]; then ok "signed in already as $WHO: the setup page offers it"; CLAUDE_STATE=signed
  else ok "not signed in yet: the setup page signs you in with a link and a code"; fi
  for h in /root /home/*; do
    [ "$h" = "$HOME_DIR" ] && continue
    [ -s "$h/.claude/.credentials.json" ] && ok "a Claude Code sign-in of $(basename "$h") is on this machine; Zmora does not use another user's sign-in, so sign in on the setup page"
  done
fi

# ---- 4. where notes and backups live ------------------------------------------------
step "Storage"
STORE_STATE=inside
if mountpoint -q "$STORE" 2>/dev/null; then
  install -d "$STORE/notes" "$STORE/backups"
  chown "$SVC_USER:$SVC_USER" "$STORE/notes" "$STORE/backups" 2>/dev/null || true
  if as_zmora sh -c "touch '$STORE/backups/.w' '$STORE/notes/.w' && rm -f '$STORE/backups/.w' '$STORE/notes/.w'" 2>/dev/null; then
    STORE_STATE=mounted
    chmod 700 "$STORE/notes" "$STORE/backups"
    install -d -o "$SVC_USER" -g "$SVC_USER" -m 700 "$DATA"
    echo "$STORE" > "$LIB/store"
    /usr/local/sbin/zmora-ctl relink | grep '^moved' | sed 's/^/    ok /' || true
    ok "notes and backups are on $STORE ($(df -Ph "$STORE" | awk 'NR==2{print $4}') free); they outlive this container"
  else
    warn "$STORE is mounted, but the user $SVC_USER cannot write there. On the Proxmox host, run: chown -R 101000:101000 <the host folder>  (for an unprivileged container), then run this installer again."
  fi
else
  warn "No storage outside this container: $STORE is not a mount. Notes and backups are kept inside the container for now, so they are lost if it is deleted."
fi

# ---- 5. the service ---------------------------------------------------------------
step "Service"
loginctl enable-linger "$SVC_USER"
UID_Z="$(id -u $SVC_USER)"
for _ in $(seq 30); do [ -S "/run/user/$UID_Z/bus" ] && break; sleep 1; done
[ -S "/run/user/$UID_Z/bus" ] || die "the service manager of $SVC_USER did not start (no /run/user/$UID_Z/bus)."
UNIT_DIR="$HOME_DIR/.config/systemd/user"
as_zmora mkdir -p "$UNIT_DIR"
UNIT="$UNIT_DIR/zmora.service"
NEW_UNIT="[Unit]
Description=Zmora
After=network-online.target
StartLimitIntervalSec=0

[Service]
ExecStart=$BIN up --web 0.0.0.0:$PORT
Restart=always
RestartSec=3
KillMode=process
TimeoutStopSec=60

[Install]
WantedBy=default.target
"
if [ ! -f "$UNIT" ] || [ "$(cat "$UNIT")" != "$NEW_UNIT" ]; then
  [ -f "$UNIT" ] && { cp -a "$UNIT" "$UNIT.before"; ROLLBACK+=("mv -f '$UNIT.before' '$UNIT'; user_ctl daemon-reload"); }
  printf '%s' "$NEW_UNIT" | as_zmora tee "$UNIT" >/dev/null
fi
user_ctl daemon-reload
user_ctl enable zmora.service >>"$LOG" 2>&1

# The helper through which an owner's chat looks after this machine: updates, a
# restart, going back, putting it on the web. It does a fixed list of things and
# nothing else, for whoever can open its socket: root and the zmora user.
HELPER=/usr/local/sbin/zmora-host
HELPER_NEW="$(mktemp)"
cat > "$HELPER_NEW" <<'HOSTHELPER'
@HOST@
HOSTHELPER
HOST_SOCKET="[Unit]
Description=Zmora's helper for looking after this machine

[Socket]
ListenStream=/run/zmora-host.sock
SocketUser=root
SocketGroup=$SVC_USER
SocketMode=0660
Accept=yes
MaxConnections=16

[Install]
WantedBy=sockets.target
"
HOST_SERVICE="[Unit]
Description=Zmora's helper, one request

[Service]
ExecStart=$HELPER
StandardInput=socket
StandardOutput=socket
StandardError=journal
TimeoutStartSec=30
"
changed_helper=""
for f in "$HELPER" /etc/systemd/system/zmora-host.socket /etc/systemd/system/zmora-host@.service; do
  if [ -f "$f" ]; then cp -a "$f" "$f.before"; ROLLBACK+=("mv -f '$f.before' '$f'")
  else ROLLBACK+=("rm -f '$f'"); fi
done
ROLLBACK+=("systemctl daemon-reload; systemctl restart zmora-host.socket 2>/dev/null || systemctl disable --now zmora-host.socket 2>/dev/null || true")
cmp -s "$HELPER_NEW" "$HELPER" 2>/dev/null || { install -m 755 "$HELPER_NEW" "$HELPER"; changed_helper=1; }
rm -f "$HELPER_NEW"
[ "$(cat /etc/systemd/system/zmora-host.socket 2>/dev/null)" = "$HOST_SOCKET" ] || { printf '%s' "$HOST_SOCKET" > /etc/systemd/system/zmora-host.socket; changed_helper=1; }
[ "$(cat /etc/systemd/system/zmora-host@.service 2>/dev/null)" = "$HOST_SERVICE" ] || { printf '%s' "$HOST_SERVICE" > /etc/systemd/system/zmora-host@.service; changed_helper=1; }
systemctl daemon-reload
# The socket stays as it is while nothing about it changed: an update asked for from a
# chat comes through it.
if [ -n "$changed_helper" ] || ! systemctl is-active -q zmora-host.socket; then
  systemctl enable zmora-host.socket >>"$LOG" 2>&1
  systemctl restart zmora-host.socket
fi
for _ in $(seq 10); do [ -S /run/zmora-host.sock ] && break; sleep 1; done
HELLO="$(timeout 15 python3 -I -c 'import socket
s=socket.socket(socket.AF_UNIX); s.settimeout(10); s.connect("/run/zmora-host.sock"); s.sendall(b"check status\n")
print(s.makefile().readline().strip())' 2>>"$LOG" || true)"
[ "$HELLO" = "state done" ] || die "the helper for looking after this machine does not answer on /run/zmora-host.sock."
ok "an owner's chat can look after this machine: updates, a restart, going back, the web address; each step that changes something asks first"

# Before an update: a backup, and the program to go back to.
if [ -n "${UPDATING:-}" ]; then
  for f in previous previous-backup version; do   # an undone update leaves the old version
    if [ -f "$LIB/$f" ]; then cp -a "$LIB/$f" "$LIB/$f.keep"; ROLLBACK+=("mv -f '$LIB/$f.keep' '$LIB/$f'")
    else ROLLBACK+=("rm -f '$LIB/$f'"); fi
  done
  if user_ctl is-active -q zmora.service; then
    step "Backing up before the update"
    PRE="$(backup_with "$UPDATING")" || die "the backup before the update failed; nothing was changed. Details: $LOG"
    echo "$UPDATING" > "$LIB/previous"; echo "$PRE" > "$LIB/previous-backup"
    ok "backup $PRE"
  else
    echo "$UPDATING" > "$LIB/previous"; : > "$LIB/previous-backup"
  fi
  ROLLBACK+=("ln -sfn '$UPDATING' '$BIN'; user_ctl restart zmora.service")
fi
ln -sfn "$TARGET" "$BIN"
[ -n "$CURRENT" ] || ROLLBACK+=("rm -f '$BIN'")
user_ctl restart zmora.service

# ---- 6. is it up ---------------------------------------------------------------------
step "Starting"
IP="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<NF;i++) if($i=="src"){print $(i+1); exit}}')"
IP="${IP:-$(hostname -I | awk '{print $1}')}"
up=""
for _ in $(seq 60); do
  code="$(curl -sk -o /dev/null -w '%{http_code}' --max-time 3 "http://$IP:$PORT/" || true)"
  case "$code" in 200|303) up=1; break;; esac
  user_ctl is-failed -q zmora.service && break
  sleep 1
done
if [ -z "$up" ]; then
  SVCLOG="$(as_zmora journalctl --user -u zmora.service -n 30 --no-pager 2>&1 || true)"
  echo "$SVCLOG" >>"$LOG"
  # Say why, not just that it did not answer: the service's own last error
  # line is the difference between "something went wrong" and a fixable
  # message (Dec 29: an upgrade-backup read-back rejection, invisible in
  # the UI, rolled the update back twice).
  WHY="$(echo "$SVCLOG" | grep -o 'zmora: .*' | tail -1 | cut -c1-300)"
  die "Zmora did not answer on http://$IP:$PORT within a minute${WHY:+: $WHY}. Its log is in $LOG"
fi
ok "answers on http://$IP:$PORT and https://$IP:$PORT"
DOC="$(as_zmora "$BIN" doctor --web "0.0.0.0:$PORT" 2>&1 || true)"
echo "$DOC" >>"$LOG"
if grep -q '^BLOCKS' <<<"$DOC"; then
  warn "zmora doctor found something that keeps tasks from running here: $(echo "$DOC" | grep '^BLOCKS' | sed -n 1p | cut -c10-200)"
else ok "zmora doctor: nothing blocks"; fi
if [ -n "$SITE" ]; then
  as_zmora "$BIN" site "$SITE" >>"$LOG" 2>&1 && ok "site address $SITE: passkeys work there" || warn "could not set the site address $SITE (see $LOG)"
fi

# ---- 7. first backup ------------------------------------------------------------------
step "Backup"
BK="$(backup_with "$BIN")" || die "the first backup failed. Details: $LOG"
BKFILE="$(echo "$BK" | grep -o '/[^ ]*' | tail -1 || true)"
[ -n "$BKFILE" ] && [ -s "$BKFILE" ] || die "the first backup was not written ($BK)"
CHECK="$(mktemp -d)"; chown "$SVC_USER" "$CHECK"
as_zmora "$BIN" restore "$BKFILE" --data "$CHECK/data" >>"$LOG" 2>&1 && [ -s "$CHECK/data/zmora.db" ] || { rm -rf "$CHECK"; die "the first backup could not be read back (see $LOG)"; }
rm -rf "$CHECK"
ok "$BKFILE, read back and complete; one is made every day by itself"
echo "$ZVERSION" > "$LIB/version"

# ---- 7b. updates ----------------------------------------------------------------------
step "Updates"
if [ "$AUTO" = yes ]; then /usr/local/sbin/zmora-ctl auto on --quiet >>"$LOG" 2>&1 || warn "could not turn on automatic updates (see $LOG)"
else /usr/local/sbin/zmora-ctl auto off --quiet >>"$LOG" 2>&1 || true; fi
ok "$CHANNEL releases from $GH_WEB/$REPO, signature checked; automatic: $AUTO"

# ---- 8. the owner -----------------------------------------------------------------------
step "Owner"
CODE=""; SAID="$(as_zmora "$BIN" code 2>&1 || true)"; echo "$SAID" | sed -E 's/[A-Z0-9]{4}-[A-Z0-9]{4}/XXXX-XXXX/g' >>"$LOG"
CODE="$(echo "$SAID" | grep -oE '[A-Z0-9]{4}-[A-Z0-9]{4}' | sed -n 1p || true)"
# A site open to the internet signs in with passkeys only and makes no code: fine for an
# owner who has one, and an update must never be undone for want of a sign-in code.
PASSKEYS=""
if [ -z "$CODE" ] && { [ -n "${UPDATING:-}" ] || grep -q "passkey" <<<"$SAID"; } && ! grep -q "set this up" <<<"$SAID"; then
  PASSKEYS=1; FIRST=""; OWNER_LINE="${SITE:-$(as_zmora "$BIN" site 2>/dev/null | grep -oE 'https://[^ ,]+' | sed -n 1p || true)}"
  ok "no code needed: sign in with your passkey${OWNER_LINE:+ at $OWNER_LINE}"
else
  [ -n "$CODE" ] || die "no setup code came out of zmora code: $SAID"
  if grep -q "set this up" <<<"$SAID"; then FIRST=1; OWNER_LINE="http://$IP:$PORT/start/#code=$CODE"
  else FIRST=""; OWNER_LINE="http://$IP:$PORT/login#code=$CODE"; fi
  ok "made a one-use code"
fi

# ---- done -----------------------------------------------------------------------------
if [ -n "$FIRST" ]; then cat <<EOF

${G}${B}Zmora is running.${N}

  ${B}Open this to set it up (one use, 15 minutes):${N}
    $OWNER_LINE

  It fills in the setup code ${B}$CODE${N} for you; you choose the owner's name and
  go through providers (sign in to a Claude subscription there, no API key), notes,
  memory, agents, approvals and a first task.
  The code expired? Run the same install command again for a new one.

EOF
elif [ -n "$PASSKEYS" ]; then cat <<EOF

${G}${B}Zmora is running${N} and has its owner.

  ${B}Sign in with your passkey${N}${OWNER_LINE:+ at $OWNER_LINE}. Lost it? The sign-in page has
  "I lost my passkey"; an owner can give a link for a new one.

EOF
else cat <<EOF

${G}${B}Zmora is running${N} and has its owner.

  ${B}Open this to sign in (15 minutes):${N}
    $OWNER_LINE

  It fills in the sign-in code ${B}$CODE${N}; press "Sign in". If setup was
  left half done, it goes on where it stopped. With a passkey, just use the passkey.

EOF
fi
cat <<EOF
  Address later:    http://$IP:$PORT   (also https://$IP:$PORT, with Zmora's own certificate)
EOF
if [ -z "$SITE" ]; then cat <<EOF
  Passkeys:         not at this address. Browsers make passkeys only for a name with
                    trusted HTTPS, never for a bare IP, so here you sign in with the code
                    and the browser stays signed in. For passkeys, give Zmora a name with
                    HTTPS (a tunnel or proxy) and run again with ZMORA_SITE=https://that.name
EOF
fi
cat <<EOF
  Storage:          $([ "$STORE_STATE" = mounted ] && echo "notes and backups on $STORE (outside the container)" || echo "inside the container only (see below)")
  Backups:          daily, in $([ "$STORE_STATE" = mounted ] && echo "$STORE/backups" || echo "$DATA-backups"); first one taken and checked
  Memory:           read every night from what was done (set up with the owner)
  Claude:           $(case "$CLAUDE_STATE" in signed) echo "signed in as $WHO; the setup page offers it";; found) echo "sign in to your subscription on the setup page (a link and a code; no API key)";; *) echo "Claude Code is not installed, so no subscription sign-in yet";; esac)
  Logs:             journalctl --user -M $SVC_USER@ -u zmora      install log: $LOG
  Status:           zmora-ctl status
  Updates:          zmora-ctl update check    (what is new, and its changes)
                    zmora-ctl update          (checks the signature, backs up, updates)
                    zmora-ctl auto on|off     (once a day by itself; now $AUTO), channel $CHANNEL
  From the chat:    ask it to check for an update, update, restart or put itself on the web;
                    each step that changes something asks you on a card in the chat first
  Roll back:        zmora-ctl rollback          (the program before the last update)
                    zmora-ctl rollback --data   (and the data as it was before it)
EOF
if [ ${#WARNINGS[@]} -gt 0 ]; then
  printf '\n%sStill to do:%s\n' "$Y" "$N"
  for w in "${WARNINGS[@]}"; do printf '  - %s\n' "$w"; done
  if [ "$STORE_STATE" = inside ]; then cat <<EOF
  - To keep notes and backups outside this container, on the Proxmox host run
      mkdir -p /srv/zmora && chown 101000:101000 /srv/zmora
      pct set <this container's id> -mp0 /srv/zmora,mp=$STORE
    then restart the container and run the install command again; it moves them there.
EOF
  fi
fi
rm -f "$LIB/previous.keep" "$LIB/previous-backup.keep" "$LIB/version.keep" "$HELPER.before" /etc/systemd/system/zmora-host.socket.before /etc/systemd/system/zmora-host@.service.before
echo "== $(date -Is) done, $ZVERSION, store $STORE_STATE" >>"$LOG"
