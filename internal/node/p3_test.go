package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"remote-win-mcp/internal/winui"
)

// uiToolNames is the whole P3 surface. Listing it once means a new UIA tool
// cannot slip past the gate tests.
var uiToolNames = []string{
	"get_ui_tree", "find_elements", "element_info",
	"click_element", "set_element_value", "element_action", "wait_for_element",
}

func p3Node(t *testing.T, enable, confirm []string, mutate func(*Config)) *Node {
	t.Helper()
	cfg := p2Config(t, enable, confirm)
	if mutate != nil {
		mutate(cfg)
	}
	n, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = n.audit.Close(); n.jobs.Close(); n.ui.Close() })
	return n
}

// uiHandlers maps each P3 tool onto its handler so the gate tests can loop over
// all of them.
func uiHandlers(n *Node) map[string]func(context.Context, callArgs) (result, error) {
	return map[string]func(context.Context, callArgs) (result, error){
		"get_ui_tree":       n.toolUITree,
		"find_elements":     n.toolFindElements,
		"element_info":      n.toolElementInfo,
		"click_element":     n.toolClickElement,
		"set_element_value": n.toolSetValue,
		"element_action":    n.toolElementAction,
		"wait_for_element":  n.toolWaitElement,
	}
}

// everyArg carries id/hwnd/action/text so a handler can only fail on the gate,
// never on a missing parameter.
var everyArg = map[string]any{
	"hwnd":   "1",
	"id":     "e0000000",
	"action": "invoke",
	"text":   "x",
}

func TestUIGroupOffRefusesEveryUIATool(t *testing.T) {
	n := p3Node(t, []string{"screen", "input", "window", "power"}, nil, nil)
	for name, fn := range uiHandlers(n) {
		_, err := fn(context.Background(), callArgs{req: argReq(everyArg)})
		te, ok := asToolError(err)
		if !ok || te.Reason != "capability_disabled" {
			t.Errorf("%s: 未开 uia 时必须拒绝，得到 %v", name, err)
			continue
		}
		if !strings.Contains(te.Hint, "--enable uia") {
			t.Errorf("%s: 提示要写出开法: %q", name, te.Hint)
		}
	}
	joined := strings.Join(n.gate.AvailableTools(), ",")
	for _, name := range uiToolNames {
		if strings.Contains(joined, name) {
			t.Errorf("未启用的 uia 工具不该出现在 health.capabilities: %s", name)
		}
	}
	known := strings.Join(KnownGroups(), ",")
	if !strings.Contains(known, "uia") {
		t.Fatalf("KnownGroups 缺 uia，--enable uia 会被当成拼错: %s", known)
	}
}

