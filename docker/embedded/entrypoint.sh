#!/usr/bin/env bash
# Starts all three processes inside one container:
#   1. xlp        - the Xunlei download engine and its admin dashboard (port 2345)
#   2. xunlei-api - a loopback-only HTTP adapter for Xunlei (127.0.0.1:18080)
#   3. movie-butler - the family-friendly web app (port 8080)
set -Eeuo pipefail

log() { echo "[entrypoint] $(date '+%Y-%m-%d %H:%M:%S') $*"; }
die() { log "ERROR: $*"; exit 1; }

# ---------- Home Assistant add-on options (/data/options.json) ----------
opt() {
  local key="$1"
  jq -r --arg k "$key" 'if has($k) and .[$k] != null then .[$k] | tostring else "" end' /data/options.json 2>/dev/null || true
}
use_opt() {
  local env_name="$1" key="$2" current="${!1:-}" value=""
  if [ -z "$current" ]; then
    value="$(opt "$key")"
    if [ -n "$value" ]; then
      export "$env_name=$value"
    fi
  fi
}

if [ -f /data/options.json ]; then
  log "loading add-on options from /data/options.json"
  use_opt DOWNLOAD_MODE download_mode
  use_opt SHARE_SUBDIR share_subdir
  use_opt NAS_SMB_HOST nas_smb_host
  use_opt NAS_SMB_SHARE nas_smb_share
  use_opt NAS_SMB_SUBDIR nas_smb_subdir
  use_opt NAS_SMB_USER nas_smb_user
  use_opt NAS_SMB_PASS nas_smb_pass
  use_opt NAS_SMB_VERSION nas_smb_version
  use_opt HEIMA_BASE_URL heima_base_url
  use_opt MIN_SPEED_KBPS min_speed_kbps
  use_opt MAX_ATTEMPTS max_attempts
  use_opt SPEED_GRACE_SECONDS speed_grace_seconds
  use_opt SLOW_WINDOW_SECONDS slow_window_seconds
  use_opt FOLLOW_INTERVAL_MINUTES follow_interval_minutes
  use_opt FOLLOW_RETRY_MINUTES follow_retry_minutes
  use_opt XUNLEI_DEFAULT_DIR xunlei_default_dir
  use_opt XUNLEI_DASHBOARD_PASSWORD xunlei_admin_password
fi

export DOWNLOAD_MODE="${DOWNLOAD_MODE:-direct}"
export SHARE_SUBDIR="${SHARE_SUBDIR:-movies}"
export NAS_SMB_VERSION="${NAS_SMB_VERSION:-3.0}"

# ---------- persistent directories ----------
mkdir -p /data/app /data/xunlei /data/xunlei-api
mkdir -p /xunlei/data /xunlei/downloads /xunlei/var/packages/pan-xunlei-com /mnt/nas-share

# xlp insists its data directory lives under /xunlei (its chroot root).
if ! mountpoint -q /xunlei/data; then
  mount --bind /data/xunlei /xunlei/data
fi
# The extracted Xunlei package and its Unix socket intentionally stay in the
# container layer: re-extracting takes a few seconds and some bind mounts
# (notably Docker Desktop's) cannot host Unix domain sockets.

# ---------- download destination ----------
safe_subdir() {
  local sub="${1:-}"
  sub="${sub#/}"
  sub="${sub%/}"
  case "/$sub/" in
    *"/../"*) die "subdirectory must not contain '..'" ;;
  esac
  printf '%s' "$sub"
}

case "$DOWNLOAD_MODE" in
  direct)
    log "downloads go to the container's /xunlei/downloads mount"
    ;;
  share)
    sub="$(safe_subdir "$SHARE_SUBDIR")"
    src="/share"
    [ -n "$sub" ] && src="/share/$sub"
    mkdir -p "$src" /xunlei/downloads
    if ! mountpoint -q /xunlei/downloads; then
      mount --bind "$src" /xunlei/downloads
    fi
    log "downloads saved to Home Assistant share: $src"
    ;;
  smb)
    [ -n "${NAS_SMB_HOST:-}" ] || die "download_mode=smb requires nas_smb_host"
    [ -n "${NAS_SMB_SHARE:-}" ] || die "download_mode=smb requires nas_smb_share"
    sub="$(safe_subdir "${NAS_SMB_SUBDIR:-}")"
    cred="/run/nas-smb.credentials"
    ( umask 077; {
        printf 'username=%s\n' "${NAS_SMB_USER:-}"
        printf 'password=%s\n' "${NAS_SMB_PASS:-}"
        [ -n "${NAS_SMB_DOMAIN:-}" ] && printf 'domain=%s\n' "$NAS_SMB_DOMAIN"
      } > "$cred" )
    if ! mountpoint -q /mnt/nas-share; then
      log "mounting SMB share //${NAS_SMB_HOST}/${NAS_SMB_SHARE}"
      mount -t cifs "//${NAS_SMB_HOST}/${NAS_SMB_SHARE}" /mnt/nas-share \
        -o "credentials=$cred,iocharset=utf8,uid=0,gid=0,file_mode=0777,dir_mode=0777,noperm,vers=${NAS_SMB_VERSION}" \
        || die "cannot mount SMB share //${NAS_SMB_HOST}/${NAS_SMB_SHARE}"
    fi
    src="/mnt/nas-share"
    if [ -n "$sub" ]; then
      src="/mnt/nas-share/$sub"
      mkdir -p "$src"
    fi
    if ! mountpoint -q /xunlei/downloads; then
      mount --bind "$src" /xunlei/downloads
    fi
    log "downloads saved to SMB share path: //${NAS_SMB_HOST}/${NAS_SMB_SHARE}/${sub}"
    ;;
  *)
    die "unsupported download_mode: $DOWNLOAD_MODE (use direct, share or smb)"
    ;;
