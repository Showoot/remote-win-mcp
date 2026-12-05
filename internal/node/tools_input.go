package node

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"remote-win-mcp/internal/wininput"
	"remote-win-mcp/internal/winshot"
	"remote-win-mcp/internal/winwin"
)

// registerInputTools exposes everything in P1 that changes the remote machine.
// Each one reports what it did *and* what the desktop looks like afterwards,
// because "the syscall returned" is not evidence that a window moved.
func (n *Node) registerInputTools() {
	n.addTool(
		mcp.NewTool("get_cursor_pos",
			mcp.WithDescription("读取鼠标指针当前的物理像素坐标，以及它落在哪个显示器上。用来验证上一次点击是否真的到了你想的地方。"),
			mcp.WithReadOnlyHintAnnotation(true),
		),
		n.wrap("get_cursor_pos", n.toolCursorPos),
	)

	n.addTool(
		mcp.NewTool("move_mouse",
			mcp.WithDescription("把鼠标移动到虚拟桌面的绝对像素坐标。坐标先用 get_screen_info 或 list_windows 换算好；超出虚拟桌面会直接报错而不是被系统夹取到边缘。"),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithInteger("x", mcp.Description("物理像素绝对 X，副屏在左侧时可为负"), mcp.Required()),
			mcp.WithInteger("y", mcp.Description("物理像素绝对 Y"), mcp.Required()),
			mcp.WithBoolean("force", mcp.Description("检测到真人在用时不等待直接注入（默认 false，会先让位）")),
		),
		n.wrap("move_mouse", n.toolMoveMouse),
	)

	n.addTool(
		mcp.NewTool("click",
			mcp.WithDescription("在绝对坐标处点击。不传 x/y 就在当前位置点击。double=true 发双击。点击后建议 get_cursor_pos 或 screenshot 核对。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithInteger("x", mcp.Description("省略则在当前指针位置点击")),
			mcp.WithInteger("y", mcp.Description("省略则在当前指针位置点击")),
			mcp.WithString("button", mcp.Enum("left", "right", "middle"), mcp.Description("默认 left")),
			mcp.WithBoolean("double", mcp.Description("双击，默认 false")),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接注入")),
		),
		n.wrap("click", n.toolClick),
	)

	n.addTool(
		mcp.NewTool("drag",
			mcp.WithDescription("按住左键从一点拖到另一点。中间会插入若干移动事件——只发起终点的窗口往往识别不到拖拽。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithInteger("from_x", mcp.Required()),
			mcp.WithInteger("from_y", mcp.Required()),
			mcp.WithInteger("to_x", mcp.Required()),
			mcp.WithInteger("to_y", mcp.Required()),
			mcp.WithInteger("steps", mcp.Description("中间插值步数，默认 12")),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接注入")),
		),
		n.wrap("drag", n.toolDrag),
	)

	n.addTool(
		mcp.NewTool("scroll",
			mcp.WithDescription("滚动滚轮。正数向上、负数向下，一格是 3 行左右。可选先移动到目标区域再滚。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithInteger("ticks", mcp.Description("滚动格数，默认 3"), mcp.Required()),
			mcp.WithBoolean("horizontal", mcp.Description("横向滚动，默认 false")),
			mcp.WithInteger("x", mcp.Description("滚动前先把指针移到这里")),
			mcp.WithInteger("y", mcp.Description("滚动前先把指针移到这里")),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接注入")),
		),
		n.wrap("scroll", n.toolScroll),
	)

	n.addTool(
		mcp.NewTool("press_keys",
			mcp.WithDescription("按组合键，如 ctrl+c、alt+tab、win+r、f5、ctrl+shift+esc。修饰键会按住、触发键按下后按逆序松开。ctrl+alt+delete 属于安全注意序列，任何用户态程序都合成不了，会直接报错。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithString("combo", mcp.Description("形如 ctrl+alt+del；单个键直接写名字"), mcp.Required()),
			mcp.WithString("expect_hwnd", mcp.Description("只有该句柄在前台时才注入，否则报 focus_mismatch。往别人的文档里敲键代价很大，建议总是带上")),
			mcp.WithString("expect_title", mcp.Description("按前台窗口标题子串核对，与 expect_hwnd 二选一即可")),
			mcp.WithInteger("count", mcp.Description("重复次数，默认 1")),
			mcp.WithInteger("interval_ms", mcp.Description("重复之间的间隔，默认 40ms")),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接注入")),
		),
		n.wrap("press_keys", n.toolPressKeys),
	)

	n.addTool(
		mcp.NewTool("type_text",
			mcp.WithDescription("输入文本，支持中文与 emoji。mode=unicode 用 VK_PACKET 直接投递（默认，不动剪贴板）；mode=clipboard 先备份剪贴板、写入文本、发 Ctrl+V 再还原——某些自绘控件只认后者。文本永远打进当前前台窗口，所以要先 activate_window，并带 expect_hwnd/expect_title 让服务端核对目标，对不上就报 focus_mismatch 而不是打错地方。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithString("text", mcp.Required()),
			mcp.WithString("expect_hwnd", mcp.Description("只有该句柄在前台时才输入，否则报 focus_mismatch")),
			mcp.WithString("expect_title", mcp.Description("按前台窗口标题子串核对")),
			mcp.WithString("mode", mcp.Enum("auto", "unicode", "clipboard"), mcp.Description("auto=先 unicode，失败再走剪贴板；默认 auto")),
			mcp.WithBoolean("press_enter", mcp.Description("输入完追加一次回车，默认 false")),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接注入")),
		),
		n.wrap("type_text", n.toolTypeText),
	)

	n.addTool(
		mcp.NewTool("list_windows",
			mcp.WithDescription("列出屏幕上真实可见的窗口：句柄、标题、类名、进程名与 PID、矩形、是否前台/最小化。已过滤掉工具窗口和 DWM 遮蔽窗口，所以列表里的窗口都能点。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("title_contains", mcp.Description("标题子串过滤，不区分大小写")),
			mcp.WithString("process", mcp.Description("进程名过滤，如 notepad")),
		),
		n.wrap("list_windows", n.toolListWindows),
	)

	n.addTool(
		mcp.NewTool("activate_window",
			mcp.WithDescription("把窗口切到前台（最小化会先还原）。返回的 after.foreground 是真实读回来的前台窗口标题——前台锁会让激活合法失败，所以要看这个字段而不是只看 ok。"),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithString("hwnd", mcp.Description("list_windows 返回的十进制句柄"), mcp.Required()),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接抢焦点")),
		),
		n.wrap("activate_window", n.toolActivateWindow),
	)

	n.addTool(
		mcp.NewTool("close_window",
			mcp.WithDescription("发送 WM_CLOSE，等同点窗口右上角的 X：程序可以拦截（比如有未保存内容时弹保存框）。默认被 --confirm-tools 要求带 confirm=true。返回 still_alive 表示程序自己拦下了关闭。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithString("hwnd", mcp.Required()),
			mcp.WithBoolean("confirm", mcp.Description("必须为 true 才执行")),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待")),
		),
		n.wrap("close_window", n.toolCloseWindow),
	)

	n.addTool(
		mcp.NewTool("move_window",
			mcp.WithDescription("移动或调整窗口，坐标是虚拟桌面物理像素。省略宽高保持原尺寸。返回窗口结束后的真实矩形——DPI 缩放下系统可能微调尺寸。"),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithString("hwnd", mcp.Required()),
			mcp.WithInteger("x", mcp.Required()),
			mcp.WithInteger("y", mcp.Required()),
			mcp.WithInteger("width", mcp.Description("省略表示保持当前宽度")),
			mcp.WithInteger("height", mcp.Description("省略表示保持当前高度")),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待")),
		),
		n.wrap("move_window", n.toolMoveWindow),
	)

	n.addTool(
		mcp.NewTool("show_window",
			mcp.WithDescription("改变窗口显示状态：restore 还原、minimize 最小化、show 显示并置前。"),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithString("hwnd", mcp.Required()),
			mcp.WithString("action", mcp.Enum("restore", "minimize", "show"), mcp.Required()),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待")),
		),
		n.wrap("show_window", n.toolShowWindow),
	)

	n.addTool(
		mcp.NewTool("wait_for_window",
			mcp.WithDescription("等待某个窗口出现，200ms 轮询，最长 60s。适合等程序启动完成或对话框弹出，比自己反复 list_windows 省上下文。命中后返回窗口记录。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("title_contains"),
			mcp.WithString("title_exact"),
			mcp.WithString("process"),
			mcp.WithInteger("timeout_ms", mcp.Description("默认 10000，上限 60000")),
		),
		n.wrap("wait_for_window", n.toolWaitWindow),
	)

	n.addTool(
		mcp.NewTool("keep_awake",
			mcp.WithDescription("开启/关闭防止系统休眠与息屏（SetThreadExecutionState）。长时间自动化任务开始前打开，结束后关闭。注意：它防的是自动休眠，防不了人手动锁屏——锁屏后桌面进入安全桌面，依然既截不到图也注不进去。"),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithBoolean("enable", mcp.Description("true 开启，false 关闭"), mcp.Required()),
			mcp.WithBoolean("display", mcp.Description("是否连屏幕一起保持点亮，默认 true")),
		),
		n.wrap("keep_awake", n.toolKeepAwake),
	)
}

// prepared carries everything a write action needs after the safety gate.
type prepared struct {
	name     string
	info     winshot.ScreenInfo
	bounds   wininput.Bounds
	outcome  wininput.Outcome
	warnings []string
	started  time.Time
}

// begin is the single choke point for every state-changing tool: capability
// gate, confirmation, desktop-injectability, then the yield-and-wait loop.
func (n *Node) begin(ctx context.Context, name string, args callArgs) (*prepared, error) {
	if !n.gate.Allowed(name) {
		return nil, errDisabled(name)
	}
	if n.gate.NeedsConfirm(name) && !args.req.GetBool("confirm", false) {
		return nil, errNeedsConfirm(name, "该操作会改变被控机上窗口的状态")
	}

	info, err := winshot.Collect(n.dpiAwareness)
	if err != nil {
		return nil, fmt.Errorf("读取屏幕信息失败: %w", err)
	}
	ok, reason := info.Desktop.Injectable()
	if !ok {
		return nil, newToolError(reason, "被控机桌面当前不可注入（"+reason+"）", injectHint(reason))
	}

	force := args.req.GetBool("force", false)
	outcome, err := n.yielder.Acquire(ctx, force)
	if err != nil {
		return nil, n.translateYield(err)
	}

	p := &prepared{name: name, info: info, outcome: outcome, started: time.Now(),
		bounds: wininput.Bounds{
			X: info.Virtual.X, Y: info.Virtual.Y,
			W: info.Virtual.W, H: info.Virtual.H,
		}}
	if force {
		// force is the "urgent automation" escape hatch: bring the display back
		// if it had blanked, and say so in the response so a human reading the
		// audit log knows the agent deliberately took over.
		_ = wininput.WakeDisplay()
		p.warnings = append(p.warnings, "使用了 force，已跳过让位等待并尝试唤醒屏幕，可能打断被控机前的人")
	}
	if !n.keeper.State().Enabled {
		p.warnings = append(p.warnings,
			"被控机未开启 keep_awake，长时间任务可能因息屏/休眠而中断；需要时调 keep_awake(enable=true)")
	}
	return p, nil
}

func (n *Node) translateYield(err error) error {
	var blocked *wininput.DesktopBlockedError
	if errors.As(err, &blocked) {
		return newToolError(blocked.Reason, blocked.Error(), injectHint(blocked.Reason))
	}
	if errors.Is(err, wininput.ErrHumanActive) {
		return newToolError("human_active", err.Error(),
			fmt.Sprintf("被控机上有人正在操作，等了 %ds 仍不空闲。可以稍后重试，或带 force=true 抢占（会打断对方）",
				n.cfg.YieldMaxWait))
	}
	return fmt.Errorf("活跃度检测失败: %w", err)
}

func injectHint(reason string) string {
	switch reason {
	case "locked_or_secure_desktop":
		return "请用户解锁并回到桌面；UAC 提示只能由人点击，任何软件都绕不过安全桌面"
	case "wrong_session":
		return "本进程跑在别的会话里（服务/计划任务身份）。以登录用户身份重新启动它"
	case "console_disconnected":
		return "RDP 会话被断开或窗口最小化导致控制台脱离：保持远程桌面窗口打开"
	case "unknown_desktop":
		return "读不到输入桌面，可能以服务身份运行或被组策略限制"
	}
	return ""
}

// finish renders the one response shape every P1 tool uses.
func (p *prepared) finish(payload map[string]any) result {
	status := "ok"
	switch {
	case p.outcome.Forced:
		status = "forced_ok"
	case p.outcome.YieldedMS > 0:
		status = "yielded_then_ok"
	}
	out := map[string]any{
		"ok":       true,
		"status":   status,
		"action":   p.name,
		"result":   payload,
		"after":    p.afterState(),
		"warnings": p.warnings,
		"took_ms":  p.elapsedMS(),
	}
	if p.outcome.YieldedMS > 0 {
		out["yielded_ms"] = p.outcome.YieldedMS
	}
	return jsonResult(out)
}

func (p *prepared) elapsedMS() int64 {
	return time.Since(p.started).Milliseconds()
}

// afterState is the evidence half of the response: where the pointer ended up
// and which window owns the keyboard.
func (p *prepared) afterState() map[string]any {
	after := map[string]any{}
	if x, y, err := wininput.CursorPos(); err == nil {
		after["cursor"] = []int{x, y}
	}
	if info, ok := winwin.Foreground(); ok {
		after["foreground"] = info.Title
		after["foreground_hwnd"] = info.HWND
	}
	return after
}

func (n *Node) toolCursorPos(ctx context.Context, args callArgs) (result, error) {
	x, y, err := wininput.CursorPos()
	if err != nil {
		return result{}, err
	}
	info, err := winshot.Collect(n.dpiAwareness)
	if err != nil {
		return result{}, err
	}
	out := map[string]any{"ok": true, "x": x, "y": y, "virtual": info.Virtual}
	for _, m := range info.Monitors {
		if x >= m.X && x < m.X+m.Width && y >= m.Y && y < m.Y+m.Height {
			out["monitor"] = m.Index
			out["monitor_name"] = m.Name
			break
		}
	}
	if under, ok := winwin.WindowAt(x, y); ok {
		out["window"] = map[string]any{"title": under.Title, "hwnd": under.HWND, "process": under.Process}
	}
	return jsonResult(out), nil
}

func (n *Node) toolMoveMouse(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "move_mouse", args)
	if err != nil {
		return result{}, err
	}
	x, y := args.req.GetInt("x", 0), args.req.GetInt("y", 0)
	if err := wininput.MoveCursor(p.bounds, x, y); err != nil {
		return result{}, err
	}
	return p.finish(map[string]any{"x": x, "y": y}), nil
}

func (n *Node) toolClick(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "click", args)
	if err != nil {
		return result{}, err
	}
	_, hasX := args.req.GetArguments()["x"]
	_, hasY := args.req.GetArguments()["y"]
	x, y := args.req.GetInt("x", 0), args.req.GetInt("y", 0)
	if hasX != hasY {
		return result{}, errors.New("click 需要同时给出 x 和 y，或者都不给（原地点击）")
	}
	if !hasX {
		x, y, err = wininput.CursorPos()
		if err != nil {
			return result{}, err
		}
	}
	button := wininput.Button(strings.ToLower(args.req.GetString("button", "left")))
	dbl := args.req.GetBool("double", false)
	if err := wininput.Click(p.bounds, x, y, button, hasX, dbl); err != nil {
		return result{}, err
	}
	return p.finish(map[string]any{
		"x": x, "y": y, "button": string(button), "double": dbl, "moved": hasX,
	}), nil
}

func (n *Node) toolDrag(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "drag", args)
	if err != nil {
		return result{}, err
	}
	fromX, fromY := args.req.GetInt("from_x", 0), args.req.GetInt("from_y", 0)
	toX, toY := args.req.GetInt("to_x", 0), args.req.GetInt("to_y", 0)
	steps := args.req.GetInt("steps", 12)
	if err := wininput.Drag(p.bounds, fromX, fromY, toX, toY, steps); err != nil {
		return result{}, err
	}
	return p.finish(map[string]any{
		"from": []int{fromX, fromY}, "to": []int{toX, toY}, "steps": steps,
	}), nil
}

func (n *Node) toolScroll(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "scroll", args)
	if err != nil {
		return result{}, err
	}
	ticks := args.req.GetInt("ticks", 3)
	horizontal := args.req.GetBool("horizontal", false)
	moved := false
	if _, hasX := args.req.GetArguments()["x"]; hasX {
		x, y := args.req.GetInt("x", 0), args.req.GetInt("y", 0)
		if err := wininput.MoveCursor(p.bounds, x, y); err != nil {
			return result{}, err
		}
		moved = true
	}
	if err := wininput.Scroll(ticks, horizontal); err != nil {
		return result{}, err
	}
	return p.finish(map[string]any{"ticks": ticks, "horizontal": horizontal, "moved_first": moved}), nil
}

// expectFocus refuses an injection that would land in whatever happens to be in
// the foreground. Keys and clicks always go to the focused window, not to the
// hwnd an agent mentioned earlier — that's how a type_text ended up inside
// someone's unsaved document.
func (p *prepared) expectFocus(args callArgs) error {
	wantHWND := hwndArg(args.req, "expect_hwnd")
	wantTitle := strings.TrimSpace(args.req.GetString("expect_title", ""))
	if wantHWND == "" && wantTitle == "" {
		return nil
	}
	// Parse the argument before touching the desktop: a malformed handle is the
	// caller's mistake and must be reported as such even when no window is up.
	var want uint64
	if wantHWND != "" {
		h, err := winwin.ParseHWND(wantHWND)
		if err != nil {
			return newToolError("bad_hwnd", err.Error(), "hwnd 用 list_windows 返回的十进制数字")
		}
		want = uint64(h)
	}
	info, ok := winwin.Foreground()
	if !ok {
		return newToolError("no_foreground", "读不到当前前台窗口，没法核对注入目标",
			"重试一次；持续读不到说明桌面状态异常（锁屏或会话不对），需要人工处理")
	}
	mismatch := ""
	if wantHWND != "" && want != info.HWND {
		mismatch = fmt.Sprintf("expect_hwnd=%d 但前台是 %q(%d)", want, info.Title, info.HWND)
	}
	if mismatch == "" && wantTitle != "" &&
		!strings.Contains(strings.ToLower(info.Title), strings.ToLower(wantTitle)) {
		mismatch = fmt.Sprintf("expect_title=%q 但前台是 %q", wantTitle, info.Title)
	}
	if mismatch != "" {
		return newToolError("focus_mismatch", "注入目标对不上："+mismatch,
			"键鼠只会落到当前前台窗口，不跟着 hwnd 参数走。先 activate_window，再看 after.foreground 确认是目标窗口")
	}
	return nil
}

func (n *Node) toolPressKeys(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "press_keys", args)
	if err != nil {
		return result{}, err
	}
	if err := p.expectFocus(args); err != nil {
		return result{}, err
	}
	spec := strings.TrimSpace(args.req.GetString("combo", ""))
	keys, err := wininput.ParseCombo(spec)
	if err != nil {
		return result{}, newToolError("bad_combo", err.Error(),
			"多个键用 + 连接（ctrl+c、alt+f4），单个键直接写名字")
	}
	if isSecureAttention(keys) {
		return result{}, newToolError("secure_attention_sequence",
			fmt.Sprintf("%s 是 Windows 安全注意序列，用户态程序无法合成", spec),
			"这类按键只能由真人按下；要锁屏请让人按 Win+L，或使用带驱动的 KVM")
	}
	count := args.req.GetInt("count", 1)
	if count < 1 {
		count = 1
	}
	if count > 100 {
		count = 100
	}
	gap := time.Duration(args.req.GetInt("interval_ms", 40)) * time.Millisecond
	for i := 0; i < count; i++ {
		if len(keys) == 1 {
			err = wininput.TapKeys(keys)
		} else {
			err = wininput.PressCombo(keys)
		}
		if err != nil {
			return result{}, err
		}
		if i < count-1 && gap > 0 {
			time.Sleep(gap)
		}
	}
	payload := map[string]any{"combo": spec, "count": count, "keys": keyNames(keys)}
	if fg, ok := winwin.Foreground(); ok {
		payload["target_window"] = fg.Title
		payload["target_hwnd"] = fg.HWND
	}
	return p.finish(payload), nil
}

func keyNames(keys []wininput.Key) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k.Name)
	}
	return out
}

