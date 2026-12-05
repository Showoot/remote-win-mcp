# Tools and guardrails

*Chinese version: [docs/zh-CN/tools.md](zh-CN/tools.md).*

Parameters and semantics of every tool, when to use UIA, parameter-name correction, yielding and focus guardrails, the indicator bar and the kill switch.

## Tools

| Tool | Purpose | Key parameters |
|---|---|---|
| `health` | Online status, version, session availability, effective configuration | none |
| `get_screen_info` | Monitor list (index/name/resolution/DPI/primary), virtual desktop bounds, desktop session state | none |
| `screenshot` | Capture the screen, returns image + metadata JSON | `monitor` index / `region` [x,y,w,h] / `max_width` (default 1600, 0 = no scaling) / `format` png\|jpeg / `quality` / `save_name`. **To capture a particular window, put its rect into `region`**; passing `hwnd` is rejected (`reason=bad_hwnd`) — silently ignoring an unknown parameter would just fall back to the whole screen |

P1 added 14 (7 input + 6 window + 1 power), switched per capability group:

| Group | Tool | Purpose |
|---|---|---|
| `input` | `get_cursor_pos` | Cursor position + the monitor it is on + the window under the pointer |
| | `move_mouse` `click` `drag` `scroll` | Absolute coordinates in physical pixels; `click` without x/y clicks in place |
| | `type_text` | Chinese/emoji go through `VK_PACKET`; `mode=clipboard` backs up the clipboard → pastes → restores it |
| | `press_keys` | Combination keys in `ctrl+alt+del` style; `ctrl+alt+delete` is a secure attention sequence and errors out explicitly |
| `window` | `list_windows` | Genuinely visible windows (tool windows and DWM-occluded windows filtered out), handle/title/class name/process/rect/foreground |
| | `activate_window` `close_window` `move_window` `show_window` `wait_for_window` | Bring to foreground, WM_CLOSE, move and resize, minimize/restore, wait for a window to appear |
| `power` | `keep_awake` | `SetThreadExecutionState` prevents automatic screen-off and sleep; cannot prevent a person from locking the screen manually |

P2 added 10 tools plus 2 HTTP endpoints; both groups are off by default:

| Group | Tool | Purpose |
|---|---|---|
| `exec` | `run_command` | Free-form command line (`shell=cmd` default / `powershell` / `direct`), returns `exit_code`/`stdout`/`stderr`/`output_codepage`/`duration_ms`; when `timeout_seconds` expires the job object kills **the whole process tree**; `background=true` returns a `job_id` immediately; in the `--confirm-tools` list by default. If the program you launch **has a window you need to keep operating afterwards**, you must use `background=true` — once the foreground call returns, the process tree is torn down with it, and even `start "" xxx` cannot save it |
| | `job_status` | Background job state (`running`/`exited`/`killed`), exit code, elapsed runtime, log path and byte count; without `job_id` lists all jobs |
| | `job_logs` | Read a job's output, `stream=out\|err\|both`, returns only the tail 64KB by default |
| | `kill_job` | Terminate a job, child processes go with it; if it already exited, returns `reason=already_exited` with the exit code |
| `fs` | `list_dir` | Name/absolute path/size/mtime/hidden·read-only·reparse-point flags; `pattern` supports both glob and plain substring, `sort_by=name\|mtime\|size\|dir` + `desc`; `matched`/`truncated` explain filtering and truncation |
| | `stat_path` | Whether it exists, type, attributes, size, plus free space on the containing drive |
| | `read_file` | Auto-detects utf-8 / utf-8-bom / utf-16le/be / system ANSI (cp936 on Chinese-locale machines) and writes back `encoding`; `mode=base64` reads binary; `head_lines`/`tail_lines` read big logs from either end; beyond `--max-read-bytes` the inline return is refused and a download URL is given |
| | `write_file` | Exactly one of `content` (UTF-8) or `content_b64` (arbitrary bytes); if the file already exists and is non-empty you must pass `overwrite=true` or `backup=true` (keeps a `.bak-` + timestamp); `append`; temp file in the same directory + rename for an atomic write |
| | `delete_file` | By default `SHFileOperationW` sends it to the **Recycle Bin** (whole directories too); only `permanent=true` erases it, and deleting a directory then needs `recursive=true`; `confirm=true` required by default |
| | `file_url` | Generates `GET /files/get` / `PUT /files/upload` URLs and ready-to-use curl commands |
| Endpoint | `GET /files/get?path=` | Streaming download, `Range` resume supported; returns `X-File-Size` and, for files ≤32MB, `X-File-Sha256` |
| | `PUT /files/upload?path=` | Streaming upload, writes a temp file as bytes arrive and renames it into place after validation; an existing file needs `?overwrite=1`, exceeding `--max-upload-bytes` returns 413 |

