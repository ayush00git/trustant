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
# start.sh — bring up a Trustant development environment. Two hosts, one script,
# selected by `uname -s` (see spec/start.md):
#
#   macOS  — provisions a local Trustant VM with Lima and wires it up so the
#            rest of the tooling (ssh.sh, setup.sh, build.sh, publish.sh) finds
#            it exactly where the macOS app would put it:
#            ~/Library/Application Support/Trustant/.
#   Linux  — no VM. Ubuntu/Debian already IS the environment, so the same
#            initialization runs directly on this host: install the Trustant
#            .deb when absent (a different installed version is purged after
#            confirmation), then ollama/kubefwd/gh, the k3s host-rewrite
#            proxy, the support files, and setup.sh.
#
# Plain run:   macOS boots a plain Ubuntu VM (vz), then installs the Trustant
#              .deb (k3s + helpers) inside it, installs a CPU-only ollama host
#              (localhost:11434, pinned to the image's OLLAMA_VERSION), ensures
#              gh via apt in-VM, writes the VM ip/apihost/ssh key to the
#              Trustant support dir, runs setup.sh in-VM, and finally runs
#              ./run.sh in the VM (foreground — Ctrl-C stops the dev server
#              and the VM; a VM found running is stopped and restarted).
#              Linux does the same minus everything that only makes sense
#              against a VM, and stops before run.sh (just run it yourself).
#   ./start.sh
#
# VS Code:     opens this folder in the VM over Remote-SSH instead of running
#              run.sh. Accepted and ignored on Linux, where the sources are
#              already local.
#   ./start.sh -v
#
#              -v never registers the MCP server: only a plain run (until
#              Ctrl-C) and -m (until -c) do.
#
# MCP:         same as a plain run, but finishes without run.sh or VS Code and
#              registers the MCP server in the agents found (kept until -c).
#   ./start.sh -m
#
# Stop:        stops the VM without deleting it, so a later ./start.sh restarts
#              it (no reinstall). macOS only.
#   ./start.sh -s
#
# Teardown:    stops and deletes the VM. macOS only.
#   ./start.sh -k
#
# The ~4GB package is downloaded+cached on the HOST (under dist/) before the
# VM boots, then copied in and installed over `limactl shell`. Installing this
# way — rather than as a Lima `provision` script — avoids limactl start's ~10min
# readiness timeout, and caching on the host makes re-runs skip the download.
# The VM itself lives in ./data/lima (LIMA_HOME).
# On Linux the same cached .deb is copied into /tmp, installed straight into
# this machine with sudo, and the /tmp copy removed.
#
# The ~1.5GB ollama release tarball is cached in dist/ the same way and for the
# same reason: dist/ outlives the VM, so `./start.sh -k && ./start.sh` reinstalls
# both from disk instead of re-downloading ~5.5GB.
#
set -euo pipefail

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; NC='\033[0m'
ok()   { echo -e "${GREEN}✓ $1${NC}"; }
warn() { echo -e "${YELLOW}⚠ $1${NC}"; }
fail() { echo -e "${RED}✗ $1${NC}"; exit 1; }

cd "$(dirname "$0")"

# Host dispatch. macOS runs the Lima path; Ubuntu/Debian runs everything
# natively. Any other OS is unsupported — the whole flow is apt/dpkg-based.
NATIVE_LINUX=false
case "$(uname -s)" in
  Darwin) ;;
  Linux)  NATIVE_LINUX=true ;;
  *) fail "start.sh supports macOS (Lima VM) and Ubuntu Linux, not $(uname -s)" ;;
esac

# The macOS app's support dir is a fixed Apple location; on Linux there is no
# such app, so the same files (current.ip, apihost, size.vm) live under XDG
# config. configure.go's apihostFilePath() resolves the identical path per OS.
if $NATIVE_LINUX; then
  SUPPORT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/trustant"
else
  SUPPORT_DIR="$HOME/Library/Application Support/Trustant"
fi
# The size of the VM, one line "<memory GiB>:<cpus>", written by -c and read
# when the VM is created.
SIZE_FILE="$SUPPORT_DIR/size.vm"
SIZE_DEFAULT="8:4"

usage() {
  cat <<USAGE
Usage: ./start.sh [-h | -m | -M | -v | -s | -k | -c<mem>[:<cpu>]]

  (none)  provision (or start) the dev environment, run ./run.sh, then check the
          MCP server and register it in Claude Code and Claude Desktop; Ctrl-C
          stops the dev server, removes the MCP server from them and stops the
          VM; a VM found running is stopped first and restarted (macOS)
  -m      provision and register the MCP server in Claude Code and Claude
          Desktop (kept until -M), but finish without ./run.sh and without
          VS Code
  -M      deregister the MCP server from Claude Code and Claude Desktop
          (trumcp -C -D) and delete ~/.local/bin/trumcp
  -v      provision and open VS Code on the VM over Remote-SSH instead of
          ./run.sh, without registering the MCP server (macOS; on Linux it only
          provisions)
  -s      stop the VM, keeping it; ./start.sh restarts it (macOS only)
  -k      stop and DELETE the VM (macOS only)
  -c<mem>[:<cpu>]
          save the size of the VM, memory in GiB and number of CPUs (default 4),
          e.g. -c16:8, in size.vm in the configuration folder; the next start
          that creates or starts the VM uses it (default $SIZE_DEFAULT; a running VM:
          -s first). A bare -c prints it
  -h      this help, then the size of the VM and, when the VM answers a
          ping, where the MCP server is registered

The VM lives in ./data/lima, downloads are cached in ./dist.
On Windows use .\\start.ps1 (.\\start.ps1 -h).
USAGE
}

# Sets VM_MEMORY (GiB) and VM_CPUS from size.vm; a missing or invalid file is
# (re)written as the default.
read_vm_size() {
  local size=""
  if [[ -f "$SIZE_FILE" ]]; then size="$(tr -d '[:space:]' <"$SIZE_FILE")"; fi
  if [[ ! "$size" =~ ^[1-9][0-9]*:[1-9][0-9]*$ ]]; then
    [[ -z "$size" ]] || warn "$SIZE_FILE: invalid size '$size', reset to $SIZE_DEFAULT"
    size="$SIZE_DEFAULT"
    mkdir -p "$SUPPORT_DIR"
    printf '%s\n' "$size" >"$SIZE_FILE"
  fi
  VM_MEMORY="${size%%:*}"
  VM_CPUS="${size##*:}"
}

case "${1:-}" in
  ''|-m|-v|-s|-k) ;;
  -h|--help)
    usage
    read_vm_size
    echo
    echo "VM size: ${VM_MEMORY} GiB memory, ${VM_CPUS} CPUs ($SIZE_FILE)"
    # The MCP list only when the VM answers: one ping of current.ip, 1s.
    IP=""
    if [[ -f "$SUPPORT_DIR/current.ip" ]]; then IP="$(tr -d '[:space:]' <"$SUPPORT_DIR/current.ip")"; fi
    if $NATIVE_LINUX; then PING_WAIT=-W; else PING_WAIT=-t; fi
    if [[ -z "$IP" ]] || ! ping -c 1 "$PING_WAIT" 1 "$IP" >/dev/null 2>&1; then
      echo "MCP server: not shown, the VM is not reachable (${IP:-no current.ip})"
      exit 0
    fi
    echo "MCP server:"
    if [[ -x "$HOME/.local/bin/trumcp" ]]; then
      "$HOME/.local/bin/trumcp" -l 2>&1 | sed 's/^/  /' || true
    else
      echo "  not installed (./start.sh -m registers it)"
    fi
    exit 0 ;;
  # Deregister the MCP server: touches no VM, so it runs before any check.
  -M)
    TRUMCP="$HOME/.local/bin/trumcp"
    if [[ ! -x "$TRUMCP" ]]; then
      warn "$TRUMCP not found: no MCP installation to remove"
      exit 0
    fi
    "$TRUMCP" -C -D || warn "trumcp -C -D reported errors"
    rm -f "$TRUMCP"
    ok "MCP server removed from Claude Code and Claude Desktop, and $TRUMCP deleted"
    echo "  restart them to drop it; ./start.sh -m registers it again (./start.sh: while it runs)"
    exit 0 ;;
  # Save the VM size: touches no VM either. -c16:8 and -c 16:8 are the same.
  -c*)
    SIZE="${1#-c}"
    if [[ -z "$SIZE" && $# -gt 1 ]]; then SIZE="$2"; fi
    if [[ -z "$SIZE" ]]; then
      read_vm_size
      echo "VM size: ${VM_MEMORY} GiB memory, ${VM_CPUS} CPUs ($SIZE_FILE)"
      exit 0
    fi
    if [[ ! "$SIZE" =~ ^[1-9][0-9]*(:[1-9][0-9]*)?$ ]]; then
      usage >&2; fail "invalid size '$SIZE': use -c<memory GiB>[:<cpus>], e.g. -c16:8"
    fi
    [[ "$SIZE" == *:* ]] || SIZE="$SIZE:${SIZE_DEFAULT##*:}"
    mkdir -p "$SUPPORT_DIR"
    printf '%s\n' "$SIZE" >"$SIZE_FILE"
    ok "VM size saved: ${SIZE%%:*} GiB memory, ${SIZE##*:} CPUs ($SIZE_FILE)"
    if $NATIVE_LINUX; then
      warn "this host runs Trustant natively, without a VM: the size is not used"
    else
      echo "  to have your VM pick up the change, stop and restart it: ./start.sh -s, then ./start.sh"
    fi
    exit 0 ;;
  *) usage >&2; fail "unknown option: $1" ;;
esac

# A provisioning run (not -s/-k, which would wipe the log you want to read) is
# copied to ./start.log, truncated at each start. tee ignores INT/TERM so the
# cleanup after a Ctrl-C can still write.
case "${1:-}" in ''|-m|-v) exec > >(trap '' INT TERM; tee start.log) 2>&1 ;; esac

VM_NAME="trudev"
# The VM lives in this checkout, under data/lima, not in ~/.lima: LIMA_HOME
# moves Lima's whole home (instances and _config), and every limactl call below
# inherits it. A VM left in ~/.lima by an older start.sh is ignored, not moved.
export LIMA_HOME="$(pwd)/data/lima"
LIMA_KEY="$LIMA_HOME/_config/user"           # shared identity limactl ssh uses
# The cluster package is published on pub.trustant.ai under a fixed naming
# scheme, truserverless_<version>_<arch>.deb, so the URL is built directly from
# the pinned version and the host arch — there is no index to resolve.
TRUSERVERLESS_BASE_URL="https://pub.trustant.ai/truserverless"
# main/truserverless.txt pins WHICH package version gets installed, so it is a hard
# pin: unlike TRUSTANT_VERSION below there is no "unknown" fallback, because an
# empty value here would silently install something other than what the repo
# declares. A missing or bogus pin must fail loudly instead.
TRUSERVERLESS_VERSION="$(head -n1 main/truserverless.txt 2>/dev/null | tr -d '[:space:]')"
[[ -n "$TRUSERVERLESS_VERSION" ]] \
  || fail "main/truserverless.txt not found or empty — it must pin the Trustant Serverless package version (e.g. 0.1.0+f1553b)"
# The release identity lives in main/version.txt (tagged form, e.g. v0.4.0) and is the
# single source shared with build.sh/hotfix.sh/run.sh. It identifies the Trustant
# APP release and is unrelated to TRUSERVERLESS_VERSION above, which identifies
# the cluster package — the two version files are deliberately separate. The
# numeric form is used, so strip the leading "v".
TRUSTANT_VERSION="$(head -n1 main/version.txt 2>/dev/null | tr -d '[:space:]')"
TRUSTANT_VERSION="${TRUSTANT_VERSION#v}"
if [[ -z "$TRUSTANT_VERSION" ]]; then
  TRUSTANT_VERSION="unknown"
  warn "main/version.txt not found or empty"
fi
DIST_DIR="dist"                              # host-side cache (.deb + ollama tarball)

# CPU-only ollama is installed as a host process in the VM (localhost:11434); the
# app mostly uses cloud models. Defaults to the image's version (the ARG line in
# image/Dockerfile) so the VM matches the container — set OLLAMA_VERSION here or
# in the environment to override it. The ~1.5GB release tarball is cached on the
# HOST under dist/ (like the .deb), so destroying and recreating the VM installs
# from disk instead of downloading again; changing the version below just names a
# different cache entry and downloads that one once.
OLLAMA_VERSION="${OLLAMA_VERSION:-$(grep -m1 '^ARG OLLAMA_VERSION=' image/Dockerfile 2>/dev/null | cut -d= -f2 | tr -d ' ')}"
GH_VERSION="$(grep -m1 '^ARG GH_VERSION=' image/Dockerfile 2>/dev/null | cut -d= -f2 | tr -d ' ')"

# Keep the release identity and both supported archive digests in source so a
# clean VM never depends on a mutable "latest" asset.
KUBEFWD_VERSION="1.25.16"
KUBEFWD_SHA_AMD64="07275cad05b2427069071160125b8cb29e94dd44582f685ce6d966fa9e7fb7d7"
KUBEFWD_SHA_ARM64="e01ade02d919be2c7e306543f0a65de2e629c254ef16b51ecb45830b0044a3e8"

# The current macOS user + the folder start.sh runs from. Both are mirrored into
# the VM: a guest user with the same name and UID owns a virtiofs mount of this
# folder at the same path, so files edited in the VM keep the host's ownership.
HOST_USER="$(id -un)"
HOST_UID="$(id -u)"
MOUNT_DIR="$(pwd)"
ENV_FILE="$MOUNT_DIR/main/.env"
ENV_DIST_FILE="$MOUNT_DIR/main/.env.dist"

