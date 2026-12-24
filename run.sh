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
# run.sh — dev loop, run INSIDE the trudev VM (see spec/run.md, spec/setup.md).
#
# The Go app and MCP servers run in the VM host namespace, outside k3s. One
# namespace-wide kubefwd supplies the service-name reachability written by
# `ops ide login`; production pods continue to use native Kubernetes DNS.
# Run ./setup.sh first to provision the toolchain + MCP servers.
#
cd "$(dirname "$0")"

# Go embeds _build.txt at compile time. Release builds create it in build.sh,
# while a fresh worktree has no copy because the file is intentionally ignored.
# Generate local metadata before Air starts so development works from a clean
# checkout. Inside Lima/WSL the mounted .git indirection may be unavailable, so
# an explicit override or a truthful development fallback is used there.
write_dev_build_metadata() {
    local version branch stream build worktree
    version="$(cat main/version.txt 2>/dev/null || printf 'dev')"
    branch="${TRUSTANT_BUILD_BRANCH:-$(git branch --show-current 2>/dev/null || true)}"
    if [[ -z "$branch" ]]; then
        worktree="$(basename "$PWD")"
        case "$worktree" in
            trustable-app-*) branch="${worktree#trustable-app-}" ;;
            *) branch="development" ;;
        esac
    fi
    stream="${TRUSTANT_BUILD_STREAM:-$branch}"
    build="${TRUSTANT_BUILD_TAG:-local_$(date +%y.%j.%H%M)}"
    printf 'Version: %s\nBuild: %s\nBranch: %s\nStream: %s\n' \
        "$version" "$build" "$branch" "$stream" > main/_build.txt
}

# Keep release metadata when the checkout is exactly the commit that produced
# it: that is how a local run proves the running app matches the tagged build.
# Any other state (untagged HEAD, a different tag, missing _build.txt)
# regenerates.
build_metadata_matches_head_tag() {
    local tag="$1"
    # WHY: an untagged HEAD yields an empty tag, and `grep ""` matches any
    # non-empty file -- without this guard a normal dev checkout would keep
    # stale release metadata forever.
    [[ -n "$tag" ]] || return 1
    [[ -s main/_build.txt ]] || return 1
    # -F: a tag like v0.4.0 is a literal, not a regex.
    grep -qF "$tag" main/_build.txt
}

ensure_build_metadata() {
    local tag
    tag="$(git describe --exact-match --tags HEAD 2>/dev/null || true)"
    if build_metadata_matches_head_tag "$tag"; then
        echo "Keeping _build.txt (matches HEAD tag $tag)"
        return 0
    fi
    write_dev_build_metadata
}

# This script is the dev loop and runs on Ubuntu or Debian 12+ only: the trudev
# Lima VM, a WSL2 trudev distro, or a native Ubuntu/Debian host (the same set
# start.sh accepts). The toolchain paths, apt-installed packages and local-k3s
# assumptions below hold nowhere else. Refuse anywhere else, and say what to do
# instead — on macOS/Windows the VM or distro is what provides Linux, so the
# answer there is start.sh/start.ps1, not this script.
# Failing here is clearer than failing midway through the dev loop.
# Prints nothing and succeeds on a supported distro; otherwise prints why not.
os_release_check() {
    [[ -r "${OS_RELEASE:-/etc/os-release}" ]] || return 1
    (
        . "${OS_RELEASE:-/etc/os-release}" 2>/dev/null || exit 1
        case "${ID:-}" in
            ubuntu) exit 0 ;;
            debian)
                [[ -z "${VERSION_ID:-}" || "${VERSION_ID%%.*}" -ge 12 ]] 2>/dev/null && exit 0
                echo "Debian ${VERSION_ID} is too old (need Debian 12+ or Ubuntu 24.04+)."
                exit 1 ;;
        esac
        [[ " ${ID_LIKE:-} " =~ [[:space:]](ubuntu|debian)[[:space:]] ]] && exit 0
        exit 1
    )
}
if ! os_check_msg="$(os_release_check)"; then
    case "$(uname -s)" in
        Darwin)
            echo "run.sh runs on Ubuntu or Debian 12+ only — this is macOS." >&2
            echo "Use ./start.sh: it boots the trudev VM, runs setup.sh and starts the dev loop inside it." >&2
            echo "To restart only the dev loop in a running VM: ./util/ssh.sh ./run.sh" >&2
            ;;
        CYGWIN*|MINGW*|MSYS*|Windows_NT)
            echo "run.sh runs on Ubuntu or Debian 12+ only — this is Windows." >&2
            echo "Use .\\start.ps1 from PowerShell: it creates the WSL2 trudev distro and starts the dev loop inside it." >&2
            ;;
        Linux)
            if [[ -n "$os_check_msg" ]]; then
                echo "run.sh: $os_check_msg" >&2
            else
                distro="$(. "${OS_RELEASE:-/etc/os-release}" 2>/dev/null && echo "${PRETTY_NAME:-$ID}")"
                echo "run.sh requires Ubuntu or Debian 12+ — this Linux is ${distro:-unsupported} and is not supported." >&2
            fi
            echo "Use a Debian 12+ or Ubuntu 24.04+ host, or run Trustant in the trudev VM (./start.sh on a supported host)." >&2
            ;;
        *)
            echo "run.sh runs on Ubuntu or Debian 12+ only — this system ($(uname -s)) is not supported." >&2
            echo "Use ./start.sh (macOS/Linux) or .\\start.ps1 (Windows)." >&2
            ;;
    esac
    exit 1
