package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"remote-win-mcp/internal/winfs"
)

func p2Config(t *testing.T, enable, confirm []string) *Config {
	t.Helper()
	dir := t.TempDir()
	return &Config{
		Listen:            "127.0.0.1:0",
		Token:             "p2-test-token",
		Enable:            enable,
		ConfirmTools:      confirm,
		AuditPath:         filepath.Join(dir, "audit.jsonl"),
		SaveDir:           dir,
		MaxReadBytes:      4096,
		ExecTimeoutSec:    60,
		ExecMaxTimeoutSec: 120,
		ExecMaxOutput:     4096,
		JobLogDir:         filepath.Join(dir, "jobs"),
		JobTTLMin:         60,
		StartedAt:         time.Now(),
	}
}

func p2Node(t *testing.T, enable, confirm []string) (*Node, *Config) {
	t.Helper()
	cfg := p2Config(t, enable, confirm)
	n, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = n.audit.Close(); n.jobs.Close() })
	return n, cfg
}

func argReq(args map[string]any) mcp.CallToolRequest {
	r := mcp.CallToolRequest{}
	r.Params.Arguments = args
	return r
}

// decodeResult runs a handler and parses its JSON text back out.
func decodeResult(t *testing.T, err error, res result) map[string]any {
	t.Helper()
	if err != nil {
		// A refusal is a *toolError whose payload the wrapper would serialise; the
		// handler itself returns the error, so surface it for reason assertions.
		if te, ok := asToolError(err); ok {
			return map[string]any{"__reason": te.Reason, "__hint": te.Hint, "__error": te.Error()}
		}
		t.Fatalf("handler 失败: %v", err)
	}
	var out map[string]any
	if jerr := json.Unmarshal([]byte(res.text), &out); jerr != nil {
		t.Fatalf("结果不是 JSON: %v / %q", jerr, res.text)
	}
	return out
}

func reason(t *testing.T, err error, res result) string {
	t.Helper()
	if te, ok := asToolError(err); ok {
		return te.Reason
	}
	if err != nil {
		t.Fatalf("非门禁错误: %v", err)
	}
	return ""
}

func TestExecFsGroupsOffByDefault(t *testing.T) {
	n, cfg := p2Node(t, []string{"screen", "input", "window", "power"}, []string{"run_command"})
	_, err := n.toolRunCommand(context.Background(), callArgs{req: argReq(map[string]any{"command": "echo hi", "confirm": true})})
	if te, ok := asToolError(err); !ok || te.Reason != "capability_disabled" {
		t.Fatalf("未启用 exec 时 run_command 必须拒绝: %v", err)
	}
	te, ok := asToolError(err)
	if !ok || !strings.Contains(te.Hint, "--enable") {
		t.Errorf("提示要说明怎么开: %+v", te)
	}
	if _, lerr := n.toolListDir(context.Background(), callArgs{req: argReq(map[string]any{"path": cfg.SaveDir})}); lerr == nil {
		t.Fatal("未启用 fs 时 list_dir 必须拒绝")
	}
	got := strings.Join(n.gate.AvailableTools(), ",")
	for _, tool := range []string{"run_command", "list_dir", "read_file", "write_file", "delete_file", "file_url"} {
		if strings.Contains(got, tool) {
			t.Errorf("未启用的工具不该出现在 health.capabilities 里: %s", tool)
		}
	}
}

func TestExecConfirmGateIsPerTool(t *testing.T) {
	n, _ := p2Node(t, []string{"exec", "fs"}, []string{"run_command", "delete_file"})
	res, err := n.toolRunCommand(context.Background(), callArgs{req: argReq(map[string]any{"command": "echo hi"})})
	if r := reason(t, err, res); r != "confirmation_required" {
		t.Fatalf("run_command 默认应要 confirm，得到 %q", r)
	}
	// kill_job 不在名单里：它只是收尾，不该也卡一道确认
	if _, err := n.toolKillJob(context.Background(), callArgs{req: argReq(map[string]any{"job_id": "nope"})}); reason(t, err, result{}) != "job_not_found" {
		t.Fatalf("kill_job 不该被确认拦下: %v", err)
	}
}

