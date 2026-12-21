# Make the dropdown menus of the chat match light and dark mode (#334)

## Context

Issue #334 has only a title. The chat (TruACP, submodule `main/acp`) has three dropdowns, all in its header: agent, model, and thinking/reasoning. The closed controls already follow the Trustant theme (#286). They are native `<select>` elements, so the browser and OS draw the open list. `color-scheme` is already set for both themes, but it only picks a generic light or dark list. The Trustant palette (surface, azure hover, border) never reaches it, and on macOS the list is a system menu that CSS cannot style.

Outcome: the open menus use the chat's own colours in both modes, recolour at once when the theme is toggled, and behave like the current pickers.

## Approach

Replace the three `<select>`s with one small React component, a button plus a listbox. No new dependency. CSS on `<option>` is not enough (ignored by the macOS menu), and `appearance: base-select` is not supported by every browser.

### 1. New `main/acp/web/HeaderSelect.tsx`

- Props: `value`, `options: {value, label}[]`, `onChange(value)`, `disabled`, `className`, `label` (aria-label and tooltip), `placeholder`.
- Markup: wrapper `div.header-select <className>`; button with `aria-haspopup="listbox"`, `aria-expanded`, the ellipsized label and a chevron; when open, `ul[role=listbox]` with `li[role=option][aria-selected]` and a check mark on the current one.
- Keyboard, as in a native select: Enter/Space/Up/Down open; Up/Down/Home/End move; typing jumps to a match; Enter/Space choose; Escape closes; Tab closes and moves on. Focus stays on the button (`aria-activedescendant`).
- Closes on choice, on an outside click, on window `blur` (a click in the workbench outside the iframe) and when it becomes `disabled` (a turn starts). Choosing the current value does not call `onChange`.
- The list is `position: fixed`, placed from the button's rect and clamped to the viewport, since the panel can be narrow. It scrolls when long and closes on resize.
- The key handling (next index, type-ahead) and the clamping are pure exported functions, so they can be tested without a DOM.

### 2. `main/acp/web/ChatApp.tsx`

Use `HeaderSelect` for `agent-select`, `model-select` and both `reasoning-select` variants. Keep the class names, labels, `disabled={busy || running}` and handlers. "Select agent" stays a choosable empty option, because it disconnects the chat.

### 3. `main/acp/web/styles.css`

- Move the `.topbar select` and `.topbar .*-select` rules (max widths, `--topbar-select-min`, disabled, azure hover/focus) to the new markup. The button must override the blue `.topbar button` fill.
- Menu, from existing tokens only: `--bg` surface, `--border`, `--text`; active row `--accent-soft` with `--accent-ink`; selected row with a check mark; a shadow and 6px radius. `z-index` 45: above the notebook panel (40), below modals (50).
- Standalone chat (no `data-theme`): define `--accent-soft` in `:root` and in the `prefers-color-scheme: dark` block, where it is missing today, and set `color-scheme: light dark` so scrollbars match.

### 4. `main/acp/web/min-width-bridge.ts`

`headerFloor` finds shrinkable items with `tagName === "SELECT"`. Change it to recognise the `header-select` class; otherwise the host divider would stop too early (#211).

### 5. Specs

- `main/acp/SPEC.md`: "Host theme" and the header/#211 paragraph.
- `spec/3-app.md`, "Theme" → Chat: the open menus follow the theme too.
- `spec/334-chat-dropdown-theme.md`: this plan.

## Steps on approval

1. Issue #334 already exists with an empty body: put this plan in it, rather than opening a new one.
2. Create branch `issue-334` in the main repo and in `main/acp`; write the spec file.
3. Implement, test, update the issue with the outcome, commit, and open the `trustant-acp` PR and the top-level PR (submodule pointer), with the comment listing the related PRs and `close #334`.

PR #332 / trustant-acp#14 (#331, Hermes) also edits `ChatApp.tsx` and `styles.css`, in other sections. Branch from `main`; whichever merges second needs a submodule pointer update and possibly a small rebase.

## Verification

- New `main/acp/test/header-select.test.ts` (must be `.ts`: vitest does not pick up `.test.tsx`): roles and selected state in the static markup, key navigation, type-ahead, clamping. Update `test/min-width-bridge.test.ts` for the class check.
- In `main/acp`: `npm test`, `npm run lint`, `npm run build`.
- In the VM with `./run.sh`, on the `trustant.<domain>` URL, for each of the three menus:
  - open it in light and dark, and toggle the theme: colours match the header;
  - choose with mouse and keyboard; the agent, model or thinking level really changes;
  - close with Escape, a click in the chat, and a click on the workbench outside the iframe;
  - drag the divider to its minimum: the header does not overflow and the menu stays inside the panel;
  - during a running turn the pickers are disabled.
- Open the chat standalone (`truacp.<domain>`) with the OS in light and dark.
- Check in Chrome and Safari on macOS, where the native menu was the problem.

## Outcome

Implemented as planned. Deviations and additions:

- The button has `role="combobox"` (the ARIA pattern for a select), so it announces both its name and its value.
- The standalone dark palette also gets a lighter `--accent-ink` (`#93c5fd`), readable on the azure tint.

Verified: the TruACP unit tests, a strict type-check of the changed files, the build, and the built chat in headless Chromium, framed as in the workbench, against a stub agent server: colours in both modes and on a toggle with the menu open, mouse and keyboard choice, every way of closing, minimum panel width, disabled during a turn, standalone light and dark.

Not verified: a running Trustant with real agents, and Chrome and Safari on macOS. `npm run lint` crashes in this checkout, on `main` too, so it gave no result.
