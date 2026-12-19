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
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSetupInstallsCheckedOutOpenServerlessMCP(t *testing.T) {
	content, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	setup := string(content)
	if strings.Contains(setup, "git+https://github.com/apache/openserverless-mcp.git") ||
		strings.Contains(setup, "github:apache/openserverless-mcp") {
		t.Fatal("setup.sh must not overwrite the local OpenServerless MCP with a direct GitHub install")
	}
	if !strings.Contains(setup, `cd main/mcp && npm pack`) {
		t.Fatal("setup.sh must package the checked-out mcp submodule")
	}
	if !strings.Contains(setup, `secret-unbind`) {
		t.Fatal("setup.sh must verify a Trustant-only MCP registration")
	}
	// Issue #230: Trustant never uses MongoDB; setup only uninstalls leftovers.
	if strings.Contains(setup, `mongodb-mcp-server@`) ||
		strings.Contains(setup, `"$OPENSERVERLESS_MCP_PACKAGE" mongodb-mcp-server`) {
		t.Fatal("setup.sh must not install the MongoDB MCP server")
	}
	// WHY: the browser MCP and its Playwright/Chromium runtime were removed.
	// The e2e harness keeps its own @playwright/test dependency, which lives in
	// tests/package.json and must never be reintroduced here.
	if strings.Contains(setup, "trustant-browser-mcp") ||
		strings.Contains(setup, "playwright") ||
		strings.Contains(setup, "chromium") {
		t.Fatal("setup.sh must not install the removed browser MCP or a Chromium runtime")
	}
	if !strings.Contains(setup, `install -m 0755 image/redis-mcp "$MCP_BIN/trustant-redis-mcp"`) {
		t.Fatal("setup.sh must install the Trustant Redis namespace wrapper")
	}
	if strings.Contains(setup, `git -C acp`) || strings.Contains(setup, `git -C mcp`) {
		t.Fatal("setup.sh must consume mounted source without following host-only Git metadata")
	}
	if !strings.Contains(setup, `(cd main/acp && ./setup.sh)`) {
		t.Fatal("setup.sh must build TruACP from the checked-out submodule")
	}
}

func TestRedisMCPNamespaceWrapperIsInstalledInVMAndImage(t *testing.T) {
	setupContent, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	dockerContent, err := os.ReadFile(filepath.Join("..", "image", "Dockerfile"))
	if err != nil {
		t.Fatalf("read image/Dockerfile: %s", err)
	}
	if !strings.Contains(string(setupContent), `image/redis-mcp "$MCP_BIN/trustant-redis-mcp"`) {
		t.Fatal("VM setup must install the Redis MCP namespace wrapper")
	}
	if !strings.Contains(string(dockerContent), `COPY redis-mcp /usr/local/bin/trustant-redis-mcp`) {
		t.Fatal("production image must install the Redis MCP namespace wrapper")
	}
}

func TestSetupConfiguresUserOwnedNPMGlobalPrefix(t *testing.T) {
	content, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	setup := string(content)
	for _, required := range []string{
		`NPM_DEFAULT_PREFIX="$HOME/.npm-global"`,
		`NPM_CONFIGURED_PREFIX="${NPM_CONFIG_PREFIX:-}"`,
		`NPM_CONFIGURED_PREFIX="$(npm config get prefix`,
		`mkdir -p "$prefix/bin" "$prefix/lib/node_modules"`,
		`stat -c '%u' "$prefix"`,
		`npm_prefix_is_compatible "$NPM_CONFIGURED_PREFIX"`,
		`export NPM_CONFIG_PREFIX="$NPM_GLOBAL_PREFIX"`,
		`npm config set prefix "$NPM_GLOBAL_PREFIX" --location=user`,
		`export PATH="$NPM_GLOBAL_BIN:$PATH"`,
		`if ! grep -qF "$IMAGE_PATH" "$shell_rc"`,
		`IMAGE_PATH="\$HOME/.local/bin:${NPM_GLOBAL_BIN}:`,
	} {
		if !strings.Contains(setup, required) {
			t.Fatalf("setup.sh is missing npm-prefix fragment %q", required)
		}
	}
	if strings.Contains(setup, `--prefix "$HOME/.local"`) {
		t.Fatal("setup.sh global npm installs must consume the selected npm prefix")
	}
	if strings.Contains(setup, "sudo npm") {
		t.Fatal("setup.sh must never require sudo for a global npm install")
	}
	configureAt := strings.Index(setup, `npm config set prefix "$NPM_GLOBAL_PREFIX"`)
	firstGlobalInstallAt := strings.Index(setup, "npm install -g")
	if configureAt < 0 || firstGlobalInstallAt < 0 || configureAt > firstGlobalInstallAt {
		t.Fatal("setup.sh must configure and export the npm prefix before global npm installs")
	}

	acpContent, err := os.ReadFile(filepath.Join("acp", "setup.sh"))
	if err != nil {
		t.Fatalf("read acp/setup.sh: %s", err)
	}
	acpSetup := string(acpContent)
	if !strings.Contains(acpSetup, `GLOBAL_PREFIX=$(npm config get prefix)`) {
		t.Fatal("acp/setup.sh must consume the caller-selected npm prefix")
	}
	if strings.Contains(acpSetup, ".npm-global") {
		t.Fatal("acp/setup.sh must not define a competing persistent npm-prefix default")
	}
}

