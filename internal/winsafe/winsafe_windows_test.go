//go:build windows

package winsafe

import (
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestParseHotkey(t *testing.T) {
	ok := []struct {
		spec string
		mods uint32
		vk   uint16
		disp string
	}{
		{"ctrl+alt+f9", modControl | modAlt | modNoRepeat, 0x78, "Ctrl+Alt+F9"},
		{"  Ctrl + ALT + F9 ", modControl | modAlt | modNoRepeat, 0x78, "Ctrl+Alt+F9"},
		{"shift+f14", modShift | modNoRepeat, 0x7D, "Shift+F14"},
		{"ctrl+alt+shift+w", modControl | modAlt | modShift | modNoRepeat, 0x57, "Ctrl+Alt+Shift+W"},
		{"win+alt+f2", modWin | modAlt | modNoRepeat, 0x71, "Alt+Win+F2"},
	}
	for _, c := range ok {
		hk, err := parseHotkey(c.spec)
		if err != nil {
			t.Errorf("parseHotkey(%q) 报错: %v", c.spec, err)
			continue
		}
		if hk.Mods != c.mods || hk.VK != c.vk {
			t.Errorf("parseHotkey(%q) = mods %#x vk %#x，想要 %#x / %#x", c.spec, hk.Mods, hk.VK, c.mods, c.vk)
		}
		if got := hk.canonical(); got != c.disp {
			t.Errorf("canonical(%q) = %q，想要 %q", c.spec, got, c.disp)
		}
	}

	bad := []struct{ spec, want string }{
		{"", "热键为空"},
		{"   ", "热键为空"},
		{"f9", "不带修饰键"},
		{"ctrl+alt+f9+x", "多个非修饰键"},
		{"ctrl+alt", "只有修饰键"},
		{"ctrl+alt+boguskey", "未知按键"},
	}
	for _, c := range bad {
		_, err := parseHotkey(c.spec)
		if err == nil {
			t.Errorf("parseHotkey(%q) 不该通过", c.spec)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("parseHotkey(%q) 错误 %q 里没有 %q", c.spec, err.Error(), c.want)
		}
	}
}

// The overlay needs a real window station, so a service session skips this rather
// than reporting the desktop as broken.
func newTestService(t *testing.T, o Options) *Service {
	t.Helper()
	if o.Hotkey == "" {
		// A combination no application claims, so binding it cannot disturb the
		// machine the test runs on.
		o.Hotkey = "ctrl+alt+shift+f14"
	}
	if o.Corner == "" {
		o.Corner = "br"
	}
	s := New(o)
	go s.Run()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := s.State()
		if st.Running {
			break
		}
		if st.Error != "" && !st.Enabled {
			t.Skipf("无桌面会话，跳过: %s", st.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !s.State().Running {
		t.Skipf("指示条起不来（大概是没有交互桌面会话）: %s", s.State().Error)
	}
	t.Cleanup(s.Close)
	return s
}

// hotkeyTaken asks the kernel who owns a combination, so the suite can tell
// "binding is broken" apart from "another node is already running here".
func hotkeyTaken(t *testing.T, spec string) bool {
	t.Helper()
	h, err := parseHotkey(spec)
	if err != nil {
		t.Fatalf("parseHotkey(%q): %v", spec, err)
	}
	// RegisterHotKey is per-thread and the test goroutine can move between threads.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const probeID = 0xB17
	if r, _, _ := procRegisterHotKey.Call(0, probeID, uintptr(h.Mods), uintptr(h.VK)); r != 0 {
		procUnregisterHotKey.Call(0, probeID)
		return false
	}
	return true
}

func TestOverlayShowsAndTracksCalls(t *testing.T) {
	// BlocksReads mirrors the shipped default: a paused machine is a machine the
	// agent cannot look at either.
	s := newTestService(t, Options{Enabled: true, IdleHide: 30 * time.Minute, BlocksReads: true})
	if !s.State().HotkeyBound {
		if hotkeyTaken(t, s.o.Hotkey) {
			t.Logf("热键 %s 已被别的进程占着（本机是不是跑着一个节点？），只跳过绑定断言", s.o.Hotkey)
		} else {
			t.Errorf("热键没绑上: %s", s.State().Error)
		}
	}
	if !s.State().Visible {
		t.Error("第一次调用前就该看得见，人才知道这台机器现在可被控制")
	}

	s.Mark("screenshot", "qoder/1.0", false)
	if !s.State().Visible {
		t.Error("调用后应当可见")
	}
	st := s.State()
	if st.ToolCalls != 1 || st.WriteCalls != 0 || st.LastAction != "screenshot" {
		t.Errorf("计数不对: %+v", st)
	}
	if s.Refused(true) || s.Refused(false) {
		t.Error("未暂停时不该拦任何调用")
	}

	s.SetPaused(true)
	if !s.Refused(true) {
		t.Error("暂停必须拦住写操作")
	}
	if !s.Refused(false) {
		t.Error("BlocksReads 没开时默认也拦只读，这里应当拦住")
	}
	if !s.State().Visible {
		t.Error("暂停状态下条子绝不能自己消失")
	}
	s.Blocked()
	if s.State().BlockedCalls != 1 {
		t.Errorf("拦截计数没涨: %+v", s.State())
	}

	s.SetPaused(false)
	if s.Refused(true) {
		t.Error("恢复后写操作应当放行")
	}
	if s.State().Pauses != 1 {
		t.Errorf("暂停次数应为 1，读到 %d", s.State().Pauses)
	}
}

func TestPauseExpiresOnlyWhenConfigured(t *testing.T) {
	s := newTestService(t, Options{Enabled: true, PauseTimeout: 120 * time.Millisecond})
	s.SetPaused(true)
	if !s.Paused() {
		t.Fatal("先要处于暂停")
	}
	if !s.tick(time.Now().Add(time.Second)) {
		t.Error("到期时 tick 应要求重绘")
	}
	if s.Paused() {
		t.Error("配了 PauseTimeout 就该自动恢复")
	}

	// Without a timeout the switch stays until a human presses it again.
	kept := newTestService(t, Options{Enabled: true})
	kept.SetPaused(true)
	if kept.tick(time.Now().Add(time.Hour)) {
		t.Error("默认配置下暂停不能自己解除")
	}
	if !kept.Paused() {
		t.Error("默认配置下暂停必须一直保持")
	}
}

func TestIdleHideKeepsPausedBar(t *testing.T) {
	s := newTestService(t, Options{Enabled: true, IdleHide: time.Millisecond})
	if !s.State().Visible {
		t.Error("还没调用过的时候条子应当在")
	}
	s.Mark("click", "", true)
	// The overlay's own timer would pass the real clock here; the test drives it so
	// the assertion does not depend on when the UI thread happens to repaint.
	s.tick(time.Now().Add(time.Second))
	if s.State().Visible {
		t.Error("空闲过期后条子应当隐藏")
	}
	// The hint on a paused bar is the only way home for the human, so idle must not
	// swallow it.
	s.SetPaused(true)
	s.tick(time.Now().Add(time.Hour))
	if !s.State().Visible {
		t.Error("暂停中的条子不能因为空闲而消失")
	}
}

func TestDisabledServiceStaysQuiet(t *testing.T) {
	s := New(Options{Enabled: false})
	go s.Run()
	time.Sleep(50 * time.Millisecond)
	s.Mark("click", "x", true)
	if s.State().Running || s.State().Visible || s.Refused(true) {
		t.Errorf("关掉后不该有任何动作: %+v", s.State())
	}
	if s.State().ToolCalls != 0 {
		t.Error("关掉后不该计数")
	}
	s.Close()
}

func TestBlocksReadsOnlyAffectsReads(t *testing.T) {
	s := New(Options{Enabled: true, BlocksReads: false})
	s.SetPaused(true)
	if s.Refused(true) == false {
		t.Error("写操作在暂停时必须被拦")
	}
	if s.Refused(false) {
		t.Error("BlocksReads=false 时只读调用应当放行")
	}
	r := New(Options{Enabled: true, BlocksReads: true})
	r.SetPaused(true)
	if !r.Refused(false) {
		t.Error("BlocksReads=true 时只读也要拦住")
	}
}

// LazyProc.Call panics on a missing export, which would take the whole node down
// while an agent is mid-task, so every name is checked against the real DLL here.
func TestOverlayProcsResolve(t *testing.T) {
	procs := map[string]*windows.LazyProc{
		"RegisterClassExW": procRegisterClassExW, "UnregisterClassW": procUnregisterClassW,
		"CreateWindowExW": procCreateWindowExW, "DestroyWindow": procDestroyWindow,
		"DefWindowProcW": procDefWindowProcW, "ShowWindow": procShowWindow,
		"SetWindowPos": procSetWindowPos, "GetMessageW": procGetMessageW,
		"TranslateMessage": procTranslateMessage, "DispatchMessageW": procDispatchMessageW,
		"PostMessageW": procPostMessageW, "PostQuitMessage": procPostQuitMessage,
		"RegisterHotKey": procRegisterHotKey, "UnregisterHotKey": procUnregisterHotKey,
		"BeginPaint": procBeginPaint, "EndPaint": procEndPaint,
		"InvalidateRect": procInvalidateRect, "UpdateWindow": procUpdateWindow,
		"SetTimer": procSetTimer, "KillTimer": procKillTimer,
		"GetDC": procGetDC, "ReleaseDC": procReleaseDC, "LoadCursorW": procLoadCursorW,
		"SystemParametersInfoW": procSystemParametersInfoW, "FillRect": procFillRect,
		"GetClientRect":    procGetClientRect,
		"SetWindowLongW":   procSetWindowLongW,
		"GetModuleHandleW": procGetModuleHandleW,
		"CreateFontW":      procCreateFontW, "CreateSolidBrush": procCreateSolidBrush,
		"SelectObject": procSelectObject, "DeleteObject": procDeleteObject,
		"SetBkMode": procSetBkMode, "SetTextColor": procSetTextColor,
		"TextOutW": procTextOutW, "GetTextExtentPoint32W": procGetTextExtentPoint,
	}
	for name, p := range procs {
		if err := p.Find(); err != nil {
			t.Errorf("%s 在其声明的 DLL 里找不到: %v", name, err)
		}
	}
}

// A rejected hotkey must be visible in state, never silently swapped for another.
// A bad hotkey spec must not be quietly swapped for a working one, and a missing
// binding must not be reported as a successful kill switch.
func TestBadHotkeyIsReportedNotReplaced(t *testing.T) {
	s := New(Options{Enabled: true, Hotkey: "f9"})
	if s.State().Hotkey != "f9" {
		t.Errorf("原样保留才对，读到 %q", s.State().Hotkey)
	}
	if !strings.Contains(s.State().Error, "无效") {
		t.Errorf("坏热键要报错，实际 error=%q", s.State().Error)
	}
	if s.State().HotkeyBound {
		t.Error("没解析成功就不可能绑定")
	}
}

// The corner string is [t|b][l|r]; reading the two characters the other way round
// silently parks every bar on the left, which is what this catches.
func TestCornerPlacesTheBar(t *testing.T) {
	rects := map[string]windows.Rect{}
	sizes := map[string][2]int32{}
	for _, corner := range []string{"tl", "tr", "bl", "br"} {
		// An empty hotkey registers no key at all, so the test cannot steal a binding
		// from an application on the machine it runs on.
		s := New(Options{Enabled: true, Corner: corner})
		go s.Run()
		deadline := time.Now().Add(3 * time.Second)
		for !s.State().Running && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if !s.State().Running {
			s.Close()
			t.Skipf("无桌面会话，跳过: %s", s.State().Error)
		}
		s.mu.Lock()
		ov := s.ov
		s.mu.Unlock()
		rc := stableRect(t, ov.hwnd, corner)
		s.Close()
		rects[corner] = rc
		sizes[corner] = [2]int32{rc.Right - rc.Left, rc.Bottom - rc.Top}
	}

	var minx, miny, maxx, maxy int32
	first := true
	for _, rc := range rects {
		if first {
			minx, miny, maxx, maxy = rc.Left, rc.Top, rc.Right, rc.Bottom
			first = false
			continue
		}
		minx = min32(minx, rc.Left)
		miny = min32(miny, rc.Top)
		maxx = max32(maxx, rc.Right)
		maxy = max32(maxy, rc.Bottom)
	}
	midx := (minx + maxx) / 2
	midy := (miny + maxy) / 2
	for corner, rc := range rects {
		cx := (rc.Left + rc.Right) / 2
		cy := (rc.Top + rc.Bottom) / 2
		if corner[1] == 'r' && cx < midx {
			t.Errorf("%s 应在右半边，中心 x=%d 中线 %d", corner, cx, midx)
		}
		if corner[1] == 'l' && cx > midx {
			t.Errorf("%s 应在左半边，中心 x=%d 中线 %d", corner, cx, midx)
		}
		if corner[0] == 'b' && cy < midy {
			t.Errorf("%s 应在下半边，中心 y=%d 中线 %d", corner, cy, midy)
		}
		if corner[0] == 't' && cy > midy {
			t.Errorf("%s 应在上半边，中心 y=%d 中线 %d", corner, cy, midy)
		}
		if sizes[corner] != sizes["br"] {
			t.Errorf("%s 的尺寸 %v 与 br %v 不一致", corner, sizes[corner], sizes["br"])
		}
	}
}

// x/sys does not wrap GetWindowRect, and production code has no reason to ask a
// window where it is, so the test declares the call itself.
var procGetWindowRectTest = windows.NewLazySystemDLL("user32.dll").NewProc("GetWindowRect")

var (
	user32Test        = windows.NewLazySystemDLL("user32.dll")
	gdi32Test         = windows.NewLazySystemDLL("gdi32.dll")
	procPrintWindow   = user32Test.NewProc("PrintWindow")
	procCompatDC      = gdi32Test.NewProc("CreateCompatibleDC")
	procCompatBitmap  = gdi32Test.NewProc("CreateCompatibleBitmap")
	procDeleteDC      = gdi32Test.NewProc("DeleteDC")
	procGetPixel      = gdi32Test.NewProc("GetPixel")
	procGetDCForTest  = user32Test.NewProc("GetDC")
	procReleaseDCForT = user32Test.NewProc("ReleaseDC")
)

// The bar is a layered window, so any row its paint pass skips keeps showing the
// pixels the surface already held. That is how the window title, in a light box,
// stayed painted above the gold text after the bar grew. PrintWindow the real
// surface and demand a dark ground on every single row.
func TestOverlayPaintCoversEveryRow(t *testing.T) {
	s := newTestService(t, Options{Enabled: true, Corner: "br"})
	s.Mark("get_screen_info", "qoder-cn/1.0 (控制机)", false)
	s.mu.Lock()
	ov := s.ov
	s.mu.Unlock()

	rc := stableRect(t, ov.hwnd, s.o.Corner)
	w, h := int(rc.Right-rc.Left), int(rc.Bottom-rc.Top)
	if w < 40 || h < 20 {
		t.Fatalf("指示条尺寸不合理: %dx%d", w, h)
	}

	screen, _, _ := procGetDCForTest.Call(0)
	mem, _, _ := procCompatDC.Call(screen)
	bmp, _, _ := procCompatBitmap.Call(screen, uintptr(w), uintptr(h))
	procSelectObject.Call(mem, bmp)
	defer func() {
		procDeleteObject.Call(bmp)
		procDeleteDC.Call(mem)
		procReleaseDCForT.Call(0, screen)
	}()
	// PW_RENDERFULLCONTENT: without it a layered window can print as empty.
	if r, _, err := procPrintWindow.Call(uintptr(ov.hwnd), mem, 2); r == 0 {
		t.Skipf("PrintWindow 不可用，无法核对像素: %v", err)
	}

	var light []int
	for y := 0; y < h; y++ {
		v, _, _ := procGetPixel.Call(mem, 2, uintptr(y))
		if v == 0xFFFFFFFF { // CLR_INVALID
			t.Fatalf("GetPixel 在第 %d 行失败", y)
		}
		if (v>>16)&0xFF > 90 || (v>>8)&0xFF > 90 || v&0xFF > 90 {
			light = append(light, y)
		}
	}
	if len(light) > 0 {
		t.Errorf("有 %d 行没被背景刷覆盖（第一条 %d，最后一条 %d，共 %d 行）: 分层窗口会把旧像素留在屏幕上",
			len(light), light[0], light[len(light)-1], h)
	}
}

// stableRect waits out the first layout pass: Running is set before the bar has
// been measured and sized, so one read can catch the creation-time rectangle.
func stableRect(t *testing.T, h windows.HWND, corner string) windows.Rect {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last windows.Rect
	have := false
	for time.Now().Before(deadline) {
		var rc windows.Rect
		if err := rectOfTest(h, &rc); err != nil {
			t.Fatalf("%s: GetWindowRect: %v", corner, err)
		}
		if have && rc == last {
			return rc
		}
		last, have = rc, true
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("%s: 指示条尺寸一直不稳定: %+v", corner, last)
	return last
}

func rectOfTest(h windows.HWND, rc *windows.Rect) error {
	r, _, err := procGetWindowRectTest.Call(uintptr(h), uintptr(unsafe.Pointer(rc)))
	if r == 0 {
		return err
	}
	return nil
}

func min32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func max32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}
