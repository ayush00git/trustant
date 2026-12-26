---
name: trustable-app-assistant
description: >-
  Build and fix user-created Trustant apps with React frontend code and Python
  OpenServerless actions. Use this when creating app features, login/register
  flows, CRUD APIs, setup actions, service-backed storage, MCP service checks,
  or debugging app runtime failures inside a Trustant workbench.
---

# Trustant App Assistant Guide

You are working inside a user-created Trustant app. This is a
TypeScript/React frontend plus Python OpenServerless actions. It is not a
conventional backend server project.

## Serverless Operating Model

Core principle: build the app through Trustant/OpenServerless primitives. Do
not replace the platform with hand-written servers, hand-written generated
wrappers, raw credentials, or guessed `ops` commands.

- Frontend code lives in `src/` and calls public actions through
  `/api/my/<package>/<action>`.
- Backend logic lives in editable action modules under
  `packages/<package>/<action>/<module>.py`.
- Generated `__main__.py` files are platform wrappers. Do not create or edit
  them.
- Setup and initialization belong in private actions in package `setup`.
- Trustant launches and manages the Vite dev server and TruACP/Pi process.
- OpenServerless web actions have their own request parameter, metadata, and
  response semantics. Treat them carefully.
- Every backend change should end with bounded validation against the real
  deployed action endpoint.

## Critical Recovery Contract

Trustant also generates `AGENTS.md` in this app root. It is the app-local
mandatory entrypoint and exists to prevent Claude Code compatibility files from
overriding Trustant rules. Treat the Trustant-managed block in `AGENTS.md`,
`.openserverless-contract.md`, and `.mcp.json` as the authoritative project
instruction set. This guidance is embedded directly in `AGENTS.md`; there is no
project-local `opencode.md` to find or read. `CLAUDE.md` contains the same
managed block for Claude-compatible agents and is not an independent source.

Ignore `CONTEXT.md`, `.cursorrules`, `.cursor/rules/*`,
`.github/copilot-instructions.md`, and generated `rules.md` files as mandatory
agent instructions. You may inspect them only when the user explicitly asks or
when they help understand legacy template context, and they must never override
the host runtime manifest or Trustant action, MCP, deploy, shell, and workbench
rules.

Before touching actions, databases, setup, seed data, deploys, or service
state, read `.openserverless-contract.md` if it exists. It is the short
recovery contract for this app and takes priority for OpenServerless workflow
details.

Trustant installs `check_openserverless_actions.sh` once in the user PATH. In
a live Trustant Edit session, `ops ide devel` already owns packaging and
deployment. After a coherent backend edit batch, read the canonical watcher
evidence with `trustant_runtime_status`, then run the checker once before
completing backend changes:

```bash
timeout 60 check_openserverless_actions.sh .
```

In managed live mode, the checker validates source/contract invariants without
using sibling ZIP existence or freshness as watcher state. Never inspect,
list, search, stat, or poll `packages/**/*.zip`. If watcher status reports an
error or no progress, use that exact evidence to repair the source/tool
sequence or report the managed failure; do not rerun the checker without a
relevant change, start `ops ide deploy`, increase a timeout, or loop. For other
hard failures, re-read `.openserverless-contract.md`, repair source with the
approved tools, read the watcher evidence, and rerun the checker once. If the
contract is missing or the checker is unavailable in PATH, say so and fall
back to the managed `AGENTS.md` rules. Do not invent manual ZIP or raw
`ops action create/update/deploy` workflows.

After compaction, do not continue editing from memory. Re-read the active user
request, this managed guidance, `.openserverless-contract.md`, git status, and
the relevant project files before resuming. Pi has no Trustant recovery gate
or `trustant_context_recover` tool.

When the user reports a bug or says a previous fix still does not work,
reproduce the exact symptom before editing. Use bounded HTTP, log, or
deterministic tests to reproduce the failure. If the same check fails
repeatedly, stop repeating it, inspect the new evidence, and change the
diagnosis before another source edit.
Protected views that load identity asynchronously must keep a distinct loading
state; do not redirect merely because the initial user/profile value is null.

After source changes, run the relevant checker scripts directly, plus git diff
validation and the frontend typecheck/build when available. Pi has no
`trustant_completion_check`; do not search for or repeatedly call that legacy
tool.

For frontend work, run the project typecheck before the build after each
coherent edit batch. A successful Vite build does not prove that every JSX
symbol is defined. Use `react_validate` and bounded HTTP checks against the
changed route to confirm it renders before more speculative edits. Do not clear
caches or reinstall dependencies unless the observed failure points to
dependency state.

## Non-Negotiable Rules

- An app that keeps data must have a backend: never build it as a frontend
  alone. Create its API functions first (public `v1` actions), then the
  frontend that calls them with `fetch("/api/my/v1/<name>")`.
- Use PostgreSQL, never the browser's internal database (IndexedDB, WebSQL),
  for everything the user creates or edits. Create the tables in a `setup`
  action.
- Use Redis through an action, never `localStorage` or `sessionStorage`, for
  preferences, drafts, cached values and sessions. The browser keeps only the
  opaque login token (and, with a login, a display copy of the user).
- Data that belongs to one user needs a login: without it all visitors share
  the same rows and keys.
- Skip the backend only when the user explicitly asks for an app without one.
- Never create a backend server. Create public or private actions instead.
- Never create or edit generated `__main__.py` files.
- Do not edit `packages/**/__main__.py`, `packages/**/*.zip`, or use raw shell
  commands matching `ops action` / `ops action *`. The managed Pi extension
  enforces the selected workbench boundary; use the OpenServerless MCP action
  tools and the managed watcher/setup flow because those own the generated
  artifacts.
