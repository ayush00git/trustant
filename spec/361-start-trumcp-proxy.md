# start: fewer provisioning steps, the host proxy moves into trumcp

`./start.sh` is slow and hard to follow ([start-summary.md](../start-summary.md) lists what
it does). Five of its steps exist only so that the macOS host can reach the VM by
its IP: a changed default route, an extra SAN on the k3s API certificate, an
nginx reverse proxy in k3s (`:8080`), a second nginx in the VM (`:8911`,
`util/proxy.sh`) and a sweep for leftover Lima hostagents at every start. They
go away. The host reaches Trustant through `trumcp`, which becomes a reverse
proxy on `127.0.0.1:8910`.

Stacked on #360.

## Plan

### `trumcp --proxy` (`cmd/trumcp/proxy.go`, new)

- New flag `--proxy`: runs in the foreground until interrupted, listening on
  `127.0.0.1:<port>` (`--port`, 8910 in development).
- Every request for `<label>.<anything>` is forwarded to the VM
  (`current.ip:<port>`, the dialer trumcp already uses) with `Host` rewritten
  to `<label>.miniops.me[:<port>]`. So `http://<label>.127.0.0.1.nip.io:8910`
  reaches `<label>.miniops.me`: `trustant`, `truacp`, `vite` and, through the
  development proxy of `middleware.go`, any app name. A host without a dot
  (`localhost`, an IP) becomes `trustant.miniops.me`.
- `X-Forwarded-Host` carries the name the browser used, `X-Forwarded-Proto` and
  `X-Forwarded-For` are set. WebSocket upgrades pass through, responses are
  streamed (no buffering), bodies and durations are unlimited.
- A `Location` header that points at `<label>.miniops.me` is rewritten back to
  the name the browser used.
- The VM unreachable: `502` with the same text the MCP tools give.
- `--proxy` excludes every other flag but `--port`.
- `trumcp --up` prints `http://trustant.127.0.0.1.nip.io:<port>/` when
  something listens on `127.0.0.1:<port>` (the proxy, or WSL's localhost
  forwarding), else the `current.ip` form as today.

### `start.sh`

- **Leftover hostagents**: `kill_stale_vms` is no longer called at every
  start. It runs only where a VM is stopped: `stop_vm` (Control-C, the end of
  `run.sh`, a leftover running VM), `-s`, `-k` and an interrupted boot.
- **Default route**: `install_package` no longer writes
  `/etc/netplan/99-trustant.yaml` and no longer waits for the route to move.
  After the package is installed it deletes any `INPUT` rule that drops
  `:80/:443/:6443`, when there is one. The pinned package
  (`0.9.0+26l21w10`) installs none: checked in its `postinst` and file list.
- **API certificate**: `ensure_tls_san` is removed, on both hosts. Nothing is
  added to the k3s certificate. `util/get-k3s-kubeconfig.sh` (was
  `util/prep.sh`) still points the kubeconfig at `https://<VM IP>:6443`, and
  adds `tls-server-name: localhost`, a name the certificate covers.
- **Reverse proxy in k3s**: `apply_reverse_proxy` is removed, on both hosts.
  The `apihost` support file becomes `http://miniops.me`.
- **`util/proxy.sh`**: `ensure_openserverless_proxy` is removed, on both
  hosts. The script stays in the repo as a manual tool.
- **`trumcp --proxy`**: on macOS a plain start runs it in the background next
  to `trumcp --up` and `run.sh`, and stops it with them. The browser is opened
  on `http://trustant.127.0.0.1.nip.io:8910/`. The Lima config of a new VM
  tells Lima not to forward guest port 8910 itself; on an existing VM trumcp
  binds the port first, before `run.sh` starts the server.
- Native Linux and Windows run no proxy: the server already listens on the
  host's own `:8910` (WSL forwards `localhost`).
- **cloud-init progress**: while `limactl start` runs, the `cloud-init` lines
  of the guest's serial console log (`serial.log`, `serialv.log` in the
  instance dir) are printed, indented.
- Texts: header comment, the summary printed at the end of provisioning.

An existing VM keeps what the old steps installed (netplan file, SAN, the
`apihost-proxy` deployment, nginx on `:8911`); nothing removes them.
`./start.sh -k` and a start give a clean one.

### `util/build.sh`

- The URL printed after a deploy to a `miniops.me` cluster no longer names the
  `:8080` proxy: it is `http://trustant.miniops.me/`, valid on the k3s machine.

### Tests and docs

- `cmd/trumcp/trumcp_test.go`: the proxy (label rewrite, forwarded headers,
  `Location`, WebSocket upgrade, VM down), the flag rules, the `--up` URL.
- `main/start_mcp_test.go`, `main/start_script_test.go`, `main/setup_test.go`:
  the removed steps are absent, `kill_stale_vms` only on the stop paths,
  `trumcp --proxy` started and stopped by a plain start.
- `start-summary.md`, `spec/start.md`, `spec/22-mcpserver.md`, `spec/17-proxy.md`,
  `AGENTS.md`.

## Done

As planned, with these differences:

- The step list is `start-summary.md` at the root, not `start.md`: a test
  reserves that name for `spec/start.md`.
- `start.sh` always builds and installs `trumcp`: with every option (`-v`
  included) and whether or not an agent config exists. Only the registration
  depends on them. `start.ps1` still builds its own Windows binary
  (`TRUSTANT_SKIP_MCP=1`).
- The Lima config heredoc is unquoted, so a backtick in a YAML comment ran
  `trumcp --proxy` at VM creation. Fixed, with a test that the heredoc holds no
  command substitution.
- The three trap assertions that the work in progress of #360 had left failing
  (`start_mcp_test.go`, `start_script_test.go`) are updated here, as the same
  lines gained `proxy_down`.
- `TestStartProxyPreservesTruACPWebSocketUpgrades` (the nginx fragment of the
  `:8080` proxy) is removed; the upgrade is now tested in `TestProxy` of trumcp.

- Added on request: before probing `http://miniops.me`, `start.sh` waits until
  every pod in namespace `openserverless` is running and ready, jobs skipped (up to 10
  minutes, then a warning and the probes decide). A start on a fresh workspace
  had registered no MCP server because the new account's services were not
  ready yet. The wait (pods, then OpenWhisk) also runs when an existing VM is
  started, a path that used to go straight to `run.sh`.
- The proxy redirects a bare `localhost` or IP to
  `http://trustant.127.0.0.1.nip.io:8910` instead of serving it as `trustant`:
  the server's own redirect never saw those requests, since the proxy always
  sent it a `miniops.me` name.

Not verified on a VM: the Go and Node test suites pass and `limactl validate`
accepts the new Lima config, but no VM was created or started with this branch.
`util/prep.sh` is renamed `util/get-k3s-kubeconfig.sh`. It points the kubeconfig
at `https://<VM IP>:6443` with `tls-server-name: localhost`, a name the
certificate covers, instead of relying on Lima to forward port 6443.
