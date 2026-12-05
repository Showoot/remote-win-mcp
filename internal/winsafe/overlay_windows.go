//go:build windows

package winsafe

import (
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")

	procRegisterClassExW      = user32.NewProc("RegisterClassExW")
	procUnregisterClassW      = user32.NewProc("UnregisterClassW")
	procCreateWindowExW       = user32.NewProc("CreateWindowExW")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procDefWindowProcW        = user32.NewProc("DefWindowProcW")
	procShowWindow            = user32.NewProc("ShowWindow")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procSetWindowLongW        = user32.NewProc("SetWindowLongW")
	procGetMessageW           = user32.NewProc("GetMessageW")
	procTranslateMessage      = user32.NewProc("TranslateMessage")
	procDispatchMessageW      = user32.NewProc("DispatchMessageW")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procRegisterHotKey        = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey      = user32.NewProc("UnregisterHotKey")
	procBeginPaint            = user32.NewProc("BeginPaint")
	procEndPaint              = user32.NewProc("EndPaint")
	procInvalidateRect        = user32.NewProc("InvalidateRect")
	procUpdateWindow          = user32.NewProc("UpdateWindow")
	procSetTimer              = user32.NewProc("SetTimer")
	procKillTimer             = user32.NewProc("KillTimer")
	procGetDC                 = user32.NewProc("GetDC")
	procReleaseDC             = user32.NewProc("ReleaseDC")
	procLoadCursorW           = user32.NewProc("LoadCursorW")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
	procGetClientRect         = user32.NewProc("GetClientRect")
	// FillRect is a GDI helper but ships in user32, not gdi32.
	procFillRect         = user32.NewProc("FillRect")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")

	procCreateFontW        = gdi32.NewProc("CreateFontW")
	procCreateSolidBrush   = gdi32.NewProc("CreateSolidBrush")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procSetBkMode          = gdi32.NewProc("SetBkMode")
	procSetTextColor       = gdi32.NewProc("SetTextColor")
	procTextOutW           = gdi32.NewProc("TextOutW")
	procGetTextExtentPoint = gdi32.NewProc("GetTextExtentPoint32W")
)

const (
	wsPopup = 0x08000000

	wsExTopmost     = 0x00000008
	wsExToolwindow  = 0x00000080
	wsExTransparent = 0x00000020
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	swHide = 0
	swShow = 5

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoActivate   = 0x0010
	swpNoZorder     = 0x0040
	swpFrameChanged = 0x0020

	gwlStyle = ^uintptr(15) // (int32)-16, GWL_STYLE

	lwaAlpha = 0x00000002

	wmDestroy = 0x0002
	wmPaint   = 0x000F
	wmClose   = 0x0010
	wmTimer   = 0x0113
	wmHotkey  = 0x0312

	wmAppFrame = 0x8001 // the state changed: re-layout and repaint
	wmAppQuit  = 0x8002

	spiGetWorkArea = 0x0030
	bkTransparent  = 1

	errorClassAlreadyExists = 1410

	idleTimer  = uintptr(1)
	hotkeyID   = uintptr(1)
	tickMillis = uint32(1000)
)

// Geometry. The bar stays small and parked in a corner: it must be readable in a
// screenshot without covering the controls the agent is working on.
const (
	barPadding    = 11
	barGap        = 3
	barMargin     = 16
	barChip       = 4
	barAlpha      = 230
	fontPointSize = 9
)

// liveOverlay is how the window procedure finds its Service. The node runs exactly
// one of these, so a single slot beats stashing a Go pointer in GWLP_USERDATA.
var liveOverlay atomic.Pointer[overlay]

