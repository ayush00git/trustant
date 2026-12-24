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

// The workbench is ephemeral scratch space: it MUST NOT survive a pod restart,
// because committing is the only thing that makes work durable. An older image
// symlinked $HOME/workbench onto the persistent $HOME/workspace volume, which
// silently made it survive. That is exactly the kind of invariant that is easy
// to regress in a shell script and hard to notice at runtime — the pod just
// quietly keeps state again — so guard the entrypoint's content directly.
func TestStartScriptKeepsWorkbenchEphemeral(t *testing.T) {
	content, err := os.ReadFile("../image/start.sh")
	if err != nil {
		t.Fatalf("read image/start.sh: %s", err)
	}
	start := string(content)

	for _, line := range strings.Split(start, "\n") {
		code := strings.TrimSpace(line)
		if code == "" || strings.HasPrefix(code, "#") {
			continue
		}
		if strings.Contains(code, "workspace/workbench") {
			t.Fatalf("image/start.sh must not touch the persistent workspace/workbench path: %q", code)
		}
		if strings.Contains(code, "ln ") && strings.Contains(code, "workbench") {
			t.Fatalf("image/start.sh must not recreate a workbench symlink: %q", code)
		}
	}

	if !strings.Contains(start, `rm -rf "$HOME/workbench"`) {
		t.Fatal("image/start.sh must clear $HOME/workbench on every start, including a stale symlink from an older image")
	}
	if !strings.Contains(start, `mkdir -p "$HOME/workbench"`) {
		t.Fatal("image/start.sh must recreate $HOME/workbench as an empty real directory")
	}
}

// The startup chown must stay narrow, non-blocking, and visible. Its scope is
// $HOME/workspace — the only hostPath mount whose ownership can be wrong;
// chowning bare $HOME walked the image's own ~/.local, ~/.ops and baked-in
// node_modules for nothing and blocked the boot while doing it. All three
// properties are one-line regressions in a shell script and invisible at
// runtime (the pod just boots slowly again), so guard the entrypoint directly.
func TestStartScriptChownIsNarrowBackgroundedAndTracked(t *testing.T) {
	content, err := os.ReadFile("../image/start.sh")
	if err != nil {
		t.Fatalf("read image/start.sh: %s", err)
	}
	start := string(content)

	for _, line := range strings.Split(start, "\n") {
		code := strings.TrimSpace(line)
		if code == "" || strings.HasPrefix(code, "#") {
			continue
		}
		// The scope must stay $HOME/workspace: a recursive chown of bare $HOME
		// is the regression this guards.
		if strings.Contains(code, "chown") && strings.Contains(code, "-R") &&
			(strings.Contains(code, `"$HOME"`) || strings.HasSuffix(code, "$HOME")) {
			t.Fatalf("image/start.sh must not recursively chown bare $HOME, only $HOME/workspace: %q", code)
		}
	}

	if !strings.Contains(start, `chown -Rvf trustant:trustant "$HOME/workspace"`) {
		t.Fatal("image/start.sh must chown $HOME/workspace recursively")
	}
	if !strings.Contains(start, ") &") {
		t.Fatal("image/start.sh must background the chown so supervisord starts immediately")
	}

	// The lock must exist before the subshell is backgrounded, or the splash
	// can poll, see no lock, and wrongly conclude init has already finished.
	lockCreated := strings.Index(start, `echo 0 > "$INIT_LOCK"`)
	backgrounded := strings.Index(start, ") &")
	if lockCreated < 0 {
		t.Fatal("image/start.sh must create the init lock with an initial count")
	}
	if lockCreated > backgrounded {
		t.Fatal("image/start.sh must create the init lock before backgrounding the chown")
	}

	// start.sh runs as root, the server reads the lock as trustant. An
	// existing-but-unreadable lock is indistinguishable from a stale one and
	// would hang the splash, so ownership is set at creation time rather than
	// left to the background chown to reach.
	if !strings.Contains(start, `chown trustant:trustant "$(dirname "$INIT_LOCK")" "$INIT_LOCK"`) {
		t.Fatal("image/start.sh must make the init lock owned by trustant so the server can read it")
	}
	if !strings.Contains(start, `chmod 644 "$INIT_LOCK"`) {
		t.Fatal("image/start.sh must make the init lock readable by the server user")
	}

	// Two removals, deliberately: the trap covers error and signal paths, the
	// explicit rm covers the normal end of the init loop. Losing either can
	// strand the lock and leave the splash waiting forever.
	if !strings.Contains(start, `trap 'rm -f "$INIT_LOCK"' EXIT`) {
		t.Fatal("image/start.sh must trap EXIT to remove the init lock on failure or signal")
	}
	trap := strings.Index(start, `trap 'rm -f "$INIT_LOCK"' EXIT`)
	if strings.Count(start[trap:backgrounded], `rm -f "$INIT_LOCK"`) < 2 {
		t.Fatal("image/start.sh must remove the init lock at the end of the init loop, not only via the trap")
	}
}

