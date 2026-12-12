#!/bin/sh
set -eu

DATA_DIR="${LOOM_DATA_DIR:-/data}"
WORK_DIR="${LOOM_WORK_DIR:-/loom/.loom-work}"
PUID="${PUID:-1000}"
PGID="${PGID:-1000}"

# Prepare the shared work/handoff directory when the media volume is mounted.
# Sorter looks for <work>/.loom-handoff at startup, so it must exist before
# the first manifest is written.
if [ -d "$(dirname "$WORK_DIR")" ]; then
  mkdir -p "$WORK_DIR/.loom-handoff" 2>/dev/null || true
fi

if [ "$(id -u)" = "0" ] && [ "$PUID" != "0" ]; then
  mkdir -p "$DATA_DIR" "$DATA_DIR/handoff"
  chown "${PUID}:${PGID}" "$DATA_DIR" "$DATA_DIR/handoff" 2>/dev/null || echo "warn: chown $DATA_DIR failed" >&2
  for f in "$DATA_DIR"/loom.db "$DATA_DIR"/loom.db-wal "$DATA_DIR"/loom.db-shm "$DATA_DIR"/secret.key; do
    [ -e "$f" ] && chown "${PUID}:${PGID}" "$f" 2>/dev/null || true
  done
  if [ -d "$WORK_DIR" ]; then
    chown "${PUID}:${PGID}" "$WORK_DIR" "$WORK_DIR/.loom-handoff" 2>/dev/null || true
  fi
  exec su-exec "${PUID}:${PGID}" /usr/local/bin/loom "$@"
fi

exec /usr/local/bin/loom "$@"