type wndClassEx struct {
	size          uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type size struct{ cx, cy int32 }

type point struct{ x, y int32 }

type winMsg struct {
	hwnd    windows.HWND
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type paintStruct struct {
	hdc      uintptr
	fErase   int32
	rcPaint  windows.Rect
	fRestore int32
	fIgnore  int32
}

func rgb(r, g, b int) uintptr { return uintptr(r | g<<8 | b<<16) }

// Colors: near-black ground with a gold accent, matching how the operator wants
// this machine to look. The red only ever means a human cut the agent off.
var (
	colBack = rgb(18, 18, 22)
	colGold = rgb(232, 190, 108)
	colDim  = rgb(150, 150, 158)
	colStop = rgb(232, 104, 88)
)

func str(s string) *uint16 {
	if s == "" {
		return nil
	}
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return nil
	}
	return p
}

func moduleHandle() windows.Handle {
	h, _, _ := procGetModuleHandleW.Call(0)
	return windows.Handle(h)
}

func arrowCursor() windows.Handle {
	// LoadCursorW takes MAKEINTRESOURCEW(IDC_ARROW), which is the id in the low
	// word with nothing above it. Inventing a 0xFFFF-prefixed value here makes the
	// call fail and the window loses its cursor.
	h, _, _ := procLoadCursorW.Call(0, 32512)
	return windows.Handle(h)
}

// overlay is the visible bar. Every method here runs on the pinned UI thread.
type overlay struct {
	hwnd  windows.HWND
	class string
	hk    hotkey
	hkOK  bool
	svc   *Service
	w     int
	h     int
}

func (o *overlay) open() error {
	o.class = "RemoteWinNodeIndicator"
	if err := registerClass(o.class); err != nil {
		return err
	}
	liveOverlay.Store(o)
	h := createWindow(o.class)
	if h == 0 {
		liveOverlay.Store(nil)
		procUnregisterClassW.Call(uintptr(unsafe.Pointer(str(o.class))), 0)
		return syscall.GetLastError()
	}
	o.hwnd = h
	setLayered(h)
	o.hkOK = registerHotKey(h, o.hk)
	procSetTimer.Call(uintptr(h), idleTimer, uintptr(tickMillis), 0)
	return nil
}

func (o *overlay) close() {
	if o.hwnd != 0 {
		procKillTimer.Call(uintptr(o.hwnd), idleTimer)
		if o.hkOK {
			procUnregisterHotKey.Call(uintptr(o.hwnd), hotkeyID)
		}
		procDestroyWindow.Call(uintptr(o.hwnd))
		o.hwnd = 0
	}
	liveOverlay.Store(nil)
	procUnregisterClassW.Call(uintptr(unsafe.Pointer(str(o.class))), 0)
}

// refresh reads the current frame, sizes the window to it, re-parks it in its
// corner, and asks for a repaint.
func (o *overlay) refresh() {
	f := o.svc.snapshot()
	dpi := dpiOf(o.hwnd)
	w, h := measureFrame(f.Lines, dpi)
	o.w, o.h = w, h
	place(o.hwnd, o.svc.Corner(), w, h, dpi, f.Visible)
	procInvalidateRect.Call(uintptr(o.hwnd), 0, 1)
	procUpdateWindow.Call(uintptr(o.hwnd))
}

func (o *overlay) postFrame() { procPostMessageW.Call(uintptr(o.hwnd), wmAppFrame, 0, 0) }
func (o *overlay) postQuit()  { procPostMessageW.Call(uintptr(o.hwnd), wmAppQuit, 0, 0) }

func registerClass(name string) error {
	wc := wndClassEx{
		size:          uint32(unsafe.Sizeof(wndClassEx{})),
		style:         0x0001 | 0x0002, // CS_HREDRAW | CS_VREDRAW
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     moduleHandle(),
		hCursor:       arrowCursor(),
		lpszClassName: str(name),
	}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		if errno, ok := err.(syscall.Errno); ok && errno == errorClassAlreadyExists {
			// A previous run of this binary registered it and the class survives as
			// long as some window uses it; creating from it still works.
			return nil
		}
		return err
	}
	return nil
}

