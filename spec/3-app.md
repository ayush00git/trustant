This file describe the code for the application page, put the code in `app.html`

# Application

This page shows the current application, reading the cookies LEFT, RIGHT, NAME
and DEVICE.

## Layout

Issue #286 replaced the top toolbar with two icon sidebars around a panel
workspace:

```
┌──────────────────────────────────────────────────────────┬───┐
│ #topStrip: logo · app name             Credits · Top-up  │rgt│
├────┬──────────────┬──────────────────────────────────────┤rail│
│left│ #workspace: panels side by side                     │   │
│rail│ Chat (tabs: Chat · Code · Redis · …)         │ App  │   │
│    ├─────────────────────────────────────────────────────┤   │
│    │ #terminalPane (when open)                           │   │
├────┴─────────────────────────────────────────────────────┤   │
│ #bottomStrip                                             │   │
└──────────────────────────────────────────────────────────┴───┘
```

The right rail runs the full height of the window. Beside it, `#frameMain`
stacks the top strip, the row of left rail and workspace, and the
bottom strip; `#frame` holds the two. All four bars are white with no border,
so they read as one frame around the workspace. The top strip does not use the
shared `.nu-topbar` style (off-white with a bottom rule) of the other pages.

- **Top strip** (`#topStrip`, 2.75rem): the Trustant logo, the app name, and,
  only when `provider == "trustant"`, the **Credits box** and **Top-up** button
  (see "Credits" below). It holds no other control.
- **Left rail** (`#leftRail`): tools, configuration and panel management.
- **Right rail** (`#rightRail`): navigation, changes and preview controls.
- **Bottom strip** (`#bottomStrip`, 2.75rem like the top strip): white and
  empty; it closes the frame.
- **Workspace** (`#workspace`): the panels chosen in the Panels menu (Chat,
  whose tabs also hold the code and the data browsers, and App), with the
  optional terminal pane below them (`#workbenchBody` is the column holding
  both).

## Sidebars

Both rails are white, 3rem wide, fixed in the layout (they never cover the
workspace), with no border: they meet the workspace directly. Their buttons (`.nu-rail-btn`) are
**icon-only**: inline Heroicons-v1 outline SVGs that inherit the button colour.
There are no text labels. Each button's name is a CSS tooltip, from its
`data-tip` attribute, shown beside the rail towards the workspace after a short
hover delay, and its `aria-label`.

- **Hover**: soft control background. **Active** (`.is-active`, brand tint): a
  toggled control (Terminal, the current device) or the button whose
  fly-out menu is open. The menu case is CSS (`:has()` on the menu's `hidden`
  class), so the tutorial opening a menu lights its button too.
- **Disabled**: dimmed, `not-allowed` cursor.
- Below 560px of viewport height the buttons shrink and the gaps close, so both
  rails still fit.

Left rail, top to bottom:

| Icon | Id | Kind | Action |
|---|---|---|---|
| Columns | `#panelsBtn` | menu `#panelsMenu` | adds and removes workspace panels — see "Panels" |
| Terminal | `#terminalBtn` | toggle | opens the terminal at the bottom — see "Terminal" |
| Gear | `#configBtn` | menu `#configMenu` | Env, Skills, AGENTS.md — see "Config Menu" |
| Lightning | `#utilsBtn` | menu `#utilsMenu` | Redeploy, Clean, Debug, Upload — see "Utils Menu" |
| Book | `#tutorialBtn` | menu `#tutorialMenu` | the guided tutorials — see "Tutorial Menu" |

Right rail, top to bottom:

| Icon | Id | Kind | Action |
|---|---|---|---|
| Arrow left | `#backBtn` | action | "Back" |
| File with plus | `#changesBtn` | menu `#changesMenu` | count badge; Commit and Revert — see "Changes" |
| Monitor, tablet, phone, arrows | `#deviceToggle` (`#devDesktop`, `#devTablet`, `#devMobile`, `#devResponsive`) | toggle group | "Device Preview" |
| Map | `#routeBtn` | action | the Route & Query popup — see "Query & Route" |
| Circular arrow | `#reloadBtn` | action | "Reload"; Shift+click redeploys |

Menus fly out beside their button (to the right on the left rail, to the left on
the right rail) and use the shared dropdown styling. One is open at a time:
opening one closes the others. A menu closes when an item is chosen, on a click
outside, and on Escape. Menus never behave like panels. The files of the app are not on the rail: they are
in the Code tab of the Chat panel — see "Files".

Device, Route and Reload act on the App preview, so they are disabled while the
App panel is closed. Reload is also disabled while a redeploy or clean is
running.

## Panels

The Panels menu lists, as checkable items (`#panelsItem-<id>`, a check mark when
on):

