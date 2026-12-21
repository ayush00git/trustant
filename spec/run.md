# Repository-root `run.sh`

> **Paths.** `run.sh` stays at the repo root but the server lives in `main/`: it writes `main/_build.txt` from `main/version.txt`, copies the root `LICENSE`/`NOTICE` into `main/` (embedded, gitignored there), sources `main/.env`, and starts `air` from inside `main/` (`pushd main`), where `.air.toml` and `tmp/` live.

This specification defines the repository-root `run.sh`, which invokes the app
with Air inside the `trudev` VM (see [setup.md](setup.md)). On a native Ubuntu
or Debian 12+ Linux host there is no VM, so the same dev loop runs directly: step
0's distribution check passes and execution falls straight through to the steps below. That host
is initialized by the native path of `./start.sh` (see
[start.md](start.md)), which supplies the same kubeconfig, `kubefwd`, and
toolchain the VM path provides.

Before Air starts, a development invocation regenerates `_build.txt` from
`version.txt`, with exactly one exception: when `git describe
--exact-match --tags HEAD` names a tag and that tag already appears in
`_build.txt`, the existing metadata is kept. The checkout is then the very
commit that produced the release build, so its metadata is the truthful
metadata, and keeping it is what lets a local run be checked against the build
it came from. In every other state -- an untagged HEAD, a tag that does not
match the file, or a missing/empty `_build.txt` -- the metadata is regenerated,
so a reused worktree never runs Air against stale metadata left by an earlier
release or verification build. An empty tag must never be treated as a match:
`grep ""` succeeds against any non-empty file, which would keep stale metadata
on every untagged checkout. Branch/stream identity resolves in this
order: `TRUSTANT_BUILD_BRANCH` / `TRUSTANT_BUILD_STREAM` overrides, the
current Git branch when available, the suffix of a mounted worktree named
`trustable-app-<identity>`, then `development`. This makes the mounted
`trustable-app-trucode-integration` worktree report `trucode-integration` even
inside Lima, where the worktree's external Git administration path is not
mounted.

Before any managed runtime starts, the in-VM path must be rebuilt from the
setup-owned npm prefix (`NPM_CONFIG_PREFIX` when exported, otherwise the
persisted `npm config get prefix`). `~/.local/bin` remains first and the selected
`<npm-prefix>/bin` follows it, so `truacp`, `pi-acp`, and `pi` resolve even when
`run.sh` is launched from the same non-interactive shell that just completed
`setup.sh` and has not reloaded `~/.bashrc`. A missing npm runtime, invalid
prefix, missing `pi`, or missing `pi-acp` is an immediate prerequisite failure,
not a deferred browser-side `ACP connection closed`.

0. `run.sh` runs on **Ubuntu or Debian 12+ only** — the same distributions
`start.sh` provisions natively — and refuses to start anywhere else. The check
sources `/etc/os-release` in a subshell and passes when `ID` is `ubuntu`, when
`ID` is `debian` with a `VERSION_ID` major of 12 or more (or no `VERSION_ID`, i.e.
testing/sid), or when `ID_LIKE` names `ubuntu` or `debian` (derivatives, which
`start.sh` only warns about). So the trudev Lima VM, a WSL2 trudev distro and a
native Ubuntu or Debian host all pass. The toolchain paths, apt packages and
local-k3s assumptions in the steps below hold nowhere else, so failing here is
clearer than failing midway. The refusal names the detected system and says what
to use instead, exiting 1:
  a. Debian older than 12 — report "Debian <ver> is too old (need Debian 12+ or
     Ubuntu 24.04+)".
  b. another Linux distribution — report that this Linux is not supported and
     point at a Debian 12+ / Ubuntu 24.04+ host or the trudev VM.
  c. macOS — point at `./start.sh`, which boots the VM and runs setup.sh and the
     dev loop inside it; `./util/ssh.sh ./run.sh` restarts only the dev loop.
  d. Windows — point at `.\start.ps1`, which creates the WSL2 trudev distro and
     starts the dev loop inside it.

1. terminate all the process listening in ports 8910, 5173 and 4096 found with lsof -i

2. trap the ^c; when you press ^c terminate everything

2b. sanity-check the local k3s (kubeconfig at ~/.ops/tmp/kubeconfig, openserverless
namespace present). Do NOT call ./start.sh from here — it is the provisioning
entrypoint and calls run.sh itself, so invoking it would recurse.

