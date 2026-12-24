This file describes the configuration system and the configure.go module.

# Layered Configuration

Configuration uses a two-layer system based on `trustant.json`:

1. **Base config** (`trustant.json` in the app root directory) — immutable defaults shipped with the application
2. **Workspace config** (`<WorkspaceDir>/trustant.json`) — user overrides, created on first save or migration

Loading merges both layers: workspace fields override base fields. Maps (models, env) are merged key-by-key. The workspace file only needs to contain overrides and the `apps` section.

## trustant.json structure

```json
{
    "provider": "ollama" | "trustant" | "private",
    "base_url": "<provider base URL>",
    "api_key": "<provider API key>",
    "license": "lic_...",
    "license_host": "https://api.example.com",
    "license_email": "you@example.com",
    "provisioning_token": "<secret, never returned to the browser>",
    "models": {
        "<model-name>": {
            "maxToken": 262144,
            "maxOutput": 8192
        }
    },
    "pi": {
        "default": "<chosen Pi model name>"
    },
    "notebook": {
        "repository": "trustable-ai/templates",
        "ref": "main"
    },
    "predefined_env": {
        "SHARED_API_KEY": "<value offered when an app asks for this name>"
    },
    "apps": {
        "<app-name>": {
            "password": "<ops user password>",
            "development": {
                "OPS_USER": "<app-name>",
                "OPS_APIHOST": "<cluster-apihost>",
                "CUSTOM_VAR": "dev-value"
            },
            "production": {
                "OPS_APIHOST": "https://prod.example.com"
            }
        }
    },
    "current": "<currently launched app name or empty>"
}
```

- `provider` — `ollama`, `trustant`, or `private`. Set on first run by the provider-choice screen on the splash page. Workspace-only field (not in base config). Whether the user can publish is determined at request time by the installed license (see [6-publish.md](6-publish.md) and [14-license.md](14-license.md)) — there is no separate `publishing` flag, and `api_key` has no bearing on publishing.
- `base_url` and `api_key` — top-level provider credentials. Set when a provider is chosen:
  - **Ollama** — `api_key = "dummy"`. `base_url` depends on the Ollama mode picked on the splash sub-modal (see "Ollama mode selection"). For **internal** Ollama it is fixed to `http://localhost:11434/v1`; for **own host** the user enters host and port and `base_url` becomes `http://<host>:<port>/v1`. Scheme is always `http://` and path is always `/v1` — no HTTPS, no auth, no other paths.
  - **Trustant** — taken from the registration message posted by the ai-proxy iframe (`{ base_url, api_key }`), see [1-index.md](1-index.md).
  - **Private AI** — both are supplied by the user in the Private AI dialog on the splash (see [1-index.md](1-index.md)). `base_url` is any OpenAI-compatible endpoint matching `^https?://[^\s]+/v1/?$` — the `/v1` suffix is mandatory so `/models` and `/chat/completions` resolve. `api_key` is optional and is persisted as `"dummy"` when left empty, because Pi requires a non-empty value to consider the provider configured (see [pi.md](pi.md)).
  There is **no** global `env` section in `trustant.json`, and no global block is ever merged into an application. Environment variables live only inside each app under `apps.<name>.development` / `apps.<name>.production`. The separate `predefined_env` map is **not** an exception: it is a palette of values the user is *offered*, never applied — see "Predefined environment variables" below.
- `license`, `license_host`, `license_email`, `provisioning_token` — workspace-only. The license and the "Create App on <host>" provisioning settings; host and email are seeded from the license when it is saved and are edited in the License card. See [14-license.md](14-license.md#provisioning-settings).
- `models` — the model list for the **currently selected provider**, copied from the cached model catalog (see "Model catalog" below). The previous `ollama` key is removed; the same shape is now provider-agnostic and is rewritten when the user switches provider.

  Each entry is an object of optional limits. Two of them are **user-editable per model** in Configure, for every provider:

  - `maxToken` — the context window. Falls back to `maxInput`, then to **128000**.
  - `maxOutput` — the output budget. Falls back to **32768**.

  Both are written to Pi's `models.json` as `contextWindow` / `maxTokens` (see [pi.md](pi.md)). An absent key means "use the default"; clearing a field in the UI deletes the key rather than storing `0`, since the Go side treats absent and zero identically and a stored `0` would only mislead whoever reads this file.

  A legacy form exists where the whole entry is a string context size — `"<model-name>": "256K"` — which is still parsed into `maxToken` on read. It is never written.
- `pi.default` — must be a name that exists as a key in `models`. The
  configurator UI presents it as a single dropdown populated from `models`.
  Legacy `opencode.default` and `opencode.small` are ignored rather than
  migrated; a missing `pi.default` sends the user to `configure.html?setup=1`
  from both the splash and the application list, before any model probe runs.
- `apps.<name>.templates` — the notebook/templates repository inherited from the
  application starter this app was created from (see [15-starters.md](15-starters.md)).
  It overrides `notebook.repository` for that app only; when absent or empty the
  app uses the global value. Workspace-layer only, written by `POST /api/repo`
  and omitted from the JSON when empty.
- `notebook.repository` and `notebook.ref` — the global GitHub source consumed
  by notebook workflows in every launched TruACP session, unless the launched app
  overrides the repository via `apps.<name>.templates`. The defaults are
  `trustable-ai/templates` and `main`. The write token is deliberately absent
  from `trustant.json`: Configure stores it as a mode-`0600` workspace secret
  under `<WorkspaceDir>/.trustant/secrets/` and the API exposes only
  `notebook.has_token`.
- `AIP_REGISTER_URL` (environment variable, **mandatory** at startup; preflight fails if unset) — base URL of the ai-proxy registration UI. The splash page loads it in an iframe when the user picks Trustant Cloud; the top-up form lives at `<AIP_REGISTER_URL>/top-up`. The registration URL is configured **only** via this env var; there is no JSON field. `loadTrustantConfig` exposes it on the returned config as `register_url` (read-only, not persisted) so the frontend can read it via `GET /api/configuration`.
- `AIP_BASE_URL` (environment variable, **mandatory** at startup; preflight fails if unset) — base URL of the ai-proxy JSON API. The backend uses it directly for `/api/credits` and `/api/topup` — no `/v1`/`/v2` rewriting happens. `/api/status` does not use it (see [status_check.md](status_check.md)). Server-side only; not exposed on the config returned to the frontend.

The base config has no `apps` or `provider` section. Those live only in the workspace config.

There is no top-level `testmodel` field. The model used for the say-OK
connection test is always `pi.default`.

All fields in the workspace config use `omitempty` — absent fields inherit from the base.

## Model catalog

The trustable-app fetches the per-provider model catalog via `GET /api/status`, which reads `https://trustant.ai/status.json` (see [status_check.md](status_check.md)). Shape (one block per provider):

```json
{
    "trustant": { "modelsVersion": <int>, "default": "<id>", "small": "<id>", "models": { ... } },
    "ollama":    { "modelsVersion": <int>, "default": "<id>", "small": "<id>", "models": { ... } }
}
```

Each `models` entry may use the legacy limits-only shape or the richer policy
shape:

```json
{
  "maxToken": 240000,
  "maxInput": 120000,
  "maxOutput": 120000,
  "reasoning": true,
  "thinkingLevelMap": {
    "high": "high",
    "xhigh": "xhigh"
  },
  "enabled": true,
  "recommended": true,
  "roles": ["coding", "agent"],
  "reason": ""
}
```

`enabled`, `recommended`, `roles`, and `reason` are optional and
backward-compatible. They describe whether a model is suitable for Pi
agent work, not whether the upstream provider exposes it. If `enabled` is
`false`, the model must remain visible in the provider model table for
diagnostics but must not be selectable as `pi.default`. Roles such as
`embedding`, `embed`, `rerank`, or `vector` also make a model non-selectable
for Pi. Roles such as `coding`,
`agent`, `chat`, or the historical catalog capability `opencode` explicitly
mark a model as selectable.

`reasoning` and `thinkingLevelMap` are optional Pi capability metadata.
`reasoning: true` enables Pi's standard effort levels through `high`.
Extended `xhigh` is available only when the model explicitly publishes a
non-null `thinkingLevelMap.xhigh`; a missing or null entry must never be
presented as Extra high. Trustant Cloud is the managed compatibility
exception: its OpenAI-compatible proxy supports the standard `high`
reasoning-effort contract for coding models, so the Pi writer treats a missing
`reasoning` value as `true` for provider `trustant`. Ollama and
user-provided endpoints (including Private AI) remain capability-driven and are not assumed to support
reasoning. An explicit `reasoning: false` always wins, including for Trustant
Cloud.

These flags only decide what Pi itself sends. The user controls thinking per
browser with TruACP's **Thinking** selector (`none`, `true`, `false`, `low`,
`medium`, `high`; default `true`), which the managed Pi extension applies by
rewriting `reasoning_effort` on every provider request — see "Pi Thinking
selector" in `acp/SPEC.md`. That is how an Ollama model declared
`reasoning: false` can still be sent `reasoning_effort: "none"`, which GLM on
Ollama needs to stop returning tool calls as raw text.

When a provider does not return policy metadata (for example Private AI or
own-host Ollama discovery), Trustant applies a conservative local policy:
embedding/rerank/vector models, obvious tiny/small non-agent models, vision,
audio and TTS/Whisper-style models are hidden from the Pi dropdown. They may
still appear in the provider model table because availability and suitability
are different facts. Model **size is not filtered** (issue #233): any chat model
the endpoint serves (e.g. `qwen3:14b`, `deepseek-r1:7b`) is offered, since the
only real limit is the user's GPU VRAM, which Trustant does not police.

There is no longer a top-level `version` field driving reselect — the previous `<WorkspaceDir>/models.json` cache and the catalog-level version check have been retired in favor of the per-provider `modelsVersion` mechanism below.

### Version tracking (per provider)

The workspace `trustant.json` carries a `model_versions` map: `{ "ollama"?: int, "trustant"?: int }`. Each entry caches the `modelsVersion` that was current when the user last saved (or first seeded) that provider's models.

On every page load that depends on a chosen provider (splash, applist), the frontend fetches `/api/status` and compares `status[provider].modelsVersion` against `config.model_versions[provider]`:

- **First run / no recorded version** — write the value into `model_versions` on first save and proceed.
- **Same version** — proceed normally.
- **Version changed** — persist the new value to `model_versions[provider]` and redirect to `configure.html?reselect=1` so the user re-picks `pi.default` from the refreshed catalog. The redirect happens *before* the splash configuration flow runs.

The provider catalog's `default` value is not a freshness signal. It seeds
`pi.default` for a new provider and is used as a fallback only when the saved
model no longer exists after a real `modelsVersion` change. If the saved model
still exists, preserve it across the refresh. A user-selected `pi.default` that
differs from `status[provider].default` must not trigger a redirect.

### Exception — own-host Ollama

When `provider == "ollama"` **and** `base_url` resolves to a non-localhost host (see "Detecting own-host Ollama" below), the reselect redirect is suppressed. Own-host Ollama gets its models by calling `POST /api/discover-models` against the user's machine; the proxy catalog never appears in their UI, so catalog drift cannot invalidate their choices. `model_versions.ollama` is still recorded but never used to trigger a reselect for this mode.

Internal Ollama (localhost `base_url`) and Trustant are catalog-backed and **do** trigger the redirect when `modelsVersion` bumps. This is a deliberate change from the previous "all-Ollama is exempt" rule.

The `Refresh` button in the configure UI is also hidden whenever the active config is own-host Ollama (it re-fetches the catalog and would otherwise overwrite the user's discovered model list).

### Internal Ollama — locally installed models (issue #233)

For internal Ollama the model list is the `status.ollama` catalog **plus every
model installed on the built-in Ollama** (`GET <OLLAMA_ENDPOINT>/api/tags`), of
any size — e.g. a user's `ollama pull deepseek-r1:7b`. The server merges them
(`mergeLocalOllamaModels`) in `GET /api/configuration` and in `POST
/api/configuration` before validation, so catalog re-seeds from splash/applist
never drop them and a local model can be saved as `pi.default`. Names are
matched with `:latest` normalisation; catalog entries keep their limits, new
ones get the Pi defaults (128K context, 32K output). An unreachable Ollama is
logged and ignored. A removed row that is still installed reappears on the next
load — uninstall it from Ollama instead. Own-host Ollama and Private AI are not
affected: they already list everything through `/api/discover-models`.

### Detecting own-host Ollama

The runtime distinguishes the two Ollama modes from `cfg.base_url` alone (no separate flag is stored on disk):

- **Internal** — `base_url` is empty, or its host is `localhost`, `127.0.0.1`, or `ollama` (the embedded-server hostname).
- **Own host** — `base_url` parses as a URL with any other host.

This single rule is reused by:

- the modelsVersion reselect-suppression check above,
- Step 2 of `GET /api/configure` (skip model-pull on non-localhost),
- `POST /api/discover-models`, which explicitly rejects `localhost` / `127.0.0.1` for Ollama mode (Trustant runs inside a VM and a loopback there is not the user's loopback).

### Per-provider seeding

When the user picks a provider on the choice screen (or when the configure UI's "Change Provider" button completes a switch), the workspace `trustant.json` is rewritten with:

- `provider` — the chosen value
- `models` — `status.<provider>.models` verbatim
- `pi.default` — `status.<provider>.default` (the user can override it in Configure)
- `model_versions[provider]` — `status.<provider>.modelsVersion`

Switching provider replaces the model list **and** the Pi default from the
catalog.

Trustant Cloud and internal Ollama are catalog-backed. Their status section
must contain at least one model, a non-empty default, and that default must
exist in the model map before the provider choice can be persisted. The backend
also rejects an empty Trustant Cloud catalog, so a stale frontend or partial
status response cannot save a configuration that fails later in
`/api/testmodel`.

**Own-host Ollama is the seeding exception:** an empty `models` map and empty
`pi.default` are persisted; the user populates both via the Test button on
`configure.html?ollama=own`. `model_versions.ollama` is still seeded from the
current `status.ollama.modelsVersion`.

## Ollama mode selection

Picking **Cloud AI** on the splash provider-choice modal always selects the
internal Ollama server: `base_url = "http://localhost:11434/v1"`, `models` and
`pi.default` seeded from `status.ollama` (see "Per-provider seeding"), and `GET
/api/configure` proceeds to check connectivity and pull each model. There is no
mode sub-modal.

Pointing Trustant at a user-supplied Ollama host is superseded by the **Private
AI** card, which accepts any OpenAI-compatible endpoint (Ollama's `/v1` included)
and discovers its models the same way. The splash therefore never persists a new
own-host Ollama configuration.

The own-host machinery below is retained for **workspaces already configured
that way** before this change: `configure.html?ollama=own` still renders the
host editor, `resolveOllamaRoot` still resolves a non-localhost host, and the
reselect exemption in "Exception — own-host Ollama" still applies. Those paths
are no longer reachable from a first-run provider choice.

On `configure.html?ollama=own` the Ollama Host section is shown with empty inputs, three help bullets ("Provide the IP of your local machine or intranet server (NOT 127.0.0.1)", "Enable network access on that machine", "It must be accessible via HTTP without authentication") and a **Test** button. Clicking **Test** builds `base_url = "http://<host>:<port>/v1"` from the inputs and calls `POST /api/discover-models` with that `base_url` and `api_key = "dummy"`. On success the frontend writes the same `base_url` into `config.base_url`, replaces `config.models` with one entry per discovered model using default limits `{maxToken: 128000, maxOutput: 32768}`, and resets `config.pi.default` so the user makes an explicit selection.

After **Save & Configure**, `GET /api/configure` reaches the user's host (via `cfg.base_url` stripped of `/v1`) for the connectivity check and for capability discovery via `/api/show`. The model-pull loop (Step 2) is **skipped** when the resolved host is not localhost — the user's host already has the models installed locally; pulling them again would be wasteful. The stream emits `OK: Skipping model pull (using your own Ollama host — models are already installed there)` instead.

## Private AI endpoint

The user supplies an OpenAI-compatible endpoint in the Private AI dialog on the
splash (see [1-index.md](1-index.md)). There is no reachability pre-check and no
registration iframe: the dialog itself calls `POST /api/discover-models`, so an
endpoint that answers with no models is never persisted.

`base_url` must match `^https?://[^\s]+/v1/?$` — the `/v1` suffix is mandatory so
`/models` and `/chat/completions` resolve. `api_key` is optional and is stored as
`"dummy"` when left empty. An `https://` endpoint with no key asks for
confirmation; an `http://` one does not.

Discovery runs in the dialog, but `pi.default` is **not** seeded from it: a
user-supplied endpoint publishes no metadata saying which model is suitable for
coding, so guessing the first one would silently select an embedding or tiny
model. The splash persists `pi.default: ""`, alerts that a default model must be
chosen, and routes to `configure.html?setup=1` — like own-host Ollama, setup
completes on the configure screen. The splash Configuration flow does not run on
that turn (there is nothing to probe without a default model).

On the configure screen the **Private AI Endpoint** section shows the stored
`base_url` as a **read-only** note (the value is user-supplied, unlike the fixed
internal-Ollama host, but is changed by re-picking the provider rather than
edited in place — keeping this issue's diff contained). `loadPrivateModels`
calls `POST /api/discover-models` with the stored `base_url` and `api_key`,
populating `config.models` with one entry per discovered model using default
limits `{maxToken: 128000, maxOutput: 32768}` while preserving any
previously-saved limits and Pi selection. The model table is **editable**
(Add/Remove, like own-host Ollama); the `/api/status` **Refresh** button is
hidden (there is no `status.private` catalog). `model_versions` and the
`?reselect=1` redirect do not apply (discover-models-backed, like own-host
Ollama). **Save & Configure** runs the say-OK test against the stored
endpoint's `/chat/completions`.

## POST /api/discover-models

Server-side proxy that lets the configure UI discover the models a given OpenAI-compatible provider exposes, without browser CORS or mixed-content issues. The endpoint is **provider-agnostic** — it hits `<base_url>/models` on whatever the caller passes. (The Test button in the UI is currently shown only for own-host Ollama; the endpoint itself does not enforce that.)

Request body (JSON):

```json
{ "base_url": "http://<host>:<port>/v1", "api_key": "..." }
```

- `base_url` — required. Must be a parseable URL. When the in-progress config indicates Ollama mode (`provider == "ollama"` on the saved config), the host must NOT be `127.0.0.1` / `localhost` — rejected with HTTP 400 because Trustant runs inside a VM and a loopback there is not the user's loopback. For non-Ollama providers any host is accepted.
- `api_key` — optional. If non-empty and not the literal string `"dummy"`, the backend sends `Authorization: Bearer <api_key>` on the upstream request. Otherwise no auth header is sent (matches the current Ollama-on-LAN behavior).

Backend behavior:

1. Issue `GET <base_url>/models` with a short timeout (5 seconds).
2. Parse the OpenAI-compatible response `{ "object": "list", "data": [{ "id": "<model>", ... }, ...] }`.
3. Return `{ "models": ["<id1>", "<id2>", ...] }` sorted alphabetically.

On any failure return `{ "error": "<message>" }` with an HTTP status reflecting the cause (400 for bad input, 502/504 for upstream failures, 500 for parse errors).

The endpoint is purely a read — it does not write to `trustant.json`. The frontend takes the returned model list, builds the new `config.models` map with default limits, resets `config.pi.default`, and saves via `POST /api/configuration` as usual.

This endpoint replaces the previous `GET /api/ollama-tags?host=&port=` (which was Ollama-specific in name only — it already hit the OpenAI-compatible `/v1/models` endpoint). The old route is removed; callers must use `POST /api/discover-models`.

## Config loading functions

- `loadBaseConfig()` — reads app-root `trustant.json`
- `loadWorkspaceConfig()` — reads `<WorkspaceDir>/trustant.json` (returns empty if missing)
- `mergeConfigs(base, override)` — merges workspace overrides onto base
- `loadTrustantConfig()` — returns the merged result (base + workspace)
- `saveWorkspaceConfig(cfg)` — writes only the workspace file

## Per-app .env generation

`.env` and `.env.production` files in the workbench are **generated artifacts**, not sources of truth. They are regenerated from the merged config:

- When an app is launched (`GET /api/launch/<name>`)
- When app config is saved (`POST /api/appconfig/<name>`)
- When global config is saved (`POST /api/configuration`)

Generation is a **no-op when the app has no workbench checkout**. An app can be
configured before it has ever been launched — a fresh clone lives in the
workspace with no checkout, and the missing-variable flow sends the user to the
env editor in exactly that state. There is nowhere to write yet and nothing is
lost: launch regenerates `.env`, `.env.production`, and `.env.dist` immediately
after cloning workspace → workbench. Saving config for a not-yet-launched app
must therefore succeed silently, not log a write failure.

The Trustant configuration UI and these server-side generators are the only
owners of application env files. Coding agents and MCP servers must treat
`.env` and `.env.production` as immutable: they may not read, create, edit,
import, synchronize, or regenerate them. A missing application value is
reported to the user, who may add it through the Trustant app config UI.

New variables must not be added to generated app `.env` / `.env.production`,
the per-app config `development` / `production` maps, or env-generation code
unless the user explicitly authorizes that exact variable in the current
conversation. Do not infer new env keys from MCP availability, service
capabilities, model behavior, or convenience for generated code.

The function `generateAppEnvFiles(appName)` builds the workbench `.env` from:
1. Fixed vars: `OPS_USER=<appName>`, `OPS_PASSWORD=<from apps.password>`,

2. The OPS_APIHOST is set in this order
- by env variables OPS_APIHOST/APIHOST/TRUSTANT_DEFAULT_APIHOST/OPERATOR_CONFIG_APIHOST
- on Mac by the content of file ~/Library/Application Support/Trustant/apihost if the file is present
- on Windows by the content of %APPDATA%/Trustant/apihost  if it is present
- on Linux by the content of ${XDG_CONFIG_HOME:-$HOME/.config}/trustant/apihost if it is present.
  There is no Trustant macOS app on Linux, so this is where the native path of
  `start.sh` writes it (see [start.md](start.md)); this case must not be left
  unresolved, or the value written there is silently ignored in favour of the
  default below.
- defaults to http://miniops.me

`OPS_APIHOST` configures Trustant and `ops ide` orchestration. It is not an
application secret and must never be propagated into an action wrapper as
`#--param OPS_APIHOST "$OPS_APIHOST"` or exposed as `ctx.OPS_APIHOST`.
Browser application code uses relative `/api/my/...` URLs, while action modules
use generated service bindings directly.

3. Per-app `development` overrides

4. Service runtime bindings from official OpenServerless config are not written
   to `.env`. Trustant never uses MongoDB (issue #230): even when
   `~/.ops/config.json` carries a MongoDB block, no `MONGODB_URI` is passed to
   TruACP/Pi, `ops ide deploy` or `ops ide devel`. `MONGODB_URI` stays a
   reserved key (`isServiceRuntimeEnvKey`) so a stale value in an app `.env` is
   never written or propagated.

Production `.env.production` is written from the per-app `production` values.

There is no global `env` section: environment variables for an app come only from the fixed vars above and the per-app `development` / `production` maps. `predefined_env` is **not** an input to `generateAppEnvFiles` — a predefined value reaches a generated `.env` only after the user has copied it into the app's `development` map through the editor, at which point it is an ordinary per-app value like any other.

`regenerateAllAppEnvFiles()` iterates all apps and regenerates for each that has a workbench directory.

## .env.dist — the committed import declaration

`$WORKBENCH_DIR/<name>/.env.dist` is the **committed** counterpart of `.env`: it
declares which variables the app needs but does not have values for, so a repo
cloned anywhere else can be told what to supply.

**It is a source file, not a generated one.** It used to be written by
`generateAppEnvFiles` from the app's configured variable names on every launch,
with values blanked. It is now written by the user, through the **Import** tab of
the Share dialog, and its value field carries a matching pattern against the
shared pool. The generator is gone — it would erase the user's patterns on every
launch. See [19-import.md](19-import.md) for the format and the resolution rules.

- One `NAME=PATTERN` per line, in the order the user arranged them. An empty
  pattern is an exact match by name, which is what every pre-existing `.env.dist`
  contains, so old files keep working unchanged.
- **Values are never written here.** The file is committed and pushed; a pattern
  names a pool entry, it is not a value.
- The fixed `OPS_*` keys (`OPS_USER`, `OPS_PASSWORD`, `OPS_APIHOST`, `OPS_REPO`,
  `OPS_SKILLS`) are **rejected**. The server supplies them on every launch from
  the workspace config, never from user input, so declaring them would state a
  requirement the user is neither able nor ever asked to satisfy. They are also
  ignored when a foreign manifest happens to list them.
- Keys excluded from `.env` are excluded here too: `isServiceRuntimeEnvKey`
  (currently only the legacy `MONGODB_URI`).
- When nothing is left to declare, **no file is written**, and a stale manifest
  is removed. An app that imports nothing declares no contract; a zero-byte
  committed file would assert one.
- `writeEnvDistBindings` reports whether the content changed, so an unchanged
  manifest is not rewritten and the auto-commit is skipped.

### Auto-commit

When the Import tab saves, the server stages and commits the manifest itself
(`commitEnvDist`), rather than leaving it dirty until the user next saves code.
The manifest is the contract a clone reads. This mirrors the managed `.gitignore`
commit described in [13-gitignore.md](13-gitignore.md) and carries the same
constraints:

- Only when the content actually changed — otherwise every save would attempt an
  empty commit.
- Scoped pathspec (`git add -- .env.dist`, `git commit -- .env.dist`): the
  commit contains that one file and never sweeps up the user's dirty work.
- Best-effort and non-fatal. A missing git identity, a rejecting hook, or a
  workbench that is not yet a git repository is logged and ignored.
- It never pushes. The commit reaches the workspace bare repo through the
  normal save/push path.

`.gitignore` already ignores `.env` and `.env.production` and carries an
explicit `!.env.dist` negation after them (see [13-gitignore.md](13-gitignore.md)),
which is what keeps the manifest tracked while the generated secrets stay out.

## Missing variables

**Every variable must have a value before the app launches.** A variable is
unresolved when it has no value of its own and the shared pool cannot supply one
through its `.env.dist` binding. `pendingImports(appName)` returns them, and the
launch opens the resolution popup instead of starting the app — see
[19-import.md](19-import.md) and [4-launch.md](4-launch.md).

Only development values are checked. Production values are a publish-time concern
and are not gated at launch.

`missingAppEnvKeys` and `seedMissingEnvKeys` are **gone**. The latter seeded
unresolved names into `apps.<name>.development` as empty entries so the env
editor would render them as blank rows; blank rows are now illegal there.

### Imported rows in the env editor

Both columns of an imported variable render a pull-down of shared variables: the
Development column from the development pool, the Production column from the
production pool of the app's `OPS_APIHOST` (`prod_source`, `prod_matches`,
`prod_host`). Saving never replaces a stored `${{X}}` reference with the value it
displays. See [19-import.md](19-import.md#re-opening).

### The env editor holds no empty values

`POST /api/appconfig/<name>` **refuses** a variable whose development and
production values are both empty, with 400 and a message naming it. The two files
are disjoint:

| | `.env` (Env editor) | `.env.dist` (Import tab) |
|---|---|---|
| holds | variables **with a value** | variables **to be imported** |
| rejects | empty values | a name already valued in `.env` |

A row declared in `.env.dist` is exempt: an unresolved import legitimately
arrives with no value, and the popup is what fills it.

The refusal is **total** — one bad row writes nothing, so a partial save can
never leave the two files overlapping. Rows with an empty **name** are still
discarded silently.

A variable bound to a shared variable stores a `${{NAME}}` **reference** as its
value (see [19-import.md](19-import.md)). Because the binding *is* the value, it
travels with its own row and needs no special handling here.

## Shared variables (`predefined_env`)

`predefined_env` is a workspace-level map of name→value pairs shown on the
Configure page as **Shared Variables**. It exists so that values used across
applications — an API key, a shared endpoint, a service credential published by
another app — do not have to be retyped for every imported or newly created app.

The **config key is still `predefined_env`** and the endpoint is still
`/api/predefined-env`. Only the user-facing label changed; renaming the wire
format would break every existing installation's `trustant.json`.

It holds two kinds of entry:

- values the user typed on the Configure page;
- values resolved from applications' `.env.shared` declarations, named
  `<APP>__<NAME>` (see [18-shared.md](18-shared.md)). These are shown read-only
  and are refreshed on every launch; the user edits them with that application's
  **Share** button.

### Configure-owned entries: the AI endpoint (issue #329)

A successful configure writes the system's own AI settings into the pool, so
any app can import them:

| Variable | Value |
|---|---|
| `AI_BASE_URL` | the resolved OpenAI-compatible base URL given to Pi (the provider `base_url`, or the Ollama root + `/v1`) |
| `AI_API_KEY` | the provider `api_key` (`dummy` when empty, as for Pi) |
| `AI_CHAT_MODEL` | the selected model, `pi.default` |

`syncAISharedVariables` runs next to the global Pi write, so only after the
model probe succeeded, in both `GET /api/configure` (which streams
`OK: Shared variables AI_BASE_URL, AI_API_KEY, AI_CHAT_MODEL set`) and
`POST /api/configuration`. A failed probe leaves the previous values. The names
are system-owned: every successful configure overwrites them, also after an
edit on the card, and they are written after the payload is saved, so a stale
`predefined_env` echoed by the page cannot win. When a value changed the
per-app `.env` files are regenerated. They are ordinary pool entries otherwise:
an app sees one only when it declares the name.

`AI_*` in `main/.env` never reach the pool by themselves: they only pre-fill the
Private AI form ([347-ai-env-defaults.md](347-ai-env-defaults.md)), and the pool
gets the values of the provider the user then configures.

### It is applied only to a variable the app already declares

The pool is an input to `.env` generation, but a **narrow** one:

- `generateAppEnvFiles` fills a variable whose value is **empty** and whose name
  the app **already declares**, in `apps.<name>.development` for `.env` and in
  `apps.<name>.production` (from the target host's pool) for `.env.production`.
  Imports and `${{ref}}` choices reach `.env.production` resolved against that
  host ([19-import.md](19-import.md#production-publish)). A value the user typed
  always wins.
- The pool is **never a source of new variables**. An app that does not name a
  pool variable never sees it, so an app's `.env` stays what its own config
  declares.
- `pendingImports` consults the pool for the same reason: a declared name the
  pool can satisfy is about to be filled, so it is not missing and must not block
  the launch. The launch path refreshes the pool *before* this check.
- A name declared in `.env.dist` and resolvable from the pool reaches `.env`
  without ever entering the app config — see [19-import.md](19-import.md).
  Nothing is seeded into the config as an empty row any more.

The **Add from shared** button in the env editor is how a user adds a pool name
an app does not yet declare. An app-produced name is added with an empty value
on purpose; a hand-typed palette entry carries its value, because nothing else
will ever supply it.

### The production pool: `shared_production`

`shared_production` is a map of apihost → producing app → name → value. Service
credentials on `api.nuvolaris.io` have nothing to do with those on
`openserverless.dev` — same name, different cluster, different secret — so one
flat map would hand an app the wrong cluster's credentials. Host keys are
normalized by `sharedHostKey`. It is written only by a publish, which replaces
the publishing app's map for that host; see [6-publish.md](6-publish.md) and
[18-shared.md](18-shared.md). The legacy flat `predefined_env_production` is
migrated into it on load and dropped on the next save.

Layering follows `models` / `model_versions` rather than the whole-map
replacement used for `apps`: host by host, then app by app; within one app the
workspace map replaces the base one whole.

### GET /api/predefined-env

Returns `{"vars": [...], "production": {"<host>": {"<app>": [...]}}}` from the **merged**
config, sorted by name so the table renders in a stable order. Each entry is
`{"name", "value"}` plus `"app"` when the value is app-produced — that is how the
page knows which rows it may not edit.

### POST /api/predefined-env

Accepts the same shape and replaces the whole set, writing only `predefined_env`
on the workspace config.

- Names must match `^[A-Za-z_][A-Za-z0-9_]*$` — what a shell and a `.env` file
  accept. A bad name is **400** and the response names the offending key.
- Duplicate names are **400**.
- Rows with a blank name are dropped: that is how the table represents a row the
  user has not filled in yet, and it must not fail the save they just asked for.
- An empty **value** is kept. It records the name as predefined without yet
  having anything to offer, and will not satisfy a required variable.
- More than 256 entries is **400**, so the config file cannot become a data
  store.

This is a separate endpoint rather than part of `POST /api/configuration`
because that handler runs a model connectivity probe on every call and the
Configure page navigates to the app list when it succeeds. Editing an
environment variable must do neither.

App-produced entries are **carried over** from the stored set, whatever the
request contains. The page receives them read-only but posts the whole set, so
honouring an omission would let a stale tab silently drop a live export — and
the next refresh would undo the edit anyway. To remove one, use the DELETE
below.

### DELETE /api/predefined-env?name=&lt;NAME&gt;

Removes **one** variable, from `predefined_env` and from every host and app in
`shared_production`, whether it is app-produced or typed by hand.
Responds `{"status":"deleted","removed":<n>}`.

- A missing or blank `name` is **400**: an empty name must never be read as
  "remove everything".
- Removing a name that is not in the pool is success, so a double-click is not
  an error. `removed` is then `0` and nothing is written.

Removing by name is safe where the bulk POST is not, and that asymmetry is the
whole point: the POST carries the entire set, so an absent key is ambiguous
between "delete this" and "my tab was out of date", while a request naming one
variable states its intent and cannot be issued by accident. This is the only
way to drop an app-produced entry; see
[18-shared.md](18-shared.md#leaving-the-pool) for why such a removal is not
durable while the producer still declares it.

#### There is no Save button: the palette saves on edit

**Every mutation of the card persists on its own**, through a single
`persistPredefinedEnv()` path that POSTs to `/api/predefined-env`. There is no
Save Variables button, and nothing is ever left sitting in the page waiting to be
stored.

This is not a convenience. The card had a separate Save button, and a palette the
user had edited but not saved was **silently discarded** whenever they pressed the
page's own **Save & Configure** — which navigates to the app list on success. The
two buttons sat in the same form, and only one of them was obviously "the" save.

The mutations bind as follows:

| Mutation | When it persists |
|---|---|
| Editing a name or value | **Debounced ~600 ms**, so typing does not post per keystroke |
| **Remove** | Immediately |
| **Import from file** | Immediately, after the merge |
| **Add Variable** | **Not immediately** — see below |

Two details are deliberate and must survive any rewrite:

- **The edit path must not re-render.** `renderPredefinedEnv()` rebuilds the whole
  `<tbody>`, which would steal focus from the field being typed into. The
  debounced save refreshes the model and the status line only. Add, remove and
  import re-render as before, because none of them happen mid-keystroke.
- **A pending debounce is flushed** on each row input's `blur` and on both
  `beforeunload` and `pagehide`. Without this the last keystrokes of an edit the
  user immediately navigates away from never reach the server — which is the same
  loss the Save button caused, just through a narrower window.

**Add Variable is the one mutation that does not save.** It pushes a blank
`{name:'', value:''}`, the blank-name rule above drops it server-side, and the
result is a "saved 0" response that stores nothing. The row persists on its first
edit instead, through the debounced path.

#### An empty set is only ever written deliberately

`POST /api/predefined-env` **replaces the whole set**, so any save that posts an
empty list erases `predefined_env` in `trustant.json`. On an auto-saving card
that is a live hazard, because an empty table and an unloaded table look
identical on the wire. Two guards make an accidental empty write impossible:

- **Nothing is saved before the palette has loaded.** `predefinedEnvLoaded` is
  set only inside the success branch of `loadPredefinedEnv()`, and
  `persistPredefinedEnv()` returns immediately while it is false. A flush firing
  before `GET /api/predefined-env` resolves would otherwise read a table that is
  still showing the "No shared variables yet." placeholder — a row with **no
  inputs** — and post `[]`. Setting the flag on the *failure* path too would be
  just as wrong: `predefinedEnvVars` is `[]` there, so a save would erase the very
  palette that could not be read.
- **An empty DOM read aborts the save.** `collectPredefinedEnvRows()` returning
  nothing is not evidence the user cleared the palette; it is what the
  placeholder row looks like.

**Clearing is only ever expressed through Remove**, which saves `fromModel` and
so bypasses the empty-read guard. Removing the last variable therefore still
empties the palette, deliberately — the guards block only empties the user did
not ask for.

#### The table is the source of truth at save time

`persistPredefinedEnv()` reads the name/value pairs **out of the DOM** before
building the payload, rather than trusting the in-memory row array to be current;
the rows also bind with `oninput` so the array tracks typing. `change` fires on
**blur** only, so binding with `onchange` alone loses the row the user just typed.

The one exception is a save whose row is already gone from the table — a
**Remove**, or an **import** whose merge the model already holds verbatim. Those
pass the model explicitly instead of re-reading a table that no longer describes
what should be stored. `fromModel` is also what lets **Remove** legitimately post
an empty set, per the guards above.

Because a dropped row and a deliberate clear are indistinguishable in the
response, a **count of 0 is never reported as success**. It renders as a neutral
"Nothing to save: no variables with a name." — a half-typed name is a legitimate
transient state on an auto-saving card, not an error. Only a non-zero count
renders as "Saved N variables."

### Preservation

`saveWorkspaceConfig` writes the whole struct, so any field a client omits is
erased. `predefined_env` is therefore preserved on **both** sides, and both are
required:

- `handlePostConfiguration` re-attaches it from the existing workspace config
  when the payload omits it **or sends an empty map**, alongside `apps`,
  `current` and `notebook`;
- the Configure page's `buildConfig()` echoes it back, as it already does for
  `apps`, because that POST is a full-document write;
- and the page keeps `config.predefined_env` **in step with every palette write**
  via `syncPredefinedEnvIntoConfig()`, called after each save and after each load.

Without all three, saving a provider from the Configure page silently wipes the
user's predefined variables.

The third is the one that is easy to miss. `config` is snapshotted at boot and
nothing else on the page updates it, so a palette edited *after* load was echoed
back as the value it had at boot — usually `{}`. An empty map is **not** `nil`,
so a guard testing only for `nil` let it through and the full-document write
overwrote the palette. `POST /api/configuration` does not manage
`predefined_env` at all (the card uses `/api/predefined-env`), and other pages
POST here without touching it, so **no caller may clear it this way**: clearing
is expressed by removing the rows on the card.

### Importing from a file

The Configure page's **Import from file** button fills the table from a local
`.env`-style file instead of row-by-row typing. The file is read and parsed **in
the browser**; it is never uploaded, and no endpoint exists for it.

**Any text file is accepted.** The picker carries no `accept` filter, because
env files are routinely named `.env.local`, `.env.production`, `env.txt` or have
no extension at all, and an extension hint greys exactly those out in the OS
dialog. What the file is *called* is not evidence of what it contains, so the
content decides: a NUL byte or a U+FFFD replacement character — the marks of a
failed UTF-8 decode — rejects the file as binary with a message saying so.
`File.text()` decodes arbitrary bytes without throwing, so without that check a
JPEG would parse into mojibake rows rather than being refused.

The parse rules are deliberately identical to `parseEnvFile` in
[configure.go](../main/configure.go), so the two import paths cannot drift: trim the
line, skip empty lines and lines starting with `#`, split on the **first** `=`,
trim both sides. There is no `export ` stripping and no quote unwrapping.

- **Merge rule: uploaded wins.** A parsed name already in the table replaces
  that row's value; a new name is appended. This is the opposite of the
  `.env.default` rule below, and correct here: the user just picked this file.
- The same limits the server enforces are checked client-side before anything is
  merged — names must match `^[A-Za-z_][A-Za-z0-9_]*$`, and the resulting table
  must not exceed 256 rows. A violation names the offending key and merges
  **nothing**: a partial import would leave the table in a state the user did
  not choose.
- The merge is **persisted immediately**, like every other edit on this card, and
  the table is then reloaded from the server's canonical set. There is no button
  to press and no intermediate unsaved state.

### Automatic import of `.env.default`

At preflight, an **optional** `.env.default` in the server's working directory —
next to the mandatory `.env`, read with the same `parseEnvFile` — is folded into
`predefined_env`. The two files are unrelated: `.env` is server configuration,
`.env.default` only pre-fills this palette.

- **Conflict rule: keep existing.** Only names absent from `predefined_env` are
  added; a name the user already has is never overwritten. This is what makes
  the import idempotent and safe to run on every start. A name present with an
  **empty** value counts as present and is kept — that is the deliberate
  "recorded, no value yet" state described above.
- A name failing the name pattern is skipped and logged; the valid names in the
  same file still import.
- The 256-entry cap applies, and the remainder is dropped with a log line rather
  than writing a map that `POST /api/predefined-env` would then reject.
- If nothing was added, the config is **not written**, so the file does not
  churn on every restart.
- Failure is non-fatal: a malformed optional file logs a warning and the server
  starts. Values are never logged, only names — they may be credentials.

**This file is a local testing affordance and is never shipped.** The container
image deliberately does **not** contain one, so in a deployment the import is
always a no-op and the palette starts empty — that is the intended state, not a
defect. The user fills the palette in on the Configure page.

Two reasons it stays out of the image: a shipped seed would hand every
deployment a palette nobody chose, and a committed seed file is a standing
invitation to put a credential in it. `TestImageDoesNotShipADefaultEnvPalette`
fails the build if a `COPY` for it or an `image/env.default` reappears.

One consequence worth knowing when reading logs: because absence is a silent
no-op, startup prints `✓ Predefined environment variables up to date` whether
the file was imported or was never there. An empty palette in a pod is expected
and is not evidence of a failed import.

### Neither path applies anything on its own

Both routes above populate the pool and go no further. A value reaches an
application only through the narrow rule above — a name the app already declares
and left empty — or when the user adds it explicitly with **Add from shared** or
**Use shared values** and saves.

### App-produced entries are protected from POST

`handlePostPredefinedEnv` replaces the whole set, but carries every app-produced
key over verbatim from the stored config. The page renders those rows read-only,
yet it posts the whole table; a stale tab must not be able to drop or rewrite a
value that is derived from an application's `.env.shared`. Dropping one would
break a consumer until the next refresh.

## Current app tracking

The `mcp.current_app` field in the workspace `trustant.json` is the app the MCP server works on, chosen in its apps view; it is independent of `current` (see [22-mcpserver.md](22-mcpserver.md#3a-the-current-app-and-the-apps-view-mcpappsgo-mcpview-appshtml)).

The `current` field in the workspace `trustant.json` stores the name of the currently launched app. It is set when an app is launched (`writeCurrentApp`) and cleared when the launch is stopped (`removeCurrentFile`). The `workbench/current` file is also maintained for backward compatibility.

## TruServerless CLI card

`configure.html` shows a read-only **TruServerless CLI** card with the full
`ops -info` output, probed once at startup and delivered as the `opsinfo` array
on `/api/version` (see [0-preflight.md](0-preflight.md)). The page already
fetches that endpoint for the `license` flag, so no extra request is made.

It renders as a **key/value table**, not a `<pre>` blob:

- One row per parsed pair, key on the left in muted monospace, value on the
  right. Both columns `break-all` so long paths and URLs wrap instead of forcing
  horizontal scroll.
- Keys and values are `escapeHtml`'d — they are filesystem paths and URLs coming
  from the environment, and one key legitimately contains an `&`.
- A row with an empty value (e.g. `OPS_BRANCH`) still renders, showing an em
  dash.
- The card is **hidden entirely** when `opsinfo` is absent or empty, which is
  what a missing `ops` or a failed probe produces.

This is where the ops **version** is visible — `OPS_VERSION` is simply one of
the rows. The app-list footer carries only the 6-character task hash.

## Password storage

Passwords are stored in `apps.<name>.password` in the workspace `trustant.json` (not in separate `.password` files). They are set when creating an app via `POST /api/repo` and read during .env generation. During migration, passwords are recovered via `ops util kubeget whiskuser/<name> .spec.password` (never from `.password` files).

# Configuration API: GET /api/configure

This endpoint streams progress to the client. It assumes a provider has already been chosen (`provider`, `base_url`, and `api_key` are set in the workspace `trustant.json`); it does **not** prompt for provider selection. Provider selection happens once on the splash page (see [1-index.md](1-index.md)) and is changed only via the **Change Provider** button in the configure UI. If `provider` is empty, the splash flow handles the choice — `/api/configure` is only invoked afterwards.

`/api/configure` is the streamed path used by the splash after a provider is freshly chosen: it runs the Ollama connectivity check and the model-pull loop. It is **not** invoked by the configure UI's Save & Configure button — that path is now `POST /api/configuration` (see below), which persists, runs testmodel, and writes global Pi configuration in a single call.

The behaviour depends on the merged config's `provider`:

- **`provider == "ollama"`** — run Step 1 and Step 2 below.
- **`provider == "trustant"`** — skip Step 1 and Step 2 entirely. Stream a single line `OK: Skipping Ollama setup (Trustant Cloud)` so the UI shows progress, then write global Pi configuration when `pi.default` is present.
- **`provider == "private"`** — same as Trustant: skip Step 1 and Step 2 entirely. Stream a single line `OK: Skipping Ollama setup (Private AI)`, then write global Pi configuration when `pi.default` is present. A user-supplied OpenAI-compatible endpoint must not go through the Ollama connectivity check and model-pull loop.

In both cases the frontend separately calls `GET /api/testmodel` after the configure stream ends to run the say-OK connection test.

## Step 1: Check Ollama connectivity (with retries) — Ollama only

Before anything else, verify that Ollama is reachable. The probe is `GET <root>/v1/models` (the OpenAI-compatible model-list endpoint, considered successful on any 2xx status). The root is derived from `cfg.base_url` (stripped of the `/v1` suffix); if `base_url` points at the embedded server (localhost / 127.0.0.1 / "ollama"), the `OLLAMA_ENDPOINT` env var is used instead. Try up to 12 times (2 minutes total) with 10-second intervals between attempts. Each attempt is streamed to the client:

- On success: `OK: Ollama is running`
- On retry: `Attempt N/12: Cannot reach Ollama at <endpoint> - retrying in 10 seconds...`
- On final failure: `ERROR: Cannot connect to Ollama at <endpoint> after 2 minutes. Please check that Ollama is running and try again.`

If Ollama cannot be reached, stop here — do not proceed to pull models. The frontend shows a **Retry** button so the user can fix the issue and try again.

## Step 2: Pull models — Ollama, internal mode only

For **internal** Ollama, connect to the resolved Ollama endpoint and pull the models listed under `models` that are **not already installed**.

Installed models are detected by a single `GET <root>/api/tags` call before the loop. Ollama reports a model pulled as `foo` under the name `foo:latest`, so both the raw name and the `:latest`-stripped name are indexed and the configured id is looked up under the same normalisation. Then, per model:

- already installed → stream `OK: <name> already installed`, no HTTP pull;
- missing → pull as before, streaming `Pulling model <name>` then `OK: <name> pulled`.

If `/api/tags` itself fails, stream `OK: Could not list installed models (<err>) — pulling all` and pull every model. Failing open keeps the previous behaviour on an unexpected endpoint rather than silently skipping an install that never happened.

This matters because the models are already present after the first configuration, while the flow reruns on every provider re-selection, every retry after an `AUTH_REQUIRED` sign-in, and every catalog version bump — at a 600s client timeout per model, on a screen the user sits and watches. No pull state is persisted in `trustant.json`: the `/api/tags` check is self-healing, so a manually deleted model is re-pulled and the detection cannot go stale.

For **own host** Ollama (i.e. `base_url` points at a non-localhost host) this step is skipped — the models were discovered via `POST /api/discover-models` against `<base_url>/models` on that host and are already installed there. The stream emits `OK: Skipping model pull (using your own Ollama host — models are already installed there)`.

# Prepare global Pi configuration

The Configure flow is the only owner of Pi's global configuration. Both the
streamed provider-setup endpoint and `POST /api/configuration` write only after
`pi.default` passes the provider connectivity probe:

- `${PI_CODING_AGENT_DIR:-~/.pi/agent}/models.json`;
- `${PI_CODING_AGENT_DIR:-~/.pi/agent}/settings.json`;
- `${PI_CODING_AGENT_DIR:-~/.pi/agent}/auth.json`.

The writer merges only Trustant-owned keys, preserves unrelated Pi providers
and settings, and uses the file modes and credential boundary defined in
[pi.md](pi.md). It writes the selected endpoint under `trustant` for the
Trustant status catalog, `ollama` for embedded/status-backed Ollama, or `local`
for user-provided endpoints including Private AI, then limits runtime selection to that
single active prefix. Generated model entries preserve `reasoning` and a
sanitized Pi `thinkingLevelMap`. A Trustant Cloud coding model with no
capability metadata receives the managed `reasoning: true` baseline, which
allows `high` but does not opt it into `xhigh`. `auth.json` is the only file
containing the real provider credential.

Configure writes these files only after a successful test-model request.
A failed probe preserves any previously working Pi files. App launch never
writes or repairs global Pi configuration and never creates `opencode.json`.
Project-local MCP and instruction assets are described in
[4-launch.md](4-launch.md).

After the live files are written, the same JSON content is persisted under
`<WorkspaceDir>/.trustant/pi-agent-config/`. Only `models.json`,
`settings.json`, and `auth.json` are persisted; Pi's npm package directory
continues to come from the current image/setup.

During server preflight, a valid durable snapshot is restored into the fresh
runtime directory and merged with the current image's package registration.
When upgrading an existing workspace that predates the snapshot, preflight may
recreate the three native files from the provider, model, limits, endpoint, and
credential already stored in the workspace `trustant.json`. This recovery does
not probe the provider or alter the saved selection. If `pi.default` is absent,
preflight does not invent one and the normal Configure guard remains mandatory.

# Manage configuration: GET /api/configuration

Returns the merged configuration (base + workspace overrides) as JSON. The
notebook block includes `repository`, `ref`, and `has_token`; it never contains
the GitHub token value.

# POST /api/configuration

The unified save endpoint used by `configure.html` and by the splash provider-choice handlers. Performs these steps in order and returns a single JSON result:

1. **Persist** — write the payload to the workspace `trustant.json`. Preserve the existing `apps` section if not included in the request. Regenerate `.env` and `.env.production` files for all apps that have a workbench directory.
   The optional `notebook.github_token` request field is write-only and is
   stored in the private workspace secret file, never in `trustant.json`.
   Omitting it preserves the current token; `notebook.clear_token=true`
   explicitly removes it. Repository/ref are validated and normalized before
   persistence.
2. **Run testmodel** — invoke the same logic as `GET /api/testmodel` (say-OK prompt against `pi.default` using the resolved provider URL and `api_key` of the just-saved merged config). For internal Ollama, `base_url` remains `http://localhost:11434/v1` on disk and server-side requests use `OLLAMA_ENDPOINT`; in the Trustant pod this resolves to the pod-local `ollama serve` process. An Ollama authentication failure is preserved as `testmodel.auth_required` in the save response and as `AUTH_REQUIRED:` in the streamed Configure gate. The browser opens the managed Ollama Cloud sign-in modal and reruns the complete gate after Retry, ensuring the Pi global configuration is written only after the model succeeds.
3. **Write global Pi configuration** — only when testmodel succeeds, merge the Trustant provider into `models.json`, `settings.json`, and `auth.json`. On test failure the previously working files remain unchanged.
4. **Set the AI shared variables** — only when testmodel succeeds, write `AI_BASE_URL`, `AI_API_KEY` and `AI_CHAT_MODEL` into `predefined_env` (see "Configure-owned entries").

This endpoint does not write any per-app agent configuration. App launch does
not repeat the global write.

Response shape on success:

```json
{ "status": "saved", "testmodel": { "ok": true } }
```

On testmodel failure (still HTTP 200 — the save succeeded, only the connectivity check failed):

```json
{ "status": "saved", "testmodel": { "ok": false, "error": "<message>" } }
```

Persist failures return HTTP 4xx/5xx with a plain-text error body (via `http.Error`). The frontend distinguishes a save failure (non-2xx) from a connection failure (2xx with `testmodel.ok == false`).

Rationale for the single endpoint: testmodel must see the just-persisted config. A single endpoint guarantees ordering and gives the caller one network round-trip and one error path to render.

`GET /api/configure` (the streamed splash flow) is unchanged — it remains the path for the Ollama connectivity check and the model-pull loop after a provider is freshly chosen.

# GET /api/testmodel

Tests the AI model connection by prompting `pi.default` from the merged config
with `Reply with exactly: OK`, using the resolved provider URL and `api_key`.

The reply is asserted, not merely its shape: the probe passes when
`choices[0].message.content`, trimmed and lowercased, **contains** `ok`. That
tolerates a small model adding punctuation or a stray word while still failing
on errors, refusals, and empty completions — a well-formed completion alone is
not proof the model is usable for coding. A non-confirming reply becomes
`model did not confirm: <first 80 chars of the reply>`.

The same probe is shared by `GET /api/configure` and `POST /api/configuration`,
so all three entry points apply one consistent gate. Authentication failures
still take precedence over the content assertion: an Ollama sign-in error is
classified `auth_required` so the splash opens the Ollama Cloud sign-in modal
instead of showing a generic failure.

For internal
Ollama, the resolved URL is derived from `OLLAMA_ENDPOINT` rather than the
persisted localhost `base_url`; in the Trustant pod that endpoint is the
pod-local `ollama serve` process. For own-host Ollama, Trustant, and Private AI it
is the configured provider URL. There is no separate `testmodel` field.

# Per-app configuration: GET /api/appconfig/<name>

Returns the environment variable configuration for a specific app, read from the merged config's `apps` section.

Response contains `EnvVar[]` with:
- **Readonly rows**: `OPS_USER`, `OPS_PASSWORD`, `OPS_APIHOST` (fixed dev values from the current cluster, editable prod values)
- **Custom rows**: any additional per-app development/production variables (there is no global `env` section)

# POST /api/appconfig/<name>

Accepts `{ "vars": [{ "name": "...", "dev_value": "...", "prod_value": "..." }] }`.

Saves the development and production values to `apps.<name>.development` and `apps.<name>.production` in the workspace config, then regenerates the workbench `.env` and `.env.production` files.

Both routes are thin handlers over `appEnvConfig` and `saveAppEnvVars`, which the Env tab's `env_get` / `env_save` call too (issue #353, [353-env-tab.md](353-env-tab.md)).

# Configuration UI (configure.html)

## Entry point

The **Configure** button on `applist.html` links directly to `configure.html`. Provider selection is **not** re-prompted here — once a provider has been chosen on first run (see [1-index.md](1-index.md)), the Configure button always opens the model-and-defaults editor.

If `configure.html` loads with no provider set in the workspace config (e.g. a corrupted or partially-migrated workspace), it redirects to `index.html?choose=1` so the user goes through the provider-choice flow before editing models.

To switch providers from this screen, the user clicks the **Change Provider** button (see below), which navigates to `index.html?choose=1` and re-runs the choice + reseed flow described in "Per-provider seeding".

## Layout

The page header shows a "Current provider: <Ollama|Trustant>" line and a **Change Provider** button (navigates to `index.html?choose=1`).

The page uses the shared Nuvolaris-style Trustant visual system defined in
[1-applist.md](1-applist.md) under "Shared Trustant visual system" and linked
from `web/trustant-ui.css`. Keep the configuration UI compact and operational:
neutral panels, thin table rules, Work Sans typography, restrained buttons, 4px
radii, and no marketing hero. Restyling must preserve all existing field ids,
provider switching,
own-host/Private AI discovery, model table editing, dropdown selection, save/test
behavior, and redirects.

Sections (rendered top to bottom in this order):

- **Ollama Host** *(only when `provider == "ollama"`; this is the first section on the page)* — lets the user change the hostname and port of the Ollama server. The row renders as a single line: the literal text `http://`, then a text `<input>` for **hostname** (placeholder `hostname`), then the literal `:`, then a text `<input>` for **port** (placeholder `port`), then the literal `/v1`, then a **Test** button. On save, recombine into `http://<host>:<port>/v1` and write it to `base_url`. Only host and port are editable — scheme is always `http://` and path is always `/v1`. This section is hidden when `provider == "trustant"`.
    - In **internal** mode (or when `base_url` parses as `http://(localhost|127.0.0.1|ollama):...`) the inputs are pre-filled from the existing `base_url`. The Test button is still available for re-validation but is not required.
    - In **own host** mode (URL `?ollama=own`, or when `base_url` is empty / non-localhost) the hostname input starts empty (port defaults to `11434`), three bullets are shown below the row ("Provide the IP of your local machine or intranet server (NOT 127.0.0.1)", "Enable network access on that machine", "It must be accessible via HTTP without authentication"), and the user must click **Test** before saving. **Test** calls `POST /api/discover-models` with `base_url = "http://<host>:<port>/v1"` and `api_key = "dummy"`; on success it replaces `config.models` with the discovered list (each model getting the default limits `maxToken=128000`, `maxOutput=32768`) and resets `config.pi.default` so the user chooses the Pi model.
- **`<Provider> Models`** — a table of the currently selected provider's models with editable **Context Size** and **Max Output** columns and a **For coding** column that shows whether each model can be selected for coding agent work. The heading text is `"Ollama Models"` when `provider == "ollama"` and `"Trustant Models"` when `provider == "trustant"`. Rows are read from the workspace `models` map (which was last seeded from `/api/status` per "Per-provider seeding" above). Switching provider via **Change Provider** reseeds this section from `/api/status`.
  - **Ollama** — editable. The user can add or remove rows; adds/removes only edit the workspace `models` map (they do not change the catalog). The header shows an **Add Model** button and each row has a **Remove** button.
  - **Trustant** — read-only. The model list is authoritative from `/api/status` and the user cannot add or remove rows. The **Add Model** button and per-row **Remove** buttons are hidden. Instead, the header shows a **Refresh** button that re-fetches `/api/status` and rewrites the workspace `models` map and `pi.default` from `status.trustant`. The dropdown repopulates from the new list. The button is also hidden whenever the active config is own-host Ollama (see §"Exception — own-host Ollama" in "Model catalog").
- **Pi Model** — one `<select>` labelled "Default Model", populated from the
  keys of the active provider's `models` map. The selected value is written to
  `pi.default`; there is no small/secondary model.
  The dropdown includes only models allowed by the Pi model policy above.
  The provider model table can still show hidden models with a short reason, so
  operators can diagnose provider inventory without letting a basic user choose
  an embedding, rerank, tiny, or otherwise unsuitable model. `POST
  /api/configuration` enforces the same policy server-side before writing
  `trustant.json`; UI filtering alone is not sufficient.
- **Notebook Repository** — global repository and branch/ref fields plus a
  write-only GitHub token field. The page shows only whether a token is already
  configured. Leaving the password field blank preserves it; an explicit
  remove checkbox clears it. Public notebook reads do not require a token, but
  TruACP save/add/remove remain disabled until one is configured.
- **Git User** — name and email used as commit-author defaults. The card is
  visible while no managed GitHub account is connected. It is hidden when
  `GET /api/github/status` reports an authenticated account, because showing it
  beside the connected account is misleading; hiding does not delete or alter
  its saved values, and disconnecting GitHub shows it again.
If the URL has `?reselect=1` (set by the splash or applist when
`status[provider].modelsVersion` bumped), show a banner asking the user to
re-select the Pi model. If `applist.html` finds no `pi.default`, it redirects to
`configure.html?setup=1`; that provider-independent banner explains that one
explicit selection is required by the hard cutover. Legacy `opencode` fields
are not used to satisfy this guard.

Whenever the Pi global configuration is written (server start included, in the
background), the same provider and model
are written to **Hermes** when it is installed (`hermes config set
model.provider|base_url|key_env|default`, the key in `$HERMES_HOME/.env`); a
failure only warns. The page shows a **Hermes** card only when
`/api/hermes/status` reports it installed (it is installed on demand, when
selected in the chat): **Hermes admin** opens `/hermes/` (the Hermes dashboard,
proxied behind the Trustant session) in a new window, not an iframe, and
**Install and services…** opens the install modal to restart the services or
repeat the install. See [331-hermes.md](331-hermes.md).

After **Save & Configure** succeeds and the selected model passes its
connection probe, navigate once to `applist.html?configured=1`. The app list
removes this marker from browser history without reloading and suppresses only
its immediate catalog-reselect redirect. This guarantees that a successful
configuration can exit the configure screen even if a status response changes
concurrently; normal `modelsVersion` checks resume on the next app-list load.

The `buildConfig()` function preserves `provider`, `base_url`, `api_key`, `apps`, and `predefined_env` fields when saving — this POST is a full-document write, so a field left out is erased. (The `register_url` field is exposed read-only by `loadTrustantConfig` from the `AIP_REGISTER_URL` env var and must not be sent back on save.)

The Configure page also owns a **Shared Variables** card (`id="sharedVariables"`,
linked from the app list header), sitting between Template Repository and Git
User. It edits `predefined_env` through `GET`/`POST /api/predefined-env`,
**saving on every edit** with no Save button of its own and reporting through an
inline status line: it does not go through **Save & Configure**, does not run a
model probe, and does not navigate away. An environment selector switches
between Development and each production host; the production view lists rows app
by app and is read-only,
because those values are written by a publish and this endpoint does not save
them. See "Shared variables" above.

Read the configuration with `GET /api/configuration`. **Save & Configure** calls
`POST /api/configuration`, which persists, runs testmodel, and writes Pi's
global native files after a successful probe. The button does **not** invoke
`GET /api/configure` — the streamed connectivity-check + model-pull flow runs
only on the splash, after a provider is freshly chosen.

On `testmodel.ok == true` → navigate to `applist.html`. On `testmodel.ok == false` → stay on `configure.html` and surface the error inline (see "Save & Configure UX" below). Do **not** bounce back to `index.html` on failure — the splash would just re-run configure with the same broken settings.

## Save & Configure UX

Clicking **Save & Configure** disables the button and renders an inline status strip that progresses through:

- `Saving configuration…`
- `Testing connection…`
- `Success` (brief, green) → navigate to `applist.html`

On any error: replace the strip with a red error box containing the error text and a **Retry** button that re-runs the same `POST /api/configuration` call. The page stays open; the user can edit the form and retry. No automatic redirect on failure.

# App config UI (appconfig.html)

Shows a table with columns: VARIABLE, Development, Production, Actions.

The app config editor uses the same shared Trustant visual system from
`web/trustant-ui.css`. Treat it as a dense data-entry page: compact table rows,
aligned inputs, restrained import / commit actions, and no decorative hero
content. Preserve all environment import, edit, save, unsaved-warning, and close
behavior while restyling.

- Fixed readonly rows for OPS_USER, OPS_PASSWORD, OPS_APIHOST
- Custom variables that can be added/removed (per-app `development` / `production` only — there is no global `env` section)
- Include separate Import `.env` and Import `.env.production` actions. Import
  `.env` reads a local `.env` file in the browser and writes parsed `KEY=VALUE`
  rows into editable Development values, adding missing keys as custom
  variables with empty Production values. Import `.env.production` reads a local
  `.env` or `.env.production` file and writes parsed values into Production,
  adding missing keys as custom variables with empty Development values.
  Read-only Development values are never overwritten. The import changes only
  the in-memory table until the user saves.

## MCP Server card

The Configure page shows an "MCP Server" card filled from `GET /api/v1/token`:
the MCP URL, the token fingerprint, and the `trumcp -c -d` / `trumcp -C -D` / `trumcp -l`
commands. It never shows the token and has no regenerate button: the token is
owned by `trumcp`. See [22-mcpserver.md](22-mcpserver.md).
