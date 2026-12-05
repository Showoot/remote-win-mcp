# remote-win-mcp

让 AI Agent 通过 MCP 控制局域网里的另一台 Windows 机器（截图、键鼠、窗口、跑命令、读写文件、读控件树并按语义操作控件）。

被控机（B）跑一个单文件 Go 可执行文件，对外提供 **Streamable HTTP** MCP 端点；控制机（A）的 Agent 作为远程 MCP 客户端直连它。MCP 的 `stdio` 传输只能本机用，跨机必须走 HTTP/SSE，这就是本项目的核心。

当前进度：**P0（链路 + 截图）、P1（输入 + 窗口 + 防休眠）、P2（命令执行 + 文件读写 + 流式传输）、P3（UIA 控件树与语义操作）、P4（桌面指示条 + 热键 kill switch + 工具硬关闭）、P5（节点命名 + 多机巡检与编排脚本 `scripts/fleet.py`）完成**，并已收尾成可交付成品（`scripts/build.ps1` 出带版本戳的产物、`version` 子命令、`scripts/install-node.ps1` 一键装成登录后自启的节点、`CHANGELOG.md` 记 0.1.0 的默认口径，0.1.1（抓图双路径）、0.1.2（拒绝响应排空请求体）、0.1.3（句柄参数收数字）、0.1.4（截图拒收 hwnd）与 0.1.5（未知参数出警告 + 别名互通、`/healthz` 带构建戳）与 0.1.6（`/files` 与 Host 拒绝也排空请求体，跨机不再被 RST 误诊成网络故障；`smoke.py --scratch-on-node` 让注入用例真跑在被控机上）与 0.1.7（`activate_window` 区分死句柄与抢焦点失败、`--deny-tools` 的工具在 `tools/list` 里写明是被操作员关的）是两台真机各修出来的补丁）；0.1.8（非法路径字符归成 `bad_path` 而不是"文件被占用"、"句柄已销毁"在 UIA 侧与窗口侧用同一个 `window_not_found`、`build.ps1` 的 `-Version` 必填）已在两台真机各自的现网进程上验完全矩阵，两台 `/healthz` 自报同一构建戳；0.1.9 把三处"验证面自己造假绿"从根上修掉（验收脚本的靶子目录改从节点自己推、`build.ps1` 的 vet 豁免改成逐文件登记处数、进程树用例不再在机器慢时静默 Skip），Go 代码与 0.1.8 逐字相同，所以现网那两台不必为这一版重启。

