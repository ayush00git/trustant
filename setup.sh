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
# setup.sh — recreate the image/Dockerfile environment INSIDE the trudev VM.
#
# Runs as the mirrored guest user inside the Ubuntu VM created by ./start.sh
# (invoke via `./util/ssh.sh ./setup.sh` or from a login shell: `limactl shell trudev`).
# Everything is installed for the local user (~/.local/bin, ~/.local/lib),
# no /opt/uv/*, no sudo except for system packages (the guest has passwordless
# sudo). See spec/setup.md — that is the source of truth for these steps.
#
set -euo pipefail

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

ok()   { echo -e "${GREEN}✓ $1${NC}"; }
warn() { echo -e "${YELLOW}⚠ $1${NC}"; }
fail() { echo -e "${RED}✗ $1${NC}"; exit 1; }
# Without a pty apt's needrestart hook prints a CR-less staircase report; it is
# also pointless here. Same settings as start.sh's run_privileged.
APT_QUIET=(DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 NEEDRESTART_MODE=a)

cd "$(dirname "$0")"

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in
  x86_64)        ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) fail "unsupported architecture: $(uname -m) (expected amd64 or arm64)" ;;
esac

[[ "$OS" == "linux" ]] || fail "setup.sh supports Debian 12+ or Ubuntu 24.04+ natively, in Lima, or in WSL, not ${OS}"
[[ -r /etc/os-release ]] || fail "cannot identify the Linux distribution: /etc/os-release is missing"
# shellcheck disable=SC1091
source /etc/os-release
# Supported: Debian 12+ and Ubuntu 24.04+ (issue #234). Same check as
# start.sh's preflight_native.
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

RC_FILES=("$HOME/.bashrc")

# Snapshot the shell's PATH before add_to_path mutates it, so the ~/.local/bin
# check reflects the user's environment, not our in-process changes.
ORIGINAL_PATH="$PATH"

add_to_path() {
  local dir="$1"
  for rc in "${RC_FILES[@]}"; do
    if ! grep -qF "$dir" "$rc" 2>/dev/null; then
      echo "export PATH=\"$dir:\$PATH\"" >> "$rc"
      ok "Added $dir to $rc"
    fi
  done
  export PATH="$dir:$PATH"
}

# --- 0. Read ARG <VAR>=<VALUE> versions from image/Dockerfile ---
echo "--- Reading versions from image/Dockerfile ---"
[[ -f image/Dockerfile ]] || fail "image/Dockerfile not found"

read_arg() {
  local var="$1"
  grep -m1 "^ARG ${var}=" image/Dockerfile | cut -d'=' -f2- | tr -d ' '
}

# WHY: source identity is owned by the image contract even in development.
# Reading the same pinned fork here keeps clean VM and pod installations equal.
for v in OLLAMA_VERSION MILVUS_MCP_REPO MILVUS_MCP_REF GH_VERSION GH_SHA_AMD64 GH_SHA_ARM64; do
  val=$(read_arg "$v")
  [[ -n "$val" ]] || fail "ARG $v not found in image/Dockerfile"
  export "$v=$val"
  ok "$v=$val"
done

# --- 1. Ensure a proper .env exists (create if absent), then load it ---
# Three env sources: .env.dist (template), image/env (baked image), and the .env
# we generate here (image layout but rooted at the guest user's own $HOME).
echo "--- Checking .env ---"
[[ -f main/.env.dist ]] || fail "main/.env.dist not found"

# Pre-#250 checkouts kept .env (and .env.default) at the repo root. Move them
# rather than seeding a fresh main/.env that points at an empty workspace.
for f in .env .env.default; do
  if [[ -f "$f" && ! -e "main/$f" ]]; then
    mv "$f" "main/$f" || fail "could not move $f to main/$f"
    warn "moved $f to main/$f (the server now lives in main/)"
  fi
done

if [[ ! -f main/.env ]]; then
  warn ".env not found — creating an in-VM .env"
  cat > main/.env <<ENV
WORKSPACE_DIR=$HOME/workspace
WORKBENCH_DIR=$HOME/workbench
OPENAI_BASE_URL=http://localhost:11434/v1
OPENAI_API_KEY=dummy
OLLAMA_ENDPOINT=http://localhost:11434
AIP_REGISTER_URL=https://api.nuvolaris.io/_register
AIP_BASE_URL=https://api.nuvolaris.io/api/v2/
GIT_USER=TrustantUser
GIT_EMAIL=noreply@example.com
ENV
  ok "created .env"