Both endpoints go through the same token + `--allow-ips` + `--allowed-hosts` checks (all three gates live in `Auth.Middleware`, the same implementation as `/mcp`), and the capability group also honors `--enable fs` (403 when it is off). When a request is rejected, the server first drains the request body before writing the status code, so the 409 for an upload onto an existing name, the 400 for an illegal path and the 413 for exceeding the limit are all **readable JSON** rather than `connection reset` — Go's server only drains 256KB itself after the handler returns, and big files cross exactly that line (0.1.6). The reason big files go over HTTP rather than MCP: stuffing base64 into a tool return value would eat the context budget directly.

P3 added 7 tools; the `uia` group is on by default. They read the UI Automation control tree, not pixels:

| Tool | Purpose | Key parameters |
|---|---|---|
| `get_ui_tree` | Read a window's control tree, returns flat rows: short `id` / `role` / `name` / `automation_id` / `rect` / `enabled` / `offscreen` / `actions` | `hwnd` (required, the decimal handle from `list_windows`) / `role` / `name_contains` / `automation_id` / `class_contains` / `interactive_only` / `include_offscreen` / `max_depth` / `max_nodes` |
| `find_elements` | Returns only the hit rows without the parent chain, cheaper on context than the whole tree; when `matched=0` it attaches the element names that actually exist in the window | Same as above + `limit` (default 60) |
| `element_info` | **Re-read** the current state by id (name/value/rect/toggle/expand/enabled/actions), used to verify whether an action really took effect | `id` |
| `click_element` | Prefers the Invoke/Toggle/ExpandCollapse/Select control patterns — no foreground switch, no mouse movement; falls back to coordinates + a real mouse only when no pattern is available at all | `id` / `force`; the returned `via` says which path was taken |
| `set_element_value` | ValuePattern.SetValue writes text: no prior focus needed, does not touch the clipboard, unaffected by input methods | `id` / `text` / `force`; `after.value` is re-read back |
| `element_action` | Single-step operations with explicit semantics: `invoke` `toggle` `expand` `collapse` `select` `focus` `scroll_into_view` `set_value` | `id` / `action` / `text` / `force`; includes a `before`/`after` state comparison |
| `wait_for_element` | Wait for a control to appear (load finished, popup); on a hit it returns those rows immediately | `hwnd` + filter conditions + `timeout_ms` (default 10000) / `interval_ms` (default 400) |

The usage order is `list_windows` → `get_ui_tree`/`find_elements` to get an `id` → action → `element_info` to re-check. The `id` is a short server-side cached handle (`e` + 8 hex digits), bounded by `--uia-cache-ttl-min` and a capacity limit; after it expires or the window is destroyed the call returns `reason=element_stale` — just read the tree again, and do not keep force-trying an old id.

### When not to use UIA

- Call `get_ui_tree` or `find_elements` first; act only on elements you actually read; **if nothing can be read, fall back to P1's screenshot + coordinates** (the `note` will say so). Some self-drawn applications (old Electron, games, part of Qt) expose no provider at all and the tree is empty — in that case the control tree costs more than a screenshot.
- An empty `actions` on a row in the tree = that element supports no control pattern, and `click_element` automatically falls back to a coordinate click; calling `element_action` on it returns `reason=pattern_unsupported`, and the `hint` spells out what it can do (e.g. in testing, a WinForms `DropDownList` combo has only `value`, no `expand`).
- `interactive_only=true` filters out pure display labels, suitable when you only want to find clickable things; but if you need to read back display text (Label/Text rows) you must not use it.
- A single read measured about 24ms / 13 rows (a self-built WinForms target window), two orders of magnitude smaller than one screenshot — that is the reason P3 exists.