func createWindow(name string) windows.HWND {
	// NOACTIVATE + TRANSPARENT: the bar must never take focus from the user's work
	// and must not eat a click that belongs to whatever sits under it.
	ex := uintptr(wsExTopmost | wsExToolwindow | wsExLayered | wsExNoActivate | wsExTransparent)
	r, _, _ := procCreateWindowExW.Call(ex,
		uintptr(unsafe.Pointer(str(name))),
		uintptr(unsafe.Pointer(str("remote-win-mcp 控制指示条"))),
		wsPopup,
		0, 0, 120, 40,
		0, 0, uintptr(moduleHandle()), 0)
	h := windows.HWND(r)
	// Windows adds WS_BORDER|WS_DLGFRAME to this popup no matter what we ask for,
	// and the layered surface then shows a light caption with the window name in
	// place of the bar's first line. Take the frame back off and let it recalculate.
	procSetWindowLongW.Call(uintptr(h), gwlStyle, wsPopup)
	procSetWindowPos.Call(uintptr(h), 0, 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoZorder|swpFrameChanged)
	return h
}

func setLayered(h windows.HWND) {
	proc := user32.NewProc("SetLayeredWindowAttributes")
	if proc.Find() != nil {
		return
	}
	proc.Call(uintptr(h), 0, barAlpha, lwaAlpha)
}

func showWindow(h windows.HWND, cmd int) { procShowWindow.Call(uintptr(h), uintptr(cmd)) }

func registerHotKey(h windows.HWND, hk hotkey) bool {
	if hk.VK == 0 {
		return false
	}
	r, _, _ := procRegisterHotKey.Call(uintptr(h), hotkeyID, uintptr(hk.Mods), uintptr(hk.VK))
	return r != 0
}

func dpiOf(h windows.HWND) int {
	proc := user32.NewProc("GetDpiForWindow")
	if proc.Find() == nil {
		if n, _, _ := proc.Call(uintptr(h)); n >= 96 {
			return int(n)
		}
	}
	return 96
}

func workArea() windows.Rect {
	var rc windows.Rect
	if r, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rc)), 0); r == 0 {
		return windows.Rect{Right: 1920, Bottom: 1080}
	}
	return rc
}

// place moves (and, through HWND_TOPMOST, keeps on top) the bar.
func place(h windows.HWND, corner string, w, hgt, dpi int, visible bool) {
	area := workArea()
	scale := func(v int) int32 { return int32(v * dpi / 96) }
	margin := scale(barMargin)
	// A corner name is [t|b][l|r]: first char picks the vertical edge, last the
	// horizontal one. Reading them the other way round puts every bar on the left.
	x := area.Left + margin
	if strings.HasSuffix(corner, "r") {
		x = area.Right - margin - int32(w)
	}
	y := area.Top + margin
	if strings.HasPrefix(corner, "b") {
		y = area.Bottom - margin - int32(hgt)
	}
	flags := uintptr(swpNoActivate)
	if !visible {
		showWindow(h, swHide)
		flags |= swpNoMove | swpNoSize
	} else {
		showWindow(h, swShow)
	}
	procSetWindowPos.Call(uintptr(h), uintptr(^uintptr(0)), uintptr(x), uintptr(y),
		uintptr(w), uintptr(hgt), flags)
}

func makeFont(dpi int) windows.Handle {
	height := -fontPointSize * dpi / 72
	h, _, _ := procCreateFontW.Call(
		uintptr(int32(height)), 0, 0, 0,
		700, 0, 0, 0, // FW_BOLD: legible from across the room
		1, 0, 3, 0, // DEFAULT_CHARSET (CJK glyphs), OUT_/CLIP_, CLEARTYPE_QUALITY
		0x00000001, // DEFAULT_PITCH
		uintptr(unsafe.Pointer(str("Microsoft YaHei UI"))))
	return windows.Handle(h)
}