// Disabled tools must stay in tools/list: an agent that cannot see click_element
// has nothing to ask the operator to enable. The schema is also the only place the
// id/hwnd contract is written down, so it has to survive the gate too.
func TestDisabledUIToolsStayVisible(t *testing.T) {
	n := p3Node(t, []string{"screen"}, nil, nil)
	listed := n.mcp.ListTools()
	for _, name := range uiToolNames {
		if _, ok := listed[name]; !ok {
			t.Errorf("tools/list 少了 %s：被禁的工具也要出现，Agent 才知道请操作员开哪一组", name)
		}
	}
	// 读工具的 hwnd 与遍历开关是操作员能收紧范围的唯一入口
	for _, name := range []string{"get_ui_tree", "find_elements", "wait_for_element"} {
		props := listed[name].Tool.InputSchema.Properties
		for _, key := range []string{"hwnd", "role", "name_contains"} {
			if _, ok := props[key]; !ok {
				t.Errorf("%s 的 schema 缺 %s", name, key)
			}
		}
	}
	if props := listed["get_ui_tree"].Tool.InputSchema.Properties; props["include_offscreen"] == nil || props["max_nodes"] == nil {
		t.Errorf("get_ui_tree 要暴露 offscreen 与预算参数: %v", props)
	}
	// 动作工具会走让位等待，force 是它唯一的出路；id 是它们共同的入口
	for _, name := range []string{"click_element", "set_element_value", "element_action"} {
		props := listed[name].Tool.InputSchema.Properties
		if props["id"] == nil || props["force"] == nil {
			t.Errorf("%s 的 schema 必须带 id 与 force: %v", name, props)
		}
		if !schemaRequires(listed[name].Tool.InputSchema, "id") {
			t.Errorf("%s 的 id 应为必填", name)
		}
	}
	// action 枚举要跟 winui 的动词表一致，否则文档与可接受值会各自漂移
	enum, _ := listed["element_action"].Tool.InputSchema.Properties["action"].(map[string]any)["enum"].([]string)
	if strings.Join(enum, ",") != strings.Join(winui.ActionNames, ",") {
		t.Fatalf("element_action 的 action 枚举 %v 与 winui.ActionNames %v 不一致", enum, winui.ActionNames)
	}
	// 树读取的自述里要写出服务端开关，Agent 才可能请求放宽而不是盲调上限
	if desc := listed["get_ui_tree"].Tool.Description; !strings.Contains(desc, "--uia-desktop-root") || !strings.Contains(desc, "--uia-cache-ttl-min") {
		t.Errorf("get_ui_tree 描述要提到 --uia-* 开关: %q", desc)
	}
}

// The three read tools must not need sign-off; the three action tools must, once
// the operator asks for it. Confirmation is checked before the desktop probe, so
// this runs on a locked machine too.
func TestUIConfirmGateCoversActionsNotReads(t *testing.T) {
	n := p3Node(t, []string{"uia"}, []string{"click_element", "set_element_value", "element_action"}, nil)
	for _, name := range []string{"click_element", "set_element_value", "element_action"} {
		_, err := uiHandlers(n)[name](context.Background(), callArgs{req: argReq(everyArg)})
		te, ok := asToolError(err)
		if !ok || te.Reason != "confirmation_required" {
			t.Errorf("%s: 名单里就该要 confirm，得到 %v", name, err)
		}
		// 带上 confirm 之后必须往下走，不能拿确认当遮羞布继续拒绝
		if _, err := uiHandlers(n)[name](context.Background(), callArgs{req: argReq(withConfirm(everyArg))}); err != nil {
			if te, ok := asToolError(err); ok && te.Reason == "confirmation_required" {
				t.Errorf("%s: confirm=true 之后还在要确认", name)
			}
		}
	}
	reads := map[string]func(context.Context, callArgs) (result, error){
		"get_ui_tree": n.toolUITree, "find_elements": n.toolFindElements, "wait_for_element": n.toolWaitElement,
	}
	for name, fn := range reads {
		if r := reasonFrom(errOf(fn(context.Background(), callArgs{req: argReq(nil)}))); r == "confirmation_required" {
			t.Errorf("%s: 只读工具不该要确认", name)
		}
	}
	if r := reasonFrom(errOf(n.toolElementInfo(context.Background(), callArgs{req: argReq(nil)}))); r != "bad_id" {
		t.Errorf("element_info 缺 id 应报 bad_id，得到 %q", r)
	}
}

func errOf(_ result, err error) error { return err }

func withConfirm(args map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range args {
		out[k] = v
	}
	out["confirm"] = true
	return out
}