// The host-side provisioning script (root start.sh, not the image entrypoint
// guarded above) downloads a ~4GB .deb. Two invariants there are easy to
// regress and expensive to notice, because the failure is a silently wrong or
// mislabeled 4GB cache entry rather than an error:
//
//  1. The host. landing2.nuvolaris.org still answers, but serves an older
//     release than landing.nuvolaris.org — reverting the URL would cache a
//     stale package under the current version's filename.
//  2. The version. version.txt is the single release identity (shared with
//     build.sh/hotfix.sh/run.sh) and holds the tagged form "v0.4.0"; the deb
//     filename needs the numeric "0.4.0". A hardcoded copy in start.sh drifts
//     silently whenever the tag moves.
func TestStartScriptDownloadsPackageFromTrustantPub(t *testing.T) {
	content, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatalf("read start.sh: %s", err)
	}
	script := string(content)

	if !strings.Contains(script, `TRUSERVERLESS_BASE_URL="https://pub.trustant.ai/truserverless"`) ||
		!strings.Contains(script, `DEB_URL="${TRUSERVERLESS_BASE_URL}/truserverless_${TRUSERVERLESS_VERSION}_${DEB_ARCH}.deb"`) {
		t.Error("start.sh must download truserverless_<version>_<arch>.deb from pub.trustant.ai")
	}
	if strings.Contains(script, "nuvolaris.download") {
		t.Error("start.sh must not download from openserverless.nuvolaris.download")
	}
	// The landing endpoint served whatever the current release was, with no
	// version selector, so nothing in the repo could pin what got installed.
	// Any reappearance is a regression back to unpinned installs.
	if strings.Contains(script, "landing.nuvolaris.org") {
		t.Error("start.sh must not download from landing.nuvolaris.org — it serves an unpinned release")
	}
	if strings.Contains(script, "landing2") {
		t.Error("start.sh must not use landing2.nuvolaris.org — it serves an older release")
	}

	// main/truserverless.txt selects what actually gets installed, so unlike
	// version.txt it must be a hard pin: no "unknown" fallback, and no silent
	// fallback onto another version.
	if !strings.Contains(script, `TRUSERVERLESS_VERSION="$(head -n1 main/truserverless.txt`) {
		t.Error("start.sh must read the pinned package version from main/truserverless.txt")
	}
	if !strings.Contains(script, `|| fail "main/truserverless.txt not found or empty`) {
		t.Error("start.sh must fail (not warn) when main/truserverless.txt is missing or empty")
	}
	if !strings.Contains(script, `could not be downloaded.`) {
		t.Error("start.sh must fail loudly when the pinned version cannot be downloaded")
	}

	// The cache is keyed by the pinned version, and a cache hit must not need
	// the network: a fully-cached run cannot depend on the bucket being up.
	if !strings.Contains(script, `DEB_FILE="${DIST_DIR}/truserverless_${TRUSERVERLESS_VERSION}_${DEB_ARCH}.deb"`) {
		t.Error("start.sh must cache the deb under its pinned version and arch")
	}
	if !strings.Contains(script, `ok "Using cached package: $DEB_FILE"
    return 0`) {
		t.Error("a cache hit must return before downloading (no network on cached runs)")
	}

	// The package installed is now truserverless, so every installed-check must
	// name it; a leftover check for an older package name would never match and
	// would re-run the ~3GB install on every invocation.
	if !strings.Contains(script, "dpkg -l truserverless") {
		t.Error("start.sh must check for the truserverless package")
	}
	for _, old := range []string{"dpkg -l trustant", "dpkg -l openserverless"} {
		if strings.Contains(script, old) {
			t.Errorf("start.sh must check for the truserverless package, not %q", old)
		}
	}

	if !strings.Contains(script, "curl -fL --retry 3") {
		t.Error("start.sh must keep --retry on the download")
	}
	if !strings.Contains(script, `TMP_DEB="${DEB_FILE}.part"`) {
		t.Error("start.sh must stage the download through a .part file")
	}

	// On a native host the cached deb is installed from a /tmp copy that is
	// removed afterwards, never straight out of the repository's dist/.
	if !strings.Contains(script, `DEB_TMP_DIR="$(mktemp -d /tmp/trustant-deb.XXXXXX)"`) ||
		!strings.Contains(script, `run_privileged DEB_FILE="$tmp_deb"`) {
		t.Error("install_package_native must install from a /tmp copy of the cached deb")
	}
	if !strings.Contains(script, "trap cleanup_deb EXIT") || !strings.Contains(script, "GUEST\n  cleanup_deb\n") {
		t.Error("the /tmp copy must be removed after the install and by the EXIT trap")
	}

	// On a native host passwordless sudo is checked before anything else.
	sudo := strings.Index(script, "if $NATIVE_LINUX; then require_sudo; fi")
	env := strings.Index(script, "\nensure_env_file\n")
	if sudo < 0 || env < 0 || sudo > env {
		t.Error("start.sh must run require_sudo before .env seeding on a native host")
	}

	// version.txt keeps its own, separate meaning (the app release identity
	// shared with build.sh/hotfix.sh/run.sh) and must not be conflated with the
	// package pin above.
	if !strings.Contains(script, `TRUSTANT_VERSION="$(head -n1 main/version.txt`) {
		t.Error("start.sh must still derive TRUSTANT_VERSION from version.txt")
	}
	if !strings.Contains(script, `TRUSTANT_VERSION="${TRUSTANT_VERSION#v}"`) {
		t.Error("start.sh must strip the leading v from version.txt (v0.4.0 -> 0.4.0)")
	}
}

