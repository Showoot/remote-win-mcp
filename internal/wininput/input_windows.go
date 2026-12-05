//go:build windows

// Package wininput drives the mouse and keyboard with SendInput.
//
// Two things make this more than a syscall wrapper. Coordinates must be
// normalised against the *virtual* desktop, not the primary monitor, or every
// click on a secondary display lands in the wrong place. And injected input
// must not stomp on a person who is using the machine right now, which is what
// the yield logic in yield.go enforces.
package wininput

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procSendInput     = user32.NewProc("SendInput")
	procGetCursorPos  = user32.NewProc("GetCursorPos")
	procSetCursorPos  = user32.NewProc("SetCursorPos")
	procGetLastInput  = user32.NewProc("GetLastInputInfo")
	procGetTickCount  = kernel32.NewProc("GetTickCount")
	procKeybdEvent    = user32.NewProc("keybd_event")
	procMapVirtualKey = user32.NewProc("MapVirtualKeyW")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	// MOUSEEVENTF_*
	move        = 0x0001
	leftDown    = 0x0002
	leftUp      = 0x0004
	rightDown   = 0x0008
	rightUp     = 0x0010
	middleDown  = 0x0020
	middleUp    = 0x0040
	wheel       = 0x0800
	hWheel      = 0x1000
	absolute    = 0x8000
	virtualDesk = 0x4000

	// KEYEVENTF_*
	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004

	wheelDelta = 120
)

// input mirrors the 40-byte Win32 INPUT record on x64. Fields are written at
// explicit offsets inside the 32-byte union because Go's struct alignment and
// the C layout disagree subtly here:
//
//	union MOUSEINPUT: dx@0 dy@4 mouseData@8 dwFlags@12 time@16 extra@24
//	union KEYBDINPUT: vk@0 scan@2 dwFlags@4 time@8 extra@16
type input [40]byte

// Bounds is the virtual desktop the agent's coordinates live in.
type Bounds struct {
	X, Y, W, H int
}

// Normalize maps a physical virtual-desktop pixel to the 0-65535 range
// MOUSEEVENTF_ABSOLUTE expects when combined with MOUSEEVENTF_VIRTUALDESK.
// Without the VIRTUALDESK flag Windows normalises against the primary monitor
// only, so secondary-display coordinates come out wrong.
func (b Bounds) Normalize(x, y int) (int32, int32, error) {
	if b.W <= 1 || b.H <= 1 {
		return 0, 0, fmt.Errorf("屏幕尺寸异常: %dx%d", b.W, b.H)
	}
	if x < b.X || y < b.Y || x >= b.X+b.W || y >= b.Y+b.H {
		return 0, 0, fmt.Errorf("坐标 (%d,%d) 超出虚拟桌面 [%d,%d %dx%d]，先调 get_screen_info 确认边界",
			x, y, b.X, b.Y, b.W, b.H)
	}
	nx := int32(float64(x-b.X) / float64(b.W-1) * 65535.0)
	ny := int32(float64(y-b.Y) / float64(b.H-1) * 65535.0)
	return nx, ny, nil
}

func mouseRecord(flags uint32, nx, ny int32, data uint32) input {
	var b input
	binary.LittleEndian.PutUint32(b[0:], inputMouse)
	binary.LittleEndian.PutUint32(b[8:], uint32(nx))  // dx
	binary.LittleEndian.PutUint32(b[12:], uint32(ny)) // dy
	binary.LittleEndian.PutUint32(b[16:], data)       // mouseData
	binary.LittleEndian.PutUint32(b[20:], flags)      // dwFlags
	return b
}

func keyRecord(vk uint16, scan uint16, flags uint32) input {
	var b input
	binary.LittleEndian.PutUint32(b[0:], inputKeyboard)
	binary.LittleEndian.PutUint16(b[8:], vk)
	binary.LittleEndian.PutUint16(b[10:], scan)
	binary.LittleEndian.PutUint32(b[12:], flags)
	return b
}

