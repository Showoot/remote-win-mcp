# 已知边界

*Canonical version: [English](../limits.md).*

抓不到的画面、注不进去的桌面、绕不过的 Windows 限制，以及每条的处置方式。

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
- **英文分册原样引用节点吐出的中文。** 工具名、参数名和 `reason=` 都是英文且稳定，但 `hint` 的自由文本、未知参数告警、`bad_path` 里的字符名、指示条上的字都是中文；`docs/limits.md` 与 `docs/tools.md` 把这些串逐字保留、没有翻成英文，因为那正是调用方实际看到的输出。
- `go vet ./...` 会报 9 处 `possible misuse of unsafe.Pointer`（`internal/winshot/session_windows.go`、`internal/winshot/winshot_windows.go` 的 `GetDIBits` 回读缓冲区、`internal/wininput/clipboard_windows.go` 两处、`internal/winui/com_windows.go` 五处）：那是把 `GlobalLock` / 桌面句柄查询 / COM 对象与 vtable 槽 / 抓图像素缓冲的 `uintptr` 转回指针，内存属于 Windows 全局堆或 COM 对象、与 GC 无关，是误报。别按 vet 的提示"修"，源码处已有注释说明。`build.ps1` 核对这 9 处**不是按消息文字一刀切过滤**（那样以后真冒出一处没核对过的转换也会被同一句话放过去），而是逐文件登记处数：名单外的文件报了、或哪个文件的处数变了（多一处或少一处），构建直接退非 0，要求人先逐条确认再更新名单与本条。

[← README](../../README.md)
