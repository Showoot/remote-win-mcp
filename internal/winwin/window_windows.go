//go:build windows

// Package winwin reads and steers top-level windows.
//
// The interesting part is not the enumeration but the filtering: Windows
// reports windows that are invisible, cloaked onto another desktop, or owned
// message-only windows. An agent that clicks one of those believes the remote
// machine is broken, so anything the list hands back is on screen.
package winwin

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"remote-win-mcp/internal/winshot"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")

	procEnumWindows           = user32.NewProc("EnumWindows")
	procGetWindowTextW        = user32.NewProc("GetWindowTextW")
	procGetWindowTextLen      = user32.NewProc("GetWindowTextLengthW")
	procGetClassNameW         = user32.NewProc("GetClassNameW")
	procIsWindowVisible       = user32.NewProc("IsWindowVisible")
	procIsIconic              = user32.NewProc("IsIconic")
	procIsWindow              = user32.NewProc("IsWindow")
	procGetWindowLongW        = user32.NewProc("GetWindowLongW")
	procGetWindowRect         = user32.NewProc("GetWindowRect")
	procGetWindowThreadPID    = user32.NewProc("GetWindowThreadProcessId")
	procGetForegroundWindow   = user32.NewProc("GetForegroundWindow")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procBringWindowToTop      = user32.NewProc("BringWindowToTop")
	procShowWindow            = user32.NewProc("ShowWindow")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procMoveWindow            = user32.NewProc("MoveWindow")
	procWindowFromPoint       = user32.NewProc("WindowFromPoint")
	procGetAncestor           = user32.NewProc("GetAncestor")
	procAttachThreadInput     = user32.NewProc("AttachThreadInput")
	procGetCurrentThreadID    = kernel32.NewProc("GetCurrentThreadId")
	procOpenProcess           = kernel32.NewProc("OpenProcess")
	procCloseHandle           = kernel32.NewProc("CloseHandle")
	procQueryImageName        = kernel32.NewProc("QueryFullProcessImageNameW")
	procDwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")
)

const (
	gwExToolwindow    = 0x00000080
	wmClose           = 0x0010
	swRestore         = 9
	swShow            = 5
	swMinimize        = 6
	dwmwaCloaked      = 14
	processQueryLimit = 0x1000
)

// HWND is a window handle kept as a plain number so it survives a JSON round
// trip without lying about being a pointer.
type HWND uintptr

// ParseHWND accepts the decimal handle that list_windows reports.
func ParseHWND(s string) (HWND, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("缺少 hwnd")
	}
	// Not Sscanf("%d"): it stops at the first non-digit and reports success, so
	// "12abc" would silently become handle 12 and every later tool would act on
	// some other window instead of telling the caller the argument was wrong.
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n == 0 || n > uint64(^uintptr(0)) {
		return 0, fmt.Errorf("hwnd %q 不是 list_windows 返回的句柄（十进制数字，不要带 0x 或其它文字）", s)
	}
	return HWND(n), nil
}

// Info is one on-screen window.
type Info struct {
	HWND       uint64       `json:"hwnd"`
	Title      string       `json:"title"`
	Class      string       `json:"class"`
	Process    string       `json:"process"`
	ProcessID  uint32       `json:"process_id"`
	Rect       winshot.Rect `json:"rect"`
	Foreground bool         `json:"is_foreground"`
	Minimized  bool         `json:"is_minimized"`
	Cloaked    bool         `json:"cloaked"`
}

// Valid reports whether the handle still names a window.
func (h HWND) Valid() bool {
	if h == 0 {
		return false
	}
	ret, _, _ := procIsWindow.Call(uintptr(h))
	return ret != 0
}

func utf16BufToString(buf []uint16) string {
	for i, u := range buf {
		if u == 0 {
			return syscall.UTF16ToString(buf[:i])
		}
	}
	return syscall.UTF16ToString(buf)
}

func windowText(h HWND) string {
	length, _, _ := procGetWindowTextLen.Call(uintptr(h))
	if length == 0 {
		return ""
	}
	buf := make([]uint16, length+2)
	procGetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return utf16BufToString(buf)
}

func className(h HWND) string {
	buf := make([]uint16, 257)
	procGetClassNameW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return utf16BufToString(buf)
}

func exStyle(h HWND) uintptr {
	// GetWindowLongW has no error channel; a zero style is a legal answer.
	ret, _, _ := procGetWindowLongW.Call(uintptr(h), ^uintptr(19)) // GWL_EXSTYLE = -20
	return ret
}

