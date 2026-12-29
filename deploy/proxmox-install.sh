#!/usr/bin/env bash
# Zmora on Proxmox VE, community-scripts style: run this on the Proxmox host
# (Datacenter -> your node -> Shell), as root. It makes a brand-new unprivileged
# Debian container, gives it storage that outlives the container, installs the
# signed Zmora release inside it, and prints the one-use setup link.
#
#   bash -c "$(curl -fsSL https://github.com/@REPO@/releases/latest/download/proxmox-install.sh)"
#
# The inner installer is downloaded from the same release and its signature is
# checked against the release key below before anything runs in the container.
# To check this script itself first, download proxmox-install.sh, SHA256SUMS and
# SHA256SUMS.sig from the release and verify them the way the README shows for
# install.sh, then run the file.
#
#   proxmox-install.sh                 create (defaults, one confirmation)
#   proxmox-install.sh --advanced      ask about size, network, storage, backups
#   proxmox-install.sh --yes           no questions (automation)
#   proxmox-install.sh --dry-run       print every command, change nothing
#   proxmox-install.sh update   <id>   signed update inside the container
#   proxmox-install.sh rollback <id>   back to the program before the last update
#   proxmox-install.sh backup   <id>   vzdump the container now
#   proxmox-install.sh uninstall <id>  stop and destroy the container (asks first;
#                                      host storage is kept unless --purge-storage)
#
# Defaults can be set without questions, e.g.:
#   ZMORA_CTID=114 ZMORA_HOSTNAME=zmora ZMORA_CORES=4 ZMORA_RAM=6144 \
#   ZMORA_DISK=20 ZMORA_STORAGE=local-lvm ZMORA_BRIDGE=vmbr0 \
#   ZMORA_IP=dhcp ZMORA_HOST_STORE=/srv/zmora ZMORA_KB_DIR=/srv/knowledgebase \
#   ZMORA_SITE=https://zmora.example.com ZMORA_BACKUP_STORAGE=local \
#   bash proxmox-install.sh --yes
set -Eeuo pipefail
export LC_ALL=C.UTF-8 PATH="$PATH:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

REPO="${ZMORA_REPO:-@REPO@}"
case "$REPO" in *@*) REPO=ethanbanker/zmora ;; esac
VERSION="${ZMORA_VERSION:-@VERSION@}"
case "$VERSION" in *@*) VERSION=latest ;; esac
CHANNEL="${ZMORA_CHANNEL:-stable}"
# The public half of the key that signs Zmora releases (deploy/keys/release-keys.txt).
RELEASE_KEY_B64="MCowBQYDK2VwAyEAFUuc/pNesNTGRzdoTut9aMscM3hCwKEHa4gVbnSgfyw="

DRY=0 YES=0 ADVANCED=0 PURGE_STORAGE=0 KEEP_ON_FAIL="${ZMORA_KEEP_ON_FAIL:-0}"
CMD=create CTID_ARG=""
while [ $# -gt 0 ]; do
  case "$1" in
    create|update|rollback|backup|uninstall) CMD=$1 ;;
    --dry-run) DRY=1 ;;
    --yes|-y) YES=1 ;;
    --advanced) ADVANCED=1 ;;
    --purge-storage) PURGE_STORAGE=1 ;;
    --keep-on-fail) KEEP_ON_FAIL=1 ;;
    -h|--help) sed -n '2,40p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    [0-9]*) CTID_ARG=$1 ;;
    *) echo "proxmox-install.sh: unknown argument $1 (try --help)" >&2; exit 2 ;;
  esac
  shift
done

if [ -t 1 ]; then B=$'\e[1m'; G=$'\e[32m'; Y=$'\e[33m'; R=$'\e[31m'; N=$'\e[0m'; else B='' G='' Y='' R='' N=''; fi
step() { printf '%s==>%s %s\n' "$B" "$N" "$*"; }
ok()   { printf '    %sok%s %s\n' "$G" "$N" "$*"; }
warn() { printf '    %s!!%s %s\n' "$Y" "$N" "$*"; }
die()  { printf '%sproxmox-install.sh: %s%s\n' "$R" "$*" "$N" >&2; exit 1; }

