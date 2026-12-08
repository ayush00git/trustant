// Copyright 2025-2026 Nuvolaris Inc
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package main

import (
	"os"
	"strings"
	"testing"
)

// Issue #281: a default start registers the MCP server only once the server is
// up (trumcp --up, next to run.sh) and removes it when run.sh ends.
func TestStartScriptsOwnMCPRegistrationLifetime(t *testing.T) {
	for file, wants := range map[string][]string{
		"../start.sh": {
			`"$MCP_BIN" --up "${MCP_FLAGS[@]}" --port 8910 &`,
			`"$MCP_BIN" --clean "${MCP_FLAGS[@]}"`,
			`trap 'restore_tty; mcp_down; exit 130' INT TERM`,
			`env TRUSTANT_FROM_START="$MCP_FROM_START" bash ./run.sh`,
			`TRUSTANT_FROM_START="$MCP_FROM_START" bash ./run.sh || rc=$?`,
		},
		"../start.ps1": {
			`@('--up') + $script:McpFlags + @('--port', '8910')`,
			`} finally {`,
			`& $script:McpBin --clean @cleanFlags`,
			`env "TRUSTANT_FROM_START=$fromStart" bash ./run.sh`,
			`TRUSTANT_SKIP_MCP=1 bash ./start.sh -n`,
		},
		"../run.sh": {`if [[ "${TRUSTANT_FROM_START:-}" != 1 ]]; then`},
	} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s: missing %q", file, want)
			}
		}
	}
}
