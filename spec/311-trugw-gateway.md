# trugw, the Trustant gateway: public multi-user MCP server over HTTPS

## Context

Today `trumcp` is a stdio bridge on the user's own machine, talking to their own
Trustant VM. We want `https://try.trustant.ai` to be a public server: anyone adds
it to Claude as a connector, registers, gets an app made from `trureact`, and
builds it from their own Claude with nothing to install.

The obstacle: `main/mcp*.go` serves **one app**, with one global `ops` login
(`~/.ops`), one init and one set of proxied MCP servers. Public users also run
their own code on the server (`npm install`, `vite build`).

**Decisions taken with the user**

- One k3s pod per user. A new program, `trugw` (`cmd/trugw/`, own Dockerfile), is the
  gateway in front of the pods. `trumcp` stays the stdio bridge it is today.
- App files live on the server, edited through the existing MCP tools.
- Everything is created on form confirmation; the email only unlocks access.
- Activation mail goes through a configurable SMTP server.
- The cluster is the Trustant Serverless one (`truserverless`, domain `miniops.me`). An
  nginx proxy with the Let's Encrypt certificate publishes it as the public domain,
  like the host-rewrite proxy `start.sh` installs (`apihost-proxy`).
- `util/setup-gateway.sh <domain>` builds both images, loads them in k3s and installs
  everything, including the certificate renewal.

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
Claude --HTTPS :443--> nginx proxy (Let's Encrypt certificate)
                         |- try.trustant.ai          --> trugw
                         |    |- /                        home page
                         |    |- /.well-known, /oauth/*   OAuth server
                         |    |- /mcp                     token -> user -> that user's pod /mcp
                         |    '- creates users, pods, volumes; sends mail
                         |- <user>.try.trustant.ai   --> Traefik, as <user>.miniops.me
                         '- trustant. truacp. vite.  --> 404, never forwarded
user pod = the Trustant image in hosted mode, one app, own ~/.ops, own volume
```

TLS ends at the proxy; behind it everything is HTTP inside the cluster.

### 1. Gateway: `cmd/trugw/` (new Go module, like `cmd/trumcp/`)

Its only direct dependency is the go-sdk, at the version pinned in `main/go.mod`.
`cmd/trugw/Dockerfile` builds a small image of its own: the binary plus the `ops` CLI,
which it needs to create users.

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
- `miniops.me` resolves to `127.0.0.1` inside pods, so the pod gets host aliases sending
  `miniops.me`, `<user>.miniops.me`, `s3.` and `stream.` to Traefik.
- Links shown to the user use the public name (`https://<user>.try.trustant.ai`).
- `mcpNotReady` waits at most 200 s instead of 10 minutes: Claude cuts calls at 240 s.

### 3. Isolation

- User pods live in the namespace `trustant-users`: non-root, no service account
  token, no privilege escalation, CPU and memory limits (1 CPU, 2 GB by default).
- NetworkPolicy: in, only from the gateway; out, only DNS, the apihost, the
  OpenServerless data services and the internet. Not the Kubernetes API, other
  user pods or private addresses.
- The gateway alone holds the admin kubeconfig, and never runs user code.
- **The normal Trustant UI must not run on this cluster without login.** It has a
  terminal and cluster credentials, and any user pod could reach it through Traefik.

### 4. Abuse limits

Creating everything before activation lets strangers consume the cluster, so:

- at most 3 sign-ups per hour per address and 20 in total, and 100 accounts (configurable);
- at most 20 pods running at once (configurable); beyond that a clear "try later";
- **accounts never activated are deleted after 48 hours**, with user, pod and volume;
- sign-in attempts are limited, as in `main/auth.go`.

### 5. Images: `util/build.sh --k3s`

A new mode that builds the Trustant image for the host architecture and loads it into
the local k3s, ready to use.

- It does **not** deploy the normal UI, write `opsroot.json`, touch git tags or commit,
  all of which `--build` does.
- It works with Docker and nerdctl, reusing `image/runtime.sh` and the existing import
  step, and records the tag it built for `setup-gateway.sh`.
- Loaded images are pinned in containerd. They exist in no registry, so if k3s removed
  them to free disk space, sleeping users could not start again.

### 6. Installation: `util/setup-gateway.sh <domain>`

Run on the k3s server, for example `util/setup-gateway.sh try.trustant.ai`. It can be
run again at any time.

1. **Check**: k3s is running; `/etc/letsencrypt/live/<domain>/` exists (otherwise it
   says to run `util/setup-ssl.sh`); SMTP settings are in `/etc/trustant/gateway.env`
   (mode 0600; when missing it writes a template and stops); the normal UI is not
   running without login (otherwise it gives the command to remove it and stops).
2. **Build and load both images**: Trustant with `util/build.sh --k3s`, and `trugw` from
   `cmd/trugw/Dockerfile`. `--skip-build` reuses the images already loaded.
3. **Secrets**: the Let's Encrypt certificate as a TLS secret, the SMTP settings, and
   the kubeconfig for the gateway only.
4. **Gateway**: applies `cmd/trugw/k8s/gateway.yaml` (namespaces, Deployment, volume,
   RBAC, NetworkPolicy).
5. **Proxy**: applies `cmd/trugw/k8s/proxy.yaml`, an nginx Deployment on port 443 using the
   TLS secret, with streaming and long timeouts for `/mcp`.
   - Port 443 is Traefik's today: it is released there, and Traefik keeps port 80.
   - The package's firewall rule is opened for 443 only. **Port 80 stays closed from
     outside**: through it a forged `Host` header would reach Traefik directly.
6. **Renewal**: installs `/usr/local/sbin/trustant-renew-cert` and a daily line in root's
   crontab. The job runs `certbot renew`; when the certificate has changed it updates the
   TLS secret and restarts the gateway and the proxy. When it has not, it restarts
   nothing, because a restart cuts the users' MCP sessions.
   - The script is a root-owned copy, so root never runs a file from the checkout.
   - It replaces the crontab line that `util/setup-ssl.sh` installed.

**`util/setup-ssl.sh` no longer touches the crontab.** It only creates the DNS entries
and the first certificate; its tests and `spec/309-setup-ssl.md` change with it.

Manifests stay in this repo, so `oplugins-truinst` is not touched or pushed.

## Order of work

One issue and one branch, a commit for each step:

1. Checks on a real cluster, before writing code: releasing port 443 from Traefik and
   giving it to the proxy; an app reached through the rewritten name; `ops ide login` and deploy from a pod
   without kubeconfig; NetworkPolicy enforced. A surprise here updates this plan.
2. Hosted mode in `main/`.
3. Gateway: OAuth and accounts, then pods and proxy, then home page and mail.
4. `build.sh --k3s`, the `trugw` image, manifests, `setup-gateway.sh`, renewal job, and
   the crontab removed from `setup-ssl.sh`.
5. Specs: this file, `spec/22-mcpserver.md`, `spec/build.md`, `spec/309-setup-ssl.md`,
   `spec/9-util.md`, `AGENTS.md`.

## Out of scope

Publishing and Git push from hosted accounts, more than one app per user, an admin
page, CAPTCHA, more than one server node. The default k3s storage does not enforce
volume size, so disk use must be watched.

## Verification

- Go tests (`cmd/trugw`, `main`): the full OAuth flow with the SDK's own client;
  PKCE, redirect and refresh-reuse failures; name proposal and simultaneous sign-ups;
  no token before activation; token of user A never reaches pod B; undo on failure;
  48-hour cleanup; hosted tool list and refused routes. Cluster and SMTP are faked.
- Script tests, in the style of `main/setup_ssl_script_test.go`: `build.sh --k3s` leaves
  git and `opsroot.json` alone; `setup-gateway.sh` stops at each failed check; the renewal
  job restarts nothing when the certificate is unchanged.
- The existing `trumcp` and `main` tests still pass.
- From outside: 80 and 6443 closed, `trustant.try.trustant.ai` gives 404, and
  `<user>.try.trustant.ai` has a valid certificate.
- On the cluster, with two accounts: from A's pod, B's pod, the Kubernetes API and
  the gateway's files are unreachable; a sleeping pod wakes with unsaved files intact.
- End to end on `try.trustant.ai`: home page, Add to Claude, sign-up, mail, activation,
  then "change the title and show the app" in claude.ai; the same from Claude Code.
- Needed from the user for this: access to the server, and SMTP credentials.