func send(records ...input) error {
	if len(records) == 0 {
		return nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	buf := unsafe.SliceData(records)
	ret, _, err := procSendInput.Call(uintptr(len(records)),
		uintptr(unsafe.Pointer(buf)), uintptr(unsafe.Sizeof(input{})))
	if int(ret) != len(records) {
		return fmt.Errorf("SendInput 只投递了 %d/%d 条事件: %w（目标窗口权限更高时需以管理员运行本服务）",
			ret, len(records), winErr(err))
	}
	defaultActivity.MarkInjection()
	return nil
}

func winErr(err error) error {
	if errno, ok := err.(syscall.Errno); ok && errno != 0 {
		return errno
	}
	return errors.New("SendInput 被拒绝")
}

// MoveCursor puts the pointer at an absolute virtual-desktop pixel.
func MoveCursor(b Bounds, x, y int) error {
	nx, ny, err := b.Normalize(x, y)
	if err != nil {
		return err
	}
	return send(mouseRecord(move|absolute|virtualDesk, nx, ny, 0))
}

// CursorPos reads the current pointer position in physical pixels.
func CursorPos() (int, int, error) {
	var p struct{ x, y int32 }
	ret, _, err := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	if ret == 0 {
		return 0, 0, winErr(err)
	}
	return int(p.x), int(p.y), nil
}

// Button names the mouse buttons the agent can use.
type Button string

const (
	Left   Button = "left"
	Right  Button = "right"
	Middle Button = "middle"
)

func (b Button) flags() (down, up uint32, err error) {
	switch b {
	case Left:
		return leftDown, leftUp, nil
	case Right:
		return rightDown, rightUp, nil
	case Middle:
		return middleDown, middleUp, nil
	}
	return 0, 0, fmt.Errorf("未知鼠标键 %q（可用 left/right/middle）", b)
}

// Click presses at x,y, or in place when at is false.
func Click(b Bounds, x, y int, btn Button, at bool, double bool) error {
	down, up, err := btn.flags()
	if err != nil {
		return err
	}
	var records []input
	if at {
		nx, ny, err := b.Normalize(x, y)
		if err != nil {
			return err
		}
		records = append(records, mouseRecord(move|absolute|virtualDesk, nx, ny, 0))
		// Move and press in separate batches: some apps drop a button event
		// that lands in the same queue flush as the cursor jump.
		if err := send(records...); err != nil {
			return err
		}
		time.Sleep(10 * time.Millisecond)
		records = nil
	}
	presses := 1
	if double {
		presses = 2
	}
	for i := 0; i < presses; i++ {
		if err := send(mouseRecord(down, 0, 0, 0), mouseRecord(up, 0, 0, 0)); err != nil {
			return err
		}
		if double && i == 0 {
			time.Sleep(45 * time.Millisecond)
		}
	}
	return nil
}

// Drag moves to from, presses, walks to to in steps, then releases. Windows
// that track drag by pixel deltas ignore a teleport, hence the intermediate
// moves.
func Drag(b Bounds, fromX, fromY, toX, toY, steps int) error {
	nx, ny, err := b.Normalize(fromX, fromY)
	if err != nil {
		return err
	}
	if err := send(mouseRecord(move|absolute|virtualDesk, nx, ny, 0)); err != nil {
		return err
	}
	if err := send(mouseRecord(leftDown, 0, 0, 0)); err != nil {
		return err
	}
	if steps < 2 {
		steps = 2
	}
	for i := 1; i <= steps; i++ {
		x := fromX + (toX-fromX)*i/steps
		y := fromY + (toY-fromY)*i/steps
		nx, ny, err := b.Normalize(x, y)
		if err != nil {
			_ = send(mouseRecord(leftUp, 0, 0, 0))
			return err
		}
		if err := send(mouseRecord(move|absolute|virtualDesk, nx, ny, 0)); err != nil {
			_ = send(mouseRecord(leftUp, 0, 0, 0))
			return err
		}
		time.Sleep(12 * time.Millisecond)
	}
	return send(mouseRecord(leftUp, 0, 0, 0))
}

// Scroll sends wheel ticks; positive scrolls up, negative down.
func Scroll(ticks int, horizontal bool) error {
	if ticks == 0 {
		return nil
	}
	flag := uint32(wheel)
	if horizontal {
		flag = hWheel
	}
	data := uint32(int32(ticks * wheelDelta))
	return send(mouseRecord(flag, 0, 0, data))
}

// scanFor fills the hardware scan code for a virtual key. Real keyboards always
// deliver both, and some targets (native EDIT Ctrl+A, Chromium/Electron
// shortcuts) look at the scan code and ignore a vk-only event — so injecting
// wScan=0 silently does nothing there.
func scanFor(vk uint16) uint16 {
	ret, _, _ := procMapVirtualKey.Call(uintptr(vk), 0) // MAPVK_VK_TO_VSC
	return uint16(ret)
}

// PressCombo holds modifiers down, taps the trigger, then releases in reverse.
func PressCombo(keys []Key) error {
	if len(keys) == 0 {
		return errors.New("组合键为空")
	}
	var records []input
	for _, k := range keys {
		records = append(records, keyRecord(k.Vk, scanFor(k.Vk), k.downFlags()))
	}
	for i := len(keys) - 1; i >= 0; i-- {
		records = append(records, keyRecord(keys[i].Vk, scanFor(keys[i].Vk), keys[i].upFlags()))
	}
	return send(records...)
}

// TapKeys presses each key in sequence without holding anything.
func TapKeys(keys []Key) error {
	var records []input
	for _, k := range keys {
		records = append(records, keyRecord(k.Vk, scanFor(k.Vk), k.downFlags()))
		records = append(records, keyRecord(k.Vk, scanFor(k.Vk), k.upFlags()))
	}
	return send(records...)
}

// TypeUnicode injects text as UTF-16 code units, which is how Chinese and
// emoji reach a window without a matching keyboard layout or IME.
func TypeUnicode(s string) (int, error) {
	units := utf16.Encode([]rune(s))
	if len(units) == 0 {
		return 0, nil
	}
	records := make([]input, 0, len(units)*2)
	for _, u := range units {
		records = append(records,
			keyRecord(0, u, keyUnicode),
			keyRecord(0, u, keyUnicode|keyUp),
		)
	}
	// Long strings in one batch outrun some apps' message processing.
	sent := 0
	for start := 0; start < len(records); start += 64 {
		end := start + 64
		if end > len(records) {
			end = len(records)
		}
		if err := send(records[start:end]...); err != nil {
			return sent / 2, err
		}
		sent = end
		if end < len(records) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return len(units), nil
}

// IdleSince reports how long, in milliseconds, since the most recent input
// event on this desktop. It counts injected input too, so callers that must
// distinguish a human from the agent have to subtract their own activity.
func IdleSince() (time.Duration, error) {
	var li struct {
		cbSize uint32
		dwTime uint32
	}
	li.cbSize = uint32(unsafe.Sizeof(li))
	ret, _, err := procGetLastInput.Call(uintptr(unsafe.Pointer(&li)))
	if ret == 0 {
		return 0, winErr(err)
	}
	now, _, _ := procGetTickCount.Call()
	idle := uint32(now) - li.dwTime
	return time.Duration(idle) * time.Millisecond, nil
}

// WakeDisplay nudges the keyboard enough to bring a dimmed screen back before
// an urgent action. It is a no-op on an already awake desktop.
func WakeDisplay() error {
	ret, _, _ := procKeybdEvent.Call(vkShift, 0, 0, 0)
	ret2, _, _ := procKeybdEvent.Call(vkShift, 0, keyUp, 0)
	if ret == 0 && ret2 == 0 {
		return errors.New("keybd_event 唤醒屏幕失败")
	}
	defaultActivity.MarkInjection()
	return nil
}
