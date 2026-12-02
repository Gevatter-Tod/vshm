#!/usr/bin/env bash
# install-vshm.sh — install the vshm host monitor agent (github.com/Gevatter-Tod/vshm)
# on a Linux amd64, systemd (>= 247) host.
#
# Binary acquisition: resolves the latest GitHub release tag, then downloads that
# tag's asset (vshm-linux-amd64) plus the unit and example config from the same tag.
# No source build — if a download fails, the script aborts.
# Also ensures matrix-commander-rs (the Matrix CLI vshm delivers through) is
# installed and configured for the vshm service user.
#
# Local adaptations (installed as drop-in / sysctl, survive unit upgrades):
#   - ProtectHome=tmpfs + BindPaths=$VSHM_HOME + ReadWritePaths=$VSHM_HOME so the
#     service can read/write the matrix-commander-rs credentials and crypto store
#     in the vshm home directory (the unit's ProtectSystem=strict keeps the rest
#     of the filesystem read-only)
#   - net.ipv4.ping_group_range limited to the vshm group, so ping works without
#     cap_net_raw (which NoNewPrivileges=true blocks); applying it is mandatory
#   - vshm itself is never executed as root (avoids root-owned state files)
#
# Usage: sudo ./install-vshm.sh
# Optional environment:
#   VSHM_SHA256=<hex>   expected SHA256 of the vshm binary (verified if set)
#   MCR_URL=<url>       explicit matrix-commander-rs download URL (binary or .tar.gz)
#   MCR_SHA256=<hex>    expected SHA256 of the matrix-commander-rs download
set -euo pipefail

REPO="Gevatter-Tod/vshm"
ASSET="vshm-linux-amd64"
BIN_DST="/usr/bin/vshm"
UNIT_DST="/usr/lib/systemd/system/vshm.service"
DROPIN_DIR="/etc/systemd/system/vshm.service.d"
DROPIN_DST="$DROPIN_DIR/10-install.conf"
SYSCTL_DST="/etc/sysctl.d/60-vshm-ping.conf"
CONFIG_DST="/etc/vshm/vshm.toml"
SECRETS_DIR="/etc/vshm/secrets"
STATE_DIR="/var/lib/vshm"
BACKUP_ROOT="/var/backups/vshm"
BACKUP_KEEP=5

MCR_REPO="8go/matrix-commander-rs"
MCR_DST="/usr/local/bin/matrix-commander-rs"
MCR_MIN="0.13.0"

log()  { printf '[install-vshm] %s\n' "$*"; }
warn() { printf '[install-vshm] WARNING: %s\n' "$*" >&2; }
die()  { printf '[install-vshm] ERROR: %s\n' "$*" >&2; exit 1; }
fetch() { curl -fsSL --proto '=https' --tlsv1.2 --retry 3 "$@"; }
is_elf() { [ "$(head -c4 "$1" | od -An -tx1 | tr -d ' \n')" = "7f454c46" ]; }
ver_ge() { [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n1)" = "$2" ]; }  # $1 >= $2
check_sha() {  # file expected-hash label
    [ -n "$2" ] || return 0
    command -v sha256sum >/dev/null || die "sha256sum is required to verify $3"
    [ "$(sha256sum "$1" | cut -d' ' -f1)" = "$2" ] || die "SHA256 mismatch for $3"
    log "SHA256 verified for $3"
}

[ "$(id -u)" -eq 0 ] || die "run as root: sudo $0"
# Intentional lock: only linux/amd64 release assets are published. The failure
# message says how to proceed on other architectures instead of just aborting.
[ "$(uname -m)" = "x86_64" ] || die "vshm release assets are published for linux/amd64 only (got $(uname -m)) — on other architectures build from source (make build) and install manually"
command -v systemctl >/dev/null || die "systemd is required"
command -v curl >/dev/null || die "curl is required"
SYS_VER="$(systemctl --version | head -n1 | sed -n 's/systemd \([0-9]*\).*/\1/p' || true)"
# Intentional lock: the shipped unit relies on hardening directives that require
# systemd >= 247 and must fail to load (not silently drop protections) on older
# systemd, so the install refuses to continue there.
[ -n "$SYS_VER" ] && [ "$SYS_VER" -ge 247 ] || die "systemd >= 247 is required (found ${SYS_VER:-unknown}): the shipped unit uses hardening directives that only work since v247 — upgrade systemd, or install a manually adapted unit"

TMP="$(mktemp -d)"
SERVICE_STOPPED=0
cleanup() {
    rm -rf "$TMP"
    if [ "$SERVICE_STOPPED" -eq 1 ]; then
        warn "vshm.service was stopped for the upgrade and has NOT been restarted — fix the error above, then: systemctl start vshm"
    fi
}
trap cleanup EXIT

# --- 1. Resolve the latest release tag, then download that tag's binary ---
TAG="$(fetch "https://api.github.com/repos/$REPO/releases/latest" \
       | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1 || true)"