Write operations uniformly return `ok/status/action/result/after/yielded_ms/warnings`. `after` is the real cursor and foreground window **read back** after execution — judge whether the action truly took effect by it, not by `ok`.

### Misspelled parameter names get reported (0.1.5)

Every call has its parameter names checked against the registered schema, **without changing whether the call succeeds or fails** — usable ones are used as-is, the core logic runs as-is, but one extra entry appears in the response's `warnings` (merged into it, no new `_warnings` field is invented):

- The tool has no such name: `参数 "recursive" 本工具不认识，这次调用没有用到它；是不是想写 "limit"` — the node prints that warning in Chinese; it means "parameter \"recursive\" is not recognized by this tool and was not used in this call; did you mean \"limit\"" (if the name is too far from any candidate, it lists the available parameters instead).
- It is the analogous parameter of another tool: it first takes **effect** under the correct name, then you are told to write it that way next time. `list_dir` maps `name_contains`→`pattern`; the three UIA tools map `pattern`→`name_contains`.
- When moving the value would change its meaning, **it is not moved**: `pattern` accepts both glob and substring, `name_contains` only substring. `*.log` inside UIA means looking for an asterisk in control names — guaranteed 0 hits, and an Agent reads 0 hits as "this thing does not exist", which is more harmful than an error. In that case the parameter is left as-is and the warning explains the difference.

The audit log records your **original** parameters (a snapshot from before any rewriting), and the tool descriptions cross-reference both names for each other. `additionalProperties: false` was deliberately not set: we intentionally do not hard-reject, so declaring false would be a lie.

### Yielding and wrong-window protection

- `GetLastInputInfo` is checked before injecting: input goes in only after at least `--yield-seconds` (default 3s) of continuous idle; if that is not met, it waits, up to `--yield-max-wait` (default 15s); still not idle, it returns `reason=human_active` — that is **not** an outright refusal to execute. Keyboard/mouse injected by the node itself does not count as "a person is using the machine".
- `force=true` is gentle preemption: no waiting, it wakes the screen and injects directly, returns `status=forced_ok`, and the `warnings` state that a real person may be interrupted. When the machine is locked, `force` does not work either.
- Keyboard and mouse land only on the **current foreground window**; they do not follow the hwnd you mentioned earlier. `type_text`/`press_keys` support `expect_hwnd`/`expect_title`; on a mismatch they return `reason=focus_mismatch` directly. Passing them is what makes it safe — the cost of typing by mistake into someone else's unsaved document has been paid in practice.
- When the desktop cannot be injected, a `reason` is returned: `locked_or_secure_desktop` (lock screen / UAC secure desktop), `wrong_session` (service session), `console_disconnected` (RDP disconnected), `unknown_desktop`, each carrying a handling hint meant for the human. The Agent should ask a person to unlock, not retry over and over.

`--p4` requires the server to run with `--indicator`. Verified in the read-only phase: whether the `health.safety` fields are complete (`enabled`/`running`/`visible`/`hotkey`/`hotkey_bound`/`corner`/`blocks_reads`/`tool_calls` etc.), whether the hotkey is actually registered, whether `tool_calls` and `last_action` followed after one read-only tool call, and the small block cropped from a screenshot at `corner` is saved to disk for visual inspection (**look at the image to confirm the near-black background + gold text, and that it does not cover the taskbar**); tools in `--deny-tools` return `reason=tool_denied` and **still appear in tools/list with the description opening by naming `--deny-tools`** (the second half of this check was added in 0.1.7: listing a tool without saying why it must not be touched makes the Agent detour through a neighboring tool). Only with `--killswitch --consent` does the script really press the hotkey once via `SendInput`: after the press `paused=true`, write operations return `reason=paused_by_operator`; press once more to resume and cross-check `pause_presses`/`blocked_calls`. Whether or not it resumed, "the door is open" is proven with a write call guaranteed to fail on its parameters, such as `activate_window(hwnd=1)` — it will not actually move the mouse. If the hotkey failed to register, the script firmly does not press it — that key combination would land verbatim in the current foreground window.

