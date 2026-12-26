# Files (viewer and editor)

Browser for the files of the currently-launched application, so the user can
inspect, correct, add and delete what the assistant generated without leaving
Trustant.

Backend code lives in `files.go`, frontend in the **Code** tab of the
Chat panel of `app.html`.

It creates empty files, edits files, and deletes files and folders; there is no
rename. The files Trustant manages are read-only (see below).

# API

The endpoint accepts `GET`, `POST`, `PUT` and `DELETE`; any other method returns 405.
Each call validates `<name>` against `namePattern`; an invalid
name is 400 and a missing workbench directory is 404. `POST`, `PUT` and
`DELETE` go through the session and CSRF checks like every other effectful `/api` call, and
report errors as `{"error": "..."}`.

## `GET /api/files/<name>`

Returns the file tree of `$WORKBENCH_DIR/<name>` as a flat list:

```json
{
  "files": [
    { "path": "src",         "dir": true,  "size": 0, "deletable": true },
    { "path": "src/App.tsx", "dir": false, "size": 517, "deletable": true },
    { "path": ".env",        "dir": false, "size": 1234 }
  ],
  "truncated": false
}
```

`path` is always relative to the workbench root and slash-separated.
`deletable` is present only on the files and folders that `DELETE`
accepts.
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

## `POST /api/files/<name>?path=<relpath>`

Creates an empty file, and the folders of its path that are missing. Returns
`{"path": "<cleaned path>"}`. There is no body.

- An existing file, folder or symlink (dangling too) is a 409: nothing is ever
  replaced.
- An empty name, a trailing `/`, a backslash, a control character, or a path that
  leaves the workbench, also through a symlinked folder, is a 400.
- A managed path, also when reached through a link to a managed folder, is a 403.

## `PUT /api/files/<name>?path=<relpath>`

Overwrites an existing text file with `{"content": "...", "hash": "<sha256>"}`
and returns `{"content", "hash"}` as written. The file keeps its mode.

- The assistant edits the same files, so `hash` must be the one the content was
  read with. If the file changed since, nothing is written and the answer is 409
  with the current `hash`; sending that one back overwrites the change knowingly.
- A missing file returns 404 (it is never created), a directory or a file that is
  not UTF-8 text 400, more than 1 MB 413, a managed file 403.
- `AGENTS.md` and `.gitignore` are saved with their Trustant-managed block
  restored, so the returned `content` can differ from the one sent. In `AGENTS.md`
  the block comes first: text written above it moves under "App-local notes",
  before the notes already there.

A function changed under `packages/` is redeployed by the running
`ops ide devel` watcher, as for any other edit; this endpoint deploys nothing.

## `DELETE /api/files/<name>?path=<relpath>[&dir=true]`

Deletes one file or, with `dir=true`, a folder with everything in it. A folder
without `dir=true`, or anything else with it, is a 409 and nothing is deleted: what
the caller listed was replaced since. A missing path returns 404; a managed one,
`AGENTS.md`, `.gitignore`, `.agents` (`.claude` links to it) or `.acp-data` 403;
the workbench root 400. A symlink is removed itself, also inside a deleted folder;
its target stays. Everything managed is at the root of the app, so no deletable
folder contains any of it.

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

The scripts are `main/web/js/code-tab.js` and `main/web/js/code-highlight.js`,
plain scripts loaded by `app.html`; `tests/code-tab.test.mjs` runs them against a
stub DOM.

**Code** (`#chatTab-code`) is the second tab of the Chat panel, after Chat (see
[3-app.md](3-app.md) "Chat tabs"). Its view (`#codeView`) holds, left to right:

1. a narrow bar (`#codeBar`) with the **Files** button (`#codeFilesBtn`), which
   closes and reopens the files, and the **Editor theme** button (`#codeThemeBtn`);
2. the **files** (`#codeFiles`), a third of the width at first;
3. a divider (`#codeDivider`) that resizes the two. It is not a `.wb-divider`:
   `layoutPanels()` removes all of those;
4. the **editor** (`#codeEditor`), the other two thirds.

The width share and whether the files are open are kept in
`localStorage['trustant.code']` as `{files, split}`. The files are never narrower
than 120px, nor the editor than 160px.

## Files