// isSecureAttention detects ctrl+alt+delete: SendInput cannot produce the
// secure attention sequence, so claiming success would be a lie an agent acts on.
func isSecureAttention(keys []wininput.Key) bool {
	seen := map[string]bool{}
	for _, k := range keys {
		switch k.Name {
		case "ctrl", "control":
			seen["ctrl"] = true
		case "alt", "menu", "altgr", "ralt":
			seen["alt"] = true
		case "delete", "del":
			seen["delete"] = true
		}
	}
	return seen["ctrl"] && seen["alt"] && seen["delete"]
}

func (n *Node) toolTypeText(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "type_text", args)
	if err != nil {
		return result{}, err
	}
	if err := p.expectFocus(args); err != nil {
		return result{}, err
	}
	text := args.req.GetString("text", "")
	if text == "" {
		return result{}, errors.New("text 为空")
	}
	mode := strings.ToLower(args.req.GetString("mode", "auto"))
	payload := map[string]any{"mode": mode}

	switch mode {
	case "unicode":
		sent, err := wininput.TypeUnicode(text)
		if err != nil {
			return result{}, err
		}
		payload["chars_sent"] = sent
	case "clipboard":
		if err := n.typeViaClipboard(text, payload); err != nil {
			return result{}, err
		}
	case "auto":
		sent, uErr := wininput.TypeUnicode(text)
		if uErr != nil {
			if cErr := n.typeViaClipboard(text, payload); cErr != nil {
				return result{}, fmt.Errorf("unicode 注入失败(%v)，剪贴板兜底也失败: %w", uErr, cErr)
			}
			payload["mode"] = "clipboard"
			break
		}
		payload["chars_sent"] = sent
		payload["mode"] = "unicode"
	default:
		return result{}, fmt.Errorf("未知 mode %q（可用 auto/unicode/clipboard）", mode)
	}

	if args.req.GetBool("press_enter", false) {
		enter, _ := wininput.Lookup("enter")
		if err := wininput.TapKeys([]wininput.Key{enter}); err != nil {
			return result{}, err
		}
		payload["press_enter"] = true
	}
	if fg, ok := winwin.Foreground(); ok {
		payload["target_window"] = fg.Title
		payload["target_hwnd"] = fg.HWND
	}
	return p.finish(payload), nil
}

