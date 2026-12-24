# Start: recreate the missing accounts of the workbench apps, always a current app

Two things only happen today when something asks for them:

- the OpenWhisk account of an app is checked (and recreated from the workbench
  `.env`) only when that app is launched or becomes the MCP current app. After
  a cluster was rebuilt under a kept workbench, every other app has no account
  until someone launches it;
- the current app (`mcp.current_app`, `mcpapp` when none) is made sure of only
  by `/api/v1/init`, which `trumcp` posts on its first connection. A server
  nobody connected to has no current app.

Stacked on #362.

## Plan

**`main/startupapps.go`** (new), run once in the background when the server
starts, after the preflight, so it never delays the port:

1. `ensureWorkbenchAccounts()`: for every app that has a checkout in
   `$WORKBENCH_DIR` and still exists in the workspace, `ensureAppAccount`: when
   `ops util kubeget whiskuser/<app>` finds no account it is created with
   `ops admin adduser <app> <app>@n7s.co <OPS_PASSWORD of the workbench .env> --all`
   (the stored password when `.env` has none). An account that exists is left
   alone, apart from the password sync `ensureAppAccount` already does. It
   holds the runtime lifecycle lock, so an init or a launch never checks the
   same account at the same time. A failure is logged per app and never stops
   the others or the server.
2. `mcpInit.start()`: the init `trumcp` asks for, now also at start. It keeps
   the stored current app when it exists; otherwise it selects `mcpapp`,
   creating it from the default starter when missing, and persists it as
   `mcp.current_app`; then it logs the app in and prepares its checkout. Asking
   again (the `/api/v1/init` of `trumcp --up`) joins the running init.

Not done here: an account that exists but whose services were only partly
created (for example `milvus: false` in the `whiskuser` status) is not
repaired; that needs `ops admin deleteuser` and loses the app's data.

**Tests** (`main/startupapps_test.go`): the list holds only workbench
directories that are apps of the workspace; a failing account does not stop the
next one.

**Docs**: `spec/22-mcpserver.md`, `spec/4-launch.md`, `AGENTS.md`.

## Done

As planned, plus, on request: when the account exists and `OPS_PASSWORD` in the
workbench `.env` differs from the account's password, the `.env` files are
regenerated (in `ensureAppAccount`, so at launch and MCP init too, not only at
start). The account's password wins; it is never changed to match `.env`. `go test .` in `main/` passes. Not run against a cluster: the
account recreation and the start-time init are covered by the existing code
paths they call (`ensureAppAccount`, `mcpInit.start`), not by a live start.