else
  # Present: do not overwrite — validate every .env.dist key is set.
  while IFS='=' read -r key _; do
    [[ -z "$key" || "$key" =~ ^# ]] && continue
    key=$(echo "$key" | xargs)
    [[ "$key" == GITHUB_TOKEN ]] && continue  # optional: only ghlogin.sh uses it
    val=$(grep "^${key}=" main/.env | cut -d'=' -f2- || true)
    if [[ -z "$val" || "$val" == "<"*">" ]]; then
      fail "Variable $key is not set in .env (still has placeholder or is empty)"
    fi
  done < main/.env.dist
  ok ".env is present and all variables from .env.dist are set"
fi

set -a
source ./main/.env
set +a

WORKSPACE_DIR_EXPANDED=$(eval echo "${WORKSPACE_DIR}")
mkdir -p "${WORKSPACE_DIR_EXPANDED}"
[[ -d "${WORKSPACE_DIR_EXPANDED}" ]] || fail "WORKSPACE_DIR '${WORKSPACE_DIR}' could not be created"
ok "WORKSPACE_DIR exists: ${WORKSPACE_DIR_EXPANDED}"

WORKBENCH_DIR_EXPANDED=$(eval echo "${WORKBENCH_DIR}")
mkdir -p "${WORKBENCH_DIR_EXPANDED}"
[[ -d "${WORKBENCH_DIR_EXPANDED}" ]] || fail "WORKBENCH_DIR '${WORKBENCH_DIR}' could not be created"
ok "WORKBENCH_DIR exists: ${WORKBENCH_DIR_EXPANDED}"

# --- 2. Check ops is in PATH and resolves the Trustant task source ---
# ops may already be present from the VM's trustant package.
#
# The task source is wired into the binary: n7s.co/get-ops-tru pins
# trustable-ai/openserverless-task, so nothing needs to declare it. OPS_REPO and
# OPS_BRANCH are obsolete AND still override that default, which is exactly how a
# machine ends up on the upstream fork without any visible error.
echo "--- Checking ops ---"

OPS_SOURCE_EXPECTED="https://github.com/trustable-ai/openserverless-task"

# Fail loudly on a leftover export before looking at anything else: it would make
# the assertion below pass or fail for the wrong reason, and it is the single
# misconfiguration this step exists to catch.
for v in OPS_REPO OPS_BRANCH; do
  if [[ -n "${!v:-}" ]]; then
    warn "$v is set to '${!v}' — it is obsolete and overrides the source wired into ops"
    warn "Remove it from your shell and rc files (~/.profile, ~/.bashrc), then re-run"
    warn "start.sh strips the managed block it used to write there"
    fail "$v must not be set"
  fi
done

if ! command -v ops &>/dev/null; then
  warn "ops not found in PATH, installing..."
  # get-ops-tru, NOT get-ops: they are different installers. get-ops resolves
  # apache/openserverless-task and the Apache CLI build.
  curl -sL n7s.co/get-ops-tru | bash || fail "ops install failed"
  add_to_path "$HOME/.local/bin"
  add_to_path "$HOME/.ops/linux-${ARCH}/bin"
  hash -r
  command -v ops &>/dev/null || fail "ops is not installed"
  ok "ops installed"
fi

# ops resolves its task root from the cwd; the server runs in main/, so check there.
OPS_INFO=$(cd main && ops -info 2>/dev/null || true)
# Values contain their own colons (OPS_REPO is a URL), so split on the FIRST only.
ops_info_value() { echo "$OPS_INFO" | grep -i "^$1[:=]" | head -1 | cut -d: -f2- | xargs; }
OPS_SOURCE_ACTUAL=$(ops_info_value OPS_REPO)

if [[ "$OPS_SOURCE_ACTUAL" != "$OPS_SOURCE_EXPECTED" ]]; then
  warn "ops resolves its task source from '${OPS_SOURCE_ACTUAL:-<unset>}'"
  warn "expected '${OPS_SOURCE_EXPECTED}'"
  warn "Reinstall the Trustant ops: curl -sL n7s.co/get-ops-tru | bash"
  fail "ops task source mismatch"
fi
ok "ops resolves the Trustant task source ($OPS_SOURCE_EXPECTED)"

# --- 3. Add ~/.ops/linux-<arch>/bin to PATH and ensure uv ---
echo "--- Checking ops bin dir and uv ---"
add_to_path "$HOME/.ops/linux-${ARCH}/bin"

if ! command -v uv &>/dev/null; then
  warn "uv not found, installing for the local user..."
  curl -LsSf https://astral.sh/uv/install.sh \
    | env UV_INSTALL_DIR="$HOME/.local/bin" INSTALLER_NO_MODIFY_PATH=1 sh \
    || fail "uv install failed"
  add_to_path "$HOME/.local/bin"
fi
command -v uv &>/dev/null || fail "uv not found in PATH"
ok "uv is available"

# --- 4. Check Go (install via g if missing), activate version from go.mod, air ---
echo "--- Checking Go ---"
GO_VERSION=$(grep '^go ' main/go.mod | awk '{print $2}')

# `g` persists both its own bin directory and the active Go toolchain in this
# file. Non-interactive Lima/WSL shells do not source it automatically, so load
# it before deciding whether either executable must be installed again.
if [[ -s "$HOME/.g/env" ]]; then
  set +u
  # shellcheck disable=SC1090
  source "$HOME/.g/env"
  set -u
fi

# Install g even when some other go (apt, /usr/local/go) is already on PATH:
# g's toolchain is prepended below, so it takes precedence.
if ! command -v g &>/dev/null; then
  warn "g not found, installing g (Go version manager)..."
  curl -sSL https://raw.githubusercontent.com/voidint/g/master/install.sh | bash || fail "g install failed"
  add_to_path "$HOME/.g/bin"
  export GOROOT="$HOME/.g/go"
  add_to_path "$GOROOT/bin"
fi

command -v g &>/dev/null || fail "g not found after installation"

if ! go version 2>/dev/null | grep -qF "go${GO_VERSION}"; then
  warn "Activating Go ${GO_VERSION}..."
  g install "$GO_VERSION" || fail "g install ${GO_VERSION} failed"
  g use "$GO_VERSION" || fail "g use ${GO_VERSION} failed"
fi
go version 2>/dev/null | grep -qF "go${GO_VERSION}" || fail "Go ${GO_VERSION} not active after g use"
ok "Go ${GO_VERSION} is available"

# go install drops binaries in GOBIN if set, else GOPATH/bin. Add that dir to
# PATH (and to the login rc below) so air and other go tools are found.
GO_BIN="$(go env GOBIN)"
[[ -n "$GO_BIN" ]] || GO_BIN="$(go env GOPATH)/bin"
add_to_path "$GO_BIN"

echo "--- Checking air ---"
if ! command -v air &>/dev/null; then
  warn "air not found, installing..."
  go install github.com/air-verse/air@latest || fail "go install air failed"
fi
command -v air &>/dev/null || fail "air installation failed"
ok "air is available"

# license-eye (Apache skywalking-eyes) enforces the AGPL headers described by
# .licenserc.yaml: `license-eye header check` reports files missing the header,
# `header fix` adds it. WHY pinned: @latest silently changes the header
# recognition pattern, which would rewrite already-headered files.
LICENSE_EYE_VERSION="v0.8.0"
echo "--- Checking license-eye ---"
if ! command -v license-eye &>/dev/null; then
  warn "license-eye not found, installing..."
  go install "github.com/apache/skywalking-eyes/cmd/license-eye@${LICENSE_EYE_VERSION}" \
    || fail "go install license-eye failed"
fi
command -v license-eye &>/dev/null || fail "license-eye installation failed"
ok "license-eye is available"

# --- 5. Install Node 24 via NodeSource if npm is missing (may be from the .deb) ---
echo "--- Checking npm ---"
if ! command -v npm &>/dev/null; then
  warn "npm not found, installing Node 24 via NodeSource..."
  curl -fsSL https://deb.nodesource.com/setup_24.x | sudo -E bash - || fail "NodeSource setup failed"
  sudo env "${APT_QUIET[@]}" apt-get install -y nodejs || fail "apt-get install nodejs failed"
fi
command -v npm &>/dev/null || fail "npm not in PATH after install"
ok "npm is available"

# Repository-root setup owns the persistent npm policy for Lima/WSL. WHY: the
# nested TruACP installer must consume one caller-selected prefix instead of
# independently falling back to a second location and making PATH resolution
# depend on which installer ran first.
NPM_DEFAULT_PREFIX="$HOME/.npm-global"
NPM_CONFIGURED_PREFIX="${NPM_CONFIG_PREFIX:-}"
if [[ -z "$NPM_CONFIGURED_PREFIX" ]]; then
  NPM_CONFIGURED_PREFIX="$(npm config get prefix 2>/dev/null || true)"
fi

npm_prefix_is_compatible() {
  local prefix="$1"
  [[ -n "$prefix" && "$prefix" == /* ]] || return 1
  mkdir -p "$prefix/bin" "$prefix/lib/node_modules" 2>/dev/null || return 1
  [[ "$(stat -c '%u' "$prefix")" == "$(id -u)" ]] || return 1
  [[ -w "$prefix" && -w "$prefix/bin" && -w "$prefix/lib/node_modules" ]]
}

if npm_prefix_is_compatible "$NPM_CONFIGURED_PREFIX"; then
  NPM_GLOBAL_PREFIX="$NPM_CONFIGURED_PREFIX"
else
  if [[ -n "$NPM_CONFIGURED_PREFIX" && "$NPM_CONFIGURED_PREFIX" != "$NPM_DEFAULT_PREFIX" ]]; then
    warn "npm prefix '$NPM_CONFIGURED_PREFIX' is not an absolute user-owned writable directory; using $NPM_DEFAULT_PREFIX"
  fi
  NPM_GLOBAL_PREFIX="$NPM_DEFAULT_PREFIX"
  npm_prefix_is_compatible "$NPM_GLOBAL_PREFIX" \
    || fail "cannot create writable npm prefix $NPM_GLOBAL_PREFIX without sudo"
fi

NPM_GLOBAL_BIN="$NPM_GLOBAL_PREFIX/bin"
export NPM_CONFIG_PREFIX="$NPM_GLOBAL_PREFIX"
npm config set prefix "$NPM_GLOBAL_PREFIX" --location=user \
  || fail "could not persist npm prefix $NPM_GLOBAL_PREFIX"
case ":$PATH:" in
  *":$NPM_GLOBAL_BIN:"*) ;;
  *) export PATH="$NPM_GLOBAL_BIN:$PATH" ;;
esac
hash -r
ok "npm global prefix: $NPM_GLOBAL_PREFIX"

# --- 6. Ensure ~/.local/bin is the first entry in PATH ---
echo "--- Checking ~/.local/bin is first in PATH ---"
LOCAL_BIN="$HOME/.local/bin"
mkdir -p "$LOCAL_BIN"
FIRST_ENTRY="${ORIGINAL_PATH%%:*}"
if [[ "$FIRST_ENTRY" == "$LOCAL_BIN" ]]; then
  ok "~/.local/bin is the first entry in PATH"
else
  warn "~/.local/bin is not the first entry in PATH (first is: ${FIRST_ENTRY})"
  warn "Prepend it by adding to your shell rc: export PATH=\"\$HOME/.local/bin:\$PATH\""
fi

# --- 7. Reach OpenWhisk ---
# Inside the VM you talk to traefik on :80 directly (it matches the *.miniops.me
# ingress hosts). Do NOT use the host-side <ip>.nip.io:8080 reverse proxy.
echo "--- Locating OpenWhisk apihost ---"
if [[ -n "${OPS_APIHOST:-}" ]]; then
  APIHOST="$OPS_APIHOST"
elif [[ -n "${APIHOST:-}" ]]; then
  APIHOST="$APIHOST"
elif [[ -n "${TRUSTANT_DEFAULT_APIHOST:-}" ]]; then
  APIHOST="$TRUSTANT_DEFAULT_APIHOST"
else
  APIHOST="http://miniops.me"
fi
APIHOST="${APIHOST%/}"

echo "Using apihost: $APIHOST"
WHISK_DESC=$(curl -sL "${APIHOST}/api/info" | jq -r '.description' 2>/dev/null) || true
[[ "$WHISK_DESC" == "OpenWhisk" ]] || fail "Cannot reach OpenWhisk at ${APIHOST}/api/info (got: ${WHISK_DESC:-no response})"
ok "OpenWhisk reachable at ${APIHOST}"

# --- 8. Extract kubeconfig for ops from the LOCAL k3s (no ssh, no IP rewrite) ---
# The 127.0.0.1 in k3s.yaml is already correct inside Lima/WSL. Select either
# standalone kubectl or the client bundled with k3s.
echo "--- Ensuring ops kubeconfig ---"
KUBECONFIG_FILE="$HOME/.ops/tmp/kubeconfig"

if command -v kubectl &>/dev/null; then
  KUBECTL_CMD=(kubectl)
elif command -v k3s &>/dev/null; then
  KUBECTL_CMD=(k3s kubectl)
else
  fail "no Kubernetes client found: install kubectl or the local k3s runtime"
fi
kube() {
  KUBECONFIG="$KUBECONFIG_FILE" "${KUBECTL_CMD[@]}" "$@"
}
ok "Kubernetes client: ${KUBECTL_CMD[*]}"

if kube get --raw='/readyz' &>/dev/null; then
  ok "kubeconfig already valid at $KUBECONFIG_FILE"
else
  mkdir -p "$HOME/.ops/tmp"
  [[ -r /etc/rancher/k3s/k3s.yaml ]] || sudo test -r /etc/rancher/k3s/k3s.yaml \
    || fail "local k3s kubeconfig is not readable at /etc/rancher/k3s/k3s.yaml"
  sudo cat /etc/rancher/k3s/k3s.yaml > "$KUBECONFIG_FILE" || fail "failed to read /etc/rancher/k3s/k3s.yaml"
  chmod 600 "$KUBECONFIG_FILE"
  ok "kubeconfig written to $KUBECONFIG_FILE"
fi

KUBE_READY=false
for _ in $(seq 1 30); do
  if kube get --raw='/readyz' &>/dev/null; then
    KUBE_READY=true
    break
  fi
  sleep 2
done
if [[ "$KUBE_READY" != true ]]; then
  warn "Kubernetes API diagnostic:"
  kube get --raw='/readyz' || true
  fail "local k3s API did not become ready using $KUBECONFIG_FILE"
fi
ok "local k3s API is ready"

# setup.sh validates the local k3s API but must not reconfigure the VM resolver
# or restart systemd services. DNS policy belongs to the VM/k3s image; changing
# it here makes a repository setup unexpectedly mutate the host environment.

# start.sh owns installation for trudev; setup validates the same prerequisite
# explicitly so WSL/local-k3s fails before run.sh can leave a partial dev loop.
KUBEFWD_VERSION="1.25.16"
command -v kubefwd &>/dev/null \
  || fail "kubefwd ${KUBEFWD_VERSION} is required (trudev: run start.sh on macOS; native Linux: run ./start.sh; WSL: install the pinned Linux release)"
KUBEFWD_INSTALLED_VERSION="$(
  kubefwd version 2>/dev/null \
    | grep -oE 'v?[0-9]+\.[0-9]+\.[0-9]+' | head -1 | sed 's/^v//' || true
)"
[[ "$KUBEFWD_INSTALLED_VERSION" == "$KUBEFWD_VERSION" ]] \
  || fail "kubefwd version mismatch: expected ${KUBEFWD_VERSION}, got ${KUBEFWD_INSTALLED_VERSION:-unknown}"
ok "kubefwd ${KUBEFWD_VERSION} is available"

# --- 9. Check admin power ---
echo "--- Checking admin access ---"
(cd main && ops admin listuser &>/dev/null) || fail "No administrative power (ops admin listuser failed)"
ok "Admin access confirmed"

# --- 10. Ensure the image's CLI tools are available (install any missing) ---
# The upstream Milvus CLI lives globally. WHY: ~/.local/bin/milvus_cli is the
# per-app auto-connect wrapper and must never remain a uv-managed symlink.
echo "--- Checking CLI tools (psql, redis-cli, rclone, lsof, milvus-cli, gh) ---"
APT_MISSING=()
command -v psql      &>/dev/null || APT_MISSING+=(postgresql-client-16)
command -v redis-cli &>/dev/null || APT_MISSING+=(redis-tools)
command -v rclone    &>/dev/null || APT_MISSING+=(rclone)
# Port recovery is part of the shared launch lifecycle. WHY: the production
# image and a clean VM must both reclaim an orphaned TruACP/Vite listener rather
# than depend on lsof happening to exist in a developer's base environment.
command -v lsof      &>/dev/null || APT_MISSING+=(lsof)
# Debian 12 ships postgresql-client-15 only: add the PostgreSQL apt repo
# (pgdg) when the distribution has no postgresql-client-16 (issue #234).
ensure_pgdg() {
  local key=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc
  local list=/etc/apt/sources.list.d/pgdg.list
  local line="deb [signed-by=$key] https://apt.postgresql.org/pub/repos/apt ${VERSION_CODENAME:?missing in /etc/os-release}-pgdg main"
  [[ -s "$key" && "$(cat "$list" 2>/dev/null)" == "$line" ]] && return 0
  warn "adding the PostgreSQL apt repo (pgdg) for postgresql-client-16"
  if ! dpkg -s curl ca-certificates &>/dev/null; then
    sudo env "${APT_QUIET[@]}" apt-get install -y curl ca-certificates || fail "apt-get install curl ca-certificates failed"
  fi
  sudo install -d /usr/share/postgresql-common/pgdg
  sudo curl -fsSL -o "$key" https://www.postgresql.org/media/keys/ACCC4CF8.asc || fail "download of the pgdg key failed"
  echo "$line" | sudo tee "$list" >/dev/null
  sudo apt-get update -qq || fail "apt-get update failed"
}
if [[ ${#APT_MISSING[@]} -gt 0 ]]; then
  warn "installing missing apt packages: ${APT_MISSING[*]}"
  sudo apt-get update -qq || fail "apt-get update failed"
  if [[ " ${APT_MISSING[*]} " == *" postgresql-client-16 "* ]] \
    && ! apt-cache policy postgresql-client-16 2>/dev/null | grep -q 'Candidate: [0-9]'; then
    ensure_pgdg
  fi
  sudo env "${APT_QUIET[@]}" apt-get install -y "${APT_MISSING[@]}" || fail "apt-get install ${APT_MISSING[*]} failed"
fi
ok "psql, redis-cli, rclone, lsof available"

case "$ARCH" in
  amd64) GH_SHA="$GH_SHA_AMD64" ;;
  arm64) GH_SHA="$GH_SHA_ARM64" ;;
  *) fail "unsupported GitHub CLI architecture: $ARCH" ;;
esac
GH_INSTALLED_VERSION="$(gh --version 2>/dev/null | awk 'NR==1{print $3}' || true)"
if [[ "$GH_INSTALLED_VERSION" != "$GH_VERSION" ]]; then
  warn "installing verified GitHub CLI ${GH_VERSION}..."
  GH_TMP="$(mktemp -d)"
  GH_ARCHIVE="gh_${GH_VERSION}_linux_${ARCH}.tar.gz"
  curl -fsSL -o "$GH_TMP/$GH_ARCHIVE" \
    "https://github.com/cli/cli/releases/download/v${GH_VERSION}/${GH_ARCHIVE}" \
    || fail "GitHub CLI ${GH_VERSION} download failed"
  echo "$GH_SHA  $GH_TMP/$GH_ARCHIVE" | sha256sum -c - \
    || fail "GitHub CLI ${GH_VERSION} checksum verification failed"
  tar -C "$GH_TMP" -xzf "$GH_TMP/$GH_ARCHIVE" \
    || fail "GitHub CLI ${GH_VERSION} extraction failed"
  sudo install -m 0755 "$GH_TMP/gh_${GH_VERSION}_linux_${ARCH}/bin/gh" /usr/local/bin/gh \
    || fail "GitHub CLI ${GH_VERSION} installation failed"
  rm -rf "$GH_TMP"
fi
[[ "$(gh --version 2>/dev/null | awk 'NR==1{print $3}')" == "$GH_VERSION" ]] \
  || fail "GitHub CLI version mismatch after installation"
ok "GitHub CLI ${GH_VERSION} available globally in /usr/local/bin"

MILVUS_CLI_VERSION="1.2.1"
UV_BIN="$(command -v uv)"
MILVUS_CLI_INSTALLED_VERSION="$(
  sudo env UV_TOOL_DIR=/opt/uv/tools "$UV_BIN" tool list 2>/dev/null \
    | awk '$1 == "milvus-cli" { sub(/^v/, "", $2); print $2; exit }'
)"
if [[ "$MILVUS_CLI_INSTALLED_VERSION" != "$MILVUS_CLI_VERSION" ]] ||
   [[ ! -x /usr/local/bin/milvus_cli ]]; then
  warn "installing global milvus-cli ${MILVUS_CLI_VERSION}..."
  sudo env \
    UV_TOOL_BIN_DIR=/usr/local/bin \
    UV_TOOL_DIR=/opt/uv/tools \
    UV_CACHE_DIR=/opt/uv/cache \
    UV_PYTHON_PREFERENCE=only-system \
    UV_LINK_MODE=hardlink \
    "$UV_BIN" tool install --force --python /usr/bin/python3 "milvus-cli==${MILVUS_CLI_VERSION}" \
    || fail "global milvus-cli ${MILVUS_CLI_VERSION} install failed"
fi
[[ -x /usr/local/bin/milvus_cli ]] \
  || fail "global milvus_cli entry point missing at /usr/local/bin/milvus_cli"
ok "milvus-cli ${MILVUS_CLI_VERSION} available globally in /usr/local/bin"

# --- 11. Install the pi coding-agent toolchain (pinned by acp/pi.version) ---
# Same pin file the image stages beside the standalone TruACP setup.sh. Format:
# one literal npm install spec per line, `#` comments and blank lines ignored,
# every entry MUST carry a version.
echo "--- Installing the pi coding-agent toolchain ---"
PI_VERSIONS_FILE="main/acp/pi.version"
[[ -f "$PI_VERSIONS_FILE" ]] || fail "$PI_VERSIONS_FILE not found — it lists the packages to install"
PI_INTEGRITY_FILE="main/acp/pi.integrity"
[[ -f "$PI_INTEGRITY_FILE" ]] || fail "$PI_INTEGRITY_FILE not found — it pins the reviewed upstream Pi artifacts"

command -v npm &>/dev/null || fail "npm is required to install the pi toolchain"

# Strip comments and surrounding whitespace, drop blank lines.
mapfile -t PI_PACKAGES < <(
  sed -e 's/#.*//' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' "$PI_VERSIONS_FILE" | grep -v '^$'
)
[[ ${#PI_PACKAGES[@]} -gt 0 ]] || fail "$PI_VERSIONS_FILE lists no packages"

# Every entry must be pinned; an unpinned spec would silently install latest and
# break reproducibility. The leading @ of a scoped name is stripped first so only
# a real version separator counts (`@scope/name` unpinned, `@scope/name@1.2.3` pinned).
for pkg in "${PI_PACKAGES[@]}"; do
  case "${pkg#@}" in
    *@*) ;;
    *) fail "$PI_VERSIONS_FILE: '$pkg' has no version — every entry must be pinned as <module>@<version>" ;;
  esac
done

while IFS= read -r integrity_line; do
  integrity_line="$(sed -e 's/#.*//' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' <<<"$integrity_line")"
  [[ -n "$integrity_line" ]] || continue
  read -r spec expected_integrity extra <<<"$integrity_line"
  [[ -n "$spec" && -n "$expected_integrity" && -z "$extra" ]] \
    || fail "$PI_INTEGRITY_FILE contains an invalid entry: $integrity_line"
  printf '%s\n' "${PI_PACKAGES[@]}" | grep -Fqx "$spec" \
    || fail "$PI_INTEGRITY_FILE pins $spec, but pi.version does not install it"
  actual_integrity="$(npm view "$spec" dist.integrity)" \
    || fail "could not read registry integrity for $spec"
  [[ "$actual_integrity" == "$expected_integrity" ]] \
    || fail "integrity mismatch for $spec (expected $expected_integrity, received $actual_integrity)"
done <"$PI_INTEGRITY_FILE"

echo "Packages pinned by $PI_VERSIONS_FILE:"
for pkg in "${PI_PACKAGES[@]}"; do
  printf '  %-45s %s\n' "${pkg%@*}" "${pkg##*@}"
done

# Use the setup-owned npm prefix so the selected user location applies to every
# global npm install. --force lets a re-run overwrite bin links left by a
# previously-installed adapter.
# Run from $HOME so npm's git fetch does not stumble into this repo's submodules.
( cd "$HOME" && npm install -g --force --prefix "$NPM_GLOBAL_PREFIX" "${PI_PACKAGES[@]}" ) \
  || fail "npm install of the pi toolchain failed"

hash -r
# pi.version pins the upstream Pi CLI. Codex and Claude Code are not installed
# (issue #331); Hermes, the other agent, is installed below.
command -v pi &>/dev/null || fail "pi not on PATH after install (expected $NPM_GLOBAL_BIN/pi)"
ok "pi toolchain installed (${#PI_PACKAGES[@]} pinned packages)"

# --- 11b. Install Hermes Agent and run it as a service (spec/331-hermes.md) ---
# Pinned by image/hermes.version, the same file the image reads. The upstream
# installer puts the code and its own Python/Node under ~/.hermes and the
# `hermes` launcher in ~/.local/bin. No browser, no computer-use driver, and no
# service of its own: the two units below are ours.
echo "--- Installing Hermes Agent ---"
HERMES_VERSION_FILE="image/hermes.version"
[[ -f "$HERMES_VERSION_FILE" ]] || fail "$HERMES_VERSION_FILE not found — it pins the Hermes commit"
HERMES_COMMIT="$(grep -v '^[[:space:]]*#' "$HERMES_VERSION_FILE" | tr -d '[:space:]')"
[[ "$HERMES_COMMIT" =~ ^[0-9a-f]{40}$ ]] || fail "$HERMES_VERSION_FILE must hold one 40-character commit SHA"
HERMES_HOME_DIR="$HOME/.hermes"
HERMES_BIN="$HOME/.local/bin/hermes"
if [[ -x "$HERMES_BIN" ]] && [[ "$(git -C "$HERMES_HOME_DIR/hermes-agent" rev-parse HEAD 2>/dev/null)" == "$HERMES_COMMIT" ]]; then
  ok "Hermes already installed at ${HERMES_COMMIT:0:12}"
else
  HERMES_INSTALLER="$(mktemp)"
  # The installer comes from the pinned commit too, not from a moving URL.
  curl -fsSL "https://raw.githubusercontent.com/NousResearch/hermes-agent/$HERMES_COMMIT/scripts/install.sh" -o "$HERMES_INSTALLER" \
    || fail "download of the Hermes installer failed"
  ( cd "$HOME" && bash "$HERMES_INSTALLER" --non-interactive --skip-browser --skip-computer-use \
      --no-gateway-service --commit "$HERMES_COMMIT" ) || fail "Hermes install failed"
  rm -f "$HERMES_INSTALLER"
fi
[[ -x "$HERMES_BIN" ]] || fail "hermes launcher missing at $HERMES_BIN"
"$HERMES_BIN" acp --check >/dev/null || fail "hermes acp --check failed — TruACP cannot start Hermes"

# The dashboard (the "Hermes admin" of Configure) is bound to loopback and only
# reached through the Trustant server, which sends this token (main/hermes.go).
HERMES_TOKEN_FILE="$HERMES_HOME_DIR/dashboard.token"
if [[ ! -s "$HERMES_TOKEN_FILE" ]]; then
  ( umask 077 && head -c 32 /dev/urandom | base64 | tr -d '=+/\n' >"$HERMES_TOKEN_FILE" )
fi

# System services that run as this user: `hermes acp` (spawned by TruACP)
# attaches to the gateway through this user's ~/.hermes, and the agent works on
# this user's files. PATH is the setup PATH, so its tools find ops, node and go.
if [[ -d /run/systemd/system ]]; then
  hermes_unit() { # <name> <description> <after> <extra unit lines> <hermes args...>
    local name="$1" description="$2" after="$3" extra="$4"; shift 4
    sudo tee "/etc/systemd/system/$name.service" >/dev/null <<UNIT
[Unit]
Description=$description
After=network-online.target $after

[Service]
User=$(id -un)
WorkingDirectory=$HOME
Environment=HOME=$HOME
Environment=PATH=$PATH
Environment=HERMES_HOME=$HERMES_HOME_DIR
Environment=HERMES_DASHBOARD_SESSION_TOKEN=file:$HERMES_TOKEN_FILE
ExecStart=$HERMES_BIN $*
Restart=always
RestartSec=3
$extra

[Install]
WantedBy=multi-user.target
UNIT
  }
  hermes_unit hermes-gateway "Hermes Agent gateway" "" "" gateway run --external-supervisor
  # 78: the dashboard refuses to start (port taken, bad config); do not loop.
  hermes_unit hermes-dashboard "Hermes Agent dashboard (Trustant's Hermes admin)" hermes-gateway.service \
    "RestartPreventExitStatus=78" dashboard --host 127.0.0.1 --port 9119 --no-open
  sudo systemctl daemon-reload
  sudo systemctl enable hermes-gateway hermes-dashboard >/dev/null 2>&1 || warn "could not enable the Hermes services"
  sudo systemctl restart hermes-gateway hermes-dashboard || warn "could not start the Hermes services"
  ok "Hermes ${HERMES_COMMIT:0:12} installed; hermes-gateway and hermes-dashboard run as $(id -un)"
else
  warn "systemd is not running — Hermes installed, services not started"
fi

# --- 12. Install MCP servers (openserverless, redis, milvus, postgres, s3) ---
# Mirrors image/Dockerfile but for the local user (~/.local/bin, no /opt/uv/*).
echo "--- Installing MCP servers for local use ---"
MCP_BIN="$HOME/.local/bin"
mkdir -p "$MCP_BIN"

command -v uv &>/dev/null || fail "uv is required to install MCP servers"

# postgres, redis, milvus MCP servers via uv tool (same pins as the Dockerfile)
MILVUS_MCP_SPEC="git+${MILVUS_MCP_REPO}@${MILVUS_MCP_REF}"
MILVUS_MCP_RECEIPT="$(uv tool dir)/mcp-server-milvus/uv-receipt.toml"

# WHY the extra pins below: postgres-mcp, redis-mcp-server, and mcp-server-milvus
# declare an open upper bound on the MCP SDK (`mcp[cli]>=1.5.0` / `>=1.9.4`, or no
# bound at all for the milvus fork), but all three still import
# `mcp.server.fastmcp`, which mcp 2.x renamed to `mcp.server.mcpserver`.
# Left unpinned, uv resolves mcp 2.x and each server dies at import; OpenCode
# only sees the stdio pipe close and reports `-32000: Connection closed`.
# The interpreter is pinned for the same class of reason: postgres-mcp requires
# pglast==7.2.0, which publishes no cp313 wheel, so a default interpreter that
# has moved on to 3.13 silently yields an incompatible pglast.
# WHY the pglast override: postgres-mcp 0.3.0 pins pglast==7.2.0, but pglast
# 7.0-7.19 were deleted from PyPI, so that pin no longer resolves at all.
# pglast==7.21 keeps the same 7.x (PG17) API postgres-mcp imports. Drop this
# once a postgres-mcp release stops pinning a deleted pglast (issue #24).
UV_PYTHON_PIN=3.12
PGLAST_OVERRIDE="$(mktemp)"
echo 'pglast==7.21' >"$PGLAST_OVERRIDE"
declare -a MCP_TOOL_SPECS=(
  "postgres-mcp==0.3.0|--with|mcp<2|--overrides|$PGLAST_OVERRIDE"
  "redis-mcp-server==0.5.0|--with|mcp<2"
  "$MILVUS_MCP_SPEC|--with|mcp<2"
)
for spec in "${MCP_TOOL_SPECS[@]}"; do
  IFS='|' read -r -a spec_parts <<<"$spec"
  tool="${spec_parts[0]}"
  UV_INSTALL_ARGS=("${spec_parts[@]:1}")
  if [[ "$tool" == "$MILVUS_MCP_SPEC" ]]; then
    if [[ ! -f "$MILVUS_MCP_RECEIPT" ]] ||
       ! grep -Fq "$MILVUS_MCP_REPO" "$MILVUS_MCP_RECEIPT" ||
       ! grep -Fq "$MILVUS_MCP_REF" "$MILVUS_MCP_RECEIPT"; then
      # WHY: uv identifies tools by package name. Without --force, a VM carrying
      # the former upstream install can remain "already installed" after the
      # repository pin changes, even though its executable still resolves.
      UV_INSTALL_ARGS+=(--force)
    fi
  else
    # WHY --force unconditionally: uv treats these as "already installed" by
    # package name, so a VM holding the previously-resolved mcp 2.x environment
    # would never re-resolve against the constraint added above.
    UV_INSTALL_ARGS+=(--force)
  fi
  env \
    UV_TOOL_BIN_DIR="$MCP_BIN" \
    UV_LINK_MODE=hardlink \
    uv tool install --python "$UV_PYTHON_PIN" "${UV_INSTALL_ARGS[@]}" "$tool" \
    || fail "uv tool install $tool failed"
done
rm -f "$PGLAST_OVERRIDE"
grep -Fq "$MILVUS_MCP_REPO" "$MILVUS_MCP_RECEIPT" &&
  grep -Fq "$MILVUS_MCP_REF" "$MILVUS_MCP_RECEIPT" \
  || fail "installed Milvus MCP does not match ${MILVUS_MCP_REPO}@${MILVUS_MCP_REF}"

# OpenServerless MCP server via npm. Package the checked
# out sources so Lima/WSL runs exactly what the image build consumes; no guest
# Git metadata is needed, which also supports host-mounted worktrees.
command -v npm &>/dev/null || fail "npm is required to install the npm MCP servers"
[[ -f main/mcp/package.json ]] || fail "mcp submodule is not initialized (run ./start.sh on the host or: git submodule update --init main/mcp)"
OPENSERVERLESS_MCP_PACK_DIR=$(mktemp -d)
( cd main/mcp && npm pack --pack-destination "$OPENSERVERLESS_MCP_PACK_DIR" >/dev/null ) \
  || fail "packing local openserverless-mcp failed"
OPENSERVERLESS_MCP_PACKAGE=$(find "$OPENSERVERLESS_MCP_PACK_DIR" -maxdepth 1 -name 'openserverless-mcp-*.tgz' -print -quit)
[[ -n "$OPENSERVERLESS_MCP_PACKAGE" ]] || fail "local openserverless-mcp package was not created"
( cd "$HOME" && npm install -g --prefix "$NPM_GLOBAL_PREFIX" tsx "$OPENSERVERLESS_MCP_PACKAGE" ) \
  || fail "npm install of openserverless-mcp failed"
# Trustant never uses MongoDB (issue #230): remove the MCP server older
# setups installed. Idempotent; a missing package is not an error.
( cd "$HOME" && npm uninstall -g --prefix "$NPM_GLOBAL_PREFIX" mongodb-mcp-server >/dev/null 2>&1 ) || true
rm -rf "$OPENSERVERLESS_MCP_PACK_DIR"
grep -qF 'secret-unbind' "$NPM_GLOBAL_PREFIX/lib/node_modules/openserverless-mcp/src/index.ts" \
  || fail "installed openserverless-mcp does not match the checked-out source"

# Install the deterministic React analyzer separately from Agentic React. WHY:
# the latter captures UI selection context and cannot validate router/auth AST
# invariants required before a frontend change is considered done.
[[ -f main/react-mcp/package.json ]] || fail "main/react-mcp source is missing"
REACT_MCP_PACK_DIR=$(mktemp -d)
( cd main/react-mcp && npm pack --pack-destination "$REACT_MCP_PACK_DIR" >/dev/null ) \
  || fail "packing trustant-react-mcp failed"
REACT_MCP_PACKAGE=$(find "$REACT_MCP_PACK_DIR" -maxdepth 1 -name 'trustant-react-mcp-*.tgz' -print -quit)
[[ -n "$REACT_MCP_PACKAGE" ]] || fail "trustant-react-mcp package was not created"
( cd "$HOME" && npm install -g --prefix "$NPM_GLOBAL_PREFIX" tsx "$REACT_MCP_PACKAGE" ) \
  || fail "installing trustant-react-mcp failed"
rm -rf "$REACT_MCP_PACK_DIR"
command -v trustant-react-mcp &>/dev/null || fail "trustant-react-mcp is not in PATH"

# s3 MCP: the txn2/mcp-s3 release binary behind the repo's Python wrapper (as the
# Dockerfile does): release -> mcp-s3-real, wrapper (image/mcp-s3) -> mcp-s3. The
# wrapper blocks list_buckets tools and normalizes empty bucket lists.
if [[ ! -x "$MCP_BIN/mcp-s3-real" ]]; then
  MCP_S3_VER=1.3.0
  curl -sL "https://github.com/txn2/mcp-s3/releases/download/v${MCP_S3_VER}/mcp-s3_${MCP_S3_VER}_${OS}_${ARCH}.tar.gz" \
    | tar -C "$MCP_BIN" -xzf - mcp-s3 \
    || fail "mcp-s3 download failed"
  mv "$MCP_BIN/mcp-s3" "$MCP_BIN/mcp-s3-real" || fail "renaming mcp-s3 -> mcp-s3-real failed"
fi
install -m 0755 image/mcp-s3 "$MCP_BIN/mcp-s3" || fail "installing mcp-s3 wrapper failed"
install -m 0755 image/redis-mcp "$MCP_BIN/trustant-redis-mcp" \
  || fail "installing Trustant Redis MCP wrapper failed"

# Smoke-check the uv-installed Python MCP servers. WHY: a broken transitive pin
# (see the mcp<2 note above) makes these die at *import*, long before any
# connection is attempted. That failure is otherwise invisible here and only
# surfaces later as a silent "7/9 servers connected" inside OpenCode. Importing
# the module entrypoint exercises the whole import graph without needing live
# service credentials, so this stays valid on a VM with no cluster access.
echo "--- Verifying Python MCP servers can be imported ---"
for probe in "postgres-mcp:postgres_mcp" "redis-mcp-server:src.main" "mcp-server-milvus:mcp_server_milvus"; do
  probe_tool="${probe%%:*}"
  probe_module="${probe#*:}"
  "$(uv tool dir)/${probe_tool}/bin/python" -c "import ${probe_module}" 2>/tmp/mcp-probe.$$ \
    || fail "${probe_tool} fails at import: $(tail -1 /tmp/mcp-probe.$$)"
done
rm -f /tmp/mcp-probe.$$
ok "postgres, redis and milvus MCP servers import cleanly"

ok "MCP servers (browser, react, openserverless, postgres, redis, milvus, s3) installed in $MCP_BIN"

# --- 13. Build and install truacp (the ACP server that fronts `pi`) ---
# truacp serves its own React UI on :4096 and spawns the `pi` coding agent over
# stdio via the `pi-acp` adapter. Trustant launches it as
# `truacp --port <n> --dir <workbench>` (see spec/4-launch.md,
# acp/SPEC.md §10a). Its setup.sh bundles the server + embedded web UI,
# then installs the launcher at ~/.local/bin/truacp. Development setup builds
# inside the VM so project dependencies match that declared environment; image
# builds separately stage the resulting portable JavaScript bundle.
#
# acp/setup.sh owns this step: it (re)installs the pinned agents and
# integrity-verified upstream Pi packages from pi.version, builds the nested
# Trustant pi-acp fork, then,
# because a package.json is present in the working directory, builds and installs
# the ~/.local/bin/truacp launcher. It MUST be run from inside acp/:
# the build/install phases key off a package.json in the *current* directory, so
# invoking it from here would install the agents and skip the build entirely
# (acp/SPEC.md §10b).
# WHY: NPM_CONFIG_PREFIX is inherited here so the nested installer consumes the
# root policy; configuring another prefix inside the submodule would duplicate
# packages and make clean VM behavior differ from the image workflow.
echo "--- Building truacp ---"
[[ -f main/acp/package.json && -f main/acp/pi.version ]] \
  || fail "acp submodule is not initialized (run ./start.sh on the host or: git submodule update --init main/acp)"
[[ -f main/acp/pi-acp/package.json ]] \
  || fail "nested pi-acp fork is not initialized (run: git submodule update --init --recursive main/acp)"
[[ -x main/acp/setup.sh ]] || chmod +x main/acp/setup.sh
(cd main/acp && ./setup.sh) || fail "truacp build/install failed"
command -v truacp &>/dev/null || fail "truacp not on PATH after install (expected ~/.local/bin/truacp)"
ok "truacp installed ($(command -v truacp))"

# Ensure the shell PATH matches the image ordering, including BOTH the Go toolchain
# dir (GOROOT/bin — where `go` itself lives, via g) and the Go install bin dir
# (GOBIN/GOPATH-bin — where air lands), so a fresh shell finds `go` AND `air`.
# Omitting GOROOT/bin makes `go` vanish, which in turn hides air.
#
# WHY both files: Ubuntu's stock ~/.bashrc returns early for non-interactive
# shells, so a PATH line appended there is dead code under `bash -lc` (and under
# `ssh <host> <cmd>`) — that is how `pi` ends up "installed but
# not found". ~/.profile is read by login shells regardless of interactivity, so
# it is the file that actually carries the toolchain. ~/.bashrc keeps the same
# ordering for interactive non-login shells, which never source ~/.profile.
GO_ROOT_BIN="$(go env GOROOT)/bin"
IMAGE_PATH="\$HOME/.local/bin:${NPM_GLOBAL_BIN}:\$HOME/.ops/linux-${ARCH}/bin:${GO_ROOT_BIN}:${GO_BIN}:/usr/local/bin:/usr/bin:/bin"
for shell_rc in "$HOME/.profile" "$HOME/.bashrc"; do
  if ! grep -qF "$IMAGE_PATH" "$shell_rc" 2>/dev/null; then
    echo "export PATH=\"$IMAGE_PATH\"" >> "$shell_rc"
    ok "added image PATH ordering to ${shell_rc/#$HOME/\~}"
  fi
done


# include bash aliases from openserverless
curl -sL https://raw.githubusercontent.com/apache/openserverless/refs/heads/0.9.0/bash_aliases >~/.bash_aliases


# Note: per-app AGENTS.md / .openserverless-contract.md are written at launch by
# the Go binary, and skills come from OPS_SKILLS (default trustable-ai/skills)
# cloned at launch by skills.go — setup does nothing for these.

echo ""
echo -e "${GREEN}=== Setup complete! ===${NC}"
echo "Restart your shell or run: source ~/.profile"
echo "Then run ./run.sh inside the VM."
