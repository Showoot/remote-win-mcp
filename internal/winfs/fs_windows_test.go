//go:build windows

package winfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestNormalizeKeepsRootsAndRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"", "   ", "a\x00b"} {
		if _, err := Normalize(bad); err == nil {
			t.Errorf("Normalize(%q) 应报错", bad)
		}
	}
	if got, err := Normalize(`C:\a\..\b\`); err != nil || got != `C:\b` {
		t.Fatalf("要清成最简绝对路径: %q %v", got, err)
	}
	if got, err := Normalize(`D:/work/app.log`); err != nil || got != `D:\work\app.log` {
		t.Fatalf("正斜杠要换过来: %q %v", got, err)
	}
	// 盘根必须留下分隔符，否则 "C:" 指的是 C 盘当前目录
	if got, _ := Normalize(`C:`); got != `C:\` {
		t.Errorf("盘根 = %q", got)
	}
	if got, _ := Normalize(`\\nas\share\f.txt`); got != `\\nas\share\f.txt` {
		t.Errorf("UNC 不该被改写: %q", got)
	}
	rel, err := Normalize(`notes.txt`)
	if err != nil || !filepath.IsAbs(rel) {
		t.Errorf("相对路径要落到绝对路径: %q %v", rel, err)
	}
}

// 控制字符在文件名里是 Win32 直接拒掉的，但错误要到 rename 才炸，回包就成了
// rename_failed（"去关占用者"）。Agent 照着这句话去找占用进程，路径永远修不好。
func TestNormalizeNamesTheIllegalChar(t *testing.T) {
	for _, tc := range []struct {
		name, path, want string
	}{
		{"制表符", `C:\work\a	b.txt`, "制表符 (U+0009)"},
		{"换行", "C:\\work\\a\nb.txt", "换行 (U+000A)"},
		{"ESC", "C:\\work\\a\x1bb.txt", "U+001B"},
		{"NUL", "C:\\work\\a\x00b.txt", "NUL"},
		{"双引号", `C:\work\a"b.txt`, `"`},
		{"小于号", `C:\work\a<b.txt`, `<`},
		{"管道", `C:\work\a|b.txt`, `|`},
		{"问号", `C:\work\a?b.txt`, `?`},
		{"星号", `C:\work\a*b.txt`, `*`},
		// 目录段里也照样拦，否则错误要等到建目录那一步才出现
		{"目录段", "C:\\work\\a\tb\\x.txt", "制表符 (U+0009)"},
	} {
		_, err := Normalize(tc.path)
		if err == nil {
			t.Errorf("%s: Normalize(%q) 竟然放过了", tc.name, tc.path)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: 报错要点名是哪个字符（%s），得到 %q", tc.name, tc.want, err.Error())
		}
		if strings.Contains(err.Error(), "占用") {
			t.Errorf("%s: 别把调用方的笔误说成服务端文件被占用: %q", tc.name, err.Error())
		}
	}
}

// 反过来：真实能用的路径不能被这条新判定误伤。冒号尤其危险——盘符和 NTFS 备用数据流
// 都靠它，一律禁止会否掉一批能跑的调用。
func TestNormalizeKeepsLegalOddPaths(t *testing.T) {
	for _, path := range []string{
		`C:\Users\鲍勃 王\笔记 2.txt`,
		`C:\work\report.final.draft`,
		`C:\work\data.txt:notes`,
		`D:/Tools/../Build/out.exe`,
		`\\nas\共享\2026 年\账目.xlsx`,
		`C:\work\100%25_done`,
		`C:\work\带 空格 与 短横线-的文件`,
	} {
		if _, err := Normalize(path); err != nil {
			t.Errorf("Normalize(%q) 不该报错: %v", path, err)
		}
	}
	if got, _ := Normalize(`C:\work\data.txt:notes`); got != `C:\work\data.txt:notes` {
		t.Errorf("NTFS 流名要原样保留: %q", got)
	}
}

func TestDecodeTextNamesItsEncoding(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want string
		text string
	}{
		{"空文件", nil, "empty", ""},
		{"utf8", []byte("你好"), "utf-8", "你好"},
		{"utf8bom", append([]byte{0xef, 0xbb, 0xbf}, []byte("hi")...), "utf-8-bom", "hi"},
		{"utf16le", append([]byte{0xff, 0xfe}, []byte{0x60, 0x4f, 0x7d, 0x59}...), "utf-16le", "你好"},
		{"utf16be", append([]byte{0xfe, 0xff}, []byte{0x4f, 0x60, 0x59, 0x7d}...), "utf-16be", "你好"},
		// Notepad 的"ANSI"存盘，在中文机器上就是 cp936
		{"ansi", []byte{0xc4, 0xe3, 0xba, 0xc3}, "", "你好"},
	}
	for _, tc := range cases {
		text, enc := DecodeText(tc.raw)
		if text != tc.text {
			t.Errorf("%s: 解码 = %q, 期望 %q", tc.name, text, tc.text)
		}
		if tc.want != "" && enc != tc.want {
			t.Errorf("%s: encoding = %q, 期望 %q", tc.name, enc, tc.want)
		}
		if tc.name == "ansi" && !strings.HasPrefix(enc, "ansi-") {
			t.Errorf("ANSI 必须回写码页让 Agent 复核: %q", enc)
		}
	}
}

func TestListFiltersAndReportsTruncation(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("app.log", "one")
	write("app.txt", "two-and-a-bit")
	write("其它.log", "x")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}

	entries, matched, err := List(dir, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if matched != 4 || len(entries) != 4 {
		t.Fatalf("默认应列出全部: %d/%d", len(entries), matched)
	}
	for _, e := range entries {
		if e.Path == "" || filepath.Dir(e.Path) != filepath.Clean(dir) {
			t.Fatalf("条目要带回绝对路径: %+v", e)
		}
	}

	if entries, matched, _ = List(dir, ListOptions{Pattern: "*.log"}); matched != 2 || len(entries) != 2 {
		t.Fatalf("glob 过滤 = %d/%d", len(entries), matched)
	}
	// 中文机器上 Agent 常直接粘一段文件名，不带通配符时按子串命中
	if entries, matched, _ = List(dir, ListOptions{Pattern: "txt"}); matched != 1 || entries[0].Name != "app.txt" {
		t.Fatalf("子串过滤 = %d %v", matched, entries)
	}

	if _, matched, _ = List(dir, ListOptions{Pattern: "*.log", Limit: 1}); matched != 2 {
		t.Fatalf("Limit 只截条目数，matched 要说清真有多少: %d", matched)
	}

	bySize, _, err := List(dir, ListOptions{SortBy: "size", Desc: true, IncludeHidden: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(bySize); i++ {
		if bySize[i-1].Size < bySize[i].Size {
			t.Fatalf("size 倒序排错了: %+v", bySize)
		}
	}
	if bySize[0].Name != "app.txt" {
		t.Fatalf("最大文件应排第一: %+v", bySize)
	}

	if _, _, err := List(filepath.Join(dir, "nope"), ListOptions{}); !os.IsNotExist(err) {
		t.Errorf("缺目录应透传 ErrNotExist 让上层给出 not_found: %v", err)
	}
	if _, _, err := List(filepath.Join(dir, "app.log"), ListOptions{}); err == nil {
		t.Error("把文件当目录列要报错")
	}
}

func TestListSkipsHiddenUnlessAsked(t *testing.T) {
	dir := t.TempDir()
	visible := filepath.Join(dir, "keep.txt")
	hidden := filepath.Join(dir, "secret.tmp")
	for _, p := range []string{visible, hidden} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 隐藏位只能问 Shell 要，chmod 设不出 FILE_ATTRIBUTE_HIDDEN
	hiddenP, err := windows.UTF16PtrFromString(hidden)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(hiddenP, windows.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	if _, matched, err := List(dir, ListOptions{}); err != nil || matched != 1 {
		t.Fatalf("默认该跳过隐藏文件: %d %v", matched, err)
	}
	entries, matched, err := List(dir, ListOptions{IncludeHidden: true})
	if err != nil || matched != 2 {
		t.Fatalf("include_hidden 该看到两条: %d %v", matched, err)
	}
	var flagged int
	for _, e := range entries {
		if e.Hidden {
			flagged++
		}
	}
	if flagged != 1 {
		t.Errorf("Hidden 标记要如实反映属性: %+v", entries)
	}
}

func TestTailReadsFromTheEnd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.log")
	var b strings.Builder
	for i := 0; i < 5000; i++ {
		b.WriteString("0123456789abcdef\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, size, err := Tail(path, 64)
	if err != nil {
		t.Fatal(err)
	}
	if size != int64(len(b.String())) {
		t.Fatalf("size 该是文件全长: %d vs %d", size, len(b.String()))
	}
	if len(raw) != 64 || !strings.HasSuffix(string(raw), "abcdef\n") {
		t.Fatalf("倒读没读到尾部: %d %q", len(raw), string(raw))
	}
	if whole, size, err := Tail(path, 0); err != nil || size != int64(len(b.String())) || int64(len(whole)) != size {
		t.Errorf("maxBytes=0 表示整份都读回来: %d/%d %v", len(whole), size, err)
	}
	if _, _, err := Tail(filepath.Join(dir, "missing"), 10); !os.IsNotExist(err) {
		t.Errorf("缺文件应透传 ErrNotExist: %v", err)
	}
}

func TestStatAndDriveFree(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	roP, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(roP, windows.FILE_ATTRIBUTE_READONLY); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.SetFileAttributes(roP, windows.FILE_ATTRIBUTE_NORMAL) })

	e, err := Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if e.Size != 5 || e.IsDir || e.Name != "a.txt" || !e.ReadOnly {
		t.Fatalf("Stat 内容不对: %+v", e)
	}
	if e.Mtime.After(time.Now().Add(time.Minute)) {
		t.Errorf("mtime 不对: %v", e.Mtime)
	}
	// Lstat 看的是链接本身，两者对目录/普通文件应一致
	if l, lerr := Lstat(path); lerr != nil || l.Size != e.Size {
		t.Errorf("Lstat = %+v %v", l, lerr)
	}
	if _, err := Stat(path + ".nope"); !os.IsNotExist(err) {
		t.Errorf("缺路径应报 ErrNotExist: %v", err)
	}
	free, total, err := DriveFree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if total == 0 || free == 0 || free > total {
		t.Fatalf("盘容量读数不合理: free=%d total=%d", free, total)
	}
	if _, _, err := DriveFree(`relative\path`); err == nil {
		t.Error("没有盘符就该明确报错，而不是回 0")
	}
}

// TestRecycleSendsToTheBin is opt-in: a passing run really does drop an item in
// the operator's Recycle Bin, so a plain `go test ./...` must not do that
// silently. Run it with REMOTE_WIN_MCP_TEST_RECYCLE=1.
func TestRecycleSendsToTheBin(t *testing.T) {
	if os.Getenv("REMOTE_WIN_MCP_TEST_RECYCLE") != "1" {
		t.Skip("会往回收站里放东西，需要显式开启")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "recycle-me.txt")
	if err := os.WriteFile(file, []byte("回收站核对"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Recycle(file); err != nil {
		t.Fatalf("送回收站失败: %v", err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("Recycle 之后路径仍在: %v", err)
	}
	if err := Recycle(filepath.Join(dir, "never-existed")); err == nil {
		t.Error("删不存在的路径不该假装成功")
	}
}