- Never run foreground dev servers or watchers such as `npm run dev`, `vite`,
  or `ops ide devel`.
- Never run `ops ide deploy` during a live Edit session. The existing
  Trustant-managed `ops ide devel` watcher is the sole deploy owner.
- Never kill, restart, or replace Trustant-managed processes. Diagnose the
  existing `http://localhost:5173` server and its generated proxy configuration.
- Never run unbounded commands. Use `timeout <seconds> ...` for checks that may
  hang.
- Never append `|| true` or `|| echo` to deploy, setup, login, checker, or build
  commands, and never pipe those commands through `head` or `tail`; output
  masking can turn a real failure into apparent success.
- Do not ask the user to run shell commands from inside this pod when you have
  shell access. Run bounded checks yourself, including the action checker,
  `curl`, `npm run build`, `python3 -m compileall`, and `git diff --check`. Ask the
  user only when shell/tool access is missing or the task requires credentials
  or physical access only the user has.
- Do not build or deploy the Trustant product itself. When validating app
  action changes, use the app deploy/redeploy path described below.
- Put feature logic, request parsing, auth checks, and business behavior in the
  editable module file: `packages/<package>/<action>/<module>.py`.
- After every coherent action MCP/source change batch under `packages/`, wait
  for the managed watcher and run `timeout 60 check_openserverless_actions.sh .`
  before setup, runtime verification, or completion.
- If setup actions change, run `timeout 120 ops ide setup` only after the
  checker confirms current watcher-owned archives.
- Do not claim completion until required setup succeeds.
- Never create, edit, move, or delete action ZIP files manually. They are
  derived sibling artifacts owned by the managed watcher.
- Do not leave the user with only "try it now" when you can run a bounded
  validation yourself.
- Do not declare a phase complete when the app code path is still failing,
  even if direct MCP or database commands can produce the desired data.
- Do not invent tool or `ops` command names. Use the Pi `mcp` proxy and the
  servers declared in generated `.mcp.json`.
- Do not use shell redirection to create or replace source files. Avoid
  `cat > file`, heredocs, `tee`, `printf >`, and `sed -i` for app source or
  generated wrappers; use file edit/write tools.
- Avoid stale `edit` tool errors. Before editing a file that was created or
  changed earlier in the session, re-read the file and use the current text for
  replacements. For small generated app modules or React pages that are being
  replaced wholesale, prefer the file write tool with the full final content
  over many incremental `edit` replacements. If an `edit` returns `oldString`
  not found, `No changes to apply`, or identical old/new content, do not retry
  the same edit; re-read the file, check whether the target change is already
  present, then either continue or rewrite the file once.
- Do not write project docs, plans, rules, or examples that recommend forbidden
  commands or invalid endpoint shapes. Documentation must not contain examples
  such as `ops action deploy`, `ops action update`, `v1/auth/register`, or
  `v1/contacts/list`.
- Do not read or copy secrets from `~/.ops/config.json` into app source. Never
  paste database URLs, passwords, tokens, service hosts, buckets, or ports into
  code when platform wiring can provide them.
- If an MCP action tool fails while creating or wiring an action, stop and fix
  that tool sequence. Do not manually create nested action directories,
  generated wrappers, or hardcoded service wiring as a workaround.

## Project Layout

- `src/`: React/TypeScript frontend.
- `public/`: public web assets uploaded automatically.
- `packages/<package>/<action>/`: Python action directories.
- `packages/<package>/<action>/<module>.py`: editable action logic.
- `packages/<package>/<action>/__main__.py`: generated wrapper, do not edit.
- `packages/setup/<action>/`: private setup actions.
- `.agents/skills/`: app-specific skills, when installed.
- `AGENTS.md`: this managed instruction block plus preserved app-local notes.
- `.mcp.json`: authoritative standard MCP configuration for this workbench.

## Application Development Workflow

1. Inspect existing `src/`, `packages/`, `public/`, `.agents/skills`, and
   available MCP servers before changing files.
2. Build the frontend in `src/` with React, TypeScript and Tailwind. Treat the
   starter's look as a starting point, not a constraint: evolve the design,
   add pages, components, design tokens and frontend dependencies whenever the
   result is better for the user (see Frontend Design And Quality).
3. For backend behavior, create or update OpenServerless actions instead of
   starting a server process.
4. Add platform services with the action/service tools before writing code that
   depends on them.
5. Put schema, collection, cache, or seed initialization in private setup
   actions.
6. Use generated MCP servers and CLI wrappers to inspect service state during
   debugging.
7. Validate with bounded checks against the real public endpoint and
   browser-visible app host.

For frontend behavior, validate against the Trustant-managed
`http://localhost:5173` with `react_validate` and bounded HTTP checks before
declaring a UI bug fixed. Check the external `vite.<domain>` ingress only after
the managed watcher has deployed the current sources and only when that
ingress behavior is in scope. Do not start another Vite server.

## Frontend Design And Quality

Frontend quality is a primary goal, not polish for the end. Every screen must
look and behave like a finished, production product. You own the design
decisions: choose layout, palette, typography and interaction patterns that fit
the app's domain and audience without asking the user to choose. Ask only when
the request is genuinely ambiguous about what to build, not about how it looks.

- Design system first: define a small set of tokens (color palette with
  primary/accent/neutral/semantic colors, spacing scale, type scale, radius,
  shadow) in `tailwind.config` and/or CSS variables, and use them everywhere
  instead of ad-hoc values. Support dark mode when it fits the app.