2c. before starting the forwarder, terminate any pre-existing `kubefwd` with
`SIGINT` and wait for it to exit. A forwarder left behind by an earlier run
still holds the loopback addresses and `/etc/hosts` entries the new one needs,
so the new process exits immediately and its `sudo` supervisor is gone before it
can record a child PID. Step 1's port sweep cannot cover this, because the
forwarder deliberately avoids 8910/5173/4096. The first signal must be `SIGINT`:
`kubefwd` restores `/etc/hosts` on `SIGINT`. It does not always obey (a
recurring hang at shutdown), so `kill_kubefwd` waits 5 seconds and then sends
`SIGKILL` -- the only place that may. A killed forwarder leaves stale
`/etc/hosts` entries, so `run.sh` restores the file itself from
`~/.config/trustant/runtime/hosts.kubefwd`, the copy it takes right before
every spawn, while no forwarder runs.

The PID of the forwarder is saved at start in
`~/.config/trustant/runtime/kubefwd.pid` (outside the temporary directory) and
removed on a clean shutdown. The reaper kills that PID too (checking it still
is a `kubefwd`), and a file still there means the previous run never finished
its shutdown: `/etc/hosts` is then restored even when no process is left. If a
forwarder somehow survives, warn and continue -- the readiness check below is
what reports the real failure.

Then start exactly one `kubefwd` for namespace `openserverless`, using
`~/.ops/tmp/kubeconfig` and field selector
`metadata.name!=trustant-svc`. Excluding `trustant-svc` prevents the forwarder
from stealing Trustant's local ports 8910, 4096, and 5173. Wait for bounded
readiness by proving that at least one forwarded Service name resolves to a
loopback address. If the process exits or readiness times out, print its
diagnostic log and abort. The same cleanup trap that owns Air must terminate
the one `kubefwd` process and remove its temporary log. Because `kubefwd`
requires `sudo`, `run.sh` records the PID of the privileged child created
behind the `sudo` supervisor, stops that exact child with `kill_kubefwd`
(`SIGINT`, then `SIGKILL` and the `/etc/hosts` restore after 5 seconds), and only
then returns. `SIGHUP` takes the same cleanup path as `SIGINT`/`SIGTERM`.
Tracking or killing only `$!` (the `sudo` wrapper) is invalid because it can
leave cleanup racing with an immediate restart. Never start one forwarder per
service and never modify resolver configuration.

2d. ensure the local (CPU) ollama is serving on :11434 (OLLAMA_ENDPOINT);
start.sh installs it in the VM, so only start one if nothing is listening.

3. launch air in background (hot-reloads the Go binary on :8910). Air watches
the root Go and JavaScript sources, but excludes the `trustant-code` subrepo:
that subrepo is built by setup and can contain ignored Bun `.bun-build` marker
files with mode `000`, which must not enter Air's checksum scan.

4. print the browser URL as http://trustant.<ip>.nip.io:8910/ where <ip> is the
host-reachable address, resolved in this order: the `current.ip` written by
`start.sh` under `${XDG_CONFIG_HOME:-$HOME/.config}/trustant/` (on a native
Linux host this is the LAN address, so the printed URL also works from another
machine), then the lima0 address inside the VM, then 127.0.0.1;
no deployment URL is printed. When nothing listens on :8910 after 60 seconds
(a failed build: air stays up and rebuilds on the next change) it prints
"Trustant is NOT running" with that hint instead of "Trustant is running". Started by `start.sh`/`start.ps1` with
`TRUSTANT_FROM_START=1` it prints **none of this** (issue #331): `trumcp --up`
on the host waits for the server, checks and registers the MCP server and then
prints the one closing block, URL included (22-mcpserver.md), so the two never
interleave. Otherwise, right after the URL it prints "Interrupt with ^C"
and how to restart: "Use .\start.ps1 to restart" inside WSL (detected by
`WSL_DISTRO_NAME`, or `microsoft` in `/proc/version`), otherwise — the Lima VM
or a native Ubuntu host — "Use ./start.sh to restart";
Trustant handles Ollama Cloud sign-in from the web UI via `/api/ollama-connect`

5. wait until you press ^c and terminate everything