// typeViaClipboard is the fallback for controls that ignore VK_PACKET. The
// backup happens first, so a failure never leaves the user's clipboard holding
// the agent's text.
// pasteSettle 给目标应用把剪贴板读走的时间，再把用户原来的内容放回去。
// 还原太早会被抢：实测目标应用贴出来的是用户自己剪贴板里的 805 个字符，不是我们要打的字。
const pasteSettle = 250 * time.Millisecond

func (n *Node) typeViaClipboard(text string, payload map[string]any) error {
	ticket, err := wininput.BeginClipboardPaste(text)
	if err != nil {
		return err
	}
	ctrl, _ := wininput.Lookup("ctrl")
	v, _ := wininput.Lookup("v")
	pasteErr := wininput.PressCombo([]wininput.Key{ctrl, v})
	time.Sleep(pasteSettle)
	res := ticket.Restore()

	payload["chars_sent"] = len([]rune(text))
	payload["clipboard_restored"] = res.Restored
	if res.Note != "" {
		payload["clipboard_note"] = res.Note
	}
	if !res.Restored {
		payload["warning"] = "剪贴板未能还原，请告知用户手动检查"
	}
	return pasteErr
}

func (n *Node) toolListWindows(ctx context.Context, args callArgs) (result, error) {
	list, err := winwin.List()
	if err != nil {
		return result{}, err
	}
	titleContains := strings.ToLower(args.req.GetString("title_contains", ""))
	process := strings.ToLower(strings.TrimSuffix(args.req.GetString("process", ""), ".exe"))

	filtered := make([]winwin.Info, 0, len(list))
	for _, w := range list {
		if titleContains != "" && !strings.Contains(strings.ToLower(w.Title), titleContains) {
			continue
		}
		if process != "" && strings.TrimSuffix(strings.ToLower(w.Process), ".exe") != process {
			continue
		}
		filtered = append(filtered, w)
	}
	out := map[string]any{
		"ok":      true,
		"count":   len(filtered),
		"windows": filtered,
		"total":   len(list),
	}
	info, err := winshot.Collect(n.dpiAwareness)
	if err == nil {
		if w := n.desktopWarnings(info, nil); len(w) > 0 {
			out["warnings"] = w
		}
	}
	return jsonResult(out), nil
}