func TestRunCommandEchoAndBackground(t *testing.T) {
	n, _ := p2Node(t, []string{"exec"}, nil)
	res, err := n.toolRunCommand(context.Background(), callArgs{
		req:    argReq(map[string]any{"command": "echo p2-echo-ok", "confirm": true}),
		peer:   "127.0.0.1",
		scheme: "http",
	})
	out := decodeResult(t, err, res)
	if out["status"] != "ok" || out["exit_code"].(float64) != 0 {
		t.Fatalf("echo 应成功: %v", out)
	}
	if !strings.Contains(out["stdout"].(string), "p2-echo-ok") {
		t.Fatalf("stdout 不对: %v", out["stdout"])
	}
	if out["shell"] != "cmd" {
		t.Errorf("默认 shell 应是 cmd，得到 %v", out["shell"])
	}
	if cp, ok := out["output_codepage"].(float64); !ok || cp == 0 {
		t.Errorf("必须回写码页，让 Agent 知道解码依据: %v", out["output_codepage"])
	}

	res, err = n.toolRunCommand(context.Background(), callArgs{
		req: argReq(map[string]any{"command": "exit 5", "confirm": true}),
	})
	out = decodeResult(t, err, res)
	if out["ok"] != false || out["exit_code"].(float64) != 5 {
		t.Fatalf("非零退出码要如实回传: %v", out)
	}

	res, err = n.toolRunCommand(context.Background(), callArgs{
		req: argReq(map[string]any{"command": "Start-Sleep 30", "shell": "powershell", "confirm": true, "timeout_seconds": 1}),
	})
	out = decodeResult(t, err, res)
	if out["status"] != "timeout" || out["timed_out"] != true {
		t.Fatalf("超时应报 timeout: %v", out)
	}
	if out["exit_code"] != nil {
		t.Errorf("被杀掉的命令不该给出误导性退出码: %v", out["exit_code"])
	}
	if !strings.Contains(out["hint"].(string), "background=true") {
		t.Errorf("超时提示要给出路: %v", out["hint"])
	}

	res, err = n.toolRunCommand(context.Background(), callArgs{
		req: argReq(map[string]any{"command": "echo bg", "confirm": true, "background": true}),
	})
	out = decodeResult(t, err, res)
	id, _ := out["job_id"].(string)
	if id == "" {
		t.Fatalf("background=true 要返回 job_id: %v", out)
	}
	res, err = n.toolJobStatus(context.Background(), callArgs{req: argReq(map[string]any{"job_id": id})})
	out = decodeResult(t, err, res)
	job := out["job"].(map[string]any)
	if job["status"] == nil {
		t.Fatalf("job_status 缺状态: %v", out)
	}
	deadline := time.Now().Add(20 * time.Second)
	for job["status"] == "running" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		res, err = n.toolJobStatus(context.Background(), callArgs{req: argReq(map[string]any{"job_id": id})})
		out = decodeResult(t, err, res)
		job = out["job"].(map[string]any)
	}
	if job["status"] != "exited" {
		t.Fatalf("后台任务应收敛到 exited: %v", job)
	}

	res, err = n.toolJobLogs(context.Background(), callArgs{req: argReq(map[string]any{"job_id": id, "stream": "out"})})
	out = decodeResult(t, err, res)
	if !strings.Contains(stringify(out["stdout"]), "bg") {
		t.Fatalf("job_logs 读不到输出: %v", out)
	}

	res, err = n.toolJobStatus(context.Background(), callArgs{req: argReq(map[string]any{"job_id": "j-does-not-exist"})})
	if r := reason(t, err, res); r != "job_not_found" {
		t.Fatalf("未知 job_id 应报 job_not_found，得到 %q", r)
	}
}

func TestRunCommandRejectsBadArgs(t *testing.T) {
	n, _ := p2Node(t, []string{"exec"}, nil)
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"空命令", map[string]any{"command": "   ", "confirm": true}, "bad_command"},
		{"不存在的 cwd", map[string]any{"command": "echo x", "confirm": true, "cwd": `D:\definitely\not\here-xyz`}, "bad_cwd"},
		{"超过上限的超时", map[string]any{"command": "echo x", "confirm": true, "timeout_seconds": 99999}, "timeout_too_large"},
	}
	for _, tc := range cases {
		res, err := n.toolRunCommand(context.Background(), callArgs{req: argReq(tc.args)})
		if r := reason(t, err, res); r != tc.want {
			t.Errorf("%s: reason = %q, 期望 %q", tc.name, r, tc.want)
		}
	}
}

