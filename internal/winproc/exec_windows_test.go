//go:build windows

package winproc

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunEchoExitCodeAndStderr(t *testing.T) {
	res, err := Run(context.Background(), Options{
		Shell:   ShellCmd,
		Command: "echo out-line & echo err-line 1>&2 & exit 7",
		Timeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 7 {
		t.Errorf("退出码 = %d, 期望 7 (stderr=%q)", res.ExitCode, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "out-line") {
		t.Errorf("stdout 缺少内容: %q", res.Stdout)
	}
	if strings.Contains(res.Stdout, "err-line") {
		t.Errorf("stderr 串到了 stdout 里: %q", res.Stdout)
	}
	if !strings.Contains(res.Stderr, "err-line") {
		t.Errorf("stderr 缺少内容: %q", res.Stderr)
	}
	if res.TimedOut || res.Canceled {
		t.Errorf("不该超时/取消: %+v", res)
	}
}

// TestRunChineseConsoleOutput is the case a remote agent hits constantly: a cp936
// console writes GBK bytes, and the reply must still read as Chinese.
func TestRunChineseConsoleOutput(t *testing.T) {
	res, err := Run(context.Background(), Options{
		Shell:   ShellCmd,
		Command: "echo 你好，世界",
		Timeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Stdout, "你好，世界") {
		t.Fatalf("中文输出解码失败: %q (codepage=%d)", res.Stdout, res.CodePage)
	}
	if strings.ContainsRune(res.Stdout, '\ufffd') {
		t.Fatalf("输出里有替换符，说明码页挑错了: %q", res.Stdout)
	}
}

func TestRunTruncatesLongOutput(t *testing.T) {
	res, err := Run(context.Background(), Options{
		Shell:   ShellPowerShell,
		Command: "1..400 | ForEach-Object { 'line-' + $_ }",
		Timeout: 60 * time.Second,
		MaxOut:  400,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.TruncAt != 400 {
		t.Fatalf("TruncAt = %d, 期望 400", res.TruncAt)
	}
	if !strings.Contains(res.Stdout, "已截断") {
		t.Errorf("截断处没有标记: %q", res.Stdout)
	}
	// Head and tail both survive, which is what an agent needs to identify the
	// command and read its final error.
	if !strings.Contains(res.Stdout, "line-1") || !strings.Contains(res.Stdout, "line-400") {
		t.Errorf("首尾内容丢了: %q", res.Stdout)
	}
}

// TestRunTimeoutDestroysTree is the reason for the job object: killing cmd or
// powershell alone would leave the grandchild holding files and ports.
func TestRunTimeoutDestroysTree(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	// Both sleeps are far longer than the 10s timeout below, so a grandchild that
	// is still alive after the timeout can only mean the job close missed it.
	ps := `$c = Start-Process powershell -PassThru -ArgumentList '-Command','Start-Sleep 120';` +
		`Set-Content -Path '` + pidFile + `' -Value $c.Id; Start-Sleep 120`

	// The grandchild is only observable while it sleeps, so grab its pid from the
	// file before the timeout fires. The window has to be comfortably inside the
	// timeout, otherwise a slow powershell start silently drops the assertion.
	seen := make(chan int, 1)
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if raw, err := os.ReadFile(pidFile); err == nil {
				if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
					seen <- pid
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	res, err := Run(context.Background(), Options{Shell: ShellPowerShell, Command: ps, Timeout: 10 * time.Second})
	close(stop)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("没有超时: exit=%d stdout=%q", res.ExitCode, res.Stdout)
	}
	if Alive(res.PID) {
		t.Errorf("外壳进程 %d 还活着，说明 job object 没生效", res.PID)
	}

	child, ok := <-seen
	if !ok {
		// Not a skip: a run where the pid never showed up verified nothing about
		// the tree, and a green suite would hide that.
		t.Fatalf("孙进程在 10s 超时内没写出 pid，进程树这一项没验到——机器慢到 powershell 起不动时先解决环境，别把这条改成 Skip")
	}
	// A 120-second sleep cannot have finished inside the 10-second timeout, so
	// "not alive" here can only mean the job close took it out.
	if Alive(child) {
		deadline := time.Now().Add(3 * time.Second)
		for Alive(child) && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		if Alive(child) {
			t.Errorf("孙进程 %d 在超时后仍存活，进程树没被干掉", child)
		}
	}
}

func TestContextCancelStopsCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	res, err := Run(ctx, Options{Shell: ShellPowerShell, Command: "Start-Sleep 30"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Canceled {
		t.Errorf("Canceled = false, 期望 true")
	}
	if Alive(res.PID) {
		t.Errorf("取消后进程 %d 仍在", res.PID)
	}
}

func TestRunRespectsCwdAndEnv(t *testing.T) {
	dir := t.TempDir()
	res, err := Run(context.Background(), Options{
		Shell:   ShellCmd,
		Command: `echo %RWM_TEST_VAR% & cd`,
		Cwd:     dir,
		Env:     map[string]string{"RWM_TEST_VAR": "p2-ok"},
		Timeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Stdout, "p2-ok") {
		t.Errorf("自定义环境变量没传进去: %q", res.Stdout)
	}
	if !strings.Contains(res.Stdout, filepath.Base(dir)) {
		t.Errorf("cwd 没生效: %q", res.Stdout)
	}
}

func TestSplitArgsKeepsQuotedPathsWhole(t *testing.T) {
	got, err := splitArgs(`"C:\Program Files\App\a b.exe" --flag "some value" rest`)
	if err != nil {
		t.Fatalf("splitArgs: %v", err)
	}
	want := []string{`C:\Program Files\App\a b.exe`, "--flag", "some value", "rest"}
	if len(got) != len(want) {
		t.Fatalf("参数个数 = %d (%v), 期望 %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("args[%d] = %q, 期望 %q", i, got[i], want[i])
		}
	}
	if _, err := splitArgs(`"unclosed`); err == nil {
		t.Error("未闭合引号应当报错")
	}
}

func TestDecodePassesUtf8Through(t *testing.T) {
	text, trunc := decode([]byte("中文 ok"), 936, 0)
	if text != "中文 ok" || trunc != 0 {
		t.Fatalf("UTF-8 输入被改写了: %q trunc=%d", text, trunc)
	}
	// 你好 in cp936
	gbk := []byte{0xc4, 0xe3, 0xba, 0xc3}
	text, _ = decode(gbk, 936, 0)
	if text != "你好" {
		t.Fatalf("cp936 解码结果 = %q, 期望 你好", text)
	}
}

func TestDirectShellRunsExecutable(t *testing.T) {
	res, err := Run(context.Background(), Options{
		Shell:   ShellDirect,
		Command: `cmd /c echo direct-ok`,
		Timeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Stdout, "direct-ok") {
		t.Fatalf("direct 模式输出不对: %q", res.Stdout)
	}
}

func TestBackgroundJobLifecycle(t *testing.T) {
	m := NewManager(filepath.Join(t.TempDir(), "jobs"), time.Hour)
	defer m.Close()

	job, err := m.Start(Options{Shell: ShellCmd, Command: "echo started & exit 3"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if job.Info().Status != StatusRunning {
		t.Fatalf("刚起来就该是 running: %+v", job.Info())
	}

	deadline := time.Now().Add(15 * time.Second)
	for job.Info().Status == StatusRunning && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	info := job.Info()
	if info.Status != StatusExited {
		t.Fatalf("状态 = %s, 期望 exited", info.Status)
	}
	if info.ExitCode == nil || *info.ExitCode != 3 {
		t.Fatalf("退出码 = %v, 期望 3", info.ExitCode)
	}
	if info.OutBytes == 0 {
		t.Fatalf("stdout 日志为空: %+v", info)
	}
	tail, size, err := job.Tail("out", 1000)
	if err != nil {
		t.Fatalf("Tail: %v", err)
	}
	if size != info.OutBytes {
		t.Errorf("Tail 报的大小 %d 与 Info 的 %d 不一致", size, info.OutBytes)
	}
	if !strings.Contains(tail, "started") {
		t.Errorf("日志尾部缺内容: %q", tail)
	}

	if err := job.Kill(); err == nil {
		t.Error("对已退出的 job 调 Kill 应该报错")
	}
}

func TestBackgroundJobKillDestroysTree(t *testing.T) {
	m := NewManager(filepath.Join(t.TempDir(), "jobs"), time.Hour)
	defer m.Close()

	job, err := m.Start(Options{Shell: ShellPowerShell, Command: "Start-Sleep 120"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := job.Info().PID
	if !Alive(pid) {
		t.Fatalf("后台进程 %d 没起来", pid)
	}
	if err := job.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for Alive(pid) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if Alive(pid) {
		t.Fatalf("Kill 之后进程 %d 仍存活", pid)
	}
	if got := job.Info().Status; got != StatusKilled {
		t.Fatalf("状态 = %s, 期望 killed", got)
	}
}

func TestManagerListAndSweep(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, 10*time.Millisecond)
	job, err := m.Start(Options{Shell: ShellCmd, Command: "echo hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(m.List()) != 1 {
		t.Fatalf("List 应看到 1 个 job: %+v", m.List())
	}
	deadline := time.Now().Add(15 * time.Second)
	for job.Info().Status == StatusRunning && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if n := m.Sweep(); n != 1 {
		t.Fatalf("Sweep 回收了 %d 个, 期望 1", n)
	}
	if len(m.List()) != 0 {
		t.Fatalf("过期 job 应已被清掉: %+v", m.List())
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, "*.log")); len(leftovers) != 0 {
		t.Errorf("日志文件没删干净: %v", leftovers)
	}
}
