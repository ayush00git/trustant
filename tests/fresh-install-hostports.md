# Fresh install: host ports after k3s's node-IP restart (issue #294)

Checks that `start.sh` prunes the stale CNI host-port rules the package's
preloaded cluster leaves behind on its first start, so the OpenWhisk wait passes
without help. See [spec/start.md](../spec/start.md) "Waiting for OpenWhisk".

1. Destroy the environment: `.\start.ps1 -k` on Windows, `./start.sh -k` on
   macOS. Confirm the distro or VM is gone (`wsl -l -q` / `limactl list`).
2. Start again (`.\start.ps1` / `./start.sh`). Watch the
   `--- Waiting for OpenWhisk on http://miniops.me ---` stage.
3. Confirm it prints one line per stale rule, for example
   `stale host-port rule for 80,443 -> 10.42.0.20:80 removed (sandbox 09fc71cd3759 is gone)`
   and `... for 8080 -> ...`, then `http://miniops.me is answering` within the
   first minute. No `curl: (7) Failed to connect to miniops.me port 80` lines
   repeat for more than a few probes.
4. Inside the guest (`./util/ssh.sh` on macOS, `wsl -d trudev` on Windows) run
   `sudo iptables -t nat -S CNI-HOSTPORT-DNAT`. Confirm exactly one `-A` rule
   for `--dports 80,443` and one for `--dports 8080`, and that each
   `CNI-DN-*` chain's `--to-destination` is the IP of a running `svclb-*` pod
   (`sudo k3s kubectl get pods -n kube-system -o wide | grep svclb`).
5. Confirm `curl -sS http://miniops.me/api/info | jq -r .description` prints
   `OpenWhisk`, and that the journal shows the expected k3s self-restart:
   `sudo journalctl -u k3s | grep "NodeIPs changed"`.
6. Run `start.sh` again on the now-running environment (no destroy). Confirm the
   wait prints no `stale host-port rule` line (nothing to prune) and passes.