# Every command that changes the host goes through run(), so --dry-run shows
# exactly what would happen and changes nothing.
run() {
  if [ "$DRY" = 1 ]; then printf '    [dry-run] %s\n' "$*"; return 0; fi
  "$@"
}
# Like run(), but the command's output is the point (the inner installer).
run_show() {
  if [ "$DRY" = 1 ]; then printf '    [dry-run] %s\n' "$*"; return 0; fi
  "$@"
}
ask() { # ask VAR "Question" default
  local var=$1 q=$2 def=$3 cur=${!1:-}
  if [ -n "$cur" ]; then return 0; fi
  if [ "$YES" = 1 ] || [ ! -t 0 ]; then printf -v "$var" '%s' "$def"; return 0; fi
  local ans=""
  read -r -p "    $q [$def]: " ans || true
  printf -v "$var" '%s' "${ans:-$def}"
}
confirm() { # confirm "Question"
  [ "$YES" = 1 ] && return 0
  [ -t 0 ] || die "not a terminal; pass --yes to go ahead without questions."
  local ans=""
  read -r -p "    $1 [y/N]: " ans || true
  case "$ans" in y|Y|yes|YES) return 0 ;; *) return 1 ;; esac
}

need_host() {
  [ "$DRY" = 1 ] && return 0   # a dry run previews anywhere, changes nothing
  [ "$(id -u)" = 0 ] || die "run it as root on the Proxmox host."
  for c in pct pveam pvesm pvesh vzdump curl openssl sha256sum base64; do
    command -v "$c" >/dev/null || die "$c not found; this runs on a Proxmox VE host, not in a container."
  done
}
ct_exists() { pct status "$1" >/dev/null 2>&1; }

# ---- looking after an existing container -------------------------------------
manage() {
  need_host
  local id=${CTID_ARG:-${ZMORA_CTID:-}}
  [ -n "$id" ] || die "$CMD needs a container id: proxmox-install.sh $CMD <id>"
  ct_exists "$id" || [ "$DRY" = 1 ] || die "container $id does not exist."
  case "$CMD" in
    update)
      step "Updating Zmora in container $id (signature checked inside)"
      run_show pct exec "$id" -- /usr/local/bin/zmora-ctl update --yes ;;
    rollback)
      step "Rolling Zmora in container $id back to the program before the last update"
      run_show pct exec "$id" -- /usr/local/bin/zmora-ctl rollback ;;
    backup)
      local storage=${ZMORA_BACKUP_STORAGE:-local}
      step "Backing up container $id to storage $storage"
      run_show vzdump "$id" --storage "$storage" --mode snapshot --compress zstd \
        --prune-backups 'keep-daily=7,keep-weekly=4' ;;
    uninstall)
      step "Uninstalling container $id"
      local store=""
      store=$(pct config "$id" 2>/dev/null | sed -n 's/^mp0: \([^,]*\),mp=\/mnt\/zmora.*/\1/p' | awk 'NR==1' || true)
      confirm "Stop and destroy container $id for good?" || die "left alone."
      run pct stop "$id" || true
      run pct destroy "$id" --purge
      rm -f "${ZMORA_CRON_DIR:-/etc/cron.d}/zmora-backup-$id" 2>/dev/null || true
      if [ -n "$store" ]; then
        if [ "$PURGE_STORAGE" = 1 ]; then
          if confirm "Also delete the host storage $store (notes and backups)?"; then
            run rm -rf "$store"
          else warn "kept $store"; fi
        else
          ok "host storage kept at $store (notes and backups); delete it by hand if you want it gone"
        fi
      fi
      ok "container $id is gone" ;;
  esac
}
if [ "$CMD" != create ]; then manage; exit 0; fi

# ---- create --------------------------------------------------------------------
need_host

