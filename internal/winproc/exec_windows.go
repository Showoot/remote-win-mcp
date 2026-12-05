//go:build windows

// Package winproc runs commands on the controlled machine and keeps them
// killable. The important detail is that a shell command is a tree, not a
// process: killing cmd.exe alone leaves whatever it launched holding files and
// ports, so every child is put into a Win32 job object and destroyed by
// closing that job's handle.
package winproc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modkernel32       = syscall.NewLazyDLL("kernel32.dll")
	procGetOEMCP      = modkernel32.NewProc("GetOEMCP")
	procMultiByteToWi = modkernel32.NewProc("MultiByteToWideChar")
)

// stillActive is what GetExitCodeProcess reports for a running process.
const stillActive = 259

// Shell names the interpreter a command string is handed to.
type Shell string

const (
	ShellCmd        Shell = "cmd"
	ShellPowerShell Shell = "powershell"
	ShellDirect     Shell = "direct"
)

// Options describes one command invocation.
type Options struct {
	Command string
	Shell   Shell
	Cwd     string
	Env     map[string]string
	Timeout time.Duration
	MaxOut  int // bytes kept per stream; 0 keeps everything
}

// Result is what a finished (or timed-out) command produced. Everything the
// caller sees went through Decode, so Chinese output from a cp936 console is
// readable without the agent guessing an encoding.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Duration time.Duration
	TimedOut bool
	Canceled bool
	TruncAt  int // bytes per stream that were kept, 0 when nothing was dropped
	CodePage uint32
	PID      int
	Note     string
}

// job wraps a kernel job object. Closing it kills every process inside,
// including grandchildren the command spawned itself.
type job struct {
	handle windows.Handle
	mu     sync.Mutex
	closed bool
}

// newJob creates a job whose only limit is KILL_ON_JOB_CLOSE: the tree dies
// when the handle is closed, which is what a timeout or an explicit kill needs.
func newJob(name string) (*job, error) {
	u, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateJobObject(nil, u)
	if err != nil {
		return nil, fmt.Errorf("CreateJobObjectW 失败: %w", err)
	}
	var lim windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	lim.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&lim)), uint32(unsafe.Sizeof(lim)))
	if err != nil {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("SetInformationJobObject 失败: %w", err)
	}
	return &job{handle: h}, nil
}

// attach puts an already-started process into the job. Since Windows 8 every
// descendant inherits membership, so the whole tree ends up here.
func (j *job) attach(pid int) error {
	// AssignProcessToJobObject demands PROCESS_SET_QUOTA and PROCESS_TERMINATE;
	// asking for PROCESS_SET_INFORMATION instead fails with ERROR_ACCESS_DENIED.
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess(%d) 失败: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(j.handle, h); err != nil {
		return fmt.Errorf("AssignProcessToJobObject(%d) 失败: %w", pid, err)
	}
	return nil
}

func (j *job) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return
	}
	j.closed = true
	windows.CloseHandle(j.handle)
}

// buildCmd turns the command string into an argv for the chosen shell.
func buildCmd(o Options) (*exec.Cmd, error) {
	if strings.TrimSpace(o.Command) == "" {
		return nil, errors.New("command 为空")
	}
	switch o.Shell {
	case ShellCmd, "":
		return exec.Command("cmd.exe", "/c", o.Command), nil
	case ShellPowerShell:
		// -NonInteractive stops a prompt from hanging the node forever; -NoProfile
		// avoids the operator's profile rewriting PATH or aliases mid-run.
		return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", o.Command), nil
	case ShellDirect:
		fields, err := splitArgs(o.Command)
		if err != nil {
			return nil, err
		}
		if len(fields) == 0 {
			return nil, errors.New("command 解析后为空")
		}
		return exec.Command(fields[0], fields[1:]...), nil
	default:
		return nil, fmt.Errorf("未知 shell %q，可用: cmd, powershell, direct", o.Shell)
	}
}

// splitArgs handles a direct command line with quoted program paths, which is
// the common case for "C:\Program Files\App\app.exe --flag". Backslashes are
// literal — they are path separators on this platform — and only a `\"` inside
// quotes produces a quote character.
func splitArgs(s string) ([]string, error) {
	var out []string
	var cur []byte
	inQuote, started := false, false
	flush := func() {
		if started {
			out = append(out, string(cur))
			cur = cur[:0]
			started = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && s[i+1] == '"' && inQuote:
			cur = append(cur, '"')
			i++
		case c == '"':
			inQuote = !inQuote
			started = true
		case c == ' ' && !inQuote:
			flush()
		default:
			cur = append(cur, c)
			started = true
		}
	}
	if inQuote {
		return nil, errors.New("command 里有未闭合的引号")
	}
	flush()
	return out, nil
}

