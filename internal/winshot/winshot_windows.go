//go:build windows

// Package winshot captures the desktop through GDI and reports display and
// session state. All entry points require an interactive window station: when
// the machine is locked the capture still succeeds but yields a blank frame,
// which DesktopState exposes so callers can warn instead of guessing.
package winshot

import (
	"errors"
	"fmt"
	"image"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetSystemMetrics          = user32.NewProc("GetSystemMetrics")
	procGetDC                     = user32.NewProc("GetDC")
	procReleaseDC                 = user32.NewProc("ReleaseDC")
	procEnumDisplayMonitors       = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW           = user32.NewProc("GetMonitorInfoW")
	procSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware        = user32.NewProc("SetProcessDPIAware")
	procOpenInputDesktop          = user32.NewProc("OpenInputDesktop")
	procGetUserObjectInfoW        = user32.NewProc("GetUserObjectInformationW")
	procGetDpiForMonitor          = shcore().NewProc("GetDpiForMonitor")

	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procCreateDIBSection       = gdi32.NewProc("CreateDIBSection")
	procGdiFlush               = gdi32.NewProc("GdiFlush")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procGetDIBits              = gdi32.NewProc("GetDIBits")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procActiveConsoleSessionID = kernel32.NewProc("WTSGetActiveConsoleSessionId")
	procGetCurrentProcessID    = kernel32.NewProc("GetCurrentProcessId")
	procProcessIDToSessionID   = kernel32.NewProc("ProcessIdToSessionId")
)

func shcore() *windows.LazyDLL { return windows.NewLazySystemDLL("shcore.dll") }

const (
	smCXScreen           = 0
	smCYScreen           = 1
	smXVirtualScreen     = 76
	smYVirtualScreen     = 77
	smCXVirtualScreen    = 78
	smCYVirtualScreen    = 79
	smCMonitors          = 80
	dpiAwarenessPerMonV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)

	srccopy    = 0x00CC0020
	captureBlt = 0x40000000 // include layered windows, e.g. some overlays

	biRGB           = 0
	dibRGBColors    = 0
	dtsInfoFPrimary = 0x00000001

	uoiName            = 2
	desktopReadObjects = 0x0001
	readControl        = 0x00020000
)

// Monitor describes one physical display in virtual-screen coordinates.
type Monitor struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	IsPrimary bool   `json:"is_primary"`
	Dpi       int    `json:"dpi"`
}

// Rect is a physical-pixel region of the virtual screen.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

type rectRaw struct {
	Left, Top, Right, Bottom int32
}

