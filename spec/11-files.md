# Files (read-only viewer)

Read-only browser for the files of the currently-launched application, so the
user can inspect what the assistant generated without leaving Trustant.

Backend code lives in `files.go`, frontend in the Files side panel of `app.html`.

The viewer never writes. There is no create, edit, rename, or delete path, and
that is what makes it safe to expose over the whole workbench.

# API

Both endpoints are `GET` only. Any other method returns 405. Each call
validates `<name>` against `namePattern`; an invalid
name is 400 and a missing workbench directory is 404.

## `GET /api/files/<name>`

Returns the file tree of `$WORKBENCH_DIR/<name>` as a flat list:

```json
{
  "files": [
    { "path": "src",         "dir": true,  "size": 0 },
    { "path": "src/App.tsx", "dir": false, "size": 517 },
    { "path": "package.json","dir": false, "size": 1234 }
  ],
  "truncated": false
}
```

`path` is always relative to the workbench root and slash-separated.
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
{ "path": "src/App.tsx", "content": "...", "size": 517, "binary": false }
```

- Files larger than 1 MB return 413. The viewer is for source files.
- Binary content — a NUL byte in the first 8 KB, or invalid UTF-8 — returns
  `"binary": true` with empty `content`, rather than dumping bytes into the
  browser.
- A missing file returns 404; a directory returns 400.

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

Clicking a file highlights its row and opens the **file window**
(`#fileWindow`), a centered modal (at most 56rem wide, 80% of the window high)
with the file path, a **Copy** button for the raw content, an **X** and the
scrollable content. Its background follows the workbench theme: white in light,
grey (`#222222`) with white text in dark. It closes with the X, Escape or a click
outside it.

**All content is inserted with `textContent`, never as HTML.** Markdown is shown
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
