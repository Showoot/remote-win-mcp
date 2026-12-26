# 构建与产物

*Canonical version: [English](../build.md).*

开发环境、构建、版本自述、把新产物推到正在跑的节点。

## 复现（开发环境）

只需要 Go。Node / npm / Python 包都不参与构建，产物是单个 exe。

| 依赖 | 本机版本 | 用途 | 没有会怎样 |
| --- | --- | --- | --- |
| Go | 1.27.4（装在 `C:\Users\you\sdk\go\bin`，**未写进系统 PATH**） | 构建 + 跑单测 | 唯一必需项。版本低于 go.mod 里的 `go 1.27.4` 直接拒绝编译 |
| PowerShell | 5.1（系统自带，`powershell.exe`） | `scripts/build.ps1`、`install-node.ps1` | 换成 pwsh 7 也能跑，但脚本按 5.1 的写法测过 |
| Python | 3.15.2（仅标准库） | `scripts/smoke.py` 端到端验证、`scripts/fleet.py` 多机巡检、`scripts/verify_args.py` 参数守卫验收、`scripts/verify_rejections.py` 拒绝响应可读性 | 跳过验证步骤，构建不受影响 |
| Node.js | 24.18.0（**本项目不用**） | — | 无影响 |

Go 依赖只有三个直接的（`go.mod`：mcp-go v1.7.0、golang.org/x/image、golang.org/x/sys），仓库不带 `vendor/`，模块缓存落在 `C:\Users\you\go\pkg\mod`。换机器首次构建要能拉包：本机走 `GOPROXY=https://goproxy.cn,direct`，需要代理时再临时设 `HTTP_PROXY/HTTPS_PROXY`。离线机器上把整个 `%GOMODCACHE%` 或一份 `vendor/`（`go mod vendor`）带过去。

几个反复踩过、写进脚本里的环境坑：

- `go` 不在 PATH，每条命令前都要 `export PATH="/c/Users/you/sdk/go/bin:$PATH"`（bash）或确认 PowerShell 那边 `%USERPROFILE%\sdk\go\bin` 可见。
- PowerShell 5.1 按 ANSI 读没有 BOM 的 `.ps1`，脚本里的中文注释会乱码并把语法带坏 → `scripts/*.ps1` 一律存成**带 BOM 的 UTF-8**。
- `-ldflags "-X ...=值"` 的值**不能含空格**，所以构建戳用 `时间/Go版本` 拼，不是 `时间 Go版本`。
- `.cmd` 文件（`serve-local.cmd` 那类）用 ANSI 写，别塞中文。
- 没有 `gh` CLI，仓库不走 GitHub Actions；发布动作就是 `build.ps1` 出产物 + 手动拷 exe。

## 构建

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

脚本按 gofmt → vet → 测试 → 构建 → **让产物自己报版本**的顺序跑，任何一步失败就退出非 0，不会给你一个"构建成功了但版本没盖上"的 exe。`-Version` **必须显式给**：漏了直接退出非 0，并告诉你 `CHANGELOG.md` 顶部一节是哪一版。这不做默认值是因为自检那一步比较的是"脚本以为的版本"和"产物自报的版本"，两边都来自同一个默认值时永远一致——一个 0.1.7 的代码库会安静地打出声称 0.1.0 的 exe 还显示校验通过。格式也拦（`0.7` / `v0.1.8` / 带空格都拒绝），`-X` 的值一旦含空格就会在 `-ldflags` 里被拆成两个 token，构建成功但版本戳只剩一半。vet 那一步**不是按消息文字豁免误报**：本项目已知 9 处 `unsafe.Pointer` 误报按"文件 + 处数"登记在脚本里，名单外的文件报了、或哪个文件处数变了（多一处、少一处都算），构建直接退非 0，要求人先逐条确认再更新名单——按句子过滤等于给这一类问题开无限额度，新的真误用会被同一句"已知误报"放过去。默认输出 `build\remote-win-node.exe`；`-SkipTests` 只赶产物，`-OutDir dist` 换目录，`-KeepDevStamp` 故意留 `undocumented build` 戳以便区分临时构建。

`version` 子命令就是给部署后核对用的：

```bat
remote-win-node.exe version
remote-win-node.exe version --json
```

文本第一行是版本号，后面是构建戳（`2026-12-05T11:54:38+08:00/go1.27.4`，构建时刻与工具链，斜杠是因为 `-X` 的值不能带空格）、Go 版本与这个 exe 的绝对路径。`health` 里同名字段是 `version` 与 `build`，`/healthz` 从 0.1.5 起也带 `build`——两台都报 `0.1.4` 不代表跑的是同一批字节，刷节点之前先看这两个，灰度时不必为了核对构建戳去握一次手。

手工构建（脚本之外的最小路径）：

```bash
export PATH="$HOME/sdk/go/bin:$PATH"     # Go 装在用户目录，未写进系统 PATH
go build -trimpath -ldflags "-s -w -X remote-win-mcp/internal/node.Version=0.1.10 \
  -X remote-win-mcp/internal/node.BuildStamp=$(date -Iseconds)/$(go env GOVERSION)" \
  -o build/remote-win-node.exe .
```

（`-trimpath` 是 `go build` 的 flag，放进 `-ldflags` 里链接器会报 `flag provided but not defined`。）

产物约 11MB（`-s -w` 剥过符号），无 DLL 依赖，拷到任何 Windows x64 机器直接跑。

被控机正在跑旧版本、手边没有共享盘时，用 `scripts/push-node.py` 直接把新产物推到它上面（走 `/files/upload`，同一个 token/IP 门禁，不碰进程）：

```bash
python scripts/push-node.py --url http://192.0.2.21:8765 \
  --token-file build/token-node-a.txt \
  --local build/remote-win-node-0.1.10.exe \
  --remote C:/Users/you/Desktop/remote-win-node-0.1.10.exe
```

令牌只从文件读、只进 `Authorization` 头。脚本拿服务端回执的 sha256 与本机算的比，不一致就退出非 0。推的是**带版本号的新文件名**，旧的一代留在机器上作回滚；换启动器（`serve-0NN.cmd`）也是同一件事，改完由人到机器前重启，节点不会自己换字节。

[← README](../../README.md)
