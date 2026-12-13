# Files (viewer and editor)

Browser for the files of the currently-launched application, so the user can
inspect, correct and delete what the assistant generated without leaving
Trustant.

Backend code lives in `files.go`, frontend in the Files side panel of `app.html`.

It edits and deletes existing files only: there is no create, no rename and no
operation on folders. The files Trustant manages are read-only (see below).

# API

The endpoint accepts `GET`, `PUT` and `DELETE`; any other method returns 405.
Each call validates `<name>` against `namePattern`; an invalid
name is 400 and a missing workbench directory is 404. `PUT` and `DELETE` go
through the session and CSRF checks like every other effectful `/api` call, and
report errors as `{"error": "..."}`.

## `GET /api/files/<name>`

Returns the file tree of `$WORKBENCH_DIR/<name>` as a flat list:

```json
{
  "files": [
    { "path": "src",         "dir": true,  "size": 0 },
    { "path": "src/App.tsx", "dir": false, "size": 517, "deletable": true },
    { "path": ".env",        "dir": false, "size": 1234 }
  ],
  "truncated": false
}
```

`path` is always relative to the workbench root and slash-separated.
`deletable` is present only on the files that `DELETE` accepts.
Entries are in tree order: each directory is followed by its own contents, and
within each directory subdirectories sort before files, both lexicographically.

The listing mirrors what `ls` shows in the workbench terminal: it is a live
walk of the disk on every call, so moved and deleted files disappear at once.
Every response (tree and file content) carries `Cache-Control: no-store`, and
the frontend fetches with `cache: 'no-store'`, so neither the browser nor a
proxy can serve a previous tree or a previous file version.

These directories are listed as entries but never descended into, because their
contents would swamp the listing: `node_modules`, `dist`, `build`,
`__pycache__`. `.git`, `.venv` and `.next` are in the same set but are hidden
anyway by the dotfile rule below.

Dot-prefixed entries are hidden except `.env`, `.env.production`, `.agents`,
and `.claude` — the last two so assistant-installed skills under
`.agents/skills/` stay visible. `.claude` is a symlink to `.agents`; the walk
does not follow symlinks, so it is listed as an entry but not descended into,
and its contents are reached through `.agents`.

The walk stops after 5000 entries and sets `"truncated": true`, so a runaway
tree cannot wedge the UI. An unreadable subdirectory is skipped rather than
failing the whole listing.

## `GET /api/files/<name>?path=<relpath>`

Returns one file:

```json
{ "path": "src/App.tsx", "content": "...", "size": 517, "binary": false, "hash": "<sha256>", "editable": true }
```

- Files larger than 1 MB return 413. The viewer is for source files.
- Binary content — a NUL byte in the first 8 KB, or invalid UTF-8 — returns
  `"binary": true` with empty `content`, rather than dumping bytes into the
  browser.
- A missing file returns 404; a directory returns 400.
- `hash` identifies the version read, for `PUT`. `editable` is false for managed
  files and for text that is not valid UTF-8, which a save would corrupt.

## `PUT /api/files/<name>?path=<relpath>`

Overwrites an existing text file with `{"content": "...", "hash": "<sha256>"}`
and returns `{"content", "hash"}` as written. The file keeps its mode.

- The assistant edits the same files, so `hash` must be the one the content was
  read with. If the file changed since, nothing is written and the answer is 409
  with the current `hash`; sending that one back overwrites the change knowingly.
- A missing file returns 404 (it is never created), a directory or a file that is
  not UTF-8 text 400, more than 1 MB 413, a managed file 403.
- `AGENTS.md` and `.gitignore` are saved with their Trustant-managed block
  restored, so the returned `content` can differ from the one sent.

A function changed under `packages/` is redeployed by the running
`ops ide devel` watcher, as for any other edit; this endpoint deploys nothing.

## `DELETE /api/files/<name>?path=<relpath>`

