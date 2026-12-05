package node

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"remote-win-mcp/internal/winsafe"
)

// decodedError reads back the JSON body wrap() renders for a refusal, so the
// tests assert on the same shape an agent sees.
func decodedError(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	if res == nil || !res.IsError {
		t.Fatalf("期望一个错误结果，得到 %+v", res)
	}
	if len(res.Content) == 0 {
		t.Fatal("错误结果没有内容")
	}
	text, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("错误内容不是文本: %T", res.Content[0])
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text.Text), &out); err != nil {
		t.Fatalf("错误体不是 JSON (%v): %s", err, text.Text)
	}
	return out
}

// readLastAudit returns the final jsonl line, which is how the operator will
// review what happened.
func readLastAudit(t *testing.T, n *Node) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(n.audit.Path())
	if err != nil {
		t.Fatalf("读审计日志: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		t.Fatal("审计日志是空的")
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rec); err != nil {
		t.Fatalf("审计行不是 JSON (%v): %s", err, lines[len(lines)-1])
	}
	return rec
}

// p4Node builds a node whose safety service exists but never opens a window: the
// pause bookkeeping is plain state, while the overlay needs an interactive desktop.
func p4Node(t *testing.T, enable, confirm, deny []string, o winsafe.Options) *Node {
	t.Helper()
	cfg := p2Config(t, enable, confirm)
	cfg.DenyTools = deny
	n, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	n.safe = winsafe.New(o)
	t.Cleanup(func() { _ = n.audit.Close(); n.jobs.Close(); n.ui.Close() })
	return n
}

// stubHandler reports whether the handler was reached, so a test can prove the
// refusal happened before any machine state was touched.
func stubHandler(ran *bool) func(context.Context, callArgs) (result, error) {
	return func(context.Context, callArgs) (result, error) {
		*ran = true
		return jsonResult(map[string]any{"ok": true}), nil
	}
}

func TestDenyToolsBeatEnabledGroups(t *testing.T) {
	g, err := NewGate([]string{"fs", "exec"}, nil, []string{"delete_file", "run_command"})
	if err != nil {
		t.Fatal(err)
	}
	if !g.Allowed("delete_file") {
		t.Error("delete_file 所在组是开着的：Denied 与 Allowed 是两道独立的门")
	}
	if !g.Denied("delete_file") || !g.Denied("run_command") {
		t.Fatal("--deny-tools 里的工具必须被拦")
	}
	if g.Denied("write_file") {
		t.Error("没列进名单的工具不受影响")
	}
	joined := strings.Join(g.AvailableTools(), ",")
	if strings.Contains(joined, "delete_file") || strings.Contains(joined, "run_command") {
		t.Errorf("health.capabilities 不该宣称能做已被硬关闭的事: %v", g.AvailableTools())
	}
	if !strings.Contains(joined, "write_file") {
		t.Errorf("只关掉名单内的工具，同组其它工具要留下: %v", g.AvailableTools())
	}
	if got := strings.Join(g.DeniedTools(), ","); got != "delete_file,run_command" {
		t.Errorf("DeniedTools = %q", got)
	}
	te := errDenied("delete_file")
	if te.Reason != "tool_denied" {
		t.Errorf("reason = %q，想要 tool_denied", te.Reason)
	}
	// The hint must point at the flag and say plainly that nothing request-side works.
	if !strings.Contains(te.Hint, "--deny-tools") || !strings.Contains(te.Hint, "重启") {
		t.Errorf("提示要告诉操作员怎么改: %q", te.Hint)
	}
}

func TestDenyToolsRejectsTypos(t *testing.T) {
	// "delete" matches no tool silently, so the operator would believe the
	// dangerous one was switched off.
	for _, bad := range []string{"delete", "delete-file", "runcommand"} {
		if _, err := NewGate([]string{"fs"}, nil, []string{bad}); err == nil {
			t.Errorf("--deny-tools %q 应拒绝启动", bad)
		}
	}
	if _, err := NewGate([]string{"fs"}, nil, []string{"delete_file"}); err != nil {
		t.Errorf("合法工具名不该报错: %v", err)
	}
}

