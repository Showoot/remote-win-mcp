# Deployment and Multiple Machines

*Chinese version: [docs/zh-CN/deploy.md](zh-CN/deploy.md).*

Starting a node on the controlled machine, installing it as a persistent service, configuring the controller side, multi-machine orchestration.

## Machine B (controlled)

```bash
remote-win-node.exe token > token.txt            # Generate a token, store it in a file
remote-win-node.exe selftest --out shot.png      # Verify Win32 screenshot capability first, without going over the network
export REMOTE_WIN_MCP_TOKEN="$(cat token.txt)"   # On Windows this is: set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve \
  --listen 0.0.0.0:8765 \
  --node-name build-01 \
  --allow-ips 192.0.2.0/24 \
  --save-dir D:\mcp-shots \
  --enable screen,input,window,power,uia,exec,fs \
  --allowed-hosts 192.0.2.22:8765,localhost:8765
```

Pass the token via `REMOTE_WIN_MCP_TOKEN` instead of `--token`: command-line arguments stay in the process list and in task definitions, where any user on the machine can read them. (`--token` is still accepted, for quick temporary trials; for persistent use prefer `install-node.ps1`, which writes the token to a file and uses `icacls /inheritance:r` to lock it down to readable by this user only.)

`--enable` defaults to `screen,input,window,power,uia`: **`exec` (run commands) and `fs` (read/write files) are off by default** and must be listed explicitly — for whoever holds the token, this machine is a remote shell plus full-disk read/write; whether to enable them is the operator's decision. `uia` (read the control tree) is on by default: it is read-only, and cheaper than screenshots. `--confirm-tools` defaults to `close_window,run_command,delete_file`, meaning each of these three calls must carry `confirm=true`; to open everything up use `--confirm-tools ""`, to add more (for example `press_keys`) write them into the list.

`--enable` **replaces the whole list rather than appending to it**: explicitly writing `--enable exec,fs` also turns uia and input off. To keep the control tree while enabling commands and files, you have to write the full `screen,input,window,power,uia,exec,fs`.

Open the firewall (elevated CMD):

```bat
netsh advfirewall firewall add rule name="remote-win-mcp" dir=in action=allow protocol=TCP localport=8765 remoteip=192.0.2.11
```

Set `remoteip` to the controller machine's IP; do not write it as any source.

**It must run as the logged-in user, on an unlocked desktop.** Started under a service account or in session 0, the process comes up and the port answers, but screenshots are black and `SendInput` is a no-op across the board. `health` and `get_screen_info` return the `desktop.input_desktop` and `same_session` fields specifically to expose this problem — don't guess by eye.

Since P4, by default the node also shows an "AI in control" banner on the desktop and registers `ctrl+alt+f9` as a pause hotkey. If you don't want the people at the machine to see the banner, pass `--indicator=false` explicitly (the startup log warns once); if you don't want to claim this hotkey, use `--indicator-hotkey ""`. Turning off both the banner and the hotkey means the person at the controlled machine loses the only emergency-stop means, so this is not something to disable by default.

## Install as a persistent service (one-command deployment on machine B)

The manual set of steps (copy the exe, generate a token, open the firewall port, start the process by hand after each login) done in one script:

```powershell
# On the controlled machine, elevated PowerShell
powershell -ExecutionPolicy Bypass -File scripts\install-node.ps1 `
  -AllowIps 192.0.2.0/24 -NodeName build-01
