# trumcp: register as trustant, replacing any existing entry

> **Changed by #371**: deregistering now removes the cloud version too; only `--local` (the Ctrl-C of a start) keeps it.

## Problem

`trumcp` registers as `trustant-desktop`. The server must be named **`trustant`**, always. A cloud Trustant
may be registered under the same name, so the list must tell the two apart.

## Plan

- `cmd/trumcp/main.go`: `serverName = "trustant"`; `legacyNames = trumcp, trustant-desktop` (removed whatever
  they run, registering and deregistering); `cloudNames = trustant-cloud` unchanged (#341).
- An entry is the **cloud version** when it has a `url`, or one of its `args` is an `http(s)://` URL
  (`npx mcp-remote <url>`); otherwise it is the local one.
- **Registering** (`-c`, `-d`, `-x`, `--all`, `--up`): an existing `trustant` entry is replaced, cloud or
  local. When it differs from the new one a line says so:
  `✓ <agent>: trustant replaced (was the cloud version: <url>)` / `(was: <command>)`.
- **Deregistering** (`-C`, `-D`, `-X`, `--clean`): removes `trustant` only when it is the local one; a cloud
  `trustant` is kept, with a line saying so.
- **List** (`-l`): a cloud `trustant` is `not registered (trustant is the cloud version: <url>)`.
- Usage text, `localNote`, `start.sh`/`start.ps1` report titles, `README.md`, `AGENTS.md`,
  `spec/22-mcpserver.md`, `spec/1-index.md`; tests in `cmd/trumcp/trumcp_test.go`.

Done as planned. A deregistration that only removed legacy names says `legacy entries removed`, not
`trustant removed`.
