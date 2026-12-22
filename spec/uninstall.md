# Uninstall

`uninstall.sh` (macOS, Linux) and `uninstall.ps1` (Windows), at the repo root,
remove Trustant from the machine (issue #300). The `install` closing box points
to them in step 8.

## Flow

1. The script `cd`s to its own folder and checks it is a Trustant checkout
   (`start.sh` / `start.ps1` and `main/` present; never `/` or `$HOME`). If
   not, it removes nothing and exits 1 — the last step deletes that folder.
2. It lists what will be removed and asks to type `yes` (bash reads from
   `/dev/tty`). Anything else aborts with `Aborted - nothing was removed`.
   `-y` skips the question. The list says explicitly that the folder holds
   `workspace/` and `workbench/`, so **all the user's apps are deleted**.
3. **VM**: `./start.sh -k` on macOS. On a native Linux host `-k` does not
   apply: instead the script purges the Trustant Serverless package
   (`sudo apt-get purge -y truserverless`; a failure is a warning) and deletes
   `~/.ops` and `~/.local/bin/ops`. The confirmation list names these instead
   of the VM. ollama stays installed. On Windows `.\start.ps1 -k` unregisters the
   WSL distro; it is run with `TRUSTANT_ASSUME_YES=1`, which skips `-k`'s own
   "type the distribution name" question.
4. **MCP server**: `./start.sh -M` unregisters `trumcp` from Claude Code and
   Claude Desktop; `.\start.ps1 -c` from those and Codex.
5. **`trumcp` binary**: `~/.local/bin/trumcp` is deleted (`-M`/`-c` already does it;
   this covers one that stopped early). On Windows `trumcp.exe` and its
   `.old*` copies; one still in use by an open agent is reported, not fatal.
6. **Folder**: the script moves to the parent and deletes the checkout. A
   failure prints how to finish by hand and exits 1.

A failing step 3 or 4 prints a warning and the script goes on: a half-installed
setup must still be removable. `uninstall.ps1` runs `start.ps1` in a child
`powershell.exe`, because `start.ps1` ends with `exit`.

## Not removed

- The support dir (`~/Library/Application Support/Trustant`,
  `~/.config/trustant`): `current.ip`, the ssh key, `token.mcp`.
- Tools `install` added to the machine (lima, git).
- On native Linux: ollama.
