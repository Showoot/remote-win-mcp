//go:build windows

package wininput

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"unsafe"
)

var (
	procOpenClipboard       = user32.NewProc("OpenClipboard")
	procCloseClipboard      = user32.NewProc("CloseClipboard")
	procEmptyClipboard      = user32.NewProc("EmptyClipboard")
	procGetClipboardData    = user32.NewProc("GetClipboardData")
	procSetClipboardData    = user32.NewProc("SetClipboardData")
	procClipFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procEnumClipFormats     = user32.NewProc("EnumClipboardFormats")
	procClipFormatName      = user32.NewProc("GetClipboardFormatNameW")
	procClipboardSeq        = user32.NewProc("GetClipboardSequenceNumber")
	procGlobalAlloc         = kernel32.NewProc("GlobalAlloc")
	procGlobalLock          = kernel32.NewProc("GlobalLock")
	procGlobalUnlock        = kernel32.NewProc("GlobalUnlock")
	procGlobalSize          = kernel32.NewProc("GlobalSize")
	procGlobalFree          = kernel32.NewProc("GlobalFree")
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
	clipAttempts  = 8
	clipRetryGap  = 25 * time.Millisecond
	maxFormats    = 24
)

// SavedClipboard records what the clipboard held before the agent replaced it.
// Only CF_UNICODETEXT can be put back faithfully; every other format is
// reported so the caller can tell the operator something was lost.
type SavedClipboard struct {
	HadText      bool     `json:"had_text"`
	Text         string   `json:"-"`
	OtherFormats []string `json:"other_formats,omitempty"`
	Seq          uint32   `json:"seq"`
}

// ClipboardTicket is an open promise to put the old contents back.
type ClipboardTicket struct {
	saved     SavedClipboard
	expectSeq uint32
	closed    bool
}

func clipboardSeq() uint32 {
	ret, _, _ := procClipboardSeq.Call()
	return uint32(ret)
}

// openClipboard retries because another process routinely holds the clipboard
// lock for a few milliseconds; a single failure looks like a bug otherwise.
func openClipboard() error {
	for i := 0; i < clipAttempts; i++ {
		ret, _, _ := procOpenClipboard.Call(0)
		if ret != 0 {
			return nil
		}
		time.Sleep(clipRetryGap)
	}
	return errors.New("无法打开剪贴板（其它程序正占用）")
}

func closeClipboard() { _, _, _ = procCloseClipboard.Call() }

func formatName(id uint32) string {
	var buf [128]uint16
	ret, _, _ := procClipFormatName.Call(uintptr(id), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if ret == 0 {
		return fmt.Sprintf("0x%04X", id)
	}
	return windows.UTF16ToString(buf[:])
}

// SaveClipboard backs up the current text and the list of other formats.
// Callers must treat an error here as "do not touch the clipboard".
func SaveClipboard() (SavedClipboard, error) {
	saved := SavedClipboard{Seq: clipboardSeq()}
	if err := openClipboard(); err != nil {
		return saved, err
	}
	defer closeClipboard()

	for id := uint32(0); ; {
		ret, _, _ := procEnumClipFormats.Call(uintptr(id))
		if ret == 0 {
			break
		}
		id = uint32(ret)
		if id == cfUnicodeText {
			continue
		}
		if len(saved.OtherFormats) < maxFormats {
			saved.OtherFormats = append(saved.OtherFormats, formatName(id))
		}
	}

	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h != 0 {
		size, _, _ := procGlobalSize.Call(h)
		if size > 0 {
			lock, _, _ := procGlobalLock.Call(h)
			if lock != 0 {
				// lock 指向 Windows 全局堆，不被 GC 移动，uintptr→指针在此安全
				saved.Text = windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(lock)), size/2))
				_, _, _ = procGlobalUnlock.Call(h)
				saved.HadText = true
			}
		}
	}
	return saved, nil
}

// BeginClipboardPaste saves the clipboard and installs text as CF_UNICODETEXT.
// The returned ticket restores the old contents; on any error before the save
// succeeds nothing has been written, so callers can abort safely.
func BeginClipboardPaste(text string) (*ClipboardTicket, error) {
	saved, err := SaveClipboard()
	if err != nil {
		return nil, err
	}
	if err := writeClipboardText(text); err != nil {
		return nil, fmt.Errorf("剪贴板已备份但写入失败: %w", err)
	}
	return &ClipboardTicket{saved: saved, expectSeq: clipboardSeq()}, nil
}

func writeClipboardText(text string) error {
	units := utf16.Encode([]rune(text + "\x00"))
	byteLen := uintptr(len(units) * 2)

	if err := openClipboard(); err != nil {
		return err
	}
	defer closeClipboard()

	h, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if h == 0 {
		return errors.New("GlobalAlloc 失败")
	}
	lock, _, _ := procGlobalLock.Call(h)
	if lock == 0 {
		_, _, _ = procGlobalFree.Call(h)
		return errors.New("GlobalLock 失败")
	}
	// 同 SaveClipboard：全局堆内存与 GC 无关
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(lock)), len(units))
	copy(dst, units)
	_, _, _ = procGlobalUnlock.Call(h)

	if ret, _, _ := procEmptyClipboard.Call(); ret == 0 {
		_, _, _ = procGlobalFree.Call(h)
		return errors.New("EmptyClipboard 失败")
	}
	// On success the clipboard owns the block, so it must not be freed here.
	if ret, _, _ := procSetClipboardData.Call(cfUnicodeText, h); ret == 0 {
		_, _, _ = procGlobalFree.Call(h)
		return fmt.Errorf("SetClipboardData: %w", lastClipErr())
	}
	return nil
}

// RestoreResult says how faithfully the clipboard got back.
type RestoreResult struct {
	Restored bool   `json:"restored"`
	Note     string `json:"note,omitempty"`
}

// Restore puts the original text back unless another process claimed the
// clipboard while the agent held it — overwriting then destroys their data.
func (t *ClipboardTicket) Restore() RestoreResult {
	if t == nil || t.closed {
		return RestoreResult{Note: "clipboard_already_restored"}
	}
	t.closed = true

	if clipboardSeq() != t.expectSeq {
		return RestoreResult{Note: "clipboard_changed_by_other_process"}
	}
	if !t.saved.HadText {
		if len(t.saved.OtherFormats) > 0 {
			return RestoreResult{Note: "clipboard_cleared_formats_lost"}
		}
		if err := openClipboard(); err != nil {
			return RestoreResult{Note: "clipboard_not_restored"}
		}
		defer closeClipboard()
		procEmptyClipboard.Call()
		return RestoreResult{Restored: true, Note: "clipboard_emptied"}
	}
	if err := writeClipboardText(t.saved.Text); err != nil {
		return RestoreResult{Note: "clipboard_not_restored"}
	}
	if len(t.saved.OtherFormats) > 0 {
		return RestoreResult{Restored: true, Note: "clipboard_text_restored_formats_lost"}
	}
	return RestoreResult{Restored: true}
}

// HasText reports whether CF_UNICODETEXT is present right now.
func HasClipboardText() bool {
	ret, _, _ := procClipFormatAvailable.Call(cfUnicodeText)
	return ret != 0
}

func lastClipErr() error {
	err := syscall.GetLastError()
	if err != nil && err != syscall.Errno(0) {
		return err
	}
	return errors.New("调用失败")
}
