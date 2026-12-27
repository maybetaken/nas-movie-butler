#!/usr/bin/env bash
# Runs the family web app in one slim container. Two ways to reach Xunlei:
#   * UGREEN_BASE_URL set: talk directly to the Xunlei app inside UGOS Pro
#     (one process, no xunlei-api sidecar, no privileges).
#   * XUNLEI_BASE_URL set: start the loopback xunlei-api adapter for any other
#     Synology-style Xunlei web UI, then start the web app.
# The NAS's own Xunlei does all downloading. Nothing here needs privileged
# mode or special Linux capabilities.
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
  use_opt UGREEN_BASE_URL ugreen_base_url
  use_opt UGREEN_RAW_KEY ugreen_raw_key
  use_opt UGREEN_PAN_AUTH ugreen_pan_auth
  use_opt XUNLEI_BASE_URL xunlei_base_url
  use_opt XUNLEI_USERNAME xunlei_username
  use_opt XUNLEI_PASSWORD xunlei_password
  use_opt XUNLEI_DEFAULT_DIR xunlei_default_dir
  use_opt HEIMA_BASE_URL heima_base_url
  use_opt MIN_SPEED_KBPS min_speed_kbps
  use_opt MAX_ATTEMPTS max_attempts
  use_opt XUNLEI_MAX_ACTIVE_TASKS xunlei_max_active_tasks
  use_opt SPEED_GRACE_SECONDS speed_grace_seconds
  use_opt SLOW_WINDOW_SECONDS slow_window_seconds
fi

UGREEN_BASE_URL="${UGREEN_BASE_URL:-}"
XUNLEI_BASE_URL="${XUNLEI_BASE_URL:-}"

if [ -n "$UGREEN_BASE_URL" ]; then
  case "$UGREEN_BASE_URL" in http://*|https://*) ;; *) die "UGREEN_BASE_URL 必须以 http:// 或 https:// 开头" ;; esac
  export XUNLEI_FLAVOR=ugreen
  export UGREEN_BASE_URL UGREEN_RAW_KEY="${UGREEN_RAW_KEY:-}" UGREEN_PAN_AUTH="${UGREEN_PAN_AUTH:-}" UGREEN_DEVICE_SPACE="${UGREEN_DEVICE_SPACE:-DEVICESPACE:1000}"
  if [ -z "${UGREEN_RAW_URL:-}" ] && [ -z "$UGREEN_PAN_AUTH" ] && [ -z "$UGREEN_RAW_KEY" ]; then
    log "WARNING: UGREEN_RAW_KEY 为空；如果 NAS 的 raw 入口没有设置密钥头可以继续，否则请填写 ugreen_raw_key"
  fi
  if [ -z "${XUNLEI_ADMIN_URL:-}" ]; then
    origin="$(printf '%s' "$UGREEN_BASE_URL" | sed -E 's#^(https?://[^/]+).*#\1/#')"
    XUNLEI_ADMIN_URL="${origin:-$UGREEN_BASE_URL}"
  fi
  export XUNLEI_ADMIN_URL
  MODE=ugreen
elif [ -n "$XUNLEI_BASE_URL" ]; then
  case "$XUNLEI_BASE_URL" in http://*|https://*) ;; *) die "XUNLEI_BASE_URL 必须以 http:// 或 https:// 开头" ;; esac
  export XUNLEI_FLAVOR=xunlei-api
  export XUNLEI_BASE_URL
  export XUNLEI_ADMIN_URL="${XUNLEI_ADMIN_URL:-$XUNLEI_BASE_URL}"
  MODE=sidecar
else
  die "未配置迅雷地址：绿联 NAS 请设置 UGREEN_BASE_URL（例如 http://NAS_IP:9999/ugreen/v1/thunder）；其他 NAS 请设置 XUNLEI_BASE_URL"
fi

mkdir -p /data/app
[ "$MODE" = "sidecar" ] && mkdir -p /data/xunlei-api

export TZ="${TZ:-Asia/Shanghai}"
export APP_DATA_DIR=/data/app
export APP_VERSION="${APP_VERSION:-0.2.0}"
export XUNLEI_ADMIN_PORT="${XUNLEI_ADMIN_PORT:-2345}"
export XUNLEI_DEFAULT_DIR="${XUNLEI_DEFAULT_DIR:-}"

PIDS=""
if [ "$MODE" = "sidecar" ]; then
  KEY_FILE=/data/app/xunlei-api.key
  if [ -z "${XUNLEI_API_KEY:-}" ]; then
    if [ ! -s "$KEY_FILE" ]; then
      ( umask 077; od -An -N32 -tx1 /dev/urandom | tr -d ' \n' > "$KEY_FILE" )
    fi
    XUNLEI_API_KEY="$(cat "$KEY_FILE")"
  fi
  export XUNLEI_API_KEY
  [ "${#XUNLEI_API_KEY}" -ge 32 ] || die "XUNLEI_API_KEY must be at least 32 characters"

  log "starting xunlei-api (loopback :18080 -> ${XUNLEI_BASE_URL})"
  XUNLEI_BASE_URL="$XUNLEI_BASE_URL" \
  XUNLEI_USERNAME="${XUNLEI_USERNAME:-}" \
  XUNLEI_PASSWORD="${XUNLEI_PASSWORD:-}" \
  LISTEN_ADDR="127.0.0.1:18080" \
  DATA_DIR="/data/xunlei-api" \
  API_KEY="$XUNLEI_API_KEY" \
  DEFAULT_DESTINATION_PATH="$XUNLEI_DEFAULT_DIR" \
  UPSTREAM_TIMEOUT="45s" \
  OPERATION_TIMEOUT="2m" \
  /app/bin/xunlei-api &
  PIDS="$PIDS $!"
  export XUNLEI_API_URL="http://127.0.0.1:18080"
else
  log "starting in UGREEN mode (direct to $UGREEN_BASE_URL)"
  unset XUNLEI_API_URL XUNLEI_API_KEY 2>/dev/null || true
fi

log "starting nas-movie-butler (web app on :8080)"
LISTEN_ADDR=":8080" /app/bin/nas-movie-butler &
PIDS="$PIDS $!"
PIDS="${PIDS# }"

STOPPING=0
stop_children() {
  [ "$STOPPING" = "1" ] && return 0
  STOPPING=1
  log "stopping services"
  kill -TERM $PIDS 2>/dev/null || true
}
trap 'stop_children' TERM INT

set +e
wait -n $PIDS
STATUS=$?
set -e
log "a service exited (status=$STATUS); stopping the container"
stop_children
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
