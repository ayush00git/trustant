# Add App: no close on outside click, TruReact first, GitHub icon for the source

The Add Application modal closes too easily: a click on the scrim closes it,
also when the mouse is released there after selecting text in a field. And in
the starter list the name is a link, so a click meant to select a starter opens
GitHub instead.

## Plan

**Modal** (`main/web/applist.html`)

- A click on the scrim no longer closes the Add Application modal. Cancel is
  the only way to close it.

**Starter list** (`main/starters.go`, `main/web/applist.html`)

- `GET /api/starters` returns `trustable-ai/trureact` first, then the others
  sorted by name. The form preselects the first row, so TruReact is preselected
  whenever the modal opens.
- The starter name is bold text, not a link: clicking it selects the starter.
- After the description, a small GitHub icon links to the starter's source
  (`https://github.com/<repo>`, new tab). It does not select the row.

**Tests and docs**

- `main/starters_test.go`: trureact first, the others by name.
- `spec/1-applist.md`, `spec/15-starters.md`.

## Verification

- `cd main && go test ./...` and `node --test tests/*.test.mjs`.

## Done

As planned. Notes:

- The GitHub mark is the Simple Icons one (CC0), added to
  `legal/deps.manual.txt` and `main/DEPS`.
- The modal was not opened in a browser.
