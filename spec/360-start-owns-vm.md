# A plain start owns the VM: Control-C stops it, a leftover one is restarted

Today Control-C on `./start.sh` stops the dev server and leaves the VM running
(`./start.sh -s` stops it), and a start reuses a VM found running. The VM then
keeps memory and CPU after the work is over, and a start inherits whatever state
the previous one left in it.

## Plan

**`start.sh`, macOS (Lima) path, plain run only** (no option: the one that ends
with `./run.sh`)

- New `stop_vm`: `limactl stop`, `limactl stop -f` when that fails, then
  `kill_stale_vms`.
- New `stop_vm_end`, a no-op on native Linux, with `-m`/`-v`, and before the VM
  is up (`VM_UP`): ignores further `INT`/`TERM`, calls `stop_vm` and says how to
  restart. Never fatal.
  - Called by every `INT`/`TERM` trap of the script, so Control-C stops the VM
    at any point of a plain start once the VM is up (during the boot
    `start_vm_abort` already does it).
  - Called by `run_in_vm` when `run.sh` returns, whatever the reason: Control-C
    does not always reach the trap, so the end of `run.sh` is the end of the VM.
    Order: `stop_vm_run`, browser waiter, MCP deregistration, then the VM.
- Existing VM found **Running** on a plain start: it is a leftover, so it is
  stopped (`stop_vm`; a failure is fatal) and then started through the Stopped
  path, before the `size.vm` check, which therefore applies a new size too.
- `-m` and `-v` are unchanged: they leave the VM running on purpose and reuse a
  running one. `-s`, `-k` unchanged.
- Texts: usage, header comment, the `stop:` line of the closing banner,
  `Press Control-C to stop the dev server and the VM`.

**`start.ps1`** (the "VM" is the WSL distribution)

- The `finally` block of the default finish ends with `wsl --terminate <distro>`.
  Nothing to do at the start: every run already terminates the distribution
  after the bootstrap.

**`trumcp --up`** (`cmd/trumcp/up.go`)

- The NOTE of issue #352 (`you need also to stop the VM with ./start.sh -s`) is
  removed; where there is a VM (not Linux) `Interrupt with ^C` becomes
  `Interrupt with ^C (stops the VM too)`.

Native Linux has no VM and is not changed.

**Tests and docs**

- `main/start_script_test.go`, `main/start_mcp_test.go`: the traps and
  `run_in_vm` call `stop_vm_end`, the Running path stops first, `start.ps1`
  terminates in `finally`. `cmd/trumcp/trumcp_test.go`: the closing lines.
- `spec/start.md`, `AGENTS.md`.
