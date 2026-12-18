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

## Addendum: register / deregister / list flags

6. `trumcp -c -d -x` register in Claude Code, Claude Desktop, Codex;
   `-C -D -X` deregister from them; `-l` lists the registrations (per agent:
   `trumcp -> <command>`, `not registered`, or `no config`). `--all` and
   `--clean` stay as shorthands for `-c -d -x` and `-C -D -X`.
7. Registration succeeds only if the agent's config file already exists
   (`~/.claude.json`, `claude_desktop_config.json`, `~/.codex/config.toml`);
   trumcp never creates one.
8. `start.sh` / `start.ps1` detect agents by those config files and use
   `-c -d -x` / `-C -D -X` (`start.sh -c` runs `trumcp -C -D -X`).
9. The Configure page MCP card shows the new commands.

## Addendum: Configure MCP on the splash

10. The splash (`index.html`) provider choice has an **MCP card** after the
    provider cards (Claude, Claude Code, Codex icons), opening a modal
    (`web/js/mcpconnect.js`) with macOS / Windows / Linux tabs, preselected
    from the browser platform:
    - macOS: menu bar Trustant icon → MCP → Claude / Claude Code / Codex;
      Windows: the same from the tray icon. Checkmark = connected, click to
      toggle, greyed out when the agent's config file is missing.
    - Linux: the `trumcp` commands.
    - Then restart the agent and ask it to "list the Trustant apps".
11. The menus are part of the installer and are **not** implemented here:
    the splash only documents them (each item: state from `trumcp -l`,
    toggled with `trumcp -c|-d|-x` / `-C|-D|-X`).
12. `tests/mcpconnect.test.mjs` covers the OS detection and the texts.
13. Icons (Simple Icons, CC0): MCP on the MCP card and modal
    title; Claude for Claude and Claude Code, OpenAI for Codex in the modal.

## Superseded name (merged into #322)

Issue #322 later renamed the registered server to **`trustant-desktop`** (the
binary stays `trumcp`). When #320 was merged into #322, `trumcp` became a legacy
name too: registering and deregistering remove every `trumcp` and `trustant` entry,
whatever it runs: the only Trustant names left are `trustant-desktop` and
`trustant-cloud` (the #311 gateway). Everything
else of this plan (config file must exist, `-C/-D/-X`, `-l`, the splash card)
is kept.