func rectOf(h HWND) (winshot.Rect, bool) {
	var r struct{ left, top, right, bottom int32 }
	ret, _, _ := procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&r)))
	if ret == 0 {
		return winshot.Rect{}, false
	}
	return winshot.Rect{
		X: int(r.left),
		Y: int(r.top),
		W: int(r.right - r.left),
		H: int(r.bottom - r.top),
	}, true
}

func processName(pid uint32) string {
	h, _, _ := procOpenProcess.Call(processQueryLimit, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)

	buf := make([]uint16, 512)
	size := uintptr(len(buf))
	ret, _, _ := procQueryImageName.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ret == 0 || size == 0 {
		return ""
	}
	full := utf16BufToString(buf[:size])
	if i := strings.LastIndexAny(full, `/\`); i >= 0 {
		return full[i+1:]
	}
	return full
}

// cloaked reports whether DWM hides the window even though it is "visible".
// Skip this and an agent gets windows from other virtual desktops in the list.
func cloaked(h HWND) bool {
	if procDwmGetWindowAttribute.Find() != nil {
		return false
	}
	var flagged uint32
	ret, _, _ := procDwmGetWindowAttribute.Call(uintptr(h), dwmwaCloaked,
		uintptr(unsafe.Pointer(&flagged)), unsafe.Sizeof(flagged))
	return ret == 0 && flagged != 0
}

func pidOf(h HWND) uint32 {
	var pid uint32
	procGetWindowThreadPID.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	return pid
}

func describe(h HWND) (Info, bool) {
	if r, _, _ := procIsWindowVisible.Call(uintptr(h)); r == 0 {
		return Info{}, false
	}
	if exStyle(h)&gwExToolwindow != 0 {
		return Info{}, false
	}
	title := windowText(h)
	if strings.TrimSpace(title) == "" {
		return Info{}, false
	}
	if cloaked(h) {
		return Info{}, false
	}
	rc, ok := rectOf(h)
	if !ok || rc.W <= 1 || rc.H <= 1 {
		return Info{}, false
	}
	pid := pidOf(h)
	name := processName(pid)
	if name == "" {
		name = fmt.Sprintf("pid:%d", pid)
	}
	fg, _, _ := procGetForegroundWindow.Call()
	iconic, _, _ := procIsIconic.Call(uintptr(h))
	return Info{
		HWND:       uint64(h),
		Title:      title,
		Class:      className(h),
		Process:    name,
		ProcessID:  pid,
		Rect:       rc,
		Foreground: fg == uintptr(h),
		Minimized:  iconic != 0,
	}, true
}

// List returns every window an agent may legitimately act on, in Z-order.
func List() ([]Info, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	out := []Info{}
	cb := windows.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if info, ok := describe(HWND(hwnd)); ok {
			out = append(out, info)
		}
		return 1 // keep enumerating
	})
	ret, _, err := procEnumWindows.Call(cb, 0)
	if ret == 0 {
		return nil, fmt.Errorf("EnumWindows: %w", err)
	}
	return out, nil
}

// Foreground describes the window that currently owns the keyboard, or the
// zero Info when nothing is in focus (a locked or switching desktop).
func Foreground() (Info, bool) {
	h, _, _ := procGetForegroundWindow.Call()
	if h == 0 {
		return Info{}, false
	}
	return describe(HWND(h))
}

// ForegroundTitle is what the tools report back after an action, so the agent
// can see whether the focus it needed actually landed.
func ForegroundTitle() string {
	if info, ok := Foreground(); ok {
		return info.Title
	}
	return ""
}

func currentThreadID() uintptr {
	tid, _, _ := procGetCurrentThreadID.Call()
	return tid
}

// Activate brings a window forward and returns the window that ended up in
// focus. SetForegroundWindow is allowed to fail because of the foreground lock,
// so the caller must judge the outcome, not this function's error.
func Activate(h HWND) (foregroundAfter string, ok bool) {
	if !h.Valid() {
		return "", false
	}
	fg, _, _ := procGetForegroundWindow.Call()
	if fg != 0 && fg != uintptr(h) {
		// Without the attach, the foreground lock (ForegroundLockTimeout) makes
		// SetForegroundWindow a no-op from a background process.
		ftid := threadOf(fg)
		mine := currentThreadID()
		if ret, _, _ := procAttachThreadInput.Call(mine, ftid, 1); ret != 0 {
			defer procAttachThreadInput.Call(mine, ftid, 0)
		}
	}
	if iconic, _, _ := procIsIconic.Call(uintptr(h)); iconic != 0 {
		procShowWindow.Call(uintptr(h), swRestore)
	}
	procBringWindowToTop.Call(uintptr(h))
	procSetForegroundWindow.Call(uintptr(h))

	// The request is processed asynchronously; read the answer back rather
	// than trusting the return value.
	time.Sleep(60 * time.Millisecond)
	newFG, _, _ := procGetForegroundWindow.Call()
	if newFG == uintptr(h) {
		if info, has := describe(h); has {
			return info.Title, true
		}
		return windowText(h), true
	}
	return ForegroundTitle(), false
}

func threadOf(h uintptr) uintptr {
	var pid uint32
	ret, _, _ := procGetWindowThreadPID.Call(h, uintptr(unsafe.Pointer(&pid)))
	return ret
}

// Close posts WM_CLOSE, the same message the title-bar X sends. Applications
// may intercept it, so callers must re-check with Alive().
func Close(h HWND) error {
	if !h.Valid() {
		return errors.New("窗口句柄已失效")
	}
	ret, _, err := procPostMessageW.Call(uintptr(h), wmClose, 0, 0)
	if ret == 0 {
		return fmt.Errorf("PostMessage(WM_CLOSE): %w", errno(err))
	}
	return nil
}

// Alive reports whether the window still exists.
func Alive(h HWND) bool { return h.Valid() }

// Show changes a window's state: "restore", "minimize" or "show".
func Show(h HWND, mode string) error {
	var cmd uintptr
	switch strings.ToLower(mode) {
	case "restore":
		cmd = swRestore
	case "minimize":
		cmd = swMinimize
	case "show":
		cmd = swShow
	default:
		return fmt.Errorf("未知窗口动作 %q（可用 restore/minimize/show）", mode)
	}
	if !h.Valid() {
		return errors.New("窗口句柄已失效")
	}
	procShowWindow.Call(uintptr(h), cmd)
	return nil
}

// Move relocates, and optionally resizes, a window in virtual-desktop pixels.
// Zero width or height keeps the current size.
func Move(h HWND, r winshot.Rect) (winshot.Rect, error) {
	if !h.Valid() {
		return r, errors.New("窗口句柄已失效")
	}
	if r.W <= 0 || r.H <= 0 {
		cur, ok := rectOf(h)
		if !ok {
			return r, errors.New("读不到窗口尺寸，请同时给出 width 和 height")
		}
		if r.W <= 0 {
			r.W = cur.W
		}
		if r.H <= 0 {
			r.H = cur.H
		}
	}
	ret, _, err := procMoveWindow.Call(uintptr(h), uintptr(r.X), uintptr(r.Y),
		uintptr(r.W), uintptr(r.H), 1)
	if ret == 0 {
		return r, fmt.Errorf("MoveWindow: %w", errno(err))
	}
	if got, ok := rectOf(h); ok {
		return got, nil
	}
	return r, nil
}

func errno(err error) error {
	if e, ok := err.(syscall.Errno); ok && e != 0 {
		return e
	}
	return errors.New("调用失败")
}

// ByHWND looks one window up. It applies the same visibility rules as List, so
// a window that has been minimised to another desktop reports false.
func ByHWND(h HWND) (Info, bool) {
	if !h.Valid() {
		return Info{}, false
	}
	return describe(h)
}

// WindowAt reports the top-level window owning a screen point. Unlike List it
// does not filter, because "what is under the cursor" must answer even for a
// borderless or tool window.
func WindowAt(x, y int) (Info, bool) {
	pt := struct{ x, y int32 }{int32(x), int32(y)}
	h, _, _ := procWindowFromPoint.Call(uintptr(unsafe.Pointer(&pt)))
	if h == 0 {
		return Info{}, false
	}
	root, _, _ := procGetAncestor.Call(h, 2) // GA_ROOT
	if root == 0 {
		root = h
	}
	hwnd := HWND(root)
	pid := pidOf(hwnd)
	name := processName(pid)
	if name == "" {
		name = fmt.Sprintf("pid:%d", pid)
	}
	rc, _ := rectOf(hwnd)
	return Info{
		HWND:      uint64(hwnd),
		Title:     windowText(hwnd),
		Class:     className(hwnd),
		Process:   name,
		ProcessID: pid,
		Rect:      rc,
	}, true
}