# Defaults: the shape Zmora was tested in (4 cores, 6 GB, 20 GB, unprivileged).
CTID="${ZMORA_CTID:-}"
HOSTNAME_="${ZMORA_HOSTNAME:-}"
CORES="${ZMORA_CORES:-}" RAM="${ZMORA_RAM:-}" SWAP="${ZMORA_SWAP:-}" DISK="${ZMORA_DISK:-}"
STORAGE="${ZMORA_STORAGE:-}" TEMPLATE_STORAGE="${ZMORA_TEMPLATE_STORAGE:-}"
BRIDGE="${ZMORA_BRIDGE:-}" IP="${ZMORA_IP:-}" GATEWAY="${ZMORA_GATEWAY:-}"
HOST_STORE="${ZMORA_HOST_STORE:-}" KB_DIR="${ZMORA_KB_DIR:-}"
SITE="${ZMORA_SITE:-}" BACKUP_STORAGE="${ZMORA_BACKUP_STORAGE:-}"
BACKUP_CRON="${ZMORA_BACKUP_CRON:-yes}" BACKUP_SCHEDULE="${ZMORA_BACKUP_SCHEDULE:-30 4 * * *}"

if [ "$ADVANCED" = 1 ]; then
  step "Settings (Enter takes the default)"
  ask HOSTNAME_ "Hostname" zmora
  ask CORES "Cores" 4
  ask RAM "Memory MB" 6144
  ask DISK "Disk GB" 20
  ask STORAGE "Storage for the container disk (blank = first that fits)" ""
  ask BRIDGE "Network bridge" vmbr0
  ask IP "IP (dhcp or a.b.c.d/24)" dhcp
  ask HOST_STORE "Host folder for notes/backups (mounted at /mnt/zmora)" /srv/zmora
  ask KB_DIR "Host knowledge-base folder to mount at /mnt/knowledgebase-zmora (blank = none)" ""
  ask SITE "HTTPS name that reaches it, for passkeys (blank = none yet)" ""
  ask BACKUP_STORAGE "Storage for nightly vzdump backups" local
fi
HOSTNAME_=${HOSTNAME_:-zmora} CORES=${CORES:-4} RAM=${RAM:-6144} SWAP=${SWAP:-1024}
DISK=${DISK:-20} BRIDGE=${BRIDGE:-vmbr0} IP=${IP:-dhcp}
HOST_STORE=${HOST_STORE:-/srv/zmora} BACKUP_STORAGE=${BACKUP_STORAGE:-local}
TEMPLATE_STORAGE=${TEMPLATE_STORAGE:-local}

for pair in "cores:$CORES" "memory:$RAM" "disk:$DISK"; do
  case "${pair#*:}" in *[!0-9]*|'') die "${pair%%:*} must be a number, not '${pair#*:}'." ;; esac
done
case "$HOSTNAME_" in *[!a-z0-9-]*|'') die "hostname must be lowercase letters, digits and dashes." ;; esac

if [ -z "$CTID" ]; then
  if [ "$DRY" = 1 ]; then CTID="<next-free-id>"
  else CTID=$(pvesh get /cluster/nextid 2>/dev/null || true); fi
  [ -n "$CTID" ] || die "could not get the next free container id from pvesh."
fi
if [ "$DRY" = 0 ] && ct_exists "$CTID"; then
  die "container $CTID already exists. Pick another id (ZMORA_CTID=...) or uninstall it first: proxmox-install.sh uninstall $CTID"
fi
if [ -z "$STORAGE" ]; then
  if [ "$DRY" = 1 ]; then STORAGE="<first-rootdir-storage>"
  else
    STORAGE=$(pvesm status -content rootdir 2>/dev/null | awk 'NR>1 && $3=="active" {print $1; exit}')
    [ -n "$STORAGE" ] || die "no active storage can hold a container disk (pvesm status -content rootdir)."
  fi
fi

step "Zmora container to create"
cat <<EOF
    id:        $CTID
    hostname:  $HOSTNAME_
    size:      $CORES cores, $RAM MB memory, $DISK GB disk on $STORAGE
    network:   $BRIDGE, $IP
    storage:   $HOST_STORE on the host -> /mnt/zmora (notes and backups outlive the container)
