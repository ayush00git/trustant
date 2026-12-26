# 22 — MCP server (the current app)

An external agent (Claude Code, Claude Desktop, Codex) builds **one OpenServerless app at a time, the current app**, through an MCP server in Trustant. The user chooses it, or creates it from a starter or a template, in an MCP App view (§3a), and publishes it from another view (§7a). The agent is the coding assistant, so Trustant starts **no TruACP, no Pi and no Vite dev server** for it. It writes files. Every function it writes is deployed on its own. The frontend is bundled into one HTML page and shown inside the agent as an **MCP App**, with `fetch` turned into tool calls.

Issues #266, #268 and #283. Code: `main/mcpapps.go` (current app, app list view), `main/mcppush.go` (delete and Git Push from that view), `main/mcppublish.go` (publish view), `main/mcpview-*.html` + `mcpview-bridge.js`, `main/mcpserver.go` (endpoint, token, file and lifecycle tools, resources), `main/mcpinit.go`, `main/mcpdeploy.go`, `main/mcpapp.go` (+ `mcpapp-shim.js`, `mcpapp-vite.config.mjs`), `main/mcpproxy*.go`, `cmd/trumcp/`, `util/trumcp-build.sh`, `start.sh` (`ensure_mcp`), `start.ps1` (`Register-Mcp`), `util/mcptest.sh`. Issue #277 replaced `mcp.sh` with the start-time registration.

## 1. Transport and token

- **`/mcp`** on `trustant.<domain>`: MCP over Streamable HTTP with stateful sessions, built with `github.com/modelcontextprotocol/go-sdk` (pure Go, `CGO_ENABLED=0`). The SDK's localhost DNS-rebinding check is off, because the bearer token already prevents rebinding.
- **Bearer token**, compared in constant time. Missing or wrong → 401 with `WWW-Authenticate: Bearer realm="trustant"`.
- **The client owns the token.** The server stores it in `$WORKSPACE_DIR/token.mcp` (one line, mode 0600, written atomically, re-read when its mtime changes). If the file is missing, the server generates a random token, so `/mcp` is never left open. There is no `.env` variable for it.
  - `GET /api/v1/token` → `{set, url, fingerprint}`. The fingerprint is the first 8 hex characters of sha256(token); the token itself is never returned.
  - `PUT /api/v1/token {token}`: the token must match `^[A-Za-z0-9_-]{32,256}$`. The PUT stores it and closes every MCP session.
    - With local login off it is open, like the other UI APIs.
    - With local login on it needs a UI session plus CSRF, or `Bearer <current token>`.