A header "Files — <app>" with **New file** (`#newFileBtn`) and **Refresh**, then
the file tree. The tree is built from the flat list by splitting on `/`.
Directories are collapsible, marked `▾` when open and `▸` when collapsed; files
are marked `○`, as they have nothing to expand. Each level indents 12px. A
truncated listing shows a notice above the tree.

On hover or keyboard focus, what is deletable shows a **trash** icon, and a
deletable folder also a **+** icon, which opens the New file window with the path
of the folder already typed. The trash asks for confirmation, deletes the file or
the folder, and reloads the tree; when the open file is gone with it, the editor
is emptied. `dir=true` is sent only when the question was about a folder, so what
became a folder, or stopped being one, meanwhile is kept, and an error under the
new tree says so.

**New file** opens a window (`#newFileModal`) with a field for the name and
extension, or a path (`src/utils.ts`). Create (or Enter) makes the empty file,
unfolds its folders and opens it. An error is shown in the window, which stays
open. A created file that the listing hides (most dotfiles) is opened with a note
saying so.

## Editor

Clicking a file highlights its row and opens it: its path, a dot while there are
unsaved changes, **Copy** and **Save**, the line numbers and the text. Opening
another file asks first when there are unsaved changes; so does leaving the page.
Switching tab keeps them.

- **Save** (also Ctrl/Cmd+S) is enabled only when the text changed. The result is
  reported under the header. CRLF line endings are kept.
- When the file changed on disk since it was opened, Save asks before
  overwriting it. After a failed or refused save the text stays in the editor.
- **Tab** inserts the indentation the file already uses (a tab, or 2, 4 or 8
  spaces); always a tab in Makefiles and Go. A file with none gets two spaces,
  four in Python. Shift+Tab moves the focus out of the editor.
- A file that is not `editable` opens read-only, with no Save button.
- A save, a creation or a delete refreshes the Changes badge.

Binary and oversize files show a plain message in place of content.

The tree and the open file are read again each time the tab is shown, after a
Revert or an Upload, and with **Refresh**; there is no polling. The tree keeps its
scroll position and drops the collapsed state of directories that no longer exist.
The open file keeps caret and scroll, and is left alone when it has unsaved
changes. A response that arrives after another file was opened is discarded.

## Syntax colours

The editor is a textarea with transparent text over a coloured copy of its lines
(`#codeColors`) in the same font metrics; only the visible lines are in the DOM.
`CodeHighlight.lines(text, path)` is our own small lexer, with no dependency: it
picks the language from the extension (JS/TS/JSX, Python, Go and C-like, HTML and
other markup, CSS, JSON, YAML, TOML/INI, shell, SQL, Markdown) and leaves others,
and files above 300,000 characters, uncoloured. It may colour a token wrongly but
never changes the text. Its lookaheads are bounded, so a long line stays fast.

**All content is inserted as text (the `value` of the textarea and `textContent`),
never as HTML.** Markdown is shown as its source rather than rendered: these files
are written by the assistant, and the workbench page shares an origin with the
config and publish APIs, so rendering assistant-authored markup would be an XSS
vector against those endpoints. Rendering may be reintroduced only alongside a
real sanitizer.

## Themes

The Code tab, files and editor, has its own colours, independent of the
workbench's light/dark button. **Editor theme** opens a window
(`#codeThemeModal`) with one card per theme, drawn in its colours. Clicking a card
only marks it; **Save** applies it, stores it in
`localStorage['trustant-code-theme']` and closes the window. The X, Escape or a
click outside close it with nothing changed.

| Id | Name | Inspired by |
|---|---|---|
| `basic-light` (default) | Basic Light | the workbench in light mode |
| `basic-dark` | Basic Dark | the workbench in dark mode |
| `usualalteration` | Usualalteration | `usualalteration/usualalteration-vscode-theme` |
| `hack-the-box` | Hack The Box | the Hack The Box VS Code theme |
| `monokai-dark` | Monokai Dark | Monokai, on a darker background |
| `quiet-light` | Quiet Light | VS Code's Quiet Light |
| `solarized-light` | Solarized Light | VS Code's Solarized Light |

A theme is a `[data-code-theme="<id>"]` block of `--ct-*` variables in
`trustant-ui.css` plus an entry of `CODE_THEMES` in `code-tab.js`. Some colours
are darker or lighter than the originals, for legibility. The New file and theme
windows (`.code-dialog`) follow the workbench theme.
