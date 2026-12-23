# start.sh stops a leftover run.sh, air and kubefwd in the VM

`./start.sh` runs `./run.sh` in the VM through `limactl shell`. Control-C on
the host can end that connection without the signal reaching `run.sh`, which
then stays alive in the VM with its `air` and `kubefwd`. The next `./start.sh`
starts a second `run.sh`: two `air` rebuild and run the same `main/tmp/main`
("Text file busy", exit 126) and kill each other's server — a launch then stops
with "network error".

## Plan

**`start.sh`, VM path only** (`run_in_vm`)

- New `stop_vm_run`, called before `./run.sh` is started in the VM and again
  when it returns (Control-C included). In the VM, for the mirrored user only:
  - `TERM` to every `bash ./run.sh` whose working directory is the mounted
    checkout, so its own cleanup stops `air` and `kubefwd` and restores
    `/etc/hosts`; wait up to 10 s, then `KILL`;
  - then stop what is still there: `air` (`TERM`), `kubefwd` (`sudo -n`, `INT`
    so it restores `/etc/hosts`).
  - Never fatal: a failure is ignored. `run.sh` still frees the ports and
    cleans an orphan `kubefwd` itself.
- Control-C: the same call in the `INT`/`TERM` trap of `run_in_vm`.

**`trumcp --up`** (`cmd/trumcp/up.go`), which prints the closing block of a start

- Between `Interrupt with ^C` and `Restart with ./start.sh`:
  `NOTE: you need also to stop the VM with ./start.sh -s to free resources.`
  Only where there is a VM (macOS; Windows, with `.\start.ps1`), not on Linux.

Native Linux (no VM) and `start.ps1` are not changed, apart from the NOTE that
`trumcp` prints on Windows.

**Tests and docs**

- `main/start_script_test.go`: `run_in_vm` calls `stop_vm_run` before and
  after `run.sh` and in the trap. `cmd/trumcp/trumcp_test.go`: the NOTE.
- `spec/start.md`.

## Verification

- `cd main && go test -run Start ./` and `cd cmd/trumcp && go test ./...`.
- In the VM: with a leftover `run.sh` running, `./start.sh` leaves exactly one
  `run.sh` and one `air`.

## Done

As planned, with one change: the three lines are not printed by `start.sh` but
by `trumcp --up`, which already printed `Interrupt with ^C` / `Restart with`.

- Checked in the VM, without stopping anything: the selection finds the two
  leftover `run.sh` of the checkout and not the `run.sh` of a container.
- Not run end to end: `./start.sh` was not restarted from here.