[ -n "$TAG" ] || die "could not resolve latest release tag for $REPO (GitHub API unreachable or rate-limited)"
log "latest release: $TAG"

BIN="$TMP/vshm"
fetch "https://github.com/$REPO/releases/download/$TAG/$ASSET" -o "$BIN" \
    || die "could not download asset '$ASSET' from release $TAG"
is_elf "$BIN" || die "downloaded file is not an ELF binary"
if command -v readelf >/dev/null 2>&1; then
    # Match any readelf wording of the x86-64 machine type (e.g. "Advanced Micro
    # Devices X86-64"), not one exact vendor string.
    readelf -h "$BIN" | grep -Eqi 'x86-64' || die "release binary is not x86-64 (readelf -h does not report an x86-64 machine)"
fi
check_sha "$BIN" "${VSHM_SHA256:-}" "vshm $TAG"
chmod 0755 "$BIN"

# --- 2. Fetch the systemd unit and example config from the same release tag ---
RAW="https://raw.githubusercontent.com/$REPO/$TAG"
fetch "$RAW/packaging/vshm.service" -o "$TMP/vshm.service" || die "could not fetch packaging/vshm.service (ref $TAG)"
fetch "$RAW/config/example.toml"    -o "$TMP/example.toml" || die "could not fetch config/example.toml (ref $TAG)"

# --- 3. Service account and protected paths (idempotent) ---
if ! getent passwd vshm >/dev/null 2>&1; then
    useradd -r -m -d /home/vshm -s /usr/sbin/nologin vshm
    log "created system user 'vshm' (home /home/vshm)"
fi
VSHM_HOME="$(getent passwd vshm | cut -d: -f6)"
[ -n "$VSHM_HOME" ] || die "user 'vshm' has no home directory set"
if [ ! -d "$VSHM_HOME" ]; then
    case "$VSHM_HOME" in
        /home/?*|/var/lib/?*) install -d -o vshm -g vshm -m 0700 "$VSHM_HOME" ;;
        *) die "existing user 'vshm' has home '$VSHM_HOME', which does not exist and lies outside /home and /var/lib — create it manually (install -d -o vshm -g vshm -m 0700 '$VSHM_HOME') or set another home (usermod -d /home/vshm vshm), then re-run" ;;
    esac
elif [ "$(stat -c %U "$VSHM_HOME")" != "vshm" ]; then
    # The service must be able to write the Matrix credentials/crypto store under
    # $VSHM_HOME, so repair the ownership explicitly instead of refusing.
    warn "home '$VSHM_HOME' of user 'vshm' is owned by $(stat -c %U "$VSHM_HOME"), not vshm — chowning it to vshm:vshm so the service can write its Matrix state there"
    chown vshm:vshm "$VSHM_HOME"
fi
VSHM_GID="$(getent group vshm | cut -d: -f3)"
[ -n "$VSHM_GID" ] || die "group 'vshm' not found"

as_vshm() {
    if command -v runuser >/dev/null 2>&1; then
        ( cd / && runuser -u vshm -- env HOME="$VSHM_HOME" "$@" )
    else
        ( cd / && su -s /bin/sh vshm -c "HOME='$VSHM_HOME'; export HOME; $(printf '%q ' "$@")" )
    fi
}

