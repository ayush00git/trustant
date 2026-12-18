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


# trumcp-build.sh GOOS GOARCH - build trumcp for the HOST, run INSIDE the VM
# (Lima or WSL `trudev`) or on a native Linux host, with the Go toolchain
# setup.sh installed. Hosts never need Go: start.sh / start.ps1 call this and
# copy the result out of dist/ (on the shared mount). Prints the binary path.
# See spec/22-mcpserver.md.
set -euo pipefail
cd "$(dirname "$0")/.."

GOOS_ARG="${1:?usage: trumcp-build.sh GOOS GOARCH}"
GOARCH_ARG="${2:?usage: trumcp-build.sh GOOS GOARCH}"

# Non-interactive shells do not read the rc files, so load g's toolchain here.
if [[ -s "$HOME/.g/env" ]]; then
  set +u
  # shellcheck disable=SC1090
  source "$HOME/.g/env"
  set -u
fi
export PATH="$HOME/.g/go/bin:$HOME/.g/bin:$PATH"
command -v go >/dev/null 2>&1 || { echo "✗ go not found in the VM (run setup.sh first)" >&2; exit 1; }

EXT=""
test "$GOOS_ARG" = windows && EXT=".exe"
OUT="$PWD/dist/trumcp-$GOOS_ARG-$GOARCH_ARG$EXT"
mkdir -p dist
(cd cmd/trumcp && CGO_ENABLED=0 GOOS="$GOOS_ARG" GOARCH="$GOARCH_ARG" go build -buildvcs=false -o "$OUT" .) >&2
echo "$OUT"