# setup.sh runs inside a VM that only mounts this worktree. A worktree's .git
# file may point outside that mount, so source submodules must be initialized on
# the macOS host before the guest starts; setup.sh then consumes plain files and
# never follows host-only Git metadata.
ensure_source_submodules() {
  # WHY: acp may already be populated while its nested pi-acp fork is
  # still empty. Test the leaf explicitly so a reused worktree cannot reach the
  # VM setup with an incomplete runtime source tree.
  if [[ ! -f "$MOUNT_DIR/main/mcp/package.json" ||
        ! -f "$MOUNT_DIR/main/acp/package.json" ||
        ! -f "$MOUNT_DIR/main/acp/pi-acp/package.json" ]]; then
    echo "--- Initializing runtime source submodules on the host ---"
    # -c ... is inherited by the clone/checkout git runs per submodule, so a
    # fresh Windows checkout lands as LF instead of needing the repair below.
    git -C "$MOUNT_DIR" -c core.autocrlf=false -c core.eol=lf \
      submodule update --init --recursive main/mcp main/acp \
      || fail "failed to initialize mcp/acp submodules"
  fi
  [[ -f "$MOUNT_DIR/main/mcp/package.json" ]] || fail "mcp submodule source is unavailable"
  [[ -f "$MOUNT_DIR/main/acp/package.json" ]] || fail "acp submodule source is unavailable"
  [[ -f "$MOUNT_DIR/main/acp/pi-acp/package.json" ]] || fail "nested pi-acp fork source is unavailable"
  ok "runtime source submodules are available"
  normalize_submodule_eol
}

# Git for Windows ships core.autocrlf=true in its SYSTEM config, and .gitattributes
# does not cross a submodule boundary — each submodule is its own repository with
# its own working tree and its own attributes. So the repo-root `* text=auto
# eol=lf` protects this repo only, and every submodule still checks out CRLF.
# bash then reads `#!/bin/sh\r` and reports the shebang interpreter as missing:
#   ./setup.sh: line NNN: ./setup.sh: cannot execute: required file not found
# Pin LF per submodule and repair any working tree that is still CRLF. A no-op on
# macOS and Linux, where autocrlf is off to begin with.
normalize_submodule_eol() {
  # A tree downloaded by ./install as tarballs is not a git checkout: nothing to fix.
  git -C "$MOUNT_DIR" rev-parse --is-inside-work-tree &>/dev/null || return 0
  git -C "$MOUNT_DIR" submodule foreach --quiet --recursive '
    git config core.autocrlf false
    git config core.eol lf
    # Only files stored as LF but checked out as CRLF are damaged; a submodule
    # that genuinely commits CRLF must be left exactly as it is.
    if git ls-files --eol | grep -q "^i/lf[[:space:]]\{1,\}w/crlf"; then
      if [ -n "$(git status --porcelain)" ]; then
        echo "WARNING: $displaypath has CRLF line endings but uncommitted changes." >&2
        echo "         Commit or stash them, then: git -C $displaypath checkout --force -- ." >&2
      else
        git rm --cached -rq .
        git reset --hard -q
        echo "repaired CRLF line endings in $displaypath"
      fi
    fi
  ' || fail "could not normalize submodule line endings"
  ok "submodules are checked out with LF line endings"
}

# The provisioning payloads below are plain Ubuntu bash and identical on both
# hosts — the only difference is WHERE they run. These two wrappers are that
# difference, so every payload heredoc stays host-agnostic.
#
#   run_privileged VAR=val ... <<'GUEST'   — as root, in the VM (macOS) or here (Linux)
#   run_guest      <cmd> [args...]         — as the normal user, same choice
#
# APT_QUIET is passed to every payload: these blocks run with no pty, so
# apt's needrestart hook would print its "Restarting services..." report with
# bare LFs (a staircase whenever the host tty is raw) — besides being pointless
# on a fresh machine.
APT_QUIET=(DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 NEEDRESTART_MODE=a)
run_privileged() {
  if $NATIVE_LINUX; then
    sudo -n env "${APT_QUIET[@]}" "$@" bash -euo pipefail -s
  else
    limactl shell "$VM_NAME" sudo env "${APT_QUIET[@]}" "$@" bash -euo pipefail -s
  fi
}

# Defensive: a provisioning child that leaves the terminal in a raw mode would
# garble everything after it, run.sh included. No-op without a terminal.
# Under `curl | bash` install.sh hands us /dev/tty as stdin, so any
# `limactl shell` that inherits it runs `ssh -t` and switches the host tty to
# raw; an ssh that dies uncleanly leaves it raw and every later line
# staircases. Non-interactive calls therefore read </dev/null, and only
# setup.sh and run.sh keep the terminal, with restore_tty before and after.
restore_tty() {
  [[ -t 0 ]] && stty sane 2>/dev/null || true
}
# Issue #360: a plain start (the one that ends with run.sh) owns the VM. It is
# stopped on Ctrl-C at any point once it is up, and when run.sh returns; -m and
# -v leave it running on purpose. VM_UP is set when this run has it running.
VM_UP=0
stop_vm() {
  limactl stop "$VM_NAME" >/dev/null 2>&1 \
    || limactl stop -f "$VM_NAME" >/dev/null 2>&1 || return 1
  kill_stale_vms
}
# No-op on native Linux, with -m/-v and before the VM is up. Never fatal.
stop_vm_end() {
  [[ "$VM_UP" == 1 && "${RUN_APP:-0}" == 1 ]] || return 0
  VM_UP=0
  trap '' INT TERM   # a second Ctrl-C must not leave the VM half stopped
  echo "--- Stopping VM '$VM_NAME' ---"
  if stop_vm; then ok "VM '$VM_NAME' stopped — ./start.sh restarts it"
  else warn "could not stop VM '$VM_NAME': ./start.sh -s"; fi
}
# On Ctrl-C/TERM restore the tty too; the EXIT traps below still run.
trap 'restore_tty; stop_vm_end; exit 130' INT TERM

# ^C during limactl start leaves Lima's detached hostagent booting the VM.
# Shut it down; a VM created by this run is deleted, since the next run would
# otherwise take the existing-VM path and skip provisioning. See issue #220.
start_vm() {
  local on_abort="$1"; shift
  trap "start_vm_abort $on_abort" INT TERM
  restore_tty
  local rc=0
  limactl start "$@" || rc=$?
  trap 'restore_tty; stop_vm_end; exit 130' INT TERM
  restore_tty
  [[ $rc == 0 ]] && VM_UP=1
  return $rc
}

start_vm_abort() {
  trap - INT TERM
  restore_tty
  echo; warn "interrupted — shutting down VM '$VM_NAME'"
  limactl stop -f "$VM_NAME" >/dev/null 2>&1 || true
  if [[ "$1" == delete ]]; then
    limactl delete -f "$VM_NAME" >/dev/null 2>&1 || true
  fi
  kill_stale_vms
  exit 130
}

# Issue #290: a hostagent that outlives its instance (a stop or delete that did
# not reach it) keeps its VM running, and every `trudev` VM gets the same MAC
# and so the same IP: the host then reaches a VM without the dev server part of
# the time, and :8910 flaps. Kill every hostagent of this instance dir except
# the one in ha.pid; the VM is an XPC service of the hostagent and ends with it.
# Never fatal, silent when there is none.
kill_stale_vms() {
  local pidfile="$LIMA_HOME/$VM_NAME/ha.pid" keep pids n
  keep="$(tr -d '[:space:]' 2>/dev/null <"$pidfile" || true)"
  stale_vm_pids() {
    ps -axwwo pid=,command= 2>/dev/null | awk -v f="--pidfile $pidfile " -v keep="$keep" \
      'index($0, "limactl hostagent") && index($0, f) && $1 != keep {print $1}' || true
  }
  pids="$(stale_vm_pids)"
  [[ -n "$pids" ]] || return 0
  warn "stopping leftover '$VM_NAME' VMs that Lima no longer tracks (hostagent pid: $(echo $pids))"
  # shellcheck disable=SC2086
  kill $pids 2>/dev/null || true
  for n in 1 2 3 4 5 6 7 8 9 10; do
    pids="$(stale_vm_pids)"
    [[ -n "$pids" ]] || break
    sleep 1
  done
  if [[ -n "$pids" ]]; then
    # shellcheck disable=SC2086
    kill -9 $pids 2>/dev/null || true
  fi
  ok "leftover VMs stopped"
}

run_guest() {
  if $NATIVE_LINUX; then
    "$@"
  else
    limactl shell "$VM_NAME" "$@"
  fi
}

# Ensure the k3s API serving cert covers the host-reachable lima0 IP, so any
# host-side kubeconfig using that address verifies. The in-VM setup keeps its
# local 127.0.0.1 endpoint; this SAN is only for host-side `kubectl`/`ops`.
# Idempotent: only regenerates the cert when the IP isn't a SAN yet.
ensure_tls_san() {
  local IP="$1"
  echo "--- Ensuring k3s API cert covers $IP ---"
  run_privileged IP="$IP" <<'GUEST'
# Already a SAN on the live cert? then nothing to do.
if echo | openssl s_client -connect "127.0.0.1:6443" 2>/dev/null \
     | openssl x509 -noout -text 2>/dev/null \
     | grep -q "IP Address:${IP}\b"; then
  echo "cert already covers ${IP}"
  exit 0
fi
mkdir -p /etc/rancher/k3s
# Merge the SAN into any existing tls-san config (don't clobber other entries).
if [ -f /etc/rancher/k3s/config.yaml ] && grep -q '^tls-san:' /etc/rancher/k3s/config.yaml; then
  grep -qF "- ${IP}" /etc/rancher/k3s/config.yaml || \
    sed -i "/^tls-san:/a\\  - ${IP}" /etc/rancher/k3s/config.yaml
else
  printf 'tls-san:\n  - %s\n' "${IP}" >> /etc/rancher/k3s/config.yaml
fi
# Force k3s to reissue the serving cert with the new SAN: drop the dynamic-cert
# state and the on-disk serving cert so k3s regenerates both on restart.
rm -f /var/lib/rancher/k3s/server/tls/dynamic-cert.json \
      /var/lib/rancher/k3s/server/tls/serving-kube-apiserver.crt \
      /var/lib/rancher/k3s/server/tls/serving-kube-apiserver.key
systemctl restart k3s
# Wait for the API to come back.
for _ in $(seq 1 30); do
  k3s kubectl get --raw='/readyz' >/dev/null 2>&1 && break
  sleep 2
done
echo "cert now covers ${IP}"
GUEST
  ok "k3s API cert covers $IP"
}

# Deploy (idempotently) an nginx reverse proxy into k3s that captures requests
# addressed to the VM by IP and rewrites the Host header onto the *.miniops.me
# names traefik's ingresses actually match. Reachable from the host at:
#   http://<ip>:8080                    -> Host: miniops.me
#   http://<label>.<ip>.nip.io:8080     -> Host: <label>.miniops.me
# It forwards to traefik's in-cluster ClusterIP, so traefik keeps owning :80
# untouched. Port 8080 is outside the package's :80/:443/:6443 firewall DROP.
apply_reverse_proxy() {
  local IP="$1"
  local ipre="${IP//./\\.}"   # dotted IP escaped for the nginx regex
  echo "--- Deploying host-rewrite reverse proxy into k3s ---"
  run_privileged IP="$IP" IPRE="$ipre" <<'GUEST'
# Resolve traefik's ClusterIP:port (the upstream we proxy to).
TRAEFIK_IP="$(k3s kubectl get svc -n kube-system traefik -o jsonpath='{.spec.clusterIP}')"
[ -n "$TRAEFIK_IP" ] || { echo "traefik ClusterIP not found" >&2; exit 1; }

# nginx maps the incoming Host to the miniops.me name traefik expects:
#   <ip> / <ip>.nip.io                 -> miniops.me
#   <label>.<ip>.nip.io                -> <label>.miniops.me
# The default (anything else) is passed through unchanged.
k3s kubectl apply -f - <<YAML
apiVersion: v1
kind: ConfigMap
metadata:
  name: apihost-proxy
  namespace: openserverless
data:
  nginx.conf: |
    user nginx;
    worker_processes auto;
    events { worker_connections 1024; }
    http {
      resolver 10.43.0.10 valid=30s;
      map \$host \$upstream_host {
        default                                      \$host;
        "~^(?:www\\.)?${IPRE}(?::\\d+)?\$"            miniops.me;
        "~^(?:www\\.)?${IPRE}\\.nip\\.io(?::\\d+)?\$" miniops.me;
        "~^(?<label>[^.]+)\\.${IPRE}\\.nip\\.io(?::\\d+)?\$" \${label}.miniops.me;
      }
      server {
        listen 8080;
        location / {
          proxy_http_version 1.1;
          proxy_set_header Host \$upstream_host;
          proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
          proxy_set_header X-Forwarded-Proto \$scheme;
          # TruACP streams session updates over /ws. HTTP/1.1 alone does not
          # preserve an Upgrade across this extra Lima proxy hop, so forwarding
          # the browser headers is required to avoid turning /ws into a 404 GET.
          proxy_set_header Upgrade \$http_upgrade;
          proxy_set_header Connection "upgrade";
          proxy_buffering off;
          proxy_request_buffering off;
          proxy_read_timeout 600s;
          proxy_send_timeout 600s;
          proxy_pass http://${TRAEFIK_IP}:80;
        }
      }
    }
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: apihost-proxy
  namespace: openserverless
spec:
  replicas: 1
  selector:
    matchLabels: { app: apihost-proxy }
  template:
    metadata:
      labels: { app: apihost-proxy }
    spec:
      containers:
        - name: nginx
          image: nginx:1.27-alpine
          ports: [{ containerPort: 8080 }]
          volumeMounts:
            - name: conf
              mountPath: /etc/nginx/nginx.conf
              subPath: nginx.conf
      volumes:
        - name: conf
          configMap: { name: apihost-proxy }
---
apiVersion: v1
kind: Service
metadata:
  name: apihost-proxy
  namespace: openserverless
spec:
  type: LoadBalancer
  selector: { app: apihost-proxy }
  ports:
    - name: http
      port: 8080
      targetPort: 8080
YAML

# Roll the deployment so a changed ConfigMap (new IP) is picked up.
k3s kubectl -n openserverless rollout restart deploy/apihost-proxy

# WSL can leave the old pod wedged in Terminating — its sandbox teardown never
# completes against that kernel — and `rollout status` then sits on
#   Waiting for deployment "apihost-proxy" rollout to finish:
#   1 old replicas are pending termination...
# until it times out, which under `set -e` aborts the whole run at a step that is
# otherwise idempotent. Drop the pods outright (the Deployment recreates them) so
# the wait only ever tracks a fresh ReplicaSet. --ignore-not-found keeps this a
# no-op on a first install, where there is no pod yet.
k3s kubectl -n openserverless delete pod -l app=apihost-proxy \
  --force --grace-period=0 --ignore-not-found

k3s kubectl -n openserverless rollout status deploy/apihost-proxy --timeout=300s
echo "reverse proxy deployed (upstream traefik ${TRAEFIK_IP}:80)"
GUEST
  ok "reverse proxy listening on :8080"
}

