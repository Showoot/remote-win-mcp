//go:build windows

package winfs

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	modshell32           = syscall.NewLazyDLL("shell32.dll")
	procSHFileOperationW = modshell32.NewProc("SHFileOperationW")
)

const (
	foDelete = 0x0003

	fofSilent          = 0x0004
	fofNoConfirmation  = 0x0010
	fofAllowUndo       = 0x0040
	fofNoErrorUI       = 0x0400
	fofWantNukeWarning = 0x4000
)

// shFileOp mirrors SHELLFILEOPSTRUCTW for x64. The explicit padding keeps the
// field offsets pinned: pFrom must sit at 16 and fFlags at 36, which is what
// shell32 reads. This build targets amd64 only.
type shFileOp struct {
	hwnd    uintptr
	wFunc   uint32
	_       uint32
	pFrom   *uint16
	pTo     *uint16
	fFlags  uint16
	_       [6]byte
	aborted uint32
	nameMap uintptr
	title   *uint16
}

// AbortedError reports that the shell refused or the user cancelled the delete.
type AbortedError struct{ Path string }

func (e *AbortedError) Error() string { return "删除被中止: " + e.Path }

// Recycle moves a file or a whole directory tree to the Recycle Bin, which is
// the only Windows-native way to make a delete recoverable. FOF_ALLOWUNDO is
// ignored for network shares and some removable media, so callers must treat a
// failure as "not recyclable here" rather than "not deleted".
func Recycle(path string) error {
	// pFrom must be a *double*-null terminated list. UTF16FromString refuses an
	// embedded NUL, so append the second terminator after encoding.
	from, err := syscall.UTF16FromString(path)
	if err != nil {
		return err
	}
	from = append(from, 0)
	op := shFileOp{
		wFunc:  foDelete,
		pFrom:  &from[0],
		fFlags: fofAllowUndo | fofSilent | fofNoConfirmation | fofNoErrorUI | fofWantNukeWarning,
	}
	ret, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if op.aborted != 0 {
		return &AbortedError{Path: path}
	}
	if ret != 0 {
		return fmt.Errorf("SHFileOperationW 返回 0x%x（该位置可能不支持回收站）", int32(ret))
	}
	return nil
}