// pi.version owns the integrity-pinned upstream Pi CLI, so repository setup
// must install and verify it before the nested installer builds only pi-acp.
func TestSetupChecksUpstreamPiBeforeNestedACPBuild(t *testing.T) {
	content, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	setup := string(content)

	nestedBuildAt := strings.Index(setup, `(cd main/acp && ./setup.sh)`)
	if nestedBuildAt < 0 {
		t.Fatal("setup.sh must build the nested acp installer")
	}
	piCheckAt := strings.Index(setup, `command -v pi &>/dev/null`)
	if piCheckAt < 0 {
		t.Fatal("setup.sh must verify the pi CLI is installed")
	}
	if piCheckAt > nestedBuildAt {
		t.Fatal("setup.sh must check upstream pi before acp/setup.sh builds pi-acp")
	}

	versions, err := os.ReadFile(filepath.Join("acp", "pi.version"))
	if err != nil {
		t.Fatalf("read acp/pi.version: %s", err)
	}
	hasUpstreamPi := false
	for _, line := range strings.Split(string(versions), "\n") {
		spec := strings.TrimSpace(line)
		if i := strings.Index(spec, "#"); i >= 0 {
			spec = strings.TrimSpace(spec[:i])
		}
		if strings.HasPrefix(spec, "@earendil-works/pi-coding-agent@") {
			hasUpstreamPi = true
		}
	}
	if !hasUpstreamPi {
		t.Fatal("pi.version must pin the upstream @earendil-works/pi-coding-agent package")
	}
}

// Neither setup.sh nor the image (which installs acp/pi.version too) installs
// Claude Code or Codex (issue #331): the agents are Pi and Hermes.
func TestSetupNeverInstallsClaudeCodeOrCodex(t *testing.T) {
	versions, err := os.ReadFile(filepath.Join("acp", "pi.version"))
	if err != nil {
		t.Fatalf("read acp/pi.version: %s", err)
	}
	for _, line := range strings.Split(string(versions), "\n") {
		spec := line
		if i := strings.Index(spec, "#"); i >= 0 {
			spec = spec[:i]
		}
		spec = strings.TrimSpace(spec)
		if strings.HasPrefix(spec, "@anthropic-ai/") || strings.Contains(spec, "claude-agent-acp") ||
			strings.HasPrefix(spec, "@openai/codex") || strings.Contains(spec, "codex-acp") {
			t.Fatalf("acp/pi.version must not install Claude Code or Codex: %q", spec)
		}
	}
	setup, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	if strings.Contains(string(setup), "command -v claude") || strings.Contains(string(setup), "command -v codex") {
		t.Fatal("setup.sh must not require the claude or codex CLI")
	}
}

// Hermes (spec/331-hermes.md) is installed from one pinned commit by both
// setup.sh and the image, never with its browser or its own service, and its
// dashboard stays on loopback: the Trustant session is its only login.
func TestHermesIsPinnedAndRunsAsAService(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %s", path, err)
		}
		return string(data)
	}
	var pins []string
	for _, line := range strings.Split(read("../image/hermes.version"), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			pins = append(pins, line)
		}
	}
	if len(pins) != 1 || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(pins[0]) {
		t.Fatalf("image/hermes.version must hold one commit SHA, got %q", pins)
	}
	for _, path := range []string{"../setup.sh", "../image/Dockerfile"} {
		text := read(path)
		for _, want := range []string{"hermes.version", "--non-interactive", "--skip-browser", "--no-gateway-service", "--commit", "acp --check"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s: Hermes install must use %q", path, want)
			}
		}
	}
	const dashboard = "dashboard --host 127.0.0.1 --port 9119 --no-open"
	const gateway = "gateway run --external-supervisor"
	setup := read("../setup.sh")
	for _, want := range []string{dashboard, gateway, "User=$(id -un)", "hermes-gateway", "hermes-dashboard"} {
		if !strings.Contains(setup, want) {
			t.Fatalf("setup.sh: Hermes services must have %q", want)
		}
	}
	supervisor := read("../image/supervisord.ini")
	for _, name := range []string{"hermes-gateway", "hermes-dashboard"} {
		_, section, found := strings.Cut(supervisor, "[program:"+name+"]")
		if !found {
			t.Fatalf("supervisord.ini: missing program %s", name)
		}
		section, _, _ = strings.Cut(section, "[program:")
		if !strings.Contains(section, "user=trustant") || !strings.Contains(section, "HERMES_HOME=\"/home/trustant/workspace/") {
			t.Fatalf("supervisord.ini: %s must run as trustant with HERMES_HOME on the workspace volume", name)
		}
	}
	if !strings.Contains(supervisor, dashboard) || !strings.Contains(supervisor, gateway) {
		t.Fatal("supervisord.ini: wrong Hermes commands")
	}
}

// Ubuntu's stock ~/.bashrc returns early for non-interactive shells, so a PATH
// line appended only there never runs under `bash -lc`. ~/.profile is what
// actually carries the toolchain into a login shell.
func TestSetupWritesImagePathToProfileNotOnlyBashrc(t *testing.T) {
	content, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	setup := string(content)
	for _, required := range []string{
		`for shell_rc in "$HOME/.profile" "$HOME/.bashrc"`,
		`grep -qF "$IMAGE_PATH" "$shell_rc"`,
		`echo "export PATH=\"$IMAGE_PATH\"" >> "$shell_rc"`,
	} {
		if !strings.Contains(setup, required) {
			t.Fatalf("setup.sh is missing login-shell PATH fragment %q", required)
		}
	}
	if strings.Contains(setup, `echo "export PATH=\"$IMAGE_PATH\"" >> "$HOME/.bashrc"`) {
		t.Fatal("setup.sh must not write the image PATH to ~/.bashrc alone")
	}
}

func TestRuntimeInstallsPortRecoveryDependencyInVMAndImage(t *testing.T) {
	setupContent, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	setup := string(setupContent)
	for _, required := range []string{
		`command -v lsof`,
		`APT_MISSING+=(lsof)`,
	} {
		if !strings.Contains(setup, required) {
			t.Fatalf("setup.sh must install the launch port-recovery dependency: missing %q", required)
		}
	}

	dockerContent, err := os.ReadFile(filepath.Join("..", "image", "Dockerfile"))
	if err != nil {
		t.Fatalf("read image/Dockerfile: %s", err)
	}
	if !strings.Contains(string(dockerContent), "vim lsof libatomic1") {
		t.Fatal("production image must contain lsof for orphaned TruACP/Vite listener recovery")
	}
}

// TestPythonMCPServersPinTheMCPSDK guards the constraint that keeps postgres-mcp,
// redis-mcp-server, and mcp-server-milvus on the 1.x MCP SDK. All three declare
// an open (or absent) upper bound but import `mcp.server.fastmcp`, which mcp 2.x
// renamed; unconstrained they resolve mcp 2.x and die at import, surfacing only
// as a reduced server count in the agent runtime. The import probe is asserted
// for the same reason: without it a broken resolution passes setup silently.
func TestPythonMCPServersPinTheMCPSDK(t *testing.T) {
	setupContent, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	dockerContent, err := os.ReadFile(filepath.Join("..", "image", "Dockerfile"))
	if err != nil {
		t.Fatalf("read image/Dockerfile: %s", err)
	}
	for name, content := range map[string]string{
		"setup.sh":         string(setupContent),
		"image/Dockerfile": string(dockerContent),
	} {
		for _, required := range []string{
			"postgres-mcp==0.3.0|--with|mcp<2|--overrides|",
			"pglast==7.21",
			"redis-mcp-server==0.5.0|--with|mcp<2",
			"|--with|mcp<2\"",
			"postgres-mcp:postgres_mcp",
			"redis-mcp-server:src.main",
			"mcp-server-milvus:mcp_server_milvus",
		} {
			if !strings.Contains(content, required) {
				t.Fatalf("%s is missing pinned Python MCP fragment %q", name, required)
			}
		}
	}
	// The interpreter pin belongs to the VM setup path: postgres-mcp requires
	// pglast 7.x, which ships no cp313 wheel. The image already pins
	// /usr/bin/python3 explicitly.
	if !strings.Contains(string(setupContent), `uv tool install --python "$UV_PYTHON_PIN"`) {
		t.Fatal("setup.sh does not pin the uv interpreter for the Python MCP servers")
	}
	if !strings.Contains(string(dockerContent), "uv tool install --python /usr/bin/python3") {
		t.Fatal("image/Dockerfile does not pin the uv interpreter for the Python MCP servers")
	}
}

func TestGitHubCLIIsPinnedForVMAndImage(t *testing.T) {
	setupContent, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	dockerContent, err := os.ReadFile(filepath.Join("..", "image", "Dockerfile"))
	if err != nil {
		t.Fatalf("read image/Dockerfile: %s", err)
	}
	// image/Dockerfile owns the literal pin and checksums; setup.sh must read
	// them from it rather than duplicating the values, so the VM and the pod
	// install the same verified GitHub CLI. Asserting the literal in both files
	// would force exactly the drift this contract exists to prevent.
	for _, required := range []string{
		"ARG GH_VERSION=2.96.0",
		"ARG GH_SHA_AMD64=",
		"ARG GH_SHA_ARM64=",
	} {
		if !strings.Contains(string(dockerContent), required) {
			t.Fatalf("image/Dockerfile is missing pinned GitHub CLI fragment %q", required)
		}
	}

	setup := string(setupContent)
	for _, required := range []string{
		"GH_VERSION GH_SHA_AMD64 GH_SHA_ARM64",
		`read_arg "$v"`,
	} {
		if !strings.Contains(setup, required) {
			t.Fatalf("setup.sh must read the GitHub CLI pin from image/Dockerfile, missing %q", required)
		}
	}
	if strings.Contains(setup, "GH_VERSION=2.96.0") {
		t.Fatal("setup.sh must not hardcode GH_VERSION; it reads the pin from image/Dockerfile")
	}

	for name, content := range map[string]string{
		"setup.sh":         setup,
		"image/Dockerfile": string(dockerContent),
	} {
		for _, required := range []string{
			"gh_${GH_VERSION}_linux_",
			"sha256sum -c -",
		} {
			if !strings.Contains(content, required) {
				t.Fatalf("%s is missing pinned GitHub CLI fragment %q", name, required)
			}
		}
	}
}

func TestSetupSelectsAvailableKubernetesClient(t *testing.T) {
	content, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	setup := string(content)
	for _, required := range []string{
		`KUBECTL_CMD=(kubectl)`,
		`KUBECTL_CMD=(k3s kubectl)`,
		`KUBECONFIG="$KUBECONFIG_FILE" "${KUBECTL_CMD[@]}" "$@"`,
		`local k3s API did not become ready`,
	} {
		if !strings.Contains(setup, required) {
			t.Fatalf("setup.sh is missing portable Kubernetes setup fragment %q", required)
		}
	}
	if strings.Contains(setup, `KUBECONFIG="$KUBECONFIG_FILE" kubectl`) {
		t.Fatal("setup.sh must not assume a standalone kubectl binary")
	}
	for _, forbidden := range []string{
		`systemd-resolved`,
		`/etc/systemd/resolved.conf.d`,
		`get svc kube-dns`,
	} {
		if strings.Contains(setup, forbidden) {
			t.Fatalf("setup.sh must not change VM DNS or systemd state: found %q", forbidden)
		}
	}
	// The one systemd state setup.sh owns is its two Hermes units (issue #331).
	for _, line := range strings.Split(setup, "\n") {
		if _, units, found := strings.Cut(line, "systemctl restart "); found {
			units, _, _ = strings.Cut(units, "||")
			if strings.TrimSpace(units) != "hermes-gateway hermes-dashboard" {
				t.Fatalf("setup.sh may restart only the Hermes units: %q", strings.TrimSpace(line))
			}
		}
	}
}

func TestStartInitializesRuntimeSourcesOnHost(t *testing.T) {
	content, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatalf("read start.sh: %s", err)
	}
	start := string(content)
	for _, required := range []string{
		// Not the whole command line: start.sh threads `-c core.autocrlf=false
		// -c core.eol=lf` between `git -C "$MOUNT_DIR"` and the subcommand so a
		// fresh Windows checkout lands as LF. What must hold is that both
		// source submodules are initialised recursively, not the exact flags.
		`submodule update --init --recursive main/mcp main/acp`,
		`[[ -f "$MOUNT_DIR/main/mcp/package.json" ]]`,
		`[[ -f "$MOUNT_DIR/main/acp/package.json" ]]`,
		`ensure_source_submodules`,
	} {
		if !strings.Contains(start, required) {
			t.Fatalf("start.sh is missing portable TruACP source setup fragment %q", required)
		}
	}
	// The submodule update must still be scoped to the mounted worktree.
	if !strings.Contains(start, `git -C "$MOUNT_DIR"`) {
		t.Fatal(`start.sh must run the submodule update with git -C "$MOUNT_DIR"`)
	}
}

// Issue #285: a transient read error off the mount (drvfs on WSL) aborted the
// ollama extraction half-way, leaving a bin/ollama that reported its version
// without lib/ollama or the unit, and the next start accepted it as installed.
// The extraction must be staged and retried, and "installed" must mean the unit
// exists too.
func TestStartStagesAndRetriesOllamaExtraction(t *testing.T) {
	content, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatalf("read start.sh: %s", err)
	}
	start := string(content)
	for _, required := range []string{
		`staging="$(mktemp -d /usr/local/.ollama-XXXXXX)"`,
		`tar -xf - -C "$staging"`,
		`[ -x "$staging/bin/ollama" ]`,
		`mv -f "$staging/bin/ollama" /usr/local/bin/ollama`,
		`[ -f /etc/systemd/system/ollama.service ] &&`,
		`attempt=$((attempt + 1))`,
	} {
		if !strings.Contains(start, required) {
			t.Fatalf("start.sh is missing ollama staging fragment %q", required)
		}
	}
	if strings.Contains(start, `tar -xf - -C /usr/local`) {
		t.Fatal("start.sh must not extract the ollama tarball straight into /usr/local")
	}
}