// hwnd is the one argument that decides how much of the desktop an agent can
// reach, so it is validated before any COM call.
func TestUIRootNeedsALiveWindowUnlessDesktopIsOpen(t *testing.T) {
	n := p3Node(t, []string{"uia"}, nil, nil)
	for _, raw := range []string{"", "desktop", "DESKTOP", "not-a-handle", "0", "-3", "12abc"} {
		hwnd, err := n.uiRoot(argReq(map[string]any{"hwnd": raw}))
		te, ok := asToolError(err)
		if !ok || te.Reason != "bad_hwnd" {
			t.Errorf("hwnd %q: 应报 bad_hwnd，得到 %v (hwnd=%d)", raw, err, hwnd)
			continue
		}
		if !strings.Contains(te.Hint, "--uia-desktop-root") {
			t.Errorf("hwnd %q: 提示要指出整桌面开关: %q", raw, te.Hint)
		}
	}
	// 合法数字但窗口早没了：说 window_not_found（0.1.8 起与窗口工具同一个词），
	// 别让 Agent 以为参数写错了
	if _, err := n.uiRoot(argReq(map[string]any{"hwnd": "1"})); reasonFrom(err) != "window_not_found" {
		t.Errorf("句柄 1 应报 window_not_found，得到 %v", err)
	}
	// list_windows 报的是数字句柄，Agent 原样传回来是最自然的用法。当字符串读
	// 会拿到空值，然后报成"hwnd 不能省略"，把参数类型问题伪装成缺参。
	if _, err := n.uiRoot(argReq(map[string]any{"hwnd": float64(1)})); reasonFrom(err) != "window_not_found" {
		t.Errorf("数字句柄 1 应走 window_not_found，得到 %v", err)
	}
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"hwnd": " 1246650 "}, "1246650"},
		{map[string]any{"hwnd": float64(1246650)}, "1246650"},
		{map[string]any{"hwnd": 1246650}, "1246650"},
		{map[string]any{"hwnd": int64(1246650)}, "1246650"},
		{map[string]any{"hwnd": "desktop"}, "desktop"},
		{map[string]any{"hwnd": nil}, ""},
		{map[string]any{}, ""},
		{map[string]any{"hwnd": true}, ""},
	} {
		if got := hwndArg(argReq(tc.args), "hwnd"); got != tc.want {
			t.Errorf("hwndArg(%v) = %q，期望 %q", tc.args, got, tc.want)
		}
	}

	open := p3Node(t, []string{"uia"}, nil, func(c *Config) { c.UIDesktopRoot = true })
	for _, raw := range []string{"desktop", "", "Desktop "} {
		hwnd, err := open.uiRoot(argReq(map[string]any{"hwnd": raw}))
		if err != nil || hwnd != 0 {
			t.Errorf("开了 --uia-desktop-root 后 hwnd=%q 应映射到桌面根，得到 hwnd=%d err=%v", raw, hwnd, err)
		}
	}
	// 开关只放开 desktop，不放开拼错的句柄
	if _, err := open.uiRoot(argReq(map[string]any{"hwnd": "nope"})); reasonFrom(err) != "bad_hwnd" {
		t.Errorf("开了整桌面后坏句柄仍要报 bad_hwnd，得到 %v", err)
	}
}

func reasonFrom(err error) string {
	if te, ok := asToolError(err); ok {
		return te.Reason
	}
	return ""
}

// A bad role or a bad action is the agent's mistake, and the reply has to name
// the accepted vocabulary. Both are rejected before the tree is walked, so a
// real-but-unrelated hwnd is safe to use here.
func TestUIFilterRejectsUnknownRole(t *testing.T) {
	n := p3Node(t, []string{"uia"}, nil, nil)
	for _, raw := range []string{"不存在的类型", "spinbuttonx", "text box!", "59999", "50000x"} {
		_, err := n.uiFilter(argReq(map[string]any{"role": raw}))
		te, ok := asToolError(err)
		if !ok || te.Reason != "bad_role" {
			t.Errorf("role %q: 应报 bad_role，得到 %v", raw, err)
			continue
		}
		if !strings.Contains(te.Hint, "button") {
			t.Errorf("bad_role 要列出可用类型: %q", te.Hint)
		}
	}
	// 大小写、空格、UIA 数字 id 都该认得，否则 Agent 照着文档写就白跑一次
	for raw, want := range map[string]string{
		"Button": "button", "btn": "button", "edit": "edit", "Combo Box": "combobox", "50000": "button",
	} {
		f, err := n.uiFilter(argReq(map[string]any{"role": raw, "name_contains": " 确定 ", "automation_id": "ok"}))
		if err != nil {
			t.Errorf("role %q 应被接受: %v", raw, err)
			continue
		}
		if f.Role != want {
			t.Errorf("role %q 归一化成 %q, want %q", raw, f.Role, want)
		}
		if f.NameContains != "确定" || f.AutomationID != "ok" {
			t.Errorf("过滤条件没去掉首尾空格: %+v", f)
		}
	}
}

