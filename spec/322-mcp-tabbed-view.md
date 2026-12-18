# MCP: one tabbed (dockable) view for app, publish, data browsers and code

## Problem
Over MCP each view is a separate MCP App resource: `app_show` → `ui://trustant/app.html` (the app only), `app_publish` → `ui://trustant/publish.html`, `db_*`/`bucket_*` → `ui://trustant/<id>.html`. The user gets a different, isolated widget per call and cannot move between the app, its data and publishing.

## Goal
One MCP App view, the **workbench view** `ui://trustant/workbench.html`, with tabs:

**APP · PUBLISH · SQL · CACHE · VECTORDB · WEB · DATA · API · CODE**

Every view tool opens it with its own tab selected:

| Tool | Opens tab |
|---|---|
| `app_show` | APP |
| `app_publish` | PUBLISH |
| `db_postgres` / `db_redis` / `db_milvus` | SQL / CACHE / VECTORDB (PostgreSQL / Redis / Milvus) |
| `bucket_web` / `bucket_data` | WEB / DATA |
| `app_api` (new) | API: the functions (`action_list`), each called through `app_fetch` with key/value parameters — GET query string or POST JSON (values typed when they parse as JSON) — an optional sub-path and key/value headers; request preview and response (status, type, time, body). Also a tab of the workbench Chat panel, served by `/api/browse/{view/api,call}` for the panel's app |
| `app_code` (new) | CODE |

The separate publish view goes away (`ui://trustant/publish.html` is no longer registered); publishing happens in the PUBLISH tab. The apps view (`apps_list`) stays separate.

## Design
1. **Shell page** `main/mcpview-workbench.html` (+ bridge inlined, like the other views):
   - Tab strip (same look as the workbench Chat panel tabs: uppercase, azure underline on the active one).
   - Tab icons, drawn large over each title (strip and flat bar): App a window, Publish an upload arrow, SQL (PostgreSQL) a database, Cache (Redis) a lightning bolt, VectorDB (Milvus) AI sparkles, Web a globe, Data a bucket marked S3, API two opposite arrows, Code `</>`.
   **Reload.** A Reload button (↻ over "Reload") at the right of the tab strip, and at the right of the flat bar, loads the shown tab again: its frame is dropped and `view_page` called anew (flat mode: the page is written again), so a rebuilt app or a changed page shows without reopening the view.
   - Each tab is a child `<iframe sandbox="allow-scripts allow-forms allow-popups allow-downloads" srcdoc=…>`, created lazily on first open and kept alive (switching tabs keeps state: SQL typed, scroll, app route).
   - **Dockable**: a tab can be dragged onto the right or bottom half of the view to dock it in a second pane (split, draggable divider); dragging it back onto the strip, or its ⨯ in the pane header, undocks it. Layout kept in memory for the life of the view (the sandbox has no storage).
   - The initial tab comes from the tool result: every view tool adds `"view": "<tab>"` to its structuredContent; the shell reads it from `ui/notifications/tool-result` (fallback: APP).