func TestWriteToolTableMatchesRegisteredTools(t *testing.T) {
	for name := range writeTools {
		if _, known := toolGroups[name]; !known {
			t.Errorf("writeTools 里的 %q 不是真实工具名", name)
		}
	}
	// The read/write split is what the bar shows and what the pause enforces, so
	// these anchors catch an accidental swap.
	for name, want := range map[string]bool{
		"click":             true,
		"type_text":         true,
		"press_keys":        true,
		"scroll":            true,
		"write_file":        true,
		"delete_file":       true,
		"run_command":       true,
		"kill_job":          true,
		"close_window":      true,
		"activate_window":   true,
		"keep_awake":        true,
		"click_element":     true,
		"set_element_value": true,
		"element_action":    true,
		"screenshot":        false,
		"get_screen_info":   false,
		"get_ui_tree":       false,
		"find_elements":     false,
		"element_info":      false,
		"wait_for_element":  false,
		"read_file":         false,
		"list_dir":          false,
		"stat_path":         false,
		"file_url":          false,
		"job_status":        false,
		"job_logs":          false,
		"health":            false,
		"get_cursor_pos":    false,
		"wait_for_window":   false,
		"list_windows":      false,
	} {
		if got := IsWrite(name); got != want {
			t.Errorf("IsWrite(%q) = %v，想要 %v", name, got, want)
		}
	}
}

func TestWrapDeniesBeforeAnythingElse(t *testing.T) {
	n := p4Node(t, []string{"fs"}, nil, []string{"delete_file"}, winsafe.Options{})
	ran := false
	res, _ := n.wrap("delete_file", stubHandler(&ran))(context.Background(),
		argReq(map[string]any{"path": `C\nope\x.txt`, "confirm": true}))
	body := decodedError(t, res)
	if body["reason"] != "tool_denied" {
		t.Errorf("reason = %v，想要 tool_denied", body["reason"])
	}
	if body["action"] != "delete_file" || body["ok"] != false {
		t.Errorf("统一结构缺字段: %v", body)
	}
	if ran {
		t.Error("被硬关闭的工具绝不能进到 handler")
	}
	// A refusal that never reached the operator's log would be invisible.
	rec := readLastAudit(t, n)
	if rec["event"] != "refuse" || rec["tool"] != "delete_file" || rec["ok"] != false {
		t.Errorf("审计要记下这次拒绝: %v", rec)
	}
}

func TestPausedRefusesWritesAndReads(t *testing.T) {
	blocksAll := p4Node(t, []string{"screen", "input"}, nil, nil,
		winsafe.Options{Enabled: true, Hotkey: "ctrl+alt+f9", BlocksReads: true})
	blocksAll.safe.SetPaused(true)
	ranWrite, ranRead := false, false
	w, _ := blocksAll.wrap("click", stubHandler(&ranWrite))(context.Background(),
		argReq(map[string]any{"x": 10, "y": 10}))
	if got := decodedError(t, w)["reason"]; got != "paused_by_operator" {
		t.Errorf("暂停时写操作 reason = %v", got)
	}
	if ranWrite {
		t.Error("暂停中的写操作不该执行")
	}
	r, _ := blocksAll.wrap("screenshot", stubHandler(&ranRead))(context.Background(), argReq(nil))
	if decodedError(t, r)["reason"] != "paused_by_operator" {
		t.Error("BlocksReads 打开时只读同样要拦")
	}
	if ranRead {
		t.Error("BlocksReads 打开时只读不该执行")
	}
	if st := blocksAll.safe.State(); st.BlockedCalls != 2 {
		t.Errorf("两次拦截都要计数，读到 %d", st.BlockedCalls)
	}
	// The hint is the only route back, so it must name the key, not a parameter.
	hint, _ := decodedError(t, w)["hint"].(string)
	if !strings.Contains(hint, "Ctrl+Alt+F9") || strings.Contains(hint, "force=true") {
		t.Errorf("提示要写明只能由人按键恢复: %q", hint)
	}

	readsOn := p4Node(t, []string{"screen", "input"}, nil, nil,
		winsafe.Options{Enabled: true, Hotkey: "ctrl+alt+f9"})
	readsOn.safe.SetPaused(true)
	ranShot := false
	shot, _ := readsOn.wrap("screenshot", stubHandler(&ranShot))(context.Background(), argReq(nil))
	// wrap turns refusals into an IsError result, not a Go error, so the result is
	// what proves the call went through.
	if shot.IsError {
		t.Error("默认只拦写，只读应放行")
	}
	if !ranShot {
		t.Error("只读 handler 没跑到")
	}
	ranClick := false
	c, _ := readsOn.wrap("click", stubHandler(&ranClick))(context.Background(),
		argReq(map[string]any{"x": 1, "y": 1}))
	if decodedError(t, c)["reason"] != "paused_by_operator" || ranClick {
		t.Error("暂停必须拦住写操作")
	}
}