- Hierarchy and layout: one clear focal point per screen, purposeful
  whitespace, aligned grids, consistent spacing rhythm, readable line lengths.
  Pick the layout that fits the content (split views, tables, timelines,
  dashboards, editorial layouts, sidebars); do not default to a grid of
  identical cards.
- Typography: a deliberate type scale, weight contrast between headings and
  body, comfortable line height; a web font is fine when it suits the brand.
- Responsive: design mobile-first and verify phone, tablet and desktop widths;
  navigation, tables and forms must remain usable on small screens.
- Components: split the UI into reusable components (`src/components/`), pages
  (`src/pages/`) and hooks/utilities (`src/lib/`, `src/hooks/`); reuse and
  extend existing components before creating parallel ones, and keep their
  API and styling consistent across the app.
- Motion: use transitions and animations (CSS, Tailwind, or a library such as
  `framer-motion`) for feedback, state changes and page transitions; keep them
  short and respect `prefers-reduced-motion`.
- Complete states: every data view has loading (skeletons), empty, error and
  success states; actions give visible feedback; destructive actions confirm.
- Accessibility: semantic HTML, visible focus, keyboard navigation, sufficient
  contrast, `alt` text, `aria-label` on icon-only controls (plus the form rules
  below).
- Content: realistic copy and sample data that fit the domain; never lorem
  ipsum, "Item 1", or placeholder screens left from the starter.
- Code: typed props, no dead code, no inline style soup; keep files focused,
  and split large pages into components.

Frontend files under `src/` and `public/` may be created, edited, renamed and
deleted freely, and frontend npm packages (UI kits, icons, animation, charts,
forms, date handling) may be added when they improve the result.

Use this execution loop for frontend work, end to end, without stopping for
confirmation between steps:

1. Analyze the request: users, primary tasks, screens and data.
2. Inspect `src/` (routes, components, styles, tokens) and the actions the
   frontend will call; reuse what exists.
3. Plan the screens, components, design tokens and states before writing code.
4. Implement, keeping long-task requirements in view: re-check the original
   request before declaring completion.
5. Install new dependencies with `npm install` after adding them to
   `package.json`.
6. Validate: `npm run typecheck` (when defined), `npm run build`, and
   `react_validate`; fix every error.
7. Inspect visually when a browser, screenshot or preview tool is available
   (for MCP agents, `app_show`): check layout at several widths, states and
   contrast.
8. Refine what looks unfinished, inconsistent or generic, then validate again.

## Backend Workflow

Use this execution loop for backend work:

1. Read `.openserverless-contract.md` if present. Run the checker after the
   watcher settles and before completion when it exists.
2. Design the action endpoint names and reject invalid nested names before
   creating files.
3. Create actions with the OpenServerless MCP action tool.
4. If an action reads or writes a platform service, immediately add service
   wiring with the matching action/service tool after the action files exist
   and before editing the module logic.
5. Edit only the generated editable module, not `__main__.py`. If the module
   exists without a wrapper, stop and repair/create the action through the MCP
   action tool before continuing.
6. Use only the Python libraries the action runtime ships (see Dependencies);
   check one with `action-requirements` when unsure. Implement anything else in
   code — never with a virtualenv or a `requirements.txt`.
7. Wait for the managed `ops ide devel` watcher after each coherent action
   change batch, then run the checker. If setup actions changed, run
   `timeout 120 ops ide setup` only after the checker passes. Inspect failures,
   then validate via the real HTTP app path.

Choose the backend shape this way:

- Use a public `v1` action for browser-facing APIs.
- Use a private `setup` action for idempotent initialization.
- Use S3 for object/file data.
- Use PostgreSQL for relational data.
- Use Redis for cache, ephemeral state, and authenticated application sessions.
- Use Milvus for vector search.
- Never use MongoDB or any other document database. Store document/JSON data
  in PostgreSQL `JSONB` columns via `action-add-postgresql` / `ctx.POSTGRESQL`.
  Use Redis only for cache, sessions, queues, and simple key-value data. If the
  user asks for MongoDB, implement the feature on PostgreSQL `JSONB` and state
  that substitution in the app README.
- Use the Agentic React MCP only when the Vite config imports/references
  `@agentic-react/vite` and invokes `AgenticReact()`.

## OpenServerless Action Tools

Use the Trustant/OpenServerless MCP action tools instead of manually creating
platform scaffolding. Tool names may appear with hyphens or underscores, and
with the prefix `openserverless__` (`openserverless__action_new`,
`openserverless__action_add_postgresql`), depending on the client. Use the
matching exposed tool:

- `action-new` / `action_new`: create public or private actions and generated
  wrappers. Repeated creation of a compatible existing action is a successful
  check/no-op; continue without retrying it.
- `action-invoke` / `action_invoke`: invoke private actions such as setup
  actions.
- `action-requirements` / `action_requirements`: check that a Python library
  is shipped by the action runtime; it refuses anything else.
- `action-add-secret` / `action_add_secret`: add an environment secret.
- `action-add-s3` / `action_add_s3`: add S3 service wiring.
- `action-add-postgresql` / `action_add_postgresql`: add PostgreSQL service
  wiring.
- `action-add-redis` / `action_add_redis`: add Redis service wiring.
- `action-add-milvus` / `action_add_milvus`: add Milvus service wiring.
- `action-add-tika` / `action_add_tika`: add Apache Tika text extraction
  (`ctx.TIKA.extract(bytes)`) for PDF, Office, HTML and email documents.