```

It does these in order, and stops if any step fails:

1. Copies `build\remote-win-node.exe` to `C:\Tools\remote-win-node` (change with `-InstallDir`, point to a different artifact with `-Exe`), and grants write permission on the install directory to **the user who will run the node** — the node must write `audit.jsonl`, `run.log`, and the screenshot directory; directories created by an elevated shell default to admin-only write, and if this step is missed the node reports in its startup log that it cannot write the audit.
2. Token: if `-TokenFile` is given, use it; if `-Token` is given, use it; otherwise run `remote-win-node.exe token` to generate one, write it into `token.txt`, and use `icacls /inheritance:r` to reduce it to "readable only by this user + Administrators". **The token is never printed** — only the file path appears on screen.
3. Generates the `run-node.cmd` launcher: reads the environment variable `REMOTE_WIN_MCP_TOKEN` from `token.txt`, then starts `serve` with flags. **The token does not go through the command line** — the command line stays in the process list and in task definitions, readable by any user on the machine.
4. Firewall: `netsh advfirewall firewall add rule name=remote-win-node-<port> ... localport=<port> remoteip=<AllowIps>`; an existing rule with the same name is deleted first, so it can be run repeatedly. Without `-AllowIps` it refuses outright; to allow any source you must explicitly pass `-AllowAnyIP` (which warns). `-Listen` written as `127.0.0.1` while also passing `-AllowIps` is refused on the spot — the node itself refuses this combination (when listening only on loopback, the allowlist is meaningless), and saying so up front beats waiting for the selftest to time out.
5. Scheduled task: `Register-ScheduledTask`, with the trigger being **when that user logs on**, the principal built with `New-ScheduledTaskPrincipal -LogonType Interactive`, `-Hidden`, on failure 3 retries within 1 minute, and `MultipleInstances=IgnoreNew` (repeated triggers won't stack two nodes).
6. Selftest: `version` prints the version and build stamp → `selftest` produces an image (check `capture_path` on the last line; an all-black image = not in an unlocked interactive session, and there's no point checking the network after that) → starts the task and polls `/healthz` for 15 seconds, reporting `node_name / input_desktop / interactive / same_session / injectable`. Finally it prints the machine-A `mcp add-json` command with `<TOKEN>` left in place for you to copy from the file yourself.

There is no `-RunAsService`, deliberately. Under a service account or in session 0 the port answers and the handshake works fine; only the screenshots are all black and `SendInput` does nothing at all, silently — so this script only registers a task that "starts as that interactive user at logon", and it warns you when `-User` differs from the current console user (elevated shells are often a different account). Wanting the node usable when you aren't at the desktop is an RDP/auto-logon topic, not a matter of switching the task to run in the background.

To change parameters: edit the `serve ...` line in `run-node.cmd`, then `schtasks /end /tn remote-win-node` and then `/run`. For troubleshooting look at `C:\Tools\remote-win-node\run.log` (all of the node's slog goes to stderr, and the launcher captures it) and `audit.jsonl` in the same directory.

```powershell
powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1 -Ports 8765
powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1 -Purge    # Deletes the directory too
```

Uninstall **does not touch** the directory by default: `audit.jsonl` is the only evidence for later tracing what this machine was asked to do; only `-Purge` deletes it, and it reminds you that doing so is irreversible. `-DryRun` first shows what it plans to do.

When installing multiple nodes on the same machine (different ports), all four of `-InstallDir`, `-TaskName`, `-Listen`, `-Hotkey` must be different for each — the rule name and the task name are both derived from these, and a second install with the same `-TaskName` directly overwrites the previous task.

## Machine A (controller) configuration

One CLI command (put the token in local or user scope; don't commit it to git):

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

The equivalent hand-edited JSON, written under `mcpServers` in `.qoder/settings.local.json`:

```json
{
  "mcpServers": {
    "remote-win-b": {
      "type": "http",
      "url": "http://192.0.2.22:8765/mcp",
      "headers": { "Authorization": "Bearer <TOKEN>" }
    }
  }
}
```

Run `/mcp reload` in the session for it to take effect; `/mcp` shows the status. For multiple controlled machines, configure multiple entries, each pointing to its own IP — routing by name is natural on the Agent side, and the server side does not need to know "how many machines are controlling me".

The entry name is for humans; `--node-name` is for the Agent. Name both:

```bash
qoderclicn mcp add-json win-build-01 \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN-A>"}}' \
  --scope local
qoderclicn mcp add-json win-gpu-node \
  '{"type":"http","url":"http://192.0.2.23:8765/mcp","headers":{"Authorization":"Bearer <TOKEN-B>"}}' \
  --scope local