func (o Options) environ() []string {
	base := os.Environ()
	if len(o.Env) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(o.Env))
	for _, kv := range base {
		k, _, found := strings.Cut(kv, "=")
		if found {
			if _, want := o.Env[strings.ToUpper(k)]; want {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range o.Env {
		out = append(out, k+"="+v)
	}
	return out
}

// Run executes the command and waits for it. ctx cancellation and Timeout both
// destroy the whole process tree rather than just the shell.
func Run(ctx context.Context, o Options) (*Result, error) {
	j, err := newJob(fmt.Sprintf("remote-win-%d-%d", os.Getpid(), time.Now().UnixNano()))
	if err != nil {
		return nil, err
	}
	defer j.close()

	cmd, err := buildCmd(o)
	if err != nil {
		return nil, err
	}
	if o.Cwd != "" {
		cmd.Dir = o.Cwd
	}
	cmd.Env = o.environ()

	var out, errBuf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errBuf
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动失败: %w", err)
	}
	res := &Result{PID: cmd.Process.Pid, CodePage: oemCP()}
	if err := j.attach(cmd.Process.Pid); err != nil {
		// Without job membership a timeout can only kill the shell, leaving its
		// children running. Say so instead of pretending cleanup will happen.
		res.Note = "进程未加入 job object，超时只能杀掉外壳本身: " + err.Error()
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var timer <-chan time.Time
	if o.Timeout > 0 {
		t := time.NewTimer(o.Timeout)
		defer t.Stop()
		timer = t.C
	}

	select {
	case err := <-done:
		res.ExitCode = exitCode(cmd, err)
	case <-timer:
		res.TimedOut = true
		j.close()
		<-done
		res.ExitCode = exitCode(cmd, nil)
	case <-ctx.Done():
		res.Canceled = true
		j.close()
		<-done
		res.ExitCode = exitCode(cmd, nil)
	}

	res.Duration = time.Since(started)
	stdout, outTrunc := decode(out.Bytes(), res.CodePage, o.MaxOut)
	stderr, errTrunc := decode(errBuf.Bytes(), res.CodePage, o.MaxOut)
	res.Stdout, res.Stderr = stdout, stderr
	res.TruncAt = max(outTrunc, errTrunc)
	return res, nil
}

func exitCode(cmd *exec.Cmd, err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if st, ok := exit.Sys().(syscall.WaitStatus); ok {
			return int(st.ExitCode)
		}
		return exit.ExitCode()
	}
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	return 0
}

// Alive reports whether pid is still running. Used to prove a timeout really
// destroyed the process rather than leaving it detached.
func Alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// oemCP is the code page a console app writes with, which on a Chinese Windows
// is 936 rather than UTF-8.
func oemCP() uint32 {
	cp, _, _ := procGetOEMCP.Call()
	if cp == 0 {
		return 65001
	}
	return uint32(cp)
}

// decode converts console bytes to Go text. UTF-8 passes straight through
// (chcp 65001, or any program that writes UTF-8 deliberately); anything else
// goes through the system code page so the agent never has to name an encoding.
// maxTrunc reports how much was kept when the payload had to be cut.
func decode(raw []byte, codePage uint32, maxOut int) (string, int) {
	trunc := 0
	if maxOut > 0 && len(raw) > maxOut {
		// Keep the head and the tail: an error is usually at the end and the
		// command's own identification at the start.
		head, tail := maxOut*2/5, maxOut*3/5
		raw = append(append(append([]byte(nil), raw[:head]...),
			"\n…[已截断，中间部分未回传]…\n"...), raw[len(raw)-tail:]...)
		trunc = maxOut
	}
	if utf8.Valid(raw) {
		return string(raw), trunc
	}
	if codePage == 65001 {
		return strings.ToValidUTF8(string(raw), "\ufffd"), trunc
	}
	wide, err := toWide(raw, codePage)
	if err != nil {
		return strings.ToValidUTF8(string(raw), "\ufffd"), trunc
	}
	return syscall.UTF16ToString(wide), trunc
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
		return nil, fmt.Errorf("MultiByteToWideChar 第二段失败: %w", last)
	}
	return buf, nil
}
