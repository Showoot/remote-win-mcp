//go:build windows

package winsafe

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Service owns the two human-facing safety mechanisms of a controlled machine:
// a topmost "AI 控制中" bar the person at the keyboard cannot be fooled by, and a
// globally registered hotkey that cuts the agent off on the spot.
//
// Both live on one pinned thread because user32 wants a message loop, and the
// hotkey is dispatched entirely outside the MCP surface: a paused node still
// answers the key, so recovery never depends on the thing that was just stopped.
type Options struct {
	Enabled bool
	// Hotkey uses the same vocabulary press_keys accepts, e.g. "ctrl+alt+f9".
	Hotkey string
	// Corner is where the bar parks: tl, tr, bl or br.
	Corner string
	// IdleHide blanks the bar after this long without a tool call; zero keeps it
	// up permanently. A paused bar never hides — its hint is how the human gets
	// the machine back.
	IdleHide time.Duration
	// PauseTimeout auto-lifts a pause. Zero (the default) means only a press at
	// the machine, or a restart, resumes.
	PauseTimeout time.Duration
	// BlocksReads makes a pause also refuse screenshot and control-tree reads, so
	// "stop" means stop rather than "keep watching silently".
	BlocksReads bool
}

// State is what health reports.
type State struct {
	Enabled         bool   `json:"enabled"`
	Running         bool   `json:"running"`
	Visible         bool   `json:"visible"`
	Paused          bool   `json:"paused"`
	Hotkey          string `json:"hotkey"`
	HotkeyDisplay   string `json:"hotkey_display,omitempty"`
	HotkeyBound     bool   `json:"hotkey_bound"`
	Corner          string `json:"corner"`
	IdleHideSec     int    `json:"idle_hide_seconds"`
	PauseTimeoutMin int    `json:"pause_timeout_minutes"`
	BlocksReads     bool   `json:"blocks_reads"`
	Pauses          int    `json:"pause_presses"`
	BlockedCalls    int    `json:"blocked_calls"`
	ToolCalls       int    `json:"tool_calls"`
	WriteCalls      int    `json:"write_calls"`
	LastAction      string `json:"last_action,omitempty"`
	LastActionAt    string `json:"last_action_at,omitempty"`
	PausedSince     string `json:"paused_since,omitempty"`
	ResumeInSec     int    `json:"resume_in_seconds,omitempty"`
	Error           string `json:"error,omitempty"`
}

// frame is the pre-rendered bar content: built under the service lock, read by the
// window procedure without touching that lock.
type frame struct {
	Lines   []string
	Colors  []uintptr
	Accent  uintptr
	Visible bool
}

// Service is one node's safety surface.
type Service struct {
	o  Options
	hk hotkey

	mu        sync.Mutex
	running   bool
	visible   bool
	paused    bool
	hkBound   bool
	err       string
	since     time.Time
	lastAt    time.Time
	lastAct   string
	lastWrite bool
	client    string
	presses   int
	blocked   int
	calls     int
	writes    int

	ov   *overlay
	done chan struct{}
}

// New records the options and parses the hotkey. A bad spec is kept as an error
// string rather than corrected: the node still runs, health says exactly why the
// key does nothing, and the operator fixes the flag instead of quietly getting a
// different binding than they asked for.
func New(o Options) *Service {
	if o.Corner == "" {
		o.Corner = "br"
	}
	s := &Service{o: o, done: make(chan struct{})}
	if o.Hotkey != "" {
		hk, err := parseHotkey(o.Hotkey)
		if err != nil {
			s.err = "热键 " + o.Hotkey + " 无效: " + err.Error()
		} else {
			s.hk = hk
		}
	}
	return s
}

// Run creates the window and pumps its messages. Call it in its own goroutine; it
// returns once Close has been handled.
func (s *Service) Run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(s.done)

	if !s.o.Enabled {
		return
	}
	ov := &overlay{svc: s, hk: s.hk}
	if err := ov.open(); err != nil {
		s.mu.Lock()
		if s.err == "" {
			s.err = fmt.Sprintf("指示条创建失败: %v", err)
		}
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	s.ov = ov
	s.running = true
	s.hkBound = ov.hkOK
	if s.err == "" && s.o.Hotkey != "" && !ov.hkOK {
		// A colliding hotkey means the kill switch is not armed. Say so instead of
		// letting the operator believe Ctrl+Alt+F9 will save them.
		s.err = fmt.Sprintf("热键 %s 注册失败（可能已被其它程序占用），暂停开关不可用", s.o.Hotkey)
	}
	s.mu.Unlock()

	ov.refresh()
	ov.run()

	s.mu.Lock()
	s.running = false
	s.hkBound = false
	s.ov = nil
	s.mu.Unlock()
	ov.close()
}

// Mark records one tool call so the bar can name it. It never waits on the UI
// thread — the repaint request is fire-and-forget.
func (s *Service) Mark(tool, client string, wrote bool) {
	if !s.o.Enabled {
		return
	}
	s.mu.Lock()
	s.calls++
	if wrote {
		s.writes++
	}
	s.lastAct, s.lastWrite, s.lastAt = tool, wrote, time.Now()
	if client != "" {
		s.client = client
	}
	ov := s.ov
	s.mu.Unlock()
	if ov != nil {
		ov.postFrame()
	}
}

// Refused reports whether the current state turns this call away.
func (s *Service) Refused(isWrite bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused && (isWrite || s.o.BlocksReads)
}

