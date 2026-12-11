#!/bin/sh
set -eu

DATA_DIR="${LOOM_DATA_DIR:-/data}"
PUID="${PUID:-1000}"
PGID="${PGID:-1000}"

if [ "$(id -u)" = "0" ] && [ "$PUID" != "0" ]; then
  mkdir -p "$DATA_DIR" "$DATA_DIR/handoff"
  chown "${PUID}:${PGID}" "$DATA_DIR" "$DATA_DIR/handoff" 2>/dev/null || echo "warn: chown $DATA_DIR failed" >&2
  for f in "$DATA_DIR"/loom.db "$DATA_DIR"/loom.db-wal "$DATA_DIR"/loom.db-shm "$DATA_DIR"/secret.key; do
    [ -e "$f" ] && chown "${PUID}:${PGID}" "$f" 2>/dev/null || true
  done
  exec su-exec "${PUID}:${PGID}" /usr/local/bin/loom "$@"
fi

exec /usr/local/bin/loom "$@"
