# Repository-root `setup.sh`

> **Paths.** `setup.sh` stays at the repo root. The `.env` it creates/validates is `main/.env` (against `main/.env.dist`); the sources it builds are `main/acp`, `main/mcp` and `main/react-mcp`.

This specification defines the repository-root `setup.sh`. The script recreates,
inside a supported Ubuntu development
target, the same environment that `image/Dockerfile` builds, so that `./run.sh`
can be run with all MCP servers and references ready. Supported targets are the
Ubuntu `trudev` Lima VM created by `./start.sh`, a native Debian 12+ or Ubuntu
24.04+ host initialized by the same `./start.sh` (see [start.md](start.md)), and
Ubuntu on WSL — each with local k3s, passwordless sudo, and systemd enabled.
At startup setup.sh repeats start.sh's distribution check (Debian 12+ or Ubuntu
24.04+, from `/etc/os-release`; issue #234) and aborts on anything older.

setup.sh runs INSIDE the VM, as the mirrored guest user (the macOS user that
`start.sh` recreated in the VM with the same UID + passwordless sudo). `start.sh`
invokes it automatically after provisioning (`limactl shell --workdir "$PWD"
trudev ./setup.sh`), so the normal flow is just `./run.sh` on the host; you can
also run it manually via `./util/ssh.sh ./setup.sh` or from a login shell in the VM
(`limactl shell trudev`). It is idempotent — re-runs just verify. The repo is
virtiofs-mounted at its host path and is writable by this user.

`start.sh` allocates 60 GiB to a new `trudev` instance. This is the minimum
supported development capacity for the local k3s service images, containerd
snapshots, and repeated Trustant image imports without the known 40 GiB
DiskPressure failure. Existing larger instances are left unchanged.

On WSL, run `setup.sh` manually as the Linux development user. The repository
should live in the WSL Linux filesystem, and `/etc/rancher/k3s/k3s.yaml` must
describe the k3s running in that same WSL instance. WSL remains an Ubuntu
local-k3s target, but service forwarding must be supplied explicitly with the
same pinned `kubefwd` used by `trudev`; repository setup must not rewrite the
Windows or Linux resolver configuration.

Runtime tools are installed for the local user. npm global packages use the
setup-owned user prefix (default `~/.npm-global`), while uv tools, wrappers, and
the TruACP launcher remain under `~/.local/bin` and
`~/.local/lib/truacp`; Pi state remains under `~/.pi/agent`. The pinned
upstream Milvus CLI is a system prerequisite under `/opt/uv/tools` with entry
points in `/usr/local/bin`; `~/.local/bin/milvus_cli` belongs exclusively to
Trustant's per-app wrapper. `sudo` is otherwise limited to system packages and
system prerequisites (the guest user has passwordless sudo). npm global
installation never uses `sudo`. This mirrors the Dockerfile's per-user
(`trustant`) stages while keeping the wrapper boundary identical in Lima and
the image.

When I say add to the PATH, persist it for the bash login shell (the VM is
Ubuntu). Write the canonical PATH line to **both `~/.profile` and `~/.bashrc`**:
Ubuntu's stock `~/.bashrc` returns early for non-interactive shells, so a line
appended only there is dead code under `bash -lc` and `ssh <host> <cmd>` — the
failure mode where `pi` is installed yet "not found".
`~/.profile` is read by login shells regardless of interactivity; `~/.bashrc`
keeps the same ordering for interactive non-login shells.

If a check fails, abort and warn the user.

0. Read from image/Dockerfile the variables in the format

ARG <VARIABLE>=<VALUE>

and set the env vars

- OLLAMA_VERSION
- MILVUS_MCP_REPO
- MILVUS_MCP_REF

1. Ensure a proper .env exists, then load it.

