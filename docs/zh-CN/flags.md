# 开关全表

*Canonical version: [English](../flags.md).*

每一项开关的默认值与关掉后的真行为（不会静默改数据）。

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

[← README](../../README.md)
