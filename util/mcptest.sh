#!/usr/bin/env bash
# Copyright 2025-2026 Nuvolaris Inc
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU Affero General Public License as published
# by the Free Software Foundation, either version 3 of the License, or
# (at your option) any later version.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
# GNU Affero General Public License for more details.
#
# You should have received a copy of the GNU Affero General Public License
# along with this program.  If not, see <https://www.gnu.org/licenses/>.


# mcptest.sh - try trumcp against the development Trustant (port 8910), from the
# host. See spec/22-mcpserver.md.
set -euo pipefail
cd "$(dirname "$0")/.."

PORT=8910
BIN="$HOME/.local/bin/trumcp"
UI_PORT="${CLIENT_PORT:-6274}"          # the Inspector page
PID_FILE="tmp/mcptest.pid"
INSPECTOR="@modelcontextprotocol/inspector@2.17.0"

usage() {
  cat <<USAGE
Usage: ./util/mcptest.sh [-u] [-c] [-d] [-x] | -k

  (no arguments)        open the MCP Inspector on trumcp --port $PORT, replacing a
                        running test; Ctrl-C stops it all
  -c, --claude-code     build $BIN and register it in Claude Code
  -d, --claude-desktop  same, in Claude Desktop
  -x, --codex           same, in Codex
  -u, --unregister      deregister from all, or only from the ones given
  -k, --kill            stop the running test
  -h, --help            this help
USAGE
}

need() {
  command -v "$1" >/dev/null 2>&1 || { echo "✗ $1 not found on PATH" >&2; exit 1; }
}

# pid and all its descendants: the Inspector starts trumcp through npx and go run.
tree() {
  local child
  echo "$1"
  for child in $(pgrep -P "$1" 2>/dev/null); do tree "$child"; done
}

is_inspector() {
  ps -p "$1" -o command= 2>/dev/null | grep -q inspector
}

# Stop the processes of a test, waiting for them to be gone.
kill_tree() {
  local pids i
  pids="$(tree "$1")"
  kill $pids 2>/dev/null || true
  for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
    kill -0 $pids 2>/dev/null || return 0
    sleep 0.2
  done
  kill -9 $pids 2>/dev/null || true
}

# Stop a running test: the saved pid, checked because pids are reused, else an
# Inspector left on its port. trumcp servers launched by agents are not touched.
stop_test() {
  local pid
  pid="$(cat "$PID_FILE" 2>/dev/null || true)"
  if test -z "$pid" || ! is_inspector "$pid"; then
    pid="$(lsof -nP -tiTCP:"$UI_PORT" -sTCP:LISTEN 2>/dev/null | head -1 || true)"
  fi
  rm -f "$PID_FILE"
  test -n "$pid" && is_inspector "$pid" || return 1
  kill_tree "$pid"
  echo "✓ stopped the running test (pid $pid)"
}

TARGETS=()
UNREGISTER=false
while test $# -gt 0; do
  case "$1" in
    -c|--claude-code|-d|--claude-desktop|-x|--codex) TARGETS+=("$1") ;;
    -u|--unregister) UNREGISTER=true ;;
    -k|--kill) stop_test || echo "no test running"; exit 0 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "✗ unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
  shift
done

need go
if $UNREGISTER; then
  cd cmd/trumcp   # needs no installed binary
  exec go run . --clean ${TARGETS[@]+"${TARGETS[@]}"}
fi
if test ${#TARGETS[@]} -gt 0; then
  mkdir -p "$(dirname "$BIN")"
  (cd cmd/trumcp && go build -o "$BIN" .)
  exec "$BIN" "${TARGETS[@]}" --port "$PORT"
fi

need npx
stop_test || true
mkdir -p tmp

CHILD=""
cleanup() {
  trap '' INT TERM HUP   # a second Ctrl-C must not leave it half done
  trap - EXIT
  test -n "$CHILD" && kill_tree "$CHILD"
  # A newer test that replaced this one owns the file now.
  test "$(cat "$PID_FILE" 2>/dev/null || true)" != "$CHILD" || rm -f "$PID_FILE"
  echo "✓ test stopped"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM HUP

# Job control gives the test its own process group, so Ctrl-C reaches only this
# script, which then stops all of it.
set -m
(cd cmd/trumcp && exec npx -y "$INSPECTOR" -- go run . --port "$PORT") </dev/null &
CHILD=$!
set +m
echo "$CHILD" > "$PID_FILE"
wait "$CHILD" || true