- **Chat**: the TruACP assistant (`#chatPanel` holding `#leftFrame`).
- **App**: the running application preview (`#appPanel` holding `#rightPane`,
  `#deviceStage`, `#rightFrame`).

Clicking an item turns its panel on or off and the workspace updates at once;
the menu stays open so several panels can be toggled. Each panel exists at most
once. The order in the workspace is the order of the menu.

- **State** is kept in `localStorage['trustant.panels']` as
  `{on: {<id>: bool}, size: {<id>: weight}, tab: <chat tab id>}`. The default
  is Chat and App on at equal widths, on the Chat tab. On first load the
  pre-#286 key `trustant.sidebarHidden` is migrated (`'1'` starts with Chat
  off) and removed; `on`/`size` entries of the browsers (panels before they
  became Chat tabs) are dropped.
- **Never move an iframe.** Moving or re-inserting an iframe in the DOM reloads
  it, which would lose the assistant's session and the preview's state. So
  panels are ordered with CSS `order`, and Chat and App are only ever hidden
  with the `hidden` class, never removed.
- **Sizes.** Each visible panel is `flex: <weight> 1 0`. A divider
  (`.wb-divider`) sits between each pair of adjacent visible panels; dragging it
  resizes only those two and saves their weights. While dragging, every
  workspace iframe gets `pointer-events: none`, or the iframe under the cursor
  swallows the mouse moves; the terminal divider shares this.
- **Minimum widths.** The chat cannot be narrower than the width its header
  needs: TruACP posts `{type: "trustant-chat-min-width", px}` (the width at
  which its dropdowns reach their minimum; the header never wraps), and the host
  applies it as `#chatPanel`'s `min-width` (default 100px until a value
  arrives). Every other panel keeps a 160px floor.
- With every panel off the workspace says "No panels are open. Add one from
  Panels in the left sidebar."
- `window.TrustantPanels = {set(id, on), isOn(id)}` lets the tutorial turn the
  Chat panel back on (spec/16-tutorial.md); `set('chat', true)` also selects
  the Chat tab. Turning Chat on from the Panels menu keeps the tab the user
  was on.

## Chat tabs

The Chat panel starts with a tab strip (`#chatTabs`, `.wb-tabs`, one
`#chatTab-<id>` button each), in the order of the MCP workbench view: **Chat**,
**API** — the app's functions called with parameters, a sub-path and headers
(the API tab of [22-mcpserver.md](22-mcpserver.md) §6a, served like a browser) —
then **SQL** (PostgreSQL), **Cache** (Redis), **VectorDB** (Milvus), **Web** and
**Data**, the data browsers of [23-browsers.md](23-browsers.md), and **Code**, the
files and the editor of [11-files.md](11-files.md). Each tab shows a 14px icon
left of its label, the same icons as the MCP workbench view (a speech bubble
for Chat).
The strip wears the chat header's colour in the workbench theme (see
"Theme"): white with black labels (`#191919`) in light, `#222222` with white
labels in dark, with a 1px rule under it. The active tab is underlined in the
theme's azure (`#0369a1` light, `#38bdf8` dark), and a hovered tab turns
azure; inactive tabs are dimmed. It
does not follow `prefers-color-scheme`. Below it, `#chatBody` holds `#leftFrame`, `#codeView` and the browser views. Clicking a tab
shows that view in place of the chat; clicking **Chat** goes back to the
assistant. The active tab is underlined and saved as `tab` in
`localStorage['trustant.panels']`.

- The chat frame is only ever hidden (`hidden` class) while another tab is
  active, so the assistant session keeps running.
- A browser view (`#browser-<id>`, `.wb-tab-view`) is mounted with
  `TrustantViewHost.mount` the first time its tab is picked, and then kept,
  hidden, so returning to it finds the same state.
- A browser whose service is not configured (`GET /api/browse/status`) has its
  tab disabled, with the reason as its tooltip; if it was the saved tab, the
  Chat tab is shown. Until the status answers, browser tabs are disabled
  ("Checking the service…"), so a saved browser tab never mounts a view whose
  service may be gone; a failed status check leaves them enabled.
- The browser frame's own background follows the theme (`#fff` / `#1c1c1c`),
  so a view loading in dark mode does not flash white.
- Panel state is saved in `localStorage` inside a `try`: a storage failure
  (private mode, full quota) never stops the layout from updating.
- The strip scrolls sideways when the panel is narrow.

# Config Menu

The **Config** menu (gear) groups, in this order:

1. **Env** (gear icon) — opens the read-only environment-variables modal described in "Env (Read-only)".
2. **Skills** (book icon) — opens the Skills modal described in "Skills" ([7-skills.md](7-skills.md)).
3. **AGENTS.md** (brain icon) — opens the AGENTS.md editor described in "AGENTS.md".

# Utils Menu

The **Utils** menu (lightning bolt) holds the actions run on the application
itself, in this order:

1. **Redeploy** (rocket icon) — always enabled.
2. **Clean** (sparkles icon) — always enabled; see "Clean" below.
3. **Debug** (log icon) — always enabled.
4. **Upload** (upload-arrow icon) — always enabled.

Redeploy stays in this menu deliberately: the rail reaches it otherwise only
through the Shift modifier on Reload, so the menu entry is the discoverable,
no-modifier path to it. Reload has its own rail button, and Revert lives with Commit under Changes.

Each item triggers the same behavior documented in the "Redeploy", "Clean",
"Debug", and "Upload" sections of this file.

## Theme

The workbench has a **light** (default) and a **dark** mode. Their accents are
one harmonic palette of **azure**, **blue**, **yellow** and **orange**;
**red** is kept for errors and destructive actions only. **Azure is the main
colour**: hovered icons, clicked/active icons, buttons, focus rings, the active
tab, and the chat's provider/model pickers on hover and focus. The **theme** button (`#themeBtn`, moon in light, sun in
dark, tooltip "Dark mode" / "Light mode", `aria-pressed` in dark) is the last
button of the left rail, right after the Tutorial icon.

- **State**: `data-theme="light|dark"` on `<html>`, saved in `localStorage` as
  `trustant-theme` and in a `trustant-theme` cookie (path `/`, one year). The
  cookie is the fallback when `localStorage` has no value (another port of the
  same host, storage blocked), so leaving the workbench and coming back keeps
  the choice. An inline script in `<head>` sets it before the first
  paint, so the page never flashes the other theme.
- **Scope**: the colours are in `trustant-ui.css` ("Workbench theme"). Dark
  mode redefines the `--nu-*` tokens only inside the frame bars (`#topStrip`,
  `#bottomStrip`, both `.nu-rail`), the windows of the Code tab (`.code-dialog`) and
  `#workbenchBody`, so the rules there recolour themselves; the other modals and
  pages are unchanged.
  The terminal stays black, and the Code tab has its own themes
  ([11-files.md](11-files.md) "Themes"), which this button does not change.
- **Light**: as before, except that the chat, its tab strip and the browsers
  are white with black text. Accents use the light palette: a hovered rail
  icon turns azure `#0369a1`; the active one is azure on an azure tint
  `#e0f2fe`; the focus ring, the divider hover and the Top-up hover are azure;
  the Changes badge is azure `#0ea5e9` when clean and orange `#f28c28` with
  changes (dark text).
- **Dark**: the logo becomes the white mark `trustant-logo-dark.png` (CSS
  swaps `.wb-logo-light` / `.wb-logo-dark`), the app name is white, and the four
  bars are `#222222` with white icons and text (rules
  `#363636`, muted `#b3b3b3`). Behind the panels the workspace is `#1c1c1c`.
  Hovered icons turn azure `#38bdf8`, the active one is azure on an azure
  tint; the Changes badge is azure `#38bdf8` clean, orange `#ff9a3c` changed.

| Role | Light | Dark |
|---|---|---|
| Bars | `#ffffff` | `#222222` |
| Chat, tabs, browsers | `#ffffff` | `#1c1c1c` (chat header and tabs `#222222`) |
| Text / muted | `#191919` / `#555555` | `#ffffff` / `#b3b3b3` |
| Rules | `#e5e5e5` | `#363636` |
| Main: hover, active, buttons, focus (azure) | `#0284c7` fill with white text (`#0ea5e9` in the bars), `#0369a1` as text, tint `#e0f2fe` | `#38bdf8` fill with dark text, tint 16% |
| Info, notebook (blue) | `#1d4ed8` | `#6b9bff` (fills `#3b6fe0`) |
| Completed in the chat: tool status, copied, finished steps (teal green) | `#0f766e` | `#2dd4bf` |
| Changes to commit (orange) | `#f28c28` | `#ff9a3c` |
| Warning, running (yellow) | `#b88600` | `#ffc94d` |
| Error, danger (red) | `#d32f2f` | `#ff5c5c` |

