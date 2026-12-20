# 307 — Maximize frontend generation quality

Issue: [#307](https://github.com/trustant/trustant/issues/307)

## Audit (what limits the in-app agent today)

The in-app agent (TruACP/Pi, Codex, Claude, or an external agent over `/mcp`)
is steered by `main/openserverless-instructions.md`, `main/app-agents.md`
(managed `AGENTS.md` block), `main/openserverless-contract.md` and the MCP
server instructions in `main/mcpserver.go`. Findings:

- ~900 lines of rules, almost all backend/platform. The only frontend guidance
  is "Build frontend behavior in `src/` using the existing React/Tailwind
  style", which anchors every app to the starter's look.
- No design guidance at all: no hierarchy, spacing/type/color system,
  responsiveness, motion, accessibility or "avoid generic card grids".
- No frontend workflow: the execution loop exists only for backend work.
- Frontend dependencies are allowed (`npm install`) but only implied; the
  Python "never add a requirement" rule sits next to it and reads as a general
  restriction.
- The visual check exists only implicitly (`react_validate`, HTTP checks); for
  MCP agents `app_show` is the visual preview but is described only as a
  delivery step.
- Platform rules (no backend server, no foreground Vite, watcher owns deploy,
  HashRouter, form semantics, auth/session, secrets) are essential and stay.
- `lovable-conversion.md` keeps "the original design must stay intact": that is
  correct for a conversion and stays.

## Plan

1. `openserverless-instructions.md`:
   - workflow step 2 → build the frontend in `src/` with React/TypeScript/
     Tailwind, evolving the design freely (new components, pages, tokens,
     dependencies) instead of copying the starter's style;
   - new section **Frontend Design And Quality**: design autonomy, a small
     design system (tokens for color/spacing/type/radius/shadow), layout and
     hierarchy, responsive mobile-first, reusable components, motion with
     `prefers-reduced-motion`, accessibility (contrast, focus, semantics,
     keyboard), complete states (loading/empty/error/success), no generic card
     grids or lorem ipsum, production-ready code organization;
   - new **frontend execution loop**: analyze request → inspect `src/` and
     existing components → plan screens/components → implement → `npm install`
     new deps → `npm run typecheck`/`npm run build` + `react_validate` → fix →
     visual check (browser/screenshot tool or `app_show` when available) →
     refine; work through it without stopping for confirmation;
   - Dependencies: state explicitly that frontend npm packages (UI, icons,
     animation, charts, forms) may be added freely; the "never add a
     requirement" rule is Python-actions only.
2. `app-agents.md`: short **Frontend quality** paragraph pointing at the new
   section and loop; file create/edit/delete under `src/` is allowed.
3. `mcpserver.go` `mcpInstructions`: one bullet making frontend quality a goal
   and `app_show` the visual check to iterate on.
4. Benchmark: `tests/307-frontend-benchmark.md` — 5 standardized prompts and a
   0–5 rubric (visual quality, layout, consistency, completeness,
   responsiveness, accessibility, code organization, accuracy), to run before
   and after on the same model.
5. Go test guarding the new section/loop in the embedded instructions and the
   managed AGENTS.md.

Out of scope: the model and its config; security, platform and architecture
rules (unchanged).

## Review fixes (PR #326)

- `app_show` (`runViteBuild`) now runs `ensureFreshNodeModules` first, so npm
  packages an MCP agent adds to `package.json` get installed before the build.
- Dependencies wording narrowed: only the Python import/requirement/virtualenv
  rules are Python-only; credential and secret rules apply everywhere.