// WHY: ssh.sh is the user-facing wrapper — it takes no command and always ends
// in `exec bash`. start.sh once probed reachability with `./util/ssh.sh true`, whose
// argument was ignored, so the probe opened an interactive shell and blocked the
// rest of the run: `./start.sh -v` never reached the step that opens VS Code and
// the user was dropped into a VM shell with no error explaining it.
func TestStartDoesNotShellOutToSSHScript(t *testing.T) {
	content, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatalf("read start.sh: %s", err)
	}
	// Comments explain why the call is forbidden, so only executable lines count.
	var code []string
	for _, line := range strings.Split(string(content), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			code = append(code, line)
		}
	}
	start := strings.Join(code, "\n")

	// The echoed help line naming ./util/ssh.sh for the user is fine; invoking it is
	// not. Only the call forms are rejected.
	for _, forbidden := range []string{`./util/ssh.sh true`, `if ./util/ssh.sh`, `./util/ssh.sh >`} {
		if strings.Contains(start, forbidden) {
			t.Fatalf("start.sh must not invoke ssh.sh (%q): it always execs an interactive shell and would block the start", forbidden)
		}
	}
	// Reachability is proven over ssh with the support-dir identity, because that
	// is the path VS Code Remote-SSH takes. limactl would succeed even when ssh
	// could not connect.
	if !strings.Contains(start, "probe_ssh") {
		t.Fatal("start.sh must probe ssh reachability directly, via probe_ssh")
	}
	// BatchMode keeps a missing or unauthorized key a failure rather than a
	// password prompt that would hang an unattended start.
	if !strings.Contains(start, "BatchMode=yes") {
		t.Fatal("the ssh probe must use BatchMode=yes, or a key problem hangs on a password prompt")
	}
}

func TestStartAllocatesBuildCapableLimaDisk(t *testing.T) {
	content, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatalf("read start.sh: %s", err)
	}
	start := string(content)
	if !strings.Contains(start, `disk: "60GiB"`) {
		t.Fatal("start.sh must leave enough disk headroom for k3s and repeated Trustant image imports")
	}
	if strings.Contains(start, `disk: "40GiB"`) {
		t.Fatal("start.sh must not recreate trudev with the DiskPressure-prone 40 GiB allocation")
	}
}

func TestStartProxyPreservesTruACPWebSocketUpgrades(t *testing.T) {
	content, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatalf("read start.sh: %s", err)
	}
	start := string(content)
	for _, required := range []string{
		`proxy_set_header Upgrade \$http_upgrade;`,
		`proxy_set_header Connection "upgrade";`,
		`proxy_buffering off;`,
		`proxy_request_buffering off;`,
		`proxy_read_timeout 600s;`,
		`proxy_send_timeout 600s;`,
	} {
		if !strings.Contains(start, required) {
			t.Fatalf("start.sh port-8080 proxy is missing TruACP WebSocket fragment %q", required)
		}
	}
}

func TestRunGeneratesBuildMetadataForCleanWorktree(t *testing.T) {
	content, err := os.ReadFile("../run.sh")
	if err != nil {
		t.Fatalf("read run.sh: %s", err)
	}
	run := string(content)
	for _, required := range []string{
		`write_dev_build_metadata`,
		`TRUSTANT_BUILD_BRANCH`,
		`> main/_build.txt`,
	} {
		if !strings.Contains(run, required) {
			t.Fatalf("run.sh is missing clean-worktree build metadata fragment %q", required)
		}
	}
	// The metadata used to be written only when _build.txt was missing or
	// empty (`[[ -s main/_build.txt ]] || write_dev_build_metadata`). A reused
	// worktree carries an ignored _build.txt from an earlier image build, so
	// that left Air running with stale release metadata. Size alone is still
	// not a valid reason to skip; the only sanctioned skip is an exact HEAD
	// tag match, below.
	if strings.Contains(run, `[[ -s main/_build.txt ]] || write_dev_build_metadata`) {
		t.Fatal("run.sh must not skip _build.txt regeneration merely because one already exists")
	}
	// Regeneration now runs through ensure_build_metadata, which keeps release
	// metadata when HEAD is exactly the tag it was built from.
	body := run[strings.Index(run, "write_dev_build_metadata() {"):]
	if !strings.Contains(body, "\nensure_build_metadata\n") {
		t.Fatal("run.sh must call ensure_build_metadata before starting Air")
	}
	for _, required := range []string{
		`git describe --exact-match --tags HEAD`,
		// An untagged HEAD yields an empty tag, and `grep ""` matches any
		// non-empty file. Without this guard every untagged dev checkout would
		// keep whatever stale release metadata the worktree carried.
		`[[ -n "$tag" ]] || return 1`,
		// Missing/empty _build.txt must still regenerate.
		`[[ -s main/_build.txt ]] || return 1`,
		// -F: a tag like v0.4.0 is a literal; as a regex the dots would match
		// unrelated builds.
		`grep -qF "$tag" main/_build.txt`,
	} {
		if !strings.Contains(run, required) {
			t.Fatalf("run.sh is missing HEAD-tag build metadata guard fragment %q", required)
		}
	}
}