# Resolve + cache the ollama release tarball for the guest arch into dist/,
# downloading it only when the cache entry is absent. Sets the global
# OLLAMA_TARBALL (empty when there is nothing usable, which leaves ensure_ollama
# on its upstream-installer path).
#
# WHY this is cached at all: upstream's install.sh always re-downloads ~1.5GB and
# offers no local-artifact option, so `./start.sh -k && ./start.sh` used to pay
# for the whole thing again. dist/ lives on the host — outside the VM's lifetime
# — so a recreated VM reuses it, exactly as it does for the ~4GB .deb.
ensure_ollama_tarball() {
  OLLAMA_TARBALL=""
  [[ -n "${OLLAMA_VERSION:-}" ]] || {
    warn "OLLAMA_VERSION is empty — not caching the ollama tarball"
    return 0
  }

  local ARCH URL TMP
  # The guest runs the host arch (vz on macOS, this machine on Linux/WSL).
  case "$(uname -m)" in
    arm64|aarch64) ARCH=arm64 ;;
    x86_64|amd64)  ARCH=amd64 ;;
    *) warn "unsupported ollama architecture: $(uname -m) — falling back to the upstream installer"; return 0 ;;
  esac

  OLLAMA_TARBALL="${DIST_DIR}/ollama-${OLLAMA_VERSION}-linux-${ARCH}.tar.zst"
  mkdir -p "$DIST_DIR"

  if [[ -s "$OLLAMA_TARBALL" ]]; then
    ok "Using cached ollama tarball: $OLLAMA_TARBALL"
    return 0
  fi

  URL="https://github.com/ollama/ollama/releases/download/v${OLLAMA_VERSION}/ollama-linux-${ARCH}.tar.zst"
  echo "--- Downloading ollama ${OLLAMA_VERSION} (~1.5GB) -> $OLLAMA_TARBALL ---"
  # Download to a temp file then move into place, so an interrupted download
  # never leaves a truncated cache entry that later runs would trust.
  TMP="${OLLAMA_TARBALL}.part"
  if ! curl -fL --retry 3 -o "$TMP" "$URL"; then
    rm -f "$TMP"
    warn "ollama download failed — falling back to the upstream installer"
    OLLAMA_TARBALL=""
    return 0
  fi
  mv "$TMP" "$OLLAMA_TARBALL"
  ok "Downloaded $OLLAMA_TARBALL"
}

# Install ollama as a host process, pinned to OLLAMA_VERSION, and enable its
# service so it serves on localhost:11434 (the app's OLLAMA_ENDPOINT).
# In the VM this is necessarily CPU-only — Apple's vz gives the Linux guest no
# GPU passthrough — which is fine since the app mostly uses cloud models.
# Idempotent: skips the install when ollama is already present at the pinned version.
#
# Installs from the host-cached tarball (ensure_ollama_tarball) when there is
# one, so a rebuilt VM never re-downloads. The extraction and the systemd unit
# below reproduce what upstream's install.sh does for this case; when no cache
# entry is available it falls back to that installer unchanged.
ensure_ollama() {
  if $NATIVE_LINUX; then
    echo "--- Ensuring ollama on this host (localhost:11434) ---"
  else
    echo "--- Ensuring CPU ollama in the VM (localhost:11434) ---"
  fi

  # Check before ensure_ollama_tarball, so an installed ollama costs no ~1.5GB download (issue #302).
  if run_privileged OLLAMA_VERSION="${OLLAMA_VERSION:-}" <<'GUEST'
have="$(command -v ollama >/dev/null 2>&1 && ollama --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1 || true)"
[ -n "$have" ] && [ -f /etc/systemd/system/ollama.service ] && { [ -z "$OLLAMA_VERSION" ] || [ "$have" = "$OLLAMA_VERSION" ]; } && echo "ollama already installed (${have})"
GUEST
  then return 0; fi

  ensure_ollama_tarball

  # The guest sees the worktree at the same path it has on the host, so the
  # cache entry needs no copy — pass its path straight through.
  run_privileged \
    OLLAMA_VERSION="${OLLAMA_VERSION:-}" \
    OLLAMA_TARBALL="${OLLAMA_TARBALL:+$MOUNT_DIR/$OLLAMA_TARBALL}" \
    <<'GUEST'
have="$(command -v ollama >/dev/null 2>&1 && ollama --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1 || true)"
# "Installed" means the whole install, not just a bin/ollama that reports its
# version: the unit is the last file written, by this script and by upstream's
# install.sh alike, so without it a previous install did not finish (issue #285).
if [ -n "$have" ] && [ -f /etc/systemd/system/ollama.service ] && { [ -z "$OLLAMA_VERSION" ] || [ "$have" = "$OLLAMA_VERSION" ]; }; then
  echo "ollama already installed (${have})"
elif [ -n "$OLLAMA_TARBALL" ] && [ -s "$OLLAMA_TARBALL" ]; then
  echo "installing ollama ${OLLAMA_VERSION} from the host cache"
  command -v zstd >/dev/null 2>&1 || {
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq && apt-get install -y -qq zstd
  }
  # Extract into a staging dir on the same filesystem and move into place only
  # once the whole archive is out. Reading the tarball off the mount fails
  # transiently on WSL (drvfs: "zstd: error 37 : Read error"), and extracting
  # straight into /usr/local then left a bin/ollama without its lib/ollama,
  # which the version check above accepted on the next start. So: retried, and
  # a failed attempt leaves /usr/local exactly as it was.
  attempt=1
  while :; do
    staging="$(mktemp -d /usr/local/.ollama-XXXXXX)"
    if zstd -d -c "$OLLAMA_TARBALL" | tar -xf - -C "$staging" && [ -x "$staging/bin/ollama" ]; then
      break
    fi
    rm -rf "$staging"
    if [ "$attempt" -ge 3 ]; then
      echo "could not extract $OLLAMA_TARBALL after $attempt attempts" >&2
      exit 1
    fi
    echo "extracting the ollama tarball failed (attempt $attempt of 3), retrying in 5s" >&2
    attempt=$((attempt + 1))
    sleep 5
  done
  # Same layout upstream installs: bin/ollama + lib/ollama/* under /usr/local,
  # with the stale lib/ollama removed first so an upgrade cannot mix versions.
  install -o0 -g0 -m755 -d /usr/local/bin /usr/local/lib
  rm -rf /usr/local/lib/ollama
  if [ -d "$staging/lib/ollama" ]; then mv "$staging/lib/ollama" /usr/local/lib/ollama; fi
  mv -f "$staging/bin/ollama" /usr/local/bin/ollama
  rm -rf "$staging"

  # The service account and unit upstream's install.sh would have created.
  id ollama >/dev/null 2>&1 || useradd -r -s /bin/false -U -m -d /usr/share/ollama ollama
  cat >/etc/systemd/system/ollama.service <<'UNIT'
[Unit]
Description=Ollama Service
After=network-online.target

[Service]
ExecStart=/usr/local/bin/ollama serve
User=ollama
Group=ollama
Restart=always
RestartSec=3
Environment="PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

[Install]
WantedBy=default.target
UNIT
  systemctl daemon-reload
else
  echo "no cached ollama tarball — using the upstream installer"
  curl -fsSL https://ollama.com/install.sh >/tmp/ollama-install.sh
  env OLLAMA_VERSION="$OLLAMA_VERSION" bash /tmp/ollama-install.sh
  rm -f /tmp/ollama-install.sh
fi
# Make sure the service is up on 127.0.0.1:11434, however it was installed.
systemctl enable --now ollama 2>/dev/null || true
GUEST
  if $NATIVE_LINUX; then
    ok "ollama serving on localhost:11434"
  else
    ok "ollama serving on localhost:11434 in the VM"
  fi
}

# Install the exact Linux kubefwd consumed by repository-root run.sh. WHY:
# Trustant and its MCP children execute outside k3s in development, while
# production runs inside a pod; a checked release binary gives the development
# host temporary service reachability without mutating its permanent resolver
# configuration.
ensure_kubefwd() {
  if $NATIVE_LINUX; then
    echo "--- Ensuring kubefwd ${KUBEFWD_VERSION} on this host ---"
  else
    echo "--- Ensuring kubefwd ${KUBEFWD_VERSION} in the VM ---"
  fi
  run_privileged \
    KUBEFWD_VERSION="$KUBEFWD_VERSION" \
    KUBEFWD_SHA_AMD64="$KUBEFWD_SHA_AMD64" \
    KUBEFWD_SHA_ARM64="$KUBEFWD_SHA_ARM64" \
    <<'GUEST'
installed_version="$(
  /usr/local/bin/kubefwd version 2>/dev/null \
    | grep -oE 'v?[0-9]+\.[0-9]+\.[0-9]+' | head -1 | sed 's/^v//' || true
)"
if [ "$installed_version" = "$KUBEFWD_VERSION" ]; then
  echo "kubefwd ${installed_version} already installed"
  exit 0
fi

case "$(uname -m)" in
  x86_64|amd64)
    archive_arch="x86_64"
    expected_sha="$KUBEFWD_SHA_AMD64"
    ;;
  aarch64|arm64)
    archive_arch="arm64"
    expected_sha="$KUBEFWD_SHA_ARM64"
    ;;
  *)
    echo "unsupported kubefwd architecture: $(uname -m)" >&2
    exit 1
    ;;
esac

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT
archive="$tmp_dir/kubefwd.tar.gz"
url="https://github.com/txn2/kubefwd/releases/download/v${KUBEFWD_VERSION}/kubefwd_Linux_${archive_arch}.tar.gz"
curl -fsSL --retry 3 -o "$archive" "$url"
printf '%s  %s\n' "$expected_sha" "$archive" | sha256sum -c -
tar -C "$tmp_dir" -xzf "$archive"
[ -x "$tmp_dir/kubefwd" ] || {
  echo "kubefwd archive did not contain an executable" >&2
  exit 1
}

# Install then rename on the same filesystem so an interrupted update cannot
# leave /usr/local/bin/kubefwd partially written.
install -m 0755 "$tmp_dir/kubefwd" "/usr/local/bin/.kubefwd-${KUBEFWD_VERSION}.tmp"
mv -f "/usr/local/bin/.kubefwd-${KUBEFWD_VERSION}.tmp" /usr/local/bin/kubefwd
installed_version="$(
  /usr/local/bin/kubefwd version 2>/dev/null \
    | grep -oE 'v?[0-9]+\.[0-9]+\.[0-9]+' | head -1 | sed 's/^v//' || true
)"
[ "$installed_version" = "$KUBEFWD_VERSION" ] || {
  echo "kubefwd validation failed: expected ${KUBEFWD_VERSION}, got ${installed_version:-unknown}" >&2
  exit 1
}
GUEST
  ok "kubefwd ${KUBEFWD_VERSION} installed at /usr/local/bin/kubefwd"
}

# Bootstrap gh with apt during provisioning so a fresh environment has the CLI
# even before setup.sh applies the pinned runtime convergence.
ensure_gh_apt() {
  if $NATIVE_LINUX; then
    echo "--- Ensuring GitHub CLI via apt on this host ---"
  else
    echo "--- Ensuring GitHub CLI via apt in the VM ---"
  fi
  run_privileged <<'GUEST'
export DEBIAN_FRONTEND=noninteractive
if dpkg-query -W -f='${Status}' gh 2>/dev/null | grep -q 'install ok installed'; then
  echo "gh apt package already installed"
  exit 0
fi
# Some distro archives do not carry gh: use GitHub's own apt repository.
type -p wget >/dev/null || { apt-get update -qq && apt-get install -y -qq wget; }
mkdir -p -m 755 /etc/apt/keyrings
out="$(mktemp)"
wget -nv -O "$out" https://cli.github.com/packages/githubcli-archive-keyring.gpg
install -m 0644 "$out" /etc/apt/keyrings/githubcli-archive-keyring.gpg
rm -f "$out"
mkdir -p -m 755 /etc/apt/sources.list.d
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" \
  > /etc/apt/sources.list.d/github-cli.list
apt-get update -qq
apt-get install -y -qq gh
GUEST
  if $NATIVE_LINUX; then
    ok "GitHub CLI apt package is installed"
  else
    ok "GitHub CLI apt package is installed in the VM"
  fi
}

# jq is installed during provisioning — not only because the tooling reads JSON,
# but because wait_for_openwhisk below parses /api/info with it and must not be
# the thing that discovers jq is missing.
ensure_jq() {
  if $NATIVE_LINUX; then
    echo "--- Ensuring jq via apt on this host ---"
  else
    echo "--- Ensuring jq via apt in the VM ---"
  fi
  run_privileged <<'GUEST'
export DEBIAN_FRONTEND=noninteractive
if command -v jq >/dev/null 2>&1; then
  echo "jq already installed ($(jq --version 2>/dev/null))"
  exit 0
fi
apt-get update -qq
apt-get install -y -qq jq
GUEST
  if $NATIVE_LINUX; then
    ok "jq is installed"
  else
    ok "jq is installed in the VM"
  fi
}