esac

# ---------- internal API key ----------
KEY_FILE=/data/app/xunlei-api.key
if [ -z "${XUNLEI_API_KEY:-}" ]; then
  if [ ! -s "$KEY_FILE" ]; then
    ( umask 077; od -An -N32 -tx1 /dev/urandom | tr -d ' \n' > "$KEY_FILE" )
  fi
  XUNLEI_API_KEY="$(cat "$KEY_FILE")"
fi
export XUNLEI_API_KEY
[ "${#XUNLEI_API_KEY}" -ge 32 ] || die "XUNLEI_API_KEY must be at least 32 characters"

# ---------- dashboard authentication (optional) ----------
if [ -n "${XUNLEI_DASHBOARD_PASSWORD:-}" ]; then
  export XL_DASHBOARD_USERNAME="${XL_DASHBOARD_USERNAME:-admin}"
  export XL_DASHBOARD_PASSWORD
  export XUNLEI_USERNAME="${XUNLEI_USERNAME:-$XL_DASHBOARD_USERNAME}"
  export XUNLEI_PASSWORD="${XUNLEI_PASSWORD:-$XUNLEI_DASHBOARD_PASSWORD}"
fi

# ---------- shared environment ----------
export TZ="${TZ:-Asia/Shanghai}"
export XL_ROOT=/xunlei
export XL_DIR_DOWNLOAD=/xunlei/downloads
export XL_DIR_DATA=/xunlei/data
export XL_DASHBOARD_PORT="${XL_DASHBOARD_PORT:-2345}"
export XL_PREVENT_UPDATE=true
export XL_UID=0
export XL_GID=0
export XL_DEBUG="${XL_DEBUG:-false}"

export XUNLEI_ADMIN_PORT="${XL_DASHBOARD_PORT}"
export XUNLEI_DEFAULT_DIR="${XUNLEI_DEFAULT_DIR:-}"
export APP_DATA_DIR=/data/app
export APP_VERSION="${APP_VERSION:-0.1.0}"
export XUNLEI_API_URL="http://127.0.0.1:18080"

log "starting xlp (Xunlei engine + dashboard on :${XL_DASHBOARD_PORT})"
/app/bin/xlp &
XLP_PID=$!

log "starting xunlei-api (loopback :18080)"
XUNLEI_BASE_URL="http://127.0.0.1:${XL_DASHBOARD_PORT}" \
LISTEN_ADDR="127.0.0.1:18080" \
DATA_DIR="/data/xunlei-api" \
API_KEY="$XUNLEI_API_KEY" \
DEFAULT_DESTINATION_PATH="$XUNLEI_DEFAULT_DIR" \
UPSTREAM_TIMEOUT="45s" \
OPERATION_TIMEOUT="2m" \
/app/bin/xunlei-api &
API_PID=$!

log "starting nas-movie-butler (web app on :8080)"
LISTEN_ADDR=":8080" \
XUNLEI_API_URL="http://127.0.0.1:18080" \
XUNLEI_API_KEY="$XUNLEI_API_KEY" \
/app/bin/nas-movie-butler &
APP_PID=$!

PIDS="$XLP_PID $API_PID $APP_PID"
STOPPING=0
stop_children() {
  [ "$STOPPING" = "1" ] && return 0
  STOPPING=1
  log "stopping services"
  kill -TERM $PIDS 2>/dev/null || true
}
trap 'stop_children' TERM INT

set +e
wait -n $XLP_PID $API_PID $APP_PID
STATUS=$?
set -e
log "one of the services exited (status=$STATUS); stopping the container"
stop_children
# Give children a moment to flush state before tini finishes.
for _ in $(seq 1 40); do
  alive=0
  for pid in $PIDS; do
    if kill -0 "$pid" 2>/dev/null; then alive=1; fi
  done
  [ "$alive" = "0" ] && break
  sleep 0.25
done
for pid in $PIDS; do
  kill -KILL "$pid" 2>/dev/null || true
done
wait 2>/dev/null || true
exit "$STATUS"
