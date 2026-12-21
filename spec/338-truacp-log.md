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
`agent_settled`. It therefore needs pi 0.80.4 or later (`pi.version` pins 0.82.0).
