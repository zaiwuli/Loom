#!/bin/sh
set -eu

DATA_DIR="${LOOM_DATA_DIR:-/data}"
PUID="${PUID:-1000}"
PGID="${PGID:-1000}"

if [ "$(id -u)" = "0" ] && [ "$PUID" != "0" ]; then
  mkdir -p "$DATA_DIR"
  chown -R "${PUID}:${PGID}" "$DATA_DIR" 2>/dev/null || true
  exec su-exec "${PUID}:${PGID}" /usr/local/bin/loom "$@"
fi

exec /usr/local/bin/loom "$@"
