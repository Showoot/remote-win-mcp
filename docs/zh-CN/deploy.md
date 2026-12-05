# 部署与多机

*Canonical version: [English](../deploy.md).*

被控机起节点、装成常驻、控制端配置、多机编排。

## B 机（被控）

```bash
remote-win-node.exe token > token.txt            # 生成一个 token，存文件
remote-win-node.exe selftest --out shot.png      # 先验 Win32 截图能力，不走网络
export REMOTE_WIN_MCP_TOKEN="$(cat token.txt)"   # Windows 下是 set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve \
  --listen 0.0.0.0:8765 \
  --node-name build-01 \
  --allow-ips 192.0.2.0/24 \
  --save-dir D:\mcp-shots \
  --enable screen,input,window,power,uia,exec,fs \
  --allowed-hosts 192.0.2.22:8765,localhost:8765
```

令牌用 `REMOTE_WIN_MCP_TOKEN` 传而不是 `--token`：命令行参数会留在进程列表和任务定义里，本机任何用户都能读。（`--token` 仍然认，方便临时试；常驻请用 `install-node.ps1`，它把令牌落文件并 `icacls /inheritance:r` 收成只有本用户可读。）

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

[← README](../../README.md)
