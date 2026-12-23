# Env tab: the environment variables, editable, in the workbench tabs and in the MCP view

In the workbench the environment variables are a read-only modal (Config → Env);
to change one you leave the app for the app list's Env page, and the running
functions keep the old values until a redeploy. From an agent (MCP) they cannot
be seen or changed at all.

They become a tab, **Env**, right after Chat, editable, and saving redeploys the
app so every function gets the new values. The same tab is in the MCP workbench
view.

## Plan

**One view for both hosts** (`main/mcpview-env.html`, new)

- A single-file view like the API tab: a table Variable / Development /
  Production.
  - Fixed rows (`OPS_USER`, `OPS_PASSWORD`, `OPS_APIHOST`, `OPS_REPO`,
    `OPS_SKILLS`) are read-only; the value of `OPS_PASSWORD` is never sent to
    the view.
  - Imported rows (declared in `.env.dist`) are read-only and show their source;
    they are still re-pointed in Share → Import.
  - Every other row is editable: name (new rows only), development and
    production value; rows can be added and deleted.
  - **Save** is enabled when something changed; it saves, redeploys and reports
    the outcome. Reload discards the edits.

**Server** (`main/mcpenv.go`, new; `main/configure.go`, `main/browse.go`, `main/mcpview.go`, `main/mcpserver.go`)

- `handleGetAppConfig` / `handlePostAppConfig` are split into the handlers and
  two functions the tools call too; `/api/appconfig/<name>` does not change.
- App-only tools `env_get` and `env_save` (`vars`: name, dev_value, prod_value
  of the editable rows only). `env_save` keeps the fixed and imported rows as
  they are stored, validates names (`[A-Za-z_][A-Za-z0-9_]*`, no duplicates, no
  fixed, imported or service-runtime name) and applies the same rules as the
  Env page (a row needs a value). `.env` / `.env.production` are regenerated as
  today.
- Redeploy after a save:
  - **MCP**: `ops ide deploy --packages` as the current app (the deployer's
    lock and login), deploy records updated, the APP tab's bundle rebuilt. The
    result says what was deployed, or the error.
  - **Workbench**: the result carries `redeploy: true` and the page runs its
    existing full Redeploy (`/api/redeploy`: functions and dev server).
- Model-visible tool `app_env` opens the ENV tab; its result lists the variable
  **names** only, never a value (the secrets rule of the MCP entry point).
- `/api/browse/view/env`, `/api/browse/call` (`env_get`, `env_save`) and `env`
  in `/api/browse/status` serve the tab in the workbench.

**Tabs**

- Workbench (`main/web/app.html`): **Env** is the second Chat tab, after Chat.
  The read-only Env modal is removed; Config → Env opens the tab.
  `viewhost.js` tells the page when a view's tool call ends
  (`onToolResult`), which is how the redeploy is started.
- MCP workbench view (`main/mcpview-workbench.html`, `mcpViewTabs`): **Env** is
  the second tab, after App.
- The app list's Env page (`appconfig.html`) stays: it is where a variable is
  given a value before the first launch.

**Tests and docs**

- Go: `env_get` hides `OPS_PASSWORD`; `env_save` keeps fixed and imported rows,
  rejects bad and reserved names, writes the config; `app_env` returns no
  value; the tab list of the shell; `/api/browse/view/env` and the calls.
- `tests/`: `viewhost.js` reports tool results.
- `spec/3-app.md`, `spec/22-mcpserver.md`, `spec/23-browsers.md`,
  `spec/2a-config.md`, `AGENTS.md`.

## Verification

- `cd main && go test ./...` and `node --test tests/*.test.mjs`.
- In the VM: change a variable in the Env tab of a launched app, Save, and a
  function reading it returns the new value after the redeploy; the same from
  the ENV tab of the MCP view.

## Done

As planned. Notes:

- The model-visible `app_env` also lists the fixed names (`OPS_*`); still no
  value.
- A fixed row with no value at all (no repository, no production yet) is not
  stored by `env_save`: the save refuses a variable without a value.
- `shared_test.go` asserted that the workbench Env modal was read-only; it now
  asserts that `app.html` has no env table and that the tab locks imported rows.
- The APP bundle is rebuilt after a save only when its sources are newer than
  the last build (`refreshInBackground`), as after any change.
- Not checked in a browser or against a running cluster: the redeploy after a
  save and the look of the tab were not exercised, only the Go and node tests.