// The VM and the WSL distro live in the checkout's data/ folder, every apt run
// silences needrestart (its pty-less report prints as a CR-less staircase), and
// install copies a preloaded <target>/dist into the checkout's dist/ cache.
func TestStartScriptsKeepVMInDataAndSeedDist(t *testing.T) {
	read := func(name string) string {
		content, err := os.ReadFile("../" + name)
		if err != nil {
			t.Fatalf("read %s: %s", name, err)
		}
		return string(content)
	}
	sh, ps1, setup := read("start.sh"), read("start.ps1"), read("setup.sh")

	if !strings.Contains(sh, `export LIMA_HOME="$(pwd)/data/lima"`) ||
		!strings.Contains(sh, `LIMA_KEY="$LIMA_HOME/_config/user"`) {
		t.Error("start.sh must keep the Lima VM in ./data/lima and read its key from there")
	}
	if !strings.Contains(ps1, `--name $Distro --location $DistroDir`) ||
		!strings.Contains(ps1, `Join-Path $RepoWin 'data\wsl'`) {
		t.Error("start.ps1 must install the distro with --location <checkout>\\data\\wsl")
	}

	const quiet = `APT_QUIET=(DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 NEEDRESTART_MODE=a)`
	if !strings.Contains(sh, quiet) || !strings.Contains(setup, quiet) {
		t.Error("start.sh and setup.sh must define APT_QUIET")
	}
	if strings.Count(sh, `sudo env "${APT_QUIET[@]}"`) < 2 || strings.Count(setup, `sudo env "${APT_QUIET[@]}" apt-get`) < 2 {
		t.Error("every privileged apt path must run with APT_QUIET")
	}
	if !strings.Contains(ps1, "NEEDRESTART_SUSPEND=1") {
		t.Error("the start.ps1 bootstrap must silence needrestart too")
	}

	inst := read("install")
	if !strings.Contains(inst, `cp -R "$SRC/." "$DEST/dist/"`) ||
		!strings.Contains(inst, `Copy-Item -Recurse -Force -ErrorAction Stop (Join-Path $Src '*') (Join-Path $Dest 'dist')`) {
		t.Error("install must copy a preloaded <target>/dist into trustant/dist (bash and PowerShell)")
	}

	// install downloads into dist/ and stops: a start.sh run under `curl | bash`
	// can leave the terminal in raw mode (staircase output, no Ctrl-C).
	if strings.Contains(inst, `./start.sh <"$TTY"`) || strings.Contains(inst, `-File .\start.ps1`+"\n") {
		t.Error("install must not run start.sh / start.ps1")
	}
	for _, want := range []string{
		`https://pub.trustant.ai/truserverless/truserverless_${TRUSERVERLESS_VERSION}_${ARCH}.deb`,
		`https://pub.trustant.ai/truserverless/truserverless_${TsVersion}_${Arch}.deb`,
		`https://github.com/ollama/ollama/releases/download/v${OLLAMA_VERSION}/ollama-linux-${ARCH}.tar.zst`,
		`https://github.com/ollama/ollama/releases/download/v${OllamaVersion}/ollama-linux-${Arch}.tar.zst`,
		`* 1. BEFORE starting, close Claude Desktop or Codex.`,
		`* 2. Open a terminal, cd $DEST and type ./start.sh`,
		`* 2. Open PowerShell, cd $Dest and type .\start.ps1`,
		`with "Select your AI provider" opens.`,
		"* 8. You can uninstall everything with:\n*    cd $DEST ; ./uninstall.sh\n",
		"* 8. You can uninstall everything with:\n*    cd $Dest ; .\\uninstall.ps1\n",
		// an existing checkout is updated, then the message is shown again
		`git pull origin "${TRUSTANT_REF:-main}" || ! git submodule update --init --recursive`,
		`git pull origin $Ref`,
		`if ($LASTEXITCODE -eq 0) { git submodule update --init --recursive }`,
		"   next_steps\n   exit 0\n",
		"        & $NextSteps\n        return\n",
	} {
		if !strings.Contains(inst, want) {
			t.Errorf("install must contain %q", want)
		}
	}
}

