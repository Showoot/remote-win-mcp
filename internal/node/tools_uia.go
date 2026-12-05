package node

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"remote-win-mcp/internal/wininput"
	"remote-win-mcp/internal/winui"
	"remote-win-mcp/internal/winwin"
)

// registerUITools exposes the P3 surface: UI Automation's view of a window.
// Against a screenshot this is both cheaper and more reliable — an element
// reports its own role, name, rectangle and supported actions, so the agent stops
// guessing coordinates from pixels.
func (n *Node) registerUITools() {
	n.addTool(
		mcp.NewTool("get_ui_tree",
			mcp.WithDescription("读取窗口的控件树，返回扁平行：短 id、role、name、automation_id、rect、enabled、offscreen、支持的 actions。想操作界面上的东西先试这个，比截图+猜坐标准得多。id 在服务端缓存（--uia-cache-ttl-min 分钟），后续 click_element/set_element_value/element_action 直接引用。hwnd 必填；服务端开了 --uia-desktop-root 才可以写 desktop 遍历整个桌面。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("hwnd", mcp.Description("list_windows 返回的十进制句柄，或 desktop")),
			mcp.WithString("role", mcp.Description("控件类型过滤：button/edit/text/combobox/listitem/checkbox/menuitem/tabitem…")),
			mcp.WithString("name_contains", mcp.Description("Name 子串，不区分大小写。只认子串，别写 *.log 这种通配（文件过滤是 list_dir 的 pattern，它才支持 glob）")),
			mcp.WithString("automation_id", mcp.Description("AutomationId 精确匹配，很多应用里比 Name 稳定")),
			mcp.WithString("class_contains", mcp.Description("类名子串，如 Edit、Button、Chrome_RenderWidgetHostHWND")),
			mcp.WithBoolean("interactive_only", mcp.Description("只要可操作的元素：有控制模式、可聚焦，或 edit/combobox")),
			mcp.WithBoolean("include_offscreen", mcp.Description("带上不可见/滚出视口的元素，默认 false")),
			mcp.WithInteger("max_depth", mcp.Description("遍历深度上限，省略用服务端 --uia-max-depth")),
			mcp.WithInteger("max_nodes", mcp.Description("本次最多打开多少元素，超过服务端上限会被夹住")),
		),
		n.wrap("get_ui_tree", n.toolUITree),
	)

	n.addTool(
		mcp.NewTool("find_elements",
			mcp.WithDescription("按条件找控件，只返回命中行（不含父级链），比 get_ui_tree 省上下文。命中给的 id 直接用于后续动作。matched=0 时会附上该窗口里一部分真实元素名，先看看那个再换过滤条件，别连着盲试。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("hwnd", mcp.Description("list_windows 的句柄，或 desktop（需服务端开 --uia-desktop-root）")),
			mcp.WithString("role"),
			mcp.WithString("name_contains"),
			mcp.WithString("automation_id"),
			mcp.WithString("class_contains"),
			mcp.WithBoolean("interactive_only"),
			mcp.WithBoolean("include_offscreen"),
			mcp.WithInteger("limit", mcp.Description("最多返回多少个命中，默认 60")),
			mcp.WithInteger("max_depth"),
			mcp.WithInteger("max_nodes"),
		),
		n.wrap("find_elements", n.toolFindElements),
	)

	n.addTool(
		mcp.NewTool("element_info",
			mcp.WithDescription("按 id 重读一个控件的当前状态：name/value/rect/toggle/expand/enabled/actions。动作之后用它核对有没有真的生效，比再截一张图便宜。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("id", mcp.Description("get_ui_tree/find_elements 返回的 id"), mcp.Required()),
		),
		n.wrap("element_info", n.toolElementInfo),
	)

	n.addTool(
		mcp.NewTool("click_element",
			mcp.WithDescription("点击控件。优先用 UIA 的 Invoke/Toggle/Expand/Select 控制模式：不需要窗口在前台，也不移动鼠标，比按截图坐标点可靠。控件不提供任何可用模式时才返回坐标并补一次真实鼠标点击——这时目标窗口要先 activate_window，否则键鼠打进别的前台窗口。返回的 via 说明这次是走模式还是走坐标。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithString("id", mcp.Required()),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接操作")),
		),
		n.wrap("click_element", n.toolClickElement),
	)

	n.addTool(
		mcp.NewTool("set_element_value",
			mcp.WithDescription("把文本写进控件（ValuePattern.SetValue）：编辑框、地址栏这类最省事，不需要先聚焦、不占剪贴板、也不受输入法影响。控件只读或 SetValue 被忽略时改用 type_text。写完返回的 after.value 是重新读回来的真实内容。"),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithString("id", mcp.Required()),
			mcp.WithString("text", mcp.Description("要写入的文本"), mcp.Required()),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接写")),
		),
		n.wrap("set_element_value", n.toolSetValue),
	)

	n.addTool(
		mcp.NewTool("element_action",
			mcp.WithDescription("对控件调用具体控制模式：invoke/toggle/expand/collapse/select/focus/scroll_into_view/set_value。click_element 是它的常用组合，需要明确语义（比如把下拉展开但不选择、把复选框取消勾选）时用这个。before/after 会列出状态变化。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithString("id", mcp.Required()),
			mcp.WithString("action", mcp.Enum(winui.ActionNames...), mcp.Required()),
			mcp.WithString("text", mcp.Description("set_value 要写的文本")),
			mcp.WithBoolean("force", mcp.Description("真人正在用时不等待直接操作")),
		),
		n.wrap("element_action", n.toolElementAction),
	)

	n.addTool(
		mcp.NewTool("wait_for_element",
			mcp.WithDescription("等某个控件出现（界面切换、加载完成、弹窗出来）。用 find_elements 的过滤条件，命中立刻返回那几行；超时报 element_not_found。比循环截图快，也不会看错状态。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("hwnd", mcp.Description("在哪个窗口里等；省略或写 desktop 需要服务端开 --uia-desktop-root")),
			mcp.WithString("role"),
			mcp.WithString("name_contains"),
			mcp.WithString("automation_id"),
			mcp.WithString("class_contains"),
			mcp.WithBoolean("interactive_only"),
			mcp.WithInteger("timeout_ms", mcp.Description("最长等多久，默认 10000")),
			mcp.WithInteger("interval_ms", mcp.Description("两次读取的间隔，默认 400")),
		),
		n.wrap("wait_for_element", n.toolWaitElement),
	)
}

// uiRoot resolves the hwnd argument. 0 means "the whole desktop", which is only
// reachable when the operator opened it up.
func (n *Node) uiRoot(req mcp.CallToolRequest) (uintptr, error) {
	raw := hwndArg(req, "hwnd")
	if raw == "" || strings.EqualFold(raw, "desktop") {
		if !n.cfg.UIDesktopRoot {
			return 0, newToolError("bad_hwnd",
				"hwnd 不能省略：本机未开启整桌面遍历",
				"先 list_windows 拿目标窗口句柄；确实要遍历整个桌面就让操作员带 --uia-desktop-root 重启")
		}
		return 0, nil
	}
	h, err := winwin.ParseHWND(raw)
	if err != nil {
		return 0, newToolError("bad_hwnd", err.Error(),
			"hwnd 用 list_windows 返回的十进制数，或者写 desktop（需服务端开 --uia-desktop-root）")
	}
	// ElementFromHandle happily builds a stale wrapper for a window that already
	// closed, so say so here rather than returning an empty tree. Same word the
	// window tools use (0.1.8): one handle-is-dead reason, one branch for the agent.
	if !winwin.Alive(h) {
		return 0, newToolError("window_not_found", fmt.Sprintf("句柄 %d 的窗口已经不存在", h),
			"窗口可能自己关了或被替换：重新 list_windows / wait_for_window")
	}
	return uintptr(h), nil
}

func (n *Node) uiFilter(req mcp.CallToolRequest) (winui.Filter, error) {
	f := winui.Filter{
		NameContains:     strings.TrimSpace(req.GetString("name_contains", "")),
		AutomationID:     strings.TrimSpace(req.GetString("automation_id", "")),
		ClassContains:    strings.TrimSpace(req.GetString("class_contains", "")),
		InteractiveOnly:  req.GetBool("interactive_only", false),
		IncludeOffscreen: req.GetBool("include_offscreen", false),
		MaxDepth:         req.GetInt("max_depth", 0),
		MaxNodes:         req.GetInt("max_nodes", 0),
	}
	role := strings.TrimSpace(req.GetString("role", ""))
	if role != "" {
		f.Role = winui.NormalizeRole(role)
		if f.Role == "" {
			return f, newToolError("bad_role", fmt.Sprintf("不认识的控制类型 %q", role),
				"用 UIA 的短名：button/edit/text/checkbox/combobox/listitem/menuitem/tabitem/treeitem/window/pane")
		}
	}
	return f, nil
}

// uiID reads the element handle argument. A malformed id is a client mistake, not
// a cache miss, and the two need different replies.
func uiID(req mcp.CallToolRequest) (string, error) {
	id := strings.TrimSpace(req.GetString("id", ""))
	if id == "" {
		return "", newToolError("bad_id", "缺少 id 参数", "先 get_ui_tree 或 find_elements 拿到元素 id")
	}
	return id, nil
}

// translateUI maps winui's error types onto the machine-readable reason field the
// rest of this server uses, so an agent branches on reason instead of reading
// Chinese prose.
func translateUI(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, context.Canceled):
		return newToolError("canceled", "调用方取消了请求", "确认 MCP 客户端超时够长（建议 30s 以上）")
	case errors.Is(err, winui.ErrClosed):
		return newToolError("uia_closed", "UIA 服务已关闭", "服务端正在退出，稍后重试")
	}
	var e *winui.NotFoundError
	if errors.As(err, &e) {
		return newToolError("element_not_found", e.Error(),
			"元素 id 只在这一轮快照后有效期内可用：重新 get_ui_tree 取新的 id")
	}
	var s *winui.StaleError
	if errors.As(err, &s) {
		return newToolError("element_stale", s.Error(),
			"界面已经变了：重新 get_ui_tree/find_elements 再操作，不要复用旧 id")
	}
	var u *winui.UnsupportedError
	if errors.As(err, &u) {
		return newToolError("pattern_unsupported", u.Error(),
			fmt.Sprintf("这个元素是 %s，支持的动作: %s；什么都不支持就改用 click 坐标或 type_text",
				u.Role, strings.Join(u.Supported, ", ")))
	}
	var d *winui.DesktopNotAllowedError
	if errors.As(err, &d) {
		return newToolError("desktop_root_disabled", d.Error(),
			"整桌面遍历没开：传具体窗口的 hwnd，或让操作员带 --uia-desktop-root 重启")
	}
	var b *winui.BusyError
	if errors.As(err, &b) {
		return newToolError("uia_busy", b.Error(),
			"上一次 UIA 调用还占着工作线程（控件树很深或某个应用响应慢），稍后重试或缩小 max_nodes")
	}
	return err
}

func (n *Node) toolUITree(ctx context.Context, args callArgs) (result, error) {
	name := "get_ui_tree"
	if !n.gate.Allowed(name) {
		return result{}, errDisabled(name)
	}
	hwnd, err := n.uiRoot(args.req)
	if err != nil {
		return result{}, err
	}
	f, err := n.uiFilter(args.req)
	if err != nil {
		return result{}, err
	}
	snap, err := n.ui.Snapshot(ctx, hwnd, f, true)
	if err != nil {
		return result{}, translateUI(err)
	}
	return n.snapshotResult(name, snap), nil
}

func (n *Node) toolFindElements(ctx context.Context, args callArgs) (result, error) {
	name := "find_elements"
	if !n.gate.Allowed(name) {
		return result{}, errDisabled(name)
	}
	hwnd, err := n.uiRoot(args.req)
	if err != nil {
		return result{}, err
	}
	f, err := n.uiFilter(args.req)
	if err != nil {
		return result{}, err
	}
	snap, err := n.ui.Search(ctx, hwnd, f)
	if err != nil {
		return result{}, translateUI(err)
	}
	body := n.snapshotBody(name, snap)
	limit := args.req.GetInt("limit", 60)
	if limit > 0 && len(snap.Nodes) > limit {
		body["nodes"] = snap.Nodes[:limit]
		body["returned"] = limit
		body["limit"] = limit
		body["note"] = fmt.Sprintf("命中 %d 个，只回前 %d 个：把 role/name_contains 写窄一点，或带更大的 limit", snap.Matched, limit)
	}
	if snap.Matched == 0 {
		// A miss is the moment an agent starts guessing filters. Showing a sample of
		// what the window really holds costs one extra bounded walk and ends it.
		if sample := n.uiSample(ctx, hwnd); len(sample) > 0 {
			body["sample_in_window"] = sample
			body["note"] = "没找到符合条件的元素。sample_in_window 是这个窗口里实际可读到的可操作元素，照着它改过滤条件，或者用 get_ui_tree 看整棵树"
		}
	}
	return jsonResult(body), nil
}

// uiSample walks the same root with no filter and returns a short list of what is
// actually there.
func (n *Node) uiSample(ctx context.Context, hwnd uintptr) []map[string]any {
	snap, err := n.ui.Search(ctx, hwnd, winui.Filter{InteractiveOnly: true, MaxNodes: 120})
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, nd := range snap.Nodes {
		if nd.Name == "" && nd.AutomationID == "" {
			continue
		}
		out = append(out, map[string]any{"role": nd.Role, "name": nd.Name, "automation_id": nd.AutomationID})
		if len(out) >= 12 {
			break
		}
	}
	return out
}

func (n *Node) snapshotResult(action string, snap *winui.Snapshot) result {
	return jsonResult(n.snapshotBody(action, snap))
}

// snapshotBody is the one shape every tree read returns: the accounting first so
// an agent can tell a complete read from a truncated one before it looks at any
// node.
func (n *Node) snapshotBody(action string, snap *winui.Snapshot) map[string]any {
	out := map[string]any{
		"ok":        true,
		"status":    "ok",
		"action":    action,
		"snapshot":  snap.ID,
		"root":      snap.Root,
		"visited":   snap.Visited,
		"matched":   snap.Matched,
		"returned":  len(snap.Nodes),
		"dropped":   snap.Skipped,
		"took_ms":   snap.TookMS,
		"id_ttl":    n.cfg.UICacheTTLMin,
		"nodes":     snap.Nodes,
		"next_step": "用 id 调 click_element / set_element_value / element_action；动作后用 element_info 核对",
	}
	if snap.Truncated != "" {
		out["truncated"] = snap.Truncated
		out["note"] = snap.Note
	}
	if len(snap.Nodes) == 0 {
		// Measured on WinForms: minimising a window does *not* reliably mark its
		// children offscreen (the form itself is the only row that flips), so the
		// note must not tell the agent "minimised means all offscreen".
		out["note"] = "这个根里没读到符合条件的元素。先把过滤放宽一次（去掉 role/name_contains、带 include_offscreen=true）再判断；" +
			"过滤之后才有命中说明是条件写窄了，仍为空就是该应用的 provider 没把这些元素暴露出来，改用 screenshot + click 坐标"
		delete(out, "next_step")
	}
	return out
}

func (n *Node) toolElementInfo(ctx context.Context, args callArgs) (result, error) {
	name := "element_info"
	if !n.gate.Allowed(name) {
		return result{}, errDisabled(name)
	}
	id, err := uiID(args.req)
	if err != nil {
		return result{}, err
	}
	node, err := n.ui.Info(ctx, id)
	if err != nil {
		return result{}, translateUI(err)
	}
	return jsonResult(map[string]any{
		"ok": true, "status": "ok", "action": name, "element": node,
	}), nil
}

func (n *Node) toolClickElement(ctx context.Context, args callArgs) (result, error) {
	const name = "click_element"
	// begin() is the same choke point the P1 input tools use: capability gate,
	// confirmation, desktop state, then the yield-and-wait loop. UIA actions change
	// what the human in front of the machine sees, so they wait too.
	p, err := n.begin(ctx, name, args)
	if err != nil {
		return result{}, err
	}
	id, err := uiID(args.req)
	if err != nil {
		return result{}, err
	}
	out, err := n.ui.Click(ctx, id)
	if err != nil {
		return result{}, translateUI(err)
	}

	payload := map[string]any{"element": out, "id": id}
	switch out.Via {
	case winui.ViaClickable, winui.ViaCenter:
		if err := n.physicalClick(p, out, payload); err != nil {
			return result{}, err
		}
	default:
		p.warnings = append(p.warnings,
			"走的是 UIA 控制模式：没有移动鼠标也没切前台，界面若没变化就说明该应用忽略了这个模式，改用坐标点击")
	}
	return p.finish(payload), nil
}

// physicalClick covers the case where UI Automation could name the element but
// not drive it: send a real click at the coordinate it reported.
func (n *Node) physicalClick(p *prepared, out *winui.Outcome, payload map[string]any) error {
	x, y := out.X, out.Y
	payload["clicked_at"] = []int{x, y}
	if under, ok := winwin.WindowAt(x, y); ok {
		payload["window_at_point"] = map[string]any{"title": under.Title, "hwnd": under.HWND, "process": under.Process}
		if out.After.HWND != 0 && under.HWND != uint64(out.After.HWND) {
			payload["element_hwnd"] = out.After.HWND
			p.warnings = append(p.warnings, fmt.Sprintf(
				"该坐标处的最上层窗口是 %q，不是目标控件自己的句柄 %d：可能被遮挡，先 activate_window 再点",
				under.Title, out.After.HWND))
		}
	}
	if err := wininput.Click(p.bounds, x, y, wininput.Left, true, false); err != nil {
		return err
	}
	payload["mouse"] = "sendinput_left"
	return nil
}

func (n *Node) toolSetValue(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "set_element_value", args)
	if err != nil {
		return result{}, err
	}
	id, err := uiID(args.req)
	if err != nil {
		return result{}, err
	}
	text, ok := args.req.GetArguments()["text"].(string)
	if !ok {
		return result{}, newToolError("bad_text", "text 必须是字符串", "set_element_value 需要带 text 参数（可以是空串用来清空）")
	}
	out, err := n.ui.Act(ctx, id, winui.ActionSetValue, text)
	if err != nil {
		return result{}, translateUI(err)
	}
	return p.finish(map[string]any{"element": out, "id": id, "requested_text_bytes": len(text)}), nil
}

func (n *Node) toolElementAction(ctx context.Context, args callArgs) (result, error) {
	p, err := n.begin(ctx, "element_action", args)
	if err != nil {
		return result{}, err
	}
	id, err := uiID(args.req)
	if err != nil {
		return result{}, err
	}
	action := winui.NormalizeAction(args.req.GetString("action", ""))
	if action == "" {
		return result{}, newToolError("bad_action",
			fmt.Sprintf("未知的 action %q", args.req.GetString("action", "")),
			"可用: "+strings.Join(winui.ActionNames, ", "))
	}
	text, _ := args.req.GetArguments()["text"].(string)
	out, err := n.ui.Act(ctx, id, action, text)
	if err != nil {
		return result{}, translateUI(err)
	}
	payload := map[string]any{"element": out, "id": id}
	if action == winui.ActionFocus {
		payload["note"] = "SetFocus 只把键盘焦点给这个控件，不会把窗口带到前台：要往它打字还得先 activate_window"
	}
	return p.finish(payload), nil
}

func (n *Node) toolWaitElement(ctx context.Context, args callArgs) (result, error) {
	const name = "wait_for_element"
	if !n.gate.Allowed(name) {
		return result{}, errDisabled(name)
	}
	hwnd, err := n.uiRoot(args.req)
	if err != nil {
		return result{}, err
	}
	f, err := n.uiFilter(args.req)
	if err != nil {
		return result{}, err
	}
	timeout := time.Duration(args.req.GetInt("timeout_ms", 10000)) * time.Millisecond
	interval := time.Duration(args.req.GetInt("interval_ms", 400)) * time.Millisecond
	if interval <= 0 {
		interval = 400 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	started := time.Now()
	var lastErr error
	for {
		snap, err := n.ui.Search(ctx, hwnd, f)
		if err != nil {
			// A tree that fails to read once (the app was mid-repaint) should not
			// abort a wait the agent asked for.
			lastErr = err
		} else if len(snap.Nodes) > 0 {
			return jsonResult(map[string]any{
				"ok": true, "status": "found", "action": name,
				"waited_ms": time.Since(started).Milliseconds(),
				"snapshot":  snap.ID, "root": snap.Root, "nodes": snap.Nodes,
				"matched": snap.Matched, "visited": snap.Visited,
			}), nil
		} else {
			lastErr = nil
		}
		if !time.Now().Before(deadline) {
			msg := fmt.Sprintf("等了 %dms 没等到符合条件的元素", int(timeout/time.Millisecond))
			hint := "窗口可能已经变了：list_windows 看看现在有什么，或者放宽 role/name_contains"
			if lastErr != nil {
				msg += "；期间读取控件树失败: " + lastErr.Error()
				hint = "该应用的 UIA provider 可能不支持被遍历（部分反自动化软件会拒绝），改用 screenshot + click 坐标"
			}
			return result{}, newToolError("element_not_found", msg, hint)
		}
		if err := ctx.Err(); err != nil {
			return result{}, newToolError("canceled", "等待期间调用方取消了请求",
				"MCP 客户端超时短于 timeout_ms，调大客户端超时或减小 timeout_ms")
		}
		time.Sleep(interval)
	}
}
