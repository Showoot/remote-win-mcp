//go:build windows

package winproc

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"
)

// JobStatus is the lifecycle state an agent branches on.
type JobStatus string

const (
	StatusRunning JobStatus = "running"
	StatusExited  JobStatus = "exited"
	StatusKilled  JobStatus = "killed"
)

// Job is a background command: it keeps running after the MCP call returns,
// its output goes to files, and it owns a job object so it can be destroyed as
// a tree.
type Job struct {
	mu      sync.Mutex
	id      string
	cmd     *exec.Cmd
	shell   Shell
	command string
	cwd     string
	pid     int
	started time.Time
	ended   time.Time
	status  JobStatus
	exit    int
	outLog  string
	errLog  string
	note    string
	j       *job
}

// JobInfo is the serialisable view of a Job.
type JobInfo struct {
	ID        string     `json:"id"`
	Command   string     `json:"command"`
	Shell     Shell      `json:"shell"`
	Cwd       string     `json:"cwd,omitempty"`
	PID       int        `json:"pid"`
	Status    JobStatus  `json:"status"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	ExitCode  *int       `json:"exit_code,omitempty"`
	RunFor    string     `json:"run_for"`
	OutLog    string     `json:"out_log"`
	ErrLog    string     `json:"err_log"`
	OutBytes  int64      `json:"out_bytes"`
	ErrBytes  int64      `json:"err_bytes"`
	Note      string     `json:"note,omitempty"`
}

// Manager holds the jobs this node started and their log files.
type Manager struct {
	mu     sync.Mutex
	jobs   map[string]*Job
	logDir string
	ttl    time.Duration
	seq    int
}

// NewManager returns a manager that parks job output under logDir. Finished
// jobs older than ttl are dropped (with their logs) whenever the manager is
// touched, so an unattended node does not accumulate output forever.
func NewManager(logDir string, ttl time.Duration) *Manager {
	if ttl <= 0 {
		ttl = time.Hour
	}
	return &Manager{jobs: map[string]*Job{}, logDir: logDir, ttl: ttl}
}

func (m *Manager) newID() string {
	m.seq++
	buf := make([]byte, 3)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("j%d%s", m.seq, hex.EncodeToString(buf))
}

// Start launches the command in the background and returns immediately.
func (m *Manager) Start(o Options) (*Job, error) {
	j, err := newJob(fmt.Sprintf("remote-win-%d-%d", os.Getpid(), time.Now().UnixNano()))
	if err != nil {
		return nil, err
	}
	cmd, err := buildCmd(o)
	if err != nil {
		j.close()
		return nil, err
	}
	if o.Cwd != "" {
		cmd.Dir = o.Cwd
	}
	cmd.Env = o.environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	m.mu.Lock()
	m.sweepLocked()
	id := m.newID()
	if err := os.MkdirAll(m.logDir, 0o700); err != nil {
		m.mu.Unlock()
		j.close()
		return nil, fmt.Errorf("建 job 日志目录失败: %w", err)
	}
	outLog := filepath.Join(m.logDir, id+".out.log")
	errLog := filepath.Join(m.logDir, id+".err.log")
	m.mu.Unlock()

	// O_EXCL on purpose: two jobs must not interleave into one file, and a
	// collision here would mean the id generator broke.
	outF, err := os.OpenFile(outLog, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		j.close()
		return nil, fmt.Errorf("打开 %s 失败: %w", outLog, err)
	}
	errF, err := os.OpenFile(errLog, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		outF.Close()
		j.close()
		return nil, fmt.Errorf("打开 %s 失败: %w", errLog, err)
	}
	cmd.Stdout, cmd.Stderr = outF, errF

	if err := cmd.Start(); err != nil {
		outF.Close()
		errF.Close()
		j.close()
		return nil, fmt.Errorf("启动失败: %w", err)
	}

	job := &Job{
		id: id, cmd: cmd, shell: shellOrDefault(o.Shell), command: o.Command, cwd: o.Cwd,
		pid: cmd.Process.Pid, started: time.Now(), status: StatusRunning,
		outLog: outLog, errLog: errLog, j: j,
	}
	if err := j.attach(cmd.Process.Pid); err != nil {
		job.note = "进程未加入 job object，kill 只能杀掉外壳: " + err.Error()
	}

	go func() {
		err := cmd.Wait()
		outF.Close()
		errF.Close()
		// The tree is gone by definition once the shell exits, so the job handle
		// can be released; killing an already-exited job is a no-op.
		j.close()

		job.mu.Lock()
		job.exit = exitCode(cmd, err)
		job.ended = time.Now()
		if job.status == StatusRunning {
			job.status = StatusExited
		}
		job.mu.Unlock()
	}()

	m.mu.Lock()
	m.jobs[id] = job
	m.mu.Unlock()
	return job, nil
}

func shellOrDefault(s Shell) Shell {
	if s == "" {
		return ShellCmd
	}
	return s
}

// Info reads the job's current state, including the log sizes on disk.
func (j *Job) Info() JobInfo {
	j.mu.Lock()
	defer j.mu.Unlock()
	info := JobInfo{
		ID: j.id, Command: j.command, Shell: j.shell, Cwd: j.cwd, PID: j.pid,
		Status: j.status, StartedAt: j.started, OutLog: j.outLog, ErrLog: j.errLog,
		Note: j.note, RunFor: time.Since(j.started).Truncate(time.Second).String(),
	}
	if !j.ended.IsZero() {
		ended := j.ended
		code := j.exit
		info.EndedAt = &ended
		info.ExitCode = &code
		info.RunFor = j.ended.Sub(j.started).Truncate(time.Second).String()
	}
	info.OutBytes = fileSize(j.outLog)
	info.ErrBytes = fileSize(j.errLog)
	return info
}

// Kill destroys the whole process tree by closing the job handle.
func (j *Job) Kill() error {
	j.mu.Lock()
	if !j.ended.IsZero() {
		code := j.exit
		j.mu.Unlock()
		return &AlreadyDoneError{ExitCode: code}
	}
	j.status = StatusKilled
	j.mu.Unlock()
	j.j.close()
	return nil
}

// AlreadyDoneError reports a kill that arrived after the command exited.
type AlreadyDoneError struct{ ExitCode int }

func (e *AlreadyDoneError) Error() string {
	return fmt.Sprintf("进程已退出，退出码 %d", e.ExitCode)
}

// Tail returns the last maxBytes of one stream, decoded the same way as
// foreground output.
func (j *Job) Tail(stream string, maxBytes int) (string, int64, error) {
	path := j.outLog
	if stream == "err" {
		path = j.errLog
	}
	raw, size, err := readTail(path, maxBytes)
	if err != nil {
		return "", 0, err
	}
	text, _ := decode(raw, oemCP(), 0)
	return text, size, nil
}

func readTail(path string, maxBytes int) ([]byte, int64, error) {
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
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, err
	}
	return buf[:read], size, nil
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// Get finds a job by id.
func (m *Manager) Get(id string) (*Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	return j, ok
}

// List returns every known job, newest first.
func (m *Manager) List() []JobInfo {
	m.mu.Lock()
	m.sweepLocked()
	out := make([]JobInfo, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, j.Info())
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// Sweep drops finished jobs past the retention window. Exported so the node can
// call it on a timer even when nobody lists jobs.
func (m *Manager) Sweep() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sweepLocked()
}

func (m *Manager) sweepLocked() int {
	var dropped int
	for id, j := range m.jobs {
		j.mu.Lock()
		done := !j.ended.IsZero()
		age := time.Since(j.ended)
		j.mu.Unlock()
		if !done || age < m.ttl {
			continue
		}
		delete(m.jobs, id)
		_ = os.Remove(j.outLog)
		_ = os.Remove(j.errLog)
		dropped++
	}
	return dropped
}

// Close removes every log file this manager created. Used on shutdown.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, j := range m.jobs {
		_ = os.Remove(j.outLog)
		_ = os.Remove(j.errLog)
		delete(m.jobs, id)
	}
}
