# trumcp: replace or remove a cloud Trustant with a warning, and say how to start the VM

## Context

The gateway (#311) has users install the cloud server as **Trustant**, capitalised. PR #370 (#369, open) renames
the local server to `trustant` and replaces an existing entry of that name, but:

- it matches lowercase only, so `Trustant` stays next to `trustant` and the agent sees the same tools twice;
- replacing the cloud entry prints a normal `✓` line, not a warning;
- `-C` / `-D` keep the cloud entry, while the request is that they remove everything;
- with the VM off, `trumcp` already stays up (cached tools, retry every 10 s), but it does not say which command
  starts the VM, and nobody is told until a tool is called.

Outcome: installing the local server may overwrite the cloud one, always with a warning, and an agent whose VM is off
gets told to start it.

## Issue and branch

New issue, branch `issue-<n>` **stacked on `issue-369`**, which already has the code this changes. Work in a separate git
worktree, so the uncommitted files in the `issue-311` checkout are not touched. Spec: `spec/<n>-trumcp-cloud-replace.md`.

## Changes

### 1. Names, in any capitalisation (`cmd/trumcp/register.go`, `main.go`)

- The local server stays `trustant` (#369).
- An entry is ours, legacy or cloud by comparing names with `strings.EqualFold`: Claude Code and Claude Desktop JSON
  keys, Codex tables (`[mcp_servers.Trustant]`, the quoted form and sub-tables).
- Removal uses the name as written in the file (`claude mcp remove --scope user Trustant`).
- Cloud or local is still decided by `entry.cloud()` from #369 (a `url`, or an `http(s)://` argument).

### 2. Behaviour

| Command | Cloud `Trustant` found |
|---|---|
| `-l` | `not registered: Trustant is the cloud version, <url>` |
| `-c` `-d` `-x` `--all` | replaced, with `⚠ <agent>: the cloud Trustant (<url>) was replaced by the local one` on stdout |
| `--up` (plain `start.sh`) | the same warning, printed although `--up` silences the other lines |
| `-C` `-D` `-X` `--clean` | **removed too**, with a line naming its URL; `trustant-cloud` is removed as well |

This reverses the "deregistering keeps the cloud version" rule of #341 and #369.

### 3. Ctrl-C of a plain start removes only the local entry

`start.sh` (`mcp_down`) and `start.ps1` run `-C -D` on every Ctrl-C, even when `--up` failed and registered nothing. With
the new `-C` that would delete a cloud server nobody replaced. New modifier **`--local`**: with `-C -D -X` it keeps cloud
entries (the current #369 code path). Only these two callers use it; `start.sh -M`, `start.ps1 -c` and the uninstallers
remove everything.

A cloud entry replaced by a plain start is **not** put back on Ctrl-C; the warning says so.

### 4. VM not active (`cmd/trumcp/health.go`, `bridge.go`)

- `trumcp` keeps running, as today.
- The errors for a missing `current.ip`, an unreachable VM and a closed port end with what to do: start the VM with
  `./start.sh` (`.\start.ps1` on Windows, through the existing `restartCommand()`) in the Trustant folder. The closed-port
  error keeps its `--port` hint.
- `offlineInstructions` tell the model to warn the user and recommend starting the VM before anything else. Tool calls and
  `trustant_status` return the same text; `trustant_status` also gets an `action` field.
- When the VM goes away or comes back during a session, `trumcp` sends one MCP log notification (`warning` / `info`) per
  change, not one per retry. Agents may not display it, so the tool error remains the reliable warning.

### 5. Docs and texts

Usage text, `README.md`, `AGENTS.md`, `spec/22-mcpserver.md`, and a note in `spec/341-…` and `spec/369-…` that the
deregistration rule changed. The gateway needs no change: it already installs `Trustant`.

## Limit

The gateway's "Add Trustant to Claude" button creates a connector in the user's **claude.ai account**, not in a config
file. `trumcp` cannot list, replace or remove it. Registering in Claude Code or Claude Desktop therefore prints one line
saying to remove such a connector in the claude.ai settings.

## Verification

- `cd cmd/trumcp && go test ./...`, extending `trumcp_test.go`:
  - `Trustant`, `trustant` and `TRUSTANT`, cloud and local, in the three agents: list, replace with warning, remove;
  - `-C --local` keeps the cloud entry, `-C` removes it; other servers and settings are untouched;
  - `--up` prints the warning;
  - VM off at start and mid-session: process alive, error names the start command, one notification per change,
    recovery when the VM returns.
- `cd main && go test -run 'Start' .` with `start_mcp_test.go` updated for `--local` in `mcp_down` and `start.ps1`.
- By hand, with a temporary `HOME` so no real agent config is touched: build `trumcp`, seed the config files with a cloud
  `Trustant`, run `-l`, `-d`, `-l`, `-D`; then run it over stdio without a VM and call `trustant_status`.
- Not testable here: `start.ps1` on Windows, and how each agent displays the log notification.

## Outcome

Done as planned, with these differences:

- The replacement warning goes to **stdout**, not stderr: `start.ps1 -m` redirects stderr, which PowerShell 5.1 turns into a
  terminating error.
- With a local and a cloud entry side by side, `-l` lists the local one and adds `also there: Trustant is the cloud version, <url>`.
- `--local` without a deregistration flag is refused.
- The log notification needs two failed retries in a row, so a server restart does not trigger it, and it reaches only a
  client that set a log level.

Not tested: `start.ps1` on Windows, the race detector (no C compiler on the machine), and how each agent shows the
notification.
