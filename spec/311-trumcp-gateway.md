# trumcp gateway: public multi-user MCP server over HTTPS

## Context

Today `trumcp` is a stdio bridge on the user's own machine, talking to their own
Trustant VM. We want `https://try.trustant.ai` to be a public server: anyone adds
it to Claude as a connector, registers, gets an app made from `trureact`, and
builds it from their own Claude with nothing to install.

The obstacle: `main/mcp*.go` serves **one app**, with one global `ops` login
(`~/.ops`), one init and one set of proxied MCP servers. Public users also run
their own code on the server (`npm install`, `vite build`).

**Decisions taken with the user**

- One k3s pod per user. `trumcp` is the gateway in front of the pods.
- App files live on the server, edited through the existing MCP tools.
- Everything is created on form confirmation; the email only unlocks access.
- Activation mail goes through a configurable SMTP server.

## What the user sees

1. `https://try.trustant.ai` shows tabs **ChatGPT / Claude / Claude Code** (image 1).
   - Claude: an "Add Trustant to Claude" button opening the documented install link
     `https://claude.ai/customize/connectors?modal=add-custom-connector&connectorName=Trustant&connectorUrl=https%3A%2F%2Ftry.trustant.ai%2Fmcp`.
   - Claude Code: `claude mcp add --transport http trustant https://try.trustant.ai/mcp`, with a copy button.
   - ChatGPT: the URL to copy and the steps.
2. Claude shows its own dialog (image 2), then opens our sign-in page.
3. The page has *Create account* (email, user name, password) and *Sign in*.
   The user name is proposed from the email: the part before `@`, letters and
   digits only, plus the first number that makes it free (`maria1`). It is editable.
4. On confirmation the app is created and the mail is sent. The page says "check
   your email" and waits, with a *Resend* button.
5. The mail link opens a page with an *Activate* button (a button, because mail
   scanners open links). The waiting page then returns to Claude, connected.
6. `app_show`, file editing and function deploys work on that user's app.

## Architecture

```
Claude --HTTPS--> Traefik (certbot certificate) --> trumcp gateway
                                                      |- /            home page
                                                      |- /.well-known, /oauth/*   OAuth server
                                                      |- /mcp         token -> user -> that user's pod /mcp
                                                      '- creates users, pods, volumes; sends mail
user pod = the Trustant image in hosted mode, one app, own ~/.ops, own volume
```

TLS ends at Traefik, which already owns port 443 in k3s.

### 1. Gateway: `trumcp gateway` (new package `cmd/trumcp/gateway/`)

The stdio mode is unchanged. No new dependencies.

- **OAuth**, as Claude requires: 401 with `resource_metadata`, protected resource and
  authorization server metadata, dynamic client registration, authorization code with
  PKCE S256, public clients. Reuse `auth.RequireBearerToken` and
  `auth.ProtectedResourceMetadataHandler` from the pinned go-sdk.
  - Redirects accepted: `https://claude.ai/api/mcp/auth_callback`, ChatGPT's
    callback, and `localhost`/`127.0.0.1` on any port (Claude Code).
  - Access token 1 hour; refresh token 30 days, rotated. Only hashes are stored.
  - No code is issued to an account that is not activated.
- **Accounts**: one JSON file on the gateway's volume, written atomically, single
  replica. Passwords use PBKDF2, as in `main/auth.go`. One account per email.
  *Forgot password* uses the same mail-link mechanism.
- **User name** = app name = OpenServerless user: `^[a-z][a-z0-9]{5,19}$`. Refused if
  reserved (`trustant`, `truacp`, `vite`, `admin`, ...), in the accounts file, or
  already a `whiskuser` (`ops util kubeget`, as `main/repo.go` does). Reserved under a
  lock, so two sign-ups cannot take the same name.
- **Creation**: `ops admin adduser <name> ... --all` with a random password, separate
  from the account password; then Secret, volume and pod. A failure undoes what was
  created and is shown on the page.
- **`/mcp`**: streaming reverse proxy. It replaces the user's token with the pod's own,
  and starts a sleeping pod and waits for it. Pods idle for 30 minutes stop; the volume stays.