fi

# Replace release or verification metadata before starting Air unless HEAD is
# exactly the tag that metadata was built from. A reused worktree may otherwise
# carry an ignored _build.txt from an earlier, unrelated image build.
ensure_build_metadata

# main/ embeds LICENSE and NOTICE, whose only committed copies are at the repo
# root (go:embed cannot reach ../). Stage them so air can build; they are
# gitignored in main/.
cp LICENSE NOTICE main/

# Pre-#250 checkouts kept .env (and .env.default) at the repo root.
for f in .env .env.default; do
  if [[ -f "$f" && ! -e "main/$f" ]]; then
    mv "$f" "main/$f"
    echo "moved $f to main/$f (the server now lives in main/)"
  fi
done

source ./main/.env

# setup.sh persists the selected user-owned npm prefix, but running this script
# from the same non-interactive shell does not reload ~/.bashrc. Reconstruct the
# setup-owned PATH here so TruACP can spawn the pinned pi-acp and Pi binaries on
# the first run after setup as well as after a fresh login.
command -v npm &>/dev/null \
    || { echo "npm is missing — run ./setup.sh first" >&2; exit 1; }
NPM_GLOBAL_PREFIX="${NPM_CONFIG_PREFIX:-$(npm config get prefix 2>/dev/null || true)}"
if [[ -z "$NPM_GLOBAL_PREFIX" || "$NPM_GLOBAL_PREFIX" != /* ]]; then
    echo "npm global prefix is invalid — run ./setup.sh first" >&2
    exit 1
fi
export NPM_CONFIG_PREFIX="$NPM_GLOBAL_PREFIX"
export PATH="$HOME/.local/bin:$NPM_GLOBAL_PREFIX/bin:$PATH"
for runtime_command in pi pi-acp; do
    command -v "$runtime_command" &>/dev/null \
        || { echo "$runtime_command is missing from the configured npm prefix $NPM_GLOBAL_PREFIX — run ./setup.sh first" >&2; exit 1; }
done

# Put the Go dirs on PATH so `go` and `air` are found even in a non-interactive
# shell (Ubuntu's .bashrc returns early when non-interactive, so the PATH lines
# setup.sh appends there never run here). First source g's env if present to get
# GOROOT, then add the toolchain dir (GOROOT/bin) and the go install bin dir.
[ -s "$HOME/.g/env" ] && . "$HOME/.g/env"
add_go_dir() {
    [ -n "$1" ] || return 0
    case ":$PATH:" in *":$1:"*) ;; *) export PATH="$1:$PATH" ;; esac
}
if command -v go &>/dev/null; then
    add_go_dir "$(go env GOROOT)/bin"
    GO_BIN="$(go env GOBIN)"; [ -n "$GO_BIN" ] || GO_BIN="$(go env GOPATH)/bin"
    add_go_dir "$GO_BIN"
else
    # go not yet on PATH — fall back to g's default layout.
    add_go_dir "$HOME/.g/go/bin"
    add_go_dir "$HOME/go/bin"
fi


# 1. terminate all processes listening on ports 8910, 5173, 4096
for port in 8910 5173 4096; do
    lsof -ti :"$port" | xargs kill 2>/dev/null
done

# Process handles are initialized before traps so an early readiness failure
# cannot leave kubefwd or Air behind.
AIR_PID=""
KUBEFWD_PID=""
KUBEFWD_SUDO_PID=""
KUBEFWD_PID_FILE=""
KUBEFWD_LOG=""
KUBEFWD_RUNTIME_DIR=""

# State that must survive this process, so the NEXT run can finish a shutdown
# this one did not (closed terminal, dropped VM session, kill -9 of run.sh):
#   kubefwd.pid    the privileged kubefwd child; removed on a clean shutdown
#   hosts.kubefwd  /etc/hosts as it was before kubefwd added its entries
KUBEFWD_STATE_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/trustant/runtime"
KUBEFWD_SAVED_PID="$KUBEFWD_STATE_DIR/kubefwd.pid"
KUBEFWD_SAVED_HOSTS="$KUBEFWD_STATE_DIR/hosts.kubefwd"
KUBEFWD_KILLED=0

# kill_kubefwd PID — stop one kubefwd for good. SIGINT first: that is what lets
# kubefwd restore /etc/hosts and release its sockets. It does not always obey
# (a recurring hang at shutdown), so after 5 seconds it gets SIGKILL, and
# KUBEFWD_KILLED tells the caller to put /etc/hosts back itself. The comm check
# keeps a recycled PID from the saved file from hitting an unrelated process.
kill_kubefwd() {
    local pid="$1"
    [[ "$pid" =~ ^[0-9]+$ ]] || return 0
    [[ "$(ps -o comm= -p "$pid" 2>/dev/null)" == kubefwd ]] || return 0
    sudo -n kill -INT "$pid" 2>/dev/null || true
    for _ in $(seq 1 50); do
        sudo -n kill -0 "$pid" 2>/dev/null || return 0
        sleep 0.1
    done
    echo "kubefwd $pid ignored SIGINT; killing it (kill -9)"
    sudo -n kill -KILL "$pid" 2>/dev/null || true
    KUBEFWD_KILLED=1
    for _ in $(seq 1 20); do
        sudo -n kill -0 "$pid" 2>/dev/null || return 0
        sleep 0.1
    done
}

# A killed kubefwd leaves its Service names in /etc/hosts, pointing at dead
# loopback addresses. Put back the copy taken before it started.
restore_hosts() {
    [[ -s "$KUBEFWD_SAVED_HOSTS" ]] || return 0
    sudo -n cp "$KUBEFWD_SAVED_HOSTS" /etc/hosts 2>/dev/null \
        && echo "restored /etc/hosts as it was before kubefwd" \
        || echo "warning: could not restore /etc/hosts from $KUBEFWD_SAVED_HOSTS" >&2
}

# 6. wait until ^c and terminate everything
cleanup() {
    echo "Shutting down..."
    if [[ -n "$AIR_PID" ]]; then
        kill "$AIR_PID" 2>/dev/null
    fi
    if [[ "$KUBEFWD_PID" =~ ^[0-9]+$ ]]; then
        # WHY: $! belongs to sudo, not to the privileged kubefwd child. Signal
        # the recorded child directly so it restores /etc/hosts and releases
        # forwarded sockets before an immediate development restart; one that
        # does not obey is killed and /etc/hosts restored here.
        kill_kubefwd "$KUBEFWD_PID"
        if [[ "$KUBEFWD_KILLED" == 1 ]]; then restore_hosts; fi
        rm -f "$KUBEFWD_SAVED_PID"
    elif [[ -n "$KUBEFWD_SUDO_PID" ]]; then
        # WHY: an error before the child publishes its PID must still release
        # the sudo supervisor instead of making EXIT cleanup wait forever.
        kill -INT "$KUBEFWD_SUDO_PID" 2>/dev/null || true
    fi
    if [[ -n "$KUBEFWD_SUDO_PID" ]]; then
        for _ in $(seq 1 50); do
            kill -0 "$KUBEFWD_SUDO_PID" 2>/dev/null || break
            sleep 0.1
        done
        kill -TERM "$KUBEFWD_SUDO_PID" 2>/dev/null || true
        wait "$KUBEFWD_SUDO_PID" 2>/dev/null || true
    fi
    for port in 8910 5173 4096; do
        lsof -ti :"$port" | xargs kill 2>/dev/null
    done
    wait 2>/dev/null
    [[ -z "$KUBEFWD_RUNTIME_DIR" ]] || rm -rf "$KUBEFWD_RUNTIME_DIR"
    echo "Done."
}

# 2. SIGINT/SIGTERM exit through the single EXIT cleanup path, so normal
# failures and Ctrl-C have identical ownership semantics.
trap cleanup EXIT
# HUP too: a closed terminal or dropped VM session must not skip the cleanup.
trap 'exit 130' INT TERM HUP

# 2b. sanity: k3s must be up and the openserverless namespace present. Do NOT call
#     ./start.sh here — that is macOS-only and provisions the VM from the host.
KUBECONFIG_FILE="$HOME/.ops/tmp/kubeconfig"
if [[ ! -f "$KUBECONFIG_FILE" ]]; then
    echo "kubeconfig missing at $KUBECONFIG_FILE — run ./setup.sh first"; exit 1
fi
# Prefer a standalone kubectl; k3s does not always symlink one, so fall back to
# `sudo k3s kubectl` (which reads the root-owned /etc/rancher/k3s/k3s.yaml).
if command -v kubectl &>/dev/null; then
    KUBECTL_CMD=(kubectl)
elif command -v k3s &>/dev/null; then
    KUBECTL_CMD=(sudo -n k3s kubectl)
else
    echo "neither kubectl nor k3s found — is the VM package healthy?"; exit 1
fi
kube() {
    KUBECONFIG="$KUBECONFIG_FILE" "${KUBECTL_CMD[@]}" "$@"
}
if ! kube get ns openserverless &>/dev/null; then
    echo "k3s not ready or openserverless namespace missing — is the VM package healthy?"; exit 1
fi

# 2c. Start one forwarder for the complete namespace. WHY: separate kubefwd
# processes each allocate their first service to the same loopback address and
# race for ports; trustant-svc is excluded because it would steal 8910/4096/5173.
command -v kubefwd &>/dev/null \
    || { echo "kubefwd is missing — run ./start.sh (macOS or native Linux) or install the pinned version before run.sh" >&2; exit 1; }
FORWARD_PROBE_SERVICE="$(
    kube -n openserverless get services \
        -o custom-columns=NAME:.metadata.name --no-headers 2>/dev/null \
        | awk '$1 != "trustant-svc" { print $1; exit }'
)"
if [[ -z "$FORWARD_PROBE_SERVICE" ]]; then
    echo "no openserverless service is available for kubefwd readiness (trustant-svc is intentionally excluded)" >&2
    exit 1
fi
# WHY: kubefwd holds loopback addresses and /etc/hosts entries. A forwarder left
# by a previous run (closed shell, dropped VM session, a run that died before its
# trap was armed) makes the one spawned below exit within milliseconds, and its
# sudo supervisor is then gone before it can record the child PID -- the
# "kubefwd supervisor exited before recording its child PID" abort. Step 1's lsof
# sweep cannot catch this: kubefwd excludes trustant-svc precisely so it never
# binds 8910/5173/4096.
#
# kill_kubefwd sends SIGINT first, since kubefwd restores /etc/hosts on INT, and
# SIGKILL only to one that ignores it. A saved PID file means the previous run
# never finished its shutdown, so /etc/hosts may still carry its entries even
# when no process is left: restore it then, and after any SIGKILL.
reap_stale_kubefwd() {
    local pids pid unclean=0
    mapfile -t pids < <({ pgrep -x kubefwd; cat "$KUBEFWD_SAVED_PID"; } 2>/dev/null | sort -u)
    [[ -f "$KUBEFWD_SAVED_PID" ]] && unclean=1
    if [[ "${#pids[@]}" -gt 0 ]] && pgrep -x kubefwd >/dev/null 2>&1; then
        echo "Terminating leftover kubefwd process(es) from a previous run..."
    fi
    for pid in "${pids[@]}"; do
        kill_kubefwd "$pid"
    done
    if [[ "$unclean" == 1 || "$KUBEFWD_KILLED" == 1 ]]; then restore_hosts; fi
    KUBEFWD_KILLED=0
    rm -f "$KUBEFWD_SAVED_PID"
    [[ "${#pids[@]}" -gt 0 ]] || return 0
    # Bounded final drain so the spawn below cannot race a forwarder that is
    # still exiting and has not yet released its sockets.
    for _ in $(seq 1 50); do
        pgrep -x kubefwd >/dev/null 2>&1 || return 0
        sleep 0.1
    done
    # Non-fatal: let the readiness path below produce the real diagnostic with
    # its log tail rather than inventing a second way to refuse to start.
    echo "warning: a kubefwd process is still running; startup may fail" >&2
}

reap_stale_kubefwd

# No kubefwd is running now: this is the /etc/hosts a forced kill restores.
mkdir -p "$KUBEFWD_STATE_DIR"
cp /etc/hosts "$KUBEFWD_SAVED_HOSTS"

KUBEFWD_RUNTIME_DIR="$(mktemp -d -t trustant-kubefwd.XXXXXX)"
KUBEFWD_LOG="$KUBEFWD_RUNTIME_DIR/kubefwd.log"
KUBEFWD_PID_FILE="$KUBEFWD_RUNTIME_DIR/kubefwd.pid"
: >"$KUBEFWD_LOG"
# WHY: sudo is only a supervisor here. The root shell records its own PID and
# then execs kubefwd, preserving that PID as the process run.sh must supervise.
# The PID file starts absent inside a private directory: Linux can reject root
# writes to a user-created regular file directly under sticky /tmp.
sudo -n sh -c 'printf "%s\n" "$$" >"$1"; shift; exec "$@"' sh \
    "$KUBEFWD_PID_FILE" kubefwd svc \
    -f 'metadata.name!=trustant-svc' \
    --kubeconfig "$KUBECONFIG_FILE" \
    -n openserverless >"$KUBEFWD_LOG" 2>&1 &
KUBEFWD_SUDO_PID=$!

for _ in $(seq 1 50); do
    [[ -s "$KUBEFWD_PID_FILE" ]] && break
    if ! kill -0 "$KUBEFWD_SUDO_PID" 2>/dev/null; then
        echo "kubefwd supervisor exited before recording its child PID:" >&2
        tail -n 80 "$KUBEFWD_LOG" >&2
        exit 1
    fi
    sleep 0.1
done
KUBEFWD_PID="$(cat "$KUBEFWD_PID_FILE" 2>/dev/null || true)"
if [[ ! "$KUBEFWD_PID" =~ ^[0-9]+$ ]]; then
    echo "kubefwd did not publish a valid child PID:" >&2
    tail -n 80 "$KUBEFWD_LOG" >&2
    exit 1
fi
# Saved at start, outside the temporary directory, for the next run's reaper.
printf '%s\n' "$KUBEFWD_PID" >"$KUBEFWD_SAVED_PID"

KUBEFWD_READY=false
for _ in $(seq 1 60); do
    if ! sudo -n kill -0 "$KUBEFWD_PID" 2>/dev/null; then
        echo "kubefwd exited before it became ready:" >&2
        tail -n 80 "$KUBEFWD_LOG" >&2
        exit 1
    fi
    if getent ahostsv4 "$FORWARD_PROBE_SERVICE" 2>/dev/null \
        | awk '{print $1}' | grep -q '^127\.'; then
        KUBEFWD_READY=true
        break
    fi
    sleep 1
done
if [[ "$KUBEFWD_READY" != true ]]; then
    echo "kubefwd readiness timed out: ${FORWARD_PROBE_SERVICE} did not resolve to a loopback address" >&2
    tail -n 80 "$KUBEFWD_LOG" >&2
    exit 1
fi
echo "kubefwd ready for namespace openserverless (excluding trustant-svc)"

# 2d. ensure the local (CPU) ollama is serving on :11434 (OLLAMA_ENDPOINT).
#     start.sh installs it in the VM (owned by another user), so probe the port
#     system-wide with `ss` — unprivileged `lsof -i` only sees this user's own
#     sockets and would miss it, spawning a second server that fails to bind.
if ! ss -ltn 2>/dev/null | grep -q ':11434 '; then
    echo "Starting ollama serve..."
    ollama serve &
fi

# Own the roots themselves so empty directories and hidden Trustant state are
# handled without an unmatched `*` warning on the first clean run.
# A relative path in .env is relative to main/, where the server runs.
in_main() { case "$1" in /*) printf '%s\n' "$1" ;; *) printf '%s\n' "$PWD/main/$1" ;; esac; }
sudo chown -Rf "$(id -u):$(id -g)" "$(in_main "$WORKSPACE_DIR")" "$(in_main "$WORKBENCH_DIR")"

# 3. launch air in background (hot-reloads the Go binary on :8910)
# air builds main/ (its .air.toml and tmp/ live there); pushd keeps the job in
# this shell so AIR_PID is air itself, not a subshell.
pushd main >/dev/null
air &
AIR_PID=$!
popd >/dev/null

# 5. Trustant handles Ollama Cloud sign-in from the web UI via
#    /api/ollama-connect. Do not call `ops trustant signin` here: that helper
#    can invoke legacy Docker-based Ollama commands that are not valid for Lima
#    dev environments.
#
# Resolve the host-reachable URL, in order:
#   1. the current.ip start.sh wrote — on a native Linux host this is the LAN
#      address, so the printed URL also works from another machine;
#   2. lima0, the host<->guest interface start.sh sets up in the VM, whose
#      address is what the Mac browser can reach;
#   3. 127.0.0.1, correct for a local-only browser.
SUPPORT_IP_FILE="${XDG_CONFIG_HOME:-$HOME/.config}/trustant/current.ip"
IP="$(cat "$SUPPORT_IP_FILE" 2>/dev/null | tr -d '[:space:]')"
[[ -n "$IP" ]] || IP="$(ip -4 -o addr show lima0 2>/dev/null | awk '{print $4}' | cut -d/ -f1)"
[[ -n "$IP" ]] || IP="127.0.0.1"
URL="http://trustant.${IP}.nip.io:8910/"

# Started by start.sh / start.ps1 (TRUSTANT_FROM_START=1, issues #281, #331)
# nothing is printed here: `trumcp --up` on the host waits for the server, the
# MCP server and the current app, and then prints the one closing block (URL,
# MCP server, how to interrupt and restart), so the two do not interleave.
if [[ "${TRUSTANT_FROM_START:-}" != 1 ]]; then
    # Wait until air has built and the server is actually listening on :8910, then
    # print the URL LAST so it is not buried under air's build output.
    SERVER_UP=false
    for _ in $(seq 1 60); do
        if ss -ltn 2>/dev/null | grep -q ':8910 '; then SERVER_UP=true; break; fi
        sleep 1
    done
    echo ""
    if [[ "$SERVER_UP" == true ]]; then
        echo "Trustant is running. open this URL in your browser:"
        echo "    $URL"
    else
        # air stays up after a failed build and rebuilds on the next .go change, so
        # this is not fatal — but it must not be announced as running.
        echo "Trustant is NOT running: nothing listens on :8910 after 60 seconds."
        echo "Look for a build error above; air rebuilds when a .go file changes. Then open:"
        echo "    $URL"
    fi
    echo "Interrupt with ^C"
    # WSL is restarted from PowerShell; Lima and native Ubuntu from start.sh.
    if [[ -n "${WSL_DISTRO_NAME:-}" ]] || grep -qi microsoft /proc/version 2>/dev/null; then
        echo "Use .\\start.ps1 to restart"
    else
        echo "Use ./start.sh to restart"
    fi
    echo ""
fi

# wait until ^c
wait "$AIR_PID"
