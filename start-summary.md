# What `start.sh` does

The steps of `./start.sh`, in the order they run. The reasons behind each step
are in [spec/start.md](spec/start.md); this file is only the sequence.

One script, two hosts, chosen by `uname -s`:

- **macOS**: everything runs in a Lima VM named `trudev`, kept in `./data/lima`.
- **Linux** (Ubuntu 24.04+, Debian 12+, and WSL through `start.ps1`): there is no
  VM, the same steps run on this machine.

## Options

| Option | What it does |
|---|---|
| (none) | Prepares the environment and runs `./run.sh`. Control-C stops the dev server, removes the MCP server and stops the VM. |
| `-m` | Prepares the environment and registers the MCP server for good. No `run.sh`, the VM stays up. |
| `-v` | Prepares the environment and opens VS Code on the VM over Remote-SSH. No `run.sh`, no MCP server, the VM stays up. |
| `-s` | Stops the VM and keeps it (macOS). |
| `-k` | Stops and deletes the VM (macOS). |
| `-M` | Removes the MCP server from Claude Code and Claude Desktop and deletes `~/.local/bin/trumcp`. |
| `-c<mem>[:<cpu>]` | Saves the VM size in `size.vm`. A bare `-c` prints it. |
| `-h` | Help, the VM size and where the MCP server is registered. |

`-h`, `-M` and `-c` touch no VM and exit at once.

## macOS

### 1. Every start

1. Copy all output to `start.log` (truncated at each start).
2. Read the pinned versions: `main/truserverless.txt` (cluster package),
   `main/version.txt` (app), and ollama and gh from `image/Dockerfile`.
3. Check that `limactl` is installed and that the checkout path is short enough
   for Lima's sockets.
4. `-s` and `-k` do their work here and exit.
5. Create `main/.env` from `main/.env.dist` when it is missing.
6. Initialize the `mcp` and `acp` submodules when they are missing, and make
   sure every submodule is checked out with LF line endings.

Lima hostagents left behind by a VM are killed where a VM is stopped (`-s`,
`-k`, Control-C, the end of `run.sh`, a leftover running VM), not at every
start.

Then one of the two paths below, depending on whether the VM exists.

### 2a. The VM exists

Nothing is installed or reprovisioned on this path.

1. On a plain start, a VM found running is a leftover: stop it, and kill the
   hostagents it left behind.
   `-m` and `-v` reuse a running VM.
2. Apply `size.vm` when the VM has another size (a stopped VM only).
3. Start the VM when it is not running, showing the cloud-init lines of its
   console while it boots.
4. Read the VM IP and write the support files (`current.ip`, `apihost`,
   `id_ed25519`) to `~/Library/Application Support/Trustant/`.
5. Mirror the host user into the VM (same name and UID, passwordless sudo,
   authorized keys) and rewrite the `trudev` block in `~/.ssh/config`.
6. Wait for ssh: three attempts of 30 seconds, then a restart of
   `systemd-logind` and three more, then a diagnostic and a failure.
7. Wait until all the pods in namespace `openserverless` are running
   (jobs skipped), then for OpenWhisk on `http://miniops.me` (as step 7 of 2b).
8. Build `trumcp` and take the final step (section 3).

### 2b. The VM does not exist

The first start, or the first one after `-k`.

1. Download the cluster package (about 3 GB) into `dist/`, unless cached.
2. Create and boot an Ubuntu 24.04 VM with the size in `size.vm` (default
   8 GiB, 4 CPUs), a 60 GiB disk and this folder mounted at the same path.
   Lima is told not to forward guest port 8910: on the host it belongs to
   `trumcp --proxy`.
   The cloud-init lines of its console are shown while it boots.
3. Copy the package into the VM and install it: k3s and the Trustant services.
   The default route is not touched. A package firewall rule that drops
   `:80/:443/:6443` is deleted when there is one (the pinned package has none).
4. Steps 4 and 5 of path 2a (support files, mirrored user, ssh config).
5. Install ollama (about 1.5 GB, cached in `dist/`), kubefwd, gh and jq.
6. Remove the obsolete `OPS_BRANCH`/`OPS_REPO` block from the shell rc files.
7. Wait until all the pods in namespace `openserverless` are running
   (jobs skipped; up to 10 minutes, then only a warning), then for OpenWhisk on
   `http://miniops.me`, up to 10 minutes for the ingress and 10 more for the
   controller.
8. Run `setup.sh` in the VM: the toolchain (ops, go, air, uv, node, TruACP/Pi,
   the MCP servers), the in-VM `.env` and the kubeconfig.
9. Check that gh has the pinned version.
10. Print the "Trustant VM ready" summary.
11. Build `trumcp` and take the final step (section 3).

Nothing is added to the k3s API certificate and no reverse proxy is installed
in the VM: the names are `miniops.me` inside it, and the host goes through
`trumcp --proxy` (section 3).

### 3. Final step

**Build `trumcp`**, always: compiled in the VM for the host
(`util/trumcp-build.sh`) and installed to `~/.local/bin/trumcp`, whatever the
option and whether or not an agent is found. Only the agents whose config file
exists count for the registration (Claude Code, Claude Desktop). With `-m` the
MCP server is registered here and stays until `./start.sh -M`; with `-v` it is
never registered.

**`-v`**: wait for ssh, then `code --remote` on this folder.

**Plain start** (`run_in_vm`):

1. Stop a `run.sh`, `air` or `kubefwd` left in the VM by an earlier start.
2. Start `trumcp --proxy` in the background on the host. It listens on
   `127.0.0.1:8910` and forwards `<label>.<anything>` to the VM as
   `<label>.miniops.me`, so `http://<label>.127.0.0.1.nip.io:8910` reaches
   `trustant`, `truacp`, `vite` and every app.
3. Start `trumcp --up` in the background on the host. It waits for the server,
   checks `/mcp` and the current app, and registers the MCP server.
4. Start a background waiter that opens the browser on
   `http://trustant.127.0.0.1.nip.io:8910/` once `trumcp --up` has ended and
   the server answers. `TRUSTANT_NO_BROWSER=1` skips it.
5. Run `./run.sh` in the VM, in the foreground: it starts kubefwd and `air`.
6. When `run.sh` ends, Control-C included: stop what is left of it in the VM,
   stop the browser waiter, remove the MCP server from the agents, stop the
   proxy, stop the VM.

## Linux

The host is the environment, so the Lima steps are gone: no VM, no mirrored
user, no ssh key or ssh config, no VS Code hop. `-s` and `-k` are refused, `-v`
only prepares. Support files go to `~/.config/trustant/`.

1. Check passwordless sudo.
2. Create `main/.env` when missing.
3. Check the host: distribution, architecture, systemd.
4. When the installed cluster package is not the pinned version, ask to purge
   it. This removes all data; No stops the script.
5. Install gh with apt.
6. Initialize the submodules.
7. Install the cluster package when it is absent (downloaded into `dist/`).
8. Wait for the k3s API and the `openserverless` namespace.
9. Write `current.ip` and `apihost` (`http://miniops.me`).
10. Install ollama, kubefwd and jq; remove the obsolete ops block.
11. Wait for OpenWhisk.
12. Run `setup.sh`, then check the gh version.
13. Build `trumcp`. On a plain start run `trumcp --up`, the browser waiter and
    `./run.sh` in the foreground, and remove the MCP server when it ends. There
    is no proxy: the server listens on this host's own `:8910`.

Unlike macOS, this whole sequence runs on every start; each step skips itself
when its work is already done.
