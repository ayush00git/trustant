# Responsive device preview

## Problem

The App preview only offers Computer, Tablet (820x1180) and Phone (390x844). There is no way to pick another
device or to set a custom size.

## Plan

- **Rail**: Computer, Tablet and Phone are unchanged. A fourth button, **Responsive** (`#devResponsive`), follows
  Phone in `#deviceToggle`.
- **Toolbar** (`#deviceBar`) above the preview, in Responsive mode only:
  - device list: Responsive, iPhone SE, iPhone Pro Max, Pixel, Galaxy, iPad Mini, iPad Pro, Laptop;
  - editable width x height;
  - rotate;
  - the current zoom percentage.
- **Drag handles** on the right edge, the bottom edge and the corner. The size updates live. Dragging or typing a
  size switches the list back to "Responsive".
- **True viewport**: the iframe keeps its real pixel size and is only scaled down to fit, as in Tablet and Phone,
  so the previewed app's media queries fire correctly.
- **Remembered**: the mode in the `DEVICE` cookie, the size and device in `localStorage`. Sizes are clamped to
  200-4000 px; an invalid value is ignored.
- **Code**: sizing logic in `main/web/js/device-preview.js`, wiring in `main/web/app.html`, styles in
  `main/web/trustant-ui.css`.
- **Tests and docs**: `main/app_layout_test.go`, `tests/device-preview.test.mjs`, the tutorial text,
  `spec/3-app.md`, `spec/16-tutorial.md`.

## Out of scope

Touch input, user agent and pixel ratio emulation: only the viewport size is simulated.

Done as planned. The first Responsive size is 640x800.