- `/mcp`, `/api/v1/token` and `/api/v1/init` are public in the session middleware (`publicAuthPath`): each one carries its own auth.
- **Configure page**: an "MCP Server" card shows the URL, the token fingerprint and the `trumcp -c -d` / `trumcp -C -D` / `trumcp -l` commands (Claude Code and Claude Desktop only: Codex is not offered there, issue #347).

## 2. `trumcp`: the stdio bridge (`cmd/trumcp/`, its own Go module)

The agents launch it over stdio on the host. It is pure Go (darwin, linux, windows), and its only direct dependency is `go-sdk`, at the version pinned in `main/go.mod` (a test checks this).

`trumcp [--port N] [-c] [-d] [-x] [-C] [-D] [-X] [--local] [-l] [--all] [--clean] [--up] [--proxy]`

- `-c` / `-d` / `-x` (`--claude-code`, `--claude-desktop`, `--codex`) register in Claude Code, Claude Desktop, Codex; `-C` / `-D` / `-X` deregister from them; `-l` (`--list`) prints, per agent, `trumcp -> <command>`, `not registered` or `no config`, with the config path. `--all` = `-c -d -x`; `--clean` = `-C -D -X` (with lower-case flags, only those). Registering and deregistering the same agent at once is refused; `--up` takes only `-c -d -x` (issue #320).

- **Port and logging.** `--port` defaults to 80 (production); development uses 8910. stdout carries the protocol only; logs go to stderr. Started from a terminal, it prints its usage.
- **Finding Trustant.**
  - Support directory: `~/Library/Application Support/Trustant` (macOS), `${XDG_CONFIG_HOME:-~/.config}/trustant` (Linux/WSL), `%APPDATA%\Trustant` (Windows).
  - `current.ip` is re-read on every connection. On Windows a missing file means `localhost` (the name, not `127.0.0.1`: the dev server inside WSL listens on the IPv6 wildcard, so `wslrelay.exe` exposes it on Windows at `[::1]:8910` only, and dialing the name tries both `::1` and `127.0.0.1`).
  - `trumcp` dials `<ip>:<port>` with `Host: trustant.miniops.me`.
  - Each failure gives its own error, saying what to do: no IP file, VM unreachable, nothing listening on the port (suggests the other port), not the Trustant MCP API, token refused.
- **Token.**
  - `token.mcp` lives in the support directory: 32 random bytes in hex, mode 0600, created with an exclusive link so agents starting together agree on one. A malformed file is an error and is never replaced.
  - `trumcp` PUTs the token only when the server's fingerprint differs.
  - On a 401 it re-syncs and retries once.
  - The token never appears in agent configs, argv or logs.
- **Bridge.**
  - `initialize` is always answered: one connection attempt (5 s), then offline, retrying every 10 s.
  - Tools, resources, resource templates and prompts are mirrored and refreshed on `list_changed`. Calls, results, errors, cancellation and progress pass through.
  - Tool `_meta` and resource MIME types pass through unchanged; MCP Apps need both.
  - `resources/subscribe` is advertised. Subscriptions are repeated on every new upstream session, and `notifications/resources/updated` is relayed.
  - The last tool list is cached in `mcp-tools-client.json` and served while offline.
  - A request is retried only when the server says the session is missing.
- **Init.** It sends `POST /api/v1/init` once per process, on the first successful connection (§3). It never delays `initialize`.
- **`trustant_status`**: a local tool reporting availability, the error if any, the VM address, the URL and the init state; when the VM is not active, also `action`, how to start it.
- **VM not active** (issue #371). `trumcp` stays up and retries. A missing or bad `current.ip`, an unreachable VM and a closed port end with the advice to warn the user and run `./start.sh` (`.\start.ps1` on Windows) in the Trustant folder, in tool errors, in `trustant_status` and, for a session that starts offline, through the instructions. When the VM goes away (two failed retries in a row) or comes back, one log notification (`warning` / `info`) is sent to a client that set a log level; many agents do not, so the tool error is the warning that always arrives.
- **Registration** works without a running VM. It stores the absolute path of the binary, plus `--port` when it is not 80, under the server name **`trustant`** (issue #369; the binary stays `trumcp`); the instructions begin with a note that this is the user's **local** Trustant, and the server title is "Trustant Local". Its `serverInfo.icons` carries the Trustant logo (`web/trustant-logo-small.png`, copied to `cmd/trumcp/icon.png`) as a PNG data URI, shown by agents next to the server; `/mcp` sends the same icon.
  - **Same name, cloud or local** (issues #369, #371): the gateway registers the cloud Trustant as `Trustant`. Names are compared in any capitals and removed as written in the file (Codex: also quoted names, and the sub-tables). An entry is the **cloud version** when it has a `url`, or one of its `args` is an `http(s)://` URL (`npx mcp-remote <url>`); otherwise it is the local one.
    - **Registering** replaces it. For a cloud one it warns, also under `--up`: `⚠ <agent>: the cloud Trustant (<url>) was replaced by the local one; to use the cloud again, add it again`; a different local one gives `✓ <agent>: trustant replaced (was: <command>)`. The warning goes to stdout: PowerShell 5.1 turns a redirected stderr line of `start.ps1 -m` into a terminating error.
    - **Deregistering** removes both, naming the URL of a cloud one. With **`--local`** (only with `-C`, `-D`, `-X`, `--clean`) the cloud ones are kept: `✓ <agent>: Trustant is the cloud version (<url>), kept`.
    - **`-l`** shows a cloud one as `not registered: Trustant is the cloud version, <url>`, or `also there: …` next to a local one.
  - **Legacy entries** (`legacyNames`): the name was `trumcp` (#320), then `trustant-desktop` (#322). Registering and deregistering also remove every `trumcp` and `trustant-desktop` entry, whatever it runs (Claude Code: `claude mcp remove`; Claude Desktop: `mcpServers`; Codex: the managed block and any `[mcp_servers.trumcp…]` / `[mcp_servers.trustant-desktop…]` table).
  - **Cloud entry** (`cloudNames`, issue #341): `trustant-cloud` is always the cloud version, whatever it runs, and follows the same rules, because both servers expose the same tools and an agent with both cannot tell which Trustant to build on. A cloud Trustant added as a claude.ai connector is in the user's account, not in a config file: `trumcp` cannot list, replace or remove it, and says so when it registers in Claude Code or Claude Desktop.
  - **The config file must already exist** (issue #320): `~/.claude.json` (or `$CLAUDE_CONFIG_DIR/.claude.json`) for Claude Code, `claude_desktop_config.json` for Claude Desktop, `config.toml` for Codex. When it is missing the registration fails with `<agent>: <path> not found, not registered (start <agent> once first)` and creates nothing; deregistering a missing file is a no-op.
  - Claude Code: `claude mcp add --scope user trustant`, with `claude` from PATH or else `~/.local/bin/claude[.exe]` (the native installer's location, often not on PATH on Windows, issue #279); `-l` and the legacy check read `mcpServers` in `~/.claude.json` directly.
  - Claude Desktop: `mcpServers.trustant` in its config, with a `.bak` backup; invalid JSON is left untouched. The config is `claude_desktop_config.json` in `~/Library/Application Support/Claude` (macOS), `$XDG_CONFIG_HOME/Claude` (Linux) or, on Windows, `%APPDATA%\Claude` for the classic installer and `%LOCALAPPDATA%\Claude-Data\<package family name, lower case>` for the **Microsoft Store (MSIX) build**, whose package is `%LOCALAPPDATA%\Packages\Claude_<id>` (issue #292): the classic file wins when it exists, otherwise an installed Store package (or its `Claude-Data` folder) names the file, merged into (its preferences are kept); it is never created.
  - Each line it prints names the config file (or the `claude` binary) it changed (issue #279).
  - Codex: a marked block (`[mcp_servers.trustant]`) in `config.toml`, with a `.bak` backup.
  - `-C` / `-D` / `-X` (or `--clean` for all) remove the entry.
- **`--up`** (issue #281, `up.go`), run by `start.sh` / `start.ps1` in the background next to `run.sh`. With the agent flags it:
  1. waits up to 5 minutes for Trustant to answer and hold the token; silent for 90 seconds, then it says once what it is waiting for;
  2. prints `✓ Trustant is running on port <port>` and `Checking the MCP server...`, sends `POST /api/v1/init` and polls it until `ready` (10 minutes), printing each new state; so the current app is the last one used, or `mcpapp`, created and selected when missing (§3);
  3. connects to `/mcp`, waits up to 60 s for every proxied MCP server in `app_status` to be `ok`, and checks that the core tools (`app_status`, `app_save`, `files_list`, `files_read`, `files_write`) are listed; prints `✓ MCP server ready: app "<name>", <N> tools, MCP servers: …`;
  4. for each agent prints `<Agent> found - adding MCP server` and registers it (a failure is a warning);
  5. prints the closing block, the only one of a start (`run.sh` prints none under `start.sh`, issue #331): `Trustant is running. Open this URL in your browser:` and the `http://trustant.<current.ip>.nip.io:<port>/` URL, `MCP server for <agents> are available`, `Please ask your agent to list Trustant apps`, `Interrupt with ^C`, `Restart with ./start.sh` (`.\start.ps1` on Windows). When the check fails the block still comes, with the URL and `MCP server not registered`; when Trustant never answered it says `Trustant is NOT running` instead.
  - Once Trustant has answered, a connection error is not final (issue #290): the init poll is repeated every second until the errors have lasted 30 s, and step 3 is run again on a transport error (connect, `app_status`, tool list) within 30 s. A bad HTTP status, a failed init, MCP servers not `ok` and missing tools still fail at once.
  - A failed check prints `✗ MCP server check failed: <why>` and `MCP server not registered`, then the last two lines, and registers nothing. Exit code 0 only when at least one agent was registered; 130 when interrupted.
  - Lines end in `\r\n`: on macOS the terminal is in raw mode while `limactl shell` runs `run.sh`.
- **Installed by `start.sh` / `start.ps1`** (issues #277 and #281; there is no `mcp.sh`). Just before the final step (`run.sh`, or none with `-m`), on every start except `-v`:
  - **Detect** the agents on the host by their config file (issue #320; trumcp registers only where it exists): Claude Code (`claude` on PATH or `~/.local/bin/claude[.exe]`, issue #279, and `${CLAUDE_CONFIG_DIR:-~}/.claude.json`), Claude Desktop (`claude_desktop_config.json` in macOS `~/Library/Application Support/Claude`, Linux `$XDG_CONFIG_HOME/Claude`, Windows `%APPDATA%\Claude` or the Store build's `%LOCALAPPDATA%\Claude-Data\claude_*`), Codex (`${CODEX_HOME:-~/.codex}/config.toml`, `start.ps1` only: `start.sh` never registers Codex). None found: a warning, nothing registered.
  - **Build in the VM, never with a host Go.** `util/trumcp-build.sh GOOS GOARCH` runs inside the Lima VM (`GOOS=darwin`) or the WSL distro (`GOOS=windows`), loads the toolchain `setup.sh` installed, and writes `dist/trumcp-<goos>-<goarch>[.exe]` on the shared mount (`CGO_ENABLED=0`, `-buildvcs=false`: VCS stamping runs git on the mount and fails there). Native Linux has no VM and runs it directly. The host copies it to `~/.local/bin/trumcp` (Windows: `%USERPROFILE%\.local\bin\trumcp.exe`) over the running one: `cp .tmp && mv -f` on Unix; on Windows, where a running exe can be renamed but not overwritten, the current binary is renamed to `trumcp.exe.old` first and the `.old*` copies are swept on the next start (issue #296, [start.md](start.md)).
  - **Default start (run.sh follows): register after the server is up, remove at shutdown.** Nothing is registered yet. `trumcp --up <flags> --port 8910` is started in the background on the host (`mcp_up`; `Start-Process` in `start.ps1`) and `run.sh` in the foreground with `TRUSTANT_FROM_START=1`, so `run.sh` prints the URL and `--up` the rest. When `run.sh` ends, Ctrl-C included (`mcp_down`, also on the `INT`/`TERM` trap; `finally` in `start.ps1`), a `--up` still running is killed, `trumcp -C|-D|-X` (the upper-case of the flags given to `--up`) `--local` deregisters, keeping a cloud Trustant that was not replaced, and `MCP server removed from <agents>` is printed when `--up` had registered (exit 0). A killed terminal leaves the registration; the next start registers again.
  - **`-v` (VS Code): no MCP step.** Nothing is built or registered (`SKIP_MCP` in `start.sh`; `Register-Mcp` returns at once in `start.ps1`); start warns `no MCP server has been registered (-v): add it with ./start.sh -m` (`.\start.ps1 -m`).
  - **`-m` (no run.sh): register at once and keep.** `trumcp -c|-d|-x --port 8910` for each detected agent, with no reachability check, then a report (issue #279): a `=== MCP server "trustant" ===` block with the binary and port, one line per agent (registered, naming the config file or `claude` binary; failed; or `no config found, skipped`), `registered in: <agents>`, `restart <agents> to see it`, and `to remove it: ./start.sh -M` (`.\start.ps1 -c`: `to remove it from every agent`).
  - **Remove**: `./start.sh -M` runs `trumcp -C -D` (Claude Code and Claude Desktop) and deletes the binary; `.\start.ps1 -c` runs `trumcp --clean` (all agents) and deletes it. `./start.sh -c<mem>[:<cpu>]` is the VM size (spec/start.md).
  - Every failure is a warning; start goes on.
  - On Windows `start.ps1` runs `start.sh -m` with `TRUSTANT_SKIP_MCP=1` (the WSL agents are not the user's) and registers the Windows agents itself. trumcp there reaches the dev server on `localhost:8910` through WSL localhost forwarding (its default when `current.ip` is absent; the relay listens on `[::1]` only, so it must be the name).
- **`--proxy` (issue #361): the host's reverse proxy** (`proxy.go`). `trumcp --proxy --port N` runs in the foreground until interrupted and takes no other flag. It listens on `127.0.0.1:N` and forwards every request to the VM (`current.ip:N`, the dialer of the bridge) with `Host` rewritten to `<label>.miniops.me[:N]`, `<label>` being the first label of the name the browser used: `http://<label>.127.0.0.1.nip.io:N` reaches `trustant`, `truacp`, `vite` and, through the development proxy of `middleware.go`, any app. A name without a label (`localhost`, an IP) is not forwarded: it is redirected (307) to `http://trustant.127.0.0.1.nip.io:N` with the same path and query, as the server does for itself, because without a label the pages cannot name their sibling hosts (`truacp`, `vite`). `X-Forwarded-Host` carries the browser's name, with `X-Forwarded-Proto` and `X-Forwarded-For`; WebSocket upgrades pass through; replies are streamed, with no limit on size or duration. A `Location` that points at `<label>.miniops.me` is rewritten to the browser's domain. With the VM unreachable it answers `502` with the text the MCP tools give. A busy port is an error on stderr and exit 1. `start.sh` runs it on macOS next to `run.sh` ([start.md](start.md)); it replaces the nginx proxies once installed in the VM. `--up` prints `http://trustant.127.0.0.1.nip.io:N/` when something listens on `127.0.0.1:N` (this proxy, or WSL's localhost forwarding), else the URL on `current.ip`.
- **`util/mcptest.sh`** (host, `--port 8910`):
  - With no arguments it runs the pinned MCP Inspector on `go run .`.
  - `-k` stops a running test.
  - The pid is kept in `tmp/mcptest.pid`, and Ctrl-C stops the whole process tree.

## 3. Startup: `/api/v1/init` (`mcpinit.go`)

The MCP server works on the **current app** (§3a). It is independent of the one open in the UI (`WORKBENCH_DIR/current`), and the UI never stops it. Below, "the app" is the current app.

`POST /api/v1/init` answers 202 and runs the steps below in the background for the current app; a concurrent call joins the run in progress. The server also starts this init by itself when it starts, after recreating the missing OpenWhisk accounts of the workbench apps (issue #363, [363-startup-apps.md](363-startup-apps.md)), so there is a current app before any client connects. `GET` returns `{state, app, message, error}`, where `state` is `idle`, `creating`, `initializing`, `ready` or `failed`. Tools wait up to 10 minutes for `ready`, then return the error. Every step is idempotent:

1. **Current app.** There is always one, so the app's MCP servers always run (§3a): the stored `mcp.current_app` if `$WORKSPACE_DIR/workspace/<app>` exists; otherwise `mcpapp`, selected as the current app if it exists; otherwise `mcpapp` is created from `trustable-ai/trureact` (templates `trustable-ai/trureact-templates`) through `POST /api/repo` in process, as the Add App dialog does (state `creating`), and selected. A failed creation fails init and is retried by the next tool call. A current app deleted in the UI so falls back to `mcpapp`. When `mcpapp` has to be created and an OpenServerless user `mcpapp` is still there (a wiped workspace, a rebuilt VM on the same cluster), that user is deleted first (`ops admin deleteuser mcpapp`): `/api/repo` would otherwise refuse the name as in use (issue #331).
2. **Check out.** If `$WORKBENCH_DIR/<app>` is missing, clone it. Then apply the managed `.gitignore`, the `AGENTS.md`/`CLAUDE.md` links and the skills, as a launch does.
3. **Environment.** Regenerate `.env`/`.env.production` and resolve imports and `.env.shared`. An unresolved required variable makes init fail, naming the variable.
4. **Account.** Make sure the app's OpenWhisk user exists, then run `ops ide login` in the workbench. Remember the app's `AUTH` (from `~/.wskprops`): every `ops` call of the app gets it as `AUTH_CHECK` in its environment, so `ops ide deploy` refuses to deploy as another user. It is not written to `.env`, which init and launch regenerate.
5. **Tools.** Generate `.mcp.json`, `AGENTS.md`, the contract and the agent links (as a launch does), then run `npm install` when `node_modules/.package-lock.json` is missing or older than `package.json` or `package-lock.json`. The app's MCP servers start once init is `ready` (§6.5). The CLI wrappers a launch writes for Pi (`rclone`, `psql`, `redis-cli`) are not written: they are global and serve the in-VM agent only.
6. **Deploy.** If `packages/` holds actions, run `ops ide deploy --packages` once.

Init does **not**:
- check the Pi model;
- write the notebook or Pi configuration;
- start TruACP, `ops ide devel` or Vite;
- touch ports 4096 or 5173;
- write a pgid file or `current`.

The launch steps it needs are factored out of `handleLaunchGet` into functions the full launch shares: `prepareWorkbench`, `ensureAppAccount`, `opsIDELogin`, `generateLaunchProjectFiles` (`launch.go`). `/api/repo` (create, from `app_create` or step 1) runs before the lifecycle lock, since it may take it; every init step and every `ops` call holds it, because `ops` login state is global.

**Sharing `ops` with the UI.** Before an `ops` call of the app, if `~/.wskprops` holds another `AUTH` (the UI launched another app meanwhile), the app logs in again first; afterwards the login of the app open in the UI (`WORKBENCH_DIR/current`) is restored, as `refreshSharedPool` does. Init restores it too. A watcher deploy of the UI's app that runs in that window could still use the MCP app's login; that window is a few seconds.

**Tools wait for init.** Every tool except `app_status`, `app_version`, `app_bundle`, `app_fetch`, the app tools of §3a and the publish view's tools of §7a waits for `ready` (§3). Before the first init there may be no current app yet: they wait while init selects or creates `mcpapp`. An idle or failed init is started again by the next tool call, so fixing the cause (e.g. setting a variable in the UI) is enough. `app_version` and `app_bundle` never wait: the view polls them.

The UI lists the app like any other, and launching it there does the normal full launch.

## 3a. The current app and the apps view (`mcpapps.go`, `mcpview-apps.html`)

- **Persisted** in the workspace `trustant.json` as `mcp.current_app`, and read back at startup when that app still exists.
- **Default.** When `mcp.current_app` is unset or names a deleted app, the current app is `mcpapp`, created by init when missing (§3). So there is always a current app, logged in, with its MCP servers running.
- **Switching** (`app_select`, or creating one): persist the name, reset init (a generation counter makes a run still going for the previous app no longer count), forget the deploy login, let the proxies follow (§6.5: the previous app's `<server>__<tool>` disappear, `list_changed`), start init for the new app, and tell the app view (`notifications/resources/updated`).

| Tool / resource | Visible to | Does |
|---|---|---|
| `apps_list` | model, app | `_meta.ui.resourceUri = ui://trustant/apps.html`. `{apps: [{name, repo, current, production_url, invalid?}], current, note?}` from `GET /api/repo`; `invalid` marks a name `namePattern` rejects (an older version created `myapp`): the view disables its Use button and `app_select` refuses it with that reason |
| `app_select {name}` | model, app | makes an existing app current; `{current, init}` (does not wait for init) |
| `app_create {name, starter?, template?, repo?}` | model, app | validates the name (`^[a-zA-Z][a-zA-Z0-9]{5,19}$`, not taken), resolves `starter` (name or repo) to `{name, repo, templates}` or `template` (name, title or repo of a catalog application) to `{name, repo}` from the starter index, as the Add App dialog sends them; neither means `trustable-ai/trureact` with its templates; both is an error. `repo` (`org/repo`, exclusive with the other two) loads an application the user pushed to GitHub: `{name, repo}` with no templates, cloned as it is. `POST /api/repo` in process, then selects it. Returns `{created, repo, current, warning?, missing_env?, note?}` |
| `apps_catalog` | app | `{starters, templates: [{group, applications}], ui_url, warning?}` from `/api/starters`. `trustable-ai/trureact` is **always the first starter**, so the form preselects it: moved to the front, or added when the index does not list it or cannot be loaded. `trustable-ai/truchat` is **not offered for now** (`mcpHiddenStarters`), and `app_create` refuses it: it streams its answers, which the MCP app view cannot show yet. The Trustant UI still offers it |
| `ui://trustant/apps.html` | — | the view, with the bridge inlined and the same CSP `_meta` as the app view |

The view (plain HTML/JS; `mcpview-bridge.js` does the `ui/*` handshake in inline mode, tool calls, `ui/message`, `ui/open-link` and size reports):

- lists the apps with a **Use** button (the current one is marked), and a **New application** button;
- with **no apps** it opens the form directly;
- the form follows `applist.html` ([1-applist.md](1-applist.md) "Adding an application"): the **New application** / **From a template** switch (hidden when the index has no applications), the starter radio list, the group tabs and application cards, the name with the same rule and messages, prefilled from the chosen starter or template and made unique;
- "Lovable project repo" and "My Application Starter" are not offered: a link opens the Trustant UI for them;
- after a create or a switch it sends `ui/message` to the agent ("I chose / created <name> … Continue working on it."). `missing_env` is shown and passed on: init fails naming the variables until they are set in the UI.

**Hosts that cannot proxy view tool calls (issue #292).** The Claude Desktop **Code tab** mounts the views but refuses their `tools/call` before it reaches the server, with `-32603 IPC not available for MCP tool call` (anthropics/claude-code#106708: the server comes from Claude Code's config, which is how `trumcp -c` registers; the Chat and Cowork sessions, Codex and terminal Claude Code proxy the calls). The bridge recognizes that refusal (message matching `IPC not available`, or `-32601` on a `tools/call`), sets `TV.unsupported`, and rejects with an error carrying `unsupportedHost` and this text: *"Trustant's views do not work in the Claude Desktop Code tab: this host does not let a view call its MCP server. Open Trustant from a Chat or Cowork session of Claude Desktop, or use Claude Code in the terminal (the agent then works without these views)."* Further calls fail at once without asking the host. When the first call of a view (`apps_list`, `publish_state`) fails that way, `TV.notice()` hides everything else and shows the text alone with a **Details** link (`ui/open-link`) to the upstream issue. No `ui/message` is sent: that host likely refuses it too, and the view is what the user is looking at. The app view does the same with its banner (§6.4).

## 3b. Delete and Git Push from the apps view (`mcppush.go`, issue #283)

Every usable row of the apps view also has **Git Push** and **Delete**. All these tools are app-only: a delete is confirmed by the user in the view, and the GitHub token is typed there and never reaches the model.

| Tool | Visible to | Does |
|---|---|---|
| `app_delete {name, next?}` | app | deletes the app **locally** (`DELETE /api/repo` in process: OpenWhisk user, bare repo, checkout, configuration); its GitHub repository and the published app are not touched. Returns `{deleted, current}` |
| `push_state {name}` | app | `{name, repo, github: {available, authenticated, login}, job}`: `repo` is `apps.<name>.production.OPS_REPO` |
| `github_token_set {token}` | app | `POST /api/github/token` ([github.md](github.md)); `{authenticated, login}`, or the sanitized error |
| `app_push {name, repo, message?, create?}` | app | starts the `push` job (the publish job of §7a, polled with `publish_progress`): `POST /api/git/save {name, message}` when the app has a checkout (default message `Saved from MCP`; "nothing to save" is fine; a failure stops the job); with `create`, `POST /api/github/repos {repo}`, which creates the repository when it does not exist, **always private** ([github.md](github.md)); then `POST /api/publish/push {name, repo}`, which stores the repo; after a successful push the repository gets the topic `trustant` (a failure is a `warning:` line in the job output, the push stays done). An app never checked out is pushed as it is. No force push |

| `github_repos` | app | `{available, authenticated, login, topic, repositories: [{name, visibility, default_branch}], warning?}`: of the 200 most recently updated repositories the connected account can see, **only those with the topic `trustant`**, i.e. the applications pushed with Trustant. To list a repository pushed before the topic existed, push it again or add the topic on GitHub |
| `app_env_state {name}` | app | the variables the app declares in `.env.dist` and how each resolves (`GET /api/imports/<app>`, [19-import.md](19-import.md)): `{name, pending, variables: [{name, pattern, matches, source, suggested, pending, has_value}]}`. **No value is returned** |
| `app_env_set {name, choices?, values?}` | app | `POST /api/imports/<app> {choices, values}`, as the launch popup does; for the current app init is then reset and started again. Returns the new state |

**New application form.** Three modes: *New application* (starters, trureact first and preselected), *From a template* (when the catalog has any), and *My application*: load an application pushed to GitHub. That pane shows the GitHub account (or the token field of the Git Push panel, to log in), the account's Trustant applications to pick from (or a note on how a repository gets listed when there is none), and a free `org/repo` field for any other repository (a public one needs no login); Create calls `app_create {name, repo}`.

**Required variables form.** When the app misses variables it cannot initialize (init fails naming them, §3). The view calls `app_env_state` for the current app when it loads, after **Use** and after a create, and when some are pending it shows them in a form: a pull-down of the matching shared variables (the suggested one preselected) for an import that matches the pool, a password field otherwise. *Save and initialize* calls `app_env_set`, which runs init again; *Later* closes the form, which comes back at the next load. The values are typed in the view only.

**Delete: there is always an app.**

- `app_delete` refuses when no other usable app (valid name) would remain; the view disables the button with "At least one application is required".
- Deleting the **current** app needs `next`, another usable app: it is selected first (as `app_select`, so the old app's init, deploy login and MCP servers leave the checkout), then the delete runs. The view shows a required "use next" choice and keeps Delete disabled until one is picked.
- It is refused while a publish or push job runs.
- A delete from the web UI still falls back to `mcpapp` (§3).

**Git Push panel.** Repository (`org/repo`, prefilled, required), with an unticked "Create the repository on GitHub if it does not exist. It is always created private." checkbox; the GitHub account ("Connected to GitHub as <login>"), or, when not logged in, a password field for a personal access token with the scopes it needs and a link to create one; Push logs in first when a token was typed, then starts the job and shows its message, output and error. After a delete or a push the view sends `ui/message` to the agent.

## 4. File tools

All paths are relative to `$WORKBENCH_DIR/<current app>` (symlinks resolved) and stay inside it:
- no `..` and no absolute paths;
- symlinks must resolve inside the workbench;
- writes also resolve the deepest existing ancestor.

The app root cannot be deleted. Some files are read-only:
- `.git`, `.trustant` and `node_modules`;
- the files that launch regenerates: `.mcp.json`, `.env`, `.env.production`, `.openserverless-contract.md`, `CLAUDE.md`, `.claude`.

`AGENTS.md` and `.gitignore` can be written, keeping the managed block, but not deleted.

| Tool | Arguments | Result |
|---|---|---|
| `files_list` | `path?`, `recursive?` | entries with type and size; one level unless `recursive` (at most 2000; `node_modules`, `.git`, `dist`, `build` and similar skipped) |
| `files_read` | `path`, `offset?`, `limit?` | text by lines; binary files as base64 (1 MB limit); refuses the secret files |
| `files_write` | `path`, `content`, `base64?`, `deploy?` | written (5 MB max), plus the deploy report (§5) |
| `files_delete` | `path` | deleted, plus the undeploy report (§5) |
| `files_search` | `pattern`, `path?`, `regex?` | at most 200 matches as `path:line: text` |

**Secret files.** `.env` and `.env.production` hold the app's development and production passwords and service credentials. `files_list` shows them, `files_read` refuses them and `files_search` skips them, so a secret (the production password typed in the publish view) never reaches the model through a file tool. The variable names are in `.env.dist`; `app_status` gives the hosts.

## 5. Functions: one action, one deploy (`mcpdeploy.go`)

The layout is `packages/<pkg>/<name>.<ext>` for a single-file action and `packages/<pkg>/<name>/` for a multi-file action. A path's action is that file or directory.

- **Write.** `files_write` under `packages/<pkg>/` runs `ops ide deploy packages/<pkg>/<name>` in the workbench.
  - On success it appends `Deployed <pkg>/<name>` and the action's URL `$OPS_HOST/api/my/<pkg>/<name>`.
  - On failure it returns `isError` with the tail of the output.
  - `deploy: false` skips the deploy, to save repeated deploys while writing several files of one action.
- **Delete.** Deleting a whole action runs `ops action delete <pkg>/<name>`. Deleting one file of a multi-file action redeploys that action.
  - Never `ops ide undeploy <action>`: that task ends with `ops util clean`, which empties the user's whole static web bucket.
  - Deleting a package folder (`packages/<pkg>`, or `packages`) deletes every action recorded for it in `.trustant/deploys.json`.
- **During a publish.** While a provision or publish job runs (§7a), a deploy or undeploy is refused with an error, and so is `app_select` of another app: the publish logs `ops` into production without the lifecycle lock, and a login here would send the rest of its deploy to the development user. The file is still written.
- **Package `.env`.** A change to `packages/.env` or a package's `.env` redeploys every action of that package (or of all packages), one by one: `ops ide deploy <dir>` takes only an action, not a package.
- **Failure.** `ops ide deploy <action>` reports a missing action with `❌` and exit 0, so `❌` in the output also counts as a failure. The file stays written.
- **`action_deploy {action}`** deploys an action (`<pkg>/<name>` or its path), or a whole package (`<pkg>`), by hand.
- **`action_list`** lists the actions with the time of their last deploy and whether the source is newer. The `<name>.zip` that `ops ide deploy` builds next to a folder action is not an action: it is never listed or deployed (`ops ide deploy` of a zip left behind by a deleted folder would bring the action back), and undeploying an action whose folder is gone removes it.
- **`action_invoke {action, method?, body?}`** calls `$OPS_HOST/api/my/<pkg>/<name>` and returns the status and body.
- **Bookkeeping.** Deploys run one at a time, and each is recorded in `.trustant/deploys.json`.

## 6. Frontend as an MCP App (`mcpapp.go`, `mcpapp-shim.js`, `mcpapp-vite.config.mjs`)

This uses the MCP Apps extension (`@modelcontextprotocol/ext-apps`, protocol `2026-01-26`).

### 6.1 Tools and resource

| Tool / resource | Visible to | Does |
|---|---|---|
| `app_show` | model | `_meta.ui.resourceUri` and the legacy `_meta["ui/resourceUri"]` = `ui://trustant/workbench.html` (§6a), opened on the APP tab. Builds when stale; returns `{version, bytes, build_time, warnings?}` or the build error (`isError`), each with `view: "app"` |
| `view_page {id: "app"}` | app | the APP tab's page: the current bundle, or a placeholder page whose shim swaps in the bundle once built. The workbench resource carries `_meta.ui.csp.resourceDomains` = `["data:", "blob:"]`: hosts default `img-src`/`font-src` to `'none'` (MCP Inspector 2.x), which would block the inlined images |
| `app_version` | app | `{version, stale, error?}`; starts a background rebuild when stale |
| `app_bundle {offset?}` | app | the page as text, for live reload; with `offset`, one piece of it (see **Pages in pieces**, §6a) |
| `app_fetch` | app | one HTTP request on the app's behalf (§6.4) |

`_meta.ui.visibility: ["app"]` hides the app-only tools from the model.

### 6.2 Bundling into one file

1. Run `npm install` when `node_modules` is older than `package.json`/the lockfile (an MCP agent has no shell, so packages it adds are installed here — #307). Write `.trustant/vite.mcpapp.config.mjs` and run `node_modules/.bin/vite build --config <it> --mode development` in the workbench: one build at a time, 5-minute limit.
   - The config loads the app's own `vite.config.*` (`loadConfigFromFile`) and merges in: `base: "./"`, `outDir: .trustant/mcpapp/dist`, `assetsInlineLimit` 1 GiB, `cssCodeSplit: false`, `modulePreload: false`, `copyPublicDir: false`, and `inlineDynamicImports` with `manualChunks` removed.
   - The app's config and `package.json` are never changed, and no npm package is added.
2. Go drops the favicon, manifest and `og:image`/`twitter:image` tags (a view shows none of them, and inlined they made the starter's page 3.2 MB instead of 1.3), then inlines the files Vite emitted:
   - the script becomes `<script type="module">`, with `</script` escaped;
   - the stylesheet becomes `<style>`, with `</style` escaped;
   - `modulepreload` links are dropped;
   - any other file left in `dist` produces a warning.
3. Quoted `"/x"`, `"./x"` and `url(/x)` references to files in `public/` become `data:` URIs. The limits are 2 MiB per file and 10 MiB in total; anything beyond them produces a warning.
4. The **version** is the SHA-256 of the page (16 hex characters). The shim goes first in `<head>`, and the result is saved to `.trustant/mcpapp/app.html`. `.trustant/` is added to the managed `.gitignore` block.
5. A failed build keeps the last good bundle, and an unchanged tree is not rebuilt only to fail again.

### 6.3 Staleness and notifying the client

- **Staleness.** The bundle is stale when a source is newer than the newest one the build saw. The check skips `packages/`, `.git`, `.trustant`, `dist`, `.acp-data`, every `node_modules`, and the app root's own mtime. The root `node_modules` is checked shallowly: `.package-lock.json` and its top-level non-dot entries. So an `npm install` triggers a rebuild.
- **Notifying.** `resources/subscribe` on `ui://trustant/workbench.html` is supported, and `notifications/resources/updated` for it is sent once per new version (the APP tab's shim also polls `app_version` and swaps the page itself). While any session is subscribed, a watcher polls every 2 s and rebuilds once the sources have been quiet for 1 s.
- **Telling the agent.**
  - The instructions and the `app_show` description tell the agent to call `app_show` after every frontend change.
  - `files_write` and `files_delete` on a frontend path end with `Frontend changed: call app_show to update the view.` This covers `package.json` and the lockfiles; it does not cover `packages/`.

### 6.4 The adapter (shim) and `app_fetch`

The shim is a classic script and does nothing outside an iframe.

- **Handshake.** It sends `ui/initialize` with `availableDisplayModes` inline and fullscreen, then `ui/notifications/initialized`. It **never asks for full screen**: the user chooses it in the host.
  - It answers host requests with `{}`.
  - It sends `ui/notifications/size-changed` when the size changes, checking every 200 ms.
  - Inside the workbench view (not in flat mode) it sends the notification `trustant/shown` once, as soon as an element of `<body>` takes room: the page drew something.
- **Storage.** The sandbox forbids `localStorage` and `sessionStorage`: touching them throws. When they are blocked the shim replaces each with an in-memory one (same functions), lost when the tab reloads; where they work it leaves them alone. It is for libraries and the login token: app data belongs on the backend.
- **Errors at start.** An app that throws leaves an empty page (React unmounts it all). When an uncaught error or rejection happened and the page is empty (`#root` without children, or nothing in `<body>` takes room), the shim writes the error in the page, so the loading indicator goes (`trustant/shown`). It removes the message if the app draws after all. It works after a live reload and in flat mode too.
- **URL base.** The sandbox gives the page a `null` origin and the address `about:srcdoc`, and React Router throws on that base. So `URL`, `URL.canParse` and `URL.parse` resolve against `http://app.invalid/` instead. Hash routers work.
- **The frame never navigates.** A `srcdoc` page resolves relative URLs against its parent's address, the host's sandbox page. So `HashRouter`'s `pushState("#/todo")` names another origin and throws, React Router falls back to `location.assign`, and the host removes the frame ("navigate its frame to an origin it did not declare"). The shim keeps navigation inside the page: `pushState` and `replaceState` get `about:srcdoc#<fragment>`. A click on a link the app does not handle goes to `#fragment` in the page, or to `ui/open-link` for an `http(s):`/`mailto:` link. A form submit the app does not handle is cancelled.
- **`fetch`.** A relative or same-origin URL becomes `tools/call app_fetch` with the method, path and query, the headers, and the body as base64.
  - Accepted inputs: `Request` objects, and string, `FormData`, `Blob` or `URLSearchParams` bodies.
  - The answer becomes a `Response`. Errors reject with a `TypeError`.
  - Other URLs go to the real `fetch`.
  - `XMLHttpRequest`, WebSocket and `EventSource` are not routed.
- **Live reload.** Every 2 s the shim calls `app_version`. On a new version it loads the page with `app_bundle`, in pieces like the workbench view (§6a), and replaces the page with `document.open/write/close`.
  - `document.open` removes the page's listeners, so the new shim attaches them again (`__trustant.attach`).
  - If the reload fails, a banner tells the user to ask the agent to run `app_show`.
  - A host that refuses `tools/call` (the Claude Desktop Code tab, `IPC not available for MCP tool call`, §3a) gets the banner *"This host cannot reach Trustant from the app view: open Trustant from a Chat or Cowork session of Claude Desktop, not the Code tab."* on the first refused `app_fetch` or `app_version`; the poll stops and every later call, `fetch` included, fails with that text.
- **`app_fetch {method, path, headers, body}`** replaces the app's Vite proxy, with no Vite running.
  - `/api/my/...` goes to `OPS_HOST`, or `OPSDEV_HOST` when that is unset, both read from the workbench `.env`. Neither is normally there (`ops ide devel` exports them to Vite), so the default is what `ops ide login` computes for `OPSDEV_HOST`: `<scheme>://<OPS_USER or the app name>.<host of OPS_APIHOST>`, e.g. `http://mcpapp.miniops.me`. It does not depend on the global `~/.ops` state. The `Host` header is set to the target's own host (Vite's `changeOrigin`).
  - Any other path → 404 `not an API path`. The path must start with a single `/`. The path is cleaned first, so `/api/my/../x` is a 404 too.
  - Hop-by-hop headers, `Host`, `Content-Length` and `Accept-Encoding` are dropped.
  - Limits: 60 s, 10 MiB request body, 8 MiB response.
  - It returns `{status, statusText, headers, body (base64)}`.

### 6.5 The app's own MCP servers (`mcpproxy*.go`)

The servers listed in the private launch config (`~/.config/trustant/runtime/<app>/mcp.json`) are re-exposed: postgres, redis, milvus, s3, openserverless and others (never MongoDB, issue #230).

- **Starting.** Trustant starts each one as an MCP client: over stdio in the workbench with the app's env, or over Streamable HTTP.
  - Each runs in its own process group, killed as a group; on Linux also with `Pdeathsig`.
  - They start in parallel, each limited to 90 s.
  - A server that fails is reported in `app_status`; the others keep working.
  - **Handshake.** The proxy connects with protocol `2025-11-25` (the classic `initialize`). The SDK's default, `2026-07-28`, first probes with `server/discover`, which the Python servers (milvus, postgres, redis) reject with a long validation error on stderr before falling back.
  - **Runtime manifest.** A server configured with `TRUSTANT_RUNTIME_CONFIG` (`trustant-react-mcp`) is given the app's own manifest, `~/.config/trustant/runtime/<app>/mcp-runtime.json`, naming only this app's workbench. The launch's `~/.config/trustant/pi-runtime.json` names the app open in the UI: with it the React server refuses to start here, and crashes when that other workbench was removed.
  - **Dev-server servers are hidden.** A server at the app's dev server (`localhost:5173`, or named `agentireact`, Agentic React's) cannot be used here, since no dev server runs for the MCP entry point: it is not proxied, not listed in `app_status`, and its tools are not registered, not even as stubs (an earlier version's cache entry is ignored).
  - A server whose process exits or whose session ends is reported as `down`, and its tools become stubs again.
  - A failed or `down` server is started again on a later `/mcp` request, at most once a minute.
- **Tool names.** Each tool is registered as `<server>__<tool>` (sanitized, at most 64 characters), with the description prefixed by `[<server>]`. Calls are forwarded unchanged, and credentials stay on the host.
- **Stub tools.** Tool metadata is cached in `~/.config/trustant/runtime/mcp-tools.json`.
  - Until init is `ready`, or while a server is down, its tools stay listed as stubs that return an error.
  - So the tool list never shrinks, which matters for Codex because it ignores `list_changed`.
  - **Hosted mode** (issue #311): a new pod has no cache, so the stubs start from the catalog embedded in the binary, `main/mcptools.json`. A stub that is called waits (200 s at most) for init and for its server, then forwards the call. Refresh the catalog when an app's MCP server changes its tools, by copying the `mcp-tools.json` of a running hosted pod; a test fails when a tool of `main/mcp/spec.md` is missing.

## 6a. The workbench view (`mcpview.go`, `mcpview-workbench.html`, `mcpview-code.html`)

Issue #322. Every view of the current app is a tab of **one** MCP App, `ui://trustant/workbench.html`:

**APP · ENV · API · SQL · CACHE · VECTORDB · WEB · DATA · CODE · PUBLISH**

| Tool | Tab |
|---|---|
| `app_show` | APP (§6) |
| `app_publish` | PUBLISH (§7a) |
| `app_env` | ENV (issue #353, [353-env-tab.md](353-env-tab.md)): the app's environment variables for development and production, editable but for the fixed `OPS_*` and the imported rows. The model-visible result lists the variable **names** only; the values travel in the app-only `env_get`, and `OPS_PASSWORD` not even there. `env_save` (app-only) stores the editable rows, regenerates `.env`/`.env.production`, runs `ops ide deploy --packages` as the current app (5 min limit), updates the deploy records and lets the APP bundle rebuild; a failed redeploy is reported as `redeploy_error`, the variables stay saved. |
| `db_postgres`, `db_redis`, `db_milvus` | SQL, CACHE, VECTORDB (§7b): PostgreSQL, Redis, Milvus |
| `bucket_web`, `bucket_data` | WEB, DATA (§7b) |
| `app_api` | API: the app's functions (`action_list`); pick one, add key/value parameters (+ Add, ✕ removes), an optional sub-path (`/api/my/<pkg>/<name>/<path>`) and key/value headers, and Call it through `app_fetch` — GET puts the parameters in the query string, POST sends them as a JSON object (a value that parses as JSON is sent typed, any other as a string; `Content-Type: application/json` unless a typed header sets it); the request is previewed and the response shown with status, content type, time and body (pretty-printed when JSON). The same page is the API tab of the workbench Chat panel (spec/23-browsers.md §2) |
| `app_code` | CODE: the app's files over `files_list`/`files_read`/`files_write`/`files_delete` (same rules as for the agent: managed files read-only, credentials never read, a write under `packages/` deploys; a new file is written with `deploy:false`) |

There is no other `ui://` resource but the apps view (§3a): `ui://trustant/app.html`, `publish.html` and `<browser>.html` are gone.

- **Which tab.** Every view tool's result carries `view: "<tab>"` in `structuredContent` (an error result gets `{view, error}`) and `_meta["trustant/view"]`. The shell opens the tab named by `hostContext.toolInfo.tool.name` in its `ui/initialize` answer, then by the first `ui/notifications/tool-result`; with neither within 4 s, APP. It loads nothing before it knows.
- **Tab icons.** Each tab button shows an icon (22 px) over its title, in the strip and in the flat bar: APP a window, PUBLISH an upload arrow, SQL a database, CACHE a lightning bolt, VECTORDB AI sparkles, WEB a globe, DATA a bucket marked S3, API two opposite arrows, CODE `</>`. The icons use `currentColor`, so they follow the active/inactive colour.
- **Reload.** A Reload button (↻ over "Reload") at the right of the tab strip and of the flat bar, just before the PUBLISH tab (always the last, at the right edge), loads the shown tab again: its frame is dropped and `view_page` called anew (flat mode: the page is written again), so a rebuilt app or a changed page shows without reopening the view.
- **Pages in pieces.** `view_page {id, offset}` (and `app_bundle {offset}`) returns at most 64 KiB of the page, cut on a UTF-8 boundary, with `structuredContent {next, total, version}`: `next` is the offset of the following piece, 0 after the last; `version` is a hash of the page, and a piece of another version (the page changed meanwhile) makes the caller start again. Without `offset` the whole page comes in one result, as before. The shell and the shim always ask for pieces: an app's bundled page is 0.5–3 MB, and in one tool result it failed in Claude Desktop (the APP tab stayed blank); meanwhile the shell draws a loading indicator over the tab (spinner, "App initializing… n%", progress bar, and a **Reload** button in the middle that loads the tab again; "Building the app…" when the first piece takes over 3 s), removed on the tab frame's `load`, when the page has run its scripts. The APP tab keeps it until the app's shim says `trustant/shown`: a page that loaded but drew nothing never leaves a blank pane, the user clicks Reload. A piece after the first that fails or gets no answer in 15 s is asked again, twice, then the tab shows the error.
- **Load errors.** A tab whose page fails to load keeps its frame and shows the error ("App: <message>", then "Click the tab or Reload to try again"); a click on the tab or Reload loads it anew.
- **Tabs.** A tab is a sandboxed (`allow-scripts allow-forms allow-popups allow-downloads`, never `allow-same-origin`) `srcdoc` iframe holding the page the app-only `view_page {id}` returns (the views of §6, §7a, §7b with the bridge inlined, or the code view). A tab loads on first open and stays alive, so switching keeps its state. Iframes are never moved in the DOM (that reloads them): they are absolutely positioned over the panes.
- **Docking.** Dragging a tab to the right third or bottom third of the view docks it in a second pane next to the main one (a draggable divider, 15–85%); the dock header swaps it with the main pane (⇄), flips side (⟲) or undocks it (✕). Dropping it in the middle or on the tab strip opens it in the main pane. The layout lives only as long as the view (the sandbox has no storage).
- **The shell is the tabs' host.** It answers their `ui/initialize` with the real host's capabilities and context (minus `toolInfo`) and the current theme, forwards `host-context-changed` to every tab, and relays every other request (`tools/call`, `ui/message`, `ui/open-link`, `ui/request-display-mode`, …) to the real host with `TV.rpc`, answering the host's result or its error code and message unchanged — so a tab's own unsupported-host detection still works. Notifications from a tab (`size-changed`, `initialized`) are dropped: the pane sizes it. The shell advertises `inline` and `fullscreen` (`window.TV_MODES`); the APP tab's shim asks for fullscreen as before.
- **Flat mode (hosts that block nested iframes).** At start the shell loads a hidden `srcdoc` probe (`sandbox="allow-scripts"`) that posts `{trustantProbe:1}` to it; no tab loads before the answer. Without it within 2 s the view goes **flat**: each tab's page (`view_page`) is written over the shell's own document (`document.open/write/close`) with a sticky tab bar inserted on top; a click writes the next page. The page reuses the shell's handshake (`window.TV_PRESET = {init}`, the host's `ui/initialize` result minus `toolInfo`, with the current theme): the bridge and the APP shim skip their own `ui/initialize` and talk to the host directly. Before each write the shell stops the APP shim (`__trustant.stop()`: no live-reload poll writing the app over another tab) and re-attaches its own bridge (`TV.attach()`), whose listener the previous write erased; the shim's live reload calls `window.TV_AFTER_WRITE` to put the bar back. No state is kept across tabs and there is no docking. A second check covers a probe that passes while real pages fail: a nested tab that sends no `ui/initialize` within 8 s of its page sends the view flat too.
- **Diagnostics.** The chosen mode, the reason and the host's `hostCapabilities.sandbox.csp` go to `console.info`, to `window.TRUSTANT_VIEW_MODE` and to the tooltip of the tab strip (or of the flat bar).
- **Bridge.** `mcpview-bridge.js` gained `TV.rpc(method, params)` (raw result, `Error` with the host's `code`), `TV.on(notification, fn)`, `TV.attach()` (re-listen after `document.open`), `TV_PRESET` (reuse a handshake) and request ids unique per bridge (two bridges may share a window in flat mode).

## 6b. Apps must have a backend

The MCP instructions (`mcpBody`), `openserverless-instructions.md`, `openserverless-contract.md` and `app-agents.md` all require it: API functions first, PostgreSQL instead of the browser's database, Redis instead of `localStorage`, only the login token in the browser, unless the user explicitly asks for an app without a backend. Writes to `localStorage`/`sessionStorage` that do not name the login (token, session, auth, a cached `user`/`profile`) and browser databases (`indexedDB.open`, `idb`, `dexie`, `localforage`) are reported as errors by `check_trustant_frontend.sh` and `react_validate` (rule `browser-storage`), and in the `warnings` of `app_show`, for agents with no shell. The three use the same patterns: change them together.

## 7. Lifecycle tools

- **`app_status`**: init state, apihost and `OPS_HOST`, the actions with their deploy state, the bundle `{version, stale, error?}`, the state of the MCP servers, and git status.
- **`app_save {message}`**: commit in the workbench and push to the workspace bare repo.
- **`app_publish`**: opens the publish view (§7a). It takes no arguments.

`app_status` and `app_save` call the existing `/api` handlers in process (`callAPI`, against `http.DefaultServeMux`; SSE becomes progress notifications plus the final result). An HTTP status ≥ 400, or an `error` key in the JSON, marks the result as an error. The license prefixes are passed through verbatim.

## 7a. Publishing (`mcppublish.go`, `mcpview-publish.html`)

**Secrets never pass through the model.** The license, the provisioning token and the production password are typed in the view and reach app-only tools only. No model-visible tool takes one (a test checks every model-visible input schema for `password`, `token` and `license`), and no result carries one.

| Tool / resource | Visible to | Does |
|---|---|---|
| `app_publish` | model | `_meta.ui.resourceUri = ui://trustant/workbench.html`, opened on the PUBLISH tab (§6a); waits for init; returns the current state (license validity, production target without password), `view: "publish"` and "the user completes publishing in the PUBLISH tab" |
| `publish_status` | model | the last job: `{app, kind, state: none\|running\|done\|failed, stage, total, message, result?, error?, production_url?}` |
| `publish_state` | app | `{app, license: {present, valid, reason, sub, exp, hosts, license_host}, provisioning_token_set, production: {apihost, user, password_set, configured, url}, job}` |
| `license_set {license}` | app | `POST /api/license`; an invalid license is the tool error (`Invalid license: …`) |
| `publish_provision {token?, user?}` | app | starts a job: `POST /api/publish/provision {name, token?, user?}` (streamed); `user` is the name of the app on the host |
| `publish_run {apihost?, user?, password?}` | app | starts a job: waits for init, then `POST /api/publish/remote` (streamed) |
| `publish_progress` | app | the job with its last 60 output lines (polled every second by the view) |

**Jobs.** One provision or publish runs at a time (another is refused), detached from the tool call, 30-minute limit. The SSE progress and output events of the handler update the job (`callAPIHooked`). The terminal payload is kept without `password`, `token`, `provisioning_token`, `license` and `output`; its `error` (with the `License required:` / `Host not licensed:` prefixes intact) fails the job.

**The view** walks the gates of [6-publish.md](6-publish.md):

1. **License.** Valid: shows subject, expiry and hosts. Missing or invalid: shows the reason and a field for `lic_…` → `license_set`.
2. **Production target** (once the license is valid). Configured: shows apihost, user and URL, with **Change**, which opens the apihost / user / password fields and, with a `license_host`, also offers **Create App on <host>**. Not configured, with a `license_host`: **Create App on <host>** → `publish_provision`. With no stored token, or on `needs_token`, it shows the applist token text ("Please add your provisioning Token for <host>. …") and a field, then retries with the token; `token_invalid` adds "The token was rejected by <host>." `exists` shows "The user <user> already exists on <host>. Publishing will override the existing app; to create another one click Change and create it under another name." Next to the button a field, **Name of the app on the host** (default: the stored user or the app name), is sent as `user`, so the app can be created under another name; a failed creation says so, and a failed publish reopens the target on Change (issue #357). Always available: apihost / user / password fields (the `needs_config` form).
3. **Publish** → `publish_run` (with the typed fields, if any): progress bar, stage message, output, then the message and production URL, and `ui/message` to the agent ("I published <app> to <url>"). A license error goes back to step 1; `needs_config` opens the fields; `pending_imports` says to publish once from the Trustant UI, which has the import popup.

## 7b. Data browsers (`browse*.go`, `mcpview-{postgres,redis,milvus,bucket}.html`)

Issue #286. Five model-visible view tools — `db_postgres`, `db_redis`, `db_milvus`, `bucket_web`, `bucket_data` — open the matching tab of the workbench view (§6a), browsers of the current app's services. Their data tools (`pg_*`, `redis_*`, `milvus_*`, `s3_*`) are app-only. The views reuse `mcpview-bridge.js` unchanged, and the same HTML is also a tab of the workbench Chat panel, where `app.html` is the MCP Apps host. Credentials come from the app's service snapshot, never from the model. See [23-browsers.md](23-browsers.md).

## 7c. Hosted mode (`hosted.go`, issue #311)

With `TRUSTANT_HOSTED=1` the server is the pod of one user behind the public gateway, [311-trugw-gateway.md](311-trugw-gateway.md). It serves only `/mcp`, `/api/v1/init` and `/healthz`, and has no kubeconfig.

| Variable | Meaning |
|---|---|
| `TRUSTANT_HOSTED_APP` | the one app, also the OpenServerless user; created from `trureact` by init |
| `TRUSTANT_HOSTED_PASSWORD` | password of that user |
| `TRUSTANT_HOSTED_TOKEN` | bearer token of `/mcp`, known to the gateway only |
| `TRUSTANT_PUBLIC_URL` | address of the published app, used in every link shown |
| `TRUSTANT_REMOVAL` | when the app is removed (RFC 3339), told to the agent |
| `OPS_APIHOST` | the cluster |

- The tools of §3a, §3b and the publish view (§7a) are not registered, and the instructions do not name them.
- The workbench view (§6a) has no PUBLISH tab: the server lists it in `window.TRUSTANT_HIDDEN_TABS` of the shell page, and `view_page {id: "publish"}` is refused. The other tabs are unchanged, ENV included: a save redeploys the functions. `app_publish` deploys with the development values; the production ones are not used.
- `app_publish` takes no arguments and opens no view: it runs `ops ide deploy` as the app's user and returns `{app, state, url}`. After 200 s it answers `state: "running"` and `publish_status` gives the result. A failed frontend build (`build process exited with code N`) is a failed publish.

## 8. Instructions and resources

- **Instructions.** The `initialize` result carries short instructions:
  - there is one current app: `apps_list` when there is none or the user wants another;
  - `app_publish` opens the PUBLISH tab (hosted mode: publishes and returns the URL, §7c); never ask for a license, token or password in the conversation;
  - `packages/` holds the functions and `src/` the frontend;
  - writing a function deploys it, at its URL;
  - call `app_show` after frontend changes;
  - `app_fetch` is the browser path and `action_invoke` the test path;
  - `db_postgres`, `db_redis`, `db_milvus`, `bucket_web`, `bucket_data` show the app's data to the user;
  - the walkthrough (both modes): when the user asks what Trustant can do (Claude proposes "I have the Trustant plugin. Please walk me through what it can do." once the connector is added), call `app_show` first so the live preview of the current app is on screen, explain the capabilities in a few lines, and end with "Describe the app you want, and I will build it here, step by step."
- **Resources:**
  - `trustant://instructions/openserverless`;
  - `trustant://instructions/contract`;
  - `trustant://app/agents`, the app's `AGENTS.md`;
  - `trustant://app/skills/{name}`.

## 9. Out of scope

- TruACP, Pi and Vite for MCP;
- deleting apps, importing a Lovable project or creating from a custom starter repository (the Trustant UI does these);
- git push and the import popup of a publish with `pending_imports`;
- a browser proxy, UI location tracking, or a split view;
- screenshots or a browser runtime in the VM.