type monitorInfoEx struct {
	CbSize    uint32
	RcMonitor rectRaw
	RcWork    rectRaw
	DwFlags   uint32
	SzDevice  [32]uint16
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	ImageSize     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// bitmapInfo is the BITMAPINFO GDI expects: header plus the (unused for BI_RGB)
// colour masks, so the pointer stays valid across the whole struct.
type bitmapInfo struct {
	Header bitmapInfoHeader
	Masks  [3]uint32
}

// topDown32 builds a 32bpp BI_RGB header whose negative height puts row 0 at
// the top, matching image.RGBA's own layout.
func topDown32(w, h int) bitmapInfo {
	var bi bitmapInfo
	bi.Header.Size = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.Width = int32(w)
	bi.Header.Height = -int32(h)
	bi.Header.Planes = 1
	bi.Header.BitCount = 32
	bi.Header.Compression = biRGB
	return bi
}

// MakeProcessDPIAware switches the process to per-monitor v2 so that
// GetSystemMetrics and BitBlt report physical pixels. Without it a machine at
// 125% or 150% scaling reports downscaled geometry and every coordinate the
// agent sends lands in the wrong place. Safe to call more than once.
func MakeProcessDPIAware() string {
	if procSetProcessDpiAwarenessCtx.Find() == nil {
		if ret, _, _ := procSetProcessDpiAwarenessCtx.Call(dpiAwarenessPerMonV2); ret != 0 {
			return "per_monitor_v2"
		}
	}
	if ret, _, _ := procSetProcessDPIAware.Call(); ret != 0 {
		return "system_dpi_aware"
	}
	return "unaware"
}

func systemMetrics(index int) int {
	ret, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int(int32(ret))
}

// VirtualBounds is the union of every monitor, which is the area a single
// desktop DC covers.
func VirtualBounds() Rect {
	return Rect{
		X: systemMetrics(smXVirtualScreen),
		Y: systemMetrics(smYVirtualScreen),
		W: systemMetrics(smCXVirtualScreen),
		H: systemMetrics(smCYVirtualScreen),
	}
}

// Monitors enumerates displays. The callback runs on the calling goroutine, so
// the thread must stay pinned while GDI drives it.
func Monitors() ([]Monitor, error) {
	if procEnumDisplayMonitors.Find() != nil {
		return nil, errors.New("EnumDisplayMonitors unavailable")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	out := make([]Monitor, 0, 4)
	callback := windows.NewCallback(func(hMonitor, _, _, _ uintptr) uintptr {
		var info monitorInfoEx
		info.CbSize = uint32(unsafe.Sizeof(info))
		if ret, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&info))); ret == 0 {
			return 1
		}
		m := Monitor{
			Index:     len(out),
			Name:      windows.UTF16ToString(info.SzDevice[:]),
			X:         int(info.RcMonitor.Left),
			Y:         int(info.RcMonitor.Top),
			Width:     int(info.RcMonitor.Right - info.RcMonitor.Left),
			Height:    int(info.RcMonitor.Bottom - info.RcMonitor.Top),
			IsPrimary: info.DwFlags&dtsInfoFPrimary != 0,
		}
		m.Dpi = monitorDPI(hMonitor)
		out = append(out, m)
		return 1
	})
	if ret, _, _ := procEnumDisplayMonitors.Call(0, 0, callback, 0); ret == 0 {
		return nil, errors.New("EnumDisplayMonitors failed")
	}
	if len(out) == 0 {
		return nil, errors.New("no monitors reported")
	}
	return out, nil
}

func monitorDPI(hMonitor uintptr) int {
	if procGetDpiForMonitor.Find() != nil {
		return 0
	}
	var dx, dy uint32
	if ret, _, _ := procGetDpiForMonitor.Call(hMonitor, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); ret == 0 {
		return int(dx)
	}
	return 0
}

// PrimaryMonitor returns the display marked primary, falling back to index 0.
func PrimaryMonitor(ms []Monitor) Monitor {
	for _, m := range ms {
		if m.IsPrimary {
			return m
		}
	}
	return ms[0]
}

// Capture grabs a region of the desktop into an RGBA image. Coordinates are
// physical pixels in virtual-screen space, so a negative X is legal for a
// monitor placed left of the primary one.
//
// Two GDI paths are tried because real desktops disagree about the second one.
// A DIB section keeps its pixels in memory we can read directly; a compatible
// bitmap (DDB) has to be read back with GetDIBits, which mirror drivers and
// some GPU stacks refuse (they fail it with GetLastError=0) even though the
// BitBlt into it succeeded.
func Capture(r Rect) (*image.RGBA, error) {
	if r.W <= 0 || r.H <= 0 {
		return nil, fmt.Errorf("capture: empty region %dx%d", r.W, r.H)
	}
	if r.W > 16384 || r.H > 16384 {
		return nil, fmt.Errorf("capture: region too large %dx%d", r.W, r.H)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hdc, _, err := procGetDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("GetDC(NULL): %w", winErr(err))
	}
	defer procReleaseDC.Call(0, hdc)

	memDC, _, err := procCreateCompatibleDC.Call(hdc)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC: %w", winErr(err))
	}
	defer procDeleteDC.Call(memDC)

	dibImg, dibErr := captureDIBSection(memDC, hdc, r)
	if dibErr == nil {
		lastCapturePath.Store("dib_section")
		return dibImg, nil
	}
	ddbImg, ddbErr := captureDDB(memDC, hdc, r)
	if ddbErr == nil {
		lastCapturePath.Store("compat_bitmap")
		return ddbImg, nil
	}
	return nil, fmt.Errorf("capture %dx%d failed. dib-section: %v. compatible-bitmap: %v",
		r.W, r.H, dibErr, ddbErr)
}

// LastCapturePath names the GDI path the most recent successful Capture used,
// "" before the first one. A node that answers "compat_bitmap" is a machine
// whose driver refuses CreateDIBSection, which is worth knowing when a frame
// comes back wrong.
func LastCapturePath() string {
	v, _ := lastCapturePath.Load().(string)
	return v
}

const bltRop = srccopy | captureBlt

var lastCapturePath atomic.Value

// captureDIBSection BitBlts into a memory-backed 32bpp DIB section and reads
// its pixels in place. Top-down (negative height) so rows land in image order.
func captureDIBSection(memDC, screenDC uintptr, r Rect) (*image.RGBA, error) {
	bmi := topDown32(r.W, r.H)
	var bits uintptr
	bmp, _, err := procCreateDIBSection.Call(screenDC, uintptr(unsafe.Pointer(&bmi)),
		dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 {
		return nil, fmt.Errorf("CreateDIBSection: %w", winErr(err))
	}
	defer procDeleteObject.Call(bmp)
	if bits == 0 {
		return nil, errors.New("CreateDIBSection returned a null pixel buffer")
	}

	old, _, err := procSelectObject.Call(memDC, bmp)
	if old == 0 {
		return nil, fmt.Errorf("SelectObject: %w", winErr(err))
	}
	defer procSelectObject.Call(memDC, old)

	if ret, _, err := procBitBlt.Call(memDC, 0, 0, uintptr(r.W), uintptr(r.H),
		screenDC, uintptr(r.X), uintptr(r.Y), bltRop); ret == 0 {
		return nil, fmt.Errorf("BitBlt: %w (is the screen locked?)", winErr(err))
	}
	// GDI only guarantees the DIB pixels are current after a flush or a deselect.
	procGdiFlush.Call()

	stride := r.W * 4
	return bgraToRGBA(unsafe.Slice((*byte)(unsafe.Pointer(bits)), stride*r.H), stride, r.W, r.H), nil
}

// captureDDB is the fallback: a device bitmap plus a GetDIBits read-back. The
// bitmap must be out of the DC before the read, otherwise GDI rejects it.
func captureDDB(memDC, screenDC uintptr, r Rect) (*image.RGBA, error) {
	bmp, _, err := procCreateCompatibleBitmap.Call(screenDC, uintptr(r.W), uintptr(r.H))
	if bmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap: %w", winErr(err))
	}
	defer procDeleteObject.Call(bmp)

	old, _, err := procSelectObject.Call(memDC, bmp)
	if old == 0 {
		return nil, fmt.Errorf("SelectObject: %w", winErr(err))
	}
	defer func() { procSelectObject.Call(memDC, old) }()

	if ret, _, err := procBitBlt.Call(memDC, 0, 0, uintptr(r.W), uintptr(r.H),
		screenDC, uintptr(r.X), uintptr(r.Y), bltRop); ret == 0 {
		return nil, fmt.Errorf("BitBlt: %w (is the screen locked?)", winErr(err))
	}
	procSelectObject.Call(memDC, old) // GetDIBits refuses a bitmap that is still in a DC

	bmi := topDown32(r.W, r.H)
	stride := r.W * 4
	buf := make([]byte, stride*r.H)
	if ret, _, err := procGetDIBits.Call(memDC, bmp, 0, uintptr(r.H),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bmi)), 0); ret == 0 {
		return nil, fmt.Errorf("GetDIBits: %w", winErr(err))
	}
	return bgraToRGBA(buf, stride, r.W, r.H), nil
}

func bgraToRGBA(src []byte, stride, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := src[y*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			dst[x*4+0] = row[x*4+2] // R
			dst[x*4+1] = row[x*4+1] // G
			dst[x*4+2] = row[x*4+0] // B
			dst[x*4+3] = 255        // GDI leaves alpha zeroed
		}
	}
	return img
}

func winErr(err error) error {
	var no syscall.Errno
	if errors.As(err, &no) && no != 0 {
		return fmt.Errorf("%w (GetLastError=%d)", no, int(no))
	}
	return errors.New("GetLastError=0")
}

// DesktopState answers whether an automated desktop would actually be usable,
// which is the difference between a useful screenshot and a black rectangle.
type DesktopState struct {
	InputDesktop     string `json:"input_desktop"`
	Interactive      bool   `json:"interactive"`
	ConsoleSessionID uint32 `json:"console_session_id"`
	ProcessSessionID uint32 `json:"process_session_id"`
	SameSession      bool   `json:"same_session"`
	LockedOrSecure   bool   `json:"locked_or_secure_desktop"`
	ConnectState     string `json:"console_connect_state"`
}

// State collects desktop, session and display facts.
func State() DesktopState {
	st := DesktopState{InputDesktop: inputDesktopName()}
	st.Interactive = strings.EqualFold(st.InputDesktop, "Default")
	st.LockedOrSecure = st.InputDesktop != "" && !st.Interactive
	st.ConsoleSessionID, _ = consoleSessionID()
	st.ProcessSessionID, _ = processSessionID()
	st.SameSession = st.ConsoleSessionID == st.ProcessSessionID
	st.ConnectState = consoleConnectState()
	return st
}

func inputDesktopName() string {
	const desktopSwitchDesktop = 0x0100
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopReadObjects|desktopSwitchDesktop|readControl)
	if h == 0 {
		h, _, _ = procOpenInputDesktop.Call(0, 0, desktopReadObjects|readControl)
	}
	if h == 0 {
		return ""
	}
	defer syscall.CloseHandle(syscall.Handle(h))

	var name [256]uint16
	var needed uint32
	if ret, _, _ := procGetUserObjectInfoW.Call(h, uoiName, uintptr(unsafe.Pointer(&name[0])), unsafe.Sizeof(name), uintptr(unsafe.Pointer(&needed))); ret == 0 {
		return ""
	}
	return windows.UTF16ToString(name[:])
}

func consoleSessionID() (uint32, bool) {
	ret, _, _ := procActiveConsoleSessionID.Call()
	if ret == ^uintptr(0) || ret > 1<<31 {
		return 0, false
	}
	return uint32(ret), true
}

func processSessionID() (uint32, bool) {
	pid, _, _ := procGetCurrentProcessID.Call()
	var sid uint32
	if ret, _, _ := procProcessIDToSessionID.Call(pid, uintptr(unsafe.Pointer(&sid))); ret == 0 {
		return 0, false
	}
	return sid, true
}

// ScreenInfo is the summary get_screen_info returns.
type ScreenInfo struct {
	DPIAwareness string       `json:"dpi_awareness"`
	Monitors     []Monitor    `json:"monitors"`
	Virtual      Rect         `json:"virtual_screen"`
	Primary      Monitor      `json:"primary"`
	Desktop      DesktopState `json:"desktop"`
	Hostname     string       `json:"hostname"`
}

// Collect gathers display plus desktop state in one pass.
func Collect(awareness string) (ScreenInfo, error) {
	ms, err := Monitors()
	if err != nil {
		return ScreenInfo{}, err
	}
	host, _ := os.Hostname()
	return ScreenInfo{
		DPIAwareness: awareness,
		Monitors:     ms,
		Virtual:      VirtualBounds(),
		Primary:      PrimaryMonitor(ms),
		Desktop:      State(),
		Hostname:     host,
	}, nil
}
