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


# mcp.sh - build trumcp and register it in the agents on this host (or remove
# it). See spec/22-mcpserver.md. To test it with the Inspector: util/mcptest.sh.
set -euo pipefail
cd "$(dirname "$0")"

PORT=8910
BIN="$HOME/.local/bin/trumcp"

usage() {
  cat <<USAGE
Usage: ./mcp.sh [-p PORT] [-c] [-d] [-x] [-u]

  -c, --claude-code     build $BIN and register it in Claude Code
  -d, --claude-desktop  same, in Claude Desktop
  -x, --codex           same, in Codex
  -u, --unregister      deregister from all, or only from the ones given
  -p, --port PORT       Trustant port (default $PORT, the development server;
                        80 for the VM)
  -h, --help            this help

With no arguments it shows this help. To try trumcp in the MCP Inspector,
use ./util/mcptest.sh.
USAGE
}

need() {
  command -v "$1" >/dev/null 2>&1 || { echo "✗ $1 not found on PATH" >&2; exit 1; }
}

# Where start.sh writes current.ip; the same directory trumcp reads.
support_dir() {
  case "$(uname -s)" in
    Darwin) echo "$HOME/Library/Application Support/Trustant" ;;
    *) echo "${XDG_CONFIG_HOME:-$HOME/.config}/trustant" ;;
  esac
}

# Is a Trustant server answering on current.ip:PORT? Any HTTP answer counts.
check_reachable() {
  local file ip host
  file="$(support_dir)/current.ip"
  ip="$(tr -d '[:space:]' 2>/dev/null < "$file" || true)"
  host="trustant.miniops.me"
  test "$PORT" = 80 || host="$host:$PORT"
  if test -z "$ip" || ! curl -s -o /dev/null -m 5 -H "Host: $host" "http://$ip:$PORT/"; then
    echo "✗ Trustant is not reachable at ${ip:-<no $file>}:$PORT" >&2
    echo "  you need to start the server with ./start.sh in another terminal so the server is reachable, then run ./mcp.sh again" >&2
    exit 1
  fi
  echo "✓ Trustant is reachable at $ip:$PORT"
}

TARGETS=()
UNREGISTER=false
while test $# -gt 0; do
  case "$1" in
    -c|--claude-code|-d|--claude-desktop|-x|--codex) TARGETS+=("$1") ;;
    -u|--unregister) UNREGISTER=true ;;
    -p|--port)
      test $# -ge 2 || { echo "✗ $1 needs a port" >&2; exit 2; }
      PORT="$2"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "✗ unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
  shift
done

case "$PORT" in
  ''|*[!0-9]*) echo "✗ invalid port: $PORT" >&2; exit 2 ;;
esac

if ! $UNREGISTER && test ${#TARGETS[@]} -eq 0; then
  usage
  exit 0
fi

need go
if $UNREGISTER; then
  cd cmd/trumcp   # needs no installed binary
  exec go run . --clean ${TARGETS[@]+"${TARGETS[@]}"}
fi

need curl
check_reachable
mkdir -p "$(dirname "$BIN")"
(cd cmd/trumcp && go build -o "$BIN" .)
echo "✓ built $BIN"
PORT_ARGS=()
test "$PORT" = 80 || PORT_ARGS=(--port "$PORT")
"$BIN" "${TARGETS[@]}" ${PORT_ARGS[@]+"${PORT_ARGS[@]}"}
cat <<DONE
✓ MCP server installed. Please note, for it to work:
  1. the server must be started (./start.sh in another terminal)
  2. restart Claude Desktop, to be sure it picks up the MCP server
  3. start by asking to list the MCP apps, so you can add another one
DONE
