# `.env`: `GIT_USER`, `GIT_EMAIL` and `GITHUB_TOKEN` configure git and log in to GitHub

`main/.env` already lists `GIT_USER`, `GIT_EMAIL` and `GITHUB_TOKEN`, but the
server ignores them: the git identity is typed in the Configure page and the
GitHub account is connected by hand. A workspace created by a new start then
commits as "Trustant User" and cannot push until someone logs in.

Stacked on #361.

## Plan

**`main/gitenv.go`** (new)

- `captureGitEnv()`, called by `loadEnv` next to `captureAIEnv()`: reads
  `GIT_USER`, `GIT_EMAIL` and `GITHUB_TOKEN` and **removes `GITHUB_TOKEN` from
  the server environment**, so it is not inherited by `ops`, the agents, the
  terminal or the user's app. The values `.env.dist` ships (`TrustantUser`,
  `noreply@example.com`, `replace-with-your-token`) are placeholders and count
  as not set, so an untouched `.env` changes nothing. The token is never logged.
- `applyGitEnv()`, a preflight step after the workspace config migration:
  - a `GIT_USER` / `GIT_EMAIL` that is set replaces `git.user` / `git.email`
    in the workspace `trustant.json`, each on its own, and the file is saved
    only when something changed. `.env` wins at every start: a value changed in
    the Configure page comes back to the `.env` one at the next start. The git
    identity itself (`git config --global`) is still applied by the
    configuration run, as today.
  - with a token, the managed GitHub account is logged in in the background
    (the network must not delay the start): nothing is done when the account
    is already connected; otherwise `loginManagedGitHubWithToken`, the same
    login the MCP apps view uses. The outcome is one log line (`GitHub: logged
    in as <login>` or the reason it failed). A failure is never fatal.

**`setup.sh`, `main/.env.dist`**: `GITHUB_TOKEN` stays optional; the comments
say what it is now for.

**Tests** (`main/gitenv_test.go`): the token leaves the environment and the
placeholder is ignored; the config is updated, field by field, and left alone
when nothing is set or nothing changed; the login is skipped when connected and
without a token, and runs with one (fake `gh`).

**Docs**: `spec/362-git-env.md`, `spec/github.md`, `spec/setup.md`,
`AGENTS.md`.

## Done

As planned, with one addition decided while implementing: `GIT_USER` and
`GIT_EMAIL` also ignore their `.env.dist` placeholders, not only the token, so
an untouched `.env` never replaces an identity chosen in the Configure page.
Quotes around a value (`GIT_USER="Ada Lovelace"`) are removed: `loadEnv`
keeps them. `spec/2a-config.md` needed no change. The login was tested with a fake in
place of `gh`, not against GitHub.
