//go:build windows

package winui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"remote-win-mcp/internal/winshot"
)

// These exercise the real UI Automation provider stack against a window this
// process owns, which is what validates the vtable offsets in uia_windows.go.

func mustInteractive(t *testing.T) {
	t.Helper()
	st := winshot.State()
	if !st.Interactive {
		t.Skipf("输入桌面是 %q（锁屏/UAC/服务会话），UIA 读不到可见控件", st.InputDesktop)
	}
}

func newTestService(t *testing.T, opts Options) *Service {
	t.Helper()
	if opts.MaxNodes == 0 {
		opts.MaxNodes = 300
	}
	if opts.WalkBudget == 0 {
		opts.WalkBudget = 8 * time.Second
	}
	s := NewService(opts)
	t.Cleanup(s.Close)
	return s
}

func nodeByName(snap *Snapshot, sub string) (Node, bool) {
	for _, n := range snap.Nodes {
		if strings.Contains(n.Name, sub) {
			return n, true
		}
	}
	return Node{}, false
}

// nodeByRole is how the tests find an EDIT: a bare edit control has no caption, so
// its name is empty by design and only its value carries text.
func nodeByRole(snap *Snapshot, role string) (Node, bool) {
	for _, n := range snap.Nodes {
		if n.Role == role {
			return n, true
		}
	}
	return Node{}, false
}

// waitUntil polls a fact the fixture reports without UIA, because a control pattern
// action is handled by the target window's own thread and may land a moment after
// the call returns.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等不到%s", what)
}

func hasAction(n Node, want string) bool {
	for _, a := range n.Actions {
		if a == want {
			return true
		}
	}
	return false
}