func TestUIToolsRefuseBadArgsBeforeTouchingUIA(t *testing.T) {
	n := p3Node(t, []string{"uia"}, nil, nil)
	// 没有 hwnd 时读工具一律先拒，不能让服务端去猜“是不是要整桌面”
	for _, tc := range []struct {
		name string
		fn   func(context.Context, callArgs) (result, error)
	}{
		{"get_ui_tree", n.toolUITree},
		{"find_elements", n.toolFindElements},
		{"wait_for_element", n.toolWaitElement},
	} {
		if r := reasonFrom(errOf(tc.fn(context.Background(), callArgs{req: argReq(nil)}))); r != "bad_hwnd" {
			t.Errorf("%s 缺 hwnd 应报 bad_hwnd，得到 %q", tc.name, r)
		}
		if r := reasonFrom(errOf(tc.fn(context.Background(), callArgs{req: argReq(map[string]any{"hwnd": "nope"})}))); r != "bad_hwnd" {
			t.Errorf("%s 坏 hwnd 应报 bad_hwnd，得到 %q", tc.name, r)
		}
	}
	if r := reasonFrom(errOf(n.toolElementInfo(context.Background(), callArgs{req: argReq(map[string]any{"id": "  "})}))); r != "bad_id" {
		t.Errorf("element_info 空白 id 应报 bad_id，得到 %q", r)
	}
}

// winui classifies failures by Go type; the node must turn each one into a
// reason an agent can branch on plus a next step it can actually take.
func TestTranslateUICoversEveryWinUIError(t *testing.T) {
	cases := []struct {
		err       error
		want      string
		wantInStr string
	}{
		{&winui.NotFoundError{ID: "e1"}, "element_not_found", "get_ui_tree"},
		{&winui.StaleError{ID: "e1", Reason: "窗口已关闭"}, "element_stale", "find_elements"},
		{&winui.UnsupportedError{ID: "e1", Action: "toggle", Role: "edit", Supported: []string{"value"}}, "pattern_unsupported", "value"},
		{&winui.DesktopNotAllowedError{}, "desktop_root_disabled", "--uia-desktop-root"},
		{&winui.BusyError{Waiting: 3 * time.Second}, "uia_busy", "max_nodes"},
		{winui.ErrClosed, "uia_closed", ""},
		{context.Canceled, "canceled", "超时"},
	}
	for _, tc := range cases {
		te, ok := asToolError(translateUI(tc.err))
		if !ok || te.Reason != tc.want {
			t.Errorf("%T: reason = %q, want %q (%v)", tc.err, reasonFrom(translateUI(tc.err)), tc.want, tc.err)
			continue
		}
		if tc.wantInStr != "" && !strings.Contains(te.Hint, tc.wantInStr) {
			t.Errorf("%s: 提示要给出路，找 %q 找不到: %q", tc.want, tc.wantInStr, te.Hint)
		}
	}
	if translateUI(nil) != nil {
		t.Error("nil 必须原样返回，否则每个成功都会带上 reason")
	}
	// 未知错误不能被打成某个具体 reason，Agent 会照 hint 去重试一个没坏的东西
	plain := errors.New("COM 内部错误")
	if got := translateUI(plain); got != plain {
		t.Errorf("未分类错误要原样上抛，得到 %v", got)
	}
}