// Blocked counts a call the pause turned away, so the human sees it working.
func (s *Service) Blocked() {
	s.mu.Lock()
	s.blocked++
	ov := s.ov
	s.mu.Unlock()
	if ov != nil {
		ov.postFrame()
	}
}

// Paused reports the switch.
func (s *Service) Paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused
}

// Enabled reports whether the feature was asked for at all.
func (s *Service) Enabled() bool { return s.o.Enabled }

// Corner is the configured anchor.
func (s *Service) Corner() string { return s.o.Corner }

// SetPaused drives the switch from a non-hotkey path (tests, selftest). The hotkey
// itself goes through toggle below.
func (s *Service) SetPaused(v bool) {
	s.mu.Lock()
	if v == s.paused {
		s.mu.Unlock()
		return
	}
	s.paused = v
	if v {
		s.presses++
		s.since = time.Now()
	} else {
		s.since = time.Time{}
	}
	ov := s.ov
	s.mu.Unlock()
	if ov != nil {
		ov.postFrame()
	}
}

// toggle flips the switch, which is what one press at the machine does.
func (s *Service) toggle(string) { s.SetPaused(!s.Paused()) }

// tick runs from the overlay timer and returns true when the bar has to be drawn
// again.
func (s *Service) tick(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused && s.o.PauseTimeout > 0 && !s.since.IsZero() &&
		now.Sub(s.since) >= s.o.PauseTimeout {
		s.paused = false
		s.since = time.Time{}
		return true
	}
	want := s.wantedLocked(now)
	if want != s.visible {
		s.visible = want
		return true
	}
	return false
}

// wantedLocked is the visibility rule: up before anything happens, up while the
// agent is active, down once idle — but always up while paused, because that
// frame carries the only instruction the human needs.
func (s *Service) wantedLocked(now time.Time) bool {
	if s.paused {
		return true
	}
	if s.lastAt.IsZero() {
		return true
	}
	if s.o.IdleHide <= 0 {
		return true
	}
	return now.Sub(s.lastAt) <= s.o.IdleHide
}

// snapshot renders the bar's two lines.
func (s *Service) snapshot() *frame {
	s.mu.Lock()
	defer s.mu.Unlock()

	visible := s.o.Enabled && s.wantedLocked(time.Now())
	s.visible = visible

	key := s.hk.canonical()
	if key == "" {
		key = s.o.Hotkey
	}
	f := &frame{Visible: visible}
	switch {
	case s.paused:
		f.Accent = colStop
		tail := "在本机按 " + key + " 恢复"
		if s.o.PauseTimeout > 0 && !s.since.IsZero() {
			left := int((s.o.PauseTimeout - time.Since(s.since)).Seconds())
			if left < 0 {
				left = 0
			}
			tail = fmt.Sprintf("%s，或等 %ds 自动恢复", tail, left)
		}
		if s.blocked > 0 {
			tail = fmt.Sprintf("%s（已拦下 %d 次调用）", tail, s.blocked)
		}
		f.Lines = []string{"已被暂停 · 智能体已无法操作这台机器", tail}
		f.Colors = []uintptr{colStop, colDim}
	case s.lastAt.IsZero():
		f.Accent = colGold
		f.Lines = []string{"● AI 控制中", "等待第一次调用"}
		f.Colors = []uintptr{colGold, colDim}
	default:
		head := "● AI 控制中"
		if s.client != "" {
			head += " · " + truncate(s.client, 22)
		}
		kind := "只读"
		if s.lastWrite {
			kind = "写入"
		}
		f.Accent = colGold
		f.Lines = []string{head, fmt.Sprintf("%s · %s · %s",
			s.lastAct, kind, s.lastAt.Format("15:04:05"))}
		f.Colors = []uintptr{colGold, colDim}
	}
	return f
}

// State snapshots everything health reports.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{
		Enabled:         s.o.Enabled,
		Running:         s.running,
		Visible:         s.visible,
		Paused:          s.paused,
		Hotkey:          s.o.Hotkey,
		HotkeyDisplay:   s.hk.canonical(),
		HotkeyBound:     s.hkBound,
		Corner:          s.o.Corner,
		IdleHideSec:     int(s.o.IdleHide.Seconds()),
		PauseTimeoutMin: int(s.o.PauseTimeout.Minutes()),
		BlocksReads:     s.o.BlocksReads,
		Pauses:          s.presses,
		BlockedCalls:    s.blocked,
		ToolCalls:       s.calls,
		WriteCalls:      s.writes,
		Error:           s.err,
	}
	if !s.lastAt.IsZero() {
		st.LastAction = s.lastAct
		st.LastActionAt = s.lastAt.Format(time.RFC3339)
	}
	if s.paused && !s.since.IsZero() {
		st.PausedSince = s.since.Format(time.RFC3339)
		if s.o.PauseTimeout > 0 {
			if left := int((s.o.PauseTimeout - time.Since(s.since)).Seconds()); left > 0 {
				st.ResumeInSec = left
			}
		}
	}
	return st
}

// Close takes the overlay down and waits for the UI thread to leave.
func (s *Service) Close() {
	s.mu.Lock()
	ov := s.ov
	s.mu.Unlock()
	if ov != nil {
		ov.postQuit()
	}
	select {
	case <-s.done:
	case <-time.After(3 * time.Second):
	}
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