install -d -o root -g vshm -m 0750 "$SECRETS_DIR"
FRESH_CONFIG=0
if [ -f "$CONFIG_DST" ]; then
    log "keeping existing $CONFIG_DST (not overwritten)"
else
    install -o root -g vshm -m 0640 "$TMP/example.toml" "$CONFIG_DST"
    FRESH_CONFIG=1
    log "installed example config as $CONFIG_DST (root:vshm 0640) — edit it before use"
fi

# --- 4. Ensure matrix-commander-rs is installed, runnable by vshm, and new enough ---
mcr_version() { as_vshm "$1" --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -n1 || true; }

install_mcr() {
    local json url dl="$TMP/mcr.download" found
    url="${MCR_URL:-}"
    if [ -z "$url" ]; then
        json="$(fetch "https://api.github.com/repos/$MCR_REPO/releases/latest" || true)"
        url="$(printf '%s\n' "$json" \
            | grep -oE '"browser_download_url"[[:space:]]*:[[:space:]]*"[^"]+"' | cut -d'"' -f4 \
            | grep -E 'x86_64.*linux' | grep -vE '\.(sha256|sha512|sig|asc|txt)$' | head -n1 || true)"
    fi
    [ -n "$url" ] || die "could not find an x86_64 Linux asset in the latest $MCR_REPO release — set MCR_URL=<asset url> and re-run"
    log "downloading matrix-commander-rs: $url"
    fetch "$url" -o "$dl" || die "could not download $url"
    check_sha "$dl" "${MCR_SHA256:-}" "matrix-commander-rs"
    if is_elf "$dl"; then
        found="$dl"
    else
        mkdir -p "$TMP/mcr"
        tar -xf "$dl" -C "$TMP/mcr" 2>/dev/null || die "matrix-commander-rs download is neither an ELF binary nor a tar archive"
        found="$(find "$TMP/mcr" -type f -name 'matrix-commander-rs' | head -n1)"
        [ -n "$found" ] && is_elf "$found" || die "no matrix-commander-rs binary found inside the downloaded archive"
    fi
    install -m 0755 "$found" "$MCR_DST"
    log "installed $MCR_DST"
}

MCR_BIN="$(command -v matrix-commander-rs 2>/dev/null || true)"
MCR_VER=""
[ -n "$MCR_BIN" ] && MCR_VER="$(mcr_version "$MCR_BIN")"
if [ -z "$MCR_BIN" ]; then
    log "matrix-commander-rs not found — installing"
    install_mcr; MCR_BIN="$MCR_DST"; MCR_VER="$(mcr_version "$MCR_BIN")"
elif [ -z "$MCR_VER" ]; then
    warn "existing $MCR_BIN is not runnable by user vshm — installing a system-wide copy"
    install_mcr; MCR_BIN="$MCR_DST"; MCR_VER="$(mcr_version "$MCR_BIN")"
elif ! ver_ge "$MCR_VER" "$MCR_MIN"; then
    warn "existing $MCR_BIN is $MCR_VER (< $MCR_MIN) — installing latest to $MCR_DST"
    install_mcr; MCR_BIN="$MCR_DST"; MCR_VER="$(mcr_version "$MCR_BIN")"
else
    log "matrix-commander-rs already present: $MCR_BIN"
fi
[ -n "$MCR_VER" ] || die "could not determine matrix-commander-rs version from $MCR_BIN (as user vshm)"
ver_ge "$MCR_VER" "$MCR_MIN" || die "matrix-commander-rs $MCR_VER is older than the required $MCR_MIN"
log "matrix-commander-rs version: $MCR_VER (vshm requires >= $MCR_MIN)"
case "$MCR_BIN" in
    /usr/local/bin/*|/usr/bin/*|/bin/*) ;;
    *) warn "$MCR_BIN is outside the standard system PATH — the vshm service may not find it" ;;
esac

# --- 5. Configure matrix-commander-rs for the vshm service user ---
CREDS="$VSHM_HOME/.local/share/matrix-commander-rs/credentials.json"
LOGIN_CMD="runuser -u vshm -- env HOME=$VSHM_HOME $MCR_BIN --login password"
if [ -f "$CREDS" ]; then
    log "Matrix credentials already present for vshm ($CREDS)"
else
    log "logging in to Matrix as vshm (matrix-commander-rs --login password)"
    if [ -t 0 ]; then
        as_vshm "$MCR_BIN" --login password || warn "login did not complete — run manually: $LOGIN_CMD"
    else
        warn "no terminal for interactive login — run manually: $LOGIN_CMD"
    fi
fi
ROOM_ID="$(sed -n 's/.*room_id[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$CONFIG_DST" | head -n1 || true)"
if [ -f "$CREDS" ] && [ -n "$ROOM_ID" ] && [ "$ROOM_ID" != "!roomid:matrix.org" ]; then
    if as_vshm "$MCR_BIN" --room-enable-encryption "$ROOM_ID" >/dev/null 2>&1; then
        log "E2EE enabled for room $ROOM_ID"
    else
        warn "could not enable encryption on $ROOM_ID (already encrypted, or the vshm account is not a member/lacks permission); vshm sends E2EE only"
    fi
fi

# --- 6. On upgrade: stop the service, then back up state (same host only) ---
UPGRADE=0
if [ -x "$BIN_DST" ]; then
    UPGRADE=1
    if systemctl is-active --quiet vshm; then
        systemctl stop vshm
        SERVICE_STOPPED=1
        log "stopped vshm.service for upgrade"
    fi
    if [ -d "$STATE_DIR" ]; then
        mkdir -p /var/backups
        install -d -o root -g root -m 0700 "$BACKUP_ROOT"
        cp -a "$STATE_DIR" "$BACKUP_ROOT/state-$(date +%F-%H%M%S)"
        log "backed up $STATE_DIR to $BACKUP_ROOT/ (never copy it to another host — it holds Matrix crypto state)"
        # prune: keep the newest $BACKUP_KEEP backups
        find "$BACKUP_ROOT" -mindepth 1 -maxdepth 1 -type d -name 'state-*' | sort \
            | head -n "-$BACKUP_KEEP" | xargs -r rm -rf --
    fi
fi

# --- 7. Install binary and unit ---
install -m 0755 "$BIN" "$BIN_DST"
install -m 0644 "$TMP/vshm.service" "$UNIT_DST"

# --- 7b. Local overrides: Matrix credentials in home, unprivileged ping ---
# The upstream unit sets ProtectHome=true (hides $VSHM_HOME) and
# ProtectSystem=strict (whole filesystem read-only). Expose only the vshm home
# and make exactly that path writable, so matrix-commander-rs can read/write
# its credentials and crypto store under
# $VSHM_HOME/.local/share/matrix-commander-rs; everything else stays
# hidden/read-only.
install -d -m 0755 "$DROPIN_DIR"
cat > "$DROPIN_DST" <<EOF
# Managed by install-vshm.sh — overwritten on every run.
[Service]
ProtectHome=tmpfs
BindPaths=$VSHM_HOME
ReadWritePaths=$VSHM_HOME
EOF
chmod 0644 "$DROPIN_DST"
log "installed drop-in $DROPIN_DST (ProtectHome=tmpfs, BindPaths=$VSHM_HOME, ReadWritePaths=$VSHM_HOME)"

# NoNewPrivileges=true makes ping's file capability (cap_net_raw) ineffective,
# and the sandbox is deliberately never weakened (no AmbientCapabilities), so
# unprivileged ICMP echo via net.ipv4.ping_group_range is the only way ping
# checks can pass under systemd. Applying it is therefore mandatory: fail the
# install instead of warning, and verify the effective range covers the vshm
# group end-to-end.
printf '# Managed by install-vshm.sh — allow unprivileged ping for group vshm\nnet.ipv4.ping_group_range = %s %s\n' \
    "$VSHM_GID" "$VSHM_GID" > "$SYSCTL_DST"
chmod 0644 "$SYSCTL_DST"
sysctl -q -p "$SYSCTL_DST" >/dev/null \
    || die "could not apply $SYSCTL_DST — without net.ipv4.ping_group_range covering group $VSHM_GID, ping checks fail under NoNewPrivileges=true; apply it manually (sysctl -w net.ipv4.ping_group_range=\"$VSHM_GID $VSHM_GID\") and re-run"
read -r PGR_MIN PGR_MAX <<< "$(sysctl -n net.ipv4.ping_group_range)"
{ [ "$PGR_MIN" -le "$VSHM_GID" ] && [ "$VSHM_GID" -le "$PGR_MAX" ]; } \
    || die "net.ipv4.ping_group_range is '$PGR_MIN $PGR_MAX' but must cover the vshm group $VSHM_GID — ping checks would fail under systemd"
log "set net.ipv4.ping_group_range = $VSHM_GID $VSHM_GID (effective range: $PGR_MIN $PGR_MAX) ($SYSCTL_DST)"

# A unit that fails verification must not be installed silently.
if command -v systemd-analyze >/dev/null 2>&1; then
    systemd-analyze verify "$UNIT_DST" \
        || die "systemd-analyze verify reported errors for $UNIT_DST (see above) — fix the unit and re-run instead of installing a broken service"
fi
systemctl daemon-reload
log "installed $BIN_DST and $UNIT_DST ($TAG)"

next_steps() {
    log "Next steps:"
    log "  1. edit $CONFIG_DST: host_name, room_id, [[checks]]"
    log "  2. add credential files to $SECRETS_DIR (root:vshm 0640; webdav/http INI uses [basic] username/password — password must be non-empty)"
    log "  3. if the Matrix login was skipped: $LOGIN_CMD"
    log "  4. optionally verify the vshm device from another session (interactive): runuser -u vshm -- env HOME=$VSHM_HOME $MCR_BIN --verify emoji"
    log "  5. check (always as user vshm, never as root):"
    log "       runuser -u vshm -- env HOME=$VSHM_HOME $BIN_DST validate-config"
    log "       runuser -u vshm -- env HOME=$VSHM_HOME $BIN_DST validate-matrix"
    log "       runuser -u vshm -- env HOME=$VSHM_HOME $BIN_DST test-matrix   (sends a real message)"
    log "  6. watch logs: journalctl -u vshm -f ; inspect state: runuser -u vshm -- env HOME=$VSHM_HOME $BIN_DST status"
}

# --- 8. Fresh install: stop here until the config has been edited ---
if [ "$FRESH_CONFIG" -eq 1 ]; then
    log "fresh install: the example config is in place but has NOT been edited, so the service was not enabled or started."
    next_steps
    log "After editing the config, re-run this script to validate, enable and start vshm."
    exit 0
fi

# --- 8b. Ensure the state dir exists and belongs to vshm (repairs root-owned files
#         left behind by earlier runs of vshm as root) ---
install -d -o vshm -g vshm -m 0700 "$STATE_DIR"
if find "$STATE_DIR" ! -user vshm -print -quit | grep -q .; then
    warn "found files in $STATE_DIR not owned by vshm — fixing ownership"
fi
chown -R vshm:vshm "$STATE_DIR"

# --- 9. Validate (as vshm, never as root), then enable and (re)start ---
as_vshm "$BIN_DST" validate-config || die "validate-config failed — fix $CONFIG_DST and re-run this script"
if as_vshm "$BIN_DST" validate-matrix; then
    log "Matrix transport validated"
else
    warn "validate-matrix failed — monitoring will run, but SENDING stays disabled until the vshm user's Matrix login validates"
fi
systemctl enable vshm
systemctl restart vshm
SERVICE_STOPPED=0
systemctl --no-pager --full status vshm || true
as_vshm "$BIN_DST" status || true

if [ "$UPGRADE" -eq 1 ]; then
    log "upgrade to $TAG finished."
else
    log "installation of $TAG finished."
fi
next_steps
