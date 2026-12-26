# trumcp: registering trustant-desktop removes trustant-cloud

> **Changed by #371**: deregistering now removes the cloud version too; only `--local` (the Ctrl-C of a start) keeps it.

## Problem

`trustant-desktop` (local, `trumcp`) and `trustant-cloud` (the #311 gateway) expose the same tools. With both
registered in an agent, "the Trustant tools" is ambiguous and the agent may build on the wrong one.

## Plan

- `cmd/trumcp/main.go`: `cloudNames = []string{"trustant-cloud"}`, next to `legacyNames`.
- `cmd/trumcp/register.go`: **registering** (`-c`, `-d`, `-x`, `--all`, `--up`) also removes every `cloudNames`
  entry from that agent, whatever it runs, with its own "removed" line:
  - Claude Code: `claude mcp remove --scope user trustant-cloud` when `~/.claude.json` lists it;
  - Claude Desktop: the `mcpServers` key;
  - Codex: the `[mcp_servers.trustant-cloud]` table and its sub-tables.
- **Deregistering** (`-C`, `-D`, `-X`, `--clean`, `^C` of `--up`) does not touch `trustant-cloud` and does not put
  it back.
- Usage text, `spec/22-mcpserver.md`, tests in `cmd/trumcp/trumcp_test.go`.

## Out of scope

A cloud Trustant added as a **claude.ai connector** lives in the user's account, not in a local config file:
`trumcp` cannot remove it.

## Follow-up: start.sh options (-m, -M, -c)

Asked on the same branch. `start.sh` only; `start.ps1` is unchanged (see below).

- **No Codex.** `start.sh` registers the MCP server in **Claude Code and Claude Desktop** only: a plain start
  (while it runs) and `-m` (kept). `trumcp -x` still exists, for whoever wants Codex by hand.
- **`-M`** replaces the old `-c`: `trumcp -C -D` (Claude Code, Claude Desktop), then deletes
  `~/.local/bin/trumcp`. A Codex entry is not touched.
- **`-c<mem>[:<cpu>]`** (also `-c <mem>[:<cpu>]`) writes `size.vm` in the support dir
  (`~/Library/Application Support/Trustant`, Linux `$XDG_CONFIG_HOME/trustant`): one line `<memory GiB>:<cpus>`,
  positive integers, `<cpu>` defaults to 4. It exits without touching the VM. A bare `-c` prints the current
  size. A bad value fails with the help.
- **Start** reads `size.vm` when it **creates** the VM (Lima `memory`/`cpus`); a missing or invalid file is
  (re)written as the default `8:4`. An existing stopped VM with another size is
  resized before it starts (`limactl edit`); a running one gets a warning (`-s`, then start) — asked later. Native Linux has no VM: `-c` saves the file
  and warns that nothing uses it.
- `uninstall.sh` calls `./start.sh -M`.
- Docs: usage text, `README.md`, `AGENTS.md`, `spec/start.md`, `spec/22-mcpserver.md`, `spec/uninstall.md`.
  Tests: `main/start_mcp_test.go`, `main/start_script_test.go`.

Out of scope: `start.ps1` keeps `-c` = clean and Codex (PowerShell parameters are case-insensitive, so `-M`
cannot be told from `-m` there, and the WSL size lives in the global `.wslconfig`).

`./start.sh -h` also prints the VM size and the `trumcp -l` list, the latter only when the VM answers a ping of
`current.ip` (asked later).

Done as planned. `-c <mem>[:<cpu>]` (separate argument) is accepted too; `uninstall.sh` texts no longer name
Codex; `TestStartScriptSizeAndAgents` guards the script.
