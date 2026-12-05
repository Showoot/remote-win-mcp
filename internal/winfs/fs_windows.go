//go:build windows

// Package winfs reads and writes files on the controlled machine. It is
// deliberately path-agnostic: the operator decides how much of the filesystem
// an agent may touch, and this layer reports what it found instead of silently
// rewriting a request.
package winfs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modkernel32       = syscall.NewLazyDLL("kernel32.dll")
	procDiskFreeSpace = modkernel32.NewProc("GetDiskFreeSpaceExW")
)

// Entry is one filesystem object as an agent needs to see it.
type Entry struct {
	Name         string    `json:"name"`
	Path         string    `json:"path"`
	IsDir        bool      `json:"is_dir"`
	Size         int64     `json:"size"`
	Mtime        time.Time `json:"mtime"`
	Hidden       bool      `json:"hidden"`
	ReadOnly     bool      `json:"read_only"`
	System       bool      `json:"system"`
	ReparsePoint bool      `json:"reparse_point"`
}

// ListOptions narrows a directory listing.
type ListOptions struct {
	Pattern       string // glob, matched against the name
	IncludeHidden bool
	Limit         int // 0 means default
	SortBy        string
	Desc          bool
}

// List reads a directory. It returns the kept entries plus how many matched
// before the limit cut them off, so a truncated answer is visible as such.
func List(dir string, o ListOptions) ([]Entry, int, error) {
	st, err := os.Stat(dir)
	if err != nil {
		return nil, 0, err
	}
	if !st.IsDir() {
		return nil, 0, fmt.Errorf("%s 不是目录", dir)
	}
	dirents, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 400
	}
	var matched int
	entries := make([]Entry, 0, min(len(dirents), limit))
	for _, de := range dirents {
		info, err := de.Info()
		if err != nil {
			// A file can vanish mid-enumeration; that is not a reason to fail the
			// whole listing.
			continue
		}
		if o.Pattern != "" && !match(de.Name(), o.Pattern) {
			continue
		}
		if !o.IncludeHidden && isHidden(info) {
			continue
		}
		matched++
		if len(entries) < limit {
			entries = append(entries, fromInfo(de.Name(), filepath.Join(dir, de.Name()), info))
		}
	}
	sortEntries(entries, o.SortBy, o.Desc)
	return entries, matched, nil
}

func sortEntries(entries []Entry, by string, desc bool) {
	less := func(i, j int) bool {
		switch by {
		case "mtime":
			return entries[i].Mtime.Before(entries[j].Mtime)
		case "size":
			return entries[i].Size < entries[j].Size
		case "dir":
			if entries[i].IsDir != entries[j].IsDir {
				return entries[i].IsDir
			}
			return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
		default:
			return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if desc {
			return less(j, i)
		}
		return less(i, j)
	})
}

func match(name, pattern string) bool {
	if strings.ContainsAny(pattern, "*?[") {
		ok, err := filepath.Match(strings.ToLower(pattern), strings.ToLower(name))
		return err == nil && ok
	}
	return strings.Contains(strings.ToLower(name), strings.ToLower(pattern))
}

// Stat describes a single path, following symlinks/junctions for size and type.
func Stat(path string) (*Entry, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	e := fromInfo(filepath.Base(path), path, info)
	return &e, nil
}

// Lstat describes the link itself rather than its target.
func Lstat(path string) (*Entry, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	e := fromInfo(filepath.Base(path), path, info)
	return &e, nil
}

func fromInfo(name, path string, info os.FileInfo) Entry {
	e := Entry{Name: name, Path: path, IsDir: info.IsDir(), Size: info.Size(), Mtime: info.ModTime()}
	if sys, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		attr := sys.FileAttributes
		e.Hidden = attr&windows.FILE_ATTRIBUTE_HIDDEN != 0
		e.System = attr&windows.FILE_ATTRIBUTE_SYSTEM != 0
		e.ReadOnly = attr&windows.FILE_ATTRIBUTE_READONLY != 0
		e.ReparsePoint = attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0

	}
	return e
}

func isHidden(info os.FileInfo) bool {
	sys, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && sys.FileAttributes&windows.FILE_ATTRIBUTE_HIDDEN != 0
}