There are three env sources: `.env.dist` (the portable template), `image/env`
(baked into the container image: HOME=/home/trustant, workspace under it, AIP at
api.nuvolaris.io), and the .env we generate here (the image layout, but rooted at
the guest user's own $HOME).

- A pre-#250 `.env` / `.env.default` at the repo root is first **moved** to
  `main/` (when `main/` has none) — by `start.sh`, `setup.sh` and `run.sh` alike —
  so an existing checkout keeps its workspace and credentials.
- If .env is ABSENT, create it from the .env.dist key set with in-VM values:
  - WORKSPACE_DIR=$HOME/workspace
  - WORKBENCH_DIR=$HOME/workbench          (absolute, under the guest $HOME — not
    .env.dist's relative ./workbench, so the checks below and run.sh hold
    regardless of cwd)
  - OLLAMA_ENDPOINT=http://localhost:11434
  - OPENAI_BASE_URL=http://localhost:11434/v1
  - OPENAI_API_KEY=dummy
  - AIP_REGISTER_URL=https://api.nuvolaris.io/_register
  - AIP_BASE_URL=https://api.nuvolaris.io/api/v2/
    Use the PROD api.nuvolaris.io endpoints, NOT .env.dist's localhost:8080: the
    ai-proxy is not part of the local k3s cluster and nothing serves it on
    localhost:8080 in the VM. Both image/env and the repo's in-VM .env use
    api.nuvolaris.io. (A user running a local ai-proxy can override afterwards.)
  - GIT_USER=TrustantUser
  - GIT_EMAIL=noreply@example.com
- If .env is PRESENT, do NOT overwrite it — validate it as before: every key in
  .env.dist must be set (no empty value, no leftover <placeholder>), warn/abort on
  any missing. `GITHUB_TOKEN` is the exception: it is optional (only the developer
  `ghlogin.sh` reads it), so the `.env` written by `install` passes.
- Then `mkdir -p "$WORKSPACE_DIR"` and `mkdir -p "$WORKBENCH_DIR"`, load .env with
  the bash loop, and confirm both dirs exist (they now will).

2. check ops is in the path and that it resolves the Trustant task source

ops may already be present from the VM's trustant package. If ops is missing,
install it and add ~/.ops/linux-<arch>/bin to the path:

curl -sL n7s.co/get-ops-tru | bash

Use `get-ops-tru`, NOT `get-ops`. They are different installers: `get-ops`
resolves `apache/openserverless-task` and the Apache CLI build, while
`get-ops-tru` resolves `trustable-ai/openserverless-task` and the Trustant CLI
build. Installing the wrong one is how a machine ends up on the upstream fork.

Do NOT export OPS_REPO or OPS_BRANCH around the install. The source is wired
into the binary; both variables are obsolete and still override that default, so
setting them is what silently points ops at the wrong fork.

Then assert `ops -info` reports

OPS_REPO: https://github.com/trustable-ai/openserverless-task

and fail otherwise. The check is against the wired-in source, not against a
Dockerfile ARG. Fail with the same remediation when OPS_REPO or OPS_BRANCH is
found set in the environment at all — that is the exact misconfiguration this
guards, and it would otherwise make the assertion above pass or fail for the
wrong reason.

3. Add to the path ~/.ops/linux-<arch>/bin (<arch> from dpkg --print-architecture:
arm64/amd64) and check uv is in path. If uv is missing, install it for the user:

curl -LsSf https://astral.sh/uv/install.sh | env UV_INSTALL_DIR="$HOME/.local/bin" INSTALLER_NO_MODIFY_PATH=1 sh

4. if g is not in the path, install it — even when another `go` (apt,
/usr/local/go) is already on the path; g's toolchain is prepended so it wins:

curl -sSL https://raw.githubusercontent.com/voidint/g/master/install.sh | bash

Source `~/.g/env` first when it already exists, restoring both `~/.g/bin` and
the active Go toolchain to `PATH`, then activate the Go version in `go.mod`.
Repeated setup runs must not reinstall `g` or report it missing merely because
a non-interactive Lima/WSL shell did not inherit its environment.

add the Go install bin dir to the PATH (GOBIN if set, else `go env GOPATH`/bin),
then install air (go install github.com/air-verse/air@latest)

then install license-eye, the Apache skywalking-eyes license-header tool, at a
pinned version (go install
github.com/apache/skywalking-eyes/cmd/license-eye@v0.8.0). It enforces the AGPL
headers declared in `.licenserc.yaml`: `license-eye header check` reports files
missing a header, `license-eye header fix` adds one. The version is pinned
rather than `@latest` because the header recognition pattern changes between
releases, which would rewrite files that already carry a valid header.

5. if npm is not on the path, install Node 24 via NodeSource (matching the
Dockerfile; node may already be present from the VM package):

curl -fsSL https://deb.nodesource.com/setup_24.x | sudo -E bash -
sudo apt-get install -y nodejs

After npm is available and before any global npm installation, repository-root
`setup.sh` owns one npm-prefix policy:

- use `NPM_CONFIG_PREFIX` when explicitly supplied and compatible;
- otherwise preserve the current `npm config get prefix` when it is an absolute,
  writable directory owned by the current user;
- otherwise default to `$HOME/.npm-global`;
- create `<prefix>/bin` and `<prefix>/lib/node_modules` without sudo;
- export `NPM_CONFIG_PREFIX=<prefix>` and prepend `<prefix>/bin` to the current
  setup process PATH;
- persist the prefix with `npm config set ... --location=user`;
- persist the PATH through the canonical PATH line written to both `~/.profile`
  and `~/.bashrc`. Repeated setup runs must not duplicate that line in either
  file.

An explicitly configured prefix that is relative, owned by another user, or
not writable without privilege is incompatible and falls back with a warning to
`$HOME/.npm-global`. `trustant-acp/setup.sh` consumes this exported/configured
prefix; it does not own another persistent default in the repository-root flow.
The image build remains reproducible: it invokes the same nested installer as
the image build user and uses that build context's writable npm prefix.

6. ensure $HOME/.local/bin is the first entry in the path and warn if not. The
selected npm `<prefix>/bin` must also be present before npm-installed commands
are verified.

7. check you can reach OpenWhisk.

locate the <apihost>:

- first reading the env variables OPS_APIHOST/APIHOST/TRUSTANT_DEFAULT_APIHOST if
  defined (prefer whatever the in-VM ops is already configured with — the package
  may set OPS_APIHOST)
- otherwise use http://miniops.me

Inside the VM you talk to traefik on :80 directly, which matches the *.miniops.me
ingress hosts. Do NOT use the host-side <ip>.nip.io:8080 reverse proxy from
start.sh — that exists to serve the macOS host, not the VM.

verify curl -sL <apihost>/api/info | jq .description returns OpenWhisk

8. Select the Kubernetes client and extract the kubeconfig for ops from the
LOCAL k3s (no ssh, no IP rewrite — `127.0.0.1` in k3s.yaml is already correct
inside Lima or WSL).

Prefer a standalone `kubectl` when present; otherwise use the client guaranteed
by the Trustant package as `k3s kubectl`. Abort with a clear error if neither
exists. All subsequent commands must use that selected client with
`KUBECONFIG=~/.ops/tmp/kubeconfig`; do not invoke an assumed standalone
`kubectl` directly.

mkdir -p ~/.ops/tmp
sudo cat /etc/rancher/k3s/k3s.yaml > ~/.ops/tmp/kubeconfig
chmod 600 ~/.ops/tmp/kubeconfig

Only do this if ~/.ops/tmp/kubeconfig is missing or invalid (the package may
already have wired ops). sudo is passwordless for the guest user.

After writing the file, wait for `/readyz` and show the real client/API error if
the local cluster does not become ready. Do not hide a missing executable or
connection error behind a generic CoreDNS message.

After kubeconfig is valid, do not modify resolver configuration or restart
resolver services. Processes outside the cluster reach service names through
the single namespace-wide `kubefwd` process owned by repository-root `run.sh`.
The `trudev` and native-Linux provisioning paths both install the pinned
forwarder through repository-root `start.sh`; WSL must provide that same
executable before `run.sh` starts.

9. check you have administrative power
ensuring `ops admin listuser` does not return error

10. check the CLI tools the image ships are available; install any that are
missing (apt via passwordless sudo, the pinned upstream Milvus CLI via uv):

- psql       (postgresql-client-16). When the distribution has no candidate
  for it (Debian 12 ships only 15), setup.sh first adds the PostgreSQL apt repo
  idempotently: the key `ACCC4CF8.asc` into
  `/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc` and
  `/etc/apt/sources.list.d/pgdg.list` with
  `deb [signed-by=…] https://apt.postgresql.org/pub/repos/apt <VERSION_CODENAME>-pgdg main`,
  installing `curl ca-certificates` if missing. Ubuntu 24.04 needs no repo.
- redis-cli  (redis-tools)
- rclone
- lsof, required by Trustant's orphaned TruACP/Vite listener recovery
- milvus-cli 1.2.1, installed globally with its upstream entry points under
  `/usr/local/bin`
- GitHub CLI 2.96.0, installed from the official Linux tarball under
  `/usr/local/bin/gh`

(uv itself was ensured in step 3. There is no `/opt/homebrew` in the VM.
`~/.local/bin/milvus_cli` is reserved for the configured Trustant wrapper
generated at app launch; setup must not place the upstream executable there.)

The GitHub CLI release is owned by `GH_VERSION`, `GH_SHA_AMD64`, and
`GH_SHA_ARM64` in `image/Dockerfile`. Setup reads those exact values, selects
only amd64/arm64, verifies the archive SHA-256 before extraction, and rejects a
different installed version instead of accepting a floating distro package.
The CLI is only a runtime dependency at this stage: setup does not authenticate
an account and never reads a developer machine's normal `~/.config/gh`.

11. Install the pinned Pi coding-agent toolchain.

- Read literal npm install specifications from `trustant-acp/pi.version`,
  ignoring comments and blank lines.
- Reject any entry without an explicit version separator; setup must never
  resolve a floating Pi CLI or extension.
- Install the complete list globally under the selected user-owned npm prefix
  and verify the upstream Pi CLI (`pi`) is on `PATH`. Codex and Claude Code are
  not installed (issue #331).

Then install **Hermes Agent** ([331-hermes.md](331-hermes.md)): run the upstream
installer from the commit pinned in `image/hermes.version`
(`--non-interactive --skip-browser --skip-computer-use --no-gateway-service
--commit <pin>`), check `hermes acp --check`, create
`~/.hermes/dashboard.token`, and write, enable and restart two systemd system
units that run as the guest user: `hermes-gateway` (`hermes gateway run`) and
`hermes-dashboard` (`hermes dashboard` on `127.0.0.1:9119`). These two units
are the only systemd state `setup.sh` changes.

Do not install OpenCode, use `https://opencode.ai/install`, or replace the
checked-in Trustant ACP adapter with a public unpinned package.

12. install in ~/.local/bin the mcp servers for openserverless, redis,
milvus, postgres, and s3 (never MongoDB, issue #230) using the same procedure in image/Dockerfile
(do not use `/opt/uv/*` vars and install everything for the local user).

The python-based mcp servers (postgres, redis, milvus) are installed with uv,
pointing the tool bin dir to ~/.local/bin:

```
for tool in \
    postgres-mcp==0.3.0 --with 'mcp<2' --overrides <(echo pglast==7.21) \
    redis-mcp-server==0.5.0 --with 'mcp<2' \
    git+https://github.com/trustable-ai/mcp-server-milvus.git@a7e624f3057a0d739528bca3ed92504943224ceb --with 'mcp<2' ;
do
    env UV_TOOL_BIN_DIR="$HOME/.local/bin" uv tool install --python 3.12 $tool
done
```

`postgres-mcp`, `redis-mcp-server`, and `mcp-server-milvus` must all be
constrained to the 1.x MCP SDK. They declare an open (or absent) upper bound
(`mcp[cli]>=1.5.0` / `>=1.9.4`) but still import `mcp.server.fastmcp`, which mcp
2.x renamed to `mcp.server.mcpserver`. Unconstrained, uv resolves mcp 2.x and
each server dies at import; the launcher sees only the stdio pipe close and
reports `-32000: Connection closed`, which surfaces to the user as a silent
"7/9 servers connected".

Pin the interpreter to 3.12 for the same class of reason: `postgres-mcp`
requires `pglast==7.2.0`, which publishes no cp313 wheel, so a host whose
default interpreter has moved to 3.13 silently resolves an incompatible pglast
and fails with `cannot import name 'parse_sql' from 'pglast'`.

`postgres-mcp==0.3.0` hard-pins `pglast==7.2.0`, but pglast 7.0–7.19 were
deleted from PyPI, so that pin is unresolvable. Install it with a uv overrides
file containing `pglast==7.21` (same 7.x / PG17 API; `postgres_mcp` imports and
`parse_sql` works). Drop the override once a postgres-mcp release no longer pins
a deleted pglast (issue #24).

Because uv identifies tools by package name, an environment already holding the
unconstrained resolution stays "already installed" and never re-resolves against
these constraints; install both with `--force`.

After installing, verify each uv-managed Python MCP server can be imported
(`<uv tool dir>/<tool>/bin/python -c "import <module>"` for `postgres_mcp`,
`src.main`, and `mcp_server_milvus`) and fail setup when one does not. An
import-time break is otherwise invisible at setup time and only appears later as
a reduced server count inside the agent runtime.

Install the checked-in `image/redis-mcp` as
`~/.local/bin/trustant-redis-mcp` after the pinned upstream Redis server.
Launch selects this Trustant wrapper and passes the application prefix only
through the private managed MCP environment. The wrapper must fail closed on
an absent/invalid prefix or an unreviewed tool and must match the production
image byte-for-byte.

The Milvus MCP source and commit are declared by
`MILVUS_MCP_REPO`/`MILVUS_MCP_REF` in `image/Dockerfile` and consumed by both
the image and this development setup. Use the Trustant fork at the exact
checked-in commit; never install its floating `main` or fall back directly to
the `zilliztech` upstream URL. On an existing VM, inspect uv's
`mcp-server-milvus/uv-receipt.toml`; if either repository or revision differs,
force-reinstall the pinned specification and verify the resulting receipt.
Package-name-only “already installed” output is not sufficient evidence because
it can leave an executable created from the previous upstream source.

Package the repository `mcp` submodule and install that tarball using npm
(global, under the selected user-owned npm prefix):

```
pack_dir=$(mktemp -d)
(cd mcp && npm pack --pack-destination "$pack_dir")
npm install -g tsx "$pack_dir"/openserverless-mcp-*.tgz
```

Do not install OpenServerless MCP directly from GitHub in development: that
would overwrite Trustant's checked-out protocol-error, secret, and connector
fixes whenever `run.sh` recreates the environment. Verify that the installed
source contains the local `secret-unbind` registration.

Trustant never uses MongoDB (issue #230): `mongodb-mcp-server` is not
installed, and setup runs an idempotent `npm uninstall -g mongodb-mcp-server`
to remove the copy older setups installed.

The VM development packages also include `python3-pytest` and
`python3-dotenv`, matching generated application tests without requiring the
assistant to modify the system Python environment during a session.

Pack `main/react-mcp/` and install the resulting `trustant-react-mcp` package
plus `tsx` under the selected npm prefix. The React MCP is a read-only deterministic
validator and is separate from optional Agentic React. Setup must verify that the
managed MCP command resolves on PATH before completing.

The S3 MCP is downloaded as a release binary and installed behind the repo's
Python wrapper (image/mcp-s3), exactly as the Dockerfile does: the release binary
becomes mcp-s3-real, and the wrapper is installed as mcp-s3 (it blocks the
list_buckets tools and normalizes empty bucket lists, delegating to the adjacent
mcp-s3-real in the local bin directory):

```
export VER=1.3.0 ARCH="$(uname -m | sed -e s/x86_64/amd64/ -e s/aarch64/arm64/)" OS="$(uname -s | tr A-Z a-z)"
curl -sL https://github.com/txn2/mcp-s3/releases/download/v${VER}/mcp-s3_${VER}_${OS}_${ARCH}.tar.gz |\
    tar -C "$HOME/.local/bin" -xzvf - mcp-s3
mv "$HOME/.local/bin/mcp-s3" "$HOME/.local/bin/mcp-s3-real"
install -m 0755 image/mcp-s3 "$HOME/.local/bin/mcp-s3"
```

The Go server writes each app's `.mcp.json` referencing these servers by command
name (mcp-s3, postgres-mcp, trustant-redis-mcp, mcp-server-milvus,
openserverless-mcp), so "MCP ready" means all of them resolve
on the guest's PATH.

13. Build and install TruACP/Pi from the checked-out `trustant-acp` submodule.

Every Pi package must be pinned in `trustant-acp/pi.version`. Run
`trustant-acp/setup.sh` from inside that directory so it builds the bundled UI,
installs the pinned agents/adapters, and creates `~/.local/bin/truacp`. Verify
that `pi`, `pi-acp`, and `truacp` resolve from the guest PATH. Do not install an
OpenCode runtime or `@opencode-ai/plugin`: issue #51 is a hard Pi cutover.
After registering the pinned `pi-mcp-adapter@2.11.0`, the same installer applies
its version-guarded Streamable HTTP session-recovery transform even when
`pi install` was skipped as already registered. The transform must validate all
source targets before writing, remain idempotent, reconnect and refresh
tools/resources after an expired server session, and retry a tool call at most
once. A version or source-layout mismatch is a setup failure.
After the global install it also patches every installed copy of the pinned
`@earendil-works/pi-ai` so Ollama's 429 "session usage limit" is not retried
(issue #206); see [pi.md](pi.md). It is idempotent and a missing anchor is a
setup failure.
The same setup installs the reviewed issue #57 extension at
`~/.local/lib/truacp/extensions/trustant-runtime.ts`. A missing extension is
a setup failure because managed Trustant must not start an unguarded Pi
session. Standalone TruACP does not load this extension unless the host selects
it through the typed launch contract.

This is the "references ready" prerequisite. Ensure the persisted PATH (written
to both `~/.profile` and `~/.bashrc`, see above) matches the image ordering,
including the selected npm prefix bin and the Go bin dir (GOBIN/GOPATH-bin), so
a fresh login shell finds npm-installed commands and air. Because a user can invoke `run.sh` immediately after `setup.sh` from the
same shell, `run.sh` must also recover the persisted npm prefix itself, prepend
`~/.local/bin:<npm-prefix>/bin`, and fail before launch unless both `pi` and
`pi-acp` resolve:

~/.local/bin:<npm-prefix>/bin:~/.ops/linux-<arch>/bin:<go-bin>:/usr/local/bin:/usr/bin:/bin

Note (no action needed): per-app `AGENTS.md`, `.openserverless-contract.md`,
and `.mcp.json` are written at launch by the Go binary, which also links
`CLAUDE.md` to `AGENTS.md` and `.claude` to `.agents`. There is no
project-local `opencode.md`. Skills come from
OPS_SKILLS (default `trustable-ai/skills`) cloned at launch by `skills.go`;
setup does nothing for these, but they are covered when an app is launched.

## Upstream Pi setup contract (#71)

This section supersedes earlier nested-Pi-build instructions. Clean `trudev`
setup installs the exact upstream Pi `0.82.0` package set from
`trustant-acp/pi.version` only after matching every entry in
`trustant-acp/pi.integrity`. It must not initialize or build a Pi source fork,
consume locally staged Pi tarballs, or rely on host npm caches. The nested
`trustant-acp/pi-acp` fork remains required and is built by the ACP installer.