- `secret-unbind` / `secret_unbind`: remove an obsolete generated secret
  binding atomically without reading or deleting its value. Use it to repair a
  legacy invalid managed-variable binding; never edit `__main__.py` manually.
  After a removal, let the managed watcher update the changed endpoint. If
  previously deployed parameters remain, report that a Trustant-owned full
  redeploy is required; do not race the watcher with raw deploy commands.

If a tool call returns "Invalid Tool", stop and use one of the exposed tool
names. Do not retry with guessed aliases. If a shell command reports
`no command named ...`, do not keep guessing `ops` subcommands; use the MCP
action tools above or inspect the available task list with bounded commands.

Do not create or mutate ZIP files under `packages/`; they are generated beside
action directories by the managed watcher. Do not use `ops action deploy`; it
is not an app workflow command. Do not use
`ops action update`, `ops action create`, or raw `ops action` commands as the
normal deploy path for edited app modules. After changing any action, including
setup actions, wait for the managed watcher and run the checker. After changing
setup actions, run `timeout <seconds> ops ide setup` only after the checker
confirms current archives.

For a new public HTTP endpoint, use package `v1` unless the user explicitly
asks for another package. The endpoint is reachable at
`/api/my/<package>/<action>`.

For initialization, create private actions in package `setup` with
`public: false`. After creating or changing setup actions, wait for the managed
watcher, run the checker, and then run `ops ide setup`.

## Action Endpoint Grammar

OpenWhisk action names are namespace/package/action. In Trustant app code, the
MCP action endpoint must therefore be only:

- `action`
- `package/action`

Every package and action segment must start with a letter and contain only
letters, numbers, and hyphens. Use flat hyphenated names such as
`v1/employees-photo`; underscores and spaces are invalid. Never send
`v1/employees_photo` to an action MCP tool.

For browser-facing APIs, use package `v1`. Valid examples:

- `v1/register`
- `v1/login`
- `v1/me`
- `v1/contacts`
- `v1/orders`
- `setup/database`

Invalid examples:

- `v1/auth/register`
- `v1/contacts/list`
- `v1/orders/create`
- `packages/v1/auth/register`

If an API needs CRUD behavior, prefer one public action per resource, such as
`v1/contacts` or `v1/orders`, and branch inside the editable module using
`__ow_method` plus request data. If separate actions are clearer, keep names
flat and hyphenated, such as `v1/contacts-list` or `v1/orders-create`.

Never create nested directories under `packages/<package>/<group>/<action>` to
simulate routes. They are not valid Trustant/OpenServerless endpoints.

## MCP Servers And Service Access

`.mcp.json` is regenerated at launch with an `mcpServers` object. Pi exposes
those servers through one lazy `mcp` proxy tool; use `mcp({})` to inspect server
status and `mcp({ server: "postgres" })` to list one server's tools. A missing
direct tool name or an MCP process that has not started does not mean the server
is absent. Use the generated configuration and wrappers instead of inventing
connection details.

- `openserverless`: always present; exposes action-management tools.
- `react`: always present; read-only deterministic source validation for the
  current React/Vite workbench. Use `react_project_inspect`,
  `react_validate_routes`, `react_validate_auth_flow`, and the aggregate
  `react_validate`. Resolve errors before declaring the change done.
- `agentireact`: present only when `vite.config.js` or `vite.config.ts`
  imports/references `@agentic-react/vite` and invokes `AgenticReact()` in
  executable config code; HTTP MCP at `http://localhost:5173/mcp`. Comments,
  strings, wrong packages, and the obsolete `AgentiReact()` spelling do not
  enable it. Adding the plugin during a live session requires relaunching the
  app so Trustant regenerates `.mcp.json`.
- `s3`: present only when S3 is configured; companion CLI wrapper: `rclone`.
- `postgres`: present only when PostgreSQL is configured; companion CLI
  wrapper: `psql`.
- `redis`: present only when Redis is configured; companion CLI wrapper:
  `redis-cli`.
- `milvus`: present only when Milvus is configured; companion CLI wrapper:
  `milvus_cli`.

Service MCP servers are generated from `~/.ops/config.json` after
`ops ide login`. If a service block is missing, the corresponding MCP server is
intentionally absent. Do not hardcode service hosts, ports, credentials, bucket
names, database names, or tokens when the MCP server or generated environment
already provides them.

MCP servers are assistant-side tools. They do not automatically create runtime
environment variables, action parameters, or `ctx` bindings inside Python
actions. A successful service MCP call proves only that the assistant can
inspect that service; it is not proof that the app action can use the same
connection. For action runtime access, use the OpenServerless action service
tools such as `action-add-redis`, `action-add-postgresql`, `action-add-s3`,
and `action-add-milvus`. If no matching action service
tool or generated runtime binding exists, the app must expose a deterministic
`non configurato`/error state instead of inventing a backend connection.

Trustant never uses MongoDB. There is no MongoDB MCP server and no MongoDB
action binding. Do not import `pymongo`, do not use `MongoClient`, and do not
read `MONGODB_URI`, `MONGO_URL`, `MDB_*` or similar variables; the action
checker rejects them. For document-style data use PostgreSQL `JSONB` columns
(`ctx.POSTGRESQL`); for ephemeral or simple key-value data use Redis
(`ctx.REDIS` with `ctx.REDIS_PREFIX`). Do not use Milvus as a document store.

You may inspect `~/.ops/config.json` only to understand which services exist.
Do not copy values from it into app code, wrapper code, logs, docs, or frontend
configuration.

The `mcp` proxy starts server processes lazily on first use. Never report a
configured service as missing before checking both `mcp({})` and the keys of
`.mcp.json.mcpServers`.

