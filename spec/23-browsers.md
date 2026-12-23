# 23 — Data browsers

Issue #286 (phase B). Code: `main/browse.go` (snapshot, registry, routes, MCP
registration), `main/browse_s3.go`, `main/browse_redis.go`,
`main/browse_milvus.go`, `main/browse_postgres.go`, the views
`main/mcpview-{postgres,redis,milvus,bucket}.html`, the workbench host
`main/web/js/viewhost.js`. Tests: `browse_test.go`, `browse_s3_test.go`,
`browse_redis_test.go` (Redis and Milvus).

Five browsers show the data of the **launched user app's** services:

| Id | Title | Service | View | MCP view tool |
|---|---|---|---|---|
| `postgres` | PostgreSQL | the app's database | `mcpview-postgres.html` | `db_postgres` |
| `redis` | Redis | the app's keys (its prefix) | `mcpview-redis.html` | `db_redis` |
| `milvus` | Milvus | the app's vector database | `mcpview-milvus.html` | `db_milvus` |
| `web` | Web | the app's static S3 bucket | `mcpview-bucket.html` | `bucket_web` |
| `data` | Data | the app's data S3 bucket | `mcpview-bucket.html` | `bucket_data` |

**One HTML file, two hosts.** Each view is a single file with inline CSS/JS and
the `<!--TRUSTANT-BRIDGE-->` mark, which `renderView` replaces with
`mcpview-bridge.js` (`window.TV = {ready, call, data, say, open}`). The view
only calls tools through `TV.call`; it never sees a credential. The same page
is:

1. a **tab of the MCP workbench view** `ui://trustant/workbench.html` on `/mcp`
   (page served by the app-only `view_page {id}`, see
   [22-mcpserver.md](22-mcpserver.md) §6a), and
2. a **tab of the workbench Chat panel** (see [3-app.md](3-app.md) "Chat
   tabs"), where `app.html` acts as a minimal MCP Apps host.

The bucket view is one template served twice: the server replaces
`__TRUSTANT_BUCKET__` in `<body data-bucket="…">` with `web` or `data`.

## 1. Service configuration: the per-app snapshot

`~/.ops/config.json` is global and rewritten by every `ops ide login`, so it may
hold another app's services. Right after the app's login,
`generateLaunchProjectFiles` saves the app's service bindings (`opsConfig`) to
`~/.config/trustant/runtime/<app>/services.json`, mode `0600`, beside the
private `mcp.json`. Every browser call reads that snapshot (the app name is
checked against `namePattern`). An app never launched has none: the error is
"this app has no service configuration yet: launch it once (ops ide login
records its services)". Deleting the app (`DELETE /api/repo`) removes
`runtime/<app>/`, so an app recreated with the same name never connects with
the old credentials.

## 2. Workbench routes (`handleBrowse`, `/api/browse/`)

Behind the session middleware, like every `/api` route (the CSRF header is
added by `trustant-auth.js`).