// Tail reads the last maxBytes of a file along with its total size. Reading
// backwards from the end is what makes a 2GB log cheap to inspect.
func Tail(path string, maxBytes int) ([]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, 0, err
	}
	n := size
	if maxBytes > 0 && n > int64(maxBytes) {
		n = int64(maxBytes)
	}
	if _, err := f.Seek(size-n, io.SeekStart); err != nil {
		return nil, 0, err
	}
	buf := make([]byte, n)
	read, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	return buf[:read], size, nil
}

// DriveFree reports the bytes available to this process and the volume size.
func DriveFree(path string) (free, total uint64, err error) {
	root := filepath.VolumeName(path)
	if root == "" {
		return 0, 0, errors.New("路径里没有盘符，无法定位卷")
	}
	root += `\`
	u, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0, 0, err
	}
	var avail, bytesTotal, bytesFree uint64
	ret, _, last := procDiskFreeSpace.Call(uintptr(unsafe.Pointer(u)),
		uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&bytesTotal)), uintptr(unsafe.Pointer(&bytesFree)))
	if ret == 0 {
		return 0, 0, fmt.Errorf("GetDiskFreeSpaceExW(%s) 失败: %w", root, last)
	}
	return avail, bytesTotal, nil
}

// Normalize turns whatever the agent passed into a clean absolute path. It
// refuses only characters Windows can't represent in a name; reachability is the
// operator's decision (--allow-roots / --enable fs), so a path outside those
// bounds still goes through and fails with the real reason at the syscall.
func Normalize(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("path 为空")
	}
	if r, i, bad := IllegalChar(path); bad {
		if r == 0 {
			return "", errors.New("path 里含 NUL 字符")
		}
		return "", fmt.Errorf("path 第 %d 位的 %s 在 Windows 文件名里不合法（引号 * < > ? | 与控制字符）", i, describeRune(r))
	}
	p := filepath.Clean(strings.ReplaceAll(path, "/", `\`))
	if !filepath.IsAbs(p) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return p, nil
		}
		p = abs
	}
	// A drive root must keep its trailing separator, otherwise "C:" alone means
	// "the current directory on C:", which is not what anyone asked for.
	if len(p) == 2 && p[1] == ':' {
		p += `\`
	}
	return p, nil
}

const illegalChars = `"<>*?|`

// IllegalChar reports the first rune Windows refuses anywhere in a path and its
// byte index. Colon is deliberately absent: `C:` starts every absolute path and
// NTFS alternate streams put a second one in a filename legitimately, so banning
// it would reject working paths to catch a typo.
func IllegalChar(path string) (rune, int, bool) {
	for i, r := range path {
		if r < 0x20 || strings.ContainsRune(illegalChars, r) {
			return r, i, true
		}
	}
	return 0, 0, false
}

// describeRune names the invisible ones instead of printing them — the whole
// point is telling the agent which character it can't see in its own string.
func describeRune(r rune) string {
	switch r {
	case '\t':
		return `制表符 (U+0009)`
	case '\n':
		return `换行 (U+000A)`
	case '\r':
		return `回车 (U+000D)`
	}
	if r < 0x20 {
		return fmt.Sprintf("U+%04X", r)
	}
	return fmt.Sprintf("%q", r)
}

// DecodeText converts file bytes into Go text and names the encoding it chose,
// so an agent can trust the string without pre-declaring a code page.
func DecodeText(raw []byte) (text string, encoding string) {
	switch {
	case len(raw) == 0:
		return "", "empty"
	case len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe:
		return decodeUTF16(raw[2:], true), "utf-16le"
	case len(raw) >= 2 && raw[0] == 0xfe && raw[1] == 0xff:
		return decodeUTF16(raw[2:], false), "utf-16be"
	case len(raw) >= 3 && raw[0] == 0xef && raw[1] == 0xbb && raw[2] == 0xbf:
		return string(raw[3:]), "utf-8-bom"
	case utf8.Valid(raw):
		return string(raw), "utf-8"
	default:
		return ansiToUTF8(raw)
	}
}

func decodeUTF16(raw []byte, little bool) string {
	if len(raw)%2 != 0 {
		raw = raw[:len(raw)-1]
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		if little {
			units[i] = uint16(raw[i*2]) | uint16(raw[i*2+1])<<8
		} else {
			units[i] = uint16(raw[i*2])<<8 | uint16(raw[i*2+1])
		}
	}
	return string(utf16.Decode(units))
}
