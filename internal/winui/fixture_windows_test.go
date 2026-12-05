//go:build windows

package winui

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A window built inside the test process, read back through the hand-written UIA
// bindings. This is the only cheap way to prove the vtable slots are right: a
// wrong offset does not fail to compile, it calls a neighbouring method and
// returns something plausible. Every assertion here therefore has a second,
// non-UIA witness (GetWindowText, BM_GETCHECK, the window proc's own counter).

var (
	moduser32Fix  = windows.NewLazySystemDLL("user32.dll")
	procRegClass  = moduser32Fix.NewProc("RegisterClassExW")
	procCreateWin = moduser32Fix.NewProc("CreateWindowExW")
	procDefProc   = moduser32Fix.NewProc("DefWindowProcW")
	procDestroy   = moduser32Fix.NewProc("DestroyWindow")
	procPeek      = moduser32Fix.NewProc("PeekMessageW")
	procTranslate = moduser32Fix.NewProc("TranslateMessage")
	procDispatch  = moduser32Fix.NewProc("DispatchMessageW")
	procSetText   = moduser32Fix.NewProc("SetWindowTextW")
	procGetText   = moduser32Fix.NewProc("GetWindowTextW")
	procShowWin   = moduser32Fix.NewProc("ShowWindow")
	procSendMsg   = moduser32Fix.NewProc("SendMessageW")
	procCoInitFix = modole32.NewProc("CoInitializeEx")
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsChild            = 0x40000000
	wsVisible          = 0x10000000
	bsPushButton       = 0x00000000
	bsAutoCheckbox     = 0x00000003
	esAutoHScroll      = 0x00000080

	wmCommand = 0x0111

	bnClicked    = 0
	bmGetCheck   = 0x00F0
	bstChecked   = 0x0001
	pmRemove     = 0x0001
	swShowNoAct  = 4
	colorWindow  = uintptr(6) // (HBRUSH)(COLOR_WINDOW+1)
	csRedraw     = 0x0003
	apartmentSTA = 0x2
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	Atom       uint16
}

type winMsg struct {
	HWnd   windows.HWND
	Msg    uint32
	WParam uintptr
	LParam uintptr
	Time   uint32
	X      int32
	Y      int32
}

// fixture is the window under test. Control ids are the ones WM_COMMAND reports.
type fixture struct {
	hwnd     windows.HWND
	ok       windows.HWND // 确定, plain push button
	count    windows.HWND // 计数: N, renames itself when clicked
	edit     windows.HWND // text input
	checkbox windows.HWND

	clicks atomic.Int32
	ready  chan struct{}
	stop   chan struct{}
	done   chan struct{}
}

// one fixture per process: the window proc has nowhere else to keep its state.
var active *fixture

func fixtureProc(h windows.HWND, m uint32, w, l uintptr) uintptr {
	if m == wmCommand && uint32(w>>16) == bnClicked {
		if id := uint16(w & 0xffff); id == 2 && active != nil {
			n := active.clicks.Add(1)
			text, _ := windows.UTF16PtrFromString(fmt.Sprintf("计数: %d", n))
			// WM_COMMAND arrives at the *parent*, so the caption to rewrite is the
			// button's own handle — writing to h would rename the window instead.
			procSetText.Call(uintptr(active.count), uintptr(unsafe.Pointer(text)))
		}
	}
	r, _, _ := procDefProc.Call(uintptr(h), uintptr(m), w, l)
	return r
}

func startFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{ready: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
	active = f
	t.Cleanup(func() {
		f.close()
		active = nil
	})
	go f.run()
	select {
	case <-f.ready:
	case <-time.After(10 * time.Second):
		t.Fatal("夹具窗口没建起来")
	}
	return f
}

// run owns the fixture thread: it registers the class, creates the controls and
// then pumps messages. UIA reads the standard controls through this thread, so a
// provider call made while this loop is blocked would hang the test.
func (f *fixture) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procCoInitFix.Call(0, uintptr(apartmentSTA))

	name, _ := windows.UTF16PtrFromString("RemoteWinUIFixture")
	wc := wndClassEx{
		Style:      csRedraw,
		WndProc:    syscall.NewCallback(fixtureProc),
		Background: colorWindow,
		ClassName:  name,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	// Registering the same class twice (another test in this binary) is fine: the
	// call just returns the existing atom.
	procRegClass.Call(uintptr(unsafe.Pointer(&wc)))

	f.hwnd = createWindow(name, "winui 夹具", wsOverlappedWindow|wsVisible, 64, 64, 480, 320, 0)
	f.ok = createWindow(must16("BUTTON"), "确定", wsChild|wsVisible|bsPushButton, 12, 12, 96, 30, 1)
	f.count = createWindow(must16("BUTTON"), "计数: 0", wsChild|wsVisible|bsPushButton, 120, 12, 120, 30, 2)
	f.edit = createWindow(must16("EDIT"), "初始文本", wsChild|wsVisible|esAutoHScroll, 12, 60, 300, 28, 3)
	f.checkbox = createWindow(must16("BUTTON"), "复选框", wsChild|wsVisible|bsAutoCheckbox, 12, 104, 160, 28, 4)
	procShowWin.Call(uintptr(f.hwnd), swShowNoAct)

	close(f.ready)
	var msg winMsg
	for {
		select {
		case <-f.stop:
			// DestroyWindow from the creating thread, then signal: waiting for
			// WM_DESTROY would wake up on the first *child*'s destroy, while the
			// parent handle is still alive.
			procDestroy.Call(uintptr(f.hwnd))
			close(f.done)
			return
		default:
		}
		got, _, _ := procPeek.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmRemove)
		if got == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		procTranslate.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func createWindow(class *uint16, title string, style uintptr, x, y, w, h int32, id uintptr) windows.HWND {
	t := must16(title)
	r, _, err := procCreateWin.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(t)),
		style, uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		uintptr(active.hwnd), id, 0, 0)
	if r == 0 {
		panic(fmt.Sprintf("CreateWindowEx 失败 (%s / %s): %v", utf16or(class), title, err))
	}
	return windows.HWND(r)
}

func utf16or(p *uint16) string {
	if p == nil {
		return "?"
	}
	return windows.UTF16PtrToString(p)
}

func must16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		panic(err)
	}
	return p
}

func (f *fixture) close() {
	select {
	case <-f.stop:
	default:
		close(f.stop)
	}
	select {
	case <-f.done:
	case <-time.After(5 * time.Second):
	}
}

// text reads a control's caption straight from the window, without UIA.
func (f *fixture) text(h uintptr) string {
	buf := make([]uint16, 512)
	procGetText.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

func (f *fixture) checked(h uintptr) int32 {
	r, _, _ := procSendMsg.Call(h, bmGetCheck, 0, 0)
	return int32(r)
}
