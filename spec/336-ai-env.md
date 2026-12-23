# Configure the AI provider from `main/.env`

> **Superseded by [347-ai-env-defaults.md](347-ai-env-defaults.md):** the three
> variables are now only defaults of the Private AI form. Nothing below is
> applied automatically any more; only the fix under "Done" remains.

When `main/.env` sets all of `AI_BASE_URL`, `AI_API_KEY` and `AI_CHAT_MODEL`,
Trustant configures itself: no splash, no provider choice, and the three values
are in the shared variables pool for the apps to import.

## Plan

**At startup** (`main/aienv.go`, called from `main/preflight.go`)

- `loadEnv` reads the three variables and removes them from the server's own
  environment, so they do not reach app processes and terminals, where they
  would override an app's own values.
- All three set: save them in the workspace config as the **Private AI**
  provider (`provider: "private"`) with that model as `pi.default`, then write
  the Pi configuration and the shared variables with the existing functions
  (`writePiGlobalConfig`, `syncAISharedVariables`). Hermes gets the model too.
- Only some set: log a warning naming the missing ones; the splash is shown as
  before.
- As every pool entry, the shared variables reach an app only when it declares
  the name.

**Splash**

- `/` and `/index.html` redirect (302) to `applist.html` while the active
  configuration is the one from `.env`.
- No redirect with `?choose=1` ("Change Provider"), while the workspace is
  initializing (`init.lock`), or when the model test failed.
- The model is tested in the background, so startup is not delayed. When it
  fails, `/` opens the splash, whose Configuration flow shows the error with
  Retry; a successful retry restores the redirect.

**Later changes in the UI**

- A provider chosen in the UI survives restarts. `.env` is applied again only
  when one of its three values changes (sha256 kept in
  `$WORKSPACE_DIR/.trustant/ai-env.sha256`) or when no provider is set.
- The first start with this feature replaces a provider already configured.

**Tests and docs**

- Go tests: all/some variables, UI choice kept, changed `.env` reapplied,
  redirect rules, variables not in the server environment.
- `.env.dist`, `AGENTS.md`, `spec/0-preflight.md`, `spec/1-index.md`,
  `spec/2a-config.md`.

## Done

As planned, plus one fix found on the way: a 401 from a Private AI endpoint was
treated as a missing Ollama Cloud sign-in (`runTestModel`, `index.html`). It is
now shown as an error with Retry, so a wrong `AI_API_KEY` is reported as such.