func (n *Node) toolActivateWindow(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "activate_window", args)
	if err != nil {
		return result{}, err
	}
	h, err := winwin.ParseHWND(hwndArg(args.req, "hwnd"))
	if err != nil {
		return result{}, err
	}
	// Activate() reports "not foreground" for a dead handle too, which the agent
	// would read as a foreground-lock problem and retry forever.
	if !winwin.Alive(h) {
		return result{}, newToolError("window_not_found",
			fmt.Sprintf("句柄 %d 已经不是一个窗口", uint64(h)),
			"窗口可能已关闭；先 list_windows 取一个当前句柄")
	}
	before, _ := winwin.Foreground()
	foreground, ok := winwin.Activate(h)
	payload := map[string]any{"hwnd": uint64(h), "activated": ok}
	if !ok {
		payload["reason"] = "not_foreground"
		payload["hint"] = fmt.Sprintf("前台仍是 %q：Windows 的前台锁可能拒绝后台进程抢焦点，或该窗口属于更高完整性级别", foreground)
		p.warnings = append(p.warnings,
			fmt.Sprintf("窗口未真正取得焦点，键鼠会落到 %q；先让当前前台应用退下或请人工点一下目标窗口", foreground))
	}
	if before.Title != "" {
		payload["foreground_before"] = before.Title
	}
	return p.finish(payload), nil
}

