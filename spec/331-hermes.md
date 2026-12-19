# Replace Codex and Claude Code with Hermes

Remove Codex and Claude Code from the docker image and the dev VM. Add
[Hermes Agent](https://github.com/NousResearch/hermes-agent) (MIT, Nous
Research) as a TruACP agent next to Pi, **installed on demand**, running as a
service once installed, with its admin page reachable from Configure.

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

### 2. Install Hermes on demand

Hermes is ~2 GB (its own Python, Node, FFmpeg, …; it does not use the image's),
so it is **not** in the image and **not** installed by `setup.sh`.

- One pinned commit in `main/hermes.version`, embedded in the server.
- `main/hermes_install.go` runs the install as a background job, everything
  under `HERMES_HOME` (`~/.hermes` in the VM; `~/workspace/.trustant/hermes`,
  on the workspace volume, in the image — installed once per workspace).
- Steps: download the installer (from the pinned commit); the upstream stages
  one at a time (`install.sh --stage <name> --json --non-interactive
  --skip-browser --skip-computer-use --no-gateway-service --commit <pin>`:
  `prerequisites`, `repository`, `venv`, `python-deps`, `config`, `products`,
  `complete`); `hermes acp --check`; set the model; start the services.
- API (behind the session): `GET /api/hermes/status` (installed, gateway,
  dashboard, the job's steps with their state, overall percent, log tail),
  `POST /api/hermes/install[?from=<step>]` (install, repeat, or retry from the
  failed step), `POST /api/hermes/restart` (restart the services).

### 3. Services: started once installed, then persistent

The services run as the user that owns the workbench (guest user in the VM,
`trustant` in the image): `hermes acp` finds the gateway through that user's
`HERMES_HOME`, and the agent edits that user's files.

- VM: the last install step writes and enables two systemd system units,
  `hermes-gateway` and `hermes-dashboard` (`User=<server user>`,
  `Restart=always`), with `sudo -n`.
- Image: two `[program:…]` entries in `image/supervisord.ini`, `user=trustant`,
  `autostart=false`; the install step starts them with `supervisorctl`.
- At every server start, when Hermes is installed, the server restores the
  `~/.local/bin/hermes` launcher (not on the volume in the image) and starts
  the services if they are not running.
- Dashboard bound to `127.0.0.1:9119`, never exposed directly.

### 4. Hermes as a TruACP agent

- `acp`: agent `hermes` (`command: hermes`, `args: ["acp"]`), always listed;
  `/api/agents` marks it `available: false` until its launcher exists.
- Selecting an unavailable agent posts `trustant-agent-install` to the host
  page (`acp/web/install-bridge.ts`). `app.html` opens the install modal
  (`web/js/hermes.js`) and answers `trustant-agent-installed` when Hermes is
  ready, and the chat connects.
- `main/hermes.go`: whenever Pi's config is written — Save & Configure, the
  splash's provider setup, and every server start — the same provider and
  model go to Hermes through `hermes config set` (`model.provider custom`,
  `base_url`, `key_env`, `default`); the key goes in `$HERMES_HOME/.env`, never
  on a command line. A failure only warns.

### 5. Install UI and Hermes admin

- `web/js/hermes.js`: one modal with the steps, a progress bar per step and an
  overall one, the log, and the actions **Install Hermes**, **Retry this
  step**, **Repeat install** and **Restart services**.
- `main/hermes.go`: `/hermes/` on the `trustant.<domain>` host reverse-proxies
  to `127.0.0.1:9119` behind the Trustant session, sets
  `X-Forwarded-Prefix: /hermes`, rewrites `Host` and `Origin`, drops the other
  forwarding headers and the Trustant cookie, and adds the dashboard session
  token (`$HERMES_HOME/dashboard.token`). The dashboard cannot send Trustant's
  CSRF header, so writes under `/hermes/` are held to the same-origin check
  (`auth.go`).
- `main/web/configure.html`: a "Hermes" card, shown **only when Hermes is
  installed**, with **Hermes admin** (opens `/hermes/` in a new window, not an
  iframe) and **Install and services…** (the modal).

### 5b. Clean start order and `mcpapp` (asked for in this issue)

- `./start.sh` ends with one closing block, in order: the server is up, the
  MCP server is checked with the current app's init completed, the agents are
  registered, then the URL to open, the MCP server, how to interrupt and
  restart. `run.sh` prints no banner under `start.sh` (`TRUSTANT_FROM_START=1`);
  `trumcp --up` prints it all, the URL included (`cmd/trumcp/up.go`).
- A fresh VM with truserverless `0.9.0+26l19m48` hung at "Waiting for
  OpenWhisk" with 404s: CoreDNS and Traefik kept the preloaded cluster's
  previous CA. `start.sh` now restarts such pods (`heal_stale_ca`, see
  [start.md](start.md)). Confirmed by hand in the VM: restarting the two pods
  brought `miniops.me` up.
- `mcpapp` is always recreated when no existing app is selected: a leftover
  OpenServerless user `mcpapp` without its app is deleted first
  (`main/mcpapps.go`).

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

- In `acp`, the forced no-prompt write mode went away with Codex and Claude
  Code: Hermes asks for each approval. The legacy Obsidian plugin under
  `acp/src/` still mentions both agents; it is not part of the image or the VM.
- Hermes stays in `DEPS`/`LICENSE`/`NOTICE` although it is no longer shipped.

Checked in the dev VM (arm64): the full upstream installer with these flags
installs the pinned commit (v1.0.7, 2.6 GB under `~/.hermes`), `hermes acp
--check` passes, and the `dashboard`, `gateway run` and `config set` options
used here exist. Unit tests cover the install job (with a stub installer), the
proxy, the auth rule, the config writer, the systemd unit and the modal logic.

**Not yet run for real:** the install one `--stage` at a time, the two
services under systemd and supervisord, `hermes acp` under TruACP, `hermes
config set` with our keys, and the dashboard behind the `/hermes/` proxy
(prefix rewriting, token, WebSocket). The dashboard is deprecated upstream; the
pinned commit keeps it.
