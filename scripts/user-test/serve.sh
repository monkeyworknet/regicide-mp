#!/usr/bin/env bash
# Disposable server for the user-test campaign. One server for all agents; the parent
# starts it, agents never touch it.
#
#   ./scripts/user-test/serve.sh start
#   ./scripts/user-test/serve.sh status
#   ./scripts/user-test/serve.sh stop
#
# Environment: PORT (8399), ADDR (127.0.0.1:$PORT), DATA_DIR (/tmp/p3-user-data),
# PIDFILE (/tmp/p3-user.pid), LOG (/tmp/p3-user.log), BIN (./bin/regicide).
set -uo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"
export GO111MODULE=off GOPATH="$ROOT"

PORT=${PORT:-8399}
ADDR=${ADDR:-127.0.0.1:$PORT}
DATA_DIR=${DATA_DIR:-/tmp/p3-user-data}
PIDFILE=${PIDFILE:-/tmp/p3-user.pid}
LOG=${LOG:-/tmp/p3-user.log}
BIN=${BIN:-$ROOT/bin/regicide}

alive() { [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE")" 2>/dev/null; }

start() {
  if alive; then
    echo "already running: pid $(cat "$PIDFILE") — stop it first"
    return 1
  fi
  if curl -fsS --max-time 1 "http://$ADDR/api/health" >/dev/null 2>&1; then
    echo "port $ADDR already answers /api/health — another server is there"
    return 1
  fi
  echo "building $BIN"
  if ! go build -o "$BIN" regicide/cmd/regicide; then
    echo "build failed" >&2
    return 1
  fi
  # The start used to wipe the data dir, and with it every replay from the last run.
  # Replays are the bot-analysis corpus; keep them outside the disposable directory.
  if [ -d "$DATA_DIR/replays" ] && [ -n "$(ls -A "$DATA_DIR/replays" 2>/dev/null)" ]; then
    local dest="${CORPUS_DIR:-$ROOT/../corpus}/$(date -u +%Y%m%dT%H%M%SZ)"
    mkdir -p "$dest"
    cp "$DATA_DIR"/replays/*.jsonl "$dest"/ 2>/dev/null || true
    echo "archived $(find "$dest" -name '*.jsonl' | wc -l) replay(s) to ${dest#"$ROOT/"}"
  fi
  rm -rf "$DATA_DIR"
  mkdir -p "$DATA_DIR"
  nohup "$BIN" -addr "$ADDR" -data "$DATA_DIR" >"$LOG" 2>&1 &
  local pid=$!
  echo "$pid" >"$PIDFILE"
  for _ in $(seq 1 100); do
    if curl -fsS --max-time 1 "http://$ADDR/api/health" >/dev/null 2>&1; then
      echo "started pid $pid on $ADDR (data $DATA_DIR, log $LOG)"
      curl -fsS "http://$ADDR/api/health"; echo
      return 0
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
      echo "server died; see $LOG" >&2
      tail -20 "$LOG" >&2
      return 1
    fi
    sleep 0.1
  done
  echo "server did not answer /api/health; see $LOG" >&2
  return 1
}

stop() {
  if ! alive; then
    echo "not running"
    rm -f "$PIDFILE"
    return 0
  fi
  local pid
  pid=$(cat "$PIDFILE")
  kill "$pid" 2>/dev/null
  for _ in $(seq 1 50); do
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.1
  done
  kill -9 "$pid" 2>/dev/null
  rm -f "$PIDFILE"
  echo "stopped pid $pid"
}

status() {
  if ! alive; then
    echo "not running"
    return 1
  fi
  local health
  health=$(curl -fsS --max-time 2 "http://$ADDR/api/health" 2>/dev/null) || {
    echo "pid $(cat "$PIDFILE") is alive but /api/health does not answer"
    return 1
  }
  echo "running pid $(cat "$PIDFILE") on $ADDR: $health"
}

case "${1:-}" in
  start) start ;;
  stop) stop ;;
  status) status ;;
  *) echo "usage: $0 start|stop|status" >&2; exit 1 ;;
esac