func (n *Node) toolCloseWindow(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "close_window", args)
	if err != nil {
		return result{}, err
	}
	h, err := winwin.ParseHWND(hwndArg(args.req, "hwnd"))
	if err != nil {
		return result{}, err
	}
	info, found := winwin.ByHWND(h)
	if !found {
		return result{}, newToolError("window_not_found",
			fmt.Sprintf("句柄 %d 不在当前可见窗口列表里", uint64(h)),
			"先用 list_windows 取一个当前句柄")
	}
	if err := winwin.Close(h); err != nil {
		return result{}, err
	}
	time.Sleep(400 * time.Millisecond)
	alive := winwin.Alive(h)
	_, stillListed := winwin.ByHWND(h)
	payload := map[string]any{
		"hwnd":            uint64(h),
		"title":           info.Title,
		"still_alive":     alive,
		"still_on_screen": stillListed,
	}
	if alive {
		payload["note"] = "程序拦截了 WM_CLOSE（常见于未保存提示框），可能需要人在弹出的对话框里选择，或改用窗口内的按钮点击"
	}
	return p.finish(payload), nil
}

func (n *Node) toolMoveWindow(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "move_window", args)
	if err != nil {
		return result{}, err
	}
	h, err := winwin.ParseHWND(hwndArg(args.req, "hwnd"))
	if err != nil {
		return result{}, err
	}
	r := winshot.Rect{
		X: args.req.GetInt("x", 0),
		Y: args.req.GetInt("y", 0),
		W: args.req.GetInt("width", 0),
		H: args.req.GetInt("height", 0),
	}
	got, err := winwin.Move(h, r)
	if err != nil {
		return result{}, err
	}
	return p.finish(map[string]any{"hwnd": uint64(h), "rect": got, "requested": r}), nil
}

