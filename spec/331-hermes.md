# Replace Codex and Claude Code with Hermes

Remove Codex and Claude Code from the docker image and the dev VM. Add
[Hermes Agent](https://github.com/NousResearch/hermes-agent) (MIT, Nous
Research) as a TruACP agent next to Pi, running as a service, with its admin
page reachable from Configure.

## What Hermes gives us (checked on tag v1.0.7)

- **ACP is stdio only.** `hermes acp` is a per-client process that attaches to
  the long-lived **Hermes gateway** (`hermes gateway run`). So "Hermes as an
  ACP service" means: the gateway is the service, TruACP spawns `hermes acp`.
- **The admin page is `hermes dashboard`** (port 9119: config, keys, sessions,
  logs, skills, MCP). Upstream calls it deprecated; its replacement
  (`hermes webapp`) sends `frame-ancestors 'none'` and cannot be put in an
  iframe, so we use the dashboard.
- The dashboard supports a path prefix (`X-Forwarded-Prefix`), checks the
  `Host` header on loopback, and takes a provisioned
  `HERMES_DASHBOARD_SESSION_TOKEN`.
- Model config is `~/.hermes/config.yaml` (`model.provider: custom`,
  `base_url`, `api_key`, `default`).

## Plan

### 1. Remove Codex and Claude Code

- `acp` submodule: drop the `claude` and `codex` agents (`config.json`,
  `server/config-store.ts`), the on-demand Claude installer and both login
  flows (`server/claude-install.ts`, `claude-version.ts`, `claude-login.ts`,
  `codex-login.ts`, their routes, UI and tests), and `@openai/codex` +
  `@agentclientprotocol/codex-acp` from `pi.version`. A stored
  `defaultAgentId` of `claude`/`codex` falls back to `pi`.
- `setup.sh`: no `codex` check. `main/launch.go`: no `TRUACP_CLAUDE_PREFIX`.
- `legal/deps.manual.txt`: remove `@openai/codex`.
- **Unchanged:** the host-side MCP connection (`trumcp` registering Trustant in
  Claude Code, Claude Desktop and Codex on the user's machine) and the
  `CLAUDE.md`/`.claude` links in a workbench — neither installs anything in the
  image or the VM.

### 2. Install Hermes

- One pinned Hermes commit in `image/hermes.version` (inside the docker build
  context), read by both installers.
- `setup.sh` (VM): run the upstream installer non-interactively
  (`--non-interactive --skip-browser --skip-computer-use --no-gateway-service
  --commit <pin>`) as the guest user; check `hermes acp --check`.
- `image/Dockerfile`: the same install as `trustant`.

### 3. Run it as a service

The gateway must run as the user that owns the workbench (the mirrored guest
user in the VM, `trustant` in the image): `hermes acp` finds the gateway
through that user's `HERMES_HOME`, and the agent edits that user's files. So
"system user" is a **system-level service running as that user**, not a
separate `hermes` account.

- VM: `setup.sh` writes two systemd system units, `hermes-gateway` and
  `hermes-dashboard` (`User=<guest user>`, `Restart=always`), and enables them.
- Image: two `[program:…]` entries in `image/supervisord.ini`, `user=trustant`,
  `HERMES_HOME` under the workspace volume so sessions and config survive a
  redeploy.
- Dashboard bound to `127.0.0.1:9119`, never exposed directly.

### 4. Hermes as a TruACP agent

- `acp`: add agent `hermes` (`command: hermes`, `args: ["acp"]`).
- `main/hermes.go`: whenever Pi's config is written — Save & Configure, the
  splash's provider setup, and every server start — the same provider and
  model go to Hermes through `hermes config set` (`model.provider custom`,
  `base_url`, `key_env`, `default`); the key goes in `$HERMES_HOME/.env`, never
  on a command line. A failure only warns.

### 5. Hermes admin in Configure

- `main/hermes.go`: `/hermes/` on the `trustant.<domain>` host reverse-proxies
  to `127.0.0.1:9119` behind the Trustant session, sets
  `X-Forwarded-Prefix: /hermes`, rewrites `Host` and `Origin`, drops the other
  forwarding headers and the Trustant cookie, and adds the dashboard session
  token (`$HERMES_HOME/dashboard.token`). Same origin as Configure, so no new
  hostname or ingress. The dashboard cannot send Trustant's CSRF header, so
  writes under `/hermes/` are held to the same-origin check (`auth.go`).
- `main/web/configure.html`: a "Hermes" card with a **Hermes admin** button
  that opens the dashboard in a **new window** (not an iframe); the card is
  hidden when Hermes is not installed and the button disabled when the
  dashboard is not running (`/api/hermes/status`).

### 6. Legal

- Add Hermes (MIT, `Copyright (c) 2025 Nous Research`) to
  `legal/deps.manual.txt`, rerun `legal/deps.sh` to regenerate `DEPS`,
  `LICENSE`, `NOTICE`.

### 7. Docs and tests

- Specs: this file, `spec/setup.md`, `spec/2a-config.md`, `spec/build.md`,
  `AGENTS.md`.
- Go tests: `setup_test.go` (Hermes installed and pinned, no Codex), proxy and
  config-writer tests. `acp` tests updated for the agent list.

## Done, and not verified

Implemented as planned, with these differences:

- The pin is `image/hermes.version`, not `main/hermes.version`.
- The image keeps Hermes' code in `~/.hermes` and its data in
  `~/workspace/.trustant/hermes` (`HERMES_HOME`, with `HERMES_RUNTIME_DIR`
  pointing back at the image), as Hermes' own image does.
- `setup_test.go` forbade any `systemctl restart` in `setup.sh`; it now allows
  exactly the two Hermes units.
- In `acp`, the forced no-prompt write mode went away with Codex and Claude
  Code: Hermes asks for each approval. The legacy Obsidian plugin under
  `acp/src/` still mentions both agents; it is not part of the image or the VM.

Checked in the dev VM (arm64): the installer with these flags installs the
pinned commit (v1.0.7, 2.6 GB under `~/.hermes`, of which 0.8 GB is a cache the
image deletes), `hermes acp --check` passes, and the `dashboard`, `gateway run`
and `config set` options used here exist. Unit tests cover the proxy, the auth
rule, the config writer and the script contents.

**Not yet run:** the two services, `hermes acp` under TruACP, `hermes config
set` with our keys, the image build, and the dashboard behind the `/hermes/`
proxy (prefix rewriting, token, WebSocket). The dashboard is deprecated
upstream; the pinned commit keeps it.