2. **Shell as host (adapter)**: the shell plays the MCP Apps host for its children, as `web/js/viewhost.js` does in the workbench: it answers `ui/initialize` (passes the theme down, re-sends `host-context-changed`), relays `tools/call`, `ui/message` and `ui/open-link` to the real host through its own bridge, and maps `ui/request-display-mode` / size reports to the shell. The relay lives in the shell itself (its only user); `mcpview-bridge.js` only gains `TV.rpc` (raw request keeping the host's error code) and `TV.on` (notification listeners).
3. **Child pages**:
   - APP: the app bundle, fetched with the existing app-only `app_bundle` (placeholder while init is not ready / the build failed). The shim's live reload (`app_version`/`app_bundle`) and `app_fetch` work unchanged through the relay.
   - PUBLISH: `mcpview-publish.html` unchanged.
   - SQL…DATA: `mcpview-postgres/redis/milvus/bucket.html` unchanged.
   - CODE: new `mcpview-code.html` — file tree + viewer/editor of the current app over the existing `files_list`/`files_read`/`files_write`/`files_delete` tools (write deploys as today; read-only files shown read-only).
   - Pages come from a new app-only tool `view_page {id}` returning the rendered HTML (bridge inlined), so the shell resource stays small and each page loads only when its tab is first opened.
   - **Pages in pieces.** `view_page {id, offset}` and `app_bundle {offset}` return at most 64 KiB of the page (UTF-8 boundary) with `structuredContent {next, total, version}` (`next` 0 after the last piece; another `version` mid-way restarts). Without `offset`: the whole page. The shell and the shim's live reload always fetch in pieces: a 537 KB app page in one tool result left the APP tab blank in Claude Desktop. The tab shows "App initializing… n%".
   - **Load errors.** A tab whose page fails keeps its frame and shows the error with "Click the tab or Reload to try again"; a click on the tab or Reload loads it anew. (Before, the frame was dropped at once, leaving an empty pane.)
4. **Go side**:
   - `mcpview.go`: register `ui://trustant/workbench.html`, `view_page`, `app_api`, `app_code`; `viewMeta(mcpWorkbenchURI)` on `app_show`, `app_publish`, the five browser tools, `app_api` and `app_code`.
   - Remove the `publish.html` and the per-browser `ui://trustant/<id>.html` resources and `ui://trustant/app.html`; keep the tools' text results (so agents without MCP Apps still work). Resource subscribe/watch keyed on the workbench URI.
   - CSP of the shell: `mcpAppMeta()` (data:, blob:) — the children are `srcdoc`, no network origin.
5. **Workbench (`app.html`)**: unchanged.

## Risks / to verify first
- That Claude Desktop/Claude.ai allow a nested `srcdoc` iframe inside the MCP App sandbox (frame-src). Spike this first; fallback: one tab at a time rendered by replacing the shell document's content area (no state kept across tabs, no docking).
- Fullscreen: never asked for, neither by the shell nor by APP; the user chooses it in the host.
- Blank APP pane: the loading indicator ("App initializing…", progress bar, a Reload button in the middle) stays over the APP tab until the app's shim reports `trustant/shown` (something of the page takes room).

## Tests
- Go: every view tool's `_meta.ui.resourceUri` is the workbench URI and its result carries `view`; `view_page` serves each page with the bridge; `view_page`/`app_bundle` in pieces join to the whole page, a piece never cuts a UTF-8 rune; no model-visible tool takes a secret (existing test still passes); publish/app/browser resources are gone.
- `node --test`: shell relay (handshake, tools/call relay, tab from tool-result, dock/undock) with a stub DOM; a page in pieces is joined; a failed tab shows its error and a click loads it again.

## Docs
Update `spec/22-mcpserver.md` (§ views), `spec/23-browsers.md`, AGENTS.md MCP section, the server instructions text (db_*/app_publish/app_show now open tabs of one view).

## As implemented
- New: `main/mcpview.go`, `main/mcpview-workbench.html` (shell), `main/mcpview-code.html` (CODE tab), `main/mcpview-api.html` (API tab), `main/mcpview_test.go`, `tests/workbench-view.test.mjs`, `tests/api-view.test.mjs`.
- The tab comes from `hostContext.toolInfo.tool.name` in the handshake, then the first `ui/notifications/tool-result` (`structuredContent.view` / `_meta["trustant/view"]`); APP after 4 s without either.
- Docking: drag a tab to the right or bottom third; the dock header swaps (⇄), flips side (⟲) or undocks (✕). Iframes are positioned over the panes, never moved, so they never reload.
- Removed resources: `ui://trustant/app.html`, `publish.html`, `postgres|redis|milvus|web|data.html`. The bundle watcher subscribes/notifies on the workbench URI.
- Fallback built (flat mode): a hidden `srcdoc` probe must post back within 2 s, else each tab's page is written over the shell document with a tab bar on top, reusing the shell's handshake (`TV_PRESET`); the APP shim is stopped when its tab is left, the shell bridge re-attached (`TV.attach`). See spec/22-mcpserver.md §6a.
- A nested tab that sends no `ui/initialize` within 8 s also sends the view flat. The mode, its reason and the host's `sandbox.csp` are logged (`console.info`, `window.TRUSTANT_VIEW_MODE`, tab-strip tooltip).
- Still to do: check on a live Claude Desktop / claude.ai host which mode the view ends up in.
