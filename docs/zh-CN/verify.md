# 验证

*Canonical version: [English](../verify.md).*

端到端脚本与每条链路的验收口径。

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

文档一致性（`scripts/check_docs.py`，退非 0 即不通过）

9 份首页（`README.md` + 8 个语言后缀）与 `docs/` 分册的纯静态核对，不碰节点：围栏成对、表格每行竖线数一致（忽略 `\|`）、内部链接的文件存在、每份都含同一行语言栏与回指 `README.md` 的链接、架构图两个框的边框列对齐、非 CJK 语言的首页里不出现中日韩字符（语言栏与技术标识行豁免）、关键串（版本号 / 示例地址 / 端口 / `--enable` 与 `--confirm-tools` 的默认名单 / `REMOTE_WIN_MCP_TOKEN` / `token-file` / `version --json` / 依赖版本）在 9 份里逐字出现。

首页之外它还核对 `docs/` 这一轮翻英，而半成品翻译正是藏在这里。六本英文规范册必须在 `docs/zh-CN/` 下各有一本中文孪生，反过来也一样（只在一侧存在的文件名会被报出来）；规范正文**在把代码围栏和行内 code span 抹空之后**不得出现中日韩字符（`strip_code`），这样译文没法夹带原文，而引用的命令行仍然合法；每本英文页必须链到对应的中文页，每本中文页必须带回指的 "Canonical version"。最细的一条：中文页里那些**程序自己打印出来**的中文 code span 是数据不是措辞，英文页必须逐字搬过去——否则读者会去 grep 一句节点永远不会说的话。这份名单不是手写的：`literal_patterns()` 从 `internal/**/*.go`、`main.go`、`scripts/*.py`、`scripts/*.ps1` 里捞出含中文的字符串字面量，按 `%s`/`{x}` 占位符切开，凡是出现在 `docs/zh-CN/*.md` 里的都必须在 `docs/*.md` 里逐字出现。另有九条写在正文里、不在 code span 里的（`● AI 控制中`、`制表符 (U+0009)`、`计数: `、`UIA 写入 ✓ 中文100%`……）列在脚本顶部的 `RUNTIME_OUTPUT`，至少得被某一本英文页引到。

最后一条之外还有一处**会自己变**的断言：`docs/` 与 `CHANGELOG.md` 的语种由脚本数 `docs/*.md` 的 CJK 占比决定，首页那句说反了就红——上一版就是这么错的（`docs/` 通篇中文，首页却写"只有英文"）。

每条核对都靠故意破坏来证明它有用。第一轮注入三处：删掉德文版的 `ctrl+alt+f9`、把法文版一句改成含中文、把西班牙文版那句"目前是中文"改回"只有英文"，各自退 1 并点名行号。第二轮按新增的规则一条一处：把 `docs/zh-CN/flags.md` 改名挪走、往英文表格表头塞一个 `开关`、把 `` `制表符 (U+0009)` `` 这个字面量译成英文、把某英文页里 `UIA 写入 ✓ 中文100%` 的每一处出现全部删掉、在德文首页把 `docs/` 说成中文、把 `README.md` 里那句语种说明整句删掉。六条全部退 1 并点名是哪条规则（`docs/flags.md: CJK in canonical prose at line 7`、`docs/limits.md: dropped the literal output '制表符 (U+0009)'`、`README.md: no line says which language docs/ is written in`），逐份还原后重跑回 0。这套注入工具本身也写成不会悄悄烂掉的样子：**每个用例都带一段它期望在 FAIL 里看到的原文**，规则没触发就打印 "RULE DID NOT FIRE" 而不算通过。第一条就是这么被抓出来的——那个用例只删掉它改的那一页里的字面量，`docs/` 别处还剩一份，核对因为错误的理由保持了绿色；改成把所有出现都清掉之后，它才按预期报出 `dropped the literal output 'UIA 写入 ✓ 中文100%'`。

[← README](../../README.md)