# Strip the obsolete OPS_BRANCH/OPS_REPO managed block from the shell rc files of
# both accounts that get a shell here: the mirrored dev user and the package's
# 'trustant' user.
#
# WHY this exists at all rather than just deleting the writer: `ops` resolves its
# task source from the binary itself now (installed via n7s.co/get-ops-tru, which
# pins trustable-ai/openserverless-task), but the binary still lets both
# variables OVERRIDE that default. An earlier start.sh wrote this block on every
# run pinning nuvolaris/bestia, so every existing machine carries it and dropping
# the writer alone would leave them all silently on the wrong fork forever.
#
# Removal only — no replacement block is ever written. Idempotent and silent when
# there is nothing to remove. See spec/start.md.
remove_ops_env() {
  local where=" in the VM"
  if $NATIVE_LINUX; then where=""; fi
  echo "--- Removing obsolete OPS_BRANCH/OPS_REPO exports from .profile/.bashrc${where} ---"

  run_privileged HOST_USER="$HOST_USER" <<'GUEST'
BEGIN="# >>> trustant ops env >>>"
END="# <<< trustant ops env <<<"
seen=""
removed=0

for u in "$HOST_USER" trustant; do
  # Skip an account that does not exist: 'trustant' is created by the package,
  # and on a native host HOST_USER may already BE trustant.
  id "$u" >/dev/null 2>&1 || continue
  case " $seen " in *" $u "*) continue ;; esac
  seen="$seen $u"

  # Resolve the real home from passwd — never assume /home/$u. Lima hands the
  # mirrored user a suffixed home (e.g. /home/msciab.guest) to avoid colliding
  # with the virtiofs mount, so the assumed path would miss the real rc files.
  home="$(getent passwd "$u" | cut -d: -f6)"
  [ -n "$home" ] && [ -d "$home" ] || continue

  for rc in "$home/.profile" "$home/.bashrc"; do
    # Unlike the writer this replaced, do NOT create a missing rc file: there is
    # nothing to remove from one, and creating it would leave a stray root-owned
    # file behind.
    [ -f "$rc" ] || continue
    grep -qF "$BEGIN" "$rc" 2>/dev/null || continue

    awk -v b="$BEGIN" -v e="$END" '
      $0==b {skip=1; next} $0==e {skip=0; next} !skip {print}' "$rc" > "$rc.tmp"

    # Preserve the file's existing owner and mode rather than assuming them: this
    # runs privileged, so a plain mv would hand the user's rc file to root.
    cat "$rc.tmp" > "$rc"
    rm -f "$rc.tmp"
    echo "$rc: removed OPS_BRANCH/OPS_REPO block"
    removed=$((removed+1))
  done
done

[ "$removed" -eq 0 ] && echo "no OPS_BRANCH/OPS_REPO block present"
exit 0
GUEST
  ok "obsolete OPS_BRANCH/OPS_REPO exports removed from .profile/.bashrc"
}

# Install the host-rewrite proxy catch-all with ./util/proxy.sh (see
# spec/17-proxy.md) rather than `ops truinst proxy install`, so the configuration
# lives in this repo and is reviewable here. It installs nginx with apt-get and
# serves :8911, rewriting Host to <label>.miniops.me for the upstream.
#
# Must still run AFTER setup.sh, which supplies the toolchain and kubeconfig the
# surrounding steps depend on. Idempotent — the site file is regenerated in full
# on every run.
#
# Fatal on failure: without the catch-all the app is unreachable through the
# reverse proxy, and a warning here would only defer that confusion to the user.
ensure_openserverless_proxy() {
  local where=" in the VM"
  if $NATIVE_LINUX; then where=""; fi
  echo "--- Installing the host-rewrite proxy catch-all${where} ---"
  # `bash ./util/proxy.sh` rather than `./util/proxy.sh`: on WSL the exec bit of a
  # Windows-hosted file depends on the automount options, so a checkout can
  # present the script as non-executable however git records its mode.
  if $NATIVE_LINUX; then
    bash ./util/proxy.sh || fail "proxy.sh failed"
  else
    # Same invocation style as the setup.sh call: as the mirrored user, in the
    # mounted repo dir, so the script is the worktree's own copy.
    limactl shell --workdir "$MOUNT_DIR" "$VM_NAME" bash ./util/proxy.sh </dev/null \
      || fail "proxy.sh failed in the VM"
  fi
  ok "host-rewrite proxy catch-all installed"
}

# A ready k3s API and a present openserverless namespace do not mean OpenWhisk serves
# requests yet — the controller comes up minutes later. Block here until the
# apihost is actually usable, in two stages, so the failure says which one lost:
#   1. http://miniops.me answers at all (traefik + ingress are wired)
#   2. http://miniops.me/api/info reports description "OpenWhisk" (the controller
#      itself is serving, not just some other backend behind the same ingress)
# Runs where the cluster is: inside the VM on macOS, on this host on Linux.
wait_for_openwhisk() {
  local where=" in the VM"
  if $NATIVE_LINUX; then where=""; fi
  echo "--- Waiting for OpenWhisk on http://miniops.me${where} ---"
  run_guest bash -euo pipefail -s <<'GUEST'
TRIES=150      # x4s = 10 minutes per stage
DELAY=4

# Stale CNI host-port rules (issue #294). The package's preloaded cluster was
# built with another node IP: k3s's first start brings up the svclb pods
# (hostPorts 80/443 for traefik, 8080 for apihost-proxy) and the CNI portmap
# plugin writes their CNI-HOSTPORT-DNAT rules; then k3s notices the node IP
# changed and exits on purpose so systemd restarts it, skipping the CNI
# teardown. The restarted k3s appends the new pods' rules BEHIND the stale
# ones, and iptables takes the first match: :80 goes to a dead pod IP for good
# and stage 1 below never passes. Drop every rule whose sandbox (the id in the
# portmap comment) is gone — never by IP, a live pod may reuse an old one.
# Idempotent and never fatal: the probes still say what is wrong.
prune_stale_hostports() {
  local live rules line id chain ports target
  live="$(sudo -n k3s crictl pods -q 2>/dev/null || true)"
  [ -n "$live" ] || return 0
  rules="$(sudo -n iptables -t nat -S CNI-HOSTPORT-DNAT 2>/dev/null | grep '^-A' || true)"
  [ -n "$rules" ] || return 0
  while IFS= read -r line; do
    id="$(printf '%s\n' "$line" | sed -n 's/.*id: \\"\([0-9a-f]*\)\\".*/\1/p')"
    chain="${line##* }"
    [ -n "$id" ] && [ -n "$chain" ] || continue
    grep -qx "$id" <<<"$live" && continue
    ports="$(printf '%s\n' "$line" | grep -o 'dports [0-9,]*' || true)"
    target="$(sudo -n iptables -t nat -S "$chain" 2>/dev/null | grep -o 'to-destination [0-9.:]*' | head -1 || true)"
    # The rule spec is re-parsed by the shell to undo the quoting of -S.
    if eval "sudo -n iptables -t nat -D CNI-HOSTPORT-DNAT ${line#-A CNI-HOSTPORT-DNAT }" 2>/dev/null; then
      sudo -n iptables -t nat -F "$chain" 2>/dev/null || true
      sudo -n iptables -t nat -X "$chain" 2>/dev/null || true
      echo "stale host-port rule for ${ports#dports } -> ${target#to-destination } removed (sandbox ${id:0:12} is gone)"
    else
      echo "could not remove stale host-port rule in $chain: $line" >&2
    fi
  done <<<"$rules"
}

up=0
failed=0
prune_stale_hostports
for _ in $(seq 1 $TRIES); do
  if curl -fsS -m 5 -o /dev/null http://miniops.me; then up=1; break; fi
  # k3s may still have been in its node-IP restart when we pruned: look again.
  failed=$((failed + 1))
  [ $((failed % 10)) -ne 0 ] || prune_stale_hostports
  sleep $DELAY
done
[ "$up" = 1 ] || { echo "http://miniops.me never answered" >&2; exit 1; }
echo "http://miniops.me is answering"

ready=0
for _ in $(seq 1 $TRIES); do
  desc="$(curl -fsS -m 5 http://miniops.me/api/info 2>/dev/null | jq -r .description 2>/dev/null || true)"
  if [ "$desc" = "OpenWhisk" ]; then ready=1; break; fi
  sleep $DELAY
done
[ "$ready" = 1 ] || {
  echo "http://miniops.me/api/info never reported description OpenWhisk (last: ${desc:-none})" >&2
  exit 1
}
GUEST
  ok "OpenWhisk is serving on http://miniops.me${where}"
}

# setup.sh enforces the pinned gh runtime version from image/Dockerfile. start.sh
# must fail before declaring the environment ready when gh is missing or drifted.
ensure_gh() {
  if $NATIVE_LINUX; then
    echo "--- Verifying GitHub CLI ---"
  else
    echo "--- Verifying GitHub CLI in the VM ---"
  fi
  run_privileged GH_VERSION="${GH_VERSION:-}" <<'GUEST'
command -v gh >/dev/null 2>&1 || {
  echo "gh is missing after setup.sh" >&2
  exit 1
}
if [ -n "${GH_VERSION:-}" ]; then
  have="$(gh --version 2>/dev/null | awk 'NR==1{print $3}' || true)"
  [ "$have" = "$GH_VERSION" ] || {
    echo "gh version mismatch: expected ${GH_VERSION}, got ${have:-unknown}" >&2
    exit 1
  }
fi
GUEST
  local where=" in the VM"
  if $NATIVE_LINUX; then where=""; fi
  if [[ -n "${GH_VERSION:-}" ]]; then
    ok "GitHub CLI ${GH_VERSION} available${where}"
  else
    ok "GitHub CLI available${where}"
  fi
}

# Seed .env from .env.dist when absent, so the file exists before anything reads
# it. Never overwrite an existing .env — it holds the user's real credentials.
#
# A straight copy: .env.dist ships no <placeholder> values, so the result already
# satisfies setup.sh step 1, which hard-fails on any value still in that shape.
# Should a placeholder ever be reintroduced there, the check below names it
# rather than letting setup.sh abort mid-run.
ensure_env_file() {
  echo "--- Checking .env ---"
  # Pre-#250 checkouts kept .env (and .env.default) at the repo root. Move them
  # rather than seeding a fresh main/.env that points at an empty workspace.
  local f
  for f in .env .env.default; do
    if [[ -f "$MOUNT_DIR/$f" && ! -e "$MOUNT_DIR/main/$f" ]]; then
      mv "$MOUNT_DIR/$f" "$MOUNT_DIR/main/$f" || fail "could not move $f to main/$f"
      warn "moved $f to main/$f (the server now lives in main/)"
    fi
  done
  if [[ -f "$ENV_FILE" ]]; then
    ok ".env already present at $ENV_FILE"
    return 0
  fi
  [[ -f "$ENV_DIST_FILE" ]] || fail ".env.dist not found at $ENV_DIST_FILE — cannot seed .env"

  cp "$ENV_DIST_FILE" "$ENV_FILE" || fail "could not write $ENV_FILE"
  ok "created .env from .env.dist"

  # Anything <placeholder>-shaped would abort setup.sh; surface it now.
  if grep -qE '^[A-Za-z_][A-Za-z0-9_]*=<.*>$' "$ENV_FILE"; then
    warn "set these values in .env before continuing:"
    grep -nE '^[A-Za-z_][A-Za-z0-9_]*=<.*>$' "$ENV_FILE" | sed 's/^/    /'
  fi
}

# Refresh host-visible VM connection metadata and SSH access files.
refresh_support_files() {
  echo "--- Reading VM IP ---"
  local IP
  IP="$(limactl shell "$VM_NAME" hostname -I </dev/null 2>/dev/null | tr ' ' '\n' \
          | grep -E '^192\.168\.252\.' | head -1 || true)"
  if [[ -z "$IP" ]]; then
    # Fallback: address on the lima0 interface, whatever its subnet.
    IP="$(limactl shell "$VM_NAME" bash -c \
      "ip -4 -o addr show lima0 2>/dev/null | awk '{print \$4}' | cut -d/ -f1" </dev/null 2>/dev/null || true)"
  fi
  [[ -n "$IP" ]] || fail "could not determine host-reachable VM IP"
  ok "VM IP: $IP"

  echo "--- Writing Trustant support files ---"
  mkdir -p "$SUPPORT_DIR"

  printf '%s' "$IP" > "$SUPPORT_DIR/current.ip"
  ok "wrote current.ip -> $IP"

  # Point the apihost through the host-rewrite proxy (:8080), not bare <ip>:80.
  # A plain http://<ip>/api/info would send Host: <ip>, which traefik doesn't
  # match (404). Via <ip>.nip.io:8080 the proxy rewrites Host -> miniops.me, and
  # subdomains derived from this base (e.g. <x>.<ip>.nip.io:8080) also route.
  local APIHOST="http://${IP}.nip.io:8080"
  printf '%s' "$APIHOST" > "$SUPPORT_DIR/apihost"
  ok "wrote apihost -> $APIHOST"

  [[ -f "$LIMA_KEY" ]] || fail "Lima identity not found at $LIMA_KEY"
  cp "$LIMA_KEY" "$SUPPORT_DIR/id_ed25519"
  chmod 0600 "$SUPPORT_DIR/id_ed25519"
  [[ -f "$LIMA_KEY.pub" ]] && cp "$LIMA_KEY.pub" "$SUPPORT_DIR/id_ed25519.pub"
  ok "copied Lima key -> id_ed25519"

  echo "Checking ssh to $USER@$IP (one quick try, 10s)..."
  if probe_ssh "$IP" 10; then
    ok "ssh reaches $USER@$IP"
  else
    warn "ssh could not connect yet (key auth may need a moment)"
  fi

  ensure_guest_user
  ensure_ssh_config "$IP"
}

# Can we run a command in the VM over plain ssh, with the identity that was just
# copied into the support dir?
#
# This deliberately does NOT go through ./util/ssh.sh. That script is the user-facing
# wrapper: it takes no command and always `exec bash`, so calling it here opened
# an interactive shell and blocked the rest of the start — `./start.sh -v` never
# reached the step that opens VS Code, and the user was left in a VM shell.
#
# It also does not go through run_guest/limactl, because what needs proving is
# specifically that *ssh* works with *that identity*: it is the path VS Code
# Remote-SSH takes, and limactl would succeed even when ssh could not connect.
#
# BatchMode keeps a missing or unauthorized key a failure instead of a password
# prompt that would hang an unattended start.
#
# The whole attempt is bounded by $2 seconds (default 30), not just the TCP
# connect: when systemd-logind is wedged in the guest, sshd accepts the
# connection and authenticates, then pam_systemd stalls the session forever —
# ConnectTimeout never fires and an unbounded probe hangs the start (#178).
probe_ssh() {
  local IP="$1" secs="${2:-30}"
  run_bounded "$secs" ssh -n -i "$SUPPORT_DIR/id_ed25519" \
      -o BatchMode=yes -o StrictHostKeyChecking=no \
      -o UserKnownHostsFile=/dev/null -o ConnectTimeout=5 \
      -o ServerAliveInterval=2 -o ServerAliveCountMax=3 \
      "$USER@$IP" true >/dev/null 2>&1
}

