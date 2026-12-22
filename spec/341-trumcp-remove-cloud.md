# trumcp: registering trustant-desktop removes trustant-cloud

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