func measure(hdc uintptr, s string) size {
	u := syscall.StringToUTF16(s)
	var sz size
	if len(u) > 1 {
		procGetTextExtentPoint.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1),
			uintptr(unsafe.Pointer(&sz)))
	}
	return sz
}

func drawText(hdc uintptr, x, y int32, s string) size {
	u := syscall.StringToUTF16(s)
	sz := measure(hdc, s)
	if len(u) > 1 {
		procTextOutW.Call(hdc, uintptr(x), uintptr(y),
			uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1))
	}
	return sz
}

// measureFrame sizes the window to its text so the bar never clips its own hint.
func measureFrame(lines []string, dpi int) (int, int) {
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 320, 56
	}
	defer procReleaseDC.Call(0, hdc)
	font := makeFont(dpi)
	old, _, _ := procSelectObject.Call(hdc, uintptr(font))
	defer procSelectObject.Call(hdc, old)
	scale := func(v int) int { return v * dpi / 96 }
	pad, gap := scale(barPadding), scale(barGap)
	wide, tall := 0, 0
	for _, ln := range lines {
		sz := measure(hdc, ln)
		if int(sz.cx) > wide {
			wide = int(sz.cx)
		}
		tall += int(sz.cy) + gap
	}
	tall -= gap
	procDeleteObject.Call(uintptr(font))
	return wide + 2*pad + scale(barChip), tall + 2*pad
}

func draw(h windows.HWND, f *frame) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(uintptr(h), uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	bg, _, _ := procCreateSolidBrush.Call(colBack)
	// The size comes from the window, not the frame: a layered window shows whatever
	// its surface already holds, so any row this fill misses stays stale.
	var rc windows.Rect
	procGetClientRect.Call(uintptr(h), uintptr(unsafe.Pointer(&rc)))
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), bg)
	procDeleteObject.Call(bg)

	dpi := dpiOf(h)
	font := makeFont(dpi)
	old, _, _ := procSelectObject.Call(hdc, uintptr(font))
	procSetBkMode.Call(hdc, bkTransparent)
	scale := func(v int) int32 { return int32(v * dpi / 96) }
	pad, gap, chip := scale(barPadding), scale(barGap), scale(barChip)

	// The left stripe is the at-a-glance signal: gold acting, red stopped.
	stripe, _, _ := procCreateSolidBrush.Call(f.Accent)
	bar := windows.Rect{Left: pad / 2, Right: pad/2 + chip, Bottom: rc.Bottom}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&bar)), stripe)
	procDeleteObject.Call(stripe)

	y := pad
	for i, ln := range f.Lines {
		if i < len(f.Colors) {
			procSetTextColor.Call(hdc, f.Colors[i])
		}
		sz := drawText(hdc, pad+chip+gap, y, ln)
		y += sz.cy + gap
	}
	procSelectObject.Call(hdc, old)
	procDeleteObject.Call(uintptr(font))
	procEndPaint.Call(uintptr(h), uintptr(unsafe.Pointer(&ps)))
}

func wndProc(h windows.HWND, m uint32, w, l uintptr) uintptr {
	o := liveOverlay.Load()
	switch m {
	case wmHotkey:
		if o != nil {
			o.svc.toggle("hotkey")
			o.refresh()
		}
		return 0
	case wmAppFrame:
		if o != nil {
			o.refresh()
		}
		return 0
	case wmTimer:
		if o != nil && o.svc.tick(time.Now()) {
			o.refresh()
		}
		return 0
	case wmPaint:
		if o != nil {
			draw(h, o.svc.snapshot())
			return 0
		}
	case wmClose:
		if o != nil {
			procDestroyWindow.Call(uintptr(h))
			return 0
		}
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	case wmAppQuit:
		procDestroyWindow.Call(uintptr(h))
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(h), uintptr(m), w, l)
	return r
}

// run pumps messages until the window is destroyed.
func (o *overlay) run() {
	var gm winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&gm)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&gm)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&gm)))
	}
}
