//go:build windows

package winui

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Hand-rolled UI Automation bindings.
//
// The project ships as one exe with no DLL dependencies, so cgo and third-party
// COM wrappers are both out. Everything here talks to the same interfaces a C++
// client would, through vtable offsets taken verbatim from the Windows SDK's
// UIAutomationClient.h (see scripts/uia_vtable.py). If a slot ever needs to
// change, re-run that script against the header rather than guessing: a wrong
// offset calls an unrelated method, which ranges from a garbage string to a dead
// process.

var (
	modole32    = windows.NewLazySystemDLL("ole32.dll")
	modoleaut32 = windows.NewLazySystemDLL("oleaut32.dll")
	modkernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procCoInitializeEx   = modole32.NewProc("CoInitializeEx")
	procCoUninitialize   = modole32.NewProc("CoUninitialize")
	procCoCreateInstance = modole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = modole32.NewProc("CoTaskMemFree")
	procSysAllocString   = modoleaut32.NewProc("SysAllocString")
	procSysFreeString    = modoleaut32.NewProc("SysFreeString")
	procSysStringLen     = modoleaut32.NewProc("SysStringLen")
	procFormatMessageW   = modkernel32.NewProc("FormatMessageW")
)

const (
	coinitMultithreaded = 0x0 // MTA: UIA marshals cross-process on its own threads
	clsctxInprocServer  = 0x1
	rpcEChangedMode     = 0x80010106

	fmAllocateBuffer = 0x00000100
	fmIgnoreInserts  = 0x00000200
	fmFromSystem     = 0x00001000
)

// obj is a COM interface pointer kept as an integer so it can be passed through
// syscall.SyscallN without fighting the type system. Every object in this
// package is owned by the worker thread that created it and released there.
type obj uintptr

// comError carries the raw HRESULT so a caller can branch on the code (stale
// element, unsupported pattern) instead of matching Chinese prose.
type comError struct {
	Code uint32
	Op   string
	Text string
}

func (e *comError) Error() string {
	if e.Text != "" {
		return fmt.Sprintf("%s: %s (0x%08x)", e.Op, e.Text, e.Code)
	}
	return fmt.Sprintf("%s: 0x%08x", e.Op, e.Code)
}

// HRESULT values this package makes meaning of. UIA_E_* are not in the
// MIDL-generated header, so the numbers come from the documented values; the
// rest are plain Win32/COM codes.
const (
	sOK            = 0x00000000
	sFalse         = 0x00000001
	eFail          = 0x80004005
	eNoInterface   = 0x80004002
	eNotImpl       = 0x80004001
	eInvalidArg    = 0x80070057
	eElementNotAvl = 0x8007061a // UIA_E_ELEMENTNOTAVAILABLE
	eUiaTimeout    = 0x80131505 // UIA_E_TIMEOUT
	eNotSupported  = 0x80070032 // UIA_E_NOTSUPPORTED
	eElementNotEn  = 0x80070044 // UIA_E_ELEMENTNOTENABLED
	eNoSubscribers = 0x80040201 // EVENT_E_ALL_SUBSCRIBERS_FAILED: the provider behind the element is gone
)

// check turns an HRESULT into an error. S_OK and S_FALSE are success: S_FALSE
// from a property read means "supported but no useful value", which the callers
// handle by looking at the value they allocated.
func check(op string, hr uintptr) error {
	code := uint32(hr)
	if code == sOK || code == sFalse {
		return nil
	}
	return &comError{Code: code, Op: op, Text: messageFor(code)}
}

// messageFor asks Windows what the code means. A failure to get text is not
// worth masking the original code, so an empty string is fine.
func messageFor(code uint32) string {
	var buf uintptr
	r, _, _ := procFormatMessageW.Call(
		fmAllocateBuffer|fmIgnoreInserts|fmFromSystem,
		0, uintptr(code), 0,
		uintptr(unsafe.Pointer(&buf)), 0, 0)
	if r == 0 || buf == 0 {
		return ""
	}
	defer procCoTaskMemFree.Call(buf)
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(buf)))
}

// stale reports whether a COM failure means the element is gone rather than
// that we asked something impossible.
func stale(err error) bool {
	ce, ok := err.(*comError)
	if !ok {
		return false
	}
	switch ce.Code {
	case eElementNotAvl, eElementNotEn, eNoSubscribers:
		return true
	}
	return false
}

