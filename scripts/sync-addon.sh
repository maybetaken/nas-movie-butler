#!/usr/bin/env bash
# Copies the runtime sources into the Home Assistant add-on directory.
# Run this after changing app/, docker/entrypoint.sh, Dockerfile or third_party/xunlei-api/.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
ADDON="$ROOT/ha-addon/nas_movie_butler"

mkdir -p "$ADDON"
rm -rf "$ADDON/app" "$ADDON/third_party" "$ADDON/docker"
cp -R "$ROOT/app" "$ADDON/app"
mkdir -p "$ADDON/third_party"
cp -R "$ROOT/third_party/xunlei-api" "$ADDON/third_party/xunlei-api"
mkdir -p "$ADDON/docker"
cp "$ROOT/docker/entrypoint.sh" "$ADDON/docker/entrypoint.sh"
cp "$ROOT/Dockerfile" "$ADDON/Dockerfile"
find "$ADDON" -name '.DS_Store' -delete
echo "synced to $ADDON"