- `GET /api/browse/status?app=<name>` → `{app, services: {<id>: {configured,
  title, reason?}}}`. `app.html` uses it to disable the browsers whose service
  is missing (the reason is the item's tooltip). Reasons: not launched; no
  PostgreSQL URL; no Redis service/port, or an invalid prefix; no Milvus host;
  no S3 host; no web/data bucket. It also lists `api` (always configured):
  the API tab, see below.
- `GET /api/browse/view/<id>` → the view with the bridge inlined;
  `Content-Security-Policy` (`browseViewCSP`: `default-src 'none'`, inline
  script/style, `data:`/`blob:` images and media, `frame-ancestors 'self'`, and
  `sandbox allow-scripts allow-forms allow-popups allow-downloads` so the page
  has an opaque origin even when opened top-level — the view makes no network
  request of its own), `Cache-Control: no-store`,
  `X-Content-Type-Options: nosniff`. Unknown id → 404; non-GET → 405.
- `POST /api/browse/call {app, name, arguments}` → a `CallToolResult` as JSON
  (`{content, structuredContent?, isError?}`). Unknown tool, invalid app name or
  bad JSON → 400; non-POST → 405. A service error is a **tool error**
  (200, `isError: true`, the message as text), which the view shows. Body
  limit 16 MB; each call has a 30 s timeout.
- **Env tab** (`browseEnvCall`, issue #353). `view/env` is `mcpview-env.html`,
  and `call` takes `env_get` and `env_save` for the given app (no services
  snapshot); `status` lists `env` as always configured. Here `env_save` does not
  redeploy: its result carries `redeploy: true` and the page runs its own
  Redeploy (spec/3-app.md "Env tab").
- **API tab** (`browseAPICall`). `view/api` is the MCP API tab page
  (`mcpview-api.html`, spec/22-mcpserver.md §6a), and `call` also takes its two
  tools for the given app, without the services snapshot: `action_list` (the
  app's functions in `$WORKBENCH_DIR/<app>/packages`, with their URL on the
  app's `OPS_HOST`; no `deployed` field, since only `/mcp` deploys keep
  records) and `app_fetch` (`/api/my/...` only, to that app's `OPS_HOST`). An
  app that is not checked out is a tool error.

Every other `/api/browse/…` path is 404.

## 3. The workbench host (`web/js/viewhost.js`)

`TrustantViewHost.mount(container, id, app)` creates an iframe on
`/api/browse/view/<id>` with `sandbox="allow-scripts allow-forms allow-popups
allow-downloads"` — **never `allow-same-origin`**: the view has an opaque
origin and cannot read the page, its cookies or the session. It speaks the MCP
Apps `ui/*` JSON-RPC of the bridge over `postMessage`, and only from its own
frame:

- `ui/initialize` → protocol `2026-01-26`, host `trustant-workbench`,
  `displayMode: inline`, `theme` (the workbench's light/dark mode);
- `tools/call` → `POST /api/browse/call` with the `app` given to `mount` —
  the name `app.html` fixed at load, never the `NAME` cookie, which opening
  another app in a second tab rewrites; an HTTP error becomes a JSON-RPC error;
- `ui/open-link` → `window.open` for `http(s)` URLs only;
- other requests are refused (`-32601`); notifications are ignored.

The view URL also carries `?theme=<mode>` for the first paint, and
`TrustantViewHost.setTheme(mode)` (called by the workbench's theme toggle)
sends `ui/notifications/host-context-changed` with `{theme}` to every view
still in the page.

**Theme in the views.** `mcpview-bridge.js` sets `data-theme` on the view's
`<html>` from `?theme=`, from `hostContext.theme` in the `ui/initialize` reply
and from `host-context-changed`, so the views also follow MCP clients that send
a theme (Claude Desktop…). The PostgreSQL, Redis, Milvus and bucket views keep
their colours in CSS variables, with `html[data-theme="light"|"dark"]` blocks
in the azure, blue, yellow and orange palette of [3-app.md](3-app.md) "Theme"
(Redis type badges: string azure, hash yellow, list blue, set orange, zset
indigo blue, stream grey — red is never a type colour). Azure is the main
colour: primary buttons, selection, the active tab, and hovered buttons and
focused fields. Without a theme they look as before.

The listener removes itself once the view's iframe is gone. Because the
sandbox has no `allow-modals`, views confirm destructive actions with an
in-page bar, never `confirm()`.

## 4. MCP (`registerMCPBrowseTools`)

Per browser: a **model-visible** view tool (`db_postgres`, …) with
`_meta.ui.resourceUri = ui://trustant/workbench.html`, taking no arguments; the
view opens on the browser's tab (`view: "<id>"` in the result). It
returns a short summary of what the user sees (the result of `pg_schema`,
`redis_scan`, `milvus_collections` or `s3_list` at the root, plus `app` and
`browser`), or the not-configured reason as a tool error (still with `view`).
The page is the tab's `view_page`; there is no per-browser resource.

The **data tools** are **app-only** (`_meta.ui.visibility = ["app"]`): the
views call them, the model does not see them. They run on the current MCP app
(`mcpApp()`). Both hosts share the same Go handlers (`defineBrowseTool`), so a
tool behaves the same in the panel and in an MCP client. A result's text is its
JSON; above 64 KB the text is a one-line summary and the data stays in
`structuredContent`.

The model already reaches these services through the app's own MCP servers
(`postgres__*`, `redis__*`, …, see [22-mcpserver.md](22-mcpserver.md) §6.5);
the browsers are for the user.

## 5. Tools

### S3 — Web and Data (`browse_s3.go`)

A small **SigV4** signer (path-style, region `us-east-1`, service `s3`,
`x-amz-content-sha256` always sent; the request URL is set opaque so Go does not
re-escape the signed path; canonical header values are trimmed and inner
whitespace runs collapsed to one space). No SDK. The `bucket` argument is **only** `web` or
`data`, mapped to `s3.bucket.static` / `s3.bucket.data` of the snapshot: a view
cannot name another bucket. Keys up to 1024 bytes, no control characters.

| Tool | Args | Does |
|---|---|---|
| `s3_list` | `bucket, prefix?, token?` | ListObjectsV2 with `delimiter=/`, 200 keys per page: `{folders, objects: [{key,size,modified}], next_token?}`; the folder marker itself is skipped |
| `s3_preview` | `bucket, key` | text up to 256 KB (`truncated`), or a raster image up to 4 MB as a `data:` URI; SVG is shown as text; otherwise `binary` / `too_large`. An image is never sent cut: one whose key has no image extension is read again with the 4 MB limit, and one larger than that is `too_large` |
| `s3_download` | `bucket, key` | the object base64, **8 MB** max (larger: "use rclone in the Terminal") |
| `s3_upload` | `bucket, key, data (base64), content_type?` | PUT, **10 MB** max; the type defaults from the extension |
| `s3_delete` | `bucket, key` | DELETE |

S3 errors show their `<Message>`.

### Redis (`browse_redis.go`)

A minimal RESP2 client. The connection authenticates as `AUTH <user> <password>`
with the user of `redisUsername` (the prefix without `:`). **Every key is under
the app's prefix**: the view sends keys without it and the server always
prepends it (a key that itself starts with the prefix text round-trips
exactly); `SCAN MATCH` is `prefix+pattern`. The prefix must end with `:` and
contain no glob characters or the glob escape (`*?[]\`), else the browser is disabled. Only the
commands of `browseRedisCommands` can be sent (`AUTH SCAN TYPE PTTL STRLEN
GETRANGE HLEN HSCAN LLEN LRANGE SCARD SSCAN ZCARD ZRANGE XLEN XRANGE SET DEL
EXPIRE PERSIST`).

**Listing.** OpenServerless refuses `SCAN` and `KEYS` to an app's user, because
Redis does not limit them to the keys a user may access. `redis_scan` runs
`SCAN` as the app's user and, only on `NOPERM`, as the Redis administrator: the
password comes from `ops util kubeget wsk/controller
.spec.redis.default.password` for each call and is never stored, logged or sent
to the view. That connection can send `AUTH` and `SCAN` only, `MATCH` always
starts with the app's prefix, and a returned key outside it is dropped. Without
administrator access the reply has no keys and a `listing_error`.

| Tool | Args | Does |
|---|---|---|
| `redis_info` | — | `{prefix}`, without connecting |
| `redis_scan` | `pattern?, cursor?` | SCAN pages (COUNT 200) until 200 keys, the end, or 100 pages, with `TYPE`/`PTTL` per key: `{prefix, keys: [{key,type,ttl_ms}], cursor, done?, listing_error?}` |
| `redis_get` | `key, offset?, cursor?` | type, TTL, length, and a page of the value: string (256 KB), hash/set (one HSCAN/SSCAN page, COUNT 200), list/zset (200 from `offset`), stream (first 100). Non-UTF-8 values come as `{base64}`. The page is read under a byte budget: each element keeps at most 256 KB and the whole reply 8 MB; an element past either is cut, not failed (text ends with `… [truncated, N bytes]`, binary is `{base64, truncated, size}`), and the reply says `elements_truncated` |
| `redis_set` | `key, value, ttl?, nx?` | `SET` a string (256 KB max), `EX ttl` when > 0; with `nx` (`SET … NX`) it only creates the key and fails with "key already exists" |
| `redis_del` | `key` | `DEL` |
| `redis_expire` | `key, ttl` | `EXPIRE`, or `PERSIST` when ttl ≤ 0 |

### Milvus (`browse_milvus.go`)

The RESTful API v2 (`POST /v2/vectordb/...`, Milvus ≥ 2.4) on
`http://<milvus.host>:<port|19530>`, with `Authorization: Bearer <token>` and
`dbName` from the snapshot. A reply with `code != 0` is an error. Numeric arrays
longer than 8 (embeddings) are shortened to `{vector: [first 8], dim}`.

| Tool | Args | Does |
|---|---|---|
| `milvus_collections` | — | names, with `rows` and `load_state` for the first 100 |
| `milvus_describe` | `collection` | `collections/describe` |
| `milvus_query` | `collection, filter?, output_fields?, limit?, offset?` | `entities/query`, limit ≤ 100, fields default `*` |
| `milvus_delete` | `collection, filter` | `entities/delete`; a filter is required |

### PostgreSQL (`browse_postgres.go`)

`github.com/jackc/pgx/v5` (pure Go, MIT), one connection per call
(`application_name=trustant-browser`, 5 s connect timeout). Each statement runs
in a transaction, **read-only and rolled back unless `write`**:
`BEGIN READ ONLY`, then `set_config('statement_timeout', '15000', true)` first
(so a later `SET TRANSACTION READ WRITE` is refused), then the statement in
`QueryExecModeExec` (the extended protocol: one statement only, so
`COMMIT; …` cannot leave the transaction). Results are text format, exactly as
PostgreSQL prints them. Caps: 500 rows, 2 KB per cell (`…`), about 1 MB per
reply (`truncated`). When a cap is hit a read-only query is
cancelled (`CancelRequest`) so closing the rows does not download the rest of
the result; a `write` statement is never cancelled (that would abort it), it
finishes and the rest is drained. This guard protects the user from a slip; it is not a
security boundary (the agent has full access through its MCP server).

| Tool | Args | Does |
|---|---|---|
| `pg_schema` | — | schemas (not `pg_*`/`information_schema`) with tables, views, materialized and foreign tables and estimated rows |
| `pg_columns` | `schema, table` | name, type, nullable, default, primary key |
| `pg_rows` | `schema, table, offset?, limit?, order?, desc?` | `SELECT *` with quoted identifiers, limit ≤ 500 (default 100) |
| `pg_query` | `sql, write?` | one statement; a read-only refusal adds "turn on Allow writes to change data" |

## 6. Views

All views: header with title and status, an error line, an in-page confirm bar
for destructive actions, responsive (side list above the content under
~560 px), styled like the other `mcpview-*` pages.

- **PostgreSQL**: schema tree (collapsible) → **Data** (100-row pages, click a
  header to sort), **Columns**, **SQL** (Ctrl+Enter runs; **Allow writes**
  checkbox, confirmed before running; shows command, rows, time, and whether it
  was rolled back or committed).
- **Redis**: the app's prefix as a fixed label before the pattern and key fields
  (a typed prefix is removed once), also when Redis fails; with a
  `listing_error`, a field that opens a key by its exact name; pattern + Scan, key list with type badge and TTL, **Load more**
  until the scan is done; value viewer per type with paging; string edit
  (disabled when truncated or binary), TTL set/remove, delete (confirmed);
  **New key** creates a string with `nx`, so it never replaces an existing
  key of any type (or its TTL); **Save** of an open key keeps a plain `SET`.
- **Milvus**: collections with rows and load state → **Data** (filter, output
  fields, 100-row pages, **Delete matching** confirmed) and **Schema** (fields,
  indexes, raw JSON).
- **Web / Data**: breadcrumbs, folders and objects, **Load more**, a side
  preview (text, image, or "binary"), **Download** (a `blob:` link),
  **Delete** (confirmed), **Upload** and drag-and-drop into the current folder
  (10 MB per file).

## 7. Out of scope

- MongoDB and other services; creating tables or collections from the views
  (use SQL, or the agent).
- Objects over 8 MB to download or 10 MB to upload (rclone in the Terminal).
