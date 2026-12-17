#!/bin/bash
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

#
# uninstall.sh — remove Trustant from this machine (see spec/uninstall.md):
#   1. ask for confirmation (type "yes"; -y skips the question)
#   2. ./start.sh -k   stop and delete the VM (macOS); on native Linux instead
#      purge the truserverless package and delete ~/.ops and ~/.local/bin/ops
#   3. ./start.sh -c   unregister the MCP server from the agents
#   4. delete ~/.local/bin/trumcp
#   5. delete this folder — including workspace/ and workbench/, YOUR APPS
# A failing step is reported and the script goes on: a half-installed setup
# must still be removable. On Windows use .\uninstall.ps1.

cd "$(dirname "${BASH_SOURCE[0]}")" || exit 1
HERE="$(pwd -P)"

case "${1:-}" in
  ''|-y) ;;
  *) echo "Usage: ./uninstall.sh [-y]    (-y: do not ask for confirmation)"; exit 1 ;;
esac

# It ends with an rm -rf of this folder: refuse anything that is not a checkout.
if [[ ! -f "$HERE/start.sh" || ! -d "$HERE/main" || "$HERE" == / || "$HERE" == "$HOME" ]]; then
  echo "ERROR: $HERE is not a Trustant folder - nothing was removed"
  exit 1
fi

VM="the Trustant virtual machine"
[[ "$(uname -s)" == Darwin ]] || VM="the Trustant Serverless package (truserverless), $HOME/.ops and $HOME/.local/bin/ops"
cat <<EOF
This removes Trustant from this machine:
  - $VM
  - the Trustant MCP server from Claude Code, Claude Desktop and Codex
  - $HOME/.local/bin/trumcp
  - the folder $HERE
    INCLUDING workspace/ and workbench/: ALL YOUR APPS ARE DELETED
EOF
if [[ "${1:-}" != -y ]]; then
  printf 'Type yes to confirm: '
  answer=""
  { read -r answer </dev/tty; } 2>/dev/null || true
  if [[ "$answer" != yes ]]; then
    echo "Aborted - nothing was removed"
    exit 1
  fi
fi

if [[ "$(uname -s)" == Darwin ]]; then
  echo "--- Removing the virtual machine (./start.sh -k) ---"
  ./start.sh -k || echo "WARNING: ./start.sh -k failed - going on"
else
  echo "--- Removing the Trustant Serverless package, ~/.ops and ~/.local/bin/ops (ollama is left installed) ---"
  sudo env DEBIAN_FRONTEND=noninteractive apt-get purge -y truserverless || echo "WARNING: could not purge truserverless - going on"
  rm -rf "$HOME/.ops" "$HOME/.local/bin/ops"
fi

echo "--- Removing the MCP server (./start.sh -c) ---"
./start.sh -c || echo "WARNING: ./start.sh -c failed - going on"
rm -f "$HOME/.local/bin/trumcp"

echo "--- Removing $HERE ---"
cd "$(dirname "$HERE")" || exit 1
if ! rm -rf "$HERE"; then
  echo "ERROR: could not remove all of $HERE - remove it yourself: sudo rm -rf $HERE"
  exit 1
fi
echo "Trustant has been uninstalled. Restart Claude Code, Claude Desktop or Codex to drop the MCP server."
