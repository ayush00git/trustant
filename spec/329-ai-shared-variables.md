# Configure publishes the AI endpoint as shared variables

After a successful configure, Trustant writes the system's own AI settings into
the shared variables pool (`predefined_env`), so any app can import them:

| Variable | Value |
|---|---|
| `AI_BASE_URL` | the resolved OpenAI-compatible base URL (`piBaseURL`: the provider `base_url`, or the Ollama root + `/v1`) |
| `AI_API_KEY` | the provider `api_key` (`dummy` when empty, as for Pi) |
| `AI_CHAT_MODEL` | the selected model, `pi.default` |

## Plan

- `syncAISharedVariables(cfg)` in `main/configure.go`: loads the **workspace**
  config, sets the three names in `predefined_env`, saves only when a value
  changed, then regenerates the per-app `.env` files so an app that declares one
  of them picks the new value up.
- Called at the same point as `writePiGlobalConfig`, so only after the model
  probe succeeded, in both `GET /api/configure` (streamed, adds an
  `OK: Shared variables AI_BASE_URL, AI_API_KEY, AI_CHAT_MODEL set` line) and
  `POST /api/configuration`. A failed probe leaves the previous values.
- The values are system-owned: each successful configure overwrites them, also
  when the user edited them on the Shared Variables card. They are written
  after the payload is saved, so a stale `predefined_env` echoed by the page
  cannot win.
- As every pool entry, they reach an app only when it declares the name.
- Tests in `main/predefined_env_test.go`; spec in `spec/2a-config.md`.