**Chat.** TruACP is another origin and themes itself
(trustant-acp `web/theme-bridge.ts`). The iframe loads `<truacp>/?theme=<mode>`
for its first paint, gets `{type: "trustant-theme", theme}` on load and on
every toggle (posted to its origin), and its element's `color-scheme` is set to
the mode, so even its `prefers-color-scheme` agrees. The open menus of its agent,
model and thinking pickers follow the theme too (`web/HeaderSelect.tsx`, #334).

**Browsers.** `TrustantViewHost.setTheme(mode)` gives the theme to every view
as MCP Apps `hostContext.theme` (see [23-browsers.md](23-browsers.md)).

## Tooltips

Every menu entry whose name is not self-explanatory has a `title` that **explains
what it does**, rather than repeating its label. The destructive entries (Revert,
Clean) say so plainly, so hovering warns before the click rather than the modal
warning after it.

# Tutorial Menu

The **Tutorial** menu (book) offers the three guided tutorials: **Templates**,
**Menus** and **Sidebars**. Selecting one starts the spotlight walkthrough
described in [16-tutorial.md](16-tutorial.md).

The Templates tutorial points at controls inside the Chat iframe, so it needs
that panel visible. When the Chat panel is closed, the tutorial turns it back on
through `window.TrustantPanels`; on a page without that hook it spotlights the
Panels button and continues once the assistant is back. This is why
`panelsBtn`, `leftFrame` and `TrustantPanels` are part of the tutorial's page
contract.

# Visual system

The workbench chrome, menus, modals, and rail controls use the shared
Nuvolaris-style Trustant visual system defined in
[1-applist.md](1-applist.md) under "Shared Trustant visual system" and loaded
from `web/trustant-ui.css` (which also holds the `.nu-rail*`, `.wb-panel*` and
`.wb-divider` rules). Dialogs, the environment viewer and read-only skills view,
memory editor shell, top-up iframe shell, route/query popup, and
git/upload/revert/skills result boxes use the shared modal, input, table,
button, and code-output primitives.

TruACP owns its own working directory and ACP sessions, so the left iframe
always loads the runtime root — no directory or session segment is appended.

They will show:
- to the left: `<LEFT>/`
- to the right: `<RIGHT><ROUTE>#<ROUTE>` where `<ROUTE>` is the value of the ROUTE cookie (defaults to "/")

# Changes

On page load and every 10 seconds, invoke `GET /api/git/status/<name>` where `<name>` is read from the NAME cookie.

The API returns:
```
{ "changed": N, "added": N, "deleted": N, "clean": true/false }
```

The **Changes** icon (`#changesBtn`, file with a plus) carries what the old
status pill showed. Its badge (`#changesCount`) uses the same colours:

- clean: a small green dot (`bg-green-500`), no number; tooltip "No changes".
- otherwise: an orange badge (`bg-orange-500`) with the number of files
  changed + added + deleted (`99+` above 99); the tooltip and `aria-label`
  carry the summary, e.g. "3 changed, 1 added, 2 deleted".

Clicking the icon opens the Changes menu:

1. **Commit** (`#saveBtn`, checkmark) — see "Save". Disabled when clean.
2. **Revert** (`#changesRevert`, undo arrow) — see "Revert". Disabled when clean.

# Save

The **Commit** entry of the Changes menu is disabled when the git status is
clean. It opens the **Commit Changes** dialog, which has an optional multi-line
**Comment (shown on GitHub)** field (empty on open, focused, max 2000 chars,
Ctrl/Cmd+Enter commits); its text is sent as `message` and becomes the commit
message (see [5-git.md](5-git.md)). On confirm invoke

POST /api/git/save with

`{
    "name": <current app>,
    "message": <comment>
}`

Show a waiting indicator until the API responds.
Return the result if ok or fail and a Continue button.
After a successful save, refresh the git status.

# Back

Clicking on the button back will:
- First, invoke `GET /api/git/status/<name>` to check for uncommitted changes
- If the status is not clean, show a warning modal headed "Uncommitted Changes":
  "You have uncommitted changes. The workbench is temporary: if the application
  is restarted, uncommitted work is permanently lost. Committing is the only way
  to keep it."
  with buttons "Go back anyway" and "Cancel"

  Going back is not itself destructive — it only stops the subprocesses. The
  loss happens on restart, because the workbench does not survive one (see
  [4-launch.md](4-launch.md)). The modal warns about that risk, not about the
  navigation.
- If the user clicks "Cancel", do nothing (stay on page)
- If the user clicks "Go back anyway" or the status was clean:
  - invoke the DELETE /api/launch to stop running subprocess
  - navigate to applist.html

# Env (Read-only)

The **Env** entry of the Config menu opens a modal showing the
environment variables the launched app received. It is a **viewer, not an
editor**.

Editing lives in the app list's **Env** action
([appconfig.html](../main/web/appconfig.html)). The values can come from the
workspace-wide shared pool (see [18-shared.md](18-shared.md)), and a second
editor here would be a second place to get them wrong; the pool itself is edited
on the Configure page and through each app's **Share** button, neither of which
this modal can reach.

The modal fetches `GET /api/appconfig/<name>` and renders a table with columns:
VARIABLE, Development, Production, Actions.

- Every cell renders as static text and the Actions column is empty. This is the
  table-level `readOnly` option on `EnvTable`, distinct from the per-row
  `readonly` flag the editable hosts use for the server-supplied `OPS_*` keys.
  With it set, `add()`, `save()`, `importEnvText()` and `applyPredefined()` are
  inert, so a stray caller cannot mutate a table the user cannot see is editable.
- The footer carries **Close** alone: no Add Variable, no Save.
- There are no unsaved changes to confirm on close.

## Missing variables

When the modal is opened for missing variables, empty Development cells are
flagged and a banner reads "N required variables have no value. Fill them in
from the app list's Env action." (singular "1 required variable has no value").
The banner is informational: the fix is made in the app list's editor, not here.

The blocked-launch flow itself does **not** live here — it belongs to the page
that owns the launch. [applist.html](../main/web/applist.html) renders the same
editor in place of the launch modal and resumes the launch on Save, in one
step (see [4-launch.md](4-launch.md)). This modal is the ordinary per-app
editor, reachable any time from the Config menu.

## Shared implementation

The render/edit/save logic lives in
[web/js/envtable.js](../main/web/js/envtable.js) and is shared with
[appconfig.html](../main/web/appconfig.html) and
[applist.html](../main/web/applist.html), so the hosts cannot drift apart. The module
owns the table; each host page supplies its own element ids and buttons. This
modal passes `readOnly: true`; the app-list editor adds **Add from shared**, and
the blocked-launch flow adds the missing-variable banner and resumes the launch
on Save.

The modal can be closed with the X button, Escape key, or clicking the backdrop.

# Files

The files of the application are in the **Code** tab of the Chat panel
(`#codeView`), right after Chat: the file tree on the left, the editor on the
right, so the user can inspect, edit, add and delete what the assistant generated
without leaving Trustant. The files managed by Trustant are read-only. A bar at
the left of the tab closes and reopens the files and opens the window that chooses
the editor's theme.

File content is always inserted as text, never as HTML — markdown is shown as
its source. See [11-files.md](11-files.md) for the layout, the themes, the endpoint
contract, the path containment rules, the size and binary limits, and the
reasoning behind not rendering assistant-authored markup.

# AGENTS.md

The **AGENTS.md** entry of the Config menu carries a brain icon. The menu
entry and the modal heading both read "AGENTS.md" — the file is what the user is
editing, so it is what the interface names.

Clicking it will show the text editor codejar allowing to edit the file AGENTS.md with a popup centered and the buttons save and cancel

Create the file AGENTS.md if it is not there and add to git when creating.

# Revert

The **Revert** entry of the Changes menu is disabled when there are no uncommitted changes (same condition as Commit).

When selected, ask for confirmation: "Are you sure you want to revert all uncommitted changes?".

If confirmed, execute `POST /api/git` with body:

```
{
  "name": <current app>,
  "cmd":  "checkout ."
}
```

The backend handles `checkout .` by also running `git clean -fd` to remove untracked files.

Show ok or error result. After a successful revert, refresh the git status.

# Upload

The **Upload** entry of the Utils menu lets the user select a file to upload and then invokes `POST /api/upload`, passing the current `<name>` and the uploaded file.

It expects the backend to return a full path name; show the uploaded file in a popup allowing the user to copy the filename to the clipboard before closing.

# Query & Route

The Route button on the right rail (map icon) shows "Route: <route>" as its tooltip and in its `aria-label`, where `<route>` is the current value of the ROUTE cookie (defaults to "/").

When clicked, show a single combined popup titled "Route & Query" that lets the user edit both the route and the query string in one place:

- A text input labelled **Route**, pre-filled with the current ROUTE cookie value (defaults to "/").
- A list of **Query Parameters** as key/value pairs, pre-populated from the current QUERY cookie. The user can add new pairs (an "Add parameter" button) and remove existing ones (a × button on each row).
- Buttons "OK" and "Cancel".

If the user confirms (OK):
- Set the cookie `ROUTE` to the new route value.
- Set the cookie `QUERY` as the URL-encoded query string of the key/value pairs (skip rows whose key is empty).
- Update the Route button tooltip to show the new route.
- Reload the right iframe using `<RIGHT><new_route>?<query>#<new_route>` as the URL (omit the `?<query>` segment if the query string is empty).

If the user cancels, the cookies and iframe are left unchanged.

# Device Preview

The right iframe shows the user's running application. So the user can check how
that application behaves at tablet and phone widths without leaving the
workbench, the right iframe lives inside a **preview pane** that can constrain it
to a device viewport.

Four icon-only buttons on the right rail, between Changes and Route, pick the
device: Computer (monitor), Tablet, Phone and Responsive, with tooltips and `aria-label`s.
The active one is marked `.is-active`. They are disabled while the App panel is
closed.

| Mode | Viewport |
|---|---|
| Desktop | fills the pane (no device frame) |
| Tablet | 820 × 1180 |
| Mobile | 390 × 844 |
| Responsive | any size, 200–4000 px per side |

In Desktop mode the iframe fills the pane exactly as before: no frame, no
backdrop, no transform.

In Tablet, Mobile and Responsive mode the iframe is laid out at the device's true pixel size
and centered in the pane. If it does not fit, it is **scaled down** with a CSS
`transform: scale(...)` so the whole device frame is always visible; the scale is
clamped at 1 so the frame is never enlarged past 1:1. The frame gets a thin
border, a small radius and a soft shadow, and the surrounding pane gets a muted
backdrop so the device reads as a device.

Scaling must be applied to the frame's transform only, never to its layout width.
The iframe therefore still reports the true device width to the previewed
application, so that application's own CSS media queries fire exactly as they
would on the real device. This is the point of the feature.

The scale is recomputed whenever the pane's box changes — window resize,
a panel divider drag, a panel turned on or off, and the
terminal pane opening or being resized.

## Responsive mode

`#deviceBar`, a toolbar above the frame, is shown only in this mode:

- a device list: Responsive (custom size), iPhone SE 375 × 667, iPhone Pro Max
  440 × 956, Pixel 412 × 915, Galaxy 360 × 780, iPad Mini 744 × 1133, iPad Pro
  1024 × 1366, Laptop 1440 × 900;
- width and height fields: out-of-range values are clamped, invalid ones ignored;
- Rotate, which swaps the sides and keeps the device;
- the current zoom.

Handles on the right edge, the bottom edge and the corner resize the frame live.
The frame stays centered, so it grows on both sides; once it fills the pane it
keeps growing in pixels and is scaled down. Dragging or typing a size switches
the list to Responsive; picking Responsive keeps the current size.

The size and device are stored in `localStorage` (`trustant.deviceSize`); the
first time the size is 640 × 800. The sizing logic is `js/device-preview.js`,
tested by `tests/device-preview.test.mjs`. Only the viewport size is simulated,
not touch, user agent or pixel ratio.

## Persistence

The chosen mode is stored in the `DEVICE` cookie (`desktop`, `tablet`, `mobile`
or `responsive`) and restored on page load. A missing or unrecognized value falls back
to `desktop`.

The device frame applies to whatever the right iframe is currently showing,
including the redeploy progress and result pages injected via `srcdoc`.

# Terminal

The **Terminal** icon on the left rail toggles a shell pane at the bottom of the
workspace. Full contract in [12-terminal.md](12-terminal.md).

- `#workbenchBody` is a vertical column: the panel row on top, then a horizontal
  divider and the terminal pane below. Opening the terminal shrinks the panels;
  none is replaced.
- The pane runs xterm.js in a `<div>`, connected to `/api/terminal/<name>` — a
  real PTY-backed shell in the app's workbench directory.
- The pane is resizable by dragging its divider (workspace iframes go inert
  meanwhile), and its height persists in `localStorage`. Visibility does
  **not** persist: closing the pane terminates the shell.
- The icon is active (`.is-active`, `aria-pressed`) while the pane is open.

# Reload

The **Reload** icon (circular arrow) is the last button of the right rail, next
to the preview controls it acts on.

A plain click reloads the App preview iframe only. **Shift+click** upgrades it
to a full Redeploy. Its tooltip is "Reload (Shift: redeploy)".

Because a modifier-only action is invisible, the button previews what it will
do: while Shift is held the icon swaps to the Redeploy rocket and the tooltip to
"Redeploy". The Shift state is tracked with `keydown`/`keyup` on the window plus
a `blur` reset, so the preview does not stick when the user leaves the page with
Shift down.

Redeploy is also reachable from the Utils menu without any modifier — see
"Utils Menu" above.

Reloading must clear the iframe's `srcdoc` attribute before assigning `src`.
Redeploy and Clean park a status page in `srcdoc`, and `srcdoc` takes precedence
over `src` — without removing it the assignment is silently ignored and the stale
status panel stays on screen, so Reload appears dead after either operation. The
same clear applies wherever the right iframe is repointed, including the Route &
Query popup.

Reloading only refreshes the right preview iframe — no server call, no progress
modal, no busy state, since it is a single `src` assignment. It rebuilds the src
from `<RIGHT><ROUTE>?<QUERY>&_t=<now>#<ROUTE>`, preserving the current route and
query and cache-busting the result. It is the cheap refresh for the common case
where Vite has already hot-rebuilt.

The entry point is the rail **Reload** button, on a plain click; Redeploy's
completion page and the Route & Query popup reuse the same implementation.

A reload cannot recover a stopped preview — after a Clean the dev server is
genuinely down and only a Redeploy brings it back.

# Redeploy

Redeploy triggers a server-side redeploy cycle. It has three entry points:

- the **Redeploy** entry in the Utils menu
- **Shift+click** on the rail Reload button
- the **Redeploy** button in the stopped-preview placeholder shown after a Clean

While a redeploy is in flight, **both** the Utils button and the rail Reload
button are disabled, and both are restored on the SSE `error` and `done` events.
Clean applies the same two-button guard for its duration. Disabling only one of
them would leave the other entry point live and allow a second concurrent run.

When triggered:

- Replace the right iframe content with a spinner and status message "Redeploying..."
- Open an EventSource to `GET /api/redeploy?name=<NAME>`
- The API streams SSE events (`event: status`) updating the iframe status text as each step progresses:
  - Terminating ops ide devel
  - Waiting for port 5173 to be free
  - Deploying actions (ops ide deploy)
  - Getting action list (ops action list)
  - Starting dev server (ops ide devel --fast)
  - Waiting for dev server to be ready (HTTP HEAD check)
- On `event: done`, show "Redeploy complete", the action list in a code block, and an OK link pointing to `<RIGHT><ROUTE>?<QUERY>#<ROUTE>`
- On `event: error`, stop the spinner and show the error in red

# Clean

The **Clean** entry of the Utils menu removes the local build artifacts of the
current application by running `ops ide clean` — and nothing else. It does **not**
redeploy. `ops ide clean` stops the devel watcher and removes any generated build directories,
`node_modules`, and `*.zip` artifacts. **Note:** Assistants must never create virtualenvs or `requirements.txt` files; Python dependencies come exclusively through the `action-requirements` tool. The preview stays down until the user redeploys. A plain Reload cannot bring it back.

When clicked:

- Disable the Utils and Reload buttons and replace the right iframe content with a
  spinner and the status message "Cleaning...".
- `POST /api/clean` with `{"name": "<NAME>"}`.
- On success show "clean completed", the command output in a code block, the note
  "The preview is stopped. Redeploy to bring it back.", and a **Redeploy** button that
  runs the redeploy directly. The placeholder must offer the action rather than name a
  menu path, and must not point at a plain Reload, which cannot recover this state.
- On failure show the returned `error` (and `output` when present) in red.
- Re-enable both buttons in all cases.

The internal `ops ide clean` steps that are part of launch, revert, commit, and Git
Pull > Deploy are unchanged — this entry only adds a way to invoke it on demand.

# Debug

The **Debug** entry of the Utils menu opens a separate browser window at `debug.html?app=<NAME>`.

`debug.html` is a first-party Trustant utility page in the visual rollout. It
uses the shared light top bar, Work Sans status text, restrained action buttons,
and a bordered log panel. The streamed activation output remains monospace
inside the log panel because it is command output.

The debug window opens an EventSource to `GET /api/activations/poll?name=<NAME>` and displays the streamed activation log.

The backend:
- Validates `<NAME>` with the same app-name rules used by the other per-app endpoints.
- Requires `$WORKBENCH_DIR/<NAME>` to exist.
- Regenerates the app `.env` before starting the command.
- Runs `ops activation poll` in `$WORKBENCH_DIR/<NAME>` with the generated `.env` values appended to the process environment, so `OPS_USER`, `OPS_PASSWORD`, and `OPS_APIHOST` match the development context of the app being edited.
- Streams stdout and stderr as SSE events.
- Terminates the spawned process group when the browser closes the debug window or stops the stream.

# Credits

A small **Credits box** is rendered at the right end of the top strip, but **only when the merged configuration's `provider` field equals `"trustant"`**. For Ollama (or any other provider) neither the box nor the Top-up button are rendered.

The box is a compact pill (rounded border, light background) showing the label `Credits:` followed by the current credit value (e.g. `Credits: 873`). While the value has not yet been fetched, show `Credits: …`. On error, show `Credits: —` and put the error text in the element's `title` attribute (tooltip).

If the proxy returns `credits: null` (server-side gate disabled — see [credit_check.md](credit_check.md) §`GET /api/v2/credits` "Notes for clients"), display `Credits: ∞` and treat the user as having unlimited credit; the Top-up button described below is hidden in that case.

Immediately to the right of the Credits box, render a **Top-up** button (yellow/amber, plus icon, label `Top-up`). Clicking it opens the Top-up modal described under "Top-up" below.

## AIP base URLs

Two environment variables drive all ai-proxy URLs. They are read at process startup, validated by preflight, and used directly — there is no URL rewriting, no `/v1` ↔ `/v2` swap, and no derived `AIP_API_BASE`/`AIP_ORIGIN`. The historical `/v1`-suffix contract on the proxy `base_url` is **removed**.

| Env var | Purpose | Example |
|---|---|---|
| `AIP_BASE_URL` | JSON API base. `/api/credits` and `/api/topup` forward directly under this URL (`/api/status` reads `https://trustant.ai/status.json` instead). | `https://api.nuvolaris.io/api/v2/` |
| `AIP_REGISTER_URL` | Registration UI base. The splash page loads it in an iframe; the top-up form lives at `<this>/top-up`. Exposed to the frontend as `register_url` on `GET /api/configuration`. | `https://api.nuvolaris.io/_register` |

The Trustant provider's `base_url` field on the workspace config is still the OpenAI-compatible inference base used by TruACP/Pi and any model client — but it is **not** what the credit/top-up endpoints use. Those go through `AIP_BASE_URL`. The two are independent: changing the provider does not change `AIP_BASE_URL`.

URL summary:

- **Credits balance (JSON):** `GET $AIP_BASE_URL/credits`
- **Top-up (JSON):** `POST $AIP_BASE_URL/top-up`
- **Registration page (HTML):** `$AIP_REGISTER_URL`
- **Top-up form (HTML, used as the fallback link in the modal):** `$AIP_REGISTER_URL/top-up`

Both JSON endpoints are authenticated with the workspace config's `api_key` as a Bearer token. Response shapes and error semantics are documented in [credit_check.md](credit_check.md).

## Credits API

The frontend MUST NOT call the proxy directly (the API key must stay server-side). The backend exposes two local proxy endpoints that forward to `$AIP_BASE_URL` with `Authorization: Bearer <api_key>`:

### `GET /api/credits`

Proxies `GET $AIP_BASE_URL/credits` (response shape: see [credit_check.md](credit_check.md) — at minimum `credits`, `credit_total`, `currency`, `credit_value`, `out_of_credit`).

- If `provider != "trustant"`, return HTTP 404.
- If `AIP_BASE_URL` is not set, return HTTP 502 with `{"error": "AIP_BASE_URL is not set"}` (preflight should have already aborted startup; this is the defense-in-depth path).
- Otherwise issue `GET $AIP_BASE_URL/credits` with the bearer key and return the JSON body verbatim on 2xx.
- On non-2xx from the proxy, return `{"error": "<status>: <body>"}` with HTTP 502.

### `POST /api/topup`

Proxies `POST $AIP_BASE_URL/top-up` (see [credit_check.md](credit_check.md) §`POST /api/v2/top-up` for the response shape).

- If `provider != "trustant"`, return HTTP 404.
- If `AIP_BASE_URL` is not set, return HTTP 502 with `{"error": "AIP_BASE_URL is not set"}`.
- Request body: `{"amount": <integer>}`. The amount must be one of `1000`, `5000`, `10000` (the default `TOPUP_AMOUNTS` whitelist documented in [credit_check.md](credit_check.md)). The backend forwards the body unchanged.
- Forward the request as `POST $AIP_BASE_URL/top-up` with `Authorization: Bearer <api_key>` and `Content-Type: application/json`.
- On 2xx return the proxy's JSON body verbatim (`status`, `credits`, `credit_total`, `out_of_credit`).
- On `400 invalid_amount` from the proxy, return HTTP 400 with body `{"error": "invalid_amount"}` so the frontend can surface a precise message.
- On any other non-2xx, return `{"error": "<status>: <body>"}` with HTTP 502.

## Refresh cadence

When the page loads (and the provider is Trustant), the frontend calls `GET /api/credits`, populates the box from the `credits` field of the response, and then re-fetches **every 60 seconds** using `setInterval`. The interval is cleared when the user navigates away (Back button or page unload).

In addition, the Credits box must be re-fetched immediately after a successful top-up (see "Top-up" below).

## Top-up

Clicking the Top-up button opens a modal titled "Top up credits" containing:

- A short description: *"Add credits to your Trustant account. Each credit is worth `<credit_value> <currency>` (taken from the most recent `/api/credits` response — fall back to the literal text "—" if unknown)."*
- Three radio buttons / amount tiles: **1000**, **5000**, **10000** credits. Default-select `1000`.
- An "OK" button (yellow/amber, label `Top up`) and a "Cancel" button.

When the user confirms:

1. Disable the buttons and show a spinner.
2. `POST /api/topup` with body `{"amount": <selected>}`.
3. On 2xx response:
   - Replace the modal content with a success message including the new `credits` and `credit_total` from the response (e.g. *"Topped up. New balance: 1900 credits."*) and a single **Continue** button that closes the modal.
   - Immediately re-fetch `GET /api/credits` so the Credits box reflects the new balance (do not wait for the 60s interval).
4. On a `400 invalid_amount` response, show *"That amount is not allowed. Pick one of the listed options."* and re-enable the buttons (no modal close).
5. On any other error, show the error text in red and re-enable the buttons; do not close the modal automatically. Provide a fallback link at the bottom of the modal: *"Or top up via the web form: `<$AIP_REGISTER_URL/top-up>`"* (rendered as an `<a target="_blank">`).

The modal can be closed with the X button, the Cancel button, the Escape key, or by clicking the backdrop (only when no request is in flight).
