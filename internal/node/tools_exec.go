package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"remote-win-mcp/internal/winproc"
)

// registerExecTools exposes command execution. Both tools in the group are
// gated by --enable exec, and run_command additionally honours --confirm-tools.
func (n *Node) registerExecTools() {
	n.addTool(
		mcp.NewTool("run_command",
			mcp.WithDescription("在被控机上执行一条命令并等待结果，返回 exit_code/stdout/stderr。默认 shell=cmd（快，支持 && 与重定向），需要管道到 PowerShell 对象、$env:、Invoke-* 之类时带 shell=powershell；shell=direct 不经过任何解释器，直接启动可执行文件（此时 command 用引号分开多个参数）。命令的整棵进程树都放在 job object 里，timeout_seconds 到点会连子进程一起干掉。background=true 立刻返回 job_id，长任务不必占着这次调用。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithOpenWorldHintAnnotation(true),
			mcp.WithString("command", mcp.Description("要执行的命令行原文"), mcp.Required()),
			mcp.WithString("shell", mcp.Enum("cmd", "powershell", "direct"), mcp.Description("默认 cmd")),
			mcp.WithString("cwd", mcp.Description("工作目录，绝对路径；省略则用服务端进程的当前目录")),
			mcp.WithObject("env", mcp.Description("追加/覆盖的环境变量，如 {\"PATH\":\"...\",\"DOTNET_ENV\":\"Production\"}")),
			mcp.WithInteger("timeout_seconds", mcp.Description("超时后杀掉整个进程树，默认取服务端 --exec-timeout；0 表示不限时")),
			mcp.WithInteger("max_output_bytes", mcp.Description("stdout/stderr 各自最多回传多少字节，超出保留首尾；默认取服务端配置")),
			mcp.WithBoolean("background", mcp.Description("不等结果，立刻返回 job_id，配合 job_status/job_logs/kill_job")),
			mcp.WithBoolean("confirm", mcp.Description("确认已在人类授权下执行；服务端把 run_command 列入 --confirm-tools 时必须带")),
		),
		n.wrap("run_command", n.toolRunCommand),
	)

	n.addTool(
		mcp.NewTool("job_status",
			mcp.WithDescription("查看 background=true 启动的任务：状态 running/exited/killed、退出码、已运行时长、日志文件大小。不带 job_id 就列出全部。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("job_id", mcp.Description("run_command(background=true) 返回的 id")),
		),
		n.wrap("job_status", n.toolJobStatus),
	)

	n.addTool(
		mcp.NewTool("job_logs",
			mcp.WithDescription("读后台任务的输出。默认只回尾部 max_bytes（日志可能是几 GB），stream=out|err|both。日志在服务端的固定路径，job_status 里能看到。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("job_id", mcp.Required()),
			mcp.WithString("stream", mcp.Enum("out", "err", "both"), mcp.Description("默认 both")),
			mcp.WithInteger("max_bytes", mcp.Description("每条流最多回传多少字节，默认 65536")),
		),
		n.wrap("job_logs", n.toolJobLogs),
	)

	n.addTool(
		mcp.NewTool("kill_job",
			mcp.WithDescription("结束一个后台任务。走 job object，所以它 spawn 的子进程会一起没；对已退出的任务调用会报 already_exited 并给出退出码。"),
			mcp.WithIdempotentHintAnnotation(false),
			mcp.WithString("job_id", mcp.Required()),
		),
		n.wrap("kill_job", n.toolKillJob),
	)
}

func (n *Node) toolRunCommand(ctx context.Context, args callArgs) (result, error) {
	name := "run_command"
	if !n.gate.Allowed(name) {
		return result{}, errDisabled(name)
	}
	if n.gate.NeedsConfirm(name) && !args.req.GetBool("confirm", false) {
		return result{}, errNeedsConfirm(name,
			"这条命令会在被控机上以登录用户的权限真实执行："+clip(args.req.GetString("command", "")))
	}
	cmdline := strings.TrimSpace(args.req.GetString("command", ""))
	if cmdline == "" {
		return result{}, newToolError("bad_command", "command 不能为空", "至少要给一条命令，比如 dir 或 git status")
	}

	o, err := n.execOptions(args.req)
	if err != nil {
		return result{}, err
	}

	if args.req.GetBool("background", false) {
		job, err := n.jobs.Start(o)
		if err != nil {
			return result{}, fmt.Errorf("后台启动失败: %w", err)
		}
		info := job.Info()
		return jsonResult(map[string]any{
			"ok": true, "status": "started", "action": "run_command", "background": true,
			"job_id": info.ID, "pid": info.PID, "shell": string(o.Shell),
			"out_log": info.OutLog, "err_log": info.ErrLog,
			"next": "用 job_status(job_id) 看进度，job_logs(job_id) 看输出，kill_job(job_id) 结束",
		}), nil
	}

	res, err := winproc.Run(ctx, o)
	if err != nil {
		return result{}, fmt.Errorf("执行失败: %w", err)
	}
	out := map[string]any{
		"ok":              !res.TimedOut && !res.Canceled && res.ExitCode == 0,
		"status":          "ok",
		"action":          "run_command",
		"shell":           string(o.Shell),
		"cwd":             cwdLabel(o.Cwd),
		"pid":             res.PID,
		"exit_code":       res.ExitCode,
		"stdout":          res.Stdout,
		"stderr":          res.Stderr,
		"duration_ms":     res.Duration.Milliseconds(),
		"output_codepage": res.CodePage,
		"bytes":           map[string]int{"stdout": len(res.Stdout), "stderr": len(res.Stderr)},
	}
	switch {
	case res.TimedOut:
		out["status"] = "timeout"
		out["timed_out"] = true
		out["exit_code"] = nil
		out["hint"] = fmt.Sprintf("命令超过 %ds 被连树杀掉，需要更久就带更大的 timeout_seconds 或用 background=true",
			int(o.Timeout/time.Second))
	case res.Canceled:
		out["status"] = "canceled"
		out["canceled"] = true
		out["exit_code"] = nil
		out["hint"] = "调用方取消了这次请求（多半是 MCP 客户端超时），进程树已被清理"
	}
	if res.TruncAt > 0 {
		out["truncated_at"] = res.TruncAt
	}
	if res.Note != "" {
		out["warnings"] = []string{res.Note}
	}
	return jsonResult(out), nil
}

// execOptions reads the shared argument set for foreground and background runs.
func (n *Node) execOptions(req mcp.CallToolRequest) (winproc.Options, error) {
	shell := winproc.Shell(strings.ToLower(req.GetString("shell", "cmd")))
	cwd := req.GetString("cwd", "")
	if cwd != "" {
		abs, err := filepath.Abs(strings.ReplaceAll(cwd, "/", `\`))
		if err != nil {
			return winproc.Options{}, newToolError("bad_cwd", "cwd 无法解析: "+err.Error(), "传绝对路径，如 D:\\work\\proj")
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return winproc.Options{}, newToolError("bad_cwd", fmt.Sprintf("cwd %s 不是一个可进入的目录", abs),
				"先用 list_dir 确认目录存在，或省略 cwd")
		}
		cwd = abs
	}
	timeout := time.Duration(n.cfg.ExecTimeoutSec) * time.Second
	if t := req.GetInt("timeout_seconds", -1); t >= 0 {
		timeout = time.Duration(t) * time.Second
	}
	if timeout > 0 && n.cfg.ExecMaxTimeoutSec > 0 && timeout > time.Duration(n.cfg.ExecMaxTimeoutSec)*time.Second {
		return winproc.Options{}, newToolError("timeout_too_large",
			fmt.Sprintf("timeout_seconds=%d 超过服务端 --exec-max-timeout %ds", int(timeout/time.Second), n.cfg.ExecMaxTimeoutSec),
			"长任务用 background=true 起，再用 job_status 轮询；或者让操作员调大 --exec-max-timeout")
	}
	maxOut := n.cfg.ExecMaxOutput
	if m := req.GetInt("max_output_bytes", -1); m >= 0 {
		maxOut = m
	}
	return winproc.Options{
		Command: req.GetString("command", ""),
		Shell:   shell,
		Cwd:     cwd,
		Env:     envMap(req),
		Timeout: timeout,
		MaxOut:  maxOut,
	}, nil
}

func envMap(req mcp.CallToolRequest) map[string]string {
	raw, ok := req.GetArguments()["env"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		out[k] = fmt.Sprint(v)
	}
	return out
}

func cwdLabel(cwd string) string {
	if cwd != "" {
		return cwd
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "unknown"
	}
	return cwd
}

// clip keeps a refused/confirmed audit line readable.
func clip(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= 160 {
		return s
	}
	return s[:160] + "…"
}

func (n *Node) toolJobStatus(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("job_status") {
		return result{}, errDisabled("job_status")
	}
	id := args.req.GetString("job_id", "")
	if id == "" {
		list := n.jobs.List()
		return jsonResult(map[string]any{
			"ok": true, "action": "job_status", "count": len(list), "jobs": list,
			"log_dir": n.cfg.JobLogDir,
		}), nil
	}
	job, found := n.jobs.Get(id)
	if !found {
		return result{}, newToolError("job_not_found",
			fmt.Sprintf("没有 id 为 %q 的任务（可能已按 --job-ttl 清理）", id),
			"不带 job_id 调 job_status 可以看当前还留着的任务")
	}
	return jsonResult(map[string]any{"ok": true, "action": "job_status", "job": job.Info()}), nil
}

func (n *Node) toolJobLogs(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("job_logs") {
		return result{}, errDisabled("job_logs")
	}
	id := args.req.GetString("job_id", "")
	job, found := n.jobs.Get(id)
	if !found {
		return result{}, newToolError("job_not_found",
			fmt.Sprintf("没有 id 为 %q 的任务", id),
			"job_status 不带参数可以列出还在保留期内的任务")
	}
	stream := strings.ToLower(args.req.GetString("stream", "both"))
	maxBytes := args.req.GetInt("max_bytes", 64*1024)
	out := map[string]any{"ok": true, "action": "job_logs", "job_id": id, "status": job.Info().Status}
	if stream != "err" {
		text, size, err := job.Tail("out", maxBytes)
		if err != nil {
			out["stdout_error"] = err.Error()
		}
		out["stdout"] = text
		out["stdout_total_bytes"] = size
		out["stdout_truncated"] = size > int64(len([]byte(text)))
	}
	if stream != "out" {
		text, size, err := job.Tail("err", maxBytes)
		if err != nil {
			out["stderr_error"] = err.Error()
		}
		out["stderr"] = text
		out["stderr_total_bytes"] = size
		out["stderr_truncated"] = size > int64(len([]byte(text)))
	}
	return jsonResult(out), nil
}

func (n *Node) toolKillJob(ctx context.Context, args callArgs) (result, error) {
	if !n.gate.Allowed("kill_job") {
		return result{}, errDisabled("kill_job")
	}
	id := args.req.GetString("job_id", "")
	job, found := n.jobs.Get(id)
	if !found {
		return result{}, newToolError("job_not_found", fmt.Sprintf("没有 id 为 %q 的任务", id),
			"job_status 不带参数可以列出还在保留期内的任务")
	}
	before := job.Info()
	if err := job.Kill(); err != nil {
		var done *winproc.AlreadyDoneError
		if errors.As(err, &done) {
			return result{}, newToolError("already_exited",
				fmt.Sprintf("任务 %s 早已退出，退出码 %d", id, done.ExitCode),
				"用 job_logs 看它留下的输出")
		}
		return result{}, err
	}
	// The job handle close is synchronous, but the OS teardown is not, so read
	// back once after a short beat instead of claiming a kill that failed.
	time.Sleep(150 * time.Millisecond)
	after := job.Info()
	return jsonResult(map[string]any{
		"ok": true, "status": "killed", "action": "kill_job", "job_id": id,
		"pid": before.PID, "was_running": before.Status, "now": after.Status,
		"alive": winproc.Alive(before.PID),
	}), nil
}