```

### The connector pack on Releases

The release carries a second asset, `remote-win-qoder-connector.zip`, for the **control** machine: a double-click installer for the connector entry, a read-only node probe, and a skill that teaches an Agent how to drive a node. Nothing in it runs on the controlled machine, and the skill carries no installation logic on purpose — wiring the connection is the host application's job, the skill's job is how to use it once it is there.

| file | what it does |
| --- | --- |
| `install.bat`, `install-qoder-connector.ps1` | adds one entry under `mcpServers` in `%USERPROFILE%\.qoder-cn\settings.json` and leaves every other setting alone. Double-clicking writes placeholders (`http://REPLACE-NODE-IP:8765/mcp`, `Bearer REPLACE_WITH_YOUR_NODE_TOKEN`) so a real token never has to pass through a chat window; pass `-Url` / `-TokenFile` / `-Name` to write real values, `-DryRun` to preview, `-Remove <name>` to take one entry back. The token is read from a file and reported by length only. A run that fails an argument check writes nothing — not even the config directory |
| `check-node.ps1` | probes from the control machine: `GET /healthz` for version and desktop state, then one `POST /mcp` `initialize` handshake which it closes again without calling a tool. The exit code names the layer that failed: `0` usable · `1` unreachable · `2` source IP not allowlisted · `3` token rejected · `4` answers but no unlocked interactive desktop · `5` bad arguments · `6` no token passed, so only port and source IP are proven · `7` `/healthz` passes while `/mcp` refuses this address |
| `selftest.ps1` | 56 assertions in a throwaway directory — placeholder install, flag passthrough, `-Remove`, backup-on-second-write only, unrelated keys preserved, no BOM, no duplicate entry on re-run, the token absent from captured output, each of the six argument guards, the skill's own shape, and a leak scan of everything that ships. Exits non-zero if any single one is red |
| `skill/use-remote-win-mcp/` | the Agent-side skill: `SKILL.md` plus five `references/` read one at a time per task (`observe` / `window-input` / `uia` / `exec-files` / `diagnose`) and the same probe under `scripts/`. Drop the folder into the user skill directory (`%USERPROFILE%\.qoder-cn\skills\`) |

Exit code `7` exists because of a real machine: a node started from a copied launch script answers `200` on `/healthz` with a usable desktop, and refuses every connector call, because `/healthz` deliberately skips the Host check while `/mcp` does not (see [flags](flags.md)). A probe that stops at `/healthz` therefore hands out a false pass — which is why this one completes a handshake it does not need for anything else.

The same three numbers are worth knowing before adding the entry by hand: `type` is one of `http`, `streamable-http`, `streamableHttp`, `sse`; the URL uses the node's **IP and port** rather than a host name, because `--allowed-hosts` compares the Host header; and the entry name becomes the tool namespace (`remote-win-b` gives `mcp__remote_win_b__screenshot`), so one name per machine.

## Multiple machines and orchestration

One token per machine, one `--allow-ips` list, one `audit.jsonl`; no shared secret and no center. There is exactly one naming rule: **`--node-name`, the machine-A entry name, and the `name` in the script inventory must use the same string**, because the Agent can only see the name the server reports back (`serverInfo.name` in `initialize`, `health.node_name`, and the `node` field in every audit line), while in the terminal you recognize the name from the inventory. `scripts/fleet.py status` flags separately the machines where the two sides disagree.

`--node-name` defaults to the computer name. Only name it explicitly when the computer name falls short (two nodes on one machine, or a hostname like `control-pc` whose purpose you can't tell); a blank name, embedded control characters, or more than 64 bytes all **cause it to refuse to start** rather than silently trim — the audit log holds one record per line, and a newline in the name would cut records apart.

When running multiple nodes on the controlled machine, the four items `--listen` port, `--save-dir`, `--audit-log`, `--indicator-hotkey` must be different for each node: the hotkey is globally exclusive, and when two nodes grab the same combination, the one that starts later reports `health.safety.hotkey_bound=false` and writes in `error` exactly which one holds it (it will not switch keys automatically).

For batch operations use `scripts/fleet.py` (pure standard library, reusing the MCP client from `smoke.py`):

```bash
copy scripts\nodes.example.json build\nodes.json      # Change to your own machines and token_env
export RWM_FLEET=build/nodes.json                     # Or pass --nodes with every command
python scripts/fleet.py status                        # One table: online/screen/injectable/desktop/paused/latest tool
python scripts/fleet.py call run_command --args '{"command":"git -C D:\\src pull"}' --confirm
python scripts/fleet.py shot --out-dir build/shots --max-width 900
python scripts/fleet.py copy --from build-01 --to gpu-node \
  --src D:\build\out.exe --dst D:\deploy\out.exe --overwrite
```

- `status` probes `/healthz` first and then goes through MCP, so "network unreachable" and "wrong protocol" are two different errors; `--json` is for the Agent to read.
- `call` is a concurrent fan-out; failure on one machine doesn't affect the others; the exit code is the number of failed machines (capped at 30); `--only a,b` picks a subset. The confirmation gate is managed by each node itself, so `--confirm` only adds `confirm=true` to the arguments — adding it does not mean the server will let the call through.
- `shot` saves one `<name>-<timestamp>.png` per machine.
- `copy` streams from the source machine's `/files/get` to the target machine's `/files/upload`, **without ever landing on the controller's disk**, using a chunked PUT, with each end computing its own sha256 and the two compared; before transferring it first asks the size via `stat_path`, refuses outright if `--max-bytes` would be exceeded, and exits outright if the target exists and `--overwrite` was not given (waiting for the server's 409 would mean the request body got only half sent, the connection gets severed, and the error says nothing useful).

The Agent side can coordinate across machines without this script too — line two of `instructions` states this machine's name, and it requires that "conclusions and file paths must not be carried across machines". The script solves a different problem: a human wants to know the current state of five machines, and wants to move an artifact from the build machine to the test machine.

[← README](../README.md)