// method resolves one vtable entry. The uintptr→pointer conversions are
// deliberate: the memory belongs to a COM object, not to the Go heap, so the
// GC has no claim on it. `go vet`'s unsafe.Pointer warning here is a false
// positive for the same reason it is one in winshot and wininput.
func method(o obj, slot int) uintptr {
	vtable := *(*uintptr)(unsafe.Pointer(o))
	return *(*uintptr)(unsafe.Pointer(vtable + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
}

// call invokes one COM method. Each argument is already a pointer or a value
// that fits in a register; 64-bit args are the caller's job to pack.
func call(o obj, slot int, args ...uintptr) error {
	if o == 0 {
		return &comError{Op: "vtable", Text: "接口指针为空"}
	}
	fn := method(o, slot)
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(o))
	all = append(all, args...)
	hr, _, _ := syscall.SyscallN(fn, all...)
	return check(slotName(slot), hr)
}

// slotName is only used to label errors. Naming every slot we call would be a
// second table to keep in sync, so the number is printed instead and the
// caller's op string carries the meaning.
func slotName(slot int) string { return fmt.Sprintf("vtable[%d]", slot) }

// release drops one reference. Safe on a nil pointer, and safe to call twice
// only because callers zero their copy.
func (o *obj) release() {
	if *o == 0 {
		return
	}
	call(*o, 2) // IUnknown::Release
	*o = 0
}

// queryInterface asks the object for another interface, returning a new
// reference the caller must release.
func queryInterface(o obj, iid *windows.GUID, op string) (obj, error) {
	var out uintptr
	if err := call(o, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))); err != nil { // IUnknown::QueryInterface
		return 0, wrapOp(op, err)
	}
	return obj(out), nil
}

func wrapOp(op string, err error) error {
	if err == nil {
		return nil
	}
	if ce, ok := err.(*comError); ok {
		return &comError{Code: ce.Code, Op: op, Text: ce.Text}
	}
	return fmt.Errorf("%s: %w", op, err)
}

// coInit puts the calling thread into the COM multithreaded model. The bool
// reports whether this call created the apartment: CoInitializeEx is reference
// counted per thread, so a thread that was already initialised in another model
// must not be balanced with a CoUninitialize we did not earn.
func coInit() (bool, error) {
	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	switch uint32(hr) {
	case sOK, sFalse:
		return true, nil
	case rpcEChangedMode:
		// UIA still works from a thread that is already STA, we just do not own
		// the initialisation.
		return false, nil
	}
	return false, &comError{Code: uint32(hr), Op: "CoInitializeEx", Text: messageFor(uint32(hr))}
}

func coUninit() { procCoUninitialize.Call() }

// createInstance builds the UI Automation client object. CUIAutomation's CLSID
// and IUIAutomation's IID are both from the SDK header.
func createInstance(clsid, iid *windows.GUID) (obj, error) {
	var out uintptr
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(clsid)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if err := check("CoCreateInstance(CUIAutomation)", hr); err != nil {
		return 0, err
	}
	return obj(out), nil
}

// bstr reads a BSTR returned by COM, then frees it. SysStringLen returns the
// character count directly, so embedded NULs survive instead of truncating.
func takeBstr(p uintptr) string {
	if p == 0 {
		return ""
	}
	defer procSysFreeString.Call(p)
	if n, _, _ := procSysStringLen.Call(p); n > 0 {
		return windows.UTF16ToString(utf16Slice(p, uint32(n)))
	}
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(p)))
}

func utf16Slice(p uintptr, n uint32) []uint16 {
	return unsafe.Slice((*uint16)(unsafe.Pointer(p)), n)
}

// allocBstr makes a BSTR for a SetValue call. The caller frees it.
func allocBstr(s string) (uintptr, error) {
	encoded, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return 0, fmt.Errorf("字符串里有 NUL，无法作为 BSTR 传给 SetValue")
	}
	p, _, _ := procSysAllocString.Call(uintptr(unsafe.Pointer(encoded)))
	if p == 0 {
		return 0, fmt.Errorf("SysAllocString 失败（内存不足？）")
	}
	return p, nil
}

// point and rect mirror WinDef.h so COM can write straight into them.
type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }
