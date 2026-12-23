# `AI_*` in `main/.env` are defaults for the Private AI form

Today `AI_BASE_URL`, `AI_API_KEY` and `AI_CHAT_MODEL` in `main/.env` configure
the Private AI provider at startup and make `/` skip the splash
([336-ai-env.md](336-ai-env.md)). The provider choice is then reachable only
from Configure → "Change Provider", which reads as "I can no longer change the
configuration".

They become **defaults only**: nothing is configured automatically, the splash
works exactly as without them, and the values pre-fill the Private AI screen,
where the user confirms or changes them. The provider can be changed at any
time, as with every other provider.

## Plan

**Server** (`main/aienv.go`, `main/preflight.go`, `main/main.go`, `main/configure.go`)

- `captureAIEnv` stays: the three variables are read and removed from the
  server's environment, so they still do not reach app processes and terminals.
- Removed: `applyAIEnv`, `checkAIEnv`, `skipSplash`, `aiEnvReady`, `activeIn`,
  `hash`, `aiEnvTestFailed` and their callers. No provider is written at
  startup, no background model test, no redirect of `/`.
- Each variable is a default on its own: no "all three are needed" warning.
- `GET /api/configuration` adds `ai_env` (`base_url`, `api_key`, `chat_model`,
  only the ones set; absent when none is). It is read-only: a `POST` carrying it
  does not store it in the workspace `trustant.json`.
- `$WORKSPACE_DIR/.trustant/ai-env.sha256` is no longer used and is deleted at
  startup.

**Splash** (`main/web/index.html`)

- `/` shows the provider choice when no provider is set and runs the
  Configuration flow otherwise, with or without `AI_*`.
- Opening **Private AI** fills Base URL and API key from `ai_env`. The user can
  edit them before "Save".
- After the models are discovered, `pi.default` is `AI_CHAT_MODEL` when the
  endpoint lists it, empty otherwise. The user still lands on
  `configure.html?setup=1` to confirm or change the model.

**MCP card** (`main/web/index.html`, `main/web/js/mcpconnect.js`, `main/web/menu.png`)

- The MCP card of the provider choice says "Build apps straight with Claude.",
  "All the features of Trustant straight inside Claude and Claude Code.",
  "Enable it in the Trustant menu." and shows a large Claude icon with "Claude, Claude
  Code" at the bottom, as large as the pictures of the other cards.
- Codex is removed from the card and from the Configure MCP modal.
- The modal has no OS tabs and no `trumcp` commands: the Trustant menu is the
  only way, and Linux, which has no menu, is not mentioned. It shows `web/menu.png`, a picture of
  that menu, and the steps: Trustant icon (menu bar on macOS, system tray on
  Windows) → **Enable MCP** → check Claude and Claude Code; restart
  the agent; ask "list the Trustant apps" to see the available apps.

**Configure page** (`main/web/configure.html`)

- The MCP Server card names Claude Code and Claude Desktop only and shows
  `trumcp -c -d`, `trumcp -C -D`, `trumcp -l`. `trumcp` itself keeps `-x`/`-X`.

**Existing installations**

- A workspace that #336 configured from `.env` keeps that provider: it is in the
  workspace `trustant.json` as a normal Private AI choice. Only the redirect and
  the re-apply on a changed `.env` go away.

**Tests and docs**

- Go tests (`main/aienv_test.go`): variables not in the server environment;
  no provider configured at startup; `/` not redirected; `ai_env` in the `GET`
  payload, partial sets included; `ai_env` not stored by `POST`; stale hash file
  removed.
- `main/.env.dist`, `AGENTS.md`, `spec/336-ai-env.md` (superseded by this one),
  `spec/0-preflight.md`, `spec/1-index.md`, `spec/2a-config.md`.

## Verification

- `cd main && go test ./...` and `node --test tests/*.test.mjs`.
- In the VM, with the three variables in `main/.env` and no provider in the
  workspace: `/` shows the provider choice; Private AI opens pre-filled; after
  Save the model picker has `AI_CHAT_MODEL` selected; Configure → "Change
  Provider" switches to another provider and the choice survives a restart.
- Same with only `AI_BASE_URL` set: only that field is pre-filled.

## Done

As planned. Notes:

- The `ai_env` field needs no code on `POST`: the configuration is decoded into
  a struct that has no such field, and a test checks it is not stored.
- The fix of #336 (a 401 from a Private AI endpoint is an error with Retry, not
  an Ollama Cloud sign-in) is kept, with its test.
- Checked on the running server in the VM with the three variables set: `/`
  answers 200 with no redirect and `GET /api/configuration` carries `ai_env`.
  The pre-filled form itself was not opened in a browser.
- MCP card: done as planned; `menu.png` reduced to 600 px, 34 KB. The card and
  the modal were not opened in a browser.
