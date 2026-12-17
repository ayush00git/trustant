# Test suite CI (`.github/workflows/testsuite.yml`)

Runs the Playwright suite in
[trustant/trustant-testsuite](https://github.com/trustant/trustant-testsuite)
against a Trustant instance brought up on the GitHub runner from a chosen branch
(issue #253).

## Trigger and inputs

`workflow_dispatch` only, with two inputs:

| Input | Default | Meaning |
|---|---|---|
| `branch` | `main` | Trustant branch to check out and run |
| `testsuite_ref` | `main` | Ref of `trustant/trustant-testsuite` to run |

## Bringing Trustant up

The runner is `ubuntu-24.04`. It has systemd and passwordless sudo, so it takes
the native-Linux path of [start.md](start.md), the same as a developer Linux host:

1. Free disk space (same action and settings as `images.yml`). The `.deb`
   (~4GB), the ollama tarball (~1.5GB) and the k3s images need the room.
2. `actions/checkout` at `branch` with `submodules: recursive`. `oplugins-truinst`
   is private but in the same org, so the job's `GITHUB_TOKEN` reaches it. A
   plain anonymous `git clone --recurse-submodules` would not.
3. `dist/` is cached with `actions/cache`. The key is the dpkg arch, the
   `main/truserverless.txt` pin and the `OLLAMA_VERSION` from `image/Dockerfile`.
   `start.sh` skips both downloads on a cache hit.
4. `./start.sh -m` in the foreground, with stdin on `/dev/null` so any
   prompt fails instead of hanging, and a 45-minute step timeout. On native
   Linux, `start.sh` already runs `setup.sh` and then runs `run.sh` in the
   foreground, which never returns. `-m` stops it before `run.sh` (it would also
   register the MCP server, but the runner has no agent, so nothing is registered). Calling
   `setup.sh` separately would run it twice.
5. `./run.sh` runs in the background with its output in `run.log`. The job
   polls `/api/version` on the FQDN `http://trustant.127.0.0.1.nip.io:8910`
   (`localhost:8910` redirects there) and then `/api/initstatus` until
   `initializing` is `false`. Each wait is capped at 5 minutes. On timeout,
   `run.log` is printed and the job fails.

## Provider seed

A fresh workspace has no provider, and the smoke test
`GET /api/configuration returns a configured provider` requires one. The job
merges `{"provider": "private", "pi": {"default": "ci-model"}}` into
`$WORKSPACE_DIR/trustant.json` with `jq`, then checks the result through
`/api/configuration`. The `default` project never calls a model, so no
credential is involved.

## Running the suite

- The test suite is checked out at `testsuite_ref` into `testsuite/`, then
  `npm ci` and `npx playwright install --with-deps chromium` run.
- Only the **`default`** project runs: read-only API checks, plus UI tests
  whose mutating calls are mocked. The `e2e` project creates apps and spends
  AI credits, so it does not run here.
- Reporters are `list` (every test is printed by name in the job log), `html`
  and `json`. GitHub sets `CI=true`, so the suite runs with `forbidOnly` and
  one retry. A non-zero exit fails the job.
- Always, even on failure: a pass/fail/flaky/skipped line plus the failing tests
  is written to the job summary, and `playwright-report/`, `test-results/`,
  `results.json` and `run.log` are uploaded as the `testsuite-<run_id>` artifact.