func TestRunRestoresSelectedNPMGlobalPrefix(t *testing.T) {
	content, err := os.ReadFile("../run.sh")
	if err != nil {
		t.Fatalf("read run.sh: %s", err)
	}
	run := string(content)
	for _, required := range []string{
		`NPM_GLOBAL_PREFIX="${NPM_CONFIG_PREFIX:-$(npm config get prefix`,
		`export NPM_CONFIG_PREFIX="$NPM_GLOBAL_PREFIX"`,
		`export PATH="$HOME/.local/bin:$NPM_GLOBAL_PREFIX/bin:$PATH"`,
		`for runtime_command in pi pi-acp`,
		`is missing from the configured npm prefix`,
	} {
		if !strings.Contains(run, required) {
			t.Fatalf("run.sh is missing npm runtime PATH fragment %q", required)
		}
	}
}

func TestStartInstallsPinnedKubefwdForSupportedArchitectures(t *testing.T) {
	content, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatalf("read start.sh: %s", err)
	}
	start := string(content)
	for _, required := range []string{
		`KUBEFWD_VERSION="1.25.16"`,
		`kubefwd_Linux_${archive_arch}.tar.gz`,
		`KUBEFWD_SHA_AMD64=`,
		`KUBEFWD_SHA_ARM64=`,
		`sha256sum -c -`,
		`/usr/local/bin/kubefwd`,
		`ensure_kubefwd`,
	} {
		if !strings.Contains(start, required) {
			t.Fatalf("start.sh is missing pinned kubefwd fragment %q", required)
		}
	}
}

func TestRunOwnsOneNamespaceWideKubefwd(t *testing.T) {
	content, err := os.ReadFile("../run.sh")
	if err != nil {
		t.Fatalf("read run.sh: %s", err)
	}
	run := string(content)
	if got := strings.Count(run, "kubefwd svc"); got != 1 {
		t.Fatalf("run.sh must start exactly one kubefwd process, found %d", got)
	}
	for _, required := range []string{
		`-f 'metadata.name!=trustant-svc'`,
		`--kubeconfig "$KUBECONFIG_FILE"`,
		`-n openserverless`,
		`getent ahostsv4 "$FORWARD_PROBE_SERVICE"`,
		`grep -q '^127\.'`,
		`KUBEFWD_PID_FILE=`,
		`printf "%s\n" "$$"`,
		`exec "$@"`,
		`kill_kubefwd "$KUBEFWD_PID"`,
		`printf '%s\n' "$KUBEFWD_PID" >"$KUBEFWD_SAVED_PID"`,
		`cp /etc/hosts "$KUBEFWD_SAVED_HOSTS"`,
		`trap 'exit 130' INT TERM HUP`,
		`wait "$KUBEFWD_SUDO_PID"`,
		`tail -n 80 "$KUBEFWD_LOG"`,
	} {
		if !strings.Contains(run, required) {
			t.Fatalf("run.sh is missing kubefwd lifecycle fragment %q", required)
		}
	}

	// A forwarder left by an earlier run holds the loopback addresses and
	// /etc/hosts entries the new one needs, so the spawn below dies before its
	// supervisor can record a child PID. Step 1's lsof sweep cannot catch it:
	// kubefwd excludes trustant-svc precisely so it never binds 8910/5173/4096.
	for _, required := range []string{
		`reap_stale_kubefwd`,
		`pgrep -x kubefwd`,
		`sudo -n kill -INT "$pid"`,
	} {
		if !strings.Contains(run, required) {
			t.Fatalf("run.sh is missing stale-kubefwd reaping fragment %q", required)
		}
	}
	// The reaper is worthless after the fact -- it must run before the spawn.
	if call := strings.Index(run, "\nreap_stale_kubefwd\n"); call < 0 {
		t.Fatal("run.sh must call reap_stale_kubefwd, not merely define it")
	} else if spawn := strings.Index(run, "kubefwd svc"); call > spawn {
		t.Fatal("run.sh must reap leftover kubefwd processes before starting its own")
	}
	// SIGKILL skips kubefwd's /etc/hosts restoration, so it is the last resort:
	// only kill_kubefwd may send it, after SIGINT, and whoever calls it must
	// restore /etc/hosts when it had to (issue #281).
	killer := run[strings.Index(run, "kill_kubefwd() {"):]
	killer = killer[:strings.Index(killer, "\n}\n")]
	sigint, sigkill := strings.Index(killer, `kill -INT "$pid"`), strings.Index(killer, `kill -KILL "$pid"`)
	if sigint < 0 || sigkill < sigint || !strings.Contains(killer, "KUBEFWD_KILLED=1") {
		t.Fatal("kill_kubefwd must send SIGINT, then SIGKILL, and record the forced kill")
	}
	if strings.Count(run, "kill -KILL") != 1 || strings.Contains(run, "kill -9 \"") {
		t.Fatal("only kill_kubefwd may SIGKILL kubefwd")
	}
	if strings.Count(run, `KUBEFWD_KILLED" == 1 ]]; then restore_hosts; fi`) != 2 {
		t.Fatal("the cleanup trap and reap_stale_kubefwd must both restore /etc/hosts after a forced kill")
	}
}

