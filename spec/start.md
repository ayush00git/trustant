# Repository-root `start.sh`

> **Paths.** The release identity is `main/version.txt`, the seeded env file is `main/.env` (from `main/.env.dist`), and the runtime submodules it initialises are `main/mcp` and `main/acp`.

This specification defines the repository-root `start.sh`, which brings up a
Trustant development environment. It supports two hosts, selected
automatically by `uname -s`:

- **macOS** — provisions a local Trustant VM with Lima and wires it up so the
  rest of the tooling (ssh.sh, setup.sh, build.sh, publish.sh) finds it in
  ~/Library/Application Support/Trustant/ — the same place the macOS app writes.
  This is the whole of the "macOS (Lima VM)" section below.
- **native Linux (Debian 12+ or Ubuntu 24.04+)** — there is nothing to virtualize, so VM creation is
  skipped entirely and only the environment initialization runs, directly on
  this host. See "Native Ubuntu Linux" at the end.

Any other operating system is unsupported and aborts: the entire flow is
apt/dpkg-based.

Windows is reached through the same native-Linux path: `start.ps1` creates a
WSL2 Ubuntu and runs this script inside it. `start.sh` itself stays entirely
Windows-unaware — see "Windows (WSL2)" at the end.

The two paths share every provisioning payload — ollama, kubefwd, jq and gh
are the same Ubuntu bash on
both, differing only in whether they run in the VM or on this machine. They are
therefore implemented once and dispatched through a single indirection, rather
than duplicated per host.

# macOS (Lima VM)

## Download + cache the package (host side, before booting the VM)

The cluster package is the Trustant Serverless deb, published on
`pub.trustant.ai` under a fixed naming scheme:

    https://pub.trustant.ai/truserverless/truserverless_<version>_<arch>.deb

where `<version>` is the content of `main/truserverless.txt` (e.g. `0.9.0+455258`,
the `+` sent literally) and `<arch>` is `amd64` or `arm64`. There is no index:
the URL is built directly from the pin and the HOST arch.

`main/truserverless.txt` pins the version and is a **hard pin**. If the file is
missing or empty, `start.sh` fails immediately — it must never install an
unpinned package. If the pinned version is not published, the download fails
(HTTP 404) and `start.sh` fails with a message naming the requested version, the
arch and the URL. It must never fall back to another version.

On native Linux the pin is also enforced on an **existing** install. Right after
`preflight_native`, before anything is installed (`gh`, submodules, the package),
`start.sh` compares the installed `truserverless` version with the pin. On a
mismatch it warns that all data will be removed and asks `Continue? [y/N]`:
anything but `y` aborts and leaves the package alone; without a terminal it fails
and prints `sudo apt-get purge -y truserverless`. On `y` it purges the package
(its `postrm` wipes `/var/lib/rancher/k3s`, `/home/trustant` and the `trustant`
account) and the normal install of the pinned `.deb` follows. On macOS an
existing VM is not re-provisioned, so a mismatched VM package is not checked.

Cache as `dist/truserverless_<version>_<arch>.deb`, mirroring the published
naming. If it already exists, skip the ~3GB download — a fully-cached run must
not depend on `pub.trustant.ai` being reachable. Download to a `.part` file and
move into place so an interrupted download never leaves a truncated cache entry.

Two separate version files, deliberately not conflated:

- `main/truserverless.txt` — the **cluster package** version (`0.1.0+f1553b`). Selects
  what gets installed. Hard pin, no fallback.
- `version.txt` — the **Trustant app** release identity in tagged form (`v0.4.0`),
  the single source shared with `build.sh`/`hotfix.sh`/`run.sh`; `TRUSTANT_VERSION`
  strips the leading `v`. It must not hold a second, hand-maintained copy. It no
  longer names the cached deb, and a missing value only warns.

Keep `--retry` on the download.

## start.log

A provisioning run (`./start.sh`, `-m`, `-v`) copies its whole output (stdout
and stderr, `run.sh` included) to `./start.log` through `tee`, truncating it at
the start. `-s`, `-k`, `-M`, `-c` and `-h` leave the previous log alone. `tee` ignores
INT/TERM so the cleanup after a Ctrl-C is still logged. Gitignored.

## Where the VM lives

`start.sh` exports `LIMA_HOME=<checkout>/data/lima`, so the instance is
`data/lima/trudev/` in the checkout rather than `~/.lima/trudev/`, and the Lima
identity is `data/lima/_config/user`. Every `limactl` call inherits it. `data/`
is git-ignored and in `.air.toml`'s `exclude_dir`. `main/data/`, where
`.env.dist` puts the workspace and the workbench, is in `exclude_dir` too: a
launch writing there must not make Air rebuild and restart the server. It sits inside the
virtiofs-mounted checkout, so the guest can see its own disk files — harmless.

- macOS caps a unix socket path at 103 bytes and Lima keeps its sockets in the
  instance dir (`serialv.sock` is the longest), so `start.sh` fails up front
  with "checkout path too long" instead of an obscure Lima error later.
- A VM left in `~/.lima/trudev` by an older `start.sh` is silently **ignored,
  not migrated**.

## apt without a pty

`run_privileged` (and the `install_package` block) always pass
`DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 NEEDRESTART_MODE=a`, as do
`setup.sh`'s `sudo apt-get install` lines and the `start.ps1` bootstrap. These
apt runs have no pty, so needrestart's "Restarting services..." report prints
bare LFs; restarting services is pointless on a fresh machine anyway.

A staircase (LF without CR) appears only when the **host** tty is raw. Under
`curl | bash`, `install` runs `exec ./start.sh </dev/tty`, so any `limactl shell`
inheriting that stdin runs `ssh -t` and switches the host tty to raw while it
runs; an ssh that dies uncleanly leaves it raw. Therefore every non-interactive
`limactl shell` (IP lookup, `dpkg -l` checks) reads `</dev/null`,
and only `setup.sh` and `run.sh` keep the terminal. `restore_tty` (`stty sane`
when stdin is a terminal) runs before and after both, on their failure path,
and from an INT/TERM trap.

Both `limactl start` calls go through `start_vm`, which traps ^C (SIGINT/SIGTERM)
for the duration of the boot only. `limactl start` hands the VM to a detached
hostagent, so interrupting the client alone would leave the VM booting. On ^C the
trap restores the tty, force-stops the VM and exits 130. When the VM was created
by this run it is also deleted: otherwise the next `./start.sh` would find it,
take the existing-VM path and skip provisioning. After the boot, `start_vm`
reinstalls the global INT/TERM trap.

## Boot the VM, then install (NOT via cloud-init provision)