func (n *Node) toolShowWindow(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "show_window", args)
	if err != nil {
		return result{}, err
	}
	h, err := winwin.ParseHWND(hwndArg(args.req, "hwnd"))
	if err != nil {
		return result{}, err
	}
	action := args.req.GetString("action", "")
	if err := winwin.Show(h, action); err != nil {
		return result{}, err
	}
	info, ok := winwin.ByHWND(h)
	payload := map[string]any{"hwnd": uint64(h), "action": action}
	if ok {
		payload["rect"] = info.Rect
		payload["is_minimized"] = info.Minimized
		payload["is_foreground"] = info.Foreground
	} else {
		payload["gone_from_screen"] = true
	}
	return p.finish(payload), nil
}

func (n *Node) toolWaitWindow(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("wait_for_window") {
		return result{}, errDisabled("wait_for_window")
	}
	w := winwin.Want{
		TitleContains: args.req.GetString("title_contains", ""),
		TitleExact:    args.req.GetString("title_exact", ""),
		Process:       args.req.GetString("process", ""),
	}
	timeout := time.Duration(args.req.GetInt("timeout_ms", 10000)) * time.Millisecond
	found, err := winwin.WaitFor(ctx, w, timeout)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return result{}, err
		}
		return result{}, newToolError("window_not_found", err.Error(),
			"确认标题/进程名写对，或先 list_windows 看看实际有什么")
	}
	return jsonResult(map[string]any{"ok": true, "status": "found", "action": "wait_for_window",
		"window": found}), nil
}

func (n *Node) toolKeepAwake(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("keep_awake") {
		return result{}, errDisabled("keep_awake")
	}
	enable := args.req.GetBool("enable", false)
	display := args.req.GetBool("display", true)
	st := n.keeper.Set(enable, display)
	out := map[string]any{
		"ok":       true,
		"status":   map[bool]string{true: "enabled", false: "disabled"}[st.Enabled],
		"action":   "keep_awake",
		"state":    st,
		"warnings": []string{},
	}
	if enable && !st.Enabled {
		out["ok"] = false
		out["status"] = "failed"
		out["reason"] = "execution_state_refused"
		out["hint"] = "系统拒绝了保持唤醒的请求（可能被组策略限制）"
	}
	if st.Enabled {
		out["note"] = "只防自动休眠/息屏；用户按 Win+L 之后桌面仍会进入安全桌面，那时依然不可注入"
	}
	return jsonResult(out), nil
}
