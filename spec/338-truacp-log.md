# TruACP diagnostic log: `$WORKSPACE_DIR/truacp.err` (issue #338)

## Context

TruACP sometimes stops for no visible reason, and nothing records why:

- Go only reports a TruACP exit in the first 500 ms (`main/launch.go`); a later exit is dropped.
- TruACP logs the agent's exit code and stderr only in debug mode, which is off (`acp/src/acp/acp-client.ts`, `src/utils/logger.ts`).
- API errors go to the browser only (`acp/server/index.ts`, `handleRequest`).
- pi-acp discards pi's stderr and says nothing when pi exits (`acp/pi-acp/src/pi-rpc/process.ts`).
- A turn cut by the output token limit (`stopReason: "length"`) is reported as a normal `end_turn`; provider retries and compactions are not recorded.

Outcome: one file that says what stopped, when and why.

## Behaviour

- File: `$WORKSPACE_DIR/truacp.err`, mode 0600, outside the app repos and the workbench.
- Truncated every time Trustant starts TruACP (each launch that starts a new process). Reusing a healthy runtime does not clear it. **After a stop, read or copy it before relaunching: reopening the app relaunches it.**
- Always on. Limited to 5 MB: when full, the older half is dropped so the latest events stay. No second file.
- One line per event: `<RFC3339 time> [trustant|truacp|pi-acp|pi] <event> key=value …`; stack traces and stderr follow, indented.
- Never logs prompts, replies, tool output or environment values. Error text goes through the existing redaction (`acp/server/redaction.ts`), with the agent's known secrets and the credentials in the environment.

Everything that is not normal processing is logged. The only normal events kept are starts and ends (process, agent, prompt), because a start without an end is a hang.

| Source | Logged |
|---|---|
| trustant | `start`, `start_failed`, `port_timeout`; `exit expected … reason=` (stop, relaunch, app deleted, failed launch) or `exit UNEXPECTED` with code/signal, uptime and, on SIGKILL, an out-of-memory hint; `stop`/`server_restart` appended by the next server |
| truacp, process | `crash` (uncaught exception or rejection; Node prints the stack), `shutdown`, `process_exit`; every API error with route and status |
| truacp, agent | `agent_start`, `agent_start_failed`, `agent_exit` or `agent_exit_UNEXPECTED` with code/signal; the agent's stderr |
| truacp, prompt | `prompt_start`; `prompt_end`, `prompt_INTERRUPTED`, `prompt_end_ABNORMAL` or `prompt_error`, with duration; `prompt_cancel` (user), `prompt_aborted_by_agent`, `empty_response`, `prompt_ended_without_output`, `cancel_failed` |
| truacp, double access | `concurrent_prompt`; `concurrent_browsers`; `agent_replaced` / `agent_replaced_DURING_PROMPT` (a second tab, a reload or an agent switch restarts the one agent process); `browser_disconnected_DURING_PROMPT`, `browser_socket_error` |
| pi-acp | `pi_start`, `pi_start_failed`, `pi_exit` or `pi_exit_UNEXPECTED`, `pi_exit_during_turn`, `pi_process_error`; `pi_interrupted`, `abort_failed`; `prompt_queued`, `prompt_refused` ("Agent is already processing"); `run_end` when the stop reason is not `stop` (`length`, `error`, `aborted`); `retry_start`/`retry_end`, `compaction_start`/`compaction_end`; `tool_failed` (name only), `extension_error`, `extension_ui_failed`, `pi_notice`, `client_update_failed`, `crash` |
| pi | its stderr, including `run_aborted_by_trustant` (the runtime extension stops a model that repeats the same text) |

## Changes

All sources use stderr, so there is one writer (Go) and no file sharing between processes.

1. **Go** — new `main/truacp_log.go`: open/truncate, size-limited writer (mutex, as in `main/runtime_log.go`), `event()` helper, and the recorded stop reason.
   - `main/launch.go`: tee TruACP stdout/stderr to console and log; keep the `Wait()` goroutine for the whole life of the process and log the exit; set `WaitDelay` so a surviving child cannot block it; record the reason before each `killPgid`.
   - `main/preflight.go`: `cleanupPgidFile` appends "stopped by server restart" before killing.
   - A log that cannot be opened is a console warning; it never blocks a launch.