# Run "$@", killing it after $1 seconds. macOS has no coreutils `timeout`.
# Returns the command's exit status, or non-zero when it was killed.
run_bounded() {
  local secs="$1"; shift
  "$@" &
  local pid=$!
  ( sleep "$secs"; kill "$pid" 2>/dev/null ) >/dev/null 2>&1 &
  local watcher=$!
  local rc=0
  wait "$pid" || rc=$?
  kill "$watcher" 2>/dev/null || true
  wait "$watcher" 2>/dev/null || true
  return "$rc"
}

# Three bounded ssh attempts against $1, each printed as it happens.
ssh_attempts() {
  local IP="$1" n
  for n in 1 2 3; do
    echo "  attempt $n/3: ssh $USER@$IP true (giving up after 30s)..."
    if probe_ssh "$IP" 30; then
      return 0
    fi
    echo "  attempt $n/3: no answer"
  done
  return 1
}

# Ubuntu 24.04's systemd-logind (255.4) can wedge on a stale pidfd: every ssh
# login then stalls in pam_systemd ("Failed to create session: Connection timed
# out") while `limactl shell` keeps working over its ControlMaster connection.
# Detect that through limactl and restart logind. Never fails the start itself.
#
# limactl may itself need a fresh ssh login, which a wedged logind stalls for
# ~25s, so the bounds are generous, and success is judged by re-checking logind
# rather than by the restart's exit status.
logind_answers() {
  run_bounded 60 limactl shell "$VM_NAME" sudo timeout 5 loginctl list-sessions >/dev/null 2>&1
}

heal_logind() {
  echo "--- Checking systemd-logind in the VM (a wedged logind stalls every ssh login; up to 60s) ---"
  if logind_answers; then
    echo "  systemd-logind answers — it is not the cause"
    return 0
  fi
  warn "systemd-logind is not answering — restarting it (sudo systemctl restart systemd-logind, up to 90s)"
  run_bounded 90 limactl shell "$VM_NAME" sudo systemctl restart systemd-logind >/dev/null 2>&1 || true
  echo "  re-checking systemd-logind after the restart..."
  if logind_answers; then
    ok "systemd-logind restarted and answering"
  else
    warn "systemd-logind still not answering after the restart"
  fi
}

# Print what is known about why ssh is failing, then fail the start.
ssh_diagnostic() {
  local IP="$1"
  echo "--- SSH diagnostic ---"
  echo "  target:      $USER@$IP  (identity: $SUPPORT_DIR/id_ed25519)"
  echo "  VM status:   $(limactl list --format '{{.Status}}' "$VM_NAME" 2>/dev/null || echo unknown)"
  if nc -z -G 5 "$IP" 22 >/dev/null 2>&1; then
    echo "  port 22:     open (sshd accepts connections — the stall is after login)"
  else
    echo "  port 22:     NOT reachable (wrong IP, VM network down, or sshd not running)"
  fi
  if logind_answers; then
    echo "  logind:      answering"
  else
    echo "  logind:      NOT answering (even after a restart)"
  fi
  echo "  last sshd/pam errors in the VM:"
  run_bounded 30 limactl shell "$VM_NAME" sudo journalctl -b --no-pager -n 200 2>/dev/null \
    | grep -E 'sshd|pam_systemd' | tail -5 | sed 's/^/    /' || true
  echo "  try:         ./start.sh -s && ./start.sh -v   (reboot the VM)"
  echo "  or:          ./start.sh -k && ./start.sh      (rebuild it from scratch)"
  fail "ssh could not reach the VM at $IP — see the diagnostic above"
}

# Wait until a command can be executed in the VM over ssh, so VS Code
# Remote-SSH opens against a ready endpoint instead of racing the guest boot or
# hanging on a wedged logind. Three bounded attempts; on failure restart logind
# and try three more; then print a diagnostic and fail.
wait_for_ssh_ready() {
  local IP
  IP="$(cat "$SUPPORT_DIR/current.ip")"
  echo "--- Waiting for SSH on $USER@$IP (3 attempts, 30s each) ---"
  if ssh_attempts "$IP"; then
    ok "SSH is ready"
    return 0
  fi
  warn "ssh did not answer after 3 attempts"
  heal_logind
  echo "--- Retrying SSH on $USER@$IP after the self-heal (3 attempts, 30s each) ---"
  if ssh_attempts "$IP"; then
    ok "SSH is ready (after restarting systemd-logind)"
    return 0
  fi
  ssh_diagnostic "$IP"
}

# Read the host-reachable IP from the running VM and write the Trustant support
# files. Used both by the fresh-install path and when the VM already exists.
finish() {
  refresh_support_files
  local IP APIHOST
  IP="$(cat "$SUPPORT_DIR/current.ip")"
  APIHOST="$(cat "$SUPPORT_DIR/apihost")"
  ensure_ollama
  ensure_kubefwd
  ensure_gh_apt
  ensure_jq
  # After refresh_support_files (which runs ensure_guest_user) and the package
  # install, so both accounts this cleans up exist.
  remove_ops_env
  ensure_tls_san "$IP"
  apply_reverse_proxy "$IP"

  # setup.sh step 7 curls the apihost, so OpenWhisk must already be serving
  # before it runs — not merely k3s being up.
  wait_for_openwhisk

  # Provision the in-VM toolchain (ops/go/air/uv/node/pi + MCP servers) by
  # running setup.sh INSIDE the VM as the mirrored current user, in this repo dir
  # (Lima mounts it at the same path). Idempotent — re-runs just verify.
  restore_tty
  echo "--- Running setup.sh in the VM as $HOST_USER ---"
  limactl shell --workdir "$MOUNT_DIR" "$VM_NAME" bash ./setup.sh \
    || { restore_tty; fail "setup.sh failed in the VM"; }
  restore_tty
  ok "setup.sh completed"
  ensure_openserverless_proxy
  ensure_gh

  echo
  echo -e "${GREEN}=== Trustant VM ready ===${NC}"
  echo "  apihost:      $APIHOST"
  echo "  host-rewrite: http://<label>.$IP.nip.io:8080  ->  <label>.miniops.me"
  echo "  ssh:          ./util/ssh.sh   |   ssh $HOST_USER@$IP   |   ssh trudev"
  echo "  next:         ./run.sh in the VM, started below (./start.sh -m: MCP only)"
  echo "  vscode:       ./start.sh -v (opens this folder over Remote-SSH instead)"
  echo "  ollama:       http://localhost:11434  (CPU, in-VM)"
  echo "  mount:        $MOUNT_DIR  (owned by $HOST_USER in the VM)"
  echo "  stop:         Control-C stops the VM too; after -m or -v: ./start.sh -s"
  echo "  destroy:      ./start.sh -k"

  ensure_mcp
  if [[ "$OPEN_VSCODE" == 1 ]]; then wait_for_ssh_ready; open_vscode; fi
  if [[ "$RUN_APP" == 1 ]]; then run_in_vm; fi
}

# Native-Linux counterpart of finish(). Same ordering and the same shared
# helpers, minus everything that only exists to bridge a Mac to a VM: no Lima
# boot, no virtiofs mount, no mirrored guest user, no ssh key or ~/.ssh/config,
# no VS Code Remote-SSH.
finish_native() {
  # preflight_native and ensure_gh_apt already ran at the top level — see the
  # block near the end of this file. They are idempotent, but a linear
  # provisioning script should call them once, where the ordering is visible.
  ensure_source_submodules

  # Install the cluster only when it is absent; otherwise just confirm it runs.
  # A mismatched version was already purged by check_truserverless_version.
  local installed
  installed="$(installed_truserverless_version)"
  if [[ -n "$installed" ]]; then
    ok "Trustant Serverless package $installed already installed"
  else
    ensure_deb   # sets DEB_FILE
    install_package_native
  fi
  wait_for_local_k3s

  refresh_support_files_native
  local IP APIHOST
  IP="$(cat "$SUPPORT_DIR/current.ip")"
  APIHOST="$(cat "$SUPPORT_DIR/apihost")"

  ensure_ollama
  ensure_kubefwd
  ensure_jq
  # After the package install above, so the 'trustant' account exists.
  remove_ops_env
  ensure_tls_san "$IP"
  apply_reverse_proxy "$IP"

  # setup.sh step 7 curls the apihost, so OpenWhisk must already be serving
  # before it runs — not merely k3s being up.
  wait_for_openwhisk

  # Provision the toolchain (ops/go/air/uv/node/pi + MCP servers). Same script
  # the VM path runs, just invoked directly. Idempotent — re-runs just verify.
  restore_tty
  echo "--- Running setup.sh as $(id -un) ---"
  bash ./setup.sh || { restore_tty; fail "setup.sh failed"; }
  restore_tty
  ok "setup.sh completed"
  ensure_openserverless_proxy
  ensure_gh

  echo
  echo -e "${GREEN}=== Trustant environment ready ===${NC}"
  echo "  apihost:      $APIHOST"
  echo "  host-rewrite: http://<label>.$IP.nip.io:8080  ->  <label>.miniops.me"
  echo "  ollama:       http://localhost:11434"
  # There is no Remote-SSH hop on a native host: the sources are right here, so
  # the "connect" step is just opening this directory. Print the command rather
  # than failing when `code` is not on PATH — it is not required on this path.
  if command -v code >/dev/null 2>&1; then
    echo "  vscode:       code $MOUNT_DIR"
  else
    echo "  vscode:       'code' not on PATH — open this folder with:  code $MOUNT_DIR"
    echo "                (VS Code: Command Palette > Shell Command: Install 'code' command in PATH)"
  fi

  # Finish by starting the dev loop, the same way the VM path finishes with
  # run_in_vm — setup.sh has just run above, so the toolchain is in place. This
  # stays in the foreground: run.sh owns kubefwd and `air`, so Ctrl-C here is how
  # you stop the dev server. `./start.sh -m` (or -v) stops before this point.
  ensure_mcp
  if [[ "$RUN_APP" == 1 ]]; then
    restore_tty
    echo "--- Running ./run.sh as $(id -un) ---"
    echo "Press Control-C to stop. Use ./start.sh to start again."
    local rc=0
    mcp_up
    browser_up
    TRUSTANT_FROM_START="$MCP_FROM_START" bash ./run.sh || rc=$?
    browser_down
    mcp_down
    return "$rc"
  else
    echo "  next:         ./run.sh"
  fi
}

# Resolve + cache the .deb for the host arch into dist/, downloading if absent.
# Sets the global DEB_FILE. The deb arch matches the HOST arch (the VM runs the
# host arch under vz): arm64 on Apple Silicon, amd64 on Intel.
#
# The version installed is pinned by main/truserverless.txt (TRUSERVERLESS_VERSION)
# and names the file on pub.trustant.ai, so what lands on the machine is
# reproducible — a given checkout always installs the same package.
ensure_deb() {
  local DEB_ARCH TMP_DEB HOST_ARCH DEB_URL
  # On Linux the package is installed by dpkg on THIS machine, so ask dpkg which
  # architecture it will accept — that is what governs `apt-get install`, and it
  # is authoritative on a multiarch host where uname reports the kernel's arch.
  # macOS has no dpkg (the .deb is installed inside the VM), so fall back to
  # uname -m there; the VM runs the host arch under vz.
  if $NATIVE_LINUX; then
    HOST_ARCH="$(dpkg --print-architecture 2>/dev/null || true)"
    [[ -n "$HOST_ARCH" ]] || fail "dpkg --print-architecture failed — is this a Debian/Ubuntu host?"
  else
    HOST_ARCH="$(uname -m)"
  fi
  case "$HOST_ARCH" in
    arm64|aarch64) DEB_ARCH=arm64 ;;
    x86_64|amd64)  DEB_ARCH=amd64 ;;
    *) fail "unsupported host arch: $HOST_ARCH" ;;
  esac
  ok "package architecture: $DEB_ARCH (detected: $HOST_ARCH)"

  DEB_FILE="${DIST_DIR}/truserverless_${TRUSERVERLESS_VERSION}_${DEB_ARCH}.deb"
  mkdir -p "$DIST_DIR"
  if [[ -s "$DEB_FILE" ]]; then
    ok "Using cached package: $DEB_FILE"
    return 0
  fi

  DEB_URL="${TRUSERVERLESS_BASE_URL}/truserverless_${TRUSERVERLESS_VERSION}_${DEB_ARCH}.deb"

  echo "--- Downloading Trustant Serverless package (~3GB) -> $DEB_FILE ---"
  # Download to a temp file then move into place, so an interrupted download
  # never leaves a truncated cache entry.
  TMP_DEB="${DEB_FILE}.part"
  # Hard pin: a stale or mistyped main/truserverless.txt 404s here and must fail
  # loudly, never fall back to some other version.
  curl -fL --retry 3 -o "$TMP_DEB" "$DEB_URL" \
    || { rm -f "$TMP_DEB"; fail "Trustant Serverless version '$TRUSERVERLESS_VERSION' ($DEB_ARCH) could not be downloaded.
    Requested by: main/truserverless.txt
    URL:          $DEB_URL"; }
  mv "$TMP_DEB" "$DEB_FILE"
  ok "Downloaded $DEB_FILE"
}