// A script documented as ./<name> is unusable from a fresh clone unless the
// executable bit is recorded in the index. run.sh and screenshot.sh both
// shipped as 100644 while being 755 on the author's disk, so the defect was
// invisible locally and broke only for everyone else. Listed explicitly rather
// than derived from a shebang scan: several *.sh files carry a shebang but are
// sourced or never invoked directly, and those must stay non-executable.
func TestDocumentedEntrypointsAreExecutableInGit(t *testing.T) {
	for _, name := range []string{
		"run.sh", "util/screenshot.sh", "start.sh", "setup.sh",
		"util/build.sh", "util/hotfix.sh", "util/publish.sh", "util/ssh.sh", "util/mcptest.sh", "util/trumcp-build.sh",
	} {
		out, err := exec.Command("git", "ls-files", "-s", "--", "../"+name).Output()
		if err != nil {
			t.Skipf("git ls-files unavailable: %s", err)
		}
		fields := strings.Fields(string(out))
		if len(fields) == 0 {
			t.Errorf("%s is not tracked", name)
			continue
		}
		if fields[0] != "100755" {
			t.Errorf("%s is documented as ./%s but is mode %s in git; run: git update-index --chmod=+x %s",
				name, name, fields[0], name)
		}
	}
}

func TestSetupInstallsGlobalPinnedMilvusCli(t *testing.T) {
	content, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	setup := string(content)
	for _, required := range []string{
		`MILVUS_CLI_VERSION="1.2.1"`,
		`UV_TOOL_BIN_DIR=/usr/local/bin`,
		`"milvus-cli==${MILVUS_CLI_VERSION}"`,
		`/usr/local/bin/milvus_cli`,
	} {
		if !strings.Contains(setup, required) {
			t.Fatalf("setup.sh is missing global Milvus CLI fragment %q", required)
		}
	}
	if strings.Contains(setup, `UV_TOOL_BIN_DIR="$LOCAL_BIN" uv tool install milvus-cli`) {
		t.Fatal("setup.sh must not install the upstream milvus_cli into the managed wrapper directory")
	}
}

func TestMilvusMCPUsesPinnedTrustantFork(t *testing.T) {
	setupData, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	dockerData, err := os.ReadFile("../image/Dockerfile")
	if err != nil {
		t.Fatalf("read image/Dockerfile: %s", err)
	}
	setup := string(setupData)
	dockerfile := string(dockerData)
	const repository = "https://github.com/trustable-ai/mcp-server-milvus.git"
	const revision = "a7e624f3057a0d739528bca3ed92504943224ceb"
	if !strings.Contains(dockerfile, repository) || !strings.Contains(dockerfile, revision) {
		t.Fatal("image/Dockerfile must own the pinned Trustant Milvus MCP fork")
	}
	for name, source := range map[string]string{"setup.sh": setup, "image/Dockerfile": dockerfile} {
		if strings.Contains(source, "github.com/zilliztech/mcp-server-milvus") {
			t.Fatalf("%s still installs the upstream Milvus MCP directly", name)
		}
	}
	// WHY: setup must consume the Dockerfile-owned source identity rather than
	// grow a second hardcoded install that can diverge from the pod.
	for _, required := range []string{"MILVUS_MCP_REPO", "MILVUS_MCP_REF"} {
		if !strings.Contains(setup, `read_arg "$v"`) || !strings.Contains(setup, required) {
			t.Fatalf("setup.sh does not consume Dockerfile variable %s", required)
		}
	}
	for _, required := range []string{
		`MILVUS_MCP_RECEIPT="$(uv tool dir)/mcp-server-milvus/uv-receipt.toml"`,
		`UV_INSTALL_ARGS+=(--force)`,
		`installed Milvus MCP does not match`,
	} {
		if !strings.Contains(setup, required) {
			t.Fatalf("setup.sh is missing Milvus MCP source reconciliation %q", required)
		}
	}
}

func TestLocalE2ERequiresRunKubefwd(t *testing.T) {
	data, err := os.ReadFile("../tests/e2e_issue98.sh")
	if err != nil {
		t.Fatalf("read local E2E runner: %s", err)
	}
	source := string(data)
	for _, required := range []string{
		`pgrep -x kubefwd`,
		`"${#KUBEFWD_PIDS[@]}" -ne 1`,
		`"-n openserverless"`,
		`metadata.name!=trustant-svc`,
	} {
		if !strings.Contains(source, required) {
			t.Fatalf("local E2E runner is missing kubefwd preflight %q", required)
		}
	}
	if strings.Contains(source, "kubefwd svc") {
		t.Fatal("E2E runner must not start a second kubefwd process")
	}
}