// start.sh and start.ps1 open the browser once Trustant answers (issue #298),
// stop the waiter when run.sh ends, and honour TRUSTANT_NO_BROWSER.
func TestStartScriptsOpenBrowser(t *testing.T) {
	for file, wants := range map[string][]string{
		"../start.sh": {
			"browser_up\n", "browser_down\n", `"$opener" "$url"`,
			`TRUSTANT_NO_BROWSER`, `${DISPLAY:-}${WAYLAND_DISPLAY:-}`,
			`trap 'restore_tty; browser_down; mcp_down; proxy_down; stop_vm_end; exit 130' INT TERM`,
			// after the MCP installation, not next to it (issue #300)
			`while kill -0 "$mcp_pid" 2>/dev/null; do sleep 1; done`,
		},
		"../start.ps1": {
			`Start-Process $url`, `TRUSTANT_NO_BROWSER`, `Stop-Job $browserJob`,
			`http://trustant.127.0.0.1.nip.io:8910/`,
			`if ($upId) { Wait-Process -Id $upId -ErrorAction SilentlyContinue }`,
		},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s must contain %q", file, want)
			}
		}
	}
}

// Control-C on the host may not reach run.sh in the VM (the output goes through
// tee, so limactl shell has no terminal). start.sh stops a leftover run.sh, air
// and kubefwd before starting a new one, when run.sh returns and on Control-C,
// or two air fight over main/tmp/main (issue #352).
func TestStartScriptStopsLeftoverRunInVM(t *testing.T) {
	b, err := os.ReadFile("../start.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	at := strings.Index(s, "\nrun_in_vm() {")
	if at < 0 {
		t.Fatal("run_in_vm not found")
	}
	body := s[at:]
	body = body[:strings.Index(body, "\n}\n")]
	first, run, last := strings.Index(body, "stop_vm_run"), strings.Index(body, "bash ./run.sh"), strings.LastIndex(body, "\n  stop_vm_run\n")
	if first < 0 || run < first || last < run {
		t.Errorf("run_in_vm must call stop_vm_run before and after run.sh:\n%s", body)
	}
	for _, want := range []string{
		`trap 'restore_tty; stop_vm_run; browser_down; mcp_down; proxy_down; stop_vm_end; exit 130' INT TERM`,
		`pgrep -u "$me" -f 'bash [.]/run[.]sh$'`, // never the script that searches
		`readlink "/proc/$pid/cwd"`,              // only this checkout's run.sh
		"kill -TERM $pids",                       // run.sh cleans up after itself
		`pkill -TERM -u "$me" -x air`,
		"sudo -n pkill -INT -x kubefwd", // INT: kubefwd restores /etc/hosts
	} {
		if !strings.Contains(s, want) {
			t.Errorf("start.sh must contain %q", want)
		}
	}
}

// uninstall.sh / uninstall.ps1 (issue #300): confirmation first, then the VM
// (start -k), the MCP server (start.sh -M, start.ps1 -c), the trumcp binary, and the folder last
// - and only when it is a Trustant checkout.
func TestUninstallScripts(t *testing.T) {
	for file, order := range map[string][]string{
		"../uninstall.sh": {
			`! -f "$HERE/start.sh" || ! -d "$HERE/main"`,
			`read -r answer </dev/tty`,
			`./start.sh -k ||`,
			`./start.sh -M ||`,
			`rm -f "$HOME/.local/bin/trumcp"`,
			`rm -rf "$HERE"`,
		},
		"../uninstall.ps1": {
			`(Join-Path $Here 'start.ps1')`,
			`Read-Host 'Type yes to confirm'`,
			`$env:TRUSTANT_ASSUME_YES = '1'`,
			`-File $Start -k`,
			`-File $Start -c`,
			`-Filter 'trumcp.exe*'`,
			`Remove-Item -Recurse -Force $Here`,
		},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text, at := string(b), 0
		for _, want := range order {
			i := strings.Index(text[at:], want)
			if i < 0 {
				t.Fatalf("%s must contain %q after the previous step", file, want)
			}
			at += i
		}
		if !strings.Contains(text, "ALL YOUR APPS ARE DELETED") {
			t.Errorf("%s must warn that the apps are deleted", file)
		}
	}
	ps, err := os.ReadFile("../start.ps1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ps), `if ($env:TRUSTANT_ASSUME_YES -ne '1') {`) {
		t.Error("start.ps1 -k must skip its question when TRUSTANT_ASSUME_YES=1")
	}
}