// The tree reply has to say whether it was complete before showing any node, or
// an agent will read a truncated list as the whole UI.
func TestSnapshotBodyIsSelfDescribing(t *testing.T) {
	cfg := p2Config(t, []string{"uia"}, nil)
	n, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer n.audit.Close()
	defer n.jobs.Close()
	defer n.ui.Close()

	snap := &winui.Snapshot{
		ID:      "s1",
		Root:    winui.Root{Kind: "window", HWND: 1234, Title: "标题", Role: "window"},
		Visited: 500,
		Matched: 3,
		Skipped: 7,
		TookMS:  42,
		Nodes: []winui.Node{
			{ID: "e1", Role: "button", Name: "确定", Actions: []string{"invoke"}},
			{ID: "e2", Role: "edit", Value: "输入框"},
		},
	}
	body := n.snapshotBody("get_ui_tree", snap)
	for _, key := range []string{"ok", "status", "action", "snapshot", "root", "visited", "matched", "returned", "dropped", "took_ms", "id_ttl", "nodes", "next_step"} {
		if _, has := body[key]; !has {
			t.Errorf("控件树响应缺 %s 字段: %v", key, keys(body))
		}
	}
	if body["returned"].(int) != 2 || body["id_ttl"].(int) != n.cfg.UICacheTTLMin {
		t.Errorf("计数或 TTL 回写不对: %v %v", body["returned"], body["id_ttl"])
	}
	if _, has := body["truncated"]; has {
		t.Error("没截断就不该出现 truncated，Agent 会以为还能放宽")
	}

	snap.Truncated = "nodes"
	snap.Note = "节点数先到上限"
	body = n.snapshotBody("get_ui_tree", snap)
	if body["truncated"] != "nodes" || body["note"] != snap.Note {
		t.Errorf("截断必须写明原因和办法: %v", body)
	}
	// reason 词表要和 winui 实际写回的一致，否则 Agent 分支不到
	for _, reason := range []string{"nodes", "depth", "budget"} {
		snap.Truncated = reason
		if got := n.snapshotBody("get_ui_tree", snap)["truncated"]; got != reason {
			t.Errorf("truncated=%v, want %s", got, reason)
		}
	}

	snap.Truncated = ""
	snap.Note = ""
	snap.Nodes = nil
	body = n.snapshotBody("find_elements", snap)
	if body["returned"].(int) != 0 || !strings.Contains(body["note"].(string), "include_offscreen") {
		t.Fatalf("空树要提示最小化/offscreen 这条路: %v", body)
	}
	if _, has := body["next_step"]; has {
		t.Errorf("没读到元素时别急着指下一步动作: %v", body)
	}
}

func TestConfigValidateRejectsNegativeUISwitches(t *testing.T) {
	base := func() *Config { return p2Config(t, []string{"uia"}, nil) }
	if err := base().Validate(); err != nil {
		t.Fatalf("合法配置应放行: %v", err)
	}
	for name, mutate := range map[string]func(*Config){
		"负元素上限":   func(c *Config) { c.UIMaxNodes = -1 },
		"负桌面上限":   func(c *Config) { c.UIDesktopMaxNodes = -1 },
		"负深度":     func(c *Config) { c.UIMaxDepth = -1 },
		"负缓存分钟":   func(c *Config) { c.UICacheTTLMin = -1 },
		"负遍历预算":   func(c *Config) { c.UIWalkBudgetMS = -1 },
		"未知能力组拼错": func(c *Config) { c.Enable = []string{"uiaa"} },
	} {
		c := base()
		mutate(c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: 应当拒绝", name)
		}
	}
	// 手工拼 Config 时也要落到内置上限，否则零值等于“不限量”，一次整桌面遍历就能把上下文撑爆
	n := p3Node(t, []string{"uia"}, nil, func(c *Config) {
		c.UIMaxNodes, c.UIDesktopMaxNodes, c.UIMaxDepth, c.UIWalkBudgetMS, c.UICacheTTLMin = 0, 0, 0, 0, 0
	})
	opts := n.ui.Options()
	if opts.MaxNodes != winui.DefaultMaxNodes || opts.DesktopMaxNodes != winui.DefaultDesktopMaxNodes ||
		opts.MaxDepth != winui.DefaultMaxDepth || opts.WalkBudget != time.Duration(winui.DefaultWalkMS)*time.Millisecond ||
		opts.CacheTTL != time.Duration(winui.DefaultCacheMin)*time.Minute {
		t.Errorf("--uia-* 默认值没落地: %+v", opts)
	}
	if opts.AllowDesktop {
		t.Error("整桌面遍历必须由 --uia-desktop-root 显式打开")
	}
	got, _ := json.Marshal(n.cfg.Summary())
	for _, key := range []string{"uia_desktop_root", "uia_max_nodes", "uia_desktop_max_nodes", "uia_max_depth", "uia_walk_budget_ms", "uia_cache_ttl_min"} {
		if !strings.Contains(string(got), `"`+key+`"`) {
			t.Errorf("health.config 应包含 %s，操作员要能核开关是否真生效", key)
		}
	}
}