2. **TruACP** (`main/acp`) — new `server/diagnostics.ts` (format + redact + stderr). Used by `server/index.ts` (process handlers, API errors), `server/routes.ts` (prompt end, cancel) and `server/session-host.ts`, which passes an optional diagnostics callback to `AcpClient` for spawn/exit/stderr. After an uncaught exception TruACP still exits with code 1, as now.
3. **pi-acp** (`main/acp/pi-acp`) — small `src/diagnostics.ts` writing to stderr (stdout is the protocol). `pi-rpc/process.ts` forwards pi's stderr and reports the exit; `acp/session.ts` reports retry, compaction, errors and stop reasons.
4. **Docs** — `spec/<issue>-truacp-log.md`, `spec/4-launch.md`, the file table in `AGENTS.md`, `main/acp/SPEC.md`.

No new dependency and no UI change.

## Not included

Found while reading the code: **when pi dies after it has accepted a prompt, nothing ends the open turn, so the chat waits forever.** `process.ts` rejects only pending RPC requests, and the prompt request has already been answered. This may be the reported stop. This plan only logs it; the fix (fail the turn on pi's exit) is small and can be added here on request, or done once the log confirms it.

## Verification

- Go tests: truncated on start, kept on reuse, 0600, size limit, expected vs unexpected exit (fake `truacp` that exits 3 or is killed), unwritable file does not stop the launch.
- Vitest in `acp` and `pi-acp`: line format, redaction, agent exit, pi exit during a turn, retry, `length`, no output on stdout.
- `cd main && go test ./...`; `npm test` in `acp` and `pi-acp`.
- In the VM: run `main/acp/setup.sh` to install the new TruACP, launch an app, then check the log after each of: `kill -9` of pi during a turn, `kill -9` of TruACP, a wrong API key, Stop in the chat, relaunch (file cleared).

## Process

Log in with `util/ghlogin.sh` (`gh` is not logged in now), create the issue, branch `issue-<nr>` in the main repo and in the `acp` submodule, write the spec, then implement; PRs for both, linked with `close #<nr>`.

## As implemented

Changes from the first plan:

- The file is `truacp.err`, not `truacp.log`.
- Everything that is not normal processing is logged, not only stops: interrupts, double access, refused, queued and empty prompts, failed tools, all API errors.
- `pi-acp` is its own nested repository, so there are three pull requests.
- The runtime extension reports when it aborts a run for repeated text; before, it did so silently.

Known causes of a stop, seen in an end-to-end run with the real pi and a fake provider. They are logged, not fixed:

1. pi dies during a turn: `pi_exit_UNEXPECTED` + `pi_exit_during_turn`, then the chat waits forever.
2. A second tab or a reload restarts the shared agent and ends the running prompt with "ACP connection closed": `agent_replaced_DURING_PROMPT`.
3. The output token limit ends a turn as if it were complete: `run_end stopReason="length"`.

## Fixed: "Agent is already processing" after the first prompt

Found with the log. pi compacts the context after `agent_end` and refuses
prompts until `agent_settled`. pi-acp waited for `agent_settled` only after it
had seen one, so the first prompt after every start ended at `agent_end`, and a
prompt sent during the compaction was refused. pi-acp now always waits for
`agent_settled`. It therefore needs pi 0.80.4 or later (`pi.version` pins 1.10.0).

## Update pi from 0.82.0 to 1.10.0 (issue #338, second part)

### Context

Requested after the "Agent is already processing" fix, which is done and does not depend on this update. Trustant pins pi 0.82.0; the latest release is 1.10.0, a major version later. The two pi extensions must move with it: `pi-mcp-adapter` 2.11.0 → 7.0.1 (the first to support pi 1.x is 5.1.0) and `pi-web-access` 0.13.0 → 0.49.0.

Outcome: chat, tools, MCP servers and Trustant's protections work as today, on current pi.

### Already checked (scratch copy, real pi 1.10.0, fake provider)

- Works unchanged: start, prompts, compaction, and the prompt sent right after it.
- `setup.sh`'s retry patch for Ollama "session usage limit" still finds its target, and is still needed.
- `pi-mcp-adapter` 7 recovers expired MCP sessions itself, so our patch for that can go.
- Node 24, already installed, is enough (pi needs 22.19).

### What breaks, and the change

1. **Tool calls appear late in the chat.** Since 0.84, `message_update` no longer has `partial`; `toolcall_start` carries `id` and `toolName`, and arguments arrive as deltas. `pi-acp/src/acp/session.ts` reads `partial`: read the new fields and collect the argument deltas by `contentIndex`.
2. **All of the app's MCP servers would be skipped.** The new adapter ignores servers from a project's `.mcp.json` until a user approves them, which cannot happen in RPC mode. Trustant generates that file itself, so `setup.sh` writes `"settings": {"projectServers": "allow"}` to `~/.pi/agent/mcp-adapter.json`, keeping any other content. If pi's project trust also blocks them, pi-acp passes `--approve`, only in the managed runtime.
3. **pi now has its own MCP support and `codemode`.** The adapter replaces the first. Both must stay off, or the model could reach MCP servers without passing Trustant's `tool_call` guards. Set it explicitly (`-builtin:mcp`) and test it.
4. **`pi-storage-sqlite-node` is discontinued** (last release 0.83.0). Remove it from the pins, after checking that nothing loads it.
5. **Four new pi packages** (`pi-codemode`, `pi-mcp`, `pi-schema`, `pi-telemetry`). Pin those released in step with pi and record their SHA-512 in `pi.integrity`.

### Files

- `main/acp`: `pi.version`, `pi.integrity`, `setup.sh` (pins, drop the adapter patch, adapter settings), `extensions/trustant-runtime.ts` (the adapter's current `mcp` call and result shapes, if they differ), tests `setup-script`, `pi-ai-retry-patch`, `trustant-runtime-extension`.
- `main/acp/pi-acp`: `src/acp/session.ts` and its tests.
- `main/configure.go` (~line 1178): the restored `settings.json` must take the new extension versions from the image, not keep the old ones from the workspace. Check, and extend `configure_test.go`.
- `./legal/deps.sh` regenerates `DEPS`, `LICENSE`, `NOTICE`.
- Specs: `338-truacp-log.md`, `pi.md`, `setup.md`, `trustant-pi-runtime.md`, `4-launch.md`, `main/acp/SPEC.md`, `main/acp/setup.md`.

### Verification

- Existing suites: Go, TruACP, pi-acp, frontend. New tests for the streamed tool call and the adapter settings.
- Scratch HOME, real pi 1.10.0, fake provider: text, a tool call, error and retry, interrupt, compaction, resuming a session **created by 0.82**, and the repeated-text abort.
- Same setup with a test MCP server in `.mcp.json`: it connects without approval, survives a server restart, and Trustant's guard still blocks a call made before discovery.
- `main/acp/setup.sh` twice into a scratch prefix (clean, then repeated), and once over a 0.82 installation.
- Your installed pi is not touched. To use it: run `main/acp/setup.sh`, then a full launch with a real model. That last check is yours, or mine if you ask.

### Risks and rollback

- pi 1.x may rewrite `~/.pi/agent` or session files in a form 0.82 cannot read. Back up `~/.pi/agent` before installing.
- Rollback: revert the pins and run `setup.sh` again.

### Process

Same issue and branch (`issue-338`), as separate commits in the three existing PRs. The log and the fix can be merged first if this takes longer. On approval, this plan is added to the spec and to the issue before any code.

### As implemented

Differences from the plan:

- **Project servers (point 2).** Instead of `projectServers: "allow"` and `--approve`, pi-acp passes `--mcp-config <workbench>/.mcp.json` and `PI_MCP_CONFIG_MODE=exclusive`, in the managed runtime only. `--approve` would also trust `.pi/extensions` and `.pi/settings.json`, which the model can write. With exclusive mode only Trustant's own file is read.
- **Extra guard (point 3).** Adapter 7 also registers `mcp__<server>` tools and runs each `mcp` call as a nested `mcp__<server>__<tool>` call. `.mcp.json` turns the first off (`namespaceProxyTools: false`), and the extension refuses every `mcp__*` call that is not nested in an `mcp` call it has approved.
- `codemode` is off as well (`-builtin:codemode`). Restoring an older workspace `settings.json` keeps both built-ins off.
- `legal/deps.manual.txt` lists the new pi packages.

Checked with real pi 1.10.0 installed by `setup.sh` in a scratch HOME, a fake provider and a test MCP server: streamed tool calls, MCP call blocked before discovery, connect without approval, call, call after the server lost its sessions, `mcp__*` refused, write outside the workbench refused, planted `.pi` servers not started, repeated-text abort, interrupt, and a session created by 0.82. Not checked: a full launch with a real model.

An upgrade leaves the unused `pi-storage-sqlite-node` installed; it is harmless.