func TestFileToolsRoundTrip(t *testing.T) {
	n, cfg := p2Node(t, []string{"fs"}, []string{"delete_file"})
	dir := filepath.Join(cfg.SaveDir, "p2files")
	target := filepath.Join(dir, "note.txt")

	res, err := n.toolWriteFile(context.Background(), callArgs{
		req: argReq(map[string]any{"path": target, "content": "第一行\n第二行\n"}),
	})
	out := decodeResult(t, err, res)
	if out["ok"] != true || out["bytes_written"].(float64) != float64(len("第一行\n第二行\n")) {
		t.Fatalf("写入结果不对: %v", out)
	}
	if out["mode"] != "create" {
		t.Errorf("新建文件 mode 应为 create: %v", out["mode"])
	}
	// 父目录是脚本给的临时路径下不存在的目录，mkdir 默认打开
	if _, statErr := os.Stat(target); statErr != nil {
		t.Fatalf("文件没落盘: %v", statErr)
	}

	// 已存在且非空，未带 overwrite/backup 时必须拒绝，这是防覆盖的唯一硬门
	res, err = n.toolWriteFile(context.Background(), callArgs{
		req: argReq(map[string]any{"path": target, "content": "覆盖我"}),
	})
	if r := reason(t, err, res); r != "file_exists" {
		t.Fatalf("重复写入应要显式 overwrite，得到 %q", r)
	}

	res, err = n.toolWriteFile(context.Background(), callArgs{
		req: argReq(map[string]any{"path": target, "content": "覆盖我\n", "backup": true}),
	})
	out = decodeResult(t, err, res)
	if out["ok"] != true {
		t.Fatalf("backup=true 应放行: %v", out)
	}
	baks, _ := filepath.Glob(target + ".bak-*")
	if len(baks) != 1 {
		t.Fatalf("应留下一份备份，找到 %v", baks)
	}

	res, err = n.toolWriteFile(context.Background(), callArgs{
		req: argReq(map[string]any{"path": target, "content": "追加行\n", "append": true}),
	})
	out = decodeResult(t, err, res)
	if out["mode"] != "append" {
		t.Fatalf("append 模式没生效: %v", out)
	}

	res, err = n.toolReadFile(context.Background(), callArgs{req: argReq(map[string]any{"path": target})})
	out = decodeResult(t, err, res)
	if out["encoding"] != "utf-8" {
		t.Fatalf("编码识别不对: %v", out["encoding"])
	}
	if !strings.Contains(stringify(out["content"]), "追加行") {
		t.Fatalf("内容不对: %v", out["content"])
	}
	if stringify(out["sha256"]) == "" {
		t.Error("read_file 应回 sha256 以便与 /files 下载比对")
	}

	res, err = n.toolReadFile(context.Background(), callArgs{req: argReq(map[string]any{"path": target, "tail_lines": 1})})
	out = decodeResult(t, err, res)
	if !strings.Contains(stringify(out["content"]), "追加行") || strings.Contains(stringify(out["content"]), "覆盖我") {
		t.Fatalf("tail_lines 只该留最后一行: %v", out["content"])
	}

	res, err = n.toolListDir(context.Background(), callArgs{req: argReq(map[string]any{"path": dir, "pattern": "*.txt"})})
	out = decodeResult(t, err, res)
	entries, _ := out["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("pattern 过滤不对: %v", out)
	}
	first := entries[0].(map[string]any)
	if first["name"] != "note.txt" || first["is_dir"] != false {
		t.Fatalf("条目内容不对: %v", first)
	}

	res, err = n.toolStatPath(context.Background(), callArgs{req: argReq(map[string]any{"path": target})})
	out = decodeResult(t, err, res)
	if out["exists"] != true {
		t.Fatalf("stat_path 应存在: %v", out)
	}
	if _, has := out["drive"]; !has {
		t.Errorf("stat_path 应带上所在盘剩余空间: %v", out)
	}

	res, err = n.toolDeleteFile(context.Background(), callArgs{req: argReq(map[string]any{"path": target})})
	if r := reason(t, err, res); r != "confirmation_required" {
		t.Fatalf("delete_file 默认要 confirm，得到 %q", r)
	}
	res, err = n.toolDeleteFile(context.Background(), callArgs{req: argReq(map[string]any{"path": target, "permanent": true, "confirm": true})})
	out = decodeResult(t, err, res)
	if out["mode"] != "permanent" || out["recoverable"] != false {
		t.Fatalf("彻底删除的回报不对: %v", out)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("删除后文件仍在: %v", statErr)
	}

	res, err = n.toolDeleteFile(context.Background(), callArgs{req: argReq(map[string]any{"path": target, "permanent": true, "confirm": true})})
	if r := reason(t, err, res); r != "not_found" {
		t.Fatalf("删第二次应报 not_found，得到 %q", r)
	}
}

