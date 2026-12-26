# Trustant

Trustant is a full-stack AI application builder. Think of Lovable.dev, but private and local: both the AI and the cloud run on your machine.

It is built on [Apache OpenServerless](https://openserverless.apache.org), which provides a private serverless cloud running locally, with functions, SQL and vector databases, S3-compatible object storage and a cache. Everything autoscales by design, and Trustant ships the skills and tools an agent needs to use them all.

You can use Trustant in two ways:

 **As an MCP server**, straight from Claude Desktop, Claude Code or Codex: build apps on your machine and publish them wherever you want.

![Trustant as an MCP server](./mcp.jpg)

[Click here to watch a demo](https://www.youtube.com/watch?v=mZOd5bcVi7o).


**Through its own web interface**, a completely private AI development environment. Here it is running on a Mac, connected to an Inkling-Mini-2 model running on a DGX Spark:


![Trustant web interface](./screenshot.jpg)

[Click here to watch a demo](https://www.youtube.com/watch?v=ruSW9B_19eQ).


## Installation from sources

Convenience scripts that set up Trustant from sources and register its MCP server are available for:

- [Windows](https://trustant.ai?download=win)
- [macOS](https://trustant.ai?download=mac)
- [Linux](https://trustant.ai?download=lin)

After installing, remember to restart Claude Code, Claude Desktop or Codex so they pick up the MCP server.

In Claude Desktop use a Chat or Cowork session: its Code tab cannot show the Trustant views (an [upstream bug](https://github.com/anthropics/claude-code/issues/106708), the views say so).

To check that the MCP server is registered, ask the AI to `list trustant apps`, then `show trustant app` to see the default app you can modify.

More user-friendly one-click installers are available from [Trustant.ai](https://trustant.ai)

## Introduction


[![Watch a demo](main/web/splash.png)](https://trustant.ai/#video?v=demo)

[Click here to watch an introduction](https://trustant.ai/#video?v=demo).


# Run Trustant from sources

`main/.env` needs no attention: it is created for you on the first run.

## macOS

You need a Mac (Apple Silicon or Intel) with at least 16 GB of memory and 60 GB of free disk.

Install [Lima](https://lima-vm.io/) with `brew install lima`, then:

```bash
git clone https://github.com/trustant/trustant --recurse-submodules
cd trustant
./start.sh
```

`./start.sh` provisions the `trudev` VM, installs the toolchain inside it, registers the MCP server (see [MCP server](#mcp-server)) and starts the dev loop, which prints the URL to open. Press **^C** to stop it.

- `./start.sh -m` does everything except starting the dev loop, and registers the MCP server in Claude Code and Claude Desktop until `-M`
- `./start.sh -v` opens VS Code on the folder in the VM, without registering the MCP server
- `./start.sh -s` stops the VM
- `./start.sh -k` destroys the VM
- `./start.sh -M` removes the MCP server from Claude Code and Claude Desktop (`./start.sh -m` registers it again until `-M`, a plain start only while it runs)
- `./start.sh -c<mem>[:<cpu>]` saves the size of the VM (GiB of memory and CPUs, e.g. `-c16:8`; default `8:4`), used when the VM is created or started (a running VM: `-s` first)
- `./start.sh -h` lists all the options
- `./util/ssh.sh ./run.sh` restarts just the dev loop in a running VM

## Windows

You need a Windows machine (Intel or ARM) with at least 16 GB of memory and 60 GB of free disk, and WSL 2: `wsl --version` must answer. If it does not, run `wsl --update` from an Administrator terminal. The Ubuntu distribution itself is created for you.

Clone the repository (with `--recurse-submodules`) and run from PowerShell:

```powershell
.\start.ps1
```

It creates the `trudev` WSL distribution, runs the Linux provisioning inside it, registers the MCP server in the Windows agents (see [MCP server](#mcp-server)) and starts the dev loop, which prints the URL to open.

- `.\start.ps1 -m` does everything except starting the dev loop, and registers the MCP server until `-c`
- `.\start.ps1 -v` opens VS Code on the folder in the distribution, without registering the MCP server
- `.\start.ps1 -s` stops the distribution
- `.\start.ps1 -k` destroys the distribution
- `.\start.ps1 -c` removes the MCP server from Claude Code, Claude Desktop and Codex
- `.\start.ps1 -h` lists all the options

## Linux

You need Ubuntu 24.04 (Intel or ARM) with at least 16 GB of memory. `run.sh` checks `/etc/os-release` and refuses anything that is not Ubuntu or Debian 12+ (or a derivative). Use a user with passwordless sudo:

```bash
git clone https://github.com/trustant/trustant --recurse-submodules
cd trustant
./start.sh
```

There is no VM: `./start.sh` prepares this host, runs `./setup.sh` to install the toolchain, registers the MCP server (see [MCP server](#mcp-server)) and starts the dev loop with `./run.sh`, which prints the URL to open. Press **^C** to stop it.

- `./start.sh -m` prepares the host and registers the MCP server (until `-M`) without starting the dev loop
- `./start.sh -i` gets a server ready for `util/setup-gateway.sh`: installs the Trustant Serverless package, `trumcp` (not registered) and the missing tools (jq, Go, Docker, Node), waits for the cluster and ends without starting Trustant
- a running nginx is stopped and disabled, because it holds port 80
- `./start.sh -M` removes the MCP server from Claude Code and Claude Desktop
- `./start.sh -h` lists all the options
- `./run.sh` restarts just the dev loop

`-s` and `-k` are VM operations and are refused here.

## MCP server

Every start builds the `trumcp` MCP server for Claude Code, Claude Desktop and Codex, if they are installed. Once the dev server is up, start checks that the MCP server works on a ready app (the last one used, or `mcpapp`), registers it in those agents, and removes it again when you stop with **^C**. With `-m` it is registered at once and kept; with `-v` it is not registered. `trumcp` is compiled inside the VM (WSL on Windows), so your machine does not need Go. It is installed as `~/.local/bin/trumcp` (`%USERPROFILE%\.local\bin\trumcp.exe` on Windows) and talks to the dev server on port 8910.

Start prints which agents got it: **restart them** to see the `trustant` MCP server (your local Trustant; it replaces a cloud Trustant found in the same config files, with a warning; one added in your claude.ai account you must remove there), then ask to `list trustant apps`. `./start.sh -M` (`.\start.ps1 -c`) removes it from all of them, a cloud Trustant in those files included, and deletes `trumcp`; `-m` registers it again until then, a plain start only while it runs.

## Update sources

Enter the development environment with `./start.sh -v` (or `.\start.ps1 -v`), then:

```bash
git switch main
git pull origin main --recurse-submodules
./setup.sh
./run.sh
```

# Architecture

## What the server does

The Go server on `:8910` lets a user **create, edit, run and publish** web applications on OpenServerless, with TruACP and Pi wired into each app. It:

- **serves the local UI** (`main/web/`): splash, app list, per-app editor and config pages
- **reverse-proxies** the user's running app (Vite, `:5173`) and the TruACP/Pi assistant (`:4096`)
- **manages per-app state** as bare git repos (workspaces) and active checkouts (workbenches)
- **drives `ops` subprocesses** to log in, deploy and tear down each app on k3s
- **handles configuration, credits and license-gated publishing**
- **exposes the MCP entry point** for external agents

The production binary embeds `web/`, `_build.txt` and `openserverless-instructions.md`, so a release is a single self-contained executable.

## One Go package, file-per-feature

Everything lives in `package main` under [main/](main/). Each feature file maps to a spec under [spec/](spec/). **When a spec and a `.go` file disagree, the spec is the source of truth**: specs are written first, then the code follows.

| File | Spec | Responsibility |
|---|---|---|
| [main.go](main/main.go) | — | Embeds assets, registers `/api/*` routes, starts `:8910` behind `hostnameMiddleware` |
| [preflight.go](main/preflight.go) | [0-preflight.md](spec/0-preflight.md) | Loads `.env`, frees ports 8910/5173/4096, checks the ssh key, migrates workspace config |
| [middleware.go](main/middleware.go) | [0-preflight.md](spec/0-preflight.md) | Host-based routing |
| [repo.go](main/repo.go) | [2-repo.md](spec/2-repo.md) | `/api/repo`, `/api/upload`, `/api/git*`: per-app bare repos |
| [configure.go](main/configure.go) | [2a-config.md](spec/2a-config.md) | Two-layer config, `/api/configuration`, `/api/configure`, `/api/testmodel`, `/api/appconfig/` |
| [launch.go](main/launch.go) | [4-launch.md](spec/4-launch.md) | `/api/launch/<name>`: clone → checkout, `ops ide` lifecycle, pgid teardown |
| [git.go](main/git.go) | [5-git.md](spec/5-git.md) | Git save / status / pull |
| [publish.go](main/publish.go) | [6-publish.md](spec/6-publish.md) | `/api/publish/{push,force-push,remote,provision}` |
| [license.go](main/license.go) | [14-license.md](spec/14-license.md) | Offline Ed25519 license and the publishing gates |
| [legal.go](main/legal.go) | [20-legal.md](spec/20-legal.md) | `/api/legal/{deps,notice,license}` |
| [skills.go](main/skills.go) | [7-skills.md](spec/7-skills.md) | `/api/skills/<name>`: clones skills into the app's `.agents/skills/` |
| [starters.go](main/starters.go) | [15-starters.md](spec/15-starters.md) | `/api/starters`: starter catalog |
| [lovable.go](main/lovable.go) | [21-lovable.md](spec/21-lovable.md) | Imports and converts a Lovable project repo |
| [bind.go](main/bind.go) | [19-import.md](spec/19-import.md) | `/api/imports/`: `.env.dist` imports from the shared pool |
| [shared.go](main/shared.go) | [18-shared.md](spec/18-shared.md) | `.env.shared`: service secrets published by apps |
| [credits.go](main/credits.go) | [credit_check.md](spec/credit_check.md) | `/api/credits`, `/api/topup`: proxy to ai-proxy |
| [status.go](main/status.go) | [status_check.md](spec/status_check.md) | `/api/status`: provider model catalog and operator message |
| [memory.go](main/memory.go) | — | `/api/memory/` |
| [files.go](main/files.go) | [11-files.md](spec/11-files.md) | `/api/files/`: read-only workbench file viewer |
| [terminal.go](main/terminal.go) | [12-terminal.md](spec/12-terminal.md) | `/api/terminal/<name>`: PTY shell over a WebSocket |
| [gitignore.go](main/gitignore.go) | [13-gitignore.md](spec/13-gitignore.md) | Managed workbench `.gitignore` and the `CLAUDE.md`→`AGENTS.md` / `.claude`→`.agents` links |
| [auth.go](main/auth.go) | [authentication.md](spec/authentication.md) | Optional local auth: login, sessions, CSRF, rate limiting |
| [github.go](main/github.go) | [github.md](spec/github.md) | `/api/github/*`: GitHub login, logout, repo listing |
| `mcp*.go` | [22-mcpserver.md](spec/22-mcpserver.md) | `/mcp` entry point, init, current app, deploy on write, `app_show`, publish view, MCP proxy |

## Host-based routing

A single listener on `:8910` serves several surfaces, chosen by the first label of the hostname ([middleware.go](main/middleware.go)):

- `trustant.<domain>` → static `web/` + the `/api/*` handlers
- `truacp.<domain>` → `localhost:4096` (TruACP)
- `vite.<domain>` → `localhost:5173` (the user's app under Vite)
- any other prefix → `400` with the corrected URL

Bare `localhost` or IP requests are `307`-redirected to `trustant.<ip>.nip.io:<port>`. **Test against an FQDN**: plain `localhost:8910` only gets the redirect.

## Workspace vs. workbench

- **Workspace**: `$WORKSPACE_DIR/workspace/<name>/` is the app's **bare git repo**, the durable state that gets published.
- **Workbench**: `$WORKBENCH_DIR/<name>/` is the **active checkout** of the app being edited, holding `.env` / `.env.production`, `node_modules` and `.agents/skills/`.

Launching clones workspace → workbench when missing and regenerates the env files every time. A `pgid` file in the workbench records the running `ops` process group for clean teardown.

## Configuration layering

Configuration merges two `trustant.json` files ([spec/2a-config.md](spec/2a-config.md)):

1. **Base**: `main/trustant.json`, defaults shipped with the binary
2. **Workspace**: `$WORKSPACE_DIR/trustant.json`, user overrides plus `apps` and `provider`

Maps merge key by key. Per-app environment variables live under `apps.<name>.development` and `apps.<name>.production`.

## Frontend

Plain HTML + Tailwind ([tailwind.js](main/web/tailwind.js)): **no build step, no React**. Pages talk to the backend only through `/api/*`.

| Page | Spec | Purpose |
|---|---|---|
| [index.html](main/web/index.html) | [1-index.md](spec/1-index.md) | Splash + provider choice |
| [applist.html](main/web/applist.html) | [1-applist.md](spec/1-applist.md) | App list |
| [app.html](main/web/app.html) | [3-app.md](spec/3-app.md) | Per-app workbench / editor |
| [appconfig.html](main/web/appconfig.html) | — | Per-app env editor |
| [configure.html](main/web/configure.html) | [2a-config.md](spec/2a-config.md) | Provider / model config |

## Publishing authorization

Publishing is authorized on the server only, by an offline Ed25519-signed **license** (`lic_<payload>.<sig>`) verified against the embedded `master_key_pub`. Two gates in [license.go](main/license.go) answer **HTTP 402**:

1. `requireValidLicense`, called by `/api/publish/remote` and `/api/publish/provision`: signature and expiry. Error: `License required: <reason>`.
2. `requireLicensedHost`, called by `remote` only, before `ops ide login`: `OPS_APIHOST` must be in the license `hosts`. Error: `Host not licensed: <apihost> is not covered by your license`.

Git push is not license-gated, and neither is `/api/git/deploy`. Local apihosts (`miniops.me`, `localhost`, `127.0.0.1`, `::1`) skip only the host gate. The frontend keys off the `License required` and `Host not licensed` prefixes: **keep them intact**.

Licenses are issued by `trulicense` in the **trustant-installer** repo; this repo only verifies them. See [spec/14-license.md](spec/14-license.md).

# Development

## Environment (`main/.env`)

`main/.env` is **mandatory**: preflight aborts without it. `setup.sh` creates it in the VM; otherwise copy [.env.dist](main/.env.dist).

| Variable | Description |
|---|---|
| `WORKSPACE_DIR` | Must exist. Per-app bare repos live under `$WORKSPACE_DIR/workspace/<name>` |
| `WORKBENCH_DIR` | Checkout area for the launched app |
| `OPENAI_BASE_URL`, `OPENAI_API_KEY` | Provider credentials (overwritten when the user picks a provider) |
| `OLLAMA_ENDPOINT` | Local Ollama endpoint |
| `AIP_REGISTER_URL` | ai-proxy registration UI (splash sign-up, `<this>/top-up`). Dev `http://localhost:8080/_register`, prod `https://api.nuvolaris.io/_register` |
| `AIP_BASE_URL` | ai-proxy JSON API for `/api/credits` and `/api/topup`. Dev `http://localhost:8080/api/v2/`, prod `https://api.nuvolaris.io/api/v2/` |
| `GIT_USER`, `GIT_EMAIL` | Author of commits made on behalf of the user |

## Common commands

```bash
./install             # installer: checks requirements, clones into <target>/trustant, preloads downloads (spec/install.md)
./start.sh            # macOS: provision the VM and run setup.sh + run.sh in it (-m, -M, -v, -s, -k, -c<mem>[:<cpu>], -h); Linux: prepare the host; both register the MCP server
.\start.ps1           # Windows: create the WSL2 distro and run start.sh in it (-v, -n, -s, -k, -c, -h)
./setup.sh            # inside the VM: install/verify the toolchain
./run.sh              # dev loop, inside the VM or on the Linux host; air rebuilds on every .go change
./start.sh -M         # unregister the MCP server that start.sh registered, delete trumcp (Windows: .\start.ps1 -c)
./start.sh -c16:8     # VM size for the next VM created: 16 GiB, 8 CPUs (default 8:4)
./util/ssh.sh         # SSH into the VM (no args: help)
./util/build.sh       # no args: help; --build [--no-deploy], --buildx, --tag
./util/hotfix.sh      # layers a rebuilt binary on the deployed image (minutes, not ~20)
./util/publish.sh     # push the latest tag and watch CI
./legal/deps.sh       # regenerate DEPS, LICENSE, NOTICE after a dependency change
cd main && go test ./...                                   # unit tests
cd main && go test -run TestGenerateProjectAssetsForTruACP # one test
```

`go test` embeds `main/LICENSE` and `main/NOTICE`, which `build.sh`, `hotfix.sh` and `run.sh` copy from the root: in a fresh clone run `cp LICENSE NOTICE main/` first.

## Versioning and build

`_build.txt` is generated by [util/build.sh](util/build.sh) from `version.txt`; `parseVersion` reads it at startup.

`build.sh --build` writes the new image tag into `main/oplugins-truinst/opsroot.json`; deployment is always `ops truinst trustant redeploy`, which reads that file. Pushing `oplugins-truinst` is what ships a version, and requires explicit authorization.

[util/hotfix.sh](util/hotfix.sh) is the exception: it never writes `opsroot.json` and patches the StatefulSet directly. The patch is **not durable**: the next redeploy reverts it. See [spec/build.md](spec/build.md).

## Submodules

Five submodules under `main/`, declared in [.gitmodules](.gitmodules):

| Path | Upstream | Purpose |
|---|---|---|
| `main/acp` | `trustant/trustant-acp` | TruACP/Pi runtime sources and the `pi.version` pins |
| `main/mcp` | `trustant/openserverless-mcp` | `openserverless-mcp` command (fork of Apache's) |
| `main/oplugins` | `trustable-ai/openserverless-task` | OpenServerless task plugins |
| `main/oplugins-truinst` | `trustant/oplugins-truinst` | Trustant deployment plugin (`opsroot.json`) |
| `main/skills` | `trustable-ai/skills` | Agent skills installed into apps |

`start.sh` initializes `mcp` and `acp` on its own. To initialize all of them:

```bash
git submodule update --init --recursive
```

## Testing

- **Unit tests**: `cd main && go test ./...`, and `cd cmd/trumcp && go test ./...` for `trumcp`.
- **End-to-end scenarios**: [tests/](tests/) holds runnable cluster tests (action workflows, compaction recovery, generated auth, and the Private AI, Ollama Cloud and Regolo providers). They are separate from `go test` because they launch apps and may call a model. See [tests/issue98-e2e.md](tests/issue98-e2e.md) and [spec/8-e2e.md](spec/8-e2e.md).

## Conventions

- **New API**: register the route in [main.go](main/main.go), add the handler in the matching feature file, update the spec under [spec/](spec/).
- **`main/openserverless-instructions.md` is not repo guidance**: it is embedded in the binary and shown to the AI inside *user-created* apps. Guidance for this repo is in [AGENTS.md](AGENTS.md).
- **Process groups**: long-running subprocesses get their own process group; the `pgid` file in `$WORKBENCH_DIR` is how teardown finds them.

## License

See [LICENSE](LICENSE).