Deletes one file. A directory returns 400, a missing file 404, a managed file,
`AGENTS.md` or `.gitignore` 403. A symlink is removed itself; its target stays.

### Managed files

The list is the one of the MCP file tools (`mcpReadOnly` in `mcpserver.go`, see
[22-mcpserver.md](22-mcpserver.md)): `.git`, `.trustant`, `node_modules`,
`.mcp.json`, `.env`, `.env.production`, `.openserverless-contract.md`,
`CLAUDE.md`, `.claude`. Launch regenerates them, or the app's wiring depends on
them; the variables are edited in the Config menu. The check covers both the
requested path and the one it resolves to, so a link to `.env` is read-only too.

### Path containment

`<relpath>` must resolve to a location inside the workbench. Both of these are
rejected with a uniform 400 `Invalid path`:

1. **Lexical traversal** — the path is absolute, carries a volume name, or has
   any `..` element.
2. **Symlink escape** — after `filepath.EvalSymlinks` on both the workbench root
   and the target, the resolved target must still sit inside the resolved root.

The second check is the one that matters: the files being browsed are written by
the assistant, so a symlink pointing at `~/.ssh` or the host `.env` is a
plausible thing to find in a workbench, and without resolution it would read
straight through. A symlink that stays inside the workbench is allowed.

The error message is deliberately identical for every rejection, so responses
cannot be used to probe what exists outside the workbench.

# UI

The panel script is `main/web/js/files-panel.js`, a plain script loaded by
`app.html`; `tests/files-panel.test.mjs` runs it against a stub DOM.

The **Files** icon (folder) is the first button of the workbench's left rail
(see [3-app.md](3-app.md), issue #286). It toggles a **side panel**
(`#filesPanel`) between the rail and the workspace: the workspace shrinks to
make room instead of being covered. The panel is 340px wide (at most 40% of the
window) and has a header "Files — <app>" with a Refresh icon and an **X**
(`#filesCloseBtn`), then only the file tree, scrollable and as tall as the
panel. The tree is built from the flat list by splitting on `/`. Directories are
collapsible, marked `▾` when open and `▸` when collapsed; files are marked `○`,
as they have nothing to expand. Each level indents 12px. A truncated listing
shows a notice above the tree.

A deletable file shows a **trash** icon on hover or keyboard focus. It asks for
confirmation, deletes the file and reloads the tree.

Clicking a file highlights its row and opens the **file window**
(`#fileWindow`), a centered modal (at most 56rem wide, 80% of the window high)
with the file path, a **Copy** button, a **Save** button, an **X** and the
content in a text editor. Its background follows the workbench theme: white in
light, grey (`#222222`) with white text in dark. It closes with the X, Escape or
a click outside it, and asks first when there are unsaved changes.

- **Save** (also Ctrl/Cmd+S) is enabled only when the text changed. The window
  stays open and reports the result under its header. CRLF line endings are kept.
- When the file changed on disk since it was opened, Save asks before
  overwriting it. After a failed or refused save the text stays in the editor.
- **Tab** indents by two spaces; Shift+Tab moves the focus out of the editor.
- A file that is not `editable` opens read-only, with no Save button.
- A save or a delete refreshes the Changes badge.

**All content is inserted as text (the `value` of a textarea), never as HTML.** Markdown is shown
as its source rather than rendered: these files are written by the assistant, and
the workbench page shares an origin with the config and publish APIs, so
rendering assistant-authored markup would be an XSS vector against those
endpoints. Rendering may be reintroduced only alongside a real sanitizer.

Binary and oversize files show a plain message in place of content.

The tree is fetched each time the panel opens; there is no polling. The
**Refresh** icon re-fetches it for when the assistant has written new files
while the panel is open; it keeps the scroll position of the tree and drops the
collapsed state of directories that no longer exist. The file window reads its
file from the disk each time it opens. A response that arrives after the window
was closed, or after another file was opened, is discarded.

The panel is not a menu: it stays open while the user works in the workspace and
closes only through its X or the Files icon, which is active while it is open.