The Lima config turns off Lima's own containerd (`containerd: {system: false,
user: false}`): k3s brings its own. With Lima's default rootless containerd the
boot apt-installs `uidmap fuse3 dbus-user-session`, after which Ubuntu 24.04's
`systemd-logind` (255.4-1ubuntu8.17) was seen spinning at 100% CPU on a stale
pidfd. Every ssh/sudo login then waited 120s for logind and `limactl start`
timed out after 10 minutes. Without it the VM is ready in about 15 seconds.

Create an Ubuntu VM with Lima using vmType: vz and a vzNAT network. Do NOT install
the package as a Lima `provision` script: that runs inside `limactl start`'s
readiness wait, which times out after ~10min on the big package. Instead boot a
bare VM fast, then copy the cached deb in (`limactl copy`) and `apt install` it
over `limactl shell`, where the install is not time-bounded.

## cloud-init progress

`limactl start` only reports that it is waiting. While it runs (`start_vm`, a
new VM and a restarted one alike) `start.sh` follows the guest's serial console
log in the instance dir (`serial.log`, `serialv.log`) with `tail -F` and prints
the lines that contain `cloud-init`, indented, without the console's carriage
returns and colour codes (issue #361). A log left by an earlier boot is
followed from its end, a new one from its first line. The follower is stopped
when `limactl start` returns and when the boot is interrupted, and it never
fails the start.

## Networking

The VM gets two interfaces: lima0 (reachable from the macOS host; its address is
`current.ip`) and eth0 (outbound NAT, NOT host-reachable). The routes are left
as Lima makes them (issue #361): no netplan override, no `netplan apply`.

The package once installed a firewall rule that DROPs :80/:443/:6443 on the
default-route interface, which with Lima's routes is lima0 and would cut the
host off. So, right after the package is installed, delete every `INPUT` rule
that drops one of those ports, when there is one (`iptables -S INPUT`, then
`iptables -D` of the same spec). The pinned package installs no such rule, so
this is normally a no-op. Native Linux deletes nothing: there the rule protects
the host's real default route.

The Lima config tells Lima not to forward guest port 8910 (`portForwards`,
`ignore: true`): on the host `127.0.0.1:8910` belongs to `trumcp --proxy`.

## Authorize ssh

ssh.sh connects as trustant@<ip> with the Lima identity, but the package creates
the 'trustant' user without any authorized_keys. Append the Lima pubkey(s) to
/home/trustant/.ssh/authorized_keys during install.

### ssh.sh has three access modes

`ssh.sh` is the single user-facing entry point into the VM, and it takes a mode
flag because there are three distinct places to land: your own development
files, the `trustant` user's installation, and the container running inside it.

- `-d` — **development access**. Logs in as the mirrored guest user (`$USER`)
  and `cd`s to the directory `ssh.sh` was called from (captured before the
  script moves to the repo root), so the shell opens on your development files at the same
  path as on the host.
- `-p` — **production access**. Logs in as `trustant`, the user that owns the
  Trustant folder and the deployed installation. No `cd`; you land in that
  user's home.
- `-i` — **image access**. Logs in as `trustant` and immediately hops one level
  further in, into the running container:
  `sudo k3s kubectl -n openserverless exec -ti trustant-0 -c trustant -- bash`.
  This is the shell for inspecting the deployed image itself — the
  `supervisord`-managed processes, `/usr/local/bin/trustant`, the packaged
  toolchain — as opposed to the VM hosting it.
- `-h` — prints the usage above.

**Called with no arguments at all, `ssh.sh` prints the help and exits** rather
than opening a shell — the modes are not interchangeable, so which one you want
is always stated. `./util/ssh.sh -d` is the interactive development shell.

Extra arguments after the flag are run as a command instead of opening an
interactive shell — under `-i` they run inside the container. The flag is
optional and dev is the fallback mode, so the existing flagless command
invocations (`./util/ssh.sh ./setup.sh`, `./util/ssh.sh ./run.sh`, `./util/ssh.sh
./util/screenshot.sh`) keep their previous meaning.

### start.sh must never call ./util/ssh.sh

`ssh.sh` is the **user-facing** wrapper: with no command it always ends in an
interactive shell. `start.sh` once probed reachability with `./util/ssh.sh true` — the
argument was ignored, so the probe opened a shell and blocked the rest of the
run. `./start.sh -v` therefore never reached the step that opens VS Code, and the
user was dropped into a VM shell instead, with no error to explain it.

Reachability is probed by `probe_ssh` calling `ssh` directly with the identity in
the support dir, under `BatchMode=yes` so a missing or unauthorized key fails
instead of prompting for a password and hanging an unattended start.

It deliberately does **not** use `run_guest`/`limactl shell` either. What has to
be proven is that *ssh with that identity* works, because that is the path VS
Code Remote-SSH takes; `limactl` would succeed even when ssh could not connect,
and the failure would surface later as a Remote-SSH error with no context.

### Waiting for ssh, and the logind self-heal (#178)

Ubuntu 24.04's systemd-logind (255.4) can wedge: sshd accepts and authenticates,
then `pam_systemd` stalls every session ("Failed to create session: Connection
timed out"), while `limactl shell` keeps working. `ConnectTimeout` never fires
there, so every ssh attempt is bounded **as a whole** by `run_bounded` (a
sleep-and-kill watcher, since macOS has no `timeout`).

`wait_for_ssh_ready` runs before VS Code opens (existing-VM path always, fresh
path with `-v`) and narrates each step:

1. three ssh attempts, 30s each, each one printed;
2. on failure, `heal_logind`: check `loginctl list-sessions` through `limactl
   shell`; if it does not answer, `systemctl restart systemd-logind`, then
   re-check (success is the re-check, not the restart's exit status);
3. three more 30s attempts;
4. still failing: `ssh_diagnostic` prints the target and identity, VM status,
   whether port 22 is open, whether logind answers, the last sshd/pam journal
   lines, and the reboot/rebuild commands — then fails.

The one-off probe in `refresh_support_files` is bounded to 10s and only warns.

`ensure_ssh_config` also removes the pre-rebrand `# >>> trustable trudev >>>`
block: ssh takes the first matching `Host`, so a stale one kept claiming the
`trudev` alias with an old IP.

## Mount the current folder

Mount the folder start.sh runs from (`$(pwd)`) into the VM at the SAME path via a
writable virtiofs mount in the Lima config (`mounts: [{location, mountPoint, writable:true}]`).
Same path host-and-guest so absolute paths line up on both sides.

## Mirror the current user into the VM

Also create a guest account matching the current macOS user (`id -un`) with the
same UID (`id -u`), so files under the virtiofs mount keep the host's ownership
inside the VM. Give them passwordless sudo (`/etc/sudoers.d/90-<user>`) and copy
trustant's authorized_keys across so `ssh <user>@<ip>` works too.

Idempotent and re-run on every start (not only fresh installs), since an existing
VM may predate the user. Skip when the host user is already `trustant` or `root`;
only pin the UID when it isn't already taken by another account.

## k3s API cert

Nothing is added to the k3s API certificate (issue #361; `ensure_tls_san` is
gone, on both hosts). Inside the VM everything uses `127.0.0.1` and the
`miniops.me` names. On the host, `util/get-k3s-kubeconfig.sh` rewrites the
server of the VM's kubeconfig to `https://<VM IP>:6443` and adds
`tls-server-name: localhost`, a name the certificate already covers.

## Write the support files

Read the host-reachable ip (the lima0 / 192.168.252.x address from hostname -I) and write:

- ~/Library/Application Support/Trustant/current.ip   -> <ip>
- ~/Library/Application Support/Trustant/apihost      -> http://miniops.me
- ~/Library/Application Support/Trustant/id_ed25519   -> copy of the limactl key ($LIMA_HOME/_config/user)