func TestReadFileEncodingAndLimits(t *testing.T) {
	n, cfg := p2Node(t, []string{"fs"}, nil)
	// 你好 in cp936 — what Notepad's "ANSI" save produces on a Chinese Windows.
	gbk := filepath.Join(cfg.SaveDir, "gbk.txt")
	if err := os.WriteFile(gbk, []byte{0xc4, 0xe3, 0xba, 0xc3}, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := n.toolReadFile(context.Background(), callArgs{req: argReq(map[string]any{"path": gbk})})
	out := decodeResult(t, err, res)
	if out["content"] != "你好" {
		t.Fatalf("ANSI 解码失败: %v", out)
	}
	if !strings.HasPrefix(stringify(out["encoding"]), "ansi-") {
		t.Fatalf("应标明用的是系统 ANSI 码页: %v", out["encoding"])
	}

	big := filepath.Join(cfg.SaveDir, "big.log")
	if err := os.WriteFile(big, bytes.Repeat([]byte("0123456789abcdef\n"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = n.toolReadFile(context.Background(), callArgs{req: argReq(map[string]any{"path": big})})
	if r := reason(t, err, res); r != "file_too_large" {
		t.Fatalf("超过 --max-read-bytes 应拒绝内联，得到 %q", r)
	}
	te, _ := asToolError(err)
	if !strings.Contains(te.Hint, "/files/get") || !strings.Contains(te.Hint, "tail_lines") {
		t.Fatalf("拒绝要给出路（下载端点或只看尾部）: %q", te.Hint)
	}
	// 同一个大文件，tail_lines 从尾部读，不受内联上限约束
	res, err = n.toolReadFile(context.Background(), callArgs{req: argReq(map[string]any{"path": big, "tail_lines": 3})})
	out = decodeResult(t, err, res)
	if out["partial"] != true || out["size"].(float64) <= 4096 {
		t.Fatalf("tail_lines 该走倒读: %v", out)
	}

	bin := filepath.Join(cfg.SaveDir, "blob.bin")
	if err := os.WriteFile(bin, []byte{0, 1, 2, 0, 0, 255}, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = n.toolReadFile(context.Background(), callArgs{req: argReq(map[string]any{"path": bin, "mode": "base64"})})
	out = decodeResult(t, err, res)
	if out["encoding"] != "base64" || stringify(out["content_b64"]) == "" {
		t.Fatalf("base64 模式没回内容: %v", out)
	}
}

func TestWriteFileBase64AndDirGuards(t *testing.T) {
	n, cfg := p2Node(t, []string{"fs"}, nil)
	target := filepath.Join(cfg.SaveDir, "raw.bin")
	res, err := n.toolWriteFile(context.Background(), callArgs{
		req: argReq(map[string]any{"path": target, "content": "x", "content_b64": "AAEC/w=="}),
	})
	if r := reason(t, err, res); r != "bad_content" {
		t.Fatalf("content 与 content_b64 同时给应拒绝，得到 %q", r)
	}
	res, err = n.toolWriteFile(context.Background(), callArgs{
		req: argReq(map[string]any{"path": target, "content_b64": "AAEC/w=="}),
	})
	out := decodeResult(t, err, res)
	if out["encoding"] != "raw-bytes" {
		t.Fatalf("base64 写入要标 raw-bytes: %v", out)
	}
	raw, rerr := os.ReadFile(target)
	if rerr != nil || !bytes.Equal(raw, []byte{0, 1, 2, 0xff}) {
		t.Fatalf("字节内容不符: %v %v", raw, rerr)
	}
	if out["payload_sha256"] == nil {
		t.Error("写入应回 sha256")
	}

	// 目录不能当文件写
	res, err = n.toolWriteFile(context.Background(), callArgs{
		req: argReq(map[string]any{"path": cfg.SaveDir, "content": "x"}),
	})
	if r := reason(t, err, res); r != "is_a_dir" {
		t.Fatalf("写目录应拒绝，得到 %q", r)
	}
	// 父目录不存在且 mkdir=false
	res, err = n.toolWriteFile(context.Background(), callArgs{
		req: argReq(map[string]any{"path": filepath.Join(cfg.SaveDir, "nope", "f.txt"), "content": "x", "mkdir": false}),
	})
	if r := reason(t, err, res); r != "missing_dir" {
		t.Fatalf("缺目录且 mkdir=false 应拒绝，得到 %q", r)
	}
	// 空 path 与含 NUL 的 path
	for _, bad := range []string{"", "a\x00b"} {
		res, err = n.toolWriteFile(context.Background(), callArgs{req: argReq(map[string]any{"path": bad, "content": "x"})})
		if r := reason(t, err, res); r != "bad_path" {
			t.Errorf("path %q 应报 bad_path，得到 %q", bad, r)
		}
	}
}

// 0.1.6 收下的那条已知边界：名字里带制表符时 Normalize 放过，一直到 rename 才炸，
// 回包是 rename_failed + "去关占用者"。Agent 会照这句话去找占用进程，而真正要改的是
// 它自己拼的文件名。现在这类字符在建目录、写临时文件之前就被归成调用方的错。
func TestIllegalPathCharsRefuseBeforeTheDisk(t *testing.T) {
	n, cfg := p2Node(t, []string{"fs"}, nil)
	names := []string{
		"制表\there.txt",
		"换行\nhere.txt",
		"引号\"here.txt",
		"星号*here.txt",
		"管道|here.txt",
		"尖括号<here.txt",
		"问号?here.txt",
		"目录段\there\\x.txt",
	}
	for _, name := range names {
		path := filepath.Join(cfg.SaveDir, name)
		res, err := n.toolWriteFile(context.Background(), callArgs{
			req: argReq(map[string]any{"path": path, "content": "x", "mkdir": true}),
		})
		if r := reason(t, err, res); r != "bad_path" {
			t.Errorf("write_file(%q) 应报 bad_path，得到 %q", name, r)
		}
		res, err = n.toolListDir(context.Background(), callArgs{req: argReq(map[string]any{"path": path})})
		if r := reason(t, err, res); r != "bad_path" {
			t.Errorf("list_dir(%q) 应报 bad_path，得到 %q", name, r)
		}
		if _, serr := os.Stat(path); serr == nil {
			t.Errorf("被拒的路径不该在盘上留下东西: %q", path)
		}
	}
	// 冒号必须继续放过：盘符与 NTFS 备用流都靠它，一律禁止会把能用的路径也否掉
	for _, ok := range []string{`C:\`, filepath.Join(cfg.SaveDir, "流名:data.txt")} {
		if _, err := winfs.Normalize(ok); err != nil {
			t.Errorf("Normalize(%q) 不该报错: %v", ok, err)
		}
	}

	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodPut,
		srv.URL+"/files/upload?path="+url.QueryEscape(filepath.Join(cfg.SaveDir, "上传\there.bin")),
		bytes.NewReader([]byte("payload")))
	req.Header.Set("Authorization", "Bearer p2-test-token")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusBadRequest || body["reason"] != "bad_path" {
		t.Fatalf("上传非法名要 400 bad_path，得到 %d %v", resp.StatusCode, body)
	}
	if !strings.Contains(fmt.Sprint(body["error"]), "制表") {
		t.Errorf("报错要点名是哪个字符: %v", body["error"])
	}
}

func TestFileEndpointRoundTrip(t *testing.T) {
	n, cfg := p2Node(t, []string{"fs"}, nil)
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)

	payload := bytes.Repeat([]byte("remote-win-p2-"), 5000) // 73KB, above the inline read cap
	target := filepath.Join(cfg.SaveDir, "stream.bin")
	sum := sha256.Sum256(payload)

	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/files/upload?path="+target, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer p2-test-token")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("上传状态 = %d", resp.StatusCode)
	}
	var up map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&up); err != nil {
		t.Fatal(err)
	}
	if up["sha256"] != hex.EncodeToString(sum[:]) || up["bytes"].(float64) != float64(len(payload)) {
		t.Fatalf("上传回执不对: %v", up)
	}
	onDisk, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(onDisk, payload) {
		t.Fatalf("落盘内容不一致: %v %d bytes", err, len(onDisk))
	}

	// 下载：整份 + Range 续传
	got := p2Get(t, srv.URL+"/files/get?path="+target, "p2-test-token", nil)
	if !bytes.Equal(got.body, payload) {
		t.Fatalf("下载内容不一致: %d vs %d", len(got.body), len(payload))
	}
	if got.header.Get("X-File-Sha256") != hex.EncodeToString(sum[:]) {
		t.Errorf("下载应带校验头: %v", got.header)
	}
	rangeReq := http.Header{"Range": []string{"bytes=0-99"}}
	got = p2Get(t, srv.URL+"/files/get?path="+target, "p2-test-token", rangeReq)
	if got.status != http.StatusPartialContent || len(got.body) != 100 {
		t.Fatalf("Range 下载 = %d / %d bytes", got.status, len(got.body))
	}

	// 冲突与鉴权、能力门禁
	req, _ = http.NewRequest(http.MethodPut, srv.URL+"/files/upload?path="+target, bytes.NewReader([]byte("x")))
	req.Header.Set("Authorization", "Bearer p2-test-token")
	conflict, _ := srv.Client().Do(req)
	if conflict.StatusCode != http.StatusConflict {
		t.Fatalf("默认不许覆盖，应 409，得到 %d", conflict.StatusCode)
	}
	conflict.Body.Close()
	req, _ = http.NewRequest(http.MethodPut, srv.URL+"/files/upload?path="+target+"&overwrite=1", bytes.NewReader([]byte("y")))
	req.Header.Set("Authorization", "Bearer p2-test-token")
	okResp, _ := srv.Client().Do(req)
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("overwrite=1 应放行，得到 %d", okResp.StatusCode)
	}
	okResp.Body.Close()

	badGet := p2GetNoAuth(t, srv.URL+"/files/get?path="+target, "wrong-token")
	if badGet != http.StatusUnauthorized {
		t.Fatalf("错 token 应 401，得到 %d", badGet)
	}

	// Windows 不接受的路径字符要归成调用方的错（400），不能报 500 让 Agent 以为服务端坏了
	req, _ = http.NewRequest(http.MethodPut,
		srv.URL+"/files/upload?path="+url.QueryEscape(filepath.Join(cfg.SaveDir, `bad?dir`, "x.log")),
		bytes.NewReader([]byte("x")))
	req.Header.Set("Authorization", "Bearer p2-test-token")
	badName, _ := srv.Client().Do(req)
	if badName.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法路径应 400，得到 %d", badName.StatusCode)
	}
	var bn map[string]any
	_ = json.NewDecoder(badName.Body).Decode(&bn)
	badName.Body.Close()
	if bn["reason"] != "bad_path" {
		t.Fatalf("应回 reason=bad_path 并带上 OS 报错: %v", bn)
	}

	offNode, offCfg := p2Node(t, []string{"screen"}, nil)
	offSrv := httptest.NewServer(offNode.Handler())
	defer offSrv.Close()
	res := p2GetNoAuth(t, offSrv.URL+"/files/get?path="+filepath.Join(offCfg.SaveDir, "x"), "p2-test-token")
	if res != http.StatusForbidden {
		t.Fatalf("fs 未启用时端点应 403，得到 %d", res)
	}
}

// The README tells operators to write --allowed-hosts with ports, because that is
// how the MCP transport matches Host. /files compares the same r.Host, so a list
// that lets /mcp through must not lock the file endpoints out — and the two
// endpoints must not disagree about ports either.
func TestFileHostMatchingFollowsMCPTransport(t *testing.T) {
	allow := []string{"192.0.2.22:8765", "lab.example.com", ".corp.example.com"}
	cases := []struct {
		host string
		want bool
	}{
		{"192.0.2.22:8765", true},
		{"192.0.2.22", false},            // 带端口的条目只匹配那个 authority，和 /mcp 一致
		{"192.0.2.22:8766", false},       // 端口不参与"同机两节点隔离"，那是 --listen 的事
		{"LAB.example.com:8765", true},   // 不带端口的条目匹配任意端口
		{"node1.lab.example.com", true},  // 子域
		{"node1.corp.example.com", true}, // 前导点写法
		{"notlab.example.com", false},    // 后缀匹配必须落在点上
		{"192.0.2.23:8765", false},
		{"evil.com", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := hostAllowed(tc.host, allow); got != tc.want {
			t.Errorf("hostAllowed(%q) = %v，想要 %v", tc.host, got, tc.want)
		}
	}
}

func TestFileEndpointUploadLimit(t *testing.T) {
	n, cfg := p2Node(t, []string{"fs"}, nil)
	n.cfg.MaxUploadBytes = 1024
	srv := httptest.NewServer(n.Handler())
	defer srv.Close()

	target := filepath.Join(cfg.SaveDir, "limited.bin")
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/files/upload?path="+target, bytes.NewReader(bytes.Repeat([]byte("a"), 4096)))
	req.Header.Set("Authorization", "Bearer p2-test-token")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限应 413，得到 %d", resp.StatusCode)
	}
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body["reason"] != "too_large" {
		t.Fatalf("应回 reason=too_large: %v", body)
	}
	if _, err := os.Stat(target); err == nil {
		t.Error("超限上传不该留下文件")
	}
}

type p2Response struct {
	status int
	body   []byte
	header http.Header
}

func p2Get(t *testing.T, url, token string, header http.Header) p2Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return p2Response{status: resp.StatusCode, body: body, header: resp.Header}
}

func p2GetNoAuth(t *testing.T, url, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func stringify(v any) string {
	s, _ := v.(string)
	return s
}

func TestConfigValidateP2Switches(t *testing.T) {
	base := func() *Config {
		return &Config{Listen: "127.0.0.1:8765", AuditPath: filepath.Join(t.TempDir(), "audit.jsonl"),
			MaxReadBytes: 1024, JobTTLMin: 60, ExecTimeoutSec: 60, ExecMaxTimeoutSec: 120}
	}
	c := base()
	if err := c.Validate(); err != nil {
		t.Fatalf("合法配置应放行: %v", err)
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.MaxReadBytes = -1 },
		func(c *Config) { c.JobTTLMin = -1 },
		func(c *Config) { c.ExecMaxOutput = -1 },
		func(c *Config) { c.MaxUploadBytes = -1 },
		func(c *Config) { c.ExecTimeoutSec, c.ExecMaxTimeoutSec = 600, 60 },
	} {
		c := base()
		mutate(c)
		if err := c.Validate(); err == nil {
			t.Errorf("配置 %+v 应被拒绝", c)
		}
	}
	// 未设置的上限走文档里的默认值，而不是不限——手工拼 Config 时也一样
	c = base()
	c.MaxReadBytes, c.JobTTLMin, c.JobLogDir = 0, 0, ""
	n, err := New(c, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer n.jobs.Close()
	defer n.audit.Close()
	if n.cfg.MaxReadBytes != DefaultMaxReadBytes || n.cfg.JobTTLMin != DefaultJobTTLMin {
		t.Errorf("默认值没落地: %+v", n.cfg.Summary())
	}
	got, _ := json.Marshal(base().Summary())
	for _, key := range []string{"exec_timeout_sec", "max_read_bytes", "max_upload_bytes", "job_log_dir", "query_token_allowed"} {
		if !strings.Contains(string(got), `"`+key+`"`) {
			t.Errorf("health.config 应包含 %s，操作员要能核开关是否真生效", key)
		}
	}
}

func TestInstructionsMentionP2Groups(t *testing.T) {
	off := instructions(&Config{Listen: "127.0.0.1:8765", Enable: []string{"screen"}})
	if !strings.Contains(off, "未启用 exec") || !strings.Contains(off, "未启用 fs") {
		t.Fatalf("没开组时要说清怎么开:\n%s", off)
	}
	on := instructions(&Config{Listen: "127.0.0.1:8765", Enable: []string{"exec", "fs"}, MaxReadBytes: 1024})
	if !strings.Contains(on, "job object") || !strings.Contains(on, "/files/upload") {
		t.Fatalf("开了组时要交代执行与传输方式:\n%s", on)
	}
}

func TestAuditRedactsLongAndSecretyArgs(t *testing.T) {
	got := sanitizeArgs(map[string]any{
		"content":  strings.Repeat("x", 500),
		"password": "hunter2",
		"command":  "dir",
	})
	if len(got["content"].(string)) > 200 {
		t.Errorf("长内容应被缩写: %d", len(got["content"].(string)))
	}
	if got["password"] != "[redacted]" {
		t.Errorf("口令不该进审计: %v", got["password"])
	}
	if got["command"] != "dir" {
		t.Errorf("命令行要留在审计里以便复盘: %v", got["command"])
	}
}