EOF
[ -n "$KB_DIR" ] && echo "    knowledge: $KB_DIR on the host -> /mnt/knowledgebase-zmora"
[ -n "$SITE" ] && echo "    site:      $SITE (passkeys)"
echo "    release:   $REPO $VERSION ($CHANNEL), signature checked before it runs"
confirm "Create it?" || die "nothing created."

CREATED=0
cleanup_on_fail() {
  local code=${1:-$?}
  [ "$code" = 0 ] && return 0
  if [ "$CREATED" = 1 ] && [ "$KEEP_ON_FAIL" != 1 ] && [ "$DRY" = 0 ]; then
    warn "install failed; destroying the half-made container $CTID (host storage $HOST_STORE is kept)."
    warn "to keep it for a look instead, re-run with --keep-on-fail"
    pct stop "$CTID" >/dev/null 2>&1 || true
    pct destroy "$CTID" --purge >/dev/null 2>&1 || true
  fi
  exit "$code"
}
trap cleanup_on_fail EXIT

step "Debian template"
TEMPLATE=""
if [ "$DRY" = 1 ]; then
  run pveam update
  TEMPLATE="debian-13-standard_<newest>_amd64.tar.zst"
  echo "    [dry-run] pveam available --section system | newest debian-13-standard"
  run pveam download "$TEMPLATE_STORAGE" "$TEMPLATE"
else
  pveam update >/dev/null 2>&1 || warn "pveam update failed; using the template list already here"
  TEMPLATE=$(pveam available --section system 2>/dev/null \
    | awk '{print $2}' | grep -E '^debian-1[23]-standard_.*_amd64\.tar\.(zst|gz|xz)$' | sort -V | tail -1)
  [ -n "$TEMPLATE" ] || die "no Debian 12/13 standard template in pveam's list."
  if grep -q "/$TEMPLATE\$" <<<"$(pveam list "$TEMPLATE_STORAGE" 2>/dev/null || true)"; then
    ok "$TEMPLATE already on $TEMPLATE_STORAGE"
  else
    run pveam download "$TEMPLATE_STORAGE" "$TEMPLATE"
  fi
fi

step "Host storage"
# Unprivileged container: its uid 1000 (the zmora user) is 101000 on the host.
run mkdir -p "$HOST_STORE"
run chown 101000:101000 "$HOST_STORE" || warn "could not chown $HOST_STORE to 101000 (the container's zmora user); if notes/backups stay inside the container, run: chown -R 101000:101000 $HOST_STORE"
if [ -n "$KB_DIR" ]; then
  run mkdir -p "$KB_DIR"
  run chown 101000:101000 "$KB_DIR" || warn "could not chown $KB_DIR to 101000; run: chown -R 101000:101000 $KB_DIR"
fi
ok "$HOST_STORE${KB_DIR:+ and $KB_DIR} ready"

step "Creating container $CTID"
NET="name=eth0,bridge=$BRIDGE,ip=$IP"
[ -n "$GATEWAY" ] && NET="$NET,gw=$GATEWAY"
CREATE_ARGS=(
  "$CTID" "$TEMPLATE_STORAGE:vztmpl/$TEMPLATE"
  --hostname "$HOSTNAME_" --cores "$CORES" --memory "$RAM" --swap "$SWAP"
  --rootfs "$STORAGE:$DISK" --net0 "$NET"
  --unprivileged 1 --features nesting=1 --onboot 1 --start 1
  --mp0 "$HOST_STORE,mp=/mnt/zmora,backup=0"
  --description "Zmora (proxmox-install.sh)"
)
[ -n "$KB_DIR" ] && CREATE_ARGS+=(--mp1 "$KB_DIR,mp=/mnt/knowledgebase-zmora,backup=0")
run pct create "${CREATE_ARGS[@]}"
CREATED=1
ok "created and started"

step "Waiting for its network"
CT_IP=""
if [ "$DRY" = 1 ]; then
  echo "    [dry-run] pct exec $CTID -- hostname -I   (until it answers)"
  CT_IP="<container-ip>"
else
  for _ in $(seq 60); do
    CT_IP=$(pct exec "$CTID" -- hostname -I 2>/dev/null | awk '{print $1}') || CT_IP=""
    [ -n "$CT_IP" ] && break
    sleep 2
  done
  [ -n "$CT_IP" ] || die "container $CTID got no IP address in two minutes (bridge $BRIDGE, ip $IP)."
  ok "container is at $CT_IP"