func TestScriptSpecificationsLiveUnderSpec(t *testing.T) {
	for _, name := range []string{"setup.md", "run.md", "start.md"} {
		if _, err := os.Stat("../" + name); !os.IsNotExist(err) {
			t.Fatalf("obsolete root specification %s still exists", name)
		}
		path := filepath.Join("..", "spec", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read relocated specification %s: %s", path, err)
		}
		if !strings.Contains(string(data), "repository-root") {
			t.Fatalf("%s must identify the top-level script it specifies", path)
		}
	}
}

// The task source `ops` uses is wired into the binary: n7s.co/get-ops-tru pins
// trustable-ai/openserverless-task, while the similarly-named n7s.co/get-ops
// resolves apache/openserverless-task and the Apache CLI build. OPS_REPO and
// OPS_BRANCH are obsolete and STILL override the wired-in default, so a
// reintroduced export silently points ops at the wrong fork with no visible
// error — the failure mode that made this test necessary. See spec/start.md.
func TestOpsInstallsFromTrustantSourceWithoutObsoleteEnvVars(t *testing.T) {
	files := map[string]string{
		"setup.sh":                           "",
		filepath.Join("image", "Dockerfile"): "",
		filepath.Join("image", "env"):        "",
		"start.sh":                           "",
	}
	for name := range files {
		content, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Fatalf("read %s: %s", name, err)
		}
		files[name] = string(content)
	}

	// The installer must be get-ops-tru everywhere ops is installed. Matching on
	// the bare "n7s.co/get-ops" prefix would also match "get-ops-tru", so assert
	// on the pipe-to-bash form that an install actually takes.
	for _, name := range []string{"setup.sh", filepath.Join("image", "Dockerfile")} {
		if !strings.Contains(files[name], "n7s.co/get-ops-tru | bash") {
			t.Fatalf("%s must install ops with n7s.co/get-ops-tru", name)
		}
		if strings.Contains(files[name], "n7s.co/get-ops | bash") {
			t.Fatalf("%s installs ops from n7s.co/get-ops, which resolves the Apache fork; use get-ops-tru", name)
		}
	}

	// No file may declare or export either variable. Comments explaining why they
	// are absent are expected, so match only on assignment/declaration forms.
	// image/env is COPYed in as the container's own .env, so a value left here
	// reaches every deployed pod — bare "OPS_REPO=" covers that plain form too.
	forbidden := []string{
		"ARG OPS_REPO=", "ARG OPS_BRANCH=",
		"export OPS_REPO=", "export OPS_BRANCH=",
		"export OPS_REPO ", "export OPS_BRANCH ",
		"OPS_REPO=${OPS_REPO}", "OPS_BRANCH=${OPS_BRANCH}",
		"\nOPS_REPO=", "\nOPS_BRANCH=",
	}
	for name, content := range files {
		for _, bad := range forbidden {
			if strings.Contains(content, bad) {
				t.Fatalf("%s sets the obsolete ops env var (%q); it overrides the source wired into the binary", name, bad)
			}
		}
		if strings.Contains(content, "nuvolaris/bestia") && !strings.Contains(name, "start.sh") {
			t.Fatalf("%s still references the retired nuvolaris/bestia fork", name)
		}
	}

	// start.sh must strip the block it used to write: it was rewritten on every
	// run, so existing machines carry it and dropping the writer alone would
	// leave them pinned to the old fork forever.
	if !strings.Contains(files["start.sh"], "remove_ops_env") {
		t.Fatal("start.sh must strip the obsolete OPS_BRANCH/OPS_REPO managed block")
	}
	if strings.Contains(files["start.sh"], "ensure_ops_env") {
		t.Fatal("start.sh must not re-export OPS_BRANCH/OPS_REPO")
	}

	// setup.sh asserts against the wired-in source, not a Dockerfile ARG.
	if !strings.Contains(files["setup.sh"], "https://github.com/trustable-ai/openserverless-task") {
		t.Fatal("setup.sh must assert ops resolves the Trustant task source")
	}
}

// setup.sh runs from the repo root, but go.mod lives in main/ since #250. A
// bare `go.mod` there made "Checking Go" fail in the VM.
func TestSetupReadsGoVersionFromMainGoMod(t *testing.T) {
	content, err := os.ReadFile("../setup.sh")
	if err != nil {
		t.Fatalf("read setup.sh: %s", err)
	}
	if !strings.Contains(string(content), "grep '^go ' main/go.mod") {
		t.Fatal("setup.sh must read the Go version from main/go.mod (it runs from the repo root)")
	}
}
