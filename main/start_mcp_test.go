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
			`"$MCP_BIN" "${MCP_UNFLAGS[@]}"`,
			`"$TRUMCP" -C -D ||`,
			`trap 'restore_tty; mcp_down; exit 130' INT TERM`,
			`env TRUSTANT_FROM_START="$MCP_FROM_START" bash ./run.sh`,
			`TRUSTANT_FROM_START="$MCP_FROM_START" bash ./run.sh || rc=$?`,
			`-v) OPEN_VSCODE=1; RUN_APP=0; SKIP_MCP=1; shift ;;`,
			`[[ "${TRUSTANT_SKIP_MCP:-}" == 1 ]] && return 0`,
			`warn "no MCP server has been registered (-v): add it with ./start.sh -m"`,
		},
		"../start.ps1": {
			`@('--up') + $script:McpFlags + @('--port', '8910')`,
			`} finally {`,
			`& $script:McpBin @cleanFlags`,
			`& $bin --clean`,
			`env "TRUSTANT_FROM_START=$fromStart" bash ./run.sh`,
			`TRUSTANT_SKIP_MCP=1 bash ./start.sh -m`,
			`Write-Warn 'no MCP server has been registered (-v): add it with .\start.ps1 -m'`,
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

// start.sh registers in Claude Code and Claude Desktop only, deregisters with
// -M, and -c<mem>[:<cpu>] saves the VM size read at creation (size.vm).
func TestStartScriptSizeAndAgents(t *testing.T) {
	data, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{
		`SIZE_FILE="$SUPPORT_DIR/size.vm"`,
		`SIZE_DEFAULT="8:4"`,
		"  -M)\n",
		"  -c*)\n",
		"cpus: ${VM_CPUS}\nmemory: \"${VM_MEMORY}GiB\"\n",
		"read_vm_size   # size.vm",
		`limactl edit --tty=false --memory "$VM_MEMORY" --cpus "$VM_CPUS" "$VM_NAME"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("start.sh must contain %q", want)
		}
	}
	for _, bad := range []string{"flags+=(-x)", "CODEX_HOME", "--clean"} {
		if strings.Contains(s, bad) {
			t.Errorf("start.sh must not contain %q", bad)
		}
	}
}

// Issue #290: a hostagent that outlives its instance keeps a second VM on the
// same IP, and :8910 then flaps from the host. start.sh kills them on a start,
// after -s and -k, and when a start is interrupted.
func TestStartScriptKillsStaleVMs(t *testing.T) {
	data, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if n := strings.Count(s, "\n  kill_stale_vms\n"); n != 3 {
		t.Errorf("kill_stale_vms called on %d of the 3 paths: -s, -k, interrupted start", n)
	}
	for _, want := range []string{
		"kill_stale_vms() {",
		`local pidfile="$LIMA_HOME/$VM_NAME/ha.pid"`,
		`index($0, "limactl hostagent") && index($0, f) && $1 != keep`,
		"ensure_source_submodules\nkill_stale_vms\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("start.sh: missing %q", want)
		}
	}
}