**When targeting a remote node, `--killswitch` skips the key press and explains why** (0.1.6): `press_hotkey` presses on the keyboard of the machine running the script, and that is by design — the hotkey must stay outside the Agent's call surface, otherwise pausing becomes something the Agent can undo by itself. So verifying the kill switch across machines can only be done by a person physically in front of that machine; the script compares `health.hostname` with the local `COMPUTERNAME` and, on a mismatch, prints which machine to go to and what you should see after pressing, instead of pressing once on the control machine and reporting green. Verified by hand on node-a: one press takes `pause_presses 0→1` and `blocked_calls 0→6` (with the default `blocks_reads=true`, during a pause even `health` returns `paused_by_operator`, so polling must use `raw_call` and recognize the error rather than read a status field); a second press resumes, and after resuming both read-only and write tools are allowed through while `uptime` stays continuous (proving the hotkey released it, not a restart).

Coordinate system: **physical pixels, absolute virtual-desktop coordinates**. When the secondary monitor sits left of the primary, x is negative (measured on this machine starting at `-1080,-294`). Call `get_screen_info` before taking a screenshot to establish the bounds; do not assume the origin is 0,0.

When the returned JSON carries `warnings`, the frame may be black (lock screen / service session / DPI-unaware); the Agent should prompt the user to unlock rather than retry repeatedly.

### Desktop indicator bar and kill switch (P4)

A **real window** runs on the controlled machine, so a person standing in front of it can tell at a glance whether this computer is being used by AI right now:

- Normal state: near-black background, a gold vertical bar on the left, first line `● AI 控制中 · <客户端名>` ("AI in control", with the client name substituted), second line `上次调用 · 只读/写入 · 时间` ("last call · read-only/write · time"). Layered window with `WS_EX_TOPMOST|NOACTIVATE|TRANSPARENT` — it does not steal focus and does not swallow clicks; the mouse passes straight through it.
- Paused: the bar and text turn red, showing `已被暂停 · 智能体已无法操作这台机器` ("paused · the agent can no longer operate this machine") plus the resume hotkey (with `--pause-timeout-min` configured it also counts down the remaining seconds, and the number of blocked calls is written there too).
- Position is set by `--indicator-corner` (`tl`/`tr`/`bl`/`br`, default bottom-right) and it sits in the primary monitor's **work area**, so it never covers the taskbar.

The hotkey is a Win32 global hotkey **completely outside the MCP surface**: no parameter the Agent sends can undo the pause; only a person in front of the machine pressing it again can. This is deliberate — the whole point of pausing is "right now the agent does not get the final say". After the press, write operations return `reason=paused_by_operator`, and the `hint` states clearly who must do what; by default even read-only calls are blocked (only `--pause-allows-reads` opens them back up).

`--deny-tools` is harder than `--enable`: what `--enable` switches off is a whole group — the tools are still listed and can still be requested by the Agent; tools in `--deny-tools` are refused at the very front of the gate, returning `reason=tool_denied`, and the audit records `event=refuse`. A misspelled name makes the server **refuse to start** and lists the available tool names; it is never silently ignored. The tool itself **still remains in `tools/list`**, its description merely opens with one extra line, `【本机已用 --deny-tools 关闭：调用只会返回 tool_denied，改参数或换工具都绕不过，需要时被控机上删掉这一项并重启节点】` ("disabled on this machine via --deny-tools: calls only return tool_denied, and no changed argument or neighboring tool gets around it; to need it, remove the entry on the target machine and restart the node") (0.1.7): an Agent that cannot see the tool does not ask the operator to enable it — it finds a neighboring tool to route around it (classically using `run_command` to stand in for a disabled UIA action); only a visible boundary gives the Agent a chance to stop and ask.

`health.safety` is the observation surface for all of this: `enabled`/`running`/`visible`/`paused`/`hotkey`/`hotkey_display`/`hotkey_bound`/`corner`/`idle_hide_seconds`/`pause_timeout_minutes`/`blocks_reads`/`pause_presses`/`blocked_calls`/`tool_calls`/`write_calls`/`last_action`/`last_action_at`/`paused_since`/`resume_in_seconds`/`error`.

[← README](../README.md)
