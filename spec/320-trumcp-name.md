# Register the local MCP server as `trumcp`

## Context

`trumcp` registers the local Trustant MCP server (the stdio bridge to the VM)
in Claude Code, Claude Desktop and Codex under the name `trustant`. The public
gateway of #311 (`https://try.trustant.ai/mcp`) will also be added as
`trustant`, so in Claude Code and Codex the two would overwrite each other.
Renaming the local one to `trumcp` lets the cloud and the local Trustant be
installed side by side and stay distinct (`mcp__trumcp__*` vs
`mcp__trustant__*`).

## Plan

1. `cmd/trumcp`: the registered server name becomes `trumcp` (`serverName` in
   `main.go`): `claude mcp add --scope user trumcp`, `mcpServers.trumcp` in
   `claude_desktop_config.json`, `[mcp_servers.trumcp]` in the Codex block. The
   MCP `Implementation` name follows; the title says it is the local Trustant.
2. Migration: registering (and `--clean`) also removes a legacy `trustant`
   entry written by trumcp — in Claude Desktop only if its `command` is a
   trumcp binary, so a `trustant` entry pointing elsewhere (e.g. the #311
   gateway) is left alone; in Claude Code only if `claude mcp get trustant`
   shows a trumcp command; in Codex the managed block is rewritten anyway.
3. The server instructions say this is the user's **local** Trustant, so the
   model can tell it from the cloud one.
4. Messages in `start.sh`/`start.ps1` (`MCP server "trustant" registered ...`)
   and the docs (`spec/22-mcpserver.md`, `AGENTS.md`, README) use `trumcp`.
5. Tests: update `trumcp_test.go` for the new name and the legacy removal.

The support dir (`…/trustant`, holding `current.ip` and `token.mcp`) is not
renamed.