# Copy the cached .deb into the running VM and install it (k3s + helpers), set
# the netplan route so the firewall DROP lands on vzNAT, and authorize the Lima
# ssh key for the package-created 'trustant' user. No-op if already installed.
# Requires DEB_FILE (call ensure_deb first) and a running VM.
install_package() {
  echo "--- Copying package into the VM ---"
  limactl copy "$DEB_FILE" "${VM_NAME}:/tmp/truserverless.deb" \
    || fail "failed to copy $DEB_FILE into the VM"

  echo "--- Installing the Trustant Serverless package ---"
  limactl shell "$VM_NAME" sudo env "${APT_QUIET[@]}" bash -euo pipefail -s <<'GUEST'
export DEBIAN_FRONTEND=noninteractive

if dpkg -l truserverless 2>/dev/null | grep -q '^ii'; then
  echo "truserverless already installed"; exit 0
fi

apt-get update -qq
apt-get install -y -qq iptables

# Make vzNAT (eth0) the primary default route BEFORE installing. The package's
# postinst reads the default-route interface (`ip route show default`, lowest
# metric first) and installs a firewall dropin that DROPs :80/:443/:6443 on it.
# Lima's netplan gives eth0 metric 200 and the host-facing lima0 metric 100, so
# by default the DROP lands on lima0 and blocks the host. Override eth0 to a
# lower metric than lima0 so the DROP lands on the non-host-reachable vzNAT.
cat >/etc/netplan/99-trustant.yaml <<'NET'
network:
  version: 2
  ethernets:
    eth0:
      dhcp4-overrides:
        route-metric: 50
NET
chmod 0600 /etc/netplan/99-trustant.yaml
netplan apply
# Wait for the default route to actually move onto eth0 before installing.
for _ in $(seq 1 10); do
  ip -4 route show default | awk 'NR==1{print $5}' | grep -qx eth0 && break
  sleep 1
done
DEF_IFACE=$(ip -4 route show default | awk 'NR==1{print $5}')
echo "default-route interface is now: ${DEF_IFACE}"
[ "$DEF_IFACE" = eth0 ] || echo "WARNING: default route is $DEF_IFACE, not eth0 — port 80 may be blocked from host" >&2

[ -s /tmp/truserverless.deb ] || { echo "package not found in guest" >&2; exit 1; }
apt-get install -y /tmp/truserverless.deb
rm -f /tmp/truserverless.deb

# ssh.sh reaches the VM as trustant@<ip> with the Lima identity, so authorize
# the Lima pubkey(s) for the package-created 'trustant' user.
install -d -o trustant -g trustant -m 0700 /home/trustant/.ssh
: > /tmp/authkeys
for ak in /home/*/.ssh/authorized_keys; do
  [ "$ak" = /home/trustant/.ssh/authorized_keys ] && continue
  [ -f "$ak" ] && cat "$ak" >> /tmp/authkeys
done
[ -f /home/trustant/.ssh/authorized_keys ] && cat /home/trustant/.ssh/authorized_keys >> /tmp/authkeys
sort -u /tmp/authkeys > /home/trustant/.ssh/authorized_keys
rm -f /tmp/authkeys
chown -R trustant:trustant /home/trustant/.ssh
chmod 0600 /home/trustant/.ssh/authorized_keys
echo "install complete"
GUEST
  ok "Trustant Serverless package installed and ssh key authorized"
}

# Native-Linux counterpart of install_package: install the cached .deb straight
# into THIS machine. Two deliberate carve-outs versus the VM path:
#
#  * No netplan override. The VM needs one only because Lima gives it two
#    interfaces and defaults the route to the host-facing lima0, which would put
#    the package's :80/:443/:6443 firewall DROP between the Mac and k3s. A native
#    host has no such split — its real default route is the correct one to
#    protect, which is exactly what the package's postinst already picks.
#  * No authorized_keys grafting for the package's 'trustant' user. That exists
#    so ssh.sh can reach the VM; nobody ssh's into the machine they are sitting at.
#
# Like the VM path, the cached .deb is copied into /tmp, installed from there
# with sudo and the copy removed (the EXIT trap removes it on failure too).
# Requires DEB_FILE (call ensure_deb first). No-op if already installed.
install_package_native() {
  echo
  warn "About to install the Trustant Serverless package on THIS machine:"
  warn "  package:  $DEB_FILE"
  warn "  installs: k3s + the Trustant service stack, and a firewall dropin"
  warn "            that DROPs :80/:443/:6443 on the default-route interface"
  echo

  DEB_TMP_DIR="$(mktemp -d /tmp/trustant-deb.XXXXXX)" \
    || fail "could not create a temp directory under /tmp"
  trap cleanup_deb EXIT
  # mktemp -d is 0700; apt's _apt sandbox user must be able to read the file.
  chmod 755 "$DEB_TMP_DIR"
  local tmp_deb="$DEB_TMP_DIR/truserverless.deb"
  cp "$DEB_FILE" "$tmp_deb" || fail "could not copy $DEB_FILE to $tmp_deb"
  chmod 644 "$tmp_deb"

  run_privileged DEB_FILE="$tmp_deb" <<'GUEST'
export DEBIAN_FRONTEND=noninteractive

if dpkg -l truserverless 2>/dev/null | grep -q '^ii'; then
  echo "truserverless already installed"; exit 0
fi

apt-get update -qq
apt-get install -y -qq iptables

DEF_IFACE=$(ip -4 route show default | awk 'NR==1{print $5}')
echo "default-route interface: ${DEF_IFACE:-none}"

[ -s "$DEB_FILE" ] || { echo "package not found at $DEB_FILE" >&2; exit 1; }
apt-get install -y "$DEB_FILE"
echo "install complete"
GUEST
  cleanup_deb
  ok "Trustant Serverless package installed on this host"
}

# Remove the /tmp copy of the .deb made by install_package_native. Idempotent.
cleanup_deb() {
  if [[ -n "${DEB_TMP_DIR:-}" ]]; then
    rm -rf "$DEB_TMP_DIR"
    DEB_TMP_DIR=""
  fi
}

# Wait for the local k3s to serve /readyz and for the openserverless namespace to
# exist. A fresh package install needs 60-90s before OpenWhisk is up, and
# setup.sh step 7 curls the apihost, so it must not run against a booting cluster.
wait_for_local_k3s() {
  echo "--- Waiting for local k3s ---"
  # Prefer `k3s kubectl`: it points itself at /etc/rancher/k3s/k3s.yaml. A plain
  # kubectl under `sudo -n` runs as root with no KUBECONFIG and would talk to the
  # default localhost:8080 instead, failing against a perfectly healthy cluster.
  # This runs before setup.sh writes ~/.ops/tmp/kubeconfig, so k3s.yaml is the
  # only kubeconfig that exists yet.
  local kubectl_cmd
  if command -v k3s >/dev/null 2>&1; then
    kubectl_cmd=(sudo -n k3s kubectl)
  elif command -v kubectl >/dev/null 2>&1; then
    kubectl_cmd=(sudo -n kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml)
  else
    fail "neither k3s nor kubectl is installed — the Trustant Serverless package did not install correctly"
  fi

  local ready=false
  for _ in $(seq 1 90); do
    if "${kubectl_cmd[@]}" get --raw='/readyz' >/dev/null 2>&1; then
      ready=true
      break
    fi
    sleep 2
  done
  $ready || {
    echo "last probe: ${kubectl_cmd[*]} get --raw=/readyz" >&2
    "${kubectl_cmd[@]}" get --raw='/readyz' || true
    fail "local k3s API did not become ready (probed with: ${kubectl_cmd[*]})"
  }
  ok "k3s API is ready"

  ready=false
  for _ in $(seq 1 90); do
    if "${kubectl_cmd[@]}" get ns openserverless >/dev/null 2>&1; then
      ready=true
      break
    fi
    sleep 2
  done
  $ready || fail "the openserverless namespace never appeared — is the Trustant Serverless package healthy?"
  ok "openserverless namespace is present"
}

# Resolve the address other machines (and the browser) can reach this host on.
#
# lima0 comes first: this path also runs INSIDE a Lima guest (uname says Linux,
# so the native branch is taken), and there the default route belongs to eth0 —
# the vmnet NAT segment, which the host cannot route back into. lima0 carries a
# second default route at a higher metric, so `route get` always loses to eth0
# and would hand the browser an unreachable 192.168.5.x. Preferring lima0 makes
# the in-guest result agree with refresh_support_files, which greps for exactly
# this subnet on the macOS side.
#
# On bare-metal Linux there is no lima0 and the default-route source is correct.
# Falls back to loopback on a host with no default route, which still serves a
# local-only browser correctly.
native_host_ip() {
  local ip
  ip="$(ip -4 -o addr show lima0 2>/dev/null | awk '{print $4}' | cut -d/ -f1)"
  [[ -n "$ip" ]] || ip="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<NF;i++) if($i=="src") {print $(i+1); exit}}')"
  [[ -n "$ip" ]] || ip="127.0.0.1"
  printf '%s' "$ip"
}

# Native counterpart of refresh_support_files. Writes the same two files the Go
# server and the tooling read, at the XDG location resolved by SUPPORT_DIR.
# There is no id_ed25519: nothing ssh's anywhere on this path.
refresh_support_files_native() {
  echo "--- Writing Trustant support files ---"
  local IP APIHOST
  IP="$(native_host_ip)"
  ok "host IP: $IP"

  mkdir -p "$SUPPORT_DIR"
  printf '%s' "$IP" > "$SUPPORT_DIR/current.ip"
  ok "wrote current.ip -> $IP"

  # Same reasoning as the VM path: a bare http://<ip>/api/info sends Host: <ip>,
  # which traefik does not match. Go through the host-rewrite proxy on :8080.
  APIHOST="http://${IP}.nip.io:8080"
  printf '%s' "$APIHOST" > "$SUPPORT_DIR/apihost"
  ok "wrote apihost -> $APIHOST"
}

# First check on a native Linux host: setup.sh, run.sh, the gh install and the
# package install all run through passwordless sudo, so abort before doing
# anything else when it is not available.
require_sudo() {
  echo "--- Checking sudo rights ---"
  sudo -n true 2>/dev/null \
    || fail "passwordless sudo is required (add: $(id -un) ALL=(ALL) NOPASSWD:ALL to /etc/sudoers.d/)"
  ok "passwordless sudo works"
}

# Installed truserverless version, or empty when it is not installed. The
# package's Version: field equals main/truserverless.txt (package.sh writes both).
installed_truserverless_version() {
  dpkg-query -W -f='${db:Status-Abbrev} ${Version}' truserverless 2>/dev/null \
    | awk '$1 == "ii" { print $2 }' || true   # not installed: dpkg-query exits 1
}

# Enforce the main/truserverless.txt pin on an existing native install. Runs right
# after preflight_native, before anything is installed, so answering No leaves
# the host untouched. Purge wipes /var/lib/rancher/k3s, /home/trustant and the
# trustant account (see the package's postrm), i.e. all data — hence the
# default-No prompt, and no removal at all without a terminal.
check_truserverless_version() {
  local installed answer
  installed="$(installed_truserverless_version)"
  [[ -n "$installed" && "$installed" != "$TRUSERVERLESS_VERSION" ]] || return 0
  warn "Installed truserverless $installed, but main/truserverless.txt pins $TRUSERVERLESS_VERSION"
  echo "I need to uninstall the existing truserverless package"
  echo "WARNING: I am going to remove all data, interrupt if you did not save it yet."
  [[ -t 0 ]] || fail "not a terminal — cannot confirm; purge it with: sudo apt-get purge -y truserverless"
  read -r -p "Continue? [y/N] " answer
  [[ "$answer" =~ ^[Yy] ]] || fail "keeping truserverless $installed — start.sh needs $TRUSERVERLESS_VERSION"
  sudo -n env "${APT_QUIET[@]}" apt-get purge -y truserverless \
    || fail "failed to purge truserverless $installed"
  ok "Purged truserverless $installed"
}

# Preflight for the native path: everything the rest of the flow assumes.
preflight_native() {
  echo "--- Checking this host ---"
  [[ -r /etc/os-release ]] || fail "cannot identify the Linux distribution: /etc/os-release is missing"
  # shellcheck disable=SC1091
  source /etc/os-release
  # Supported: Debian 12+ and Ubuntu 24.04+ (issue #234). Same check as setup.sh.
  case "${ID:-}" in
    debian) [[ -z "${VERSION_ID:-}" ]] && warn "Debian testing/sid: ${PRETTY_NAME:-debian} (supported: Debian 12+)"
      [[ -z "${VERSION_ID:-}" || "${VERSION_ID%%.*}" -ge 12 ]] 2>/dev/null \
      || fail "unsupported Linux distribution: ${PRETTY_NAME:-debian} (expected Debian 12+ or Ubuntu 24.04+)" ;;
    ubuntu) [[ "${VERSION_ID%%.*}" -ge 24 ]] 2>/dev/null \
      || fail "unsupported Linux distribution: ${PRETTY_NAME:-ubuntu} (expected Debian 12+ or Ubuntu 24.04+)" ;;
    *) case " ${ID_LIKE:-} " in
         *ubuntu*|*debian*) warn "untested derivative: ${PRETTY_NAME:-${ID:-unknown}} (supported: Debian 12+, Ubuntu 24.04+)" ;;
         *) fail "unsupported Linux distribution: ${PRETTY_NAME:-${ID:-unknown}} (expected Debian 12+ or Ubuntu 24.04+)" ;;
       esac ;;
  esac
  ok "distribution: ${PRETTY_NAME:-${ID:-unknown}}"

  # Same source of truth as ensure_deb, so the preflight gate and the package
  # actually selected can never disagree.
  local dpkg_arch
  dpkg_arch="$(dpkg --print-architecture 2>/dev/null || true)"
  [[ -n "$dpkg_arch" ]] || fail "dpkg --print-architecture failed — is this a Debian/Ubuntu host?"
  case "$dpkg_arch" in
    amd64|arm64) ;;
    *) fail "unsupported architecture: $dpkg_arch (expected amd64 or arm64)" ;;
  esac
  ok "architecture: $dpkg_arch"

  # k3s is a systemd service; a container/WSL instance without systemd cannot run it.
  local systemd_state
  systemd_state="$(systemctl is-system-running 2>/dev/null || true)"
  [[ "$systemd_state" != "offline" && -d /run/systemd/system ]] \
    || fail "systemd is not running — k3s cannot be managed on this host"
  ok "systemd is available"
}

# A dedicated host key for passwordless access as the mirrored user. The Lima
# identity would also work, but `code --remote ssh-remote+<user>@<ip>` shells out
# to plain `ssh` with no -i, so the key has to be discoverable from ~/.ssh/config.
# Generated once (no passphrase) and reused across VMs.
HOST_KEY="$HOME/.ssh/id_trudev"

ensure_host_key() {
  [[ -f "$HOST_KEY" ]] && return 0
  echo "--- Generating ssh key for $HOST_USER -> VM ($HOST_KEY) ---"
  mkdir -p "$HOME/.ssh"; chmod 0700 "$HOME/.ssh"
  ssh-keygen -t ed25519 -N '' -C "$HOST_USER@trudev" -f "$HOST_KEY" >/dev/null \
    || fail "ssh-keygen failed"
  ok "generated $HOST_KEY"
}

# Maintain a managed block in ~/.ssh/config so `ssh <user>@<ip>` — and therefore
# VS Code Remote-SSH, which cannot be handed an -i — picks up the key without a
# passphrase prompt. Rewritten on every run because the VM IP can change.
ensure_ssh_config() {
  local IP="$1" CFG="$HOME/.ssh/config"
  local BEGIN="# >>> trustant trudev >>>" END="# <<< trustant trudev <<<"
  touch "$CFG"; chmod 0600 "$CFG"
  # Pre-rebrand block: ssh takes the first matching Host, so a stale one would
  # keep claiming the `trudev` alias with an old IP.
  local OLD_BEGIN="# >>> trustable trudev >>>" OLD_END="# <<< trustable trudev <<<"
  # Drop any previous managed block (current or pre-rebrand), then append the
  # current one.
  awk -v b="$BEGIN" -v e="$END" -v ob="$OLD_BEGIN" -v oe="$OLD_END" '
    $0==b || $0==ob {skip=1} !skip {print} $0==e || $0==oe {skip=0}' "$CFG" > "$CFG.tmp"
  {
    cat "$CFG.tmp"
    echo "$BEGIN"
    printf 'Host %s %s.nip.io trudev\n' "$IP" "$IP"
    printf '  User %s\n' "$HOST_USER"
    printf '  HostName %s\n' "$IP"
    printf '  IdentityFile %s\n' "$HOST_KEY"
    printf '  IdentitiesOnly yes\n'
    printf '  StrictHostKeyChecking no\n'
    printf '  UserKnownHostsFile /dev/null\n'
    echo "$END"
  } > "$CFG"
  rm -f "$CFG.tmp"
  ok "ssh config entry for $HOST_USER@$IP (alias: trudev)"
}

# Mirror the current macOS user into the VM: a guest account with the same name
# and UID, so files under the virtiofs mount (mounted at the same path) keep the
# host's ownership. Give them passwordless sudo and authorize the same Lima key
# so `ssh <host_user>@<ip>` works too. Idempotent — safe to run on every start.
# Skip when the host user is 'trustant' or 'root' (already present in the VM).
ensure_guest_user() {
  [ -n "$HOST_USER" ] || return 0
  case "$HOST_USER" in trustant|root) return 0 ;; esac
  echo "--- Mirroring host user '$HOST_USER' into the VM ---"
  ensure_host_key
  limactl shell "$VM_NAME" sudo HOST_USER="$HOST_USER" HOST_UID="$HOST_UID" \
    HOST_PUBKEY="$(cat "$HOST_KEY.pub")" bash -euo pipefail -s <<'GUEST'
if ! id "$HOST_USER" >/dev/null 2>&1; then
  # Only pin the UID if it isn't already taken by another account.
  if [ -n "${HOST_UID:-}" ] && ! getent passwd "$HOST_UID" >/dev/null 2>&1; then
    useradd -g sudo -m -s /bin/bash -u "$HOST_UID" "$HOST_USER"
  else
    useradd -g sudo -m -s /bin/bash "$HOST_USER"
  fi
  echo "created guest user $HOST_USER ($(id -u "$HOST_USER"))"
fi
printf '%s ALL=(ALL) NOPASSWD:ALL\n' "$HOST_USER" > "/etc/sudoers.d/90-$HOST_USER"
chmod 0440 "/etc/sudoers.d/90-$HOST_USER"

# Resolve the account's REAL home and group from passwd — never assume
# /home/$HOST_USER. Lima may already own the account and give it a suffixed home
# (e.g. /home/msciab.guest, with /home/msciab.linux symlinked to it) to avoid
# colliding with the virtiofs mount. sshd reads authorized_keys from the passwd
# home, so writing to the assumed path silently authorizes nothing and every
# publickey auth fails with "Permission denied (publickey)".
HOME_DIR="$(getent passwd "$HOST_USER" | cut -d: -f6)"
[ -n "$HOME_DIR" ] || { echo "could not resolve home for $HOST_USER" >&2; exit 1; }
HOST_GROUP="$(id -gn "$HOST_USER")"
echo "authorizing keys in ${HOME_DIR}/.ssh (group ${HOST_GROUP})"

install -d -o "$HOST_USER" -g "$HOST_GROUP" -m 0700 "$HOME_DIR/.ssh"
# Authorize the same key(s) trustant trusts, plus the dedicated host key, so
# both `ssh <user>@<ip>` and VS Code Remote-SSH connect without a passphrase.
AK="$HOME_DIR/.ssh/authorized_keys"
: > /tmp/hostkeys
[ -f /home/trustant/.ssh/authorized_keys ] && cat /home/trustant/.ssh/authorized_keys >> /tmp/hostkeys
[ -f "$AK" ] && cat "$AK" >> /tmp/hostkeys
[ -n "${HOST_PUBKEY:-}" ] && printf '%s\n' "$HOST_PUBKEY" >> /tmp/hostkeys
sort -u /tmp/hostkeys > "$AK"
rm -f /tmp/hostkeys
chown "$HOST_USER:$HOST_GROUP" "$AK"
chmod 0600 "$AK"
GUEST
  ok "guest user '$HOST_USER' ready (mount owner)"
}

# True if the truserverless package is installed in the running VM.
package_installed() {
  limactl shell "$VM_NAME" dpkg -l truserverless </dev/null 2>/dev/null | grep -q '^ii'
}

# -s and -k are VM lifecycle operations. On a native host there is no VM, and
# they must never be reinterpreted as "stop/destroy this machine's k3s" — refuse
# instead of silently succeeding.
if $NATIVE_LINUX; then
  case "${1:-}" in
    -s|-k) fail "$1 manages the Lima VM and does not apply on a native Linux host" ;;
  esac
else
  command -v limactl >/dev/null 2>&1 || fail "limactl not found (brew install lima)"
  # Lima keeps its unix sockets in the instance dir (serialv.sock is the longest
  # name) and macOS caps a socket path at 103 bytes, so a deep checkout would
  # otherwise die later with an obscure Lima error.
  LIMA_SOCK="$LIMA_HOME/$VM_NAME/serialv.sock"
  (( ${#LIMA_SOCK} <= 103 )) \
    || fail "checkout path too long for Lima sockets (${#LIMA_SOCK} > 103 bytes: $LIMA_SOCK) — move the checkout to a shorter path"
  mkdir -p "$LIMA_HOME"
fi

# --- stop (keep the VM): ./start.sh -s --------------------------------------
if [[ "${1:-}" == "-s" ]]; then
  if limactl list --quiet 2>/dev/null | grep -qx "$VM_NAME"; then
    STATUS="$(limactl list --format '{{.Status}}' "$VM_NAME" 2>/dev/null)"
    if [[ "$STATUS" == "Running" ]]; then
      echo "--- Stopping VM '$VM_NAME' (keeping it) ---"
      limactl stop "$VM_NAME" || fail "failed to stop VM '$VM_NAME'"
      ok "VM '$VM_NAME' stopped — run ./start.sh to restart it (no reinstall)"
    else
      warn "VM '$VM_NAME' is not running ($STATUS) — nothing to do"
    fi
  else
    warn "VM '$VM_NAME' does not exist — nothing to do"
  fi
  kill_stale_vms
  exit 0
fi

# --- final step: run.sh in the VM (default) or VS Code (./start.sh -v) -------
# The default finish is `./run.sh` inside the VM, which is what you actually want
# after a start: the dev server up on :8910. `-v` opens VS Code over Remote-SSH
# instead; Remote-SSH shells out to plain `ssh` with no -i, so it relies on the
# managed ~/.ssh/config block (written by ensure_ssh_config on every start) to
# supply the identity. `-m` finishes without doing either and registers the MCP
# server for good; `-v` never registers it (SKIP_MCP).
OPEN_VSCODE=0
RUN_APP=1
SKIP_MCP=0
case "${1:-}" in
  -m) RUN_APP=0; shift ;;
  -v) OPEN_VSCODE=1; RUN_APP=0; SKIP_MCP=1; shift ;;
  # -s/-k never reach the finish path, so they must not require `code` on PATH.
  -s|-k) RUN_APP=0 ;;
esac
# The native path has no VM to shell into and no Remote-SSH hop (you are already
# on the machine), so -v is accepted and ignored there. RUN_APP is NOT forced
# off: a native Linux start finishes by running ./run.sh directly, the same way
# the VM path finishes by running it inside the VM. `-m` still skips it, and `-v`
# still means "prepare only" here since there is no VS Code hop to take.
if $NATIVE_LINUX; then
  if [[ "$OPEN_VSCODE" == 1 ]]; then RUN_APP=0; fi
  OPEN_VSCODE=0
fi
if [[ "$OPEN_VSCODE" == 1 ]]; then
  command -v code >/dev/null 2>&1 \
    || fail "'code' not found — enable it in VS Code: Shell Command: Install 'code' command in PATH, or run ./start.sh -m"
fi

# Opens VS Code on the mounted folder in the VM. Called at the end of the normal
# start path (which has already booted the VM and written the ssh config).
open_vscode() {
  local IP
  IP="$(cat "$SUPPORT_DIR/current.ip")"
  echo "--- Opening VS Code on $HOST_USER@$IP:$MOUNT_DIR ---"
  code --remote "ssh-remote+$HOST_USER@$IP" "$MOUNT_DIR" \
    || fail "code --remote failed (is the Remote-SSH extension installed?)"
  ok "VS Code opening — first connect installs the remote server, give it a moment"
}

# Build trumcp and register it in the agents found on this host (Claude Code,
# Claude Desktop; never Codex), pointing at the dev server (:8910). trumcp runs on the
# host, next to the agents, but is always COMPILED in the VM (util/trumcp-build.sh)
# so the host needs no Go; native Linux has no VM and builds here. Idempotent, so
# it runs on every start. Never fatal: a failure is a warning. start.ps1 sets
# TRUSTANT_SKIP_MCP=1 because on Windows the agents live on the Windows side and
# it registers them itself. See spec/22-mcpserver.md.
#
# When run.sh follows (RUN_APP=1, issue #281) this only builds and installs:
# the registration waits for the server (mcp_up, next to run.sh) and is removed
# when run.sh ends (mcp_down). With -m nothing owns that lifetime, so the
# registration is done here and stays until ./start.sh -M. With -v there is no
# MCP step at all: nothing is built or registered.
MCP_BIN=""
MCP_FLAGS=()
MCP_UNFLAGS=()
MCP_NAMES=""
MCP_UP_PID=""
BROWSER_UP_PID=""
MCP_FROM_START=0
ensure_mcp() {
  [[ "${TRUSTANT_SKIP_MCP:-}" == 1 ]] && return 0
  if [[ "$SKIP_MCP" == 1 ]]; then
    warn "no MCP server has been registered (-v): add it with ./start.sh -m"
    return 0
  fi
  # An agent counts only when its config file exists: trumcp registers only
  # there (issue #320) and never creates one.
  local flags=() unflags=() names=() missing=() desktop_dir
  if $NATIVE_LINUX; then desktop_dir="${XDG_CONFIG_HOME:-$HOME/.config}/Claude"
  else desktop_dir="$HOME/Library/Application Support/Claude"; fi
  # ~/.local/bin/claude: the native installer's link, not always on PATH (issue #279).
  if { command -v claude >/dev/null 2>&1 || [[ -x "$HOME/.local/bin/claude" ]]; } \
     && [[ -f "${CLAUDE_CONFIG_DIR:-$HOME}/.claude.json" ]]; then
    flags+=(-c); unflags+=(-C); names+=("Claude Code")
  else missing+=("Claude Code"); fi
  if [[ -f "$desktop_dir/claude_desktop_config.json" ]]; then
    flags+=(-d); unflags+=(-D); names+=("Claude Desktop")
  else missing+=("Claude Desktop"); fi
  if [[ ${#flags[@]} -eq 0 ]]; then
    echo
    echo -e "${GREEN}=== MCP server \"trustant-desktop\" ===${NC}"
    warn "no agent config found (Claude Code, Claude Desktop): MCP server not registered"
    return 0
  fi

  local goos=linux goarch out bin="$HOME/.local/bin/trumcp"
  $NATIVE_LINUX || goos=darwin
  case "$(uname -m)" in
    arm64|aarch64) goarch=arm64 ;;
    *) goarch=amd64 ;;
  esac
  echo "--- Building trumcp ($goos/$goarch) in the VM ---"
  if $NATIVE_LINUX; then
    out="$(bash ./util/trumcp-build.sh "$goos" "$goarch")" || { warn "trumcp build failed: MCP server not registered"; return 0; }
  else
    out="$(limactl shell --workdir "$MOUNT_DIR" "$VM_NAME" bash ./util/trumcp-build.sh "$goos" "$goarch")" \
      || { restore_tty; warn "trumcp build failed in the VM: MCP server not registered"; return 0; }
    restore_tty
  fi
  out="$(echo "$out" | tail -n1 | tr -d '\r')"
  mkdir -p "$(dirname "$bin")"
  cp "$out" "$bin.tmp" && chmod +x "$bin.tmp" && mv -f "$bin.tmp" "$bin" \
    || { warn "could not install $bin: MCP server not registered"; return 0; }

  if [[ "$RUN_APP" == 1 ]]; then
    MCP_BIN="$bin"
    MCP_FLAGS=("${flags[@]}")
    MCP_UNFLAGS=("${unflags[@]}")
    MCP_NAMES="$(printf '%s, ' "${names[@]}")"; MCP_NAMES="${MCP_NAMES%, }"
    return 0
  fi

  # The report, right before the final step (run.sh prints how to connect).
  echo
  echo -e "${GREEN}=== MCP server \"trustant-desktop\" ===${NC}"
  echo "  binary:  $bin --port 8910  (talks to the dev server)"
  local i done_names=() m
  for i in "${!flags[@]}"; do
    # trumcp prints one ✓ line per config it writes, naming the file.
    if "$bin" "${flags[$i]}" --port 8910 2>&1 | sed 's/^/  /'; [[ ${PIPESTATUS[0]} == 0 ]]; then
      done_names+=("${names[$i]}")
    else
      warn "  ${names[$i]}: registration failed"
    fi
  done
  for m in ${missing[@]+"${missing[@]}"}; do echo "  - $m: no config found, skipped"; done
  if [[ ${#done_names[@]} -gt 0 ]]; then
    local list
    list="$(printf '%s, ' "${done_names[@]}")"; list="${list%, }"
    ok "registered in: $list"
    local sep=" / "
    echo "  restart ${list//, /$sep} to see it, then start by asking to list the MCP apps"
  fi
  echo "  to remove it: ./start.sh -M"
  echo
}

# Stops a run.sh left in the VM, with its air and kubefwd (issue #352). WHY:
# the output of this script goes through tee, so `limactl shell` has no terminal
# and Control-C here ends the connection without signalling run.sh in the VM.
# It stays alive, the next ./start.sh starts a second one, and two `air` then
# rebuild and run the same main/tmp/main ("Text file busy") and kill each
# other's server. Called before run.sh starts and after it returns. TERM first,
# so run.sh's own cleanup stops air and kubefwd and restores /etc/hosts; kubefwd
# gets INT for the same reason. Only the mirrored user's processes, and only a
# run.sh of this checkout. Never fatal.
stop_vm_run() {
  limactl shell --workdir "$MOUNT_DIR" "$VM_NAME" bash -s -- "$MOUNT_DIR" <<'STOP_VM_RUN' || true
dir="$1"
me="$(id -u)"
pids=""
for pid in $(pgrep -u "$me" -f 'bash [.]/run[.]sh$' || true); do
  [ "$(readlink "/proc/$pid/cwd" 2>/dev/null)" = "$dir" ] && pids="$pids $pid"
done
if [ -n "$pids" ]; then
  echo "Stopping a previous run.sh in the VM:$pids"
  kill -TERM $pids 2>/dev/null || true
  for _ in $(seq 1 20); do
    alive=""
    for pid in $pids; do kill -0 "$pid" 2>/dev/null && alive=1; done
    [ -z "$alive" ] && break
    sleep 0.5
  done
  kill -KILL $pids 2>/dev/null || true
fi
pkill -TERM -u "$me" -x air 2>/dev/null || true
sudo -n pkill -INT -x kubefwd 2>/dev/null || true
exit 0
STOP_VM_RUN
}

# Runs ./run.sh inside the VM, in the mounted repo dir, as the mirrored user.
# This is the default finish and it stays in the foreground: run.sh owns kubefwd
# and `air`, so Ctrl-C here is how you stop the dev server. stop_vm_run makes
# that true also when the signal does not reach the VM. The VM is stopped when
# run.sh ends, whatever the reason (stop_vm_end, issue #360): Control-C does not
# always reach the trap.
run_in_vm() {
  restore_tty
  stop_vm_run
  echo "--- Running ./run.sh in the VM as $HOST_USER ---"
  echo "Press Control-C to stop the dev server and the VM. Use ./start.sh to start again."
  local rc=0
  mcp_up
  browser_up
  # Control-C: the trap runs when limactl returns and exits at once, so the
  # leftover in the VM is stopped there too.
  trap 'restore_tty; stop_vm_run; browser_down; mcp_down; stop_vm_end; exit 130' INT TERM
  limactl shell --workdir "$MOUNT_DIR" "$VM_NAME" \
    env TRUSTANT_FROM_START="$MCP_FROM_START" bash ./run.sh || rc=$?
  stop_vm_run
  restore_tty
  browser_down
  mcp_down
  stop_vm_end
  return "$rc"
}

# Starts `trumcp --up` in the background, on the host, right before run.sh takes
# the foreground: it waits for the server, checks the MCP entry point and the
# current app, registers the agents and prints the closing lines — which is why
# run.sh is then told (TRUSTANT_FROM_START=1) to print the URL only.
mcp_up() {
  [[ -n "$MCP_BIN" ]] || return 0
  "$MCP_BIN" --up "${MCP_FLAGS[@]}" --port 8910 &
  MCP_UP_PID=$!
  MCP_FROM_START=1
  # A Ctrl-C that reaches this shell (native Linux) must deregister too.
  trap 'restore_tty; mcp_down; stop_vm_end; exit 130' INT TERM
}

# Opens the browser on Trustant once it answers on :8910 (issue #298) AND the
# MCP installation is over (issue #300): a background waiter on the host, next
# to run.sh, first waits for `trumcp --up` (mcp_up, called just before) to end
# - it has then initialized the current app and registered the agents - and
# then polls the URL run.sh prints (current.ip, else 127.0.0.1). Without
# trumcp it only polls. macOS uses `open`; Linux uses `xdg-open` only
# when there is a display, so a headless server is left alone.
# TRUSTANT_NO_BROWSER=1 skips it.
browser_up() {
  [[ "${TRUSTANT_NO_BROWSER:-}" != 1 ]] || return 0
  local opener="" ip url
  if [[ "$(uname -s)" == Darwin ]]; then
    opener=open
  elif command -v xdg-open >/dev/null 2>&1 && [[ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]]; then
    opener=xdg-open
  fi
  [[ -n "$opener" ]] || return 0
  ip="$(tr -d '[:space:]' <"$SUPPORT_DIR/current.ip" 2>/dev/null || true)"
  url="http://trustant.${ip:-127.0.0.1}.nip.io:8910/"
  local mcp_pid="$MCP_UP_PID"
  (
    # Not `wait`: trumcp --up is a sibling of this subshell, not its child.
    if [[ -n "$mcp_pid" ]]; then
      while kill -0 "$mcp_pid" 2>/dev/null; do sleep 1; done
    fi
    for _ in $(seq 1 300); do
      if curl -s -o /dev/null -m 3 "$url"; then
        "$opener" "$url" >/dev/null 2>&1 || true
        exit 0
      fi
      sleep 2
    done
  ) </dev/null &
  BROWSER_UP_PID=$!
  # A Ctrl-C that reaches this shell (native Linux) must stop the waiter too.
  trap 'restore_tty; browser_down; mcp_down; stop_vm_end; exit 130' INT TERM
}

# run.sh is over (Ctrl-C included): stop a waiter that never saw the server.
browser_down() {
  [[ -n "$BROWSER_UP_PID" ]] || return 0
  kill "$BROWSER_UP_PID" 2>/dev/null || true
  wait "$BROWSER_UP_PID" 2>/dev/null || true
  BROWSER_UP_PID=""
}

# The other half: run.sh is over (Ctrl-C included), so the server the agents
# were pointed at is gone. Stops a `trumcp --up` still waiting and deregisters.
# The removal is announced only when --up had registered (it exited 0).
mcp_down() {
  [[ -n "$MCP_UP_PID" ]] || return 0
  local pid="$MCP_UP_PID" rc=0
  MCP_UP_PID=""
  kill "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || rc=$?
  "$MCP_BIN" "${MCP_UNFLAGS[@]}" >/dev/null 2>&1 || true
  if [[ "$rc" == 0 ]]; then ok "MCP server removed from $MCP_NAMES"; fi
}

# --- teardown: ./start.sh -k -----------------------------------------------
if [[ "${1:-}" == "-k" ]]; then
  if limactl list --quiet 2>/dev/null | grep -qx "$VM_NAME"; then
    echo "--- Stopping and deleting VM '$VM_NAME' ---"
    limactl stop -f "$VM_NAME" 2>/dev/null || true
    limactl delete -f "$VM_NAME" || fail "failed to delete VM '$VM_NAME'"
    ok "VM '$VM_NAME' terminated"
  else
    warn "VM '$VM_NAME' does not exist — nothing to do"
  fi
  kill_stale_vms
  exit 0
fi

# First steps of a real start on either host. Placed after the -s/-k branches,
# which exit above and must not need a .env to stop or destroy a VM. On a native
# host the sudo check comes first of all; macOS needs no host sudo (everything
# privileged runs inside the VM).
if $NATIVE_LINUX; then require_sudo; fi
ensure_env_file
# On a native Linux host (the path WSL takes) the host IS the target, so `gh`
# is installed here, up front. preflight_native comes first because
# ensure_gh_apt installs through run_privileged, which is the `sudo -n` that
# require_sudo verified — preflight is pure checks, so an unsupported host fails
# before anything is installed. On macOS neither applies: gh comes from brew and
# the VM ensure_gh_apt would target does not exist yet. The truserverless
# version check sits between them: it may ask to purge a mismatched package, and
# a No must leave the host exactly as it was.
if $NATIVE_LINUX; then
  preflight_native
  check_truserverless_version
  ensure_gh_apt
fi

# --- native Linux: no VM, initialize this host directly ----------------------
if $NATIVE_LINUX; then
  finish_native
  exit 0
fi

ensure_source_submodules
kill_stale_vms

# If the VM already exists, don't re-provision. Start it when needed, refresh
# support files, wait for SSH readiness, then take the final step. Use
# ./start.sh -k first if you actually want a clean rebuild.
if limactl list --quiet 2>/dev/null | grep -qx "$VM_NAME"; then
  STATUS="$(limactl list --format '{{.Status}}' "$VM_NAME" 2>/dev/null)"
  # Issue #360: a plain start stops its VM when it ends, so one found running
  # is a leftover: stop it and take the Stopped path. -m and -v reuse it.
  if [[ "$STATUS" == "Running" && "$RUN_APP" == 1 ]]; then
    echo "--- VM '$VM_NAME' is running: a leftover — stopping it first ---"
    stop_vm || fail "failed to stop the running VM '$VM_NAME' (./start.sh -k deletes it)"
    STATUS="$(limactl list --format '{{.Status}}' "$VM_NAME" 2>/dev/null)"
  fi
  # size.vm also sizes an existing VM: a stopped one is edited before it
  # starts; a running one is left alone (-s, then a start, applies it).
  read_vm_size
  VM_SIZE_NOW="$(limactl list --format '{{.Memory}}:{{.CPUs}}' "$VM_NAME" 2>/dev/null || true)"
  VM_SIZE_WANT="$((VM_MEMORY * 1024 * 1024 * 1024)):$VM_CPUS"
  if [[ -n "$VM_SIZE_NOW" && "$VM_SIZE_NOW" != "$VM_SIZE_WANT" ]]; then
    if [[ "$STATUS" == "Running" ]]; then
      warn "size.vm asks for ${VM_MEMORY} GiB and ${VM_CPUS} CPUs, the running VM has another size: ./start.sh -s, then ./start.sh applies it"
    elif limactl edit --tty=false --memory "$VM_MEMORY" --cpus "$VM_CPUS" "$VM_NAME"; then
      ok "VM '$VM_NAME' resized: ${VM_MEMORY} GiB memory, ${VM_CPUS} CPUs"
    else
      warn "could not resize VM '$VM_NAME': it starts with its previous size"
    fi
  fi
  if [[ "$STATUS" != "Running" ]]; then
    echo "--- VM '$VM_NAME' exists ($STATUS) — starting it ---"
    start_vm stop "$VM_NAME" || fail "failed to start existing VM '$VM_NAME'"
  else
    echo "--- VM '$VM_NAME' already running ---"
    VM_UP=1
  fi
  refresh_support_files
  wait_for_ssh_ready
  # Existing VM flow intentionally skips setup/provisioning.
  ensure_mcp
  if [[ "$OPEN_VSCODE" == 1 ]]; then open_vscode; fi
  if [[ "$RUN_APP" == 1 ]]; then run_in_vm; fi
  exit 0
fi

# --- download + cache the .deb on the host -----------------------------------
ensure_deb   # sets DEB_FILE

# --- lima config ------------------------------------------------------------
# vz gives the guest two interfaces:
#   * lima0 (192.168.252.x) — Lima's shared bridge, REACHABLE from the macOS host
#   * eth0  (vzNAT)         — outbound NAT, NOT host-reachable
# The Trustant Serverless .deb installs a firewall dropin that DROPs :80/:443/:6443
# on the DEFAULT-route interface. We therefore force the vzNAT interface to hold the
# default route (see the routefix provision below) so the DROP lands there and
# lima0:80 stays reachable — that lima0 address is what we publish as the apihost.
read_vm_size   # size.vm (./start.sh -c<mem>[:<cpu>]), default 8:4
echo "--- VM size: ${VM_MEMORY} GiB memory, ${VM_CPUS} CPUs ---"
LIMA_CONFIG="$(mktemp -t trustant-lima-XXXX).yaml"
trap 'rm -f "$LIMA_CONFIG"' EXIT

# The mount is writable and lands at the same path inside the VM as on the host,
# so a guest user with the host's UID (created in install_package) owns the files.
cat >"$LIMA_CONFIG" <<YAML
vmType: vz
os: Linux
images:
  - location: "https://cloud-images.ubuntu.com/releases/24.04/release/ubuntu-24.04-server-cloudimg-arm64.img"
    arch: "aarch64"
  - location: "https://cloud-images.ubuntu.com/releases/24.04/release/ubuntu-24.04-server-cloudimg-amd64.img"
    arch: "x86_64"
cpus: ${VM_CPUS}
memory: "${VM_MEMORY}GiB"
# Trustant keeps the full k3s service stack and imports multi-layer development
# images locally; 60 GiB restores headroom over the DiskPressure-prone 40 GiB
# default without imposing the larger 100 GiB allocation on every new VM.
disk: "60GiB"
networks:
  - vzNAT: true
# k3s brings its own containerd. Lima's (default: rootless, user) would apt
# install uidmap/fuse3/dbus-user-session at boot, after which Ubuntu 24.04's
# systemd-logind (255.4-1ubuntu8.17) can spin on a stale pidfd: every ssh/sudo
# login then waits 120s and limactl start times out after 10 minutes.
containerd:
  system: false
  user: false
mountType: virtiofs
mounts:
  - location: "${MOUNT_DIR}"
    mountPoint: "${MOUNT_DIR}"
    writable: true
ssh:
  loadDotSSHPubKeys: false
YAML

# --- create + start (fast: no heavy install here) --------------------------
echo "--- Booting Trustant VM ---"
start_vm delete --name "$VM_NAME" --tty=false "$LIMA_CONFIG" \
  || fail "limactl start failed"
ok "VM '$VM_NAME' booted"

# Install the package (copy the cached .deb in + apt install), then read the IP
# and write the support files.
install_package
finish
