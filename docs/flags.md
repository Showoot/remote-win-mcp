# Full Switch Table

*Chinese version: [docs/zh-CN/flags.md](zh-CN/flags.md).*

The default of every switch and what actually happens when it is off (it never silently changes data).

| Switch | Default | Behavior when off |
|---|---|---|
| `--node-name` / `REMOTE_WIN_MCP_NODE_NAME` | computer name | This machine's name as seen by the Agent: goes into `serverInfo.name`, `health.node_name`, the `node` field of every audit line, and the startup log. Pure identification, it changes no permission decision. Blank / contains control characters / longer than 64 bytes → **refuses to start** |
| `--token` / `REMOTE_WIN_MCP_TOKEN` | required | Non-loopback address + empty token → **refuses to start**; needs an explicit `--allow-no-token` |
| `--allow-ips` | unrestricted | A miss returns 403, and this happens before the token check |
| `--allowed-hosts` | not validated | Turns on DNS rebinding protection; a Host not in the list returns a readable 403 from `Auth.Middleware` (before 0.1.6 the decision was left to the MCP transport layer, which did not read the request body before answering 403, so the client only saw a reset). `/mcp` and `/files/*` use the same matching rules: an entry without a port matches any port of that host, an entry with a port matches only that authority (`192.0.2.22:8765` and `192.0.2.22:8766` are two different results). Isolation between two nodes on the same machine comes from `--listen` and the token, not from this list. `/healthz` is a deliberate bypass: it only checks the source IP and the token, and takes neither `--allowed-hosts` nor `--rps` |
| `--rps` | 20 | Per source-IP requests-per-second ceiling; above it returns 429 |
| `--tls-cert/--tls-key` | plaintext HTTP | Only one of the two given → refuses to start |
| `--save-dir` | empty | When unset, a call carrying `save_name` errors out explicitly; the file is not silently dropped |
| `--default-max-width` | 1600 | Default maximum screenshot width, keeps base64 from blowing up the context |
| `--audit-log` | `audit.jsonl` in the same directory as the exe | Records the time, tool name, source IP, client, arguments (key names such as token/password redacted), duration, byte count, `status`/`reason` |
| `--enable` / `REMOTE_WIN_MCP_ENABLE` | `screen,input,window,power,uia` | Comma-separated capability groups, **a full replacement, not an append**. Tools that are not enabled **still appear in tools/list**; calling one returns `reason=capability_disabled` and says how to enable it — the Agent can only ask for what it can see |
| `--confirm-tools` | `close_window,run_command,delete_file` | Every tool in the list must be called with `confirm=true`, otherwise `reason=confirmation_required`. Independent of `--enable`: the group is open but each call still needs confirmation |
| `--yield-seconds` | 3 | Continuous idle time required before input is injected; `0` = yielding switched off (with it truly off, input gets injected while a real person is working — use with care) |
| `--yield-max-wait` | 15 | Upper bound of the yielding wait, must be ≥ `--yield-seconds`, otherwise the wait never succeeds → **refuses to start** |
| `--exec-timeout` | 120 | Default timeout of `run_command`; kills the process tree when it expires; `0` = unlimited |
| `--exec-max-timeout` | 900 | Largest `timeout_seconds` an Agent may ask for; beyond it returns `reason=timeout_too_large`; smaller than `--exec-timeout` → **refuses to start** |
| `--exec-max-output` | 131072 | Separate return ceiling for stdout/stderr; beyond it the head and the tail are kept with a truncation marker inserted (`truncated_at`); `0` = everything |
| `--max-read-bytes` | 1048576 | Inline ceiling for a single `read_file`; bigger files go through `/files/get` or `tail_lines` |
| `--max-upload-bytes` | 0 (unlimited) | Per-file ceiling for `/files/upload`; over it returns 413 `reason=too_large` |
| `--job-log-dir` | `%TEMP%\remote-win-jobs` | Log directory for background jobs |
| `--job-ttl-min` | 120 | How long the logs of finished jobs are kept; when it expires the files are deleted along with them |
| `--allow-query-token` | off | Allows passing the token as `?token=`, handy for direct browser downloads; the price is that the token lands in the audit log and in proxy URLs. Denied by default, with a hint to use the request header instead |
| `--uia-max-nodes` | 400 | How many elements a single walk of one window may open at most; `max_nodes` in a request can only be lowered, a larger value is clamped to this one |
| `--uia-desktop-max-nodes` | 800 | A separate ceiling for a whole-desktop walk with `hwnd=desktop` (an order of magnitude more elements than a single window) |
| `--uia-max-depth` | 14 | Walk depth ceiling; `max_depth`, as above, can only be lowered |
| `--uia-walk-budget-ms` | 5000 | Time budget for a single walk. Reaching it is not counted as a failure: what was already read is returned marked `truncated=budget`, with a suggested next step |
| `--uia-cache-ttl-min` | 10 | How many minutes an element `id` is cached server-side; evicted LRU together with the capacity ceiling (4000 elements); after it expires `reason=element_stale` |
| `--uia-desktop-root` | off | Allows `hwnd=desktop` to walk the whole desktop control tree. Denied by default with `reason=bad_hwnd` — one read burns the context on a thousand elements for nothing; enabling it requires the operator to explicitly restart |
| `--indicator` / `REMOTE_WIN_MCP_INDICATOR` | on | When off no window is created and no hotkey is registered, `health.safety.running=false`, and the Agent's calls still execute normally. A warning is printed explicitly at startup; it does not pretend to still be showing |
| `--indicator-hotkey` | `ctrl+alt+f9` | Global pause/resume hotkey, spelled the same way as `press_keys`. **Registration failure (another program holds it) does not silently degrade**: the indicator bar still shows, but `health.safety.error` states that the hotkey is unavailable and `hotkey_bound=false`. Empty = bar only, no hotkey; then a pause can only be lifted by restarting the node, and the `hint` says exactly that |
| `--indicator-corner` | `br` | `tl`/`tr`/`bl`/`br`; a misspelled value **refuses to start** and lists these four |
| `--indicator-idle-sec` | 45 | How many seconds without a tool call before the bar hides itself; `0` = always shown. A red bar in the paused state is never hidden, otherwise the person cannot see how to resume. `health` does not count, so Agent polling cannot keep the bar permanently lit |
| `--pause-timeout-min` | 0 | After how many minutes a pause resumes automatically; `0` = only a person at the machine pressing it again. The default of 0 is deliberate: auto-resume means the agent opens the door by itself |
| `--pause-allows-reads` | off | When on, read-only tools (screenshot, control-tree reads) are still allowed during a pause. Off by default — "stop" usually also means "stop looking"; the Agent gets `reason=paused_by_operator` and learns that reads are blocked too |
| `--deny-tools` | empty | Comma-separated tool names, hard-disabled. Checked before the capability groups and before confirmation, so it still holds while the group is open and `confirm=true` is given; an unrecognized name → **refuses to start** and prints the list of available tools |

[← README](../README.md)
