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
			`"$MCP_BIN" "${MCP_UNFLAGS[@]}" --local >`, // ^C keeps a cloud Trustant (#371)
			`"$TRUMCP" -C -D ||`,
			`trap 'restore_tty; mcp_down; proxy_down; stop_vm_end; exit 130' INT TERM`,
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
			`$_.ToUpper() }) + '--local'`,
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
// same IP, and :8910 then flaps from the host. start.sh kills them wherever it
// stops a VM (stop_vm, -s, -k, an interrupted boot) and, since issue #361, not
// at every start.
func TestStartScriptKillsStaleVMs(t *testing.T) {
	data, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if n := strings.Count(s, "\n  kill_stale_vms\n"); n != 4 {
		t.Errorf("kill_stale_vms called on %d of the 4 paths: stop_vm, -s, -k, interrupted start", n)
	}
	if strings.Contains(s, "\nkill_stale_vms\n") {
		t.Error("kill_stale_vms must not run at every start (issue #361)")
	}
	for _, want := range []string{
		"kill_stale_vms() {",
		`local pidfile="$LIMA_HOME/$VM_NAME/ha.pid"`,
		`index($0, "limactl hostagent") && index($0, f) && $1 != keep`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("start.sh: missing %q", want)
		}
	}
}

// Issue #361: nothing in the VM rewrites hosts or changes its network for the
// host any more; `trumcp --proxy` runs on the host next to run.sh instead.
func TestStartScriptProxyIsTrumcp(t *testing.T) {
	data, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, gone := range []string{
		"ensure_tls_san", "tls-san", "apply_reverse_proxy", "apihost-proxy",
		"ensure_openserverless_proxy", "proxy.sh", "99-trustant.yaml", "netplan apply",
		"nip.io:8080",
	} {
		if strings.Contains(s, gone) {
			t.Errorf("start.sh must not contain %q", gone)
		}
	}
	for _, want := range []string{
		`"$PROXY_BIN" --proxy --port 8910 &`,
		"  proxy_up\n  mcp_up\n  browser_up\n",
		"  browser_down\n  mcp_down\n  proxy_down\n  stop_vm_end\n",
		"trap 'restore_tty; stop_vm_run; browser_down; mcp_down; proxy_down; stop_vm_end; exit 130' INT TERM",
		`if ! $NATIVE_LINUX && [[ "$RUN_APP" == 1 ]]; then PROXY_BIN="$bin"; fi`,
		`if [[ -n "$PROXY_PID" ]]; then ip=127.0.0.1; fi`,
		"portForwards:\n  - guestPort: 8910\n    ignore: true\n",
		`APIHOST="http://miniops.me"`,
		`eval "iptables -D ${rule#-A }"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("start.sh: missing %q", want)
		}
	}
	// The native path runs no proxy: its run.sh block has none.
	native := s[strings.Index(s, "finish_native() {"):]
	native = native[:strings.Index(native, "\n}\n")]
	if strings.Contains(native, "proxy_up") {
		t.Error("finish_native must not start the proxy")
	}
}

// Issue #361: the cloud-init lines of the guest's serial console are shown
// while `limactl start` waits, and the follower ends with it.
func TestStartScriptShowsCloudInit(t *testing.T) {
	data, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{
		"  cloudinit_up\n  limactl start \"$@\" || rc=$?\n  cloudinit_down\n",
		"  trap - INT TERM\n  cloudinit_down\n",
		`tail -n "$from" -F "$dir/serial.log" "$dir/serialv.log" 2>/dev/null`,
		"grep --line-buffered -a 'cloud-init'",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("start.sh: missing %q", want)
		}
	}
}

// The Lima config is an unquoted heredoc: a backtick or $( in it, even in a
// YAML comment, runs a command at every VM creation (it once ran trumcp).
func TestStartScriptLimaConfigRunsNothing(t *testing.T) {
	data, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	at := strings.Index(s, `cat >"$LIMA_CONFIG" <<YAML`)
	if at < 0 {
		t.Fatal("Lima config heredoc not found")
	}
	body := s[at:]
	body = body[:strings.Index(body, "\nYAML\n")]
	if strings.ContainsAny(body, "`") || strings.Contains(body, "$(") {
		t.Errorf("command substitution in the Lima config heredoc:\n%s", body)
	}
}

// Issue #361: trumcp is built and installed before anything can skip it (-v,
// no agent config): only the registration depends on those.
func TestStartScriptAlwaysBuildsTrumcp(t *testing.T) {
	data, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	body := s[strings.Index(s, "ensure_mcp() {"):]
	build, skip, none := strings.Index(body, "if ! install_trumcp;"), strings.Index(body, `"$SKIP_MCP" == 1`), strings.Index(body, "no agent config found")
	if build < 0 || skip < build || none < build {
		t.Errorf("ensure_mcp must build trumcp before the -v and no-agent returns (build=%d skip=%d none=%d)", build, skip, none)
	}
	_, install, _ := strings.Cut(s, "\ninstall_trumcp() {")
	install, _, _ = strings.Cut(install, "\n}\n")
	if !strings.Contains(install, "trumcp-build.sh") || !strings.Contains(install, `mv -f "$bin.tmp" "$bin"`) {
		t.Error("install_trumcp must build trumcp and install it")
	}
}

// The OpenWhisk probes can pass while the cluster is still settling, so the
// pods of the namespace are awaited first (issue #361).
func TestStartScriptWaitsForOpenServerlessPods(t *testing.T) {
	raw, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	pods := strings.Index(script, "kubectl get pods -n openserverless")
	probe := strings.Index(script, "curl -fsS -m 5 -o /dev/null http://miniops.me")
	if pods < 0 || probe < 0 || pods > probe {
		t.Fatalf("start.sh must wait for the openserverless pods before probing miniops.me (pods %d, probe %d)", pods, probe)
	}
	// The existing-VM path skips setup, not this wait.
	existing := strings.Index(script, "Existing VM flow intentionally skips setup/provisioning")
	if existing < 0 || !strings.Contains(script[existing:existing+300], "\n  wait_for_openwhisk\n  ensure_mcp\n") {
		t.Error("the existing-VM path of start.sh must call wait_for_openwhisk before ensure_mcp")
	}
	for _, want := range []string{`awk '$2 != "Job"'`, `!($3 == "Running" && $4 ~ /^true(,true)*$/)`, "all pods in namespace openserverless are running"} {
		if !strings.Contains(script, want) {
			t.Errorf("start.sh lost %q", want)
		}
	}
}

// ./start.sh -i gets a server ready for setup-gateway.sh and starts nothing (issue #311).
func TestStartScriptInstallOnly(t *testing.T) {
	data, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(data), "\nif [[ \"${1:-}\" == \"-i\" ]]; then\n")
	if !ok {
		t.Fatal("start.sh has no -i block")
	}
	block, rest, _ := strings.Cut(block, "\nfi\n")
	var steps []string
	for _, line := range strings.Split(block, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] != "ok" {
			steps = append(steps, f[0])
		}
	}
	want := "preflight_native check_truserverless_version install_truserverless_native wait_for_local_k3s ensure_gateway_tools wait_for_openwhisk ensure_go_native install_trumcp [[ echo exit"
	if got := strings.Join(steps, " "); got != want {
		t.Errorf("-i runs %q, want %q", got, want)
	}
	_, install, _ := strings.Cut(string(data), "\ninstall_truserverless_native() {")
	if nginx := strings.Index(install, "stop_nginx_native"); nginx < 0 || nginx > strings.Index(install, "install_package_native") {
		t.Error("nginx must be stopped before the package is installed")
	}
	if !strings.Contains(rest, "\nensure_env_file\n") {
		t.Error("-i must stop before the .env seeding")
	}
}
