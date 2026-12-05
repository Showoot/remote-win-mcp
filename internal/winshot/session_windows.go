//go:build windows

package winshot

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var wtsapi32 = windows.NewLazySystemDLL("wtsapi32.dll")

var (
	procWTSQuerySessionInformationW = wtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory               = wtsapi32.NewProc("WTSFreeMemory")
)

const (
	wtsCurrentSession = 0xFFFFFFFF
	wtsConnectState   = 8
)

// connectStateNames maps WTS_CONNECTSTATE_CLASS to its display name.
var connectStateNames = [...]string{
	"Active", "Connected", "ConnectQuery", "Shadow", "Disconnected",
	"Idle", "Listen", "Reset", "Down", "Init",
}

// consoleConnectState reports whether the physical console session is still
// attached. Minimising an RDP window moves it to Disconnected, and a
// disconnected console renders nothing: screenshots go black and injected
// input goes nowhere, while the port still answers and the handshake still
// succeeds. That asymmetry is why every write path checks this before acting.
func consoleConnectState() string {
	if procWTSQuerySessionInformationW.Find() != nil {
		return "Unknown"
	}
	var ptr uintptr
	var bytes uint32
	ret, _, _ := procWTSQuerySessionInformationW.Call(
		0, // CURRENT_PROCESS_ID
		wtsCurrentSession,
		uintptr(wtsConnectState),
		uintptr(unsafe.Pointer(&ptr)),
		uintptr(unsafe.Pointer(&bytes)),
	)
	if ret == 0 || ptr == 0 {
		return "Unknown"
	}
	defer procWTSFreeMemory.Call(ptr)

	// The state lives in a buffer wtsapi32 allocated, so the address is never a
	// Go pointer: keeping it a uintptr until this read also keeps the GC from
	// ever trying to trace it. go vet's unsafeptr check reports it as a misuse.
	state := *(*uint32)(unsafe.Pointer(ptr))
	if int(state) >= len(connectStateNames) {
		return "Unknown"
	}
	return connectStateNames[state]
}

// Injectable answers whether SendInput and screen capture can have any effect
// right now, and says which condition blocks them so the caller can ask a
// human for the one thing software cannot do.
func (s DesktopState) Injectable() (bool, string) {
	switch {
	case s.InputDesktop == "":
		return false, "unknown_desktop"
	case !s.Interactive:
		return false, "locked_or_secure_desktop"
	case !s.SameSession:
		return false, "wrong_session"
	case s.ConnectState == "Disconnected":
		return false, "console_disconnected"
	}
	return true, ""
}