The apihost is the canonical `miniops.me` name (issue #361): nothing in the VM
rewrites hosts for the host any more.

## The host proxy is `trumcp --proxy`

`start.sh` deploys no reverse proxy: not the nginx Deployment `apihost-proxy`
on `:8080` in k3s, and not nginx on `:8911`. Both are gone on both hosts
(issue #361), and the script that installed nginx, `util/proxy.sh`, is deleted.

On macOS a plain start (the one that ends with `run.sh`) runs
`~/.local/bin/trumcp --proxy --port 8910` in the background on the host
(`proxy_up`), before `trumcp --up` and `run.sh`, and stops it when `run.sh`
ends and on Control-C (`proxy_down`, after `mcp_down`, before the VM is
stopped). It listens on `127.0.0.1:8910` and forwards `<label>.<anything>` to
the VM as `<label>.miniops.me` ([22-mcpserver.md](22-mcpserver.md)), so the
browser is opened on `http://trustant.127.0.0.1.nip.io:8910/`. For this
`trumcp` is always built and installed by `start.sh`, with every option and
whether or not an agent config exists; only the registration depends on them.
A failed build or a busy port is not fatal: the URL is then the one on
`current.ip`.

`-m` and `-v` run no proxy, and neither do native Linux and Windows, where the
server listens on the host's own `:8910` (WSL forwards `localhost`).

An existing VM keeps what earlier versions installed (the netplan file, the
SAN, `apihost-proxy`, nginx on `:8911`); nothing removes them.

## CPU ollama in the VM

Install ollama as a host process inside the VM (not a pod), pinned to the
image's OLLAMA_VERSION (the `ARG OLLAMA_VERSION=` line in image/Dockerfile), and
enable its systemd service so it serves on localhost:11434 — the app's
OLLAMA_ENDPOINT. Apple's vz gives the Linux guest no GPU passthrough, so this is
CPU-only; that's fine because the app mostly uses cloud models. Idempotent: skip
the install when ollama is already present at the pinned version. Runs on every
start (in the finish path), so an existing VM gets ollama too.

Cache the ~1.5GB release tarball on the HOST under `dist/`, next to the `.deb`
and for the same reason: `dist/` outlives the VM, so `./start.sh -k` followed by
a fresh start reinstalls from disk instead of re-downloading. Upstream's
`install.sh` always re-downloads and takes no local artifact, so the cached path
does the work itself — fetch
`https://github.com/ollama/ollama/releases/download/v<version>/ollama-linux-<arch>.tar.zst`
to `dist/ollama-<version>-linux-<arch>.tar.zst` via a `.part` temp file (so an
interrupted download leaves no truncated entry behind), then extract it into
`/usr/local` (`bin/ollama` + `lib/ollama/*`, clearing any stale `lib/ollama`
first) and write the `ollama` user and systemd unit that upstream would have
created. The guest reads the cache entry straight off the mount — same path in
the VM as on the host — so nothing is copied in. An existing cache entry is
reused as-is; the download runs only when the file is absent.

The extraction is **staged** (issue #285): the archive is unpacked into a
temporary directory under `/usr/local` and `bin/ollama` + `lib/ollama` are moved
into place only once the whole archive is out, so a failed extraction leaves the
previous state untouched. It is retried up to 3 times, because reading the
tarball off the mount fails transiently on WSL (drvfs, `zstd: error 37 : Read
error`) while the cache entry itself is intact; only the last failure aborts the
start. Extracting straight into `/usr/local` once left a `bin/ollama` without its
`lib/ollama` or unit, and the next start accepted it as installed. "Already
installed" therefore requires the pinned version **and**
`/etc/systemd/system/ollama.service`, the last file the install writes (upstream's
installer writes it too); anything less is reinstalled. This check runs before
the tarball is cached, so an installed ollama never triggers the ~1.5GB download
(issue #302).

`OLLAMA_VERSION` is a plain variable near the top of `start.sh`, defaulting to
the image's `ARG OLLAMA_VERSION=` and overridable from the environment. It names
the cache entry, so changing it downloads that version once and leaves the
previous file in `dist/`. Anything that goes wrong with the cache — empty
version, unsupported arch, failed download — falls back to the upstream
installer, so the install never depends on the cache working. One consequence of
installing from the tarball: the upstream installer's GPU handling is skipped,
so on a native Linux host with a GPU the fallback path is what would set up
CUDA/ROCm drivers. In the VM this changes nothing — it is CPU-only either way.

## Pinned kubefwd in the VM

Install `kubefwd` 1.25.16 as `/usr/local/bin/kubefwd` on every finish path, so
both new and reused `trudev` VMs satisfy repository-root `run.sh`. Select the
official Linux archive for `x86_64` or `arm64`, verify its pinned SHA-256 before
installation, install atomically with mode `0755`, and verify the installed
version. Unsupported architectures, checksum failures, missing binaries, or
version mismatches abort provisioning with an actionable error. This
provisioning must not modify resolver configuration; `run.sh` owns the
forwarder's process lifetime.

## jq in the VM

Install `jq` with `apt-get install jq` during provisioning on every finish path,
alongside the other apt-installed tooling. It is a hard prerequisite of the
OpenWhisk wait below, which parses `/api/info`, so it must be in place before
that check runs rather than being discovered missing by it. Idempotent: skip when
`jq` already resolves.

## Removing the obsolete OPS_BRANCH / OPS_REPO exports

`ops` now resolves its task source from the binary itself: the installer
`n7s.co/get-ops-tru` pins `trustable-ai/openserverless-task`, and a clean `ops
-info` reports that repo with an empty `OPS_BRANCH`. Nothing needs to declare
the source in the environment any more.

`OPS_BRANCH` and `OPS_REPO` are therefore **obsolete, and actively harmful**:
the binary still lets both variables override its wired-in default, so any
leftover export silently points `ops` at the wrong fork. They must not be set —
not in `image/Dockerfile`, not in `/etc/environment`, not in a user shell.

Earlier versions of `start.sh` wrote a delimited managed block
(`# >>> trustant ops env >>>` … `# <<< trustant ops env <<<`) into
`~/.profile` and `~/.bashrc` of both the mirrored dev user and the `trustant`
account. That block is what pinned machines to the old `nuvolaris/bestia` fork.

`start.sh` therefore **strips that block** from both rc files of both accounts,
on every finish path, and never writes a replacement. Stripping is required
rather than merely dropping the writer: the block was rewritten whole on every
run, so existing machines carry it and nothing else would ever remove it.

Reuse the same account and file discovery the block itself used — resolve each
home from `getent passwd` rather than assuming `/home/<user>` (Lima gives the
mirrored user a suffixed home such as `/home/msciab.guest`), skip an account
that does not exist, skip an rc file that does not exist, and leave ownership
unchanged. Removal is idempotent and silent when there is no block to remove.

`image/env` must not carry them either: it is COPYed in as the container's own
`.env`, so a value left there reaches every deployed pod.

A pre-existing `/etc/environment` inside an already-built image is **not**
reachable from here; it clears on the next image build.

## Waiting for OpenWhisk

A ready k3s API and a present `openserverless` namespace do not mean OpenWhisk serves
requests — the controller comes up minutes after the cluster does. So **before**
running `setup.sh`, on both hosts, `start.sh` blocks until the apihost is
actually usable: `setup.sh` step 7 curls the apihost and would otherwise fail
against a cluster that is merely booting. The check runs from where the cluster
is (inside the VM on macOS, on this host on Linux), in three stages so a failure
names the one that lost:

0. every pod in namespace `openserverless` is `Running` with all its
   containers ready (`k3s kubectl get pods`, at least one pod). The pods of
   jobs (owner kind `Job`: init and cron jobs) are skipped: they complete or
   fail on their own, and a failed cron job would hold every start for the
   whole timeout.
   The count of pods not ready is printed when it changes. Without this the two
   probes below can pass while the cluster is still settling, and a new account
   then finds its services (S3, Postgres, Redis, Milvus) missing. A timeout here
   is only a warning listing the pods still pending: the probes decide;
1. `curl http://miniops.me` answers at all — traefik and the ingress are wired;
2. `curl http://miniops.me/api/info | jq -r .description` returns `OpenWhisk` —
   the controller itself is serving, not merely some other backend reachable
   behind the same ingress.

Each stage retries every 4s for up to 10 minutes. Stages 1 and 2 then abort the
run with the stage that timed out (the second one also reporting the last
description seen).

**Stale host-port rules on a fresh install (issue #294).** The truserverless
package ships a preloaded k3s state built on a machine with another node IP
(`10.1.0.218` at the time of writing). On its first start in a new VM or distro
k3s brings up the snapshot's `svclb-traefik` (hostPorts 80/443) pods (and, in a
VM made before issue #361, `svclb-apihost-proxy` on 8080), and the CNI `portmap` plugin writes their
`CNI-HOSTPORT-DNAT` rules. Seconds later k3s logs `NodeIPs changed for the node`
and **exits with status 1 on purpose** so systemd restarts it; that exit skips
the CNI teardown. The restarted k3s recreates the pods with new IPs and appends
their rules *behind* the stale ones, and iptables takes the first match: `:80`
is DNATed to a dead pod IP (soon reused by another pod, which refuses it), so
stage 1 would never pass. The guest script therefore runs
`prune_stale_hostports` before the first probe and again after every 10 failed
ones (k3s may still be mid-restart the first time): it lists the live sandboxes
(`k3s crictl pods -q`) and, for every `CNI-HOSTPORT-DNAT` rule whose sandbox id
(the `id:` in the portmap comment) is not among them, deletes the rule and
flushes and deletes its `CNI-DN-*` chain, printing
`stale host-port rule for <ports> -> <target> removed`. Rules are matched by
sandbox id, never by IP, so a live pod that reuses an old address is never
touched. The step is idempotent and never fatal. The ideal fix is in the
package's postinst (another repo); this keeps `start.sh` self-healing until then.
Manual scenario: [tests/fresh-install-hostports.md](../tests/fresh-install-hostports.md).

## GitHub CLI availability in the VM

`start.sh` must explicitly ensure GitHub CLI is installed in the VM with
`apt-get install gh` during provisioning, for both fresh and reused VMs.
Not every distro archive carries `gh`, so `ensure_gh_apt` first adds GitHub's
own apt repository (keyring at `/etc/apt/keyrings/githubcli-archive-keyring.gpg`,
source `https://cli.github.com/packages stable main` in
`/etc/apt/sources.list.d/github-cli.list`, `wget` installed if missing), then
installs `gh` from it. An already-installed `gh` package skips all of this.

Before printing the final "VM ready" summary, `start.sh` must also verify that
`gh` resolves and matches the pinned runtime version. Runtime convergence is
enforced by the mandatory in-VM `setup.sh` run in the finish path, using the
release identity defined by `GH_VERSION`, `GH_SHA_AMD64`, and `GH_SHA_ARM64`
from `image/Dockerfile`.

This applies to provisioning flows that execute `setup.sh` (fresh VM creation).

All sources (this repo and every submodule) are public: `start.sh` needs no
GitHub token and performs no `gh` login or git credential-helper setup. The
default final step is `./run.sh`
inside the VM (foreground, `limactl shell` in the mounted repo dir, as the
mirrored user); `./start.sh -v` opens VS Code over Remote-SSH instead, and
`./start.sh -m` finishes without either and keeps the MCP server registered
(until `./start.sh -M`).

Just before the final step (VM, existing-VM and native paths alike, also with
`-m`; **never with `-v`**, which skips the MCP step entirely through `SKIP_MCP`
and warns `no MCP server has been registered (-v): add it with ./start.sh -m`),
`start.sh` runs `ensure_mcp`: it builds `trumcp` **in the VM**
(`util/trumcp-build.sh`, so the host needs no Go), installs it as
`~/.local/bin/trumcp`, for the agents found on the host (Claude Code and Claude
Desktop; `start.sh` never registers Codex). With `-m` it registers them at once and prints a report: each agent
registered (with the config file it wrote), failed or without a config, that they must
be restarted, and that `./start.sh -M` removes it (issue #279). Claude Code is
found on PATH or in `~/.local/bin`. On a default start (issue #281) the
registration follows the server instead: `trumcp --up` runs in the background
next to `run.sh` (`mcp_up`), which is started with `TRUSTANT_FROM_START=1` and
prints no closing banner of its own; `--up` waits for the server, then checks
the MCP server and the current app (its init completed), registers the agents
and only then prints the closing block: the URL to open, the MCP server,
`Interrupt with ^C` / `NOTE: you need also to stop the VM with ./start.sh -s to
free resources.` / `Restart with ./start.sh` (issue #331; the NOTE, issue #352,
only where there is a VM: macOS and Windows, there with `.\start.ps1`).
**Leftover `run.sh` (issue #352).** The output of `start.sh` goes through `tee`,
so `limactl shell` has no terminal and Control-C on the host ends the connection
without signalling `run.sh`, which stays alive in the VM with `air` and
`kubefwd`. A second `run.sh` then means two `air` rebuilding and running the
same `main/tmp/main` ("Text file busy", and a server killed during a launch:
"network error"). So `run_in_vm` calls `stop_vm_run` before starting `run.sh`,
when it returns and in its Control-C trap: in the VM, for the mirrored user,
`TERM` to every `bash ./run.sh` whose working directory is the mounted checkout
(its own cleanup stops `air` and `kubefwd`), `KILL` after 10 s, then `TERM` to a
remaining `air` and `sudo -n pkill -INT` to a remaining `kubefwd`. Never fatal.
Control-C does not stop the VM: that is `./start.sh -s`.

When `run.sh` ends, Ctrl-C included, `mcp_down` removes the registration
(`trumcp -C|-D|-X`) and prints `MCP server removed from <agents>`.

**Browser (issue #298).** On the same default start a second background waiter
(`browser_up`, stopped by `browser_down` when `run.sh` ends) first waits for
`trumcp --up` to end (issue #300) - the MCP server is then initialized and
registered, or has failed with its message; without `trumcp` this wait is
skipped - and then polls
`http://trustant.<current.ip, else 127.0.0.1>.nip.io:8910/` every 2s for up to
10 minutes and opens it on the first answer: `open` on macOS, `xdg-open` on
Linux only when it exists and `DISPLAY`/`WAYLAND_DISPLAY` is set (a headless
server is left alone). `start.ps1` does the same with a `Start-Job` that
`Wait-Process`es on `trumcp --up`, then polls
`http://trustant.127.0.0.1.nip.io:8910/` (WSL localhost forwarding) and
`Start-Process`. Not with `-m`/`-v`; `TRUSTANT_NO_BROWSER=1` skips it.

**Installing over a running `trumcp` (issue #296).** `trumcp` is the stdio MCP
server of every open Claude Code, Claude Desktop or Codex session, so it is
usually running when `start.sh`/`start.ps1` runs again. `start.sh` copies to
`trumcp.tmp` and `mv -f`s it over the binary, which Unix allows (the running
processes keep the old inode). Windows refuses to overwrite or delete a running
exe but allows renaming it, so `start.ps1` (`Install-Trumcp`) does the same in
three moves: sweep the `trumcp.exe.old*` copies a previous run left (the ones
still in use stay, silently), skip the install when the installed binary already
has the built one's hash, else copy to `trumcp.exe.tmp`, rename the current
`trumcp.exe` to `trumcp.exe.old` (or `.old-<timestamp>` when `.old` is still in
use), and rename `.tmp` into place. The agents keep the renamed file until they
restart, which the script says in one line
(`trumcp.exe updated: restart Claude Code / Claude Desktop / Codex to use the new one`).
When even the rename fails, the warning names the cause and the agents holding
the exe (`in use by claude.exe (pid N), ...`), and what to do (close them or run
`.\start.ps1` again later); nothing is registered. A failure here is never fatal.

**Leftover VMs (issue #290, macOS).** A `limactl hostagent` that outlives its
instance (a stop or delete that did not reach it) keeps its VM running. Every
`trudev` VM has the same MAC and so the same IP: the host then reaches a VM
without the dev server part of the time and `:8910` flaps. `kill_stale_vms`
kills every hostagent whose `--pidfile` is this checkout's
`data/lima/trudev/ha.pid`, except the pid written in that file: `kill`, up to
10 s, then `kill -9`; the VM ends with its hostagent. It runs wherever a VM is
stopped: in `stop_vm` (Control-C, the end of `run.sh`, a leftover running VM
found by a plain start), after `-s` and `-k`, and when a boot is interrupted.
It no longer runs at the beginning of every start (issue #361). It warns with
the pids, is silent when there is none and never fails the start.

`start.ps1` does the same for the Windows agents (`Register-Mcp` and its final
step, built in the WSL distro) and runs `start.sh -m` with `TRUSTANT_SKIP_MCP=1`.
Its native calls (`wsl.exe`, `trumcp.exe`) pipe to `Out-Null` and never redirect
stderr (`*>`, `2>&1`): Windows PowerShell 5.1 turns a redirected stderr line of a
native command into a terminating error under `$ErrorActionPreference = 'Stop'`,
which in the `finally` block would skip the removal.
Failures are warnings (see [22-mcpserver.md](22-mcpserver.md)).

## .env seeding (first step)

Before anything else on either host, `start.sh` ensures a `main/.env`
exists, seeding it from `.env.dist` when absent. An existing `.env` is **never**
overwritten — it holds the user's real credentials. A missing `.env.dist` is a
hard failure.

The copy is verbatim. `.env.dist` ships no `<placeholder>` values, so the seeded
file already satisfies `setup.sh` step 1, which hard-fails on any value still in
that shape. As a guard against a placeholder being reintroduced to the template
later, any line matching `KEY=<...>` is reported as a warning naming the
offending lines — surfacing it at the start of the run rather than letting
`setup.sh` abort minutes in.

Note the two `.env` creators differ by design: `setup.sh` generates in-VM values
rooted at the guest `$HOME`, whereas this step only materializes the shipped
template so the file exists from the very start of the run.

On a **native Linux host** the preflight and the `gh` install run right after
`.env` seeding — see "Ordering on a native host" below. On macOS they do not:
`gh` comes from brew there, and the VM the in-VM `gh` install targets does not
exist yet at this point.

## Re-running when the VM already exists

`./start.sh` is idempotent — an existing VM is not an error:

- Running: on a plain start it is a leftover and is stopped first (issue #360),
	then the Stopped path; with `-m`/`-v`: skip provisioning/setup, refresh support files, wait until a command
	can be executed in the VM over ssh (bounded retries + logind self-heal, see
	above), then take the selected final step (`run.sh`
	by default, VS Code with `-v`, neither with `-m`).
- Stopped: `limactl start` the existing instance, skip provisioning/setup,
	refresh support files, wait for SSH readiness, then take the same final step.

Both paths wait for the pods and for OpenWhisk (see "Waiting for OpenWhisk")
after ssh is ready and before the final step: the cluster of a VM that just
booted is not ready yet (issue #361).

Use `./start.sh -k` first only when you want a clean rebuild.

---
./start.sh -s stops the VM without deleting it, so a later `./start.sh` restarts
it (no reinstall) — the Stopped path above.
./start.sh -k stops and deletes the VM.
./start.sh -M deregisters the MCP server: `~/.local/bin/trumcp -C -D`
(Claude Code and Claude Desktop; a Codex entry is not touched), then deletes the
binary. It touches no VM and runs before any check; a missing binary is a
warning, nothing to remove.
./start.sh -c<mem>[:<cpu>] (also `-c <mem>[:<cpu>]`) saves the size of the VM in
`size.vm` in the support dir (next to `current.ip`): one line
`<memory GiB>:<cpus>`, positive integers, `<cpu>` defaulting to 4 — `-c16:8`,
`-c12` (= `12:4`). It exits without touching the VM; a bare `-c` prints the
current size; a bad value fails with the help. A start reads the file when it
**creates** the VM (Lima `memory`/`cpus`) and (re)writes a missing or invalid
one as the default `8:4`. An existing **stopped** VM with another size is
resized before it starts (`limactl edit --memory --cpus`; a failure is a
warning and it starts as it was); a **running** one is left alone, with a
warning to `./start.sh -s` and start again. On native Linux there
is no VM: the file is saved with a warning that nothing uses it.
`.\start.ps1` is unchanged: its `-c` (`-Clean`) still runs `trumcp --clean`
(Codex included) and deletes `%USERPROFILE%\.local\bin\trumcp.exe` — PowerShell
parameters are case-insensitive, so `-M` cannot be told from `-m`, and the WSL
size is the global `.wslconfig`. There, `%USERPROFILE%\.local\bin\trumcp.exe`; when a running agent holds the exe
it cannot be deleted, so it is renamed to `trumcp.exe.old` with a warning naming
the agents (`is in use by claude.exe (pid N): renamed to trumcp.exe.old, deleted
on the next start`), never reported as deleted; the next start or `-c` sweeps it.
./start.sh -h (`.\start.ps1 -h`, `-Help`) lists the options and exits; `start.sh` then prints the size of the VM
(`size.vm`, written as the default when missing) and, only when the VM answers one ping of `current.ip` (1 second), where the MCP server is registered
(`trumcp -l`, or `not installed`); otherwise one line says the VM is not reachable. Any other
unknown `start.sh` option fails with the help.


---
add user in group sudo and do not create another group (use useradd -g sudo)

# Native Ubuntu Linux

On a Linux host `./start.sh` **skips VM creation entirely** and initializes this
machine directly, so that `./setup.sh` and `./run.sh` are then usable exactly as
they are inside `trudev`.

## Sudo check (very first step)

Before anything else on a native host — even before `.env` seeding — `start.sh`
checks `sudo -n true` and aborts, naming the sudoers line to add, when it fails.
Passwordless sudo is assumed by `setup.sh`, by `run.sh`'s kubefwd supervisor, by
the `gh` install and by the package install (`sudo apt-get install`). macOS
needs no host sudo — everything privileged runs inside the VM — so the check
does not apply there.

## Preflight

Abort with an actionable message unless all of the following hold:

- `/etc/os-release` identifies **Debian 12+** or **Ubuntu 24.04+** (`ID` and the
  major of `VERSION_ID`; issue #234). Debian testing/sid (no `VERSION_ID`) and
  derivatives (`ID_LIKE` ubuntu/debian) only warn. Every install step below is
  `apt-get`/`dpkg`, and the Trustant Serverless package is a `.deb`. `setup.sh`
  repeats the same check.
- the architecture reported by `dpkg --print-architecture` is amd64 or arm64.
  This is the same source `ensure_deb` uses, so the preflight gate and the
  package actually selected can never disagree.
- systemd is running (`/run/systemd/system` exists and `systemctl
  is-system-running` is not `offline`). k3s is a systemd service.

Then initialize the runtime source submodules, exactly as the macOS path does —
this step is host-agnostic.

`limactl` is NOT required, and neither is `code`.

## Ordering on a native host

On this path the host *is* the target, so `gh` is installed up front. The order is:

1. the **sudo check** (above).
2. `.env` seeding — host-agnostic, first on both hosts after that.
3. **preflight** (the checks above).
4. **`gh` via apt.**
5. the rest of the native flow, starting with the submodule initialization
   (all submodules are public, cloned anonymously over https).

Preflight moves ahead of the `gh` install because that install goes through the
privileged runner, whose `sudo -n` the sudo check has already verified. Preflight
is pure checks, so hoisting it costs nothing and an unsupported host fails
before anything is installed.

These two steps run **once**, here, and not again inside the native finish path.
Both are idempotent, so a duplicate call would be harmless, but a linear
provisioning script should call them where the ordering is visible.

The macOS path is unaffected by all of this.

## Cluster

If `dpkg -l truserverless` does not report `ii`, download and cache the `.deb`
in `dist/`, then copy it into a fresh `mktemp -d /tmp/trustant-deb.XXXXXX`
directory (`0755`, file `0644`, so apt's `_apt` sandbox user can read it),
install it from there with sudo, and remove the `/tmp` copy — right after the
install, and via the EXIT trap if the install fails. This mirrors the VM path,
which copies the cached deb to `/tmp/truserverless.deb` in the guest, installs
it and removes it. The installed-package check names the package
actually being installed (`truserverless`), so a host still carrying the older
`openserverless` or `trustant` package is treated as uninstalled. The install
then stops at the package's own `preinst` error, because
`/var/lib/rancher/k3s` already exists. `start.sh` never purges the old package,
since that could destroy cluster data: recreate the VM (`./start.sh -k`, then
`./start.sh`), or uninstall the old package on a Linux host. A previously cached
`dist/openserverless_*.deb` is no longer used and can be deleted by hand.

The package must match the host architecture. On Linux, detect it with
`dpkg --print-architecture` — that is what governs whether `apt-get install`
will accept the package, and it stays correct on a multiarch host where `uname`
reports the kernel's architecture. It emits exactly the strings the filenames
use, so:

- arm64 -> `dist/truserverless_<version>_arm64.deb` (URL suffix `_arm64.deb`)
- amd64 -> `dist/truserverless_<version>_amd64.deb` (URL suffix `_amd64.deb`)

macOS has no `dpkg` — the `.deb` is installed inside the VM, which runs the host
architecture under vz — so the macOS path keeps mapping from `uname -m`
(`arm64`/`aarch64` -> arm64, `x86_64`/`amd64` -> amd64) onto the same two
filenames. Anything else aborts as an unsupported architecture. The resolved
architecture is echoed before the download so a wrong-arch cache hit is visible. Print an explicit banner naming the package and what it installs
first — this is the one step that mutates the host outside the repository.

Two deliberate differences from the in-VM install:

- **No firewall rule is deleted.** The VM path deletes a package rule that
  drops :80/:443/:6443, because there it would sit between the Mac and k3s. On
  a native host such a rule protects the real default route, as intended.
- **No authorized_keys grafting** for the package-created `trustant` user. That
  exists so `ssh.sh` can reach the VM; nobody ssh's into the machine they are
  sitting at.

A **running nginx is stopped and disabled** first (`stop_nginx_native`), with a warning that says how to undo it:
it holds port 80, so the package refuses to install, and after a reboot it could take the port before the cluster.
Its configuration is not touched.

If the package is already installed, skip straight to verification.

Then wait for the local k3s to serve `/readyz` and for the `openserverless` namespace
to appear. A fresh install needs 60–90s before OpenWhisk is up, and `setup.sh`
step 7 curls the apihost, so it must not run against a booting cluster.

Probe with `sudo -n k3s kubectl`, which points itself at
`/etc/rancher/k3s/k3s.yaml`. Only fall back to a plain `kubectl` when `k3s` is
absent, and then pass `--kubeconfig /etc/rancher/k3s/k3s.yaml` explicitly: this
step runs before `setup.sh` writes `~/.ops/tmp/kubeconfig`, so k3s.yaml is the
only kubeconfig that exists yet, and a bare `sudo -n kubectl` would run as root
with no `KUBECONFIG` and probe the default `localhost:8080` — hanging the full
180s timeout against a perfectly healthy cluster. Hosts with a snap-installed
`kubectl` on `PATH` hit exactly this. The timeout message names the command it
probed with, so the failure is diagnosable.

## Support files

Resolve the host-reachable address as the source address of the default route
(`ip -4 route get`), falling back to `127.0.0.1` on a host with no default route.
Write, under `${XDG_CONFIG_HOME:-$HOME/.config}/trustant/`:

- `current.ip` -> `<ip>`
- `apihost`    -> `http://miniops.me`

There is no `id_ed25519`: nothing ssh's anywhere on this path.

The apihost is the canonical `miniops.me` name, as on macOS (issue #361): no
host-rewrite proxy is deployed. From another machine Trustant is reached on
`http://trustant.<ip>.nip.io:8910`, which the server itself accepts.

`configure.go`'s `apihostFilePath()` resolves this identical location for
`GOOS=linux`, so the Go server honours the written value. Leaving that case
empty would make the server silently fall back to `http://miniops.me`.

`build.sh` deliberately needs no change: it keys its "ship the image over ssh to
the Mac VM" branch on `id_ed25519` **and** `current.ip` both existing under the
*macOS* support path. The Linux support dir is elsewhere and carries no key, so
`build.sh` keeps taking its local-k3s branch. Do not "fix" this by teaching
`build.sh` about the Linux support dir.

## Shared provisioning

Run the same helpers the macOS finish path runs, against this host:

- ollama on `localhost:11434`, pinned to the image's `OLLAMA_VERSION`, from the
  same `dist/` cache (see above). Unlike the VM, a native host is not restricted
  to CPU, but the cached tarball path installs no GPU drivers — only the
  upstream-installer fallback detects CUDA/ROCm;
- the pinned `kubefwd` 1.25.16 with its SHA-256 verification;
- the `gh` and `jq` apt packages.

Then wait for OpenWhisk on `http://miniops.me` (see above), run `./setup.sh`
directly (not through `limactl shell`), and verify the pinned `gh` runtime version.

## Flags

- `-i` gets a server ready for `util/setup-gateway.sh` and ends without starting Trustant:
  1. sudo check, preflight, version check (with its purge prompt), nginx stopped, package, wait for k3s;
  2. `ensure_gateway_tools`: with apt, whichever of git, curl, jq, openssl, iptables and cron is missing;
     `docker.io` and `docker-buildx` when there is neither Docker nor nerdctl; Node 24 (NodeSource, as in
     `setup.sh`) when there is no `npm`. When Docker refuses the user, it is enabled and the user added to
     the `docker` group, which takes effect at the next login: a final warning says so;
  3. the wait for OpenWhisk, which also drops the stale host-port rules (issue #294);
  4. the Go of `main/go.mod` when missing, with `g` as in `setup.sh` (`ensure_go_native`), and `trumcp`, built
     and copied to `~/.local/bin` (`install_trumcp`, shared with `ensure_mcp`) but registered in no agent.

  No `.env`, `gh`, ollama, `kubefwd`, support files, `setup.sh` or `run.sh`. The certificate and Fastmail stay
  with `util/setup-ssl.sh` and `util/setup-gateway.sh`. On macOS `-i` is refused, because the package lives in
  the VM there.
- `-s` and `-k` are VM lifecycle operations with no native equivalent. They must
  exit non-zero with an explanatory message and must never be reinterpreted as
  "stop or destroy this machine's k3s".
- `-v` is accepted but never opens VS Code on this path (the sources are already
  local); because there is no hop to take, it means "prepare only" and stops
  before the dev loop, like `-m` but without registering the MCP server.
- `-m` finishes after provisioning without starting the dev loop, and registers
  the MCP server until `-c`.

## Final step

A plain `./start.sh` finishes by running `./run.sh` on this host, in the
foreground, after `setup.sh` has installed the toolchain — the native
counterpart of the VM path's `run.sh`-inside-the-VM finish, so one command takes
a fresh Ubuntu host to a running dev server. `run.sh` owns `kubefwd` and `air`,
so Ctrl-C is how the dev server is stopped. `-m` and `-v` stop before this step
and print `./run.sh` as the next step instead.

## Summary

Print the apihost, the ollama endpoint, and a
`vscode` line; when the dev loop is not being started, also print `./run.sh` as
the next step. Omit the ssh, mount, stop, and destroy lines — none of them exist
here.

The `vscode` line prints the command that opens the sources, not a Remote-SSH
hop: on a native host the repo is already local, so connecting is just
`code <repo dir>`. When `code` is not on `PATH`, print that same command as a
hint plus the "Shell Command: Install 'code' command in PATH" pointer, and carry
on. Unlike the macOS path — where a missing `code` is a hard `fail` because
Remote-SSH is the only way in — VS Code is never required here, so its absence
must never abort a run that has otherwise succeeded.

Re-running is fully idempotent: an installed package, a ready cluster, and an
already-provisioned toolchain are all verified rather than redone.

# Windows (WSL2) — `start.ps1`

Windows has no native path in `start.sh`. It is reached instead through
`start.ps1`, a PowerShell 5.1 script at the repository root that stands in for
Lima: it creates the Linux environment, mirrors the user into it, and then runs
`./start.sh` inside it, which takes the native-Linux path (`uname -s` = `Linux`)
described above. Nothing in `start.sh`, `setup.sh` or `run.sh` is
Windows-aware, and none of them may be taught to be.

## What it provisions

- A WSL2 distribution named `trudev`, installed from the `Ubuntu-24.04` image
  with

      wsl --install --distribution Ubuntu-24.04 --name trudev --location <checkout>\data\wsl --no-launch

  `--location` puts the distribution's virtual disk in `data\wsl` of the
  checkout — the counterpart of `data/lima` — so it lands on whatever drive the
  checkout is on (e.g. `D:\trustant\data\wsl`). Both `--name` and `--location`
  are checked in the `--install` section of `wsl --help` before installing; an
  older `wsl.exe` fails with "run wsl --update". An existing `trudev` is reused
  wherever it lives (WSL has one per-user registry), silently.

  The **instance** name (`-Distro` to override) and the **image** it is
  installed from (`-BaseDistro` to override) are two separate identities. The
  dedicated instance name mirrors Lima's `VM_NAME` on macOS and exists for the
  same reason: the dev environment can never be confused with anything else on
  the machine, this script can never adopt — and overwrite the `/etc/wsl.conf`
  of — a general-purpose Ubuntu the user installed themselves, and `-k` can
  never unregister a distribution the user created. `--no-launch` skips the
  interactive first-run account wizard: the account is created below with the
  name and rights we want. A WSL1 distribution is converted to WSL2 — WSL1 has
  no kernel and cannot run k3s.
- `%USERPROFILE%\.wslconfig` with the sizing `start.sh` gives the Lima VM
  (`memory=8GB`, `processors=4`, `swap=8GB`). This file is global to every
  distribution on the machine, so it is written only when absent; an existing
  one is reported and left alone.
- The mirrored user: the Windows account name folded to a valid Linux user name
  (`-User` to override), UID 1000 when free, in the `sudo` group, with
  `/etc/sudoers.d/90-<user>` granting `NOPASSWD:ALL`. This is the same mirroring
  the Lima path does for the same reason — the mounted worktree keeps one
  consistent owner — and `preflight_native`, `setup.sh` and `run.sh` all require
  `sudo -n`.
- `/etc/wsl.conf`:
  - `[boot] systemd=true` — k3s is a systemd service and `preflight_native`
    refuses a distribution without it.
  - `[user] default=<user>` — so a bare `wsl -d <distro>` lands as that user.
  - `[automount] options="metadata"` — keeps unix modes on `/mnt/<drive>`, so
    the scripts in the mounted worktree stay executable.
  - `[interop] appendWindowsPath=false` — `setup.sh` installs go, node, uv and
    npm into the distribution; a leaking Windows `PATH` would make `node` and
    `go` resolve to Windows `.exe` files inside Linux builds.
- The base packages the native path shells out to and the WSL image may lack:
  `sudo curl ca-certificates git iproute2 iptables zstd unzip`. `iptables` is
  what the package's postinst builds its `:80/:443/:6443` firewall dropin with;
  `zstd` and `unzip` unpack what the flow downloads. `gh` is deliberately not
  in this list: not every distro archive carries it, and a missing package
  would fail the whole install. `start.sh`'s `ensure_gh_apt` installs it from
  GitHub's own apt repository; `setup.sh` still owns the pinned-version
  convergence from the release tarball afterwards.

## The mount

There is no copy and no second clone: the worktree stays on the Windows
filesystem and the distribution reaches it through the automount, exactly as the
Lima VM reaches the macOS folder through virtiofs. `start.ps1` resolves the path
with `wslpath` and runs

    wsl -d <distro> -u <user> --cd <path> -- bash ./start.sh

`bash ./start.sh` rather than `./start.sh`, because the exec bit on a
Windows-hosted file depends on the automount options and this does not care.

### LF line endings are load-bearing

bash cannot run a CRLF script — it fails with
``syntax error near unexpected token $'in\r'`` — and a `.env` copied from a CRLF
`.env.dist` carries a trailing carriage return into every value. A Windows
checkout with `core.autocrlf=true` produces exactly that, so the repository
ships a `.gitattributes` with `* text=auto eol=lf` (plus explicit `binary` for
image types). `start.ps1` re-checks `start.sh` for CR bytes before provisioning
anything and aborts with the renormalization commands if any are found.

That covers this repository and nothing else: **`.gitattributes` does not cross a
submodule boundary.** Each submodule is its own repository with its own working
tree and its own attributes, so Git for Windows' system-config
`core.autocrlf=true` still checks them out as CRLF. The symptom is not the usual
`syntax error near unexpected token` — a CRLF *shebang* makes bash report the
interpreter as missing:

    ./setup.sh: line 686: ./setup.sh: cannot execute: required file not found

`ensure_source_submodules` therefore closes the gap on both hosts:

- the `git submodule update --init` runs under `-c core.autocrlf=false -c
  core.eol=lf`, which git propagates to the per-submodule clone and checkout, so
  a fresh checkout is LF from the start;
- afterwards `normalize_submodule_eol` walks every initialized submodule
  recursively, persists `core.autocrlf=false` / `core.eol=lf` in that
  submodule's own config, and repairs a working tree that is still CRLF
  (`git rm --cached -r .` + `git reset --hard`).

Only files stored as LF but checked out as CRLF count as damage — a submodule
that genuinely commits CRLF is left alone. Repair is skipped, with an actionable
warning rather than a hard failure, when the submodule has uncommitted changes:
the fix must never discard the user's work. The whole step is a no-op on macOS
and Linux, where `autocrlf` is off to begin with. It is also skipped when the
tree is not a git checkout (a tree unpacked from GitHub tarballs by `./install`,
which fetches `mcp`, `acp` and `acp/pi-acp` at their pinned commits itself).

## The final step

`start.ps1` owns the finish, exactly as the macOS half of `start.sh` does, and
for a reason that cannot be worked around from the shell side: WSL reaches
`start.sh` through its **native-Linux** path, and that path deliberately
disables both final steps (`if $NATIVE_LINUX; then OPEN_VSCODE=0; RUN_APP=0;
fi`) because a native host has no VM to shell into. `-v`/`-m` handed to
`start.sh` from here would therefore be swallowed. The choice is made in
`start.ps1` after `start.sh` returns 0, and `start.sh` stays Windows-unaware:

- **default** — `./run.sh` inside the distribution, in the foreground, on the
  mount, as the mirrored user, with **no arguments**:
  `wsl -d <distro> -u <user> --cd <path> -- bash ./run.sh`. `bash ./run.sh` for
  the same reason `start.sh` is invoked that way. It stays in the foreground
  because `run.sh` owns `kubefwd` and `air`, so Ctrl-C is how the dev server is
  stopped; its exit code is the script's exit code. `trumcp.exe --up` runs next
  to it and the registration is removed in a `finally` block (see above).
- **`-v`** — open VS Code on the mounted worktree instead, over the **WSL remote
  authority**: `code --remote wsl+<distro> <linux path>`. Never `ssh-remote+` —
  there is no ssh hop here. The launch comes from Windows rather than a `code .`
  typed inside the distribution, because `[interop] appendWindowsPath=false`
  keeps `code` off the PATH in there. The user then runs `./run.sh` in the
  integrated terminal, which is already the mirrored user's bash on the mount.
- **`-m`** — finish with neither; the Windows agents keep the MCP server
  registered until `.\start.ps1 -c`. `-v` never registers it (`Register-Mcp`
  returns at once, warning that it can be added with `.\start.ps1 -m`).

`code` must be on the **Windows** PATH for `-v`, with the WSL extension
(`ms-vscode-remote.remote-wsl`) installed. This is checked **before any
provisioning** — after the `-Stop`/`-Destroy` branches, which must never require
an editor — so a run that downloads a ~3GB package cannot end by discovering
the editor is missing. A `code --remote` that fails afterwards aborts naming the
extension.

`-NoStart` takes precedence over both: nothing has been provisioned to finish.

## Verification before handing over to start.sh

Before anything is provisioned, after the `wsl --version` gate and after the
`-Stop`/`-Destroy` branches:

- **`wsl --install --name` must be supported.** The dedicated instance name only
  exists if `wsl.exe` can be told a name at install time, and older builds
  cannot. `wsl --install --help` is captured and matched for `--name` on the
  **help text, never on the exit code** — on current builds both `wsl --help`
  and `wsl --install --help` print correct help and still exit non-zero. On
  absence the script fails with the actionable remedy, in the shape of the WSL
  gate above it: *this WSL is too old: `wsl --install --name` is not supported.
  Run "wsl --update" in an Administrator terminal, then re-run this script.* The
  check is **skipped when the distribution already exists** — a reused `trudev`
  never calls `--install`, and an old `wsl.exe` must not block a run that would
  not have needed the flag. It sits after `-Stop`/`-Destroy` for the same reason
  the `-v` preflight does: tearing a distribution down never installs one.
- **A distribution left behind by the old default is reported, never touched.**
  If `Ubuntu-24.04` is registered and `-Distro` is still the `trudev` default,
  the script warns that earlier versions of `start.ps1` used that name for the
  Trustant dev distro and prints `.\start.ps1 -k -Distro Ubuntu-24.04` as the
  way to remove it. There is no detection heuristic, no migration and no
  automatic deletion: the script must never unregister a distribution the user
  did not name.

After writing `/etc/wsl.conf` the distribution is restarted (`wsl --terminate`,
or `wsl --shutdown` when `.wslconfig` was just created) and then, in order:
systemd is waited for (`/run/systemd/system`, up to 60s), `sudo -n true` is
confirmed for the mirrored user, and the mount is confirmed to expose
`start.sh`. Each failure names the specific fix. This is deliberate: every one
of these is something `preflight_native` would otherwise reject much later, in
the middle of a run.

## Flags

- `-v` (`-VSCode`) — open VS Code on the mount instead of running `./run.sh`
  (see "The final step"). Given together with `-m`, `-v` wins (no MCP), with a warning.
- `-m` (`-Mcp`) — finish after `start.sh`, running neither `./run.sh` nor
  VS Code, with the MCP server registered until `-c`. The short forms match `start.sh`'s, except `-c` (here: clean the MCP installations; `start.sh`: `-M`, its `-c` being the VM size). The script has no
  `[CmdletBinding()]`, so there are no common parameters and `-v` cannot collide
  with `-Verbose`; `-m` binds by exact alias match.
- `-NoStart` — provision only; print the `wsl … -- ./start.sh` command instead
  of running it.
- `-s` (`-Stop`) — `wsl --terminate <distro>`. The counterpart of
  `./start.sh -s`: keeps the distribution, a later run restarts it with no
  reinstall.
- `-k` (`-Destroy`) — `wsl --unregister <distro>`, the counterpart of
  `./start.sh -k`. It removes the distribution and its Linux filesystem with it,
  so it requires typing the distribution name to confirm. The repository is on
  Windows and is untouched.
- `-User` — override the mirrored user name.
- `-Distro` — override the **instance** name (default `trudev`).
- `-BaseDistro` — override the **image** the instance is installed from
  (default `Ubuntu-24.04`).

Every flag carries `start.sh`'s short form as an alias — `-v`, `-m`, `-s`, `-k`
— so the same muscle memory works on both hosts. They bind by exact alias match,
which PowerShell resolves ahead of prefix matching, so `-m` is `-Mcp` and `-s`
is `-Stop`.

`-s` and `-k` act only on the WSL distribution and must never be extended to
touch the Windows host. Both are handled before the `-v` preflight and before
any provisioning: tearing a distribution down must not require an editor, a
mount, or even a repository.

## Constraints on the file itself

`start.ps1` must stay pure ASCII: Windows PowerShell 5.1 reads a BOM-less `.ps1`
as ANSI, so a non-ASCII character would be mangled. The bootstrap payload is
written to a temp file and executed with `bash <file>` rather than piped in,
because piping from PowerShell rewrites the line endings and bash refuses a
CRLF script. `$env:WSL_UTF8` is set before any `wsl --list` parse, otherwise the
output is UTF-16LE and every comparison fails.

## What it does not do

No ssh key, no `~/.ssh/config`, no VS Code **Remote-SSH**: the sources are on
the Windows filesystem, so `-v` attaches VS Code to the `wsl+<distro>` remote
instead of an `ssh-remote+` one, and nothing on this path ever ssh's anywhere.
Reachability from the Windows browser
is the WSL2 default — the distribution's `eth0` address is routable from the
host, and WSL forwards `localhost`, so the browser uses
`http://trustant.127.0.0.1.nip.io:8910/`. The apihost `start.sh` publishes is
`http://miniops.me` (issue #361).

**`-k` without the question (issue #300).** `start.ps1 -k` asks to type the
distribution name before unregistering it; `TRUSTANT_ASSUME_YES=1` skips that
question. Only `uninstall.ps1` sets it, after its own confirmation.