func TestInstructionsMentionUia(t *testing.T) {
	off := instructions(&Config{Listen: "127.0.0.1:8765", Enable: []string{"screen"}})
	if !strings.Contains(off, "未启用 uia") || !strings.Contains(off, "--enable screen,input,window,power,uia") {
		t.Fatalf("没开 uia 时要说清怎么开:\n%s", off)
	}
	on := instructions(&Config{Listen: "127.0.0.1:8765", Enable: []string{"uia"},
		UIMaxNodes: 400, UIDesktopMaxNodes: 800, UIMaxDepth: 14, UIWalkBudgetMS: 3000, UICacheTTLMin: 10})
	for _, want := range []string{"get_ui_tree", "click_element", "set_element_value", "前台", "element_stale"} {
		if !strings.Contains(on, want) {
			t.Errorf("instructions 要交代 %s 的用法:\n%s", want, on)
		}
	}
	// UIA 控制模式不打前台窗口，这层差别不写出来 Agent 会以为已经切了窗口
	if !strings.Contains(on, "不需要目标窗口在前台") {
		t.Errorf("必须说明 Invoke 不需要前台:\n%s", on)
	}
	if strings.Contains(on, "--uia-desktop-root") {
		t.Errorf("没开整桌面时不该说它可用:\n%s", on)
	}
	desktop := instructions(&Config{Listen: "127.0.0.1:8765", Enable: []string{"uia"}, UIDesktopRoot: true,
		UIMaxNodes: 400, UIDesktopMaxNodes: 800, UIMaxDepth: 14, UIWalkBudgetMS: 3000, UICacheTTLMin: 10})
	if !strings.Contains(desktop, "--uia-desktop-root") {
		t.Errorf("开了整桌面要如实告诉 Agent:\n%s", desktop)
	}
}

// The audit line is the only record of what an agent read off the desktop, so a
// control's text must not be lost while the hwnd/role stays inspectable.
func TestUIArgsAreAuditable(t *testing.T) {
	got := sanitizeArgs(map[string]any{
		"hwnd": "1246650", "role": "button", "name_contains": strings.Repeat("字", 200),
		"id": "e1a2b3c4", "action": "set_value", "text": strings.Repeat("secret", 60),
	})
	if got["hwnd"] != "1246650" || got["role"] != "button" || got["id"] != "e1a2b3c4" || got["action"] != "set_value" {
		t.Errorf("定位参数要原样留在审计里以便复盘: %v", got)
	}
	if len(got["text"].(string)) > 200 || len(got["name_contains"].(string)) > 200 {
		t.Errorf("长文本要缩写，不然审计会写进整篇文档: text=%d name_contains=%d",
			len(got["text"].(string)), len(got["name_contains"].(string)))
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func schemaRequires(schema mcp.ToolInputSchema, key string) bool {
	for _, name := range schema.Required {
		if name == key {
			return true
		}
	}
	return false
}
