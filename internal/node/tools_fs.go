package node

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"remote-win-mcp/internal/winfs"
)

// registerFsTools exposes the file surface. Paths are not confined to a root —
// the operator opted into whole-disk access with --enable fs — so every
// destructive branch here has to say what it is about to do instead of being
// quietly narrowed.
func (n *Node) registerFsTools() {
	n.addTool(
		mcp.NewTool("list_dir",
			mcp.WithDescription("列目录：名称、绝对路径、大小、修改时间、隐藏/只读/重解析点标记。pattern 支持通配符（*.log）也支持纯子串。默认 400 条上限，返回的 matched 说明过滤后共有多少条，truncated 说明是否被截。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("path", mcp.Description("目录绝对路径；相对路径按服务端进程的工作目录解析"), mcp.Required()),
			mcp.WithString("pattern", mcp.Description("文件名过滤：glob（*.log）或纯子串（报告）都认。UIA 那边按名字过滤叫 name_contains，只认子串")),
			mcp.WithBoolean("include_hidden", mcp.Description("包含隐藏/系统文件，默认跳过")),
			mcp.WithInteger("limit", mcp.Description("最多返回多少条，默认 400")),
			mcp.WithString("sort_by", mcp.Enum("name", "mtime", "size", "dir"), mcp.Description("默认 name")),
			mcp.WithBoolean("desc", mcp.Description("倒序，默认 false；看最近改动的文件用 sort_by=mtime + desc=true")),
		),
		n.wrap("list_dir", n.toolListDir),
	)

	n.addTool(
		mcp.NewTool("stat_path",
			mcp.WithDescription("查一个路径是否存在、是文件还是目录、大小、修改时间、属性，以及所在盘的剩余空间。读写之前先问一句，比猜路径便宜。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("path", mcp.Required()),
		),
		n.wrap("stat_path", n.toolStatPath),
	)

	n.addTool(
		mcp.NewTool("read_file",
			mcp.WithDescription("读文本文件，自动识别 utf-8 / utf-8-bom / utf-16 / 系统 ANSI（中文机器上是 cp936），返回的 encoding 字段告诉你用的是哪种。mode=base64 读二进制。文件超过 --max-read-bytes 会拒绝并给出流式下载 URL；只想看结尾就带 tail_lines。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithString("path", mcp.Required()),
			mcp.WithInteger("max_bytes", mcp.Description("最多读多少字节，默认取服务端 --max-read-bytes")),
			mcp.WithInteger("head_lines", mcp.Description("只回前 N 行")),
			mcp.WithInteger("tail_lines", mcp.Description("只回后 N 行（从文件尾部倒读，适合大日志）")),
			mcp.WithString("mode", mcp.Enum("text", "base64"), mcp.Description("默认 text；二进制内容用 base64")),
		),
		n.wrap("read_file", n.toolReadFile),
	)

	n.addTool(
		mcp.NewTool("write_file",
			mcp.WithDescription("写文件。content 按 UTF-8 编码落盘（要 GBK/UTF-16 内容请用 content_b64 自己带字节）。目标已存在时默认拒绝，必须显式带 overwrite=true，或 backup=true 先备份再写；append=true 追加。写入走同目录临时文件 + rename，中途失败不会留下半截文件。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithOpenWorldHintAnnotation(true),
			mcp.WithString("path", mcp.Required()),
			mcp.WithString("content", mcp.Description("文本内容，与 content_b64 二选一")),
			mcp.WithString("content_b64", mcp.Description("base64 编码的任意字节内容")),
			mcp.WithBoolean("overwrite", mcp.Description("允许覆盖已有文件")),
			mcp.WithBoolean("append", mcp.Description("追加到文件末尾")),
			mcp.WithBoolean("backup", mcp.Description("写之前把原文件复制为 <name>.bak-时间戳")),
			mcp.WithBoolean("mkdir", mcp.Description("父目录不存在时先创建，默认 true")),
		),
		n.wrap("write_file", n.toolWriteFile),
	)

	n.addTool(
		mcp.NewTool("delete_file",
			mcp.WithDescription("删除文件，或整个目录。默认走 SHFileOperationW 进回收站——这是 Windows 上唯一可恢复的删法，目录也能整体回收。permanent=true 才是彻底删除（不可恢复），删目录时需同时带 recursive=true。默认被 --confirm-tools 要求 confirm=true。"),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithOpenWorldHintAnnotation(true),
			mcp.WithString("path", mcp.Required()),
			mcp.WithBoolean("permanent", mcp.Description("不进回收站，直接抹掉")),
			mcp.WithBoolean("recursive", mcp.Description("permanent 删目录时需要它")),
			mcp.WithBoolean("confirm", mcp.Description("确认已得到人类授权")),
		),
		n.wrap("delete_file", n.toolDeleteFile),
	)

	n.addTool(
		mcp.NewTool("file_url",
			mcp.WithDescription("生成大文件用的 HTTP 端点地址：GET /files/get 下载（支持 Range 断点续传），PUT /files/upload 上传。MCP 消息里塞 base64 会撑爆上下文，几百 MB 的东西走这两个端点。返回的 url 需带 Authorization 头使用，具体命令已给好。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("path", mcp.Required()),
			mcp.WithString("op", mcp.Enum("download", "upload"), mcp.Description("默认 download")),
		),
		n.wrap("file_url", n.toolFileURL),
	)
}

// pathArg normalizes a caller-supplied path.
func pathArg(req mcp.CallToolRequest, name string) (string, error) {
	p, err := winfs.Normalize(req.GetString(name, ""))
	if err != nil {
		return "", newToolError("bad_path", fmt.Sprintf("%s 不可用: %v", name, err),
			"传绝对路径，如 D:\\work\\app.log；UNC 写 \\\\host\\share\\f")
	}
	return p, nil
}

// pathWarnings flags the locations where an innocent-looking write hurts, without
// blocking them: the operator decided this node may reach the whole disk.
func pathWarnings(path string, op string) []string {
	var w []string
	low := strings.ToLower(path)
	for _, sensitive := range []string{`\windows\`, `\system32\`, `\boot\`, `\program files`, `pagefile.sys`, `\winnt\`} {
		if strings.Contains(low, sensitive) {
			w = append(w, fmt.Sprintf("%s 位于系统关键路径 %q 下，改错会影响整机", op, strings.Trim(sensitive, `\`)))
			break
		}
	}
	if e, err := winfs.Lstat(path); err == nil {
		if e.ReadOnly {
			w = append(w, "目标带只读属性，写入/删除可能失败：先attrib -r 或让操作员处理")
		}
		if e.ReparsePoint {
			w = append(w, "目标是符号链接/junction，操作会落到链接指向的位置")
		}
	}
	return w
}

func (n *Node) toolListDir(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("list_dir") {
		return result{}, errDisabled("list_dir")
	}
	dir, err := pathArg(args.req, "path")
	if err != nil {
		return result{}, err
	}
	o := winfs.ListOptions{
		Pattern:       args.req.GetString("pattern", ""),
		IncludeHidden: args.req.GetBool("include_hidden", false),
		Limit:         args.req.GetInt("limit", 400),
		SortBy:        args.req.GetString("sort_by", "name"),
		Desc:          args.req.GetBool("desc", false),
	}
	entries, matched, err := winfs.List(dir, o)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return result{}, newToolError("not_found", fmt.Sprintf("目录不存在: %s", dir),
				"先用 stat_path 确认路径，或从盘根 list_dir 往下找")
		}
		if errors.Is(err, fs.ErrPermission) {
			return result{}, newToolError("permission_denied", fmt.Sprintf("无权读取 %s: %v", dir, err),
				"以管理员运行被控机服务，或换一个能读的目录")
		}
		return result{}, err
	}
	out := map[string]any{
		"ok": true, "action": "list_dir", "path": dir,
		"count": len(entries), "matched": matched, "truncated": matched > len(entries),
		"entries": entries,
	}
	if o.Pattern != "" {
		out["pattern"] = o.Pattern
	}
	if w := pathWarnings(dir, "列目录"); len(w) > 0 {
		out["warnings"] = w
	}
	return jsonResult(out), nil
}

func (n *Node) toolStatPath(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("stat_path") {
		return result{}, errDisabled("stat_path")
	}
	path, err := pathArg(args.req, "path")
	if err != nil {
		return result{}, err
	}
	out := map[string]any{"ok": true, "action": "stat_path", "path": path, "exists": false}
	e, err := winfs.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if _, lerr := winfs.Lstat(path); lerr == nil {
				// A dangling link is worth reporting as such rather than "missing".
				out["exists"] = false
				out["reparse_point"] = true
				out["note"] = "路径是一个指向不存在目标的链接"
				return jsonResult(out), nil
			}
			return jsonResult(out), nil
		}
		return result{}, err
	}
	out["exists"] = true
	out["entry"] = e
	if free, total, derr := winfs.DriveFree(path); derr == nil {
		out["drive"] = map[string]any{
			"volume":      filepath.VolumeName(path),
			"free_bytes":  free,
			"total_bytes": total,
			"used_pct":    percent(total-free, total),
		}
	}
	if e.IsDir {
		if entries, matched, lerr := winfs.List(path, winfs.ListOptions{Limit: 1, IncludeHidden: true}); lerr == nil {
			out["first_entry_sample"] = entries
			out["listed_at_least"] = matched
		}
	}
	return jsonResult(out), nil
}

func percent(part, whole uint64) float64 {
	if whole == 0 {
		return 0
	}
	return float64(int(float64(part)/float64(whole)*10000)) / 100
}

func (n *Node) toolReadFile(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("read_file") {
		return result{}, errDisabled("read_file")
	}
	path, err := pathArg(args.req, "path")
	if err != nil {
		return result{}, err
	}
	e, err := winfs.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return result{}, newToolError("not_found", fmt.Sprintf("文件不存在: %s", path),
				"用 stat_path 或 list_dir 确认真实路径")
		}
		return result{}, err
	}
	if e.IsDir {
		return result{}, newToolError("is_a_dir", fmt.Sprintf("%s 是目录", path), "改用 list_dir")
	}

	want := n.cfg.MaxReadBytes
	if m := args.req.GetInt("max_bytes", -1); m >= 0 {
		want = m
	}
	head := args.req.GetInt("head_lines", 0)
	tail := args.req.GetInt("tail_lines", 0)
	mode := args.req.GetString("mode", "text")

	// tail_lines reads backwards from the end, so a 2GB log stays affordable
	// within the same byte budget.
	limit := int64(want)
	if e.Size > limit && tail > 0 && head == 0 && mode == "text" {
		raw, size, terr := winfs.Tail(path, want)
		if terr != nil {
			return result{}, terr
		}
		text, enc := winfs.DecodeText(raw)
		lines := dropTrailingBlank(strings.Split(text, "\n"))
		if len(lines) > tail {
			lines = lines[len(lines)-tail:]
		}
		return jsonResult(map[string]any{
			"ok": true, "action": "read_file", "path": path, "encoding": enc,
			"size": size, "returned_bytes": len(raw), "tail_lines": tail,
			"partial": true, "content": strings.Join(lines, "\n"),
		}), nil
	}

	if e.Size > int64(want) {
		return result{}, newToolError("file_too_large",
			fmt.Sprintf("%s 有 %d 字节，超过本次可内联的 %d 字节", path, e.Size, want),
			n.readTooLargeHint(path, n.downloadURL(args.host, args.scheme, path), want))
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return result{}, newToolError("permission_denied", "无权读取 "+path,
				"文件可能被占用或需要管理员权限；以管理员重启服务端，或先复制一份再读")
		}
		return result{}, err
	}
	sum := sha256.Sum256(raw)
	out := map[string]any{
		"ok": true, "action": "read_file", "path": path,
		"size": e.Size, "mtime": e.Mtime, "sha256": hex.EncodeToString(sum[:]),
		"returned_bytes": len(raw), "partial": false,
	}
	if mode == "base64" {
		out["encoding"] = "base64"
		out["content_b64"] = base64.StdEncoding.EncodeToString(raw)
	} else {
		text, enc := winfs.DecodeText(raw)
		out["encoding"] = enc
		out["content"] = text
		out["lines_total"] = strings.Count(text, "\n") + 1
		if head > 0 || tail > 0 {
			keep := dropTrailingBlank(strings.Split(text, "\n"))
			if head > 0 && len(keep) > head {
				keep = keep[:head]
			}
			if head == 0 && tail > 0 && len(keep) > tail {
				keep = keep[len(keep)-tail:]
			}
			out["content"] = strings.Join(keep, "\n")
			out["partial"] = true
		}
		var warnings []string
		if looksBinary(raw) {
			warnings = append(warnings, "内容里有大量控制字符，可能是二进制文件；改带 mode=base64 更稳")
		}
		warnings = append(warnings, pathWarnings(path, "读取")...)
		if len(warnings) > 0 {
			out["warnings"] = warnings
		}
	}
	return jsonResult(out), nil
}

// dropTrailingBlank removes the empty element a normal trailing newline leaves
// behind, so tail_lines=1 on a text file returns that last real line.
func dropTrailingBlank(lines []string) []string {
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		return lines[:len(lines)-1]
	}
	return lines
}

// readTooLargeHint gives the agent a concrete way out instead of a dead end.
func (n *Node) readTooLargeHint(path, dl string, want int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "三条路：带 tail_lines/head_lines 只看一部分；带更大的 max_bytes（上限 --max-read-bytes=%d）；或走流式下载 ", want)
	b.WriteString(dl + "（支持 Range，配 Authorization 头，用 file_url 拿完整命令）")
	return b.String()
}

func looksBinary(raw []byte) bool {
	var nul, ctrl int
	for i, b := range raw {
		if i > 4096 {
			break
		}
		if b == 0 {
			nul++
		} else if b < 9 || (b > 13 && b < 32) {
			ctrl++
		}
	}
	return nul+ctrl > 8
}

func (n *Node) toolWriteFile(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("write_file") {
		return result{}, errDisabled("write_file")
	}
	path, err := pathArg(args.req, "path")
	if err != nil {
		return result{}, err
	}
	req := args.req
	text, hasText := req.GetArguments()["content"].(string)
	b64, hasB64 := req.GetArguments()["content_b64"].(string)
	if hasText == hasB64 {
		return result{}, newToolError("bad_content", "content 与 content_b64 必须恰好给一个",
			"文本用 content，二进制或指定编码的字节用 content_b64")
	}
	var payload []byte
	encoding := "utf-8"
	if hasB64 {
		payload, err = base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return result{}, newToolError("bad_base64", "content_b64 解码失败: "+err.Error(),
				"确认没有换行符以外的空白或截断")
		}
		encoding = "raw-bytes"
	} else {
		payload = []byte(text)
	}

	appendMode := req.GetBool("append", false)
	overwrite := req.GetBool("overwrite", false)
	mkdir := req.GetBool("mkdir", true)
	backup := req.GetBool("backup", false)

	var warnings []string
	existing, statErr := winfs.Stat(path)
	switch {
	case statErr == nil && existing.IsDir:
		return result{}, newToolError("is_a_dir", fmt.Sprintf("%s 是目录，不能当文件写", path), "换一个文件路径")
	case statErr == nil && existing.Size > 0 && !appendMode && !overwrite && !backup:
		return result{}, newToolError("file_exists",
			fmt.Sprintf("%s 已存在且有 %d 字节，覆盖会丢掉原内容", path, existing.Size),
			"确实要覆盖就带 overwrite=true；想保住旧内容带 backup=true（会先复制成 .bak-时间戳）")
	case statErr == nil && backup:
		dest := fmt.Sprintf("%s.bak-%s", path, time.Now().Format("20060102-150405"))
		if err := copyFile(path, dest); err != nil {
			return result{}, fmt.Errorf("备份到 %s 失败: %w", dest, err)
		}
		warnings = append(warnings, "已备份原文件到 "+dest)
	case statErr == nil && appendMode:
		warnings = append(warnings, fmt.Sprintf("追加到已有 %d 字节之后", existing.Size))
	}

	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); err != nil {
		if !mkdir {
			return result{}, newToolError("missing_dir", fmt.Sprintf("目录不存在: %s", dir),
				"带 mkdir=true 让服务端创建，或先确认路径")
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return result{}, fmt.Errorf("创建目录 %s 失败: %w", dir, err)
		}
		warnings = append(warnings, "已创建目录 "+dir)
	}

	written, err := n.writeAtomic(path, payload, appendMode)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return result{}, newToolError("permission_denied", "无权写入 "+path+": "+err.Error(),
				"目标可能需要管理员权限，或文件正被占用")
		}
		return result{}, err
	}
	if appendMode && existing != nil && statErr == nil {
		written += existing.Size
	}
	sum := sha256.Sum256(payload)
	out := map[string]any{
		"ok": true, "action": "write_file", "path": path,
		"bytes_written": written, "mode": pickMode(appendMode, overwrite),
		"encoding": encoding, "payload_sha256": hex.EncodeToString(sum[:]),
		"existed_before": statErr == nil,
	}
	if statErr == nil && existing != nil {
		out["previous_size"] = existing.Size
	}
	out["mtime"] = time.Now().Format(time.RFC3339)
	if w := pathWarnings(path, "写入"); len(w) > 0 {
		warnings = append(warnings, w...)
	}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	return jsonResult(out), nil
}

func pickMode(appendMode, overwrite bool) string {
	switch {
	case appendMode:
		return "append"
	case overwrite:
		return "overwrite"
	default:
		return "create"
	}
}

// writeAtomic lands the bytes through a sibling temp file, then renames. A crash
// mid-write leaves the old file intact instead of a truncated one.
func (n *Node) writeAtomic(path string, payload []byte, appendMode bool) (int64, error) {
	if appendMode {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return 0, err
		}
		n, err := f.Write(payload)
		cerr := f.Close()
		if err != nil {
			return int64(n), err
		}
		return int64(n), cerr
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".rwm-write-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	written, err := tmp.Write(payload)
	if err == nil {
		err = tmp.Sync()
	}
	tmp.Close()
	if err != nil {
		return 0, err
	}
	// Rename cannot replace an open file on Windows, so surface that clearly.
	if err := os.Rename(tmpName, path); err != nil {
		return 0, fmt.Errorf("落盘到 %s 失败（文件可能正被其它程序占用）: %w", path, err)
	}
	return int64(written), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	cerr := out.Close()
	if err != nil {
		return err
	}
	return cerr
}

func (n *Node) toolDeleteFile(ctx context.Context, args callArgs) (result, error) {
	name := "delete_file"
	if !n.gate.Allowed(name) {
		return result{}, errDisabled(name)
	}
	if n.gate.NeedsConfirm(name) && !args.req.GetBool("confirm", false) {
		path, _ := winfs.Normalize(args.req.GetString("path", ""))
		return result{}, errNeedsConfirm(name, "会从被控机上删掉 "+path)
	}
	path, err := pathArg(args.req, "path")
	if err != nil {
		return result{}, err
	}
	e, err := winfs.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return result{}, newToolError("not_found", fmt.Sprintf("要删的东西不存在: %s", path),
				"确认一下路径，或把它当已删除处理")
		}
		return result{}, err
	}

	permanent := args.req.GetBool("permanent", false)
	recursive := args.req.GetBool("recursive", false)
	var warnings []string
	if e.ReadOnly {
		warnings = append(warnings, "目标带只读属性")
	}
	if e.IsDir {
		warnings = append(warnings, "目标是目录"+pickDirSizeNote(path))
	}
	if w := pathWarnings(path, "删除"); len(w) > 0 {
		warnings = append(warnings, w...)
	}

	out := map[string]any{
		"ok": true, "action": name, "path": path, "is_dir": e.IsDir, "size": e.Size,
	}
	if permanent {
		if e.IsDir && !recursive {
			return result{}, newToolError("needs_recursive",
				fmt.Sprintf("%s 是目录，彻底删除需要 recursive=true", path),
				"想保住可恢复性就别带 permanent，直接让它进回收站")
		}
		if err := os.RemoveAll(path); err != nil {
			if errors.Is(err, fs.ErrPermission) {
				return result{}, newToolError("permission_denied", "无权删除 "+path+": "+err.Error(),
					"可能被占用或需要管理员权限")
			}
			return result{}, err
		}
		out["mode"] = "permanent"
		out["recoverable"] = false
	} else {
		if err := winfs.Recycle(path); err != nil {
			var aborted *winfs.AbortedError
			if errors.As(err, &aborted) {
				return result{}, newToolError("delete_aborted", "删除被中止: "+path,
					"通常是弹了确认框或 Shell 拒绝；带 permanent=true 可绕过回收站")
			}
			return result{}, newToolError("recycle_failed",
				fmt.Sprintf("送回收站失败（%v）；网络盘、可移动盘或被占用时常见", err),
				"确认可以不可恢复地删除后，带 permanent=true 重发（删目录还要 recursive=true）")
		}
		if _, stillThere := winfs.Stat(path); stillThere == nil {
			out["mode"] = "recycle"
			out["status"] = "partial"
			out["note"] = "已送回收站但路径仍存在（可能是部分删除），再 stat_path 确认一次"
		} else {
			out["mode"] = "recycle"
			out["recoverable"] = true
		}
	}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	if free, total, derr := winfs.DriveFree(path); derr == nil {
		out["drive_free_bytes"] = free
		_ = total
	}
	return jsonResult(out), nil
}

func pickDirSizeNote(dir string) string {
	entries, matched, err := winfs.List(dir, winfs.ListOptions{Limit: 50, IncludeHidden: true})
	if err != nil {
		return "（读不了内容）"
	}
	var total int64
	for _, e := range entries {
		total += e.Size
	}
	if matched > len(entries) {
		return fmt.Sprintf("，前 %d 条合计 %s（还有更多未统计）", len(entries), humanBytes(total))
	}
	return fmt.Sprintf("，内含 %d 项合计 %s", matched, humanBytes(total))
}

func humanBytes(v int64) string {
	switch {
	case v >= 1<<30:
		return fmt.Sprintf("%.1fGB", float64(v)/(1<<30))
	case v >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(v)/(1<<20))
	case v >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(v)/(1<<10))
	default:
		return fmt.Sprintf("%dB", v)
	}
}

func (n *Node) toolFileURL(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("file_url") {
		return result{}, errDisabled("file_url")
	}
	path, err := pathArg(args.req, "path")
	if err != nil {
		return result{}, err
	}
	op := args.req.GetString("op", "download")
	out := map[string]any{"ok": true, "action": "file_url", "path": path, "op": op}
	if op == "upload" {
		url := n.uploadURL(args.host, args.scheme, path)
		out["url"] = url
		out["method"] = "PUT"
		out["command"] = fmt.Sprintf(`curl -X PUT -T "%s" -H "Authorization: Bearer $REMOTE_WIN_MCP_TOKEN" "%s"`,
			"local-file", url)
		if n.cfg.MaxUploadBytes > 0 {
			out["max_bytes"] = n.cfg.MaxUploadBytes
		}
		out["note"] = "服务端边收边写临时文件，校验 sha256 后再 rename 就位；目标已存在会被拒绝，除非带 ?overwrite=1"
	} else {
		url := n.downloadURL(args.host, args.scheme, path)
		out["url"] = url
		out["method"] = "GET"
		out["command"] = fmt.Sprintf(`curl -H "Authorization: Bearer $REMOTE_WIN_MCP_TOKEN" -o "out.bin" "%s"`, url)
		if e, err := winfs.Stat(path); err == nil {
			out["size"] = e.Size
			out["mtime"] = e.Mtime
			out["is_dir"] = e.IsDir
			if e.IsDir {
				out["warnings"] = []string{"这是一个目录，下载端点只发文件；要整目录先在服务端 run_command 打个 zip"}
			}
		}
		out["note"] = "支持 Range 头断点续传；服务端返回 X-File-Sha256 小文件校验值"
	}
	if n.cfg.AllowQueryToken {
		out["query_token"] = "本机开了 --allow-query-token，可以在 URL 上加 ?token=<TOKEN> 省去请求头（会进服务端审计日志）"
	} else {
		out["auth"] = "必须带 Authorization: Bearer <token> 头；token 不放 URL 是刻意的，避免落到日志与历史记录里"
	}
	return jsonResult(out), nil
}
