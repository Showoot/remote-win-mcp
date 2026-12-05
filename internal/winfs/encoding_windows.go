//go:build windows

package winfs

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	procGetACP        = modkernel32.NewProc("GetACP")
	procMultiByteToWi = modkernel32.NewProc("MultiByteToWideChar")
)

// ansiCP is the code page "ANSI" means for this install — 936 on a Chinese
// Windows, 1252 on a Western one. Notepad's "ANSI" save lands here.
func ansiCP() uint32 {
	cp, _, _ := procGetACP.Call()
	if cp == 0 {
		return 1252
	}
	return uint32(cp)
}

// ansiToUTF8 decodes bytes that are not UTF-8 through the system ANSI code
// page, and reports which page was used so a wrong guess stays visible.
func ansiToUTF8(raw []byte) (string, string) {
	cp := ansiCP()
	wide, err := toWide(raw, cp)
	if err != nil {
		return strings.ToValidUTF8(string(raw), "\ufffd"), "undecodable"
	}
	return syscall.UTF16ToString(wide), fmt.Sprintf("ansi-%d", cp)
}

func toWide(raw []byte, codePage uint32) ([]uint16, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	n, _, last := procMultiByteToWi.Call(uintptr(codePage), 0,
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)), 0, 0)
	if n == 0 {
		return nil, fmt.Errorf("MultiByteToWideChar(cp=%d) 失败: %w", codePage, last)
	}
	buf := make([]uint16, n)
	ret, _, last := procMultiByteToWi.Call(uintptr(codePage), 0,
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(n))
	if ret == 0 {
		return nil, fmt.Errorf("MultiByteToWideChar 写入段失败: %w", last)
	}
	return buf, nil
}