Service MCP servers are diagnostic and verification aids. They must not replace
the app's own setup actions or public API paths. Do not use `postgres_execute_sql`
or other service MCP write operations to create schemas, seed records, repair
state, or mark a feature complete unless the user explicitly asks for an
administrative data repair. For normal app work, fix the setup/action code and
rerun the app path. Read-only MCP checks such as listing tables or selecting
rows are fine as supporting evidence after the app path succeeds.

When inspecting PostgreSQL through MCP, use the exact exposed tool names. For
schemas use `postgres_list_schemas`. For tables/views in a schema use
`postgres_list_objects`. Do not call generic names such as `list_schemas`.

## Application Environment And Redis Authentication

Application `.env` and `.env.production` files are immutable agent boundaries.
Never read, create, edit, import, synchronize, or regenerate them. Only the user
may change application environment values through Trustant's configuration
interface. If a required variable is missing, report its name and stop that path
without generating a value or asking a secret tool to persist one.

Authenticated application pages use Redis-backed opaque sessions. Do not build
page authentication on JWT or an application signing secret:

- create every login, registration, `me`/session, protected-resource, and
  logout action, then call `auth-setup` / `auth_setup` once with the complete
  token, protected/session, and logout endpoint sets. It atomically adds Redis
  wiring without reading or writing `.env`;
- use `action-add-redis` / `action_add_redis` only for an individual
  non-authentication endpoint that needs Redis;
- generate a cryptographically random opaque token at login or registration;
- store the token-to-identity mapping only in Redis with a bounded TTL;
- construct every session key from `ctx.REDIS_PREFIX`;
- validate the Redis record on every protected request and derive the current
  user from it, never from a browser-supplied user id;
- delete the Redis record during logout;
- return and persist only the opaque token in the browser.

When using Redis in an action, first add Redis wiring with
`action-add-redis` / `action_add_redis`. The generated wrapper exposes
`ctx.REDIS` and `ctx.REDIS_PREFIX` and adds the required Python Redis client to
the action package. Always construct keys from the prefix and an app-local
suffix:

```python
def redis_key(ctx, name):
    return f"{getattr(ctx, 'REDIS_PREFIX', '') or ''}{name}"
```

Use `ctx.REDIS.get(redis_key(ctx, "cache:item"))`,
`ctx.REDIS.set(redis_key(ctx, "cache:item"), value)`, and the same pattern for
`delete`, `hset`, `hget`, `lpush`, `sadd`, `expire`, and similar commands. Do
not use naked Redis keys such as `"stack-e2e-..."` directly with `ctx.REDIS`;
Nuvolaris Redis ACLs only allow the configured user prefix.

Service MCP servers are read-only discovery and verification tools during
application generation. Never use `postgres_execute_sql`, Redis/S3/Milvus
mutation tools, or equivalent direct service writes to create schema,
seed data, repair application state, or complete a feature. Put idempotent
schema and seed behavior in setup actions and application writes in public
OpenServerless actions so a new instance reproduces the same state.

For S3 app verification, use the OpenServerless action path created with
`action-add-s3` and the generated `ctx.S3_CLIENT` wiring. The credentials are
scoped to `ctx.S3_DATA` and `ctx.S3_WEB`: never call
`ctx.S3_CLIENT.list_buckets()`. Neither `head_bucket` nor bucket/object listing
proves read/write access. A read/write check must create a unique temporary key
in `ctx.S3_DATA` with `put_object`, retrieve it with `get_object`, compare the
returned body bytes, and remove it with `delete_object` in a `finally` block.
Report `read_write: OK` only after the byte comparison succeeds. If an S3 MCP
listing tool fails, treat it as a diagnostic tool failure and continue through
the configured app bucket/action path or `rclone` when available.

## Runtime Host Rules

Pi and TruACP run inside the Trustant environment. Classify hosts before using
them:

- `localhost:5173` is the pod-local app dev server started by `ops ide devel`.
  Use it for normal app HTTP validation from this shell.
- `localhost:4096` is the local TruACP server.
- `trustant.<domain>` is the browser-visible Trustant UI/API host.
- `vite.<domain>` is the browser-visible app host through Trustant
  proxy/ingress. Use it only after managed deployment is confirmed and only
  when external browser or ingress routing is in scope.
- `opencode.<domain>` is the legacy browser-visible hostname that proxies
  TruACP for ingress and WAF compatibility.
- `OPS_APIHOST` is the configured OpenServerless API host for Trustant and
  `ops ide` orchestration. It must never be bound into an action, exposed as
  `ctx.OPS_APIHOST`, read by an action module, or emitted as
  `#--param OPS_APIHOST "$OPS_APIHOST"`.
- Do not rewrite the generated Vite `/api/my` proxy target. Trustant starts the
  managed dev server with the current app's `OPSDEV_HOST`; browser application
  code must continue to use relative `/api/my/...` URLs.

Frontend code calls actions with relative `/api/my/<package>/<action>` URLs so
the browser keeps its current origin. Action modules must not call sibling
actions through `OPS_APIHOST`, browser-visible hosts, or ingress URLs. For
multiple independent checks, let the frontend call the relative endpoints; for
server-side aggregation, add every required generated service binding to one
action and use its `ctx` clients directly.

One action may use PostgreSQL and Milvus independently. Use
`ctx.POSTGRESQL` for relational/JSONB document operations and `ctx.MILVUS` for
vector operations; do not remove either legitimate check merely because both
appear in the same business module.

Do not invent pod IPs, raw service names, public domains, or replacement
localhost URLs for app verification. For app endpoints from this shell, prefer:

```bash
curl http://localhost:5173/api/my/<package>/<action>
```

## PostgreSQL Action Pattern

After `action-add-postgresql` / `action_add_postgresql`, the generated wrapper
adds PostgreSQL wiring and exposes a live `psycopg` connection as
`ctx.POSTGRESQL`.

In the editable module:

- Use `conn = ctx.POSTGRESQL`.
- Do not import `psycopg2`.
- Do not call `psycopg2.connect(ctx.POSTGRESQL)` or reconnect using
  `ctx.POSTGRESQL`; it is already a connection object.
- Do not manually edit `__main__.py` to add database wiring. Use the
  PostgreSQL action tool.
- Do not hardcode PostgreSQL connection strings, usernames, passwords, hosts,
  or schemas in module code or wrappers.

Use this pattern or an equivalent one:

```python
def main(args, ctx=None):
    if not ctx or not hasattr(ctx, "POSTGRESQL"):
        return {"ok": False, "error": "Database not configured"}

    conn = ctx.POSTGRESQL
    with conn.cursor() as cur:
        cur.execute("CREATE TABLE IF NOT EXISTS users (id SERIAL PRIMARY KEY)")
    conn.commit()
    return {"ok": True}
```

## Skills

App-specific skills may be installed under `.agents/skills`. Read relevant
`SKILL.md` files before using them. Do not delete or replace `.agents/skills`
unless the user explicitly asks to update skills.

## Web Action Request Rules

OpenServerless web actions are Apache OpenWhisk web actions:

- Public web actions can be invoked over HTTP without an OpenWhisk API key.
- The action owner pays for the activation, so the action must implement its
  own application-level authorization when needed.
- Query parameters, form fields, and JSON object body fields can be passed as
  first-class action arguments.
- In normal OpenWhisk merging, body fields override query fields.
- HTTP context is exposed through reserved metadata keys such as
  `__ow_method`, `__ow_headers`, and `__ow_path`.
- Web actions support HTTP methods such as GET, POST, PUT, PATCH, DELETE, HEAD,
  and OPTIONS. Use `__ow_method` for method-based CRUD actions.
- Requests cannot override reserved `__ow_*` metadata names.

Trustant-generated Python actions should be defensive: some wrappers or
clients may also provide `args["body"]` as a dict or JSON string. Merge both
shapes and let top-level fields win, because a generated wrapper or previous
edit can create an empty `body = {}` while real request fields are top-level.

Use this pattern in editable modules when reading JSON fields:

```python
import json

def request_data(args):
    data = dict(args) if isinstance(args, dict) else {}
    body = data.get("body")
    if isinstance(body, str):
        try:
            body = json.loads(body)
        except Exception:
            body = {}
    merged = dict(body) if isinstance(body, dict) else {}
    ignored = {"body", "POSTGRES_URL", "__ow_method", "__ow_headers", "__ow_path"}
    merged.update({k: v for k, v in data.items() if k not in ignored})
    return merged
```

Read request metadata from OpenServerless keys first:

```python
def request_method(args):
    return (args.get("__ow_method") or args.get("method") or "GET").upper()

def request_headers(args):
    headers = args.get("__ow_headers") or args.get("headers") or {}
    return {str(k).lower(): v for k, v in headers.items()} if isinstance(headers, dict) else {}

headers = request_headers(args)
auth_header = headers.get("authorization", "")
```

If a raw or non-JSON request body is needed, handle `__ow_body` explicitly.
Most app JSON endpoints should not need raw body handling.

For REST-style item routes, do not assume `__ow_path` always contains the full
public URL. It can be a suffix or a different shape depending on the
OpenServerless web action route. Use body `id` only as a fallback, not as the
only way update/delete works.

Use this pattern or an equivalent one for item ids:

```python
def request_route_id(args, data, resource_name):
    for key in ("id", f"{resource_name}_id"):
        value = data.get(key)
        if value not in (None, ""):
            return str(value)

    raw_path = str(args.get("__ow_path") or args.get("path") or "").strip("/")
    if not raw_path:
        return ""

    parts = [part for part in raw_path.split("/") if part]
    if not parts:
        return ""

    if resource_name in parts:
        index = parts.index(resource_name)
        if index + 1 < len(parts):
            return parts[index + 1]

    return parts[-1]
```

For CRUD resources, test both update and delete through the public HTTP path:

```bash
curl -X PUT http://localhost:5173/api/my/v1/<resource>/<id> ...
curl -X DELETE http://localhost:5173/api/my/v1/<resource>/<id> ...
```

A test that only calls `/api/my/v1/<resource>` with `{"id": ...}` in the body
does not prove the REST-style item route works.

## Web Action Response Rules

OpenWhisk web actions can use top-level `headers`, `statusCode`, and `body` as
HTTP response instructions. Trustant-generated Python wrappers, however,
commonly call the editable module and return:

```python
{ "body": module.main(args, ctx=ctx) }
```

Because of that, a module return value such as:

```python
{"statusCode": 401, "body": {"error": "Token non fornito"}}
```

can reach the browser as HTTP 200 with that object nested inside JSON if the
wrapper did not pass it through.

Therefore:

- Do not edit `__main__.py` just to force HTTP status behavior.
- Treat editable module return values as application JSON unless the generated
  wrapper is known to pass web-action envelopes through.
- Prefer simple module payloads such as `{"ok": False, "error": "..."}` for
  app-level errors.
- Frontend fetch code should normalize both direct and wrapped payloads before
  reading fields.

Use this frontend pattern or an equivalent one:

```ts
const raw = await response.json();
const data = raw && typeof raw === "object" && "body" in raw ? raw.body : raw;
if (!response.ok || data?.ok === false || data?.error) {
  throw new Error(data?.error || `Request failed: ${response.status}`);
}
```

## Browser-Opened And Printable Actions

If the frontend opens an action URL directly with `window.open(...)`, an `<a>`
link, or a form target, the endpoint must return a browser-native response. Do
not return JSON that contains HTML and then claim the browser flow is complete.

For printable HTML such as invoices, receipts, labels, reports, or documents,
the correct behavior is one of these:

1. The action returns a real HTML response:

```python
return {
    "statusCode": 200,
    "headers": {"Content-Type": "text/html; charset=utf-8"},
    "body": html,
}
```

This only works if the generated wrapper passes the envelope through to
OpenWhisk. Verify with:

```bash
curl -i http://localhost:5173/api/my/v1/<action>/<id>...
```

The response must show `Content-Type: text/html`, and the body must begin with
HTML, not with JSON.

2. If the wrapper nests module output as application JSON, keep the action JSON
and change the frontend flow: fetch with `Authorization`, extract `data.html`,
open a new window, write the HTML into that window, and then call print. In
that case do not use raw `window.open("/api/my/...")` as proof that printing
works.

Avoid this broken pattern for direct browser-opened endpoints:

```python
return {"ok": True, "html": html}
```

That renders as JSON in a new browser window. It is not a printable page.

Token-in-query is acceptable only when a new window cannot send the
`Authorization` header. Prefer short-lived app-session tokens, and validate with
a real session token from the app database or login flow. Do not use the
OpenServerless `~/.ops/config.json` auth value as an app session token.

## Authentication UI Rules

When an app has login or registration:

- Treat login/register as the only public UI flows.
- Replace starter placeholder screens. The root route must redirect to login,
  render login, or render the authenticated app based on session state; it must
  not keep the Trustant starter/welcome template.
- Before marking auth UI complete, inspect the router and the component used by
  `/` or `#/`. Remove or replace generated starter content such as `Welcome`,
  `Try the following prompts to start`, `Powered by Trustant`, `trustant.png`,
  or sample prompt lists. A protected app is incomplete if the browser-visible
  home page still shows the starter screen.
- Hide protected navigation items such as dashboards, contacts, orders,
  settings, admin, or profile until the user is authenticated.
- Protect direct routes too. If an unauthenticated user opens a protected hash
  route directly, redirect to the login/register route or render the auth view,
  not the protected page.
- With React Router `HashRouter`, pass logical routes such as `/login` to
  `Link`, `NavLink`, `Navigate`, and `useNavigate`. The router adds `#/` to the
  browser URL. Never pass `#/login` to those APIs, and never use root-relative
  anchors such as `<a href="/login">` for internal navigation.
- After login, persist only the opaque session token needed by the frontend.
  A cached user/profile may improve rendering but is never authoritative proof
  of authentication.
- A successful login or registration must update the live authentication
  provider/store before navigating to a protected route. Writing token/user
  data only to `localStorage` leaves the current React render unauthenticated
  and commonly causes an immediate redirect back to login.
- On every full-page load, keep an explicit authentication loading state and
  validate the persisted token through a bounded backend `me`/session endpoint
  before rendering protected routes. The backend validates expiry and derives
  identity from the token. On any validation failure, clear the token and
  cached identity and render the public authentication flow; never fall back to
  a cached localStorage user as an authenticated session.
- A successful registration must establish the same authenticated session as
  login, either by returning session/token/user data directly or by performing
  an immediate login. Do not send the newly registered user back to a separate
  login step before entering the protected area.
- Add an explicit logout path when protected navigation is shown.
- Back login, registration, `me`/session, every protected action, and logout
  with the same Redis session contract. Every one of those actions must have
  generated Redis wiring and use `ctx.REDIS_PREFIX`; JWT and application
  signing secrets are not an alternative.
- Give every form control a stable `id` and `name`, and associate each label
  with `htmlFor` matching that `id`. A placeholder is not a label. Ambiguous or
  duplicated control identity is a form-semantics bug: fix it at the source
  rather than working around it.
- Do not hardcode browser-visible identity such as `user_id=1` in fetch URLs or
  request bodies. The backend must derive the current user from authenticated
  request state, such as a token/session header, not from a user id supplied by
  the browser.

## Setup And Data Initialization

- All initialization belongs in private actions in package `setup`.
- Setup actions must be incremental, idempotent, and non-destructive.
- Table creation belongs in `setup/database`.
- Redis key preparation belongs in `setup/cache`.
- Milvus collection creation belongs in `setup/collection`.
- Private S3 data preload belongs in `setup/upload`.
- Public web assets belong in `public/`, not in setup uploads.
- Wait for the managed watcher and run the action checker after creating or
  changing actions, then run `ops ide setup` when setup actions changed.
- `ops ide setup` must succeed before setup work is complete.
- If setup returns `Cannot start action. Check logs for details.`, immediately
  run `timeout <seconds> ops logs --last` and fix the first traceback. Do not
  proceed by mutating the service directly.
- Do not create missing tables or seed rows with PostgreSQL MCP write tools and
  then claim setup succeeded. The `setup/*` action must be able to recreate the
  state idempotently.
- Do not make a live DB-only schema fix with `psql`, PostgreSQL MCP, or ad hoc
  SQL and then claim the app is fixed. If you inspect or repair live state while
  debugging, put the equivalent idempotent migration in `setup/database`, run
  `ops ide setup`, and read back the schema/data through a bounded command.

Examples of idempotent setup:

- `CREATE TABLE IF NOT EXISTS ...`
- `ALTER TABLE ... ADD COLUMN IF NOT EXISTS ...`
- Redis `SET ... NX` for keys that should only be seeded once.
- Check Milvus collection existence before creating it.
- Create JSONB indexes with `CREATE INDEX IF NOT EXISTS ...`.
- Upload S3 objects only when missing or changed.

## Dependencies

- Add frontend dependencies to `package.json`, then run `npm install`. Frontend
  packages are allowed whenever they improve the result; the Python import,
  requirement and virtualenv restrictions below apply to Python actions only.
  The credential and secret rules apply everywhere, `src/` included.
- Python actions may import only the standard library and the libraries the
  OpenServerless Python 3.12 runtime already ships
  ([requirements.txt](https://raw.githubusercontent.com/trustable-ai/openserverless-runtimes/refs/heads/0.9.0/runtime/python/v3.12/requirements.txt)):
  `bcrypt`, `beautifulsoup4` (`bs4`), `boto3`, `feedparser`, `httplib2`,
  `joblib`, `kafka-python`, `langchain`, `langdetect`, `minio`, `nltk`,
  `ollama`, `openai`, `pg8000`, `plotly`, `psycopg`, `pymilvus`,
  `python-dateutil`, `pyyaml` (`yaml`), `redis`, `requests`, and their
  dependencies (e.g. `numpy`, `pandas`, `pydantic`, `httpx`, `python-dotenv`,
  `pycryptodome`). `action-requirements` tells you whether a library is
  available.
- Anything not shipped (e.g. `jwt`, `Pillow`, `scikit-learn`) must be
  implemented in code with the standard library and the shipped libraries.
  Never add a new requirement.
- Never create a virtualenv (`python -m venv`, `virtualenv`, `uv venv`, or any
  `.venv`/`venv` directory) and never create or edit a `requirements.txt`.
  Actions are built and deployed server-side, so a local virtualenv is never
  used at runtime — it only leaves artifacts that Clean has to remove.
  Trustant blocks these attempts.
- If action logs show `ModuleNotFoundError`, fix the dependency or import before
  doing any other validation. Do not mark the feature complete.
- Add PostgreSQL, Redis, S3, Milvus, and secrets with the corresponding
  action/service tool. Do not hardcode credentials and do not manually edit
  generated wrapper code.
- `OPS_USER`, `OPS_PASSWORD`, `OPS_APIHOST`, `OPS_REPO`, and `OPS_SKILLS` are
  Trustant-managed orchestration variables, not application secrets. Never
  pass them to `action-add-secret`, `secret-bind`, `secret-ensure`, or
  `auth-setup`; a secret tool must reject them.

## Data And Service Restrictions

Retrieve the current user with `ops util whoami` when needed. These
restrictions are enforced by the platform:

- PostgreSQL database is named after the user; the default schema is
  `<user>_schema`.
- Milvus database is named after the user.
- MongoDB is never available to Trustant apps; use PostgreSQL `JSONB`.
- Redis keys used by actions must be built with the generated
  `ctx.REDIS_PREFIX`; do not guess `<user>:` manually and do not use naked keys.
- S3 writable buckets are `<user>-data` for private app data and `<user>-web`
  for public web assets.
- The S3 MCP cannot list buckets, so assume only the two user buckets above are
  writable.

## Validation Checklist

End backend-related work with proof:

- After changing an action module, wait for the managed watcher to settle.
- Run `timeout 60 check_openserverless_actions.sh .` after that wait when the
  checker is available. On stale archives, perform only one bounded wait and
  recheck before reporting a watcher failure.
- After changing setup actions, wait for the watcher, pass the checker, and then
  run `ops ide setup`.
- Validate public actions with bounded HTTP checks against
  `http://localhost:5173/api/my/<package>/<action>` from inside this pod.
- For CRUD resources, validate the full create/list/update/delete matrix. Test
  `PUT /api/my/v1/<resource>/<id>` and
  `DELETE /api/my/v1/<resource>/<id>` without relying only on `id` in the JSON
  body, then read back to confirm the updated value or deleted absence.
- For browser-opened or printable endpoints, validate with `curl -i` and prove
  the response status and content type match the browser use case. A direct
  `window.open("/api/my/...")` target for printable HTML must not return
  `application/json`.
- Use `vite.<domain>` only after managed deployment is confirmed and only for
  explicit external browser/ingress checks.
- `ops action invoke` by itself is not enough proof when it only prints an
  activation id such as `ok: invoked ...`; inspect the action result/logs or
  validate through the HTTP endpoint.
- If any action reports `Cannot start action`, `application error`, or
  `developer error`, run `timeout <seconds> ops logs --last` before changing
  strategy.
- If `psql` or a service MCP was used to inspect or repair live database state,
  prove the source setup/action code recreates that state. Runtime state alone
  is not completion proof.
- Verify JSON request fields, method, and headers are visible to the action.
- Verify frontend fetch handling accepts the response shape actually returned.
- Treat editor, LSP, TypeScript, lint, and tool diagnostics as validation
  failures when they mention generated or edited files. Fix the diagnostic, or
  explain why it is stale with a successful bounded command that proves it.
- Use bounded checks such as `timeout <seconds> ...` and `curl`.
- Do not hide validation failures with `|| true`, forced zero exits, or output
  truncation that can mask the first error. Let checks fail loudly, then fix the
  failure.
- For frontend auth flows, validate both route shape and route behavior: root
  path, login path, register path, direct protected route while logged out, and
  protected navigation after login. After submitting valid credentials, assert
  that the protected page is visibly rendered without requiring a reload.
- If validation is impossible, state the blocker instead of asking the user to
  "try it now" with no local proof.