fi

step "Downloading the signed Zmora installer ($VERSION)"
TMP=$(mktemp -d); trap 'code=$?; rm -rf "$TMP"; cleanup_on_fail $code' EXIT
if [ "$VERSION" = latest ]; then BASE="https://github.com/$REPO/releases/latest/download"
else BASE="https://github.com/$REPO/releases/download/$VERSION"; fi
if [ "$DRY" = 1 ]; then
  echo "    [dry-run] curl -fsSL $BASE/{install.sh,SHA256SUMS,SHA256SUMS.sig}"
  echo "    [dry-run] verify SHA256SUMS.sig with the release key, then install.sh against SHA256SUMS"
else
  for f in install.sh SHA256SUMS SHA256SUMS.sig; do
    curl -fsSL --retry 3 -o "$TMP/$f" "$BASE/$f" || die "could not download $BASE/$f"
  done
  printf -- '-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n' "$RELEASE_KEY_B64" > "$TMP/key.pem"
  base64 -d "$TMP/SHA256SUMS.sig" > "$TMP/sig" || die "the release signature is not readable."
  openssl pkeyutl -verify -pubin -inkey "$TMP/key.pem" -rawin \
    -in "$TMP/SHA256SUMS" -sigfile "$TMP/sig" >/dev/null 2>&1 \
    || die "the release signature does not match the Zmora release key; nothing was installed."
  (cd "$TMP" && grep '  install\.sh$' SHA256SUMS | sha256sum -c --quiet) \
    || die "install.sh does not match the signed checksums; nothing was installed."
  ok "signature and checksum check out"
fi

step "Installing Zmora inside container $CTID"
run pct push "$CTID" "$TMP/install.sh" /root/zmora-install.sh --perms 755
INSTALL_ENV=(ZMORA_STORE=/mnt/zmora "ZMORA_CHANNEL=$CHANNEL")
[ -n "$SITE" ] && INSTALL_ENV+=("ZMORA_SITE=$SITE")
run_show pct exec "$CTID" -- env "${INSTALL_ENV[@]}" bash /root/zmora-install.sh

if [ "$BACKUP_CRON" = yes ]; then
  step "Nightly container backup"
  CRON_FILE="${ZMORA_CRON_DIR:-/etc/cron.d}/zmora-backup-$CTID"
  CRON_LINE="$BACKUP_SCHEDULE root vzdump $CTID --storage $BACKUP_STORAGE --mode snapshot --compress zstd --prune-backups keep-daily=7,keep-weekly=4 >/dev/null 2>&1"
  if [ "$DRY" = 1 ]; then echo "    [dry-run] write $CRON_FILE: $CRON_LINE"
  else printf '%s\n' "$CRON_LINE" > "$CRON_FILE"; chmod 644 "$CRON_FILE"; fi
  ok "vzdump nightly ($BACKUP_SCHEDULE) to $BACKUP_STORAGE, keeping 7 daily / 4 weekly"
fi

trap - EXIT; rm -rf "$TMP"
cat <<EOF

${G}${B}Zmora container $CTID is up.${N} The setup link above is the way in
(one use, 15 minutes; run the create command again is NOT needed for a new
code -- inside the container, re-running the signed install.sh prints one).

  Address:    http://$CT_IP:7790
  Console:    pct enter $CTID
  Update:     proxmox-install.sh update $CTID      (or ask Zmora in its chat)
  Roll back:  proxmox-install.sh rollback $CTID
  Backup now: proxmox-install.sh backup $CTID
  Uninstall:  proxmox-install.sh uninstall $CTID   (host storage $HOST_STORE is kept)
EOF
if [ -z "$SITE" ]; then cat <<EOF
  Passkeys:   not at a bare IP. Give it an HTTPS name (tunnel/proxy to
              $CT_IP:7790), then in the container re-run the installer with
              ZMORA_SITE=https://that.name, or ask Zmora in chat to put
              itself on the web.
EOF
fi