- **Mail**: `net/smtp` with TLS; `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD`, `SMTP_FROM`.

### 2. Hosted mode in the Trustant server (`main/`, `TRUSTANT_HOSTED=1`)

- Only `/mcp` and `/api/v1/init` are served: no UI, no terminal, no other `/api`.
- The app and its OpenServerless password come from the pod's Secret. The pod has
  **no kubeconfig**, so `handleRepo` (`repo.go`) and `ensureAppAccount` (`launch.go`)
  skip `kubeget`/`adduser`. The clone step is factored out of `handleRepo` and reused.
- Both workspace **and workbench** are on the volume: in the normal image the
  workbench is wiped at restart, which would lose unsaved work when a pod sleeps.
- Tools left out: `apps_list` and the other app tools, Git push, publish. Kept:
  `app_show`, `app_status`, `app_save`, files, actions, data browsers, proxied servers.
- `mcpNotReady` waits at most 200 s instead of 10 minutes: Claude cuts calls at 240 s.

### 3. Isolation

- User pods live in the namespace `trustant-users`: non-root, no service account
  token, no privilege escalation, CPU and memory limits (1 CPU, 2 GB by default).
- NetworkPolicy: in, only from the gateway; out, only DNS, the apihost, the
  OpenServerless data services and the internet. Not the Kubernetes API, other
  user pods or private addresses.
- The gateway alone holds the admin kubeconfig, and never runs user code.

### 4. Abuse limits

Creating everything before activation lets strangers consume the cluster, so:

- at most 3 sign-ups per hour per address and 20 in total, and 100 accounts (configurable);
- at most 20 pods running at once (configurable); beyond that a clear "try later";
- **accounts never activated are deleted after 48 hours**, with user, pod and volume;
- sign-in attempts are limited, as in `main/auth.go`.

### 5. Deployment

- `image/gateway.yaml` (new): namespace, gateway Deployment and volume, RBAC,
  NetworkPolicy, Ingress for `try.trustant.ai`.
- `util/setup-gateway.sh <host>` (new): reads the SMTP settings from a file, loads the
  certificate made by `util/setup-ssl.sh` into a TLS secret, adds a certbot deploy hook
  so a renewal reaches Traefik, and applies the manifest.
- It **stops if the normal Trustant UI is reachable on the public domain without
  login** (`trustant.try.trustant.ai`): that UI has a terminal and no password by default.
- `image/Dockerfile`, `util/build.sh`, `util/hotfix.sh`: add the `trumcp` binary.
- Manifests stay in this repo, so `oplugins-truinst` is not touched or pushed.

## Order of work

One issue and one branch, a commit for each step:

1. Checks on a real cluster, before writing code: who serves `/` on the apihost host
   (our Ingress must not shadow `/api/v1`); `ops ide login` and deploy from a pod
   without kubeconfig; NetworkPolicy enforced. A surprise here updates this plan.
2. Hosted mode in `main/`.
3. Gateway: OAuth and accounts, then pods and proxy, then home page and mail.
4. Manifest, setup script, image.
5. Specs: `spec/<issue>-trumcp-gateway.md`, `spec/22-mcpserver.md`, `spec/9-util.md`, `AGENTS.md`.

## Out of scope

Publishing and Git push from hosted accounts, more than one app per user, an admin
page, CAPTCHA, more than one server node. The default k3s storage does not enforce
volume size, so disk use must be watched.

## Verification

- Go tests (`cmd/trumcp`, `main`): the full OAuth flow with the SDK's own client;
  PKCE, redirect and refresh-reuse failures; name proposal and simultaneous sign-ups;
  no token before activation; token of user A never reaches pod B; undo on failure;
  48-hour cleanup; hosted tool list and refused routes. Cluster and SMTP are faked.
- The existing `trumcp` and `main` tests still pass.
- On the cluster, with two accounts: from A's pod, B's pod, the Kubernetes API and
  the gateway's files are unreachable; a sleeping pod wakes with unsaved files intact.
- End to end on `try.trustant.ai`: home page, Add to Claude, sign-up, mail, activation,
  then "change the title and show the app" in claude.ai; the same from Claude Code.
- Needed from the user for this: access to the server, and SMTP credentials.