func TestUIATreeReadsRealControls(t *testing.T) {
	mustInteractive(t)
	f := startFixture(t)
	s := newTestService(t, Options{})

	snap, err := s.Snapshot(context.Background(), uintptr(f.hwnd), Filter{}, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Root.HWND != uintptr(f.hwnd) {
		t.Errorf("root.hwnd = %d, want %d", snap.Root.HWND, uintptr(f.hwnd))
	}
	if snap.Visited < 4 || snap.Matched < 4 {
		t.Fatalf("只读到 %d 个元素（访问 %d），控件树没走通: %+v", len(snap.Nodes), snap.Visited, snap)
	}

	ok, found := nodeByName(snap, "确定")
	if !found {
		t.Fatalf("没找到“确定”按钮，节点: %s", dumpNodes(snap))
	}
	if ok.Role != "button" {
		t.Errorf("确定 的 role = %q, want button（ControlType 槽或名字表错了）", ok.Role)
	}
	if !hasAction(ok, "invoke") {
		t.Errorf("按钮应支持 invoke，得到 %v（AddPattern/GetCachedPattern 槽错了）", ok.Actions)
	}
	if ok.Rect.W < 50 || ok.Rect.H < 10 {
		t.Errorf("按钮矩形不合理: %+v（BoundingRectangle 槽错了）", ok.Rect)
	}
	if !ok.Enabled {
		t.Errorf("按钮应是 enabled（IsEnabled 槽错了）")
	}

	edit, found := nodeByRole(snap, "edit")
	if !found {
		t.Fatalf("没找到编辑框，节点: %s", dumpNodes(snap))
	}
	if edit.Name != "" {
		t.Errorf("空编辑框的 name = %q, want 空（Name 槽读错了东西）", edit.Name)
	}
	if edit.Value != "初始文本" {
		t.Errorf("编辑框 value = %q, want 初始文本（ValuePattern 的 cached value 槽错了）", edit.Value)
	}
	if !hasAction(edit, "value") {
		t.Errorf("编辑框应支持 value，得到 %v", edit.Actions)
	}
	if edit.HWND == 0 || edit.HWND == uintptr(f.hwnd) {
		t.Errorf("子控件应带自己的句柄，得到 %d", edit.HWND)
	}

	box, found := nodeByName(snap, "复选框")
	if !found {
		t.Fatalf("没找到复选框，节点: %s", dumpNodes(snap))
	}
	if box.Role != "checkbox" {
		t.Errorf("复选框 role = %q, want checkbox", box.Role)
	}
	if box.Toggle != "off" {
		t.Errorf("复选框 toggle = %q, want off（ToggleState 槽错了）", box.Toggle)
	}
	if !hasAction(box, "toggle") {
		t.Errorf("复选框应支持 toggle，得到 %v", box.Actions)
	}
}

func dumpNodes(snap *Snapshot) string {
	var b strings.Builder
	for _, n := range snap.Nodes {
		fmt.Fprintf(&b, "%s=%q value=%q actions=%v ", n.Role, n.Name, n.Value, n.Actions)
	}
	return b.String()
}

func TestUIAInvokeReachesWindowProc(t *testing.T) {
	mustInteractive(t)
	f := startFixture(t)
	s := newTestService(t, Options{})

	snap, err := s.Snapshot(context.Background(), uintptr(f.hwnd), Filter{Role: "button"}, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	btn, found := nodeByName(snap, "计数")
	if !found {
		t.Fatalf("没找到计数按钮: %s", dumpNodes(snap))
	}
	if before := f.clicks.Load(); before != 0 {
		t.Fatalf("夹具计数应为 0，得到 %d", before)
	}

	out, err := s.Click(context.Background(), btn.ID)
	if err != nil {
		t.Fatalf("Click: %v", err)
	}
	if out.Via != "uia_invoke" {
		t.Errorf("via = %q, want uia_invoke", out.Via)
	}
	if out.Action != "click" {
		t.Errorf("action = %q, want click", out.Action)
	}
	// Invoke hands the click to the window's own thread, so the effect shows up after
	// the call returns: the before-state is what the action reported, the window is
	// the witness that it landed.
	if !strings.Contains(out.Before.Name, "计数: 0") {
		t.Errorf("动作前的名字 = %q, want 包含“计数: 0”", out.Before.Name)
	}
	waitUntil(t, "按钮改名", func() bool { return strings.Contains(f.text(uintptr(f.count)), "计数: 1") })
	if got := f.clicks.Load(); got != 1 {
		t.Errorf("窗口过程收到 %d 次点击, want 1（Invoke 槽打到了别的方法）", got)
	}
	fresh, err := s.Info(context.Background(), btn.ID)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if !strings.Contains(fresh.Name, "计数: 1") {
		t.Errorf("element_info 读回的名字 = %q, want 包含“计数: 1”（BuildUpdatedCache 没刷新）", fresh.Name)
	}
	if fresh.ID != btn.ID {
		t.Errorf("重读要保住同一个 id，得到 %q", fresh.ID)
	}
}

func TestUIAToggleAndSetValue(t *testing.T) {
	mustInteractive(t)
	f := startFixture(t)
	s := newTestService(t, Options{})
	ctx := context.Background()

	snap, err := s.Snapshot(ctx, uintptr(f.hwnd), Filter{}, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	box, ok1 := nodeByName(snap, "复选框")
	edit, ok2 := nodeByRole(snap, "edit")
	if !ok1 || !ok2 {
		t.Fatalf("夹具控件缺失: %s", dumpNodes(snap))
	}

	if f.checked(box.HWND) != 0 {
		t.Fatal("复选框初始就该未勾选")
	}
	out, err := s.Act(ctx, box.ID, ActionToggle, "")
	if err != nil {
		t.Fatalf("Act(toggle): %v", err)
	}
	if out.Via != "uia_toggle" {
		t.Errorf("via = %q, want uia_toggle", out.Via)
	}
	// The click is handled by the fixture's own thread, so wait for the window — not
	// for UIA — to admit it happened. BM_GETCHECK is the non-UIA witness.
	waitUntil(t, "复选框被勾选", func() bool { return f.checked(box.HWND) == bstChecked })
	// The state an agent reads back has to come from the provider, not from the cache
	// the snapshot filled.
	fresh, err := s.Info(ctx, box.ID)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if fresh.Toggle != "on" {
		t.Errorf("重读的 toggle = %q, want on（CachedToggleState/CurrentToggleState 槽错了）", fresh.Toggle)
	}

	const want = "用 SetValue 写进去的值"
	out, err = s.Act(ctx, edit.ID, ActionSetValue, want)
	if err != nil {
		t.Fatalf("Act(set_value): %v", err)
	}
	if out.Via != "uia_set_value" {
		t.Errorf("via = %q, want uia_set_value", out.Via)
	}
	waitUntil(t, "编辑框文本更新", func() bool { return f.text(edit.HWND) == want })
	wrote, err := s.Info(ctx, edit.ID)
	if err != nil {
		t.Fatalf("Info(edit): %v", err)
	}
	if wrote.Value != want {
		t.Errorf("读回的 value = %q, want %q（SetValue 的 BSTR 参数或 Value 槽错了）", wrote.Value, want)
	}
}

func TestUIAUnsupportedActionNamesWhatWorks(t *testing.T) {
	mustInteractive(t)
	f := startFixture(t)
	s := newTestService(t, Options{})
	ctx := context.Background()

	snap, err := s.Snapshot(ctx, uintptr(f.hwnd), Filter{}, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	// An edit answers Value but has no TogglePattern, so it is the cheapest element
	// that must be refused.
	edit, found := nodeByRole(snap, "edit")
	if !found {
		t.Fatalf("没找到编辑框: %s", dumpNodes(snap))
	}
	_, err = s.Act(ctx, edit.ID, ActionToggle, "")
	var uns *UnsupportedError
	if !errors.As(err, &uns) {
		t.Fatalf("不支持的模式应返回 UnsupportedError，得到 %T (%v)", err, err)
	}
	if uns.Action != ActionToggle {
		t.Errorf("错误里的 action = %q, want %q", uns.Action, ActionToggle)
	}
	if !hasAction(edit, "value") {
		t.Errorf("前提不成立：编辑框本身就没读到 value 模式，%v", edit.Actions)
	}
	if !strings.Contains(uns.Error(), edit.ID) {
		t.Errorf("报错要指名是哪个元素: %q", uns.Error())
	}
}

func TestUIAStaleAfterWindowCloses(t *testing.T) {
	mustInteractive(t)
	f := startFixture(t)
	s := newTestService(t, Options{})
	ctx := context.Background()

	snap, err := s.Snapshot(ctx, uintptr(f.hwnd), Filter{Role: "button"}, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	btn, found := nodeByName(snap, "确定")
	if !found {
		t.Fatalf("没找到按钮: %s", dumpNodes(snap))
	}
	f.close()

	if _, err := s.Click(ctx, btn.ID); err == nil {
		t.Fatal("窗口已销毁，Click 必须报错")
	} else {
		var st *StaleError
		if !errors.As(err, &st) {
			t.Fatalf("应报 StaleError，得到 %T: %v", err, err)
		}
	}
	// A read of the same id has to fail the same way instead of returning the
	// values cached from the dead window.
	if _, err := s.Info(ctx, btn.ID); err == nil {
		t.Fatal("element_info 对已销毁窗口里的元素必须报错")
	}
}

func TestSnapshotBudgetAndLimits(t *testing.T) {
	mustInteractive(t)
	f := startFixture(t)
	s := newTestService(t, Options{MaxNodes: 2})
	ctx := context.Background()

	// The caller cannot ask for more than the operator allowed.
	snap, err := s.Snapshot(ctx, uintptr(f.hwnd), Filter{MaxNodes: 5000}, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Truncated != "nodes" {
		t.Errorf("服务端上限 2 时应截断为 nodes，得到 %q（访问 %d）", snap.Truncated, snap.Visited)
	}
	if snap.Note == "" {
		t.Error("截断必须带上怎么说")
	}

	// Depth 1 stops before the controls.
	deep, err := s.Snapshot(ctx, uintptr(f.hwnd), Filter{MaxNodes: 100, MaxDepth: 1, IncludeOffscreen: true}, true)
	if err != nil {
		t.Fatalf("Snapshot(depth): %v", err)
	}
	for _, n := range deep.Nodes {
		if n.Depth > 1 {
			t.Errorf("max_depth=1 却返回了 depth=%d 的 %s", n.Depth, n.Name)
		}
	}
}

func TestDesktopRootNeedsOperatorSwitch(t *testing.T) {
	mustInteractive(t)
	closed := newTestService(t, Options{AllowDesktop: false})
	_, err := closed.Snapshot(context.Background(), 0, Filter{}, true)
	var dn *DesktopNotAllowedError
	if !errors.As(err, &dn) {
		t.Fatalf("默认必须拒绝整桌面遍历，得到 %v", err)
	}

	open := newTestService(t, Options{AllowDesktop: true, MaxNodes: 30, DesktopMaxNodes: 30})
	snap, err := open.Snapshot(context.Background(), 0, Filter{MaxDepth: 2}, true)
	if err != nil {
		t.Fatalf("开了开关之后 GetRootElement 失败: %v", err)
	}
	if snap.Root.Kind != "desktop" || snap.Visited == 0 {
		t.Errorf("整桌面读取没拿到东西: %+v", snap.Root)
	}
}
