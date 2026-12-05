# 工具与护栏

*Canonical version: [English](../tools.md).*

全部工具的参数与语义、UIA 的使用时机、参数名纠错、让位与焦点护栏、指示条与 kill switch。

## 工具

| 工具 | 作用 | 关键参数 |
|---|---|---|
| `health` | 在线状态、版本、会话可用性、生效配置 | 无 |
| `get_screen_info` | 显示器列表（序号/名称/分辨率/DPI/主屏）、虚拟桌面边界、桌面会话状态 | 无 |
| `screenshot` | 抓屏，返回图片 + 元数据 JSON | `monitor` 序号 / `region` [x,y,w,h] / `max_width`（默认 1600，0 不缩放）/ `format` png\|jpeg / `quality` / `save_name`。**截某个窗口要把它的 rect 填进 `region`**，带 `hwnd` 会被拒（`reason=bad_hwnd`）——未知参数静默忽略就等于回整屏 |

P1 加了 14 个（input 7 + window 6 + power 1），按能力组开关：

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

[← README](../../README.md)