func TestPausedWithoutHotkeySaysRestart(t *testing.T) {
	n := p4Node(t, []string{"input"}, nil, nil, winsafe.Options{Enabled: true})
	n.safe.SetPaused(true)
	ran := false
	res, _ := n.wrap("click", stubHandler(&ran))(context.Background(), argReq(map[string]any{"x": 1, "y": 1}))
	body := decodedError(t, res)
	hint, _ := body["hint"].(string)
	// Promising a key press that does nothing would send the operator hunting for a
	// hotkey that was never bound.
	if !strings.Contains(hint, "重启") {
		t.Errorf("没绑热键时要说明只能重启: %q", hint)
	}
}

func TestWrapMarksTheIndicator(t *testing.T) {
	n := p4Node(t, []string{"screen", "input"}, nil, nil, winsafe.Options{Enabled: true})
	// health only asks the node about itself. Counting it would keep the bar lit
	// while an agent polls, which is exactly the "AI 在用" lie the bar exists to avoid.
	_, err := n.toolHealth(context.Background(), callArgs{req: argReq(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if st := n.safe.State(); st.ToolCalls != 0 {
		t.Errorf("health 不该记到条子上: %+v", st)
	}
	ran := false
	if _, err := n.wrap("screenshot", stubHandler(&ran))(context.Background(), argReq(nil)); err != nil {
		t.Fatal(err)
	}
	ran = false
	if _, err := n.wrap("click", stubHandler(&ran))(context.Background(), argReq(map[string]any{"x": 1, "y": 1})); err != nil {
		t.Fatal(err)
	}
	st := n.safe.State()
	// Both calls reached the machine, so both belong on the bar; the split tells the
	// human whether anything actually changed.
	if st.ToolCalls != 2 || st.WriteCalls != 1 {
		t.Errorf("计数不对: %+v", st)
	}
	if st.LastAction != "click" {
		t.Errorf("LastAction = %q，想要 click", st.LastAction)
	}
}

func TestSafetyFlagsAreValidated(t *testing.T) {
	base := func(mutate func(*Config)) *Config {
		c := p2Config(t, []string{"screen"}, nil)
		c.Indicator = true
		c.IndicatorHotkey = DefaultIndicatorHotkey
		c.IndicatorCorner = DefaultIndicatorCorner
		c.IndicatorIdleSec = DefaultIndicatorIdleSec
		if mutate != nil {
			mutate(c)
		}
		return c
	}
	if err := base(nil).Validate(); err != nil {
		t.Fatalf("默认组合应通过: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"坏角名", func(c *Config) { c.IndicatorCorner = "middle" }, "--indicator-corner"},
		{"无修饰键热键", func(c *Config) { c.IndicatorHotkey = "f9" }, "--indicator-hotkey"},
		{"未知按键", func(c *Config) { c.IndicatorHotkey = "ctrl+alt+bogus" }, "--indicator-hotkey"},
		{"负空闲秒", func(c *Config) { c.IndicatorIdleSec = -1 }, "--indicator-idle-sec"},
		{"负暂停分钟", func(c *Config) { c.PauseTimeoutMin = -5 }, "--pause-timeout-min"},
	}
	for _, tc := range cases {
		if err := base(tc.mutate).Validate(); err == nil {
			t.Errorf("%s 应被拒绝", tc.name)
			continue
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s 的错误里没有 %q: %v", tc.name, tc.want, err)
		}
	}
	// An explicitly empty hotkey is a real choice: bar without a kill switch.
	if err := base(func(c *Config) { c.IndicatorHotkey = "" }).Validate(); err != nil {
		t.Errorf("留空热键应放行: %v", err)
	}
}

func TestSafeOptionsBlocksReadsUnlessAsked(t *testing.T) {
	c := &Config{Indicator: true, IndicatorIdleSec: 45, PauseTimeoutMin: 2}
	o := c.safeOptions()
	if !o.Enabled || !o.BlocksReads {
		t.Errorf("零值 Config 必须是最安全的那一侧: %+v", o)
	}
	if o.Corner != DefaultIndicatorCorner {
		t.Errorf("空 corner 应落到默认值，得到 %q", o.Corner)
	}
	if o.IdleHide.Seconds() != 45 || o.PauseTimeout.Minutes() != 2 {
		t.Errorf("时长换算不对: %+v", o)
	}
	allowed := (&Config{Indicator: true, PauseAllowsReads: true}).safeOptions()
	if allowed.BlocksReads {
		t.Error("--pause-allows-reads 应当放开只读")
	}
	off := (&Config{}).safeOptions()
	if off.Enabled {
		t.Error("没开 --indicator 时winsafe 不该启动")
	}
}

func TestHealthReportsSafety(t *testing.T) {
	n := p4Node(t, []string{"screen"}, nil, []string{"delete_file"},
		winsafe.Options{Enabled: true, Hotkey: "ctrl+alt+f9", BlocksReads: true})
	res, err := n.toolHealth(context.Background(), callArgs{req: argReq(nil)})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(res.text), &body); err != nil {
		t.Fatalf("health 不是 JSON: %v", err)
	}
	// Which bytes are running is the first thing to establish when a remote
	// machine misbehaves, so health has to say more than "0.1.0".
	if body["version"] != Version {
		t.Errorf("health.version = %v，想要 %q", body["version"], Version)
	}
	if body["build"] != BuildStamp {
		t.Errorf("health.build = %v，想要 %q", body["build"], BuildStamp)
	}
	raw, _ := json.Marshal(body["safety"])
	st := winsafe.State{}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("safety 段读不回 State: %v / %s", err, raw)
	}
	// Run() owns the window, so running/bound/visible stay false here; what must
	// survive the round trip is the operator's configuration.
	if !st.Enabled || st.Hotkey != "ctrl+alt+f9" || !st.BlocksReads || st.Corner != "br" {
		t.Errorf("health.safety 缺少配置回显: %s", raw)
	}
	if st.Running || st.Visible || st.HotkeyBound {
		t.Errorf("没跑 Run 不该声称自己在显示指示条: %s", raw)
	}
	if st.IdleHideSec != 0 || st.PauseTimeoutMin != 0 {
		t.Errorf("未配置的时长不该凭空出现: %s", raw)
	}
	// A denial the agent cannot see is a denial it keeps retrying.
	cfg, _ := body["config"].(map[string]any)
	deny, _ := json.Marshal(cfg["deny_tools"])
	if !strings.Contains(string(deny), "delete_file") {
		t.Errorf("health.config 要列出 deny_tools: %v", cfg["deny_tools"])
	}
}

func TestInstructionsCoverP4(t *testing.T) {
	off := instructions(&Config{Listen: "127.0.0.1:8765", Enable: []string{"screen"}})
	if strings.Contains(off, "AI 控制中") {
		t.Error("没开指示条就不该向 Agent 描述它")
	}
	if !strings.Contains(off, "关闭了 --indicator") {
		t.Error("要告诉 Agent 这台机器上没有暂停开关，别让人以为按了键")
	}
	on := instructions(&Config{
		Listen: "127.0.0.1:8765", Enable: []string{"screen", "input"},
		Indicator: true, IndicatorHotkey: "ctrl+alt+f9", IndicatorCorner: "tl",
		DenyTools: []string{"delete_file"},
	})
	for _, want := range []string{"paused_by_operator", "Ctrl+Alt+F9", "左上", "tool_denied", "delete_file"} {
		if !strings.Contains(on, want) {
			t.Errorf("instructions 少了 %q", want)
		}
	}
	// Default is "stop means stop", so the text must say reads are blocked too.
	if !strings.Contains(on, "连截图") {
		t.Errorf("要说明只读也被拦（除非 --pause-allows-reads）: %s", on)
	}
	reads := instructions(&Config{
		Listen: "127.0.0.1:8765", Indicator: true, IndicatorHotkey: "ctrl+alt+f9",
		PauseAllowsReads: true, PauseTimeoutMin: 3,
	})
	if !strings.Contains(reads, "只读工具仍可用") || !strings.Contains(reads, "3 分钟") {
		t.Error("两个开关的语义要写进 instructions")
	}
}
