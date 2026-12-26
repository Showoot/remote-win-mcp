# remote-win-mcp

Let an AI Agent drive another Windows machine on your LAN the same way it drives this one.

The target machine runs a single-file exe that serves MCP over **Streamable HTTP**; the Agent on the control machine connects to it directly as a remote MCP client. MCP's `stdio` transport only works on one machine — cross the network and you need HTTP. That gap is what this project fills.

```
Control machine A                      Target machine B
┌─────────────────────┐  HTTP + Bearer ┌─────────────────┐
│ AI Agent            │───────────────▶│ remote-win-node │──▶ screen / input / windows
│ (remote MCP client) │    /mcp        │ .exe (one file) │──▶ UIA tree / commands / files
└─────────────────────┘                └─────────────────┘
                                       indicator bar + a kill-switch hotkey no Agent can press
```

[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md) · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md) · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)

> This file is the canonical version; the other languages are translations of it. The reference pages under `docs/` are in English.
> [CHANGELOG.md](CHANGELOG.md) is currently Chinese only.

- **Version**: 0.1.10 · [Releases carries the built exe](https://github.com/Showoot/remote-win-mcp/releases/tag/v0.1.10) (11 MB, no DLL dependencies, unsigned)
- **Target machine**: Windows x64, zero runtime dependencies
- **Control side**: any client that supports remote MCP (examples use `qoderclicn`)
- **License**: [MIT](LICENSE)

## What it does

34 MCP tools + 2 streaming HTTP endpoints, switched on and off by capability group.

| Group | Default | Covers |
|---|---|---|
| `screen` | on | Screenshots (per monitor / region / scale / PNG-JPEG), display and desktop-session state |
| `input` | on | Move, click, drag, scroll, typing Chinese/English/emoji, key combos, cursor position |
| `window` | on | List windows, bring to foreground, move and resize, minimise/restore, close, wait for a window |
| `power` | on | Blocks display sleep and system sleep |
| `uia` | on | Read the control tree, click / read / write / wait by element semantics — no focus stealing, no mouse movement |
| `exec` | **off** | Free-form command lines (cmd / powershell / direct) + background tasks; timeouts kill the whole process tree via a job object |
| `fs` | **off** | Read and write any absolute path, list, delete (recycle bin by default); large files go through the `/files/get` and `/files/upload` streaming endpoints |

There is also an operator-side layer the Agent cannot undo: the desktop indicator bar, a global hotkey kill switch, per-tool hard disable, and an audit log.

Per-tool arguments and responses live in [docs/tools.md](docs/tools.md); every flag with its default lives in [docs/flags.md](docs/flags.md).

## Tech stack

| Layer | Choice | Why |
|---|---|---|
| Language | Go 1.27, no cgo | Produces one exe with no DLL dependencies: copy it over and run |
| Transport | Streamable HTTP | `stdio` is same-machine only; going cross-machine needs HTTP |
| MCP | `github.com/mark3labs/mcp-go` v1.7.0 | The only protocol dependency |
| Screen / input / window / power | `golang.org/x/sys` + direct syscalls | Everything goes straight to Win32, no third-party wrapper |
| Control tree | Hand-written UI Automation COM vtable bindings | go-ole or a cgo shim would break "single exe, zero dependencies" |
| Images | `golang.org/x/image` | JPEG quality and scaling |
| Verification and build scripts | Python 3 (stdlib only), PowerShell 5.1 | Not involved at runtime |

## 60-second start

Target machine (B):

```bat
remote-win-node.exe token > token.txt
set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve --listen 0.0.0.0:8765 --allow-ips 192.0.2.11
```

The token goes in an environment variable instead of `--token`: command-line arguments stay visible in the process list, where any local user can read them. Point `--allow-ips` at the control machine's address — don't open it up to any origin.

Control machine (A):

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

Run `/mcp reload` in the session to pick it up, `/mcp` to check status.

**The one hard prerequisite**: the node must run inside an **unlocked, interactively logged-in session**, as that logged-in user. Under a service account or in session 0 the port answers and the handshake succeeds, but screenshots come back black and `SendInput` does nothing silently — `health` exposes exactly this in the `input_desktop` and `same_session` fields.

Firewall rules, installing a resident node that starts on login, other client config shapes, and how to name and orchestrate several machines: [docs/deploy.md](docs/deploy.md).

## Build

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

Go is all it needs. The script runs gofmt → vet → the full test suite → build → **asks the artifact to report its own version**, and exits non-zero if any step fails. `-Version` deliberately has no default, and vet's known false positives are registered as "file + count" rather than filtered by message text. Manual builds and pushing a new exe to a running node: [docs/build.md](docs/build.md).

To check an exe already installed on a machine:

```bat
remote-win-node.exe version --json
```

## Tight by default

| Flag | Default | What it blocks |
|---|---|---|
| `--enable` | `screen,input,window,power,uia` | `exec` and `fs` are off by default; the list replaces, it does not append |
| `--confirm-tools` | `close_window,run_command,delete_file` | Those three require `confirm=true` on every call |
| `--token` | required | Non-loopback listen address + empty token → refuses to start |
| `--allow-ips` / `--allowed-hosts` | unrestricted / not checked | Source IP allowlist and DNS-rebinding protection; tighten both to the control machine |
| `--rps` | 20 | Per-source-IP requests per second |
| `--indicator` + `--indicator-hotkey` | on / `ctrl+alt+f9` | Puts an "AI in control" bar on the desktop; the hotkey is a kill switch the Agent cannot press |
| `--yield-seconds` | 3 | Injection yields while a human is using the machine instead of competing with them |
| `--deny-tools` | empty | Hard-disables individual tools — stronger than `--enable` |

What doesn't fit that table (`--uia-*` caps, auditing, TLS, job log retention) is in [docs/flags.md](docs/flags.md).

## Verification

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node.txt   # seven-step connectivity
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # commands and files
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node             # input injection (own scratch window only)
python scripts/verify_rejections.py --url http://192.0.2.22:8765 --token-file build/token-node.txt
python scripts/fleet.py status                                                          # multi-machine sweep
python scripts/check_docs.py                                                            # consistency of the nine front pages
```

Tokens always go through `--token-file`: passing `--token` literally leaves the value in the process list and shell history. What each stage actually asserts, and why a cross-machine run needs `--scratch-on-node` on top, is in [docs/verify.md](docs/verify.md).

## Known limits

The three that matter most:

- Once you enable `exec` + `fs`, this machine **is** a remote shell plus full-disk read/write for whoever holds the token. There is no sandbox. The boundaries are the token, `--allow-ips`, the audit log and `--confirm-tools` — `run_command` is a free-form command line, and it will run the destructive ones too.
- While the machine is locked or on the UAC secure desktop, neither screenshots nor input work. There is no user-mode workaround; a human has to unlock it.
- UIA's semantic actions don't go through the foreground window, so they **bypass** the "input only lands on the current foreground" focus guard. Element `id`s refer to the snapshot that produced them — don't mix ids from two reads.

Everything else — DRM'd surfaces capture black, the three origins of `window_not_found`, why recycle-bin deletion fails on network shares, the indicator bar can be covered over — all 30-odd items are in [docs/limits.md](docs/limits.md).

## Repository layout

```
main.go                 node entry point, subcommands and flags
internal/node           HTTP and MCP serving, auth, capability gating, audit, argument guards
internal/winshot        screenshotting (two GDI paths)
internal/wininput       SendInput keyboard/mouse, clipboard, cursor
internal/winwin         window enumeration and manipulation
internal/winproc        command execution + job object process-tree kill
internal/winfs          file tools and path normalisation
internal/winui          UIA COM vtable bindings, control tree, action layer
internal/winsafe        desktop indicator, global hotkey, pause state
internal/imgout         image encoding and scaling
scripts/                build / install-node / uninstall-node / smoke / fleet / verify_* / push-node
docs/                   reference docs (build, deploy, tools, flags, verify, limits)
docs/zh-CN/             Chinese copies of those six
```

## Documentation

- [docs/build.md](docs/build.md) — dev environment, building, version self-report, pushing to a running node
- [docs/deploy.md](docs/deploy.md) — starting the node, installing it as a resident service-on-login, control-side config, multi-machine orchestration
- [docs/tools.md](docs/tools.md) — full tool table, when UIA is the right call, argument-name correction, yield and focus guards, indicator and kill switch
- [docs/flags.md](docs/flags.md) — full flag table
- [docs/verify.md](docs/verify.md) — the end-to-end matrix and what each assertion proves
- [docs/limits.md](docs/limits.md) — known limits
- The same six pages in Chinese: [docs/zh-CN/](docs/zh-CN/build.md)
- [CHANGELOG.md](CHANGELOG.md) — what changed in 0.1.0–0.1.10 and why (Chinese)

Milestones P0–P6 (link, input, commands and files, UIA, safety surface, multi-machine, deliverable) are all done. Three things that remain out of scope: code signing, an update channel, and per-user permission split.

## License

MIT — see [LICENSE](LICENSE). The three direct dependencies (`mark3labs/mcp-go`, `golang.org/x/image`, `golang.org/x/sys`) are MIT / BSD, compatible with MIT distribution. The repository ships source only; built exes are attached to [Releases](https://github.com/Showoot/remote-win-mcp/releases).
