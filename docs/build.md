# Build and artifacts

*Chinese version: [docs/zh-CN/build.md](zh-CN/build.md).*

Dev environment, build, the self-reported version, pushing a new artifact onto a running node.

## Reproducing (dev environment)

Go only. Node / npm / Python packages take no part in the build; the artifact is a single exe.

| Dependency | Local version | Purpose | What happens if it is missing |
| --- | --- | --- | --- |
| Go | 1.27.4 (installed at `C:\Users\you\sdk\go\bin`, **not written into the system PATH**) | Build + run unit tests | The only required item. A version below the `go 1.27.4` in go.mod refuses to compile outright |
| PowerShell | 5.1 (ships with the OS, `powershell.exe`) | `scripts/build.ps1`, `install-node.ps1` | pwsh 7 also runs them, but the scripts have only been tested against 5.1 syntax |
| Python | 3.15.2 (standard library only) | `scripts/smoke.py` end-to-end check, `scripts/fleet.py` multi-machine sweep, `scripts/verify_args.py` argument-guard acceptance, `scripts/verify_rejections.py` readability of rejection responses | Verification steps are skipped; the build itself is unaffected |
| Node.js | 24.18.0 (**not used by this project**) | — | No impact |

There are only three direct Go dependencies (`go.mod`: mcp-go v1.7.0, golang.org/x/image, golang.org/x/sys). The repo carries no `vendor/`; the module cache lives at `C:\Users\you\go\pkg\mod`. The first build on a new machine must be able to fetch packages: locally this goes through `GOPROXY=https://goproxy.cn,direct`, and `HTTP_PROXY/HTTPS_PROXY` are set only temporarily when a proxy is needed. On an offline machine, carry over the entire `%GOMODCACHE%` or a `vendor/` tree (produced by `go mod vendor`).

Environment pitfalls hit again and again, now written into the scripts:

- `go` is not on PATH, so every command has to be prefixed with `export PATH="/c/Users/you/sdk/go/bin:$PATH"` (bash), or you verify that `%USERPROFILE%\sdk\go\bin` is visible from PowerShell.
- PowerShell 5.1 reads a `.ps1` without a BOM as ANSI, so Chinese comments in a script turn into mojibake and break the syntax ⇒ every `scripts/*.ps1` is stored as **UTF-8 with BOM**.
- The value in `-ldflags "-X ...=value"` **cannot contain a space**, so the build stamp is composed as `time/GoVersion`, not `time GoVersion`.
- `.cmd` files (the `serve-local.cmd` kind) are written in ANSI; do not stuff Chinese into them.
- There is no `gh` CLI and the repo does not use GitHub Actions; releasing means running `build.ps1` to produce the artifact, then copying the exe by hand.

## Build

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

The script runs in the order gofmt → vet → tests → build → **have the artifact report its own version**. Any step failing exits non-zero, so you never get an exe that is "built but with no version stamped on it". `-Version` **must be given explicitly**: omitting it exits non-zero immediately and tells you which version currently sits at the top of `CHANGELOG.md`. No default is provided because the self-check compares "the version the script thinks it built" against "the version the artifact reports about itself" — if both sides fall back to the same default they always agree, and a 0.1.7 codebase would then quietly produce an exe claiming to be 0.1.0 while still reporting the check as passed. The format is enforced too (`0.7`, `v0.1.8`, and anything containing a space are all rejected); once a `-X` value contains a space it is split into two tokens inside `-ldflags`, so the build succeeds but the version stamp only carries half of it. The vet step **does not waive false positives by matching message text**: this project's 9 known `unsafe.Pointer` false positives are registered in the script by "file + occurrence count". If a file outside that list reports anything, or the occurrence count for a listed file changes (one more or one less, either way), the build exits non-zero immediately and requires a human to confirm each case before the list is updated — filtering by sentence would grant this class of problem unlimited budget, and a genuine new misuse would be waved through under the same "known false positive" label. Default output is `build\remote-win-node.exe`; `-SkipTests` is only for rushing out the artifact, `-OutDir dist` changes the directory, `-KeepDevStamp` deliberately leaves the `undocumented build` stamp so throwaway builds are easy to tell apart.

The `version` subcommand exists for post-deployment checks:

```bat
remote-win-node.exe version
remote-win-node.exe version --json
```

In text output the first line is the version number, followed by the build stamp (`2026-12-05T11:54:38+08:00/go1.27.4`, the build time and the toolchain — the slash is there because a `-X` value cannot contain a space), the Go version, and the absolute path of this exe. In the `health` payload the corresponding fields are `version` and `build`; `/healthz` has also carried `build` since 0.1.5 — two machines both reporting `0.1.4` does not mean they are running the same bytes. Check these two fields before refreshing a node; during a canary rollout there is no need to perform a handshake just to compare build stamps.

Manual build (the minimal path outside the script):

```bash
export PATH="$HOME/sdk/go/bin:$PATH"     # Go lives in the user directory, not on the system PATH
go build -trimpath -ldflags "-s -w -X remote-win-mcp/internal/node.Version=0.1.10 \
  -X remote-win-mcp/internal/node.BuildStamp=$(date -Iseconds)/$(go env GOVERSION)" \
  -o build/remote-win-node.exe .
```

(`-trimpath` is a flag of `go build`; put it inside `-ldflags` and the linker reports `flag provided but not defined`.)

The artifact is around 11MB (`-s -w` has stripped symbols), has no DLL dependencies, and runs directly once copied to any Windows x64 machine.

When the target machine is running an older version and there is no shared drive at hand, use `scripts/push-node.py` to push the new artifact straight onto it (via `/files/upload`, the same token / IP gate, does not touch the process):

```bash
python scripts/push-node.py --url http://192.0.2.21:8765 \
  --token-file build/token-node-a.txt \
  --local build/remote-win-node-0.1.10.exe \
  --remote C:/Users/you/Desktop/remote-win-node-0.1.10.exe
```

The token is read only from a file and only ends up in the `Authorization` header. The script compares the sha256 returned by the server against the one computed locally and exits non-zero on any mismatch. What is pushed is always **a new file name that carries the version number**; the previous generation is left on the machine as a rollback. Switching launchers (e.g. `serve-0NN.cmd`) is the same story: after the change a human walks to the machine and restarts it — the node never swaps its own bytes.

[← README](../README.md)
