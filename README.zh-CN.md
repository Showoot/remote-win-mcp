# remote-win-mcp

让 AI Agent 像控制本机一样控制局域网里的另一台 Windows。

被控机跑一个单文件 exe，对外提供 **Streamable HTTP** 的 MCP 端点；控制机的 Agent 作为远程 MCP 客户端直连它。MCP 的 `stdio` 传输只在同机有效，跨机必须走 HTTP——这就是本项目存在的理由。

```
控制机 A                               被控机 B
┌─────────────────────┐  HTTP + Bearer ┌──────────────────┐
│ AI Agent            │───────────────▶│ remote-win-node  │──▶ 屏幕 / 键鼠 / 窗口
│ （远程 MCP 客户端） │    /mcp        │ .exe（单个文件） │──▶ 控件树 / 命令 / 文件
└─────────────────────┘                └──────────────────┘
                                       一条“AI 控制中”指示条 + 一个 Agent 解不开的热键急停
```

[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md) · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md) · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)

- **版本**：0.1.10 · [Releases 有编好的 exe](https://github.com/Showoot/remote-win-mcp/releases/tag/v0.1.10)（11MB，无 DLL 依赖，未做代码签名）
- **被控机**：Windows x64，零运行时依赖
- **控制端**：任何支持远程 MCP 的客户端（示例命令用 `qoderclicn`）
- **许可**：[MIT](LICENSE)

> 本文件是 [README.md](README.md)（英文版）的翻译，内容有出入时以英文版为准。`docs/` 各分册目前是英文。
> CHANGELOG 目前只有中文。

## 能做什么

34 个 MCP 工具 + 2 个流式 HTTP 端点，按能力组开关。

| 组 | 默认 | 覆盖 |
|---|---|---|
| `screen` | 开 | 截图（指定显示器 / 区域 / 缩放 / PNG-JPEG）、屏幕与桌面会话状态 |
| `input` | 开 | 移动、点击、拖动、滚动、中英文与 emoji 输入、组合键、游标位置 |
| `window` | 开 | 列窗口、切前台、移动缩放、最小化还原、关窗、等窗口出现 |
| `power` | 开 | 防自动息屏与休眠 |
| `uia` | 开 | 读控件树、按语义点击 / 取值 / 写值 / 等待控件——不抢焦点、不动鼠标 |
| `exec` | **关** | 自由命令行（cmd / powershell / direct）+ 后台任务，超时用 job object 杀整棵进程树 |
| `fs` | **关** | 全盘读写、列目录、删除（默认进回收站）；大文件走 `/files/get`、`/files/upload` 流式端点 |

操作员侧还有一层 Agent 解不开的东西：桌面指示条、全局热键急停、单工具硬关闭、审计日志。

逐工具的参数与返回在 [docs/tools.md](docs/tools.md)，全部开关与默认值在 [docs/flags.md](docs/flags.md)。

## 技术栈

| 层 | 选择 | 为什么 |
|---|---|---|
| 语言 | Go 1.27，无 cgo | 编出单个无 DLL 依赖的 exe，拷到被控机直接跑 |
| 传输 | Streamable HTTP | `stdio` 只能本机，跨机必须 HTTP |
| MCP | `github.com/mark3labs/mcp-go` v1.7.0 | 唯一的协议依赖 |
| 屏幕 / 键鼠 / 窗口 / 电源 | `golang.org/x/sys` + 直接 syscall | 全部走 Win32，不引第三方封装 |
| 控件树 | 手写 UI Automation COM vtable 绑定 | 用 go-ole 或 cgo 包一层就会破掉"单 exe 零依赖" |
| 图像 | `golang.org/x/image` | JPEG 质量与缩放 |
| 验证与构建脚本 | Python 3（仅标准库）、PowerShell 5.1 | 不参与运行时 |

## 60 秒跑通

被控机（B）：

```bat
remote-win-node.exe token > token.txt
set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve --listen 0.0.0.0:8765 --allow-ips 192.0.2.11
```

令牌走环境变量而不是 `--token`：命令行参数会留在进程列表里，本机任何用户都读得到。`--allow-ips` 填控制机的地址，别放开成任意来源。

控制机（A）：

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

会话里 `/mcp reload` 生效，`/mcp` 看状态。

**唯一的硬前提**：节点必须跑在**已解锁的交互式登录会话**里，以那个登录用户身份运行。服务账号或 session 0 里端口通、握手正常，但截图全黑、`SendInput` 静默无效——`health` 用 `input_desktop` 与 `same_session` 两个字段专门暴露这件事。

防火墙放行、装成开机自启的常驻节点、控制端 JSON 的其它写法、多台机器怎么起名与编排：[docs/deploy.md](docs/deploy.md)。

## 构建

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

只需要 Go。脚本按 gofmt → vet → 全量测试 → 构建 → **让产物自己报版本**核对的顺序跑，任何一步失败都不退 0。`-Version` 故意不给默认值，vet 的已知误报按"文件 + 处数"登记——理由与手工构建、把新 exe 推到在跑的节点，都在 [docs/build.md](docs/build.md)。

核对一个已经装在机器上的 exe：

```bat
remote-win-node.exe version --json
```

## 默认就是收紧的

| 开关 | 默认 | 拦的是什么 |
|---|---|---|
| `--enable` | `screen,input,window,power,uia` | `exec` 与 `fs` 两组默认关；整份替换而不是追加 |
| `--confirm-tools` | `close_window,run_command,delete_file` | 这三个每次调用都要带 `confirm=true` |
| `--token` | 必填 | 非回环地址 + 空 token → 拒绝启动 |
| `--allow-ips` / `--allowed-hosts` | 不限 / 不校验 | 来源 IP 白名单与 DNS rebinding 防护，建议都收紧到控制机 |
| `--rps` | 20 | 每来源 IP 每秒上限 |
| `--indicator` + `--indicator-hotkey` | 开 / `ctrl+alt+f9` | 桌面上摆一条"AI 控制中"，热键是 Agent 解不开的急停 |
| `--yield-seconds` | 3 | 真人在用机器时注入要先让位，不抢占 |
| `--deny-tools` | 空 | 单个工具硬关闭，比 `--enable` 更硬 |

一张表看不下的部分（`--uia-*` 上限、审计、TLS、job 日志留存等）在 [docs/flags.md](docs/flags.md)。

## 验证

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node.txt   # 七步连通
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # 命令与文件
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node             # 键鼠注入（只碰自建靶窗）
python scripts/verify_rejections.py --url http://192.0.2.22:8765 --token-file build/token-node.txt
python scripts/fleet.py status                                                          # 多机巡检
python scripts/check_docs.py                                                            # 九份首页的结构与事实一致性
```

令牌一律走 `--token-file`：`--token` 传字面值会留在进程列表和 shell 历史里。每个阶段到底断言了什么、跨机跑为什么要额外加 `--scratch-on-node`，见 [docs/verify.md](docs/verify.md)。

## 已知边界

最要紧的三条：

- 打开 `exec` + `fs` 之后，这台机器对持有 token 的一方就是**远程 shell 加全盘读写**，没有沙箱。边界只有 token、`--allow-ips`、审计和 `--confirm-tools`——`run_command` 是自由命令行，`rm -rf` 级别它照做。
- 锁屏与 UAC 安全桌面下既截不到图也注不进键鼠，用户态没有绕法，只能让人去解锁。
- UIA 的语义动作不吃前台窗口，因此**绕开了**"键鼠只落当前前台"那条焦点护栏；定位靠 `id` 来自哪次快照，别混用两次读取的 id。

抓不到的画面（DRM）、`window_not_found` 覆盖的三种来路、回收站删除为什么会在网络盘失败、指示条可能被盖住……全 30 余条在 [docs/limits.md](docs/limits.md)。

## 仓库结构

```
main.go                 节点入口、子命令与 flag
internal/node           HTTP 与 MCP 服务、鉴权、能力门禁、审计、参数守卫
internal/winshot        截图（两条 GDI 路径）
internal/wininput       SendInput 键鼠、剪贴板、游标
internal/winwin         窗口枚举与操作
internal/winproc        命令执行 + job object 杀进程树
internal/winfs          文件工具与路径规范化
internal/winui          UIA 的 COM vtable 绑定、控件树与动作层
internal/winsafe        桌面指示条、全局热键、暂停状态
internal/imgout         图像编码与缩放
scripts/                build / install-node / uninstall-node / smoke / fleet / verify_* / push-node
docs/                   分册文档（构建、部署、工具、开关、验证、边界）——英文
docs/zh-CN/             上述六册的中文版
```

## 文档

六个分册：

- [docs/build.md](docs/build.md) — 开发环境、构建、版本自述、推送到在跑的节点
- [docs/deploy.md](docs/deploy.md) — 被控机起节点、装成常驻、控制端配置、多机编排
- [docs/tools.md](docs/tools.md) — 工具全表、UIA 何时该用、参数名纠错、让位与焦点护栏、指示条与 kill switch
- [docs/flags.md](docs/flags.md) — 开关全表
- [docs/verify.md](docs/verify.md) — 端到端矩阵与每条断言
- [docs/limits.md](docs/limits.md) — 已知边界
- 上述六册的中文版：[docs/zh-CN/](docs/zh-CN/build.md)
- [CHANGELOG.md](CHANGELOG.md) — 0.1.0～0.1.10 每一版改了什么、为什么（中文）

阶段目标 P0～P6（链路、输入、命令与文件、UIA、安全面、多机、可交付成品）全部完成。没做也短不了路的三件事：代码签名、更新通道、多用户分权。

## 许可证

MIT，见 [LICENSE](LICENSE)。三个直接依赖（`mark3labs/mcp-go`、`golang.org/x/image`、`golang.org/x/sys`）分别是 MIT / BSD，与 MIT 分发兼容。仓库只发源码，编好的 exe 挂在 [Releases](https://github.com/Showoot/remote-win-mcp/releases) 上。