能力面、默认开关与发布步骤的完整清单在 [CHANGELOG.md](CHANGELOG.md)。不想自己编的话，最新产物挂在 [Releases](https://github.com/Showoot/remote-win-mcp/releases) 上（exe 未做代码签名，`version --json` 能自证版本与构建戳，Release 正文里有 sha256）。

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
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.8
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
go build -trimpath -ldflags "-s -w -X remote-win-mcp/internal/node.Version=0.1.7 \
  -X remote-win-mcp/internal/node.BuildStamp=$(date -Iseconds)/$(go env GOVERSION)" \
  -o build/remote-win-node.exe .
```

（`-trimpath` 是 `go build` 的 flag，放进 `-ldflags` 里链接器会报 `flag provided but not defined`。）

产物约 11MB（`-s -w` 剥过符号），无 DLL 依赖，拷到任何 Windows x64 机器直接跑。

被控机正在跑旧版本、手边没有共享盘时，用 `scripts/push-node.py` 直接把新产物推到它上面（走 `/files/upload`，同一个 token/IP 门禁，不碰进程）：

```bash
python scripts/push-node.py --url http://192.0.2.21:8765 \
  --token-file build/token-node-a.txt \
  --local build/remote-win-node-0.1.8.exe \
  --remote C:/Users/you/Desktop/remote-win-node-0.1.9.exe
```

令牌只从文件读、只进 `Authorization` 头。脚本拿服务端回执的 sha256 与本机算的比，不一致就退出非 0。推的是**带版本号的新文件名**，旧的一代留在机器上作回滚；换启动器（`serve-0NN.cmd`）也是同一件事，改完由人到机器前重启，节点不会自己换字节。

## B 机（被控）

```bash
remote-win-node.exe token                       # 生成一个 token
remote-win-node.exe selftest --out shot.png     # 先验 Win32 截图能力，不走网络
remote-win-node.exe serve \
  --listen 0.0.0.0:8765 \
  --node-name build-01 \
  --token <TOKEN> \
  --allow-ips 192.0.2.0/24 \
  --save-dir D:\mcp-shots \
  --enable screen,input,window,power,uia,exec,fs \
  --allowed-hosts 192.0.2.22:8765,localhost:8765
```

`--enable` 默认是 `screen,input,window,power,uia`：**`exec`（跑命令）和 `fs`（读写文件）默认关**，必须显式列出来——这台机器对拿到 token 的人就是远程 shell 加全盘读写，开不开是操作员的决定。`uia`（读控件树）默认开：它是只读的，而且比截图便宜。`--confirm-tools` 默认 `close_window,run_command,delete_file`，即这三个每次调用都要带 `confirm=true`；想全放开就 `--confirm-tools ""`，想再加别的（比如 `press_keys`）就写进名单。

`--enable` 是**整份替换而不是追加**：显式写了 `--enable exec,fs` 就会把 uia、input 一起关掉。想在开命令与文件的同时保留控件树，得写全 `screen,input,window,power,uia,exec,fs`。

放行防火墙（管理员 CMD）：

```bat
netsh advfirewall firewall add rule name="remote-win-mcp" dir=in action=allow protocol=TCP localport=8765 remoteip=192.0.2.11
```

`remoteip` 填控制机 IP，别写成任意来源。

**必须以登录用户身份、在已解锁的桌面上运行。** 服务账号或会话 0 里跑起来，进程能起、端口能通，但截图是黑的、`SendInput` 全部无效。`health` 和 `get_screen_info` 会返回 `desktop.input_desktop`、`same_session` 两个字段专门暴露这个问题，不要靠肉眼猜。

P4 之后默认还会在桌面上摆一条"AI 控制中"，并注册 `ctrl+alt+f9` 作为暂停热键。不想让机器上的人看到条子要显式 `--indicator=false`（启动日志会警告一次），不想抢这个热键就 `--indicator-hotkey ""`；把条子和热键都关掉，等于被控机上的人失去唯一的急停手段，所以这不是个能默认关的东西。

## 装成常驻（B 机一键部署）

手工那套（拷 exe、生成 token、开防火墙端口、每次登录后手起进程）用一个脚本做完：

```powershell
# 被控机上，管理员 PowerShell
powershell -ExecutionPolicy Bypass -File scripts\install-node.ps1 `
  -AllowIps 192.0.2.0/24 -NodeName build-01
```

它按顺序干这些，任何一步失败就停下：

1. 把 `build\remote-win-node.exe` 拷到 `C:\Tools\remote-win-node`（`-InstallDir` 改，`-Exe` 指别的产物），并给**要跑节点的那个用户**授安装目录写权限——节点得写 `audit.jsonl`、`run.log` 和截图目录，提权 shell 建出来的目录默认只给管理员写，这一步漏了节点会在启动日志里报写不了审计。
2. token：`-TokenFile` 给定就用，`-Token` 给定就用，否则跑 `remote-win-node.exe token` 生成一个，写进 `token.txt` 并用 `icacls /inheritance:r` 收成"只有本用户 + Administrators 可读"。**全程不打印 token**，屏幕上只出现文件路径。
3. 生成 `run-node.cmd` 启动器：从 `token.txt` 读环境变量 `REMOTE_WIN_MCP_TOKEN`，再带 flag 起 `serve`。**token 不走命令行**——命令行会留在进程列表和任务定义里，本机任何用户都能读。
4. 防火墙：`netsh advfirewall firewall add rule name=remote-win-node-<端口> ... localport=<端口> remoteip=<AllowIps>`，先删同名规则再加，可重复跑。不给 `-AllowIps` 直接拒绝，要不限来源必须显式写 `-AllowAnyIP`（会警告）。`-Listen` 写成 `127.0.0.1` 而同时给了 `-AllowIps` 也当场拒绝——节点本来就会拒这个组合（只监听回环时白名单毫无意义），提前说比等自检超时强。
5. 计划任务：`Register-ScheduledTask`，触发器是**该用户登录时**，principal 用 `New-ScheduledTaskPrincipal -LogonType Interactive`，`-Hidden`，失败后 1 分钟内重试 3 次，`MultipleInstances=IgnoreNew`（重复触发不会叠两个节点）。
6. 自检：`version` 打印版本与构建戳 → `selftest` 出图（看最后一行的 `capture_path`，全黑 = 不在已解锁交互会话，后面不用查网络）→ 起任务、轮询 `/healthz` 15 秒，报 `node_name / input_desktop / interactive / same_session / injectable`。最后打印 A 端 `mcp add-json` 命令，token 位置留 `<TOKEN>` 让你自己从文件里拷。

没有 `-RunAsService` 这种东西，是故意的。服务账号或 session 0 里端口通、握手正常，只有截图全黑、`SendInput` 静默无效——所以这个脚本只会注册"登录时以那个交互用户身份启动"的任务，并且当 `-User` 与当前控制台用户不一致时警告你（提权 shell 常常是另一个账号）。想让节点在你不在桌面前也能用，那是 RDP/自动登录的话题，不是把任务改成后台运行。

改参数：编辑 `run-node.cmd` 里那行 `serve ...`，然后 `schtasks /end /tn remote-win-node` 再 `/run`。排障看 `C:\Tools\remote-win-node\run.log`（节点的 slog 全在 stderr，启动器接过去了）与同目录 `audit.jsonl`。

```powershell
powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1 -Ports 8765
powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1 -Purge    # 连目录一起删
```

卸载默认**不动**目录：`audit.jsonl` 是事后追查这台机器被调用过什么的唯一凭据，`-Purge` 才会删，并且会提醒你这一下不可逆。`-DryRun` 先看它打算干什么。

同一台机器装多个节点（不同端口）时，`-InstallDir`、`-TaskName`、`-Listen`、`-Hotkey` 四项都要各台不同——规则名和任务名都从这几个推出来，`-TaskName` 相同的第二次安装会直接覆盖掉前一个任务。

## A 机（控制端）配置

CLI 一条命令（token 建议放 local 或 user scope，别提交进 git）：

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

等价的手改 JSON，写在 `.qoder/settings.local.json` 的 `mcpServers` 下：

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

会话里执行 `/mcp reload` 生效，`/mcp` 看状态。多台被控机就配多个条目，指向各自 IP——Agent 侧天然按名字路由，服务端不需要感知"有几台在控制我"。

条目名给人看，`--node-name` 给 Agent 看。两个都起：

```bash
qoderclicn mcp add-json win-build-01 \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN-A>"}}' \
  --scope local
qoderclicn mcp add-json win-gpu-node \
  '{"type":"http","url":"http://192.0.2.23:8765/mcp","headers":{"Authorization":"Bearer <TOKEN-B>"}}' \
  --scope local
```

## 多台机器与编排

一台机器一个 token、一份 `--allow-ips`、一份 `audit.jsonl`，没有共享密钥也没有中心。命名规则只有一条：**`--node-name` 与 A 端条目名、脚本清单里的 `name` 用同一个字符串**，因为 Agent 只能看见服务端报回来的名字（`initialize` 的 `serverInfo.name`、`health.node_name`、每条审计行的 `node`），而你在终端里认的是清单里的名字。`scripts/fleet.py status` 会把两边不一致的机器单独标出来。

`--node-name` 默认取计算机名。计算机名不够用时（同一台机器跑两个节点、或者 hostname 是 `control-pc` 这种认不出用途的东西）才需要显式起名；空白名、含控制字符、超过 64 字节都是**拒绝启动**而不是静默修剪——审计日志一行一条记录，名字里的换行会把日志切断。

被控机上跑多台节点时，`--listen` 端口、`--save-dir`、`--audit-log`、`--indicator-hotkey` 四项必须各台不同：热键是全局独占的，两个节点抢同一个组合，后起的那个 `health.safety.hotkey_bound=false` 并在 `error` 里写清被占（不会自动换键）。

批量操作用 `scripts/fleet.py`（纯标准库，复用 `smoke.py` 里那套 MCP 客户端）：

```bash
copy scripts\nodes.example.json build\nodes.json      # 改成自己的机器与 token_env
export RWM_FLEET=build/nodes.json                     # 或者每条命令带 --nodes
python scripts/fleet.py status                        # 一张表：在线/屏幕/可注入/桌面/暂停/最近工具
python scripts/fleet.py call run_command --args '{"command":"git -C D:\\src pull"}' --confirm
python scripts/fleet.py shot --out-dir build/shots --max-width 900
python scripts/fleet.py copy --from build-01 --to gpu-node \
  --src D:\build\out.exe --dst D:\deploy\out.exe --overwrite
```

- `status` 先打 `/healthz` 再走 MCP，所以"网络不通"和"协议不对"是两个不同的报错；`--json` 给 Agent 读。
- `call` 是并发扇出，任何一台失败不影响其它台；退出码是失败的机器数（封顶 30），`--only a,b` 挑子集。确认门禁是每个节点自己管的，所以 `--confirm` 只给参数补 `confirm=true`，补了也不代表服务端会放行。
- `shot` 每台存一张 `<name>-<时间戳>.png`。
- `copy` 从源机 `/files/get` 流到目标机 `/files/upload`，**不落控制机磁盘**，用 chunked PUT，两端各算 sha256 并对比；传之前先 `stat_path` 问大小，`--max-bytes` 超了直接不传，目标已存在且没给 `--overwrite` 也直接退出（等服务端 409 的话请求体只发了一半，连接会被掐断，报错看不出所以然）。

Agent 侧不需要这个脚本也能多机协作——`instructions` 第二行就写着这台机器的名字，并要求"结论与文件路径不要跨机器套用"。脚本解决的是另一件事：人想知道五台机器现在的状态，以及把产物从编译机搬到测试机。

## 验证

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node-a.txt --out smoke.png
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node-a.txt --p1   # 只读，不碰窗口内容
python scripts/smoke.py --p1 --inject --consent --p1-out build/shots/p1.png             # 全量，跑在被控机上
python scripts/smoke.py --p1 --inject --consent --scratch                                # 推荐：只碰自建靶窗（开在跑脚本这台机器上）
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node              # 跨机：靶窗开在被控机上
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # P2：跑命令 + 文件 + 流式传输
python scripts/smoke.py --p3                                                            # P3：只读控件树，不点不动
python scripts/smoke.py --p3 --inject --consent --scratch-on-node                        # P3 全量：真点击/真写值，只碰自建靶窗
python scripts/smoke.py --p4                                                              # P4：只读检查指示条与硬关闭，不按任何键
python scripts/smoke.py --p4 --killswitch --consent                                       # P4 全量：真按一次暂停热键再按回来（只在节点那台机器上有效）

# 0.1.5 的参数守卫联机验收（只读，不注入键鼠）：别名要不要生效、glob 要不要拦、审计记的是原话还是改后的话
python scripts/verify_args.py                       # 默认打 127.0.0.1:8765 + build/token-local.txt
python scripts/verify_args.py --url http://192.0.2.21:8765 --token-file build/token-node-a.txt

# 0.1.6 的拒绝可读性验收：重名 409 / 表外 Host 403 / 错 token 401 / 限流 429 都要回 JSON 正文，不能把连接打掉
python scripts/verify_rejections.py --url http://192.0.2.21:8765 --token-file build/token-node-a.txt

# P5：多机。同机起两个端口不同、node-name 不同的节点就能验全部路径
python scripts/fleet.py --nodes build/nodes.json status
python scripts/fleet.py call get_screen_info --quiet
python scripts/fleet.py shot --out-dir build/shots --max-width 900
python scripts/fleet.py copy --from node-a --to node-b --src D:\a\blob.bin --dst D:\b\blob.bin

# P6：产物与部署。build 会跑完 gofmt/vet/测试并让 exe 自己报版本；install 要在被控机的管理员会话里
# -Version 从 0.1.8 起必填（不写就不构建，脚本里的默认值会和生产物的自述同源，自检等于没做）；
# 要发哪版就照 CHANGELOG 顶部那一节写。
powershell -ExecutionPolicy Bypass -File scripts/build.ps1 -Version 0.1.8
# 节点还跑着 build\remote-win-node.exe 时 Windows 会锁住这个文件，换名字出产物：
powershell -ExecutionPolicy Bypass -File scripts/build.ps1 -Version 0.1.8 -ExeName remote-win-node-0.1.8.exe
powershell -ExecutionPolicy Bypass -File scripts/install-node.ps1 -AllowIps 192.0.2.0/24 -NodeName build-01
powershell -ExecutionPolicy Bypass -File scripts/uninstall-node.ps1 -Ports 8765
```

令牌一律走 `--token-file`（0.1.9 起 `smoke.py` 也有这个参数，与 `verify_args.py`/`verify_rejections.py`/`push-node.py` 一致）：`--token` 传字面值会留在进程列表和 shell 历史里，所以两个同时给时脚本直接报错而不是挑一个。`RWM_TOKEN` 环境变量仍然认。

`--p5` 没有单独的开关，验的是清单与两条以上真实链路：`status` 要同时列出在线与离线机器（离线的报"healthz 失败"而不是崩掉），清单名字与服务端 `node_name` 不符时要出警告行，`--only` 写错名字要列出可用名字；`call` 要在一台失败时其余照常返回；`copy` 要覆盖 `--max-bytes` 拦截、目标已存在时拒绝、`--overwrite` 放行、两端 sha256 一致。实测两台同机节点 6.4MB 走 loopback，`copy` 的 sha256 与 `/files/upload` 回执相同。

`--scratch` 用 `scripts/p1target.ps1` 起一个 WinForms 窗口，标题实时回显 `len=<TextLength> sel=<SelectionLength>`，所以注入结果不靠看图猜：`type_text` 后 `len` 必须等于字符数，`ctrl+a` 后 `sel==len`，`Delete` 后 `len==0`。它完全避开记事本/浏览器，不会碰任何人的文档，跑完 `close_window(confirm=true)` 关掉自己起的进程。要测真实应用才去掉 `--scratch`（走下面的无标题护栏）。

跨机跑注入类用例**必须再加 `--scratch-on-node`**。不加的话靶窗开在执行脚本这台机器上，被控节点的窗口枚举里根本没有它，`--inject` / `--p3` 的用例会被静默跳过——绿色的结果什么也没验（0.1.6 之前就是这样）。加上后 `smoke.py` 把 `p1target.ps1` / `p3target.ps1` 传到节点的 `save_dir`，用 `run_command(background=true, confirm=true)` 在被控机上起进程，`job_status` 轮询窗口出现，收尾用 `close_window(confirm=true)` 按标题前缀关掉。脚本路径含空格会直接拒绝：被节点拉起的 cmd 里 `powershell -File "带引号路径"` 起不来（exit `0xFFFD0000`）。

同一个道理，`verify_args.py` 的靶子目录**取自节点自己**：默认拿 `health.config.audit_log` 所在目录（那个审计文件本身就在里面，一定列得出东西），没有审计才退回 `save_dir`，两者都没配就退 1 并让你 `--dir` 指一个**节点上**真实存在的目录。以前这里写死成本仓库的 `build/`，打远程节点时那个路径在对面不存在，列目录返回空，"别名与干净调用结果一致"那一项就成了空跑。现在 `[1]` 多了一条"靶子目录列得出文件"，目录错了会当场红，不会给你一个假绿。

焦点护栏那一步（`--p1` 的拒绝类断言）跨机时有两个合法词：`focus_mismatch` 是前台确实被别的窗口占着，`no_foreground` 是压根读不到前台窗口（刚 Ctrl+C 掉控制台就是这样）。两者都是同一道护栏在注入**之前**拦下的，`smoke.py` 的 `expect_refusal` 现在接受其中任一个（0.1.8 复验时定下）——写死一个词会让"拦住了"被报成"没拦住"。

构建与部署这条链没有 MCP 调用可验，靠的是产物自述。`build.ps1` 最后一步不信任脚本里的字符串，而是执行 `build\remote-win-node.exe version` 与 `version --json`，比对版本首行、`build` 戳、`executable` 路径，不一致就退 1。戳里不能带空格：PS 5.1 往原生命令传内嵌引号会走样，`-X` 的值一旦含空格就被拆成两个 token，构建"成功"但戳只剩一半——所以时刻与工具链之间用 `/`（`2026-12-05T11:54:38+08:00/go1.27.4`）。`-trimpath` 也必须待在 `go build` 上而不是 `-ldflags` 里，否则链接器报 `flag provided but not defined: -trimpath`。

`install-node.ps1` 逐段跑过：token 生成后 `icacls /inheritance:r` 生效，`token.txt` 只剩本用户与 `BUILTIN\Administrators` 两条 ACE；生成的 `run-node.cmd` 直接执行能把节点起起来——`for /f "usebackq delims="` 读 token 进环境变量、`--indicator-hotkey ""` 的空值形式真能传到 Go 的 flag（**不**传这个 flag 节点会自己默认 `ctrl+alt+f9`，所以"没有热键"必须显式写空）；计划任务的 `-LogonType Interactive` 挂在 `New-ScheduledTaskPrincipal` 上（`Register-ScheduledTask` 自己没这个参数，PS 5.1 直接报参数找不到），`-Hidden` 与 `MultipleInstances=IgnoreNew` 注册后读回为 `True` / `IgnoreNew`，`Start-ScheduledTask` 之后 `/healthz` 与 MCP `health` 报出正确的 `node_name`/`version`/`build`，节点的 slog 落在 `run.log`。`uninstall-node.ps1` 能把正在运行的任务停掉并删除，顺带杀掉进程。

只有一处没在本地跑通：`netsh advfirewall firewall add rule` 需要管理员，写文档这台机器的会话没提权，所以那一步的关键词（`name/dir/action/protocol/localport/remoteip/profile/enable`）是对着 `netsh advfirewall firewall add rule ?` 静态核对的。第一次在真机上装完，请留在会话里看它打印的规则名与 `remoteip`，并到**另一台机器**上 `curl http://<B>:8765/healthz` 确认过墙——只有 127.0.0.1 通不算通过。
`--inject` 有硬护栏：只允许操作**新建的无标题文档**窗口，标题不是"无标题/Untitled"就直接跳过；记事本这类单进程多标签的程序，收尾用 `Ctrl+W` 只关自己的标签，绝不 `close_window` 共享句柄。曾经按进程名匹配，结果命中别人早就打开、未保存的同一个窗口，把字打了进去——护栏就是为这个加的。

七步：`/healthz` 连通 → initialize 握手 → tools/list → health → get_screen_info → screenshot（落盘 PNG）→ 错误 token 必须 401。任一步失败都会打印定位方向（网络/防火墙 vs 协议 vs 工具）。

`--p1` 追加：游标、`keep_awake` 开关是否反映到 health、`--enable` 是否真生效、桌面可注入判定。拒绝类那一步（不带 `--inject` 也跑）现在断言四条：越界坐标、`expect_hwnd` 焦点护栏、`ctrl+alt+delete` 安全注意序列、`activate_window` 的死句柄。真人在动键鼠时 `human_active` 会排在它们前面响——脚本把这算作"拒得对"并明说这一轮没验到哪条护栏，不再当成失败（0.1.7）。`--inject` 才做抢焦点的事：拉起程序 → `activate_window` → `type_text` 中文 → 按窗口矩形截图（**要看图确认字真的在里面**）→ `ctrl+a`/`Delete` → 游标读回 → `show_window` → `close_window` 门禁。

`--p2` 需要服务端带 `--enable exec,fs`，没开就直接失败并打印该敲的启动命令。它验的是：确认门禁（不带 `confirm` 的 `run_command`/`delete_file` 必须被拒）、退出码与 stdout/stderr 双流分离、cp936 中文输出解码、`max_output_bytes` 截断留首尾、`timeout_seconds` 到点杀整棵进程树（实测 2s 返回）、`background=true` 起 job → `job_status` → `kill_job` 后进程确实没了、`cwd`/`env` 注入、坏参数（空命令/不存在的 cwd/超限 timeout）各自的 `reason`、`write_file`→`read_file` 的 sha256 往返、覆盖保护与 `backup`/`append`、非法路径字符（制表符、`?`）归成 `bad_path` 而不是把调用方的笔误说成 `rename_failed`（同时确认"中文 + 空格 + 百分号"这类合法名字没被新判定误伤）、`tail_lines` 倒读大日志、`list_dir` 通配与子串过滤、`file_url` 给出的地址可直接下载、`/files/upload` 落盘后 sha 一致、`Range` 断点续传返回 206、重复上传 409 / `overwrite=1` 放行、错令牌 401、`delete_file` 默认进回收站（`mode=recycle recoverable=true`）、`permanent` 删目录必须带 `recursive`，最后从服务端读回 `audit.jsonl` 尾部确认这些调用都留了痕。文件只在 `--p2-dir`（默认被控机 `--save-dir` 下的 `p2tmp`）里建删，收尾整目录删掉；路径太靠近盘根会拒绝开跑。脚本遇到 429 会退避重试——`--rps` 是刻意的护栏，别关掉它。

`--p3` 用 `scripts/p3target.ps1` 起一个自建 WinForms 靶窗，把状态直接写进控件（按钮点击后自己改名成 `计数: N`、`echo` 标签记录 `最近动作: invoke 第 N 次`、编辑框 `TextChanged` 回显 `输入框当前: …`、2.5s 后定时器追加 `延迟标记 READY-N`），所以"UIA 的动作到底进没进应用"不靠看图猜。只读阶段验：树能读到（含 `AutomationId`）、`interactive_only` 只滤掉展示标签而不丢按钮/编辑框、`health.uia` 回显生效上限与已缓存元素数、空命中带 `sample_in_window`、`element_info` 读到 `value='初始文本'`、最小化后 `include_offscreen` 的差值与 `offscreen` 行数对得上、四类拒绝各自的 `reason`（`bad_hwnd` / `element_not_found` / `bad_role` / 整桌面未开）。`--inject` 阶段再验：`click_element` 走 `via=uia_invoke` 且**不换前台**、重读拿到新名字、应用自己的回显标签同步变了、`wait_for_element` 真等到 2.5s 后才出现的元素、`set_element_value` 写中文 `UIA 写入 ✓ 中文100%` 后 `TextChanged` 触发、`toggle` on→off、`pattern_unsupported` 的 `hint` 里列出该控件会什么、关窗后旧 id `element_stale` 且销毁句柄 `window_not_found`。和 `--p1 --inject` 一样，它只碰自己拉起的窗口，需要 `--consent`。

## 工具

| 工具 | 作用 | 关键参数 |
|---|---|---|
| `health` | 在线状态、版本、会话可用性、生效配置 | 无 |
| `get_screen_info` | 显示器列表（序号/名称/分辨率/DPI/主屏）、虚拟桌面边界、桌面会话状态 | 无 |
| `screenshot` | 抓屏，返回图片 + 元数据 JSON | `monitor` 序号 / `region` [x,y,w,h] / `max_width`（默认 1600，0 不缩放）/ `format` png\|jpeg / `quality` / `save_name`。**截某个窗口要把它的 rect 填进 `region`**，带 `hwnd` 会被拒（`reason=bad_hwnd`）——未知参数静默忽略就等于回整屏 |

P1 加了 11 个，按能力组开关：

| 组 | 工具 | 作用 |
|---|---|---|
| `input` | `get_cursor_pos` | 游标位置 + 所在显示器 + 指针下的窗口 |
| | `move_mouse` `click` `drag` `scroll` | 物理像素绝对坐标；`click` 不给 x/y 就原地点击 |
| | `type_text` | 中文/emoji 走 `VK_PACKET`；`mode=clipboard` 备份剪贴板→粘贴→还原 |
| | `press_keys` | 组合键 `ctrl+alt+del` 式写法；`ctrl+alt+delete` 属于安全注意序列，明确报错 |
| `window` | `list_windows` | 真实可见窗口（已过滤工具窗与 DWM 遮蔽窗），句柄/标题/类名/进程/矩形/前台 |
| | `activate_window` `close_window` `move_window` `show_window` `wait_for_window` | 切前台、WM_CLOSE、移动缩放、最小化还原、等窗口出现 |
| `power` | `keep_awake` | `SetThreadExecutionState` 防自动息屏休眠；防不了人手动锁屏 |

P2 加了 10 个工具加 2 个 HTTP 端点，两组都默认关：

| 组 | 工具 | 作用 |
|---|---|---|
| `exec` | `run_command` | 自由命令行（`shell=cmd` 默认 / `powershell` / `direct`），返回 `exit_code`/`stdout`/`stderr`/`output_codepage`/`duration_ms`；`timeout_seconds` 到点用 job object 杀掉**整棵进程树**；`background=true` 立刻返回 `job_id`；默认在 `--confirm-tools` 名单里。要拉起的程序**有窗口、要你接着操作**，必须用 `background=true`——前台那次调用一返回就连进程树一起收掉，`start "" xxx` 也救不回来 |
| | `job_status` | 后台任务状态（`running`/`exited`/`killed`）、退出码、已运行时长、日志路径与字节数；不带 `job_id` 列全部 |
| | `job_logs` | 读任务输出，`stream=out\|err\|both`，默认只回尾部 64KB |
| | `kill_job` | 结束任务，子进程一起没；已退出返回 `reason=already_exited` 并给出退出码 |
| `fs` | `list_dir` | 名称/绝对路径/大小/mtime/隐藏·只读·重解析点标记；`pattern` 支持 glob 与纯子串，`sort_by=name\|mtime\|size\|dir` + `desc`，`matched`/`truncated` 说明过滤与截断 |
| | `stat_path` | 是否存在、类型、属性、大小，外加所在盘剩余空间 |
| | `read_file` | 自动识别 utf-8 / utf-8-bom / utf-16le/be / 系统 ANSI（中文机 cp936），回写 `encoding`；`mode=base64` 读二进制；`head_lines`/`tail_lines` 倒读大日志；超 `--max-read-bytes` 拒绝内联并给出下载 URL |
| | `write_file` | `content`（UTF-8）或 `content_b64`（任意字节）二选一；已存在且非空必须 `overwrite=true` 或 `backup=true`（留 `.bak-时间戳`）；`append`；同目录临时文件 + rename 原子落盘 |
| | `delete_file` | 默认 `SHFileOperationW` 送**回收站**（目录整体也行），`permanent=true` 才抹掉且删目录要 `recursive=true`；默认要 `confirm=true` |
| | `file_url` | 生成 `GET /files/get` / `PUT /files/upload` 地址与现成 curl 命令 |
| 端点 | `GET /files/get?path=` | 流式下载，支持 `Range` 断点续传，回 `X-File-Size` 与 ≤32MB 的 `X-File-Sha256` |
| | `PUT /files/upload?path=` | 流式上传，边收边写临时文件、校验后 rename 就位；已存在需 `?overwrite=1`，超 `--max-upload-bytes` 返回 413 |

两个端点走同一套 token + `--allow-ips` + `--allowed-hosts` 校验（这三关都在 `Auth.Middleware` 里，与 `/mcp` 同一处实现），能力组也吃 `--enable fs`（没开返回 403）。被拒时服务端会先把请求体读干再写状态码，所以重名上传的 409、非法路径的 400、超限的 413 都是**读得懂的 JSON**，而不是 `connection reset`——Go 的 server 只在 handler 返回后自己排空 256KB，大文件恰好会越过这条线（0.1.6）。大文件之所以走 HTTP 而不是 MCP：base64 塞进工具返回值会直接吃掉上下文预算。

P3 加了 7 个工具，`uia` 组默认开。它们读的是 UI Automation 的控件树，不是像素：

| 工具 | 作用 | 关键参数 |
|---|---|---|
| `get_ui_tree` | 读窗口控件树，返回扁平行：短 `id` / `role` / `name` / `automation_id` / `rect` / `enabled` / `offscreen` / `actions` | `hwnd`（必填，`list_windows` 的十进制句柄）/ `role` / `name_contains` / `automation_id` / `class_contains` / `interactive_only` / `include_offscreen` / `max_depth` / `max_nodes` |
| `find_elements` | 只回命中行、不带父级链，比整棵树省上下文；`matched=0` 时附上窗口里真实存在的元素名 | 同上 + `limit`（默认 60） |
| `element_info` | 按 id **重读**当前状态（name/value/rect/toggle/expand/enabled/actions），用来核对动作有没有真生效 | `id` |
| `click_element` | 优先走 Invoke/Toggle/ExpandCollapse/Select 控制模式——不切前台、不动鼠标；没有任何模式可用时才回退坐标 + 真鼠标 | `id` / `force`；返回 `via` 说明走的哪条路 |
| `set_element_value` | ValuePattern.SetValue 写文本：不需要先聚焦、不占剪贴板、不受输入法影响 | `id` / `text` / `force`；`after.value` 是重读回来的 |
| `element_action` | 明确语义的单步操作：`invoke` `toggle` `expand` `collapse` `select` `focus` `scroll_into_view` `set_value` | `id` / `action` / `text` / `force`；带 `before`/`after` 状态对比 |
| `wait_for_element` | 等控件出现（加载完成、弹窗），命中立刻返回那几行 | `hwnd` + 过滤条件 + `timeout_ms`（默认 10000）/ `interval_ms`（默认 400） |

用法顺序是 `list_windows` → `get_ui_tree`/`find_elements` 拿 `id` → 动作 → `element_info` 复查。`id` 是服务端缓存的短句柄（`e` + 8 位十六进制），受 `--uia-cache-ttl-min` 与容量上限约束，过期或窗口销毁后返回 `reason=element_stale`，重新读一次树就行，不要拿旧 id 硬试。

### 什么时候别用 UIA

- 先 `get_ui_tree` 或 `find_elements`，读到元素再动作；**读不到就走 P1 的截图 + 坐标**（`note` 会这么说）。部分自绘应用（老 Electron、游戏、部分 Qt）压根不暴露 provider，树是空的，这时候控件树比截图还贵。
- 树里某一行 `actions` 为空 = 这个元素不支持任何控制模式，`click_element` 会自动退回坐标点击；对它调 `element_action` 返回 `reason=pattern_unsupported`，`hint` 里写明它会什么（例如实测 WinForms 的 `DropDownList` 下拉框只有 `value`，没有 `expand`）。
- `interactive_only=true` 滤掉纯展示标签，适合只想找能点的东西；但要读回显文本（Label/Text 行）就不能带它。
- 一次读取实测 24ms / 13 行左右（自建 WinForms 靶窗），比一张截图小两个数量级——这是 P3 存在的理由。

写操作统一返回 `ok/status/action/result/after/yielded_ms/warnings`。`after` 是执行后**读回来**的真实游标与前台窗口——判断有没有真生效看它，不是看 `ok`。

### 参数名写错了会告诉你（0.1.5）

每次调用都拿注册 schema 核对一遍参数名，**不改变调用成败**——能用的照用，核心逻辑照跑，但回包的 `warnings` 里会多一条（并进去，不新造 `_warnings` 字段）：

- 本工具没这个名字：`参数 "recursive" 本工具不认识，这次调用没有用到它；是不是想写 "limit"`（差太远就改成列出可用参数）。
- 是别的工具的同类参数：先按正确的名字**生效**，再告诉你下次直接那么写。`list_dir` 认 `name_contains`→`pattern`，三个 UIA 工具认 `pattern`→`name_contains`。
- 值搬过去会变味的**不搬**：`pattern` 吃 glob 也吃子串，`name_contains` 只认子串。`*.log` 进 UIA 等于在控件名里找星号，必然 0 命中，而 0 命中会被 Agent 读成"这个东西不存在"——比报错有害。这种情况参数原样留着，警告里讲清差别。

审计日志记的是你**原始**的参数（改写之前的快照），工具描述里两边的名字也互相指了路。没上 `additionalProperties: false`，因为我们刻意不硬拒，声明成 false 就是句谎话。

### 让位与防打错窗口

- 注入前查 `GetLastInputInfo`：连续空闲满 `--yield-seconds`（默认 3s）才动手；不够就等，最多等 `--yield-max-wait`（默认 15s），仍不空闲返回 `reason=human_active`，**不是**直接拒绝执行。自己注入的键鼠不算"有人在用"。
- `force=true` 是温和抢占：不等，唤醒屏幕直接注入，返回 `status=forced_ok` 并在 `warnings` 里说明可能打断真人。锁屏时 `force` 也无效。
- 键鼠只落在**当前前台窗口**，不跟着你之前提到的 hwnd 走。`type_text`/`press_keys` 支持 `expect_hwnd`/`expect_title`，对不上直接 `reason=focus_mismatch`。带上了才安全——实测过打错进别人未保存文档的代价。
- 桌面不可注入时返回 `reason`：`locked_or_secure_desktop`（锁屏/UAC 安全桌面）、`wrong_session`（服务会话）、`console_disconnected`（RDP 已断开）、`unknown_desktop`，每种都带给人看的处置提示。Agent 该找人解锁，而不是反复重试。

`--p4` 需要服务端带 `--indicator`。只读阶段验：`health.safety` 的字段齐不齐（`enabled`/`running`/`visible`/`hotkey`/`hotkey_bound`/`corner`/`blocks_reads`/`tool_calls` 等）、热键是不是真注册上了、调一次只读工具后 `tool_calls` 与 `last_action` 跟没跟上、按 `corner` 裁出来的那一小块截图落盘供目视核对（**要看图确认近黑底 + 金字、没挡住任务栏**）、`--deny-tools` 里的工具返回 `reason=tool_denied` 且**仍然出现在 tools/list 里、描述开头点名 `--deny-tools`**（后半句是 0.1.7 加的核对：只列出工具不写为什么不能碰，Agent 会去邻近工具绕）。`--killswitch --consent` 才用 `SendInput` 真按一次热键：按下后 `paused=true`，写操作返回 `reason=paused_by_operator`，再按一次恢复并核对 `pause_presses`/`blocked_calls`；恢复与否都用 `activate_window(hwnd=1)` 这种必然参数失败的写工具证明"门已经开"，不会真的移动鼠标。热键没注册成功时脚本坚决不按键——那组键会原样落进当前前台窗口。

**打远程节点时 `--killswitch` 会跳过按键并说明原因**（0.1.6）：`press_hotkey` 按的是执行脚本这台机器的键盘，这是设计如此——热键必须留在 Agent 的调用面之外，否则暂停就成了 Agent 能自己解开的东西。所以跨机验 kill switch 只能人到那台机器前面按；脚本会比对 `health.hostname` 与本机 `COMPUTERNAME`，不一致就打印该去哪台按、按完该看到什么，而不是在控制机上按一次然后报绿。node-a 上人工验过：按一次 `pause_presses 0→1`、`blocked_calls 0→6`（默认 `blocks_reads=true`，暂停期间连 `health` 都返回 `paused_by_operator`，所以轮询要用 `raw_call` 认错误而不是读状态字段），再按一次恢复，恢复后只读与写工具都放行且 `uptime` 连续（证明是热键解的，不是重启）。

坐标系：**物理像素、虚拟桌面绝对坐标**。副屏排在主屏左侧时 x 是负数（本机实测 `-1080,-294` 起）。截图前应先调 `get_screen_info` 确定边界，别假设原点是 0,0。

返回的 JSON 里带 `warnings` 时说明画面可能是黑的（锁屏/服务会话/DPI 未感知），Agent 应提示用户解锁而不是反复重试。

### 桌面指示条与 kill switch（P4）

被控机上跑着一个**真窗口**，人在机器前一眼就能看出这台电脑现在是不是被 AI 用着：

- 常态：近黑底、左侧金色竖条、第一行 `● AI 控制中 · <客户端名>`，第二行 `上次调用 · 只读/写入 · 时间`。分层窗口、`WS_EX_TOPMOST|NOACTIVATE|TRANSPARENT`——不抢焦点、不吞点击，鼠标能直接穿过去。
- 暂停：竖条与文字变红，写 `已被暂停 · 智能体已无法操作这台机器` 与恢复热键（配了 `--pause-timeout-min` 还会倒数剩余秒数，被拦下几次也写在上面）。
- 位置由 `--indicator-corner` 定（`tl`/`tr`/`bl`/`br`，默认右下），走的是主屏**工作区**，所以永远不压任务栏。

热键是**完全在 MCP 面之外**的 Win32 全局热键：Agent 传任何参数都解不开暂停，只能由人在机器前再按一次。这是刻意的——暂停的意义就是"此刻智能体说了不算"。按下后写操作返回 `reason=paused_by_operator`，`hint` 里写清楚要谁做什么；默认连只读也一起拦（`--pause-allows-reads` 才放开）。

`--deny-tools` 比 `--enable` 更硬：`--enable` 关掉的是整组，工具还在、还能被 Agent 请求；`--deny-tools` 里的工具在门禁最前面就被拒掉，返回 `reason=tool_denied`，审计里记 `event=refuse`。名字写错直接**拒绝启动**并列出可用工具名，不会静默忽略。工具本身**仍然留在 `tools/list` 里**，只是描述开头多一句"【本机已用 --deny-tools 关闭…】"（0.1.7）：看不见工具的 Agent 不会去请操作员开，而是自己找个邻近工具绕（最典型的是拿 `run_command` 顶掉被关的 UIA 动作），看得见边界才有"停下来问一句"的机会。

`health.safety` 是这套东西的观测面：`enabled`/`running`/`visible`/`paused`/`hotkey`/`hotkey_display`/`hotkey_bound`/`corner`/`idle_hide_seconds`/`pause_timeout_minutes`/`blocks_reads`/`pause_presses`/`blocked_calls`/`tool_calls`/`write_calls`/`last_action`/`last_action_at`/`paused_since`/`resume_in_seconds`/`error`。

## 开关（都是真生效的，不会静默改数据）

| 开关 | 默认 | 关掉后的行为 |
|---|---|---|
| `--node-name` / `REMOTE_WIN_MCP_NODE_NAME` | 计算机名 | 这台机器对 Agent 的名字，进 `serverInfo.name`、`health.node_name`、每条审计行的 `node`、启动日志。纯标识，不改变任何权限判定。空白 / 含控制字符 / 超 64 字节 → **拒绝启动** |
| `--token` / `REMOTE_WIN_MCP_TOKEN` | 必填 | 非回环地址 + 空 token → **拒绝启动**，需显式 `--allow-no-token` |
| `--allow-ips` | 不限 | 命中失败返回 403，且早于 token 校验 |
| `--allowed-hosts` | 不校验 | 启用 DNS rebinding 防护，Host 不在表内在 `Auth.Middleware` 里返回可读的 403（0.1.6 之前交给 MCP 传输层判，回 403 前不读请求体，客户端只看到 reset）。`/mcp` 与 `/files/*` 用同一套匹配规则：不带端口的条目匹配该主机任意端口，带端口的条目只匹配那个 authority（`192.0.2.22:8765` 与 `192.0.2.22:8766` 是两个结果）。同机两节点的隔离靠 `--listen` 与 token，不是这个表。`/healthz` 是刻意留的旁路，只查来源 IP 与 token，不吃 `--allowed-hosts` 也不吃 `--rps` |
| `--rps` | 20 | 每来源 IP 每秒上限，超出 429 |
| `--tls-cert/--tls-key` | 明文 HTTP | 只给一个 → 拒绝启动 |
| `--save-dir` | 空 | 未配置时带 `save_name` 的调用明确报错，不静默丢弃 |
| `--default-max-width` | 1600 | 截图默认宽度上限，防 base64 撑爆上下文 |
| `--audit-log` | 与 exe 同目录 `audit.jsonl` | 记录时间、工具名、来源 IP、客户端、参数（token/password 等键名脱敏）、耗时、字节数、`status`/`reason` |
| `--enable` / `REMOTE_WIN_MCP_ENABLE` | `screen,input,window,power,uia` | 逗号分隔的能力组，**整份替换不是追加**。未启用的工具**仍然出现在 tools/list**，调用时返回 `reason=capability_disabled` 并告知怎么开——Agent 看得见才知道要申请 |
| `--confirm-tools` | `close_window,run_command,delete_file` | 名单里的工具必须带 `confirm=true`，否则 `reason=confirmation_required`。与 `--enable` 独立：组开着但每个调用仍要确认 |
| `--yield-seconds` | 3 | 注入前需要的连续空闲时长，`0` = 关闭让位（真关了就会在真人操作中插进去，慎用） |
| `--yield-max-wait` | 15 | 让位等待上限，必须 ≥ `--yield-seconds`，否则永远等不到 → **拒绝启动** |
| `--exec-timeout` | 120 | `run_command` 默认超时，到点杀进程树；`0` = 不限 |
| `--exec-max-timeout` | 900 | Agent 能要求的最大 `timeout_seconds`，超过返回 `reason=timeout_too_large`；小于 `--exec-timeout` → **拒绝启动** |
| `--exec-max-output` | 131072 | stdout/stderr 各自回传上限，超出保留首尾并插截断标记（`truncated_at`）；`0` = 全量 |
| `--max-read-bytes` | 1048576 | `read_file` 单次内联上限，更大的文件走 `/files/get` 或 `tail_lines` |
| `--max-upload-bytes` | 0（不限） | `/files/upload` 单文件上限，超限 413 `reason=too_large` |
| `--job-log-dir` | `%TEMP%\remote-win-jobs` | 后台任务日志目录 |
| `--job-ttl-min` | 120 | 已结束任务的日志保留时长，到点连文件一起清 |
| `--allow-query-token` | 关 | 允许 `?token=` 传令牌，方便浏览器直接下载；代价是令牌会进审计日志与代理 URL，默认拒绝并提示改用请求头 |
| `--uia-max-nodes` | 400 | 单窗口一次遍历最多打开多少元素；请求里的 `max_nodes` 只能往小调，调大会被夹到这个值 |
| `--uia-desktop-max-nodes` | 800 | `hwnd=desktop` 整桌面遍历单独一档上限（元素比单窗口多一个量级） |
| `--uia-max-depth` | 14 | 遍历深度上限，`max_depth` 同上只能往小调 |
| `--uia-walk-budget-ms` | 5000 | 单次遍历的时间预算。到点不算失败：返回已读到的部分并标 `truncated=budget`，附下一步建议 |
| `--uia-cache-ttl-min` | 10 | 元素 `id` 在服务端缓存多少分钟，与容量上限（4000 个）一起做 LRU 淘汰；过期后 `reason=element_stale` |
| `--uia-desktop-root` | 关 | 允许 `hwnd=desktop` 遍历整个桌面控件树。默认拒绝并返回 `reason=bad_hwnd`——一次读上千元素白吃上下文，要开就得操作员显式重启 |
| `--indicator` / `REMOTE_WIN_MCP_INDICATOR` | 开 | 关掉就不起窗口、不注册热键，`health.safety.running=false`，Agent 的调用照常执行。启动时明确打一条警告，不会假装还在显示 |
| `--indicator-hotkey` | `ctrl+alt+f9` | 暂停/恢复的全局热键，写法同 `press_keys`。**注册失败（被别的程序占了）不静默降级**：指示条照常显示，但 `health.safety.error` 写明热键不可用，`hotkey_bound=false`。留空 = 只要条子不要热键，此时暂停只能靠重启节点解除，`hint` 会这么说 |
| `--indicator-corner` | `br` | `tl`/`tr`/`bl`/`br`，写错**拒绝启动**并列出这四个值 |
| `--indicator-idle-sec` | 45 | 连续多少秒没有工具调用就把条子藏起来；`0` = 常驻。暂停中的红条不会被隐藏，否则人就看不见怎么恢复了。`health` 不计入，免得 Agent 轮询把条子点成长亮 |
| `--pause-timeout-min` | 0 | 暂停多少分钟后自动恢复；`0` = 只能由人在机器前再按一次。默认 0 是有意的：自动恢复等于智能体自己把门打开 |
| `--pause-allows-reads` | 关 | 打开后暂停期间仍允许只读工具（截图、读控件树）。默认关——"停下来"通常意味着"别再看了"，Agent 会拿到 `reason=paused_by_operator` 并知道只读也被拦 |
| `--deny-tools` | 空 | 逗号分隔的工具名，硬关闭。检查顺序在能力组与确认之前，所以组开着、`confirm=true` 给了也没用；名字不认识 → **拒绝启动**并打印可用工具列表 |

## 已知边界

- GDI `BitBlt` 抓不到硬件 DRM 内容（受保护播放器、部分独占全屏游戏）。要覆盖这类画面得换 DXGI Desktop Duplication。
- 截图有两条 GDI 路径（0.1.1 起）：首选 `CreateDIBSection`——像素本来就在内存里，不需要驱动回读；不行再退回 `CreateCompatibleBitmap` + `GetDIBits`（回读前会把位图从 DC 里选出去，GDI 拒绝读还选在上面的位图）。有些机器/镜像显示驱动就是拒绝 `GetDIBits`，0.1.0 在那种机器上报 `GetDIBits: gdi call failed` 而桌面判定全绿。`selftest` 末尾的 `capture_path=dib_section|compat_bitmap` 告诉你这台走的哪条；**两条都失败**才轮到 DXGI 那个话题。
- 锁屏 / UAC 安全桌面下既截不到图也注不进键鼠，用户态没有绕法，只能让人去解锁（或带驱动的 KVM）。
- `SetForegroundWindow` 受前台锁限制：后台进程可能合法地抢不到焦点。`activate_window` 因此回传读回来的真实前台，并在没抢到时给警告，不会假装成功。句柄根本不是一个窗口是另一回事（0.1.7）：先过 `IsWindow`，不存在的句柄直接 `reason=window_not_found` 并指路 `list_windows`，不再和"抢焦点被拒"混成同一个 `activated=false`——后者 Agent 会重试，前者重试一万次也没用。UIA 侧（`get_ui_tree`/`find_elements`/`element_*` 拿 `hwnd` 找根）从 0.1.8 起用同一个词，不再叫 `window_gone`：**"这个句柄没了"全项目只有一句话**。注意 `window_not_found` 本身覆盖三种来路，都指向同一动作（重新取句柄，而不是改参数）——死句柄（`activate_window`/`close_window`/UIA 根）、句柄不在当前可见窗口列表里（`close_window` 的 `ByHWND`）、`wait_for_window` 到点没等到（`error` 里写明是超时）。
- 某些自绘控件（部分 Electron/游戏窗）不吃 `VK_PACKET`，`mode=clipboard` 才收得到；这条路会临时改剪贴板，已做备份还原，但若目标只有富文本等格式，还原后那些格式会丢（`clipboard_note` 会写明）。
- `region` 走虚拟桌面坐标，跨显示器矩形会被 GDI 裁掉超出部分。
- MCP 客户端请求超时建议 ≥30s：让位等待最长 15s，客户端先掐断的话 Agent 就看不到真实结论了。
- 加上了 `exec`/`fs` 之后这台机器对持有 token 的一方就是**远程 shell + 全盘读写**，没有沙箱可言。边界靠 token、`--allow-ips`、审计和 `--confirm-tools`，不靠工具本身拒绝危险命令——`run_command` 是自由命令行，`rm -rf` 级别的破坏它照做。别把 token 发到聊天里、别提交进 git、别把端口暴露到公网。
- `run_command` 的输出按 `GetOEMCP`/`GetACP` 解码（中文系统即 cp936），结果里带 `output_codepage`。纯 ASCII 场景无所谓，但脚本里塞 Unicode 提示时要以这个字段为准，别假设 UTF-8。
- 超时/取消走 job object 杀**整棵进程树**，所以 `run_command` 起的产品即使自己 spawn 了子进程也不会留孤儿；代价是父进程必须先被挂进 job——如果目标程序自己要求 `BREAKAWAY_FROM_JOB`，它就逃到树外，这时候只能靠 PID 手工处理。
- 后台任务的日志是服务端固定路径的普通文件（`--job-log-dir`），`--job-ttl-min` 到点连文件一起删。要留存结论就在 TTL 内 `job_logs` 读走，或者写进 `--save-dir`。
- 上传落盘用「临时文件 + `os.Rename`」，所以 rename 是原子的但要求同盘；跨盘的目标路径会失败。目标被占用返回 423 `reason=rename_failed`，明确告诉你去关占用者——**这个词现在只表示"文件真的被占用"**：名字里带 Windows 不允许的字符（制表/换行等控制字符，或 `" * < > | ?`）在 `winfs.Normalize` 就被判 400 `reason=bad_path`，报错点名是哪一位、哪个字符（`U+001B` / `制表符 (U+0009)`），不会让你去查一个不存在的占用者。冒号不拦（`C:` 与 NTFS 备用流都合法）。
- 下载端点靠 `http.ServeContent` 支持 `Range`，断点续传可用；但**只有 ≤32MB 的文件会算 sha256**（`X-File-Sha256` 对大文件缺失），大文件要校验就让调用方自己分块或事后 `stat_path` 比 mtime。
- 回收站删除（`delete_file` 默认）在**网络盘、可移动盘、部分第三方 shell 扩展**下会失败并返回 `reason=recycle_failed`——那不是"没删掉"，是"这里送不进回收站"。要真删得带 `permanent=true`（目录再加 `recursive=true`），代价是不可恢复，所以这条故意不做默认。
- `--max-upload-bytes` 默认 `0` = 不限，配 `fs` 组又开放上传等于给服务端塞任意大小的文件；带宽和磁盘都敏感的话显式设上限，否则超限会 413 拒掉而不是截断。
- 令牌只走 `Authorization` 头。`/files/get` 用浏览器直接点开需要 `?token=`，得显式 `--allow-query-token`——它会同时让令牌出现在审计日志和中间代理的 URL 里，所以默认关闭并返回明确报错，不会偷偷接受。
- **UIA 的语义动作不吃前台，因此绕开了"键鼠只落当前前台窗口"那条护栏**：`click_element`/`set_element_value`/`element_action` 用 `via=uia_*` 时能在后台窗口上真改内容。这是 P3 的优点（不抢焦点、不打断真人），但意味着 `expect_hwnd`/`focus_mismatch` 那套防打错窗口的机制对它们无效——定位靠的是 `id` 来自哪个 snapshot，所以别把两次读取的 id 混着用。走坐标回退（`via=clickable_point` / `rect_center`，并附 `mouse=sendinput_left`）时才重新受那套焦点护栏保护。
- UIA 是**异步**的：`Invoke`/`SetValue` 返回成功只代表请求交给了应用，不代表界面已变化（实测靶窗的延迟元素要 2.5s 才出现）。必须用 `element_info` 读回来核对，`changed` 字段就是这个用途，不要拿 `ok=true` 当结论。
- 部分应用不提供或故意拒绝 UIA：自绘 UI（游戏、部分 Qt/Electron 的老版本）、以更高完整性级别运行的窗口，树会读成空或只剩窗口本身。这时 `get_ui_tree` 的 `note` 会直接让你改用 `screenshot` + 坐标——**这不是绑定坏了，别去调 `--uia-*` 上限**。
- 控制模式按 provider 而定，不要假设"是下拉框就能展开"：实测 WinForms 的 `DropDownList` 样式 ComboBox 只实现 ValuePattern，`element_action(action=expand)` 返回 `reason=pattern_unsupported`，`hint` 里如实写出它会什么（`支持的动作: value`）。
- WinForms 里 `AccessibleName` 一旦被设置就成为 UIA `Name` 并**盖住 `Text` 的变化**（实测：改完 Text 后读回的还是旧 AccessibleName）。所以"名字没变"不能当作"动作没生效"的证据，要看 `value`/`toggle` 或应用自己的回显控件。
- 最小化窗口**不会**把子元素全标成 `offscreen`（实测 14 个元素里只有 1 个翻转）。判断窗口是否最小化用 `list_windows` 的 `is_minimized`，别拿 `offscreen` 推断。
- 元素 `id` 有 TTL（`--uia-cache-ttl-min`）和容量上限（4000 个，LRU），窗口销毁或重绘后旧 id 立即 `reason=element_stale`。这是设计：缓存不能变成第二个"我保证界面还长这样"的谎。
- 审计日志的脱敏只认键名 `token`/`secret`/`password`/`apikey`/`api_key`。`set_element_value` 写进密码框的文本是以 `text` 参数落进 `audit.jsonl` 的——**往密码控件里写口令等于把口令写进服务端日志**，敏感输入别走这条路，让人自己输。UIA 本身对密码框会标 `IsPassword` 并拒绝回读内容，但拦不住你写。
- 指示条是 `WS_EX_TOPMOST` 的分层窗口，但 topmost 不是保证：别人（游戏全屏、另一个 topmost 工具、更高 Z 序的窗口）能盖住它。要绝对可靠的通知得走系统级托盘/通知，那已经不是"顺手能看见"了。
- 全局热键是独占的：`ctrl+alt+f9` 这类组合可能被输入法、截图工具、显卡驱动先抢走。抢不到时**不会**换个键凑合（那会让操作员的肌肉记忆失效），而是照旧显示条子、在 `health.safety.error` 里说明暂停开关不可用，由你决定换键还是接受。
- 暂停后 Agent 无法自救是设计，不是缺陷：`force=true`、任何参数、重启 MCP 连接都解不开，只有人在被控机前按热键（或等 `--pause-timeout-min`）。唯一例外是把节点进程整个停掉重启——那本来就是要人的权限。
- `--deny-tools` 与 `--enable` 是两套独立开关，别指望前者能替代后者：`--enable` 管的是整组能力（还认 `capability_disabled`），`--deny-tools` 管单个工具名。想彻底断掉某台机器的 shell，两个都要动。
- 指示条只在**有交互桌面会话**时起得来（服务会话、RDP 已断开、锁屏都不行）。这时 `health.safety.running=false` 并带原因，工具照常执行——条子内不起不等于控制内不起，别把它当成安全护栏已经生效。
- 指示条的整面背景必须每帧重画：分层窗口不会自动清屏，漏掉的行会把上一次的像素留在屏幕上（实测就是窗口标题那条浅色的带子盖在金字上面）。`TestOverlayPaintCoversEveryRow` 用 `PrintWindow` 抓真实表面逐行检查，改绘制时别绕开它。
- **没有跨节点原子性**。`fleet.py call` 是并发扇出，不是事务：三台机器里两台成功、一台失败是正常结果，脚本按台汇报并以退出码给出失败台数，但不会回滚已成功的那两台。要在多台之间保持同一状态，得自己按"先全部只读检查 → 再逐台执行 → 再逐台读回核对"的顺序写，并且准备好中途失败时怎么收拾。
- 各台机器的时钟不一定对齐（没配 NTP 的被控机差几分钟很常见）。审计日志按各台自己的本地时间记录，`fleet.py` 也不做时间归并——按时间线复盘多台机器时先确认时区与钟差。
- token、`--allow-ips`、`--confirm-tools`、`--deny-tools` 全是**每台独立**的：一台放开 `exec` 不代表另一台放开了，一台被暂停也不影响其它台。别把"我在 A 机上确认过"当成 B 机也成立。
- `--node-name` 只是标签，不做身份校验。两台机器起同名不会报错，但 Agent 就会拿错机器；真正防混的是 `hostname` 与端口，`fleet.py status` 会把清单名和服务端自报名不一致的机器标出来。
- `fleet.py copy` 的数据流经过控制机（A→本机→B 两条 HTTP），不落本地磁盘但会占控制机带宽；跨地域批量搬运应该让源机直接 `run_command` 拉，或者用共享盘，别指望这条路径的吞吐。
- `go vet ./...` 会报 9 处 `possible misuse of unsafe.Pointer`（`internal/winshot/session_windows.go`、`internal/winshot/winshot_windows.go` 的 `GetDIBits` 回读缓冲区、`internal/wininput/clipboard_windows.go` 两处、`internal/winui/com_windows.go` 五处）：那是把 `GlobalLock` / 桌面句柄查询 / COM 对象与 vtable 槽 / 抓图像素缓冲的 `uintptr` 转回指针，内存属于 Windows 全局堆或 COM 对象、与 GC 无关，是误报。别按 vet 的提示"修"，源码处已有注释说明。`build.ps1` 核对这 9 处**不是按消息文字一刀切过滤**（那样以后真冒出一处没核对过的转换也会被同一句话放过去），而是逐文件登记处数：名单外的文件报了、或哪个文件的处数变了（多一处或少一处），构建直接退非 0，要求人先逐条确认再更新名单与本条。

## 路标

- ~~P1 输入与窗口~~ ✅ 完成：`click` / `type_text`（中文 `VK_PACKET` + 剪贴板兜底）/ `press_keys` / `drag` / `scroll` / `list_windows` / `activate_window` / `close_window` / `move_window` / `show_window` / `wait_for_window` / `keep_awake`，带让位、能力组、二次确认、焦点护栏
- ~~P2 命令与文件~~ ✅ 完成：`run_command`（cmd / powershell / direct 三种 shell，自由命令行）+ `job_status` / `job_logs` / `kill_job` 后台任务（job object 杀树），`list_dir` / `stat_path` / `read_file` / `write_file` / `delete_file`（默认送回收站）/ `file_url` 全盘文件操作，大文件走 `/files/get`（含 `Range`）与 `/files/upload`（原子落盘）流式端点；`exec`/`fs` 两组默认关，`run_command` 与 `delete_file` 叠加 `confirm=true`
- ~~P3 UIA 语义层~~ ✅ 完成：`get_ui_tree` / `find_elements` / `element_info` 读控件树（手写 UIA vtable 绑定，零新依赖，仍是单 exe），`click_element` / `set_element_value` / `element_action` / `wait_for_element` 按语义操作；元素短 id 走服务端缓存 + TTL + LRU，遍历根默认必须给 `hwnd`（整桌面靠 `--uia-desktop-root` 显式放开），写动作接进 P1 的让位/`force`/桌面可注入判定，`uia` 组默认开
- ~~P4 安全与可观测~~ ✅ 完成：`internal/winsafe` 桌面指示条（分层 topmost 窗口、不抢焦点、金色=智能体在用 / 红色=已被人暂停）、`--indicator-hotkey` 全局热键 kill switch（在 MCP 面之外，Agent 解不开；`--pause-timeout-min` 可选自动恢复）、`--deny-tools` 单工具硬关闭 + `health.safety` 观测面 + 审计 `event=refuse`；`--enable` 能力组门禁与 `--confirm-tools` 二次确认沿用 P1/P2。坏 corner / 坏热键 / 不存在的工具名一律拒绝启动，不静默纠正
- ~~P5 多机与编排示例~~ ✅ 完成：`--node-name` / `REMOTE_WIN_MCP_NODE_NAME` 给每台机器一个 Agent 看得见的名字（进 `initialize` 的 `serverInfo.name`、`/healthz`、`health.node_name`、每条审计行的 `node`、`instructions` 第二行、启动日志），非法名字拒绝启动；`scripts/fleet.py` 纯标准库多机编排——`status` 巡检（先 `/healthz` 再 MCP，网络与协议分开报错）、`call` 并发扇出且失败互不影响、`shot` 每台一张、`copy` 走 `/files/get` → `/files/upload` 流式中转不落控制机盘并核对两端 sha256；`scripts/nodes.example.json` 是清单模板（token 走 `token_env`，别把明文令牌写进文件）。仍然没有中心：一台机器一个节点进程、一份 token、一份审计，跨机没有原子性
- ~~P6 收尾成可交付成品~~ ✅ 完成：`scripts/build.ps1`（gofmt → vet → 测试 → 带版本戳构建 → 让产物自己报版本核对，任何一步失败不退 0）、`version` / `version --json` 子命令（版本、构建戳、工具链、exe 绝对路径，同名字段进 `health`）、`scripts/install-node.ps1` + `uninstall-node.ps1`（拷 exe、token 落文件并收紧 ACL、生成 cmd 启动器、按端口与来源 IP 的防火墙规则、**该用户登录时启动**的交互身份计划任务、装完自检；卸载默认保留 `audit.jsonl`）、`CHANGELOG.md` 记录 0.1.0 的能力面与默认口径。没做也短不了路的事：代码签名、更新通道、多用户分权

## 许可证

MIT，见 [LICENSE](LICENSE)。三个直接依赖（`github.com/mark3labs/mcp-go`、`golang.org/x/image`、`golang.org/x/sys`）都是 MIT / BSD 许可，与 MIT 分发兼容。仓库只发源码，编出来的 exe 挂在 GitHub Release 上。
