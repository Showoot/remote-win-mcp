//go:build windows

// Package winpower keeps the controlled machine's session usable.
//
// A sleeping desktop is the most common silent failure in LAN automation: the
// port still answers, the handshake still succeeds, and every screenshot is
// black. SetThreadExecutionState is the only user-mode lever that prevents it,
// and its effect belongs to a thread, so the assertions happen on one goroutine
// pinned to one thread.
package winpower

import (
	"errors"
	"runtime"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

var (
	kernel32                    = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")
)

const (
	esContinuous      = 0x80000000
	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002

	reassertEvery = 30 * time.Second
)

// State is what health and the tool report.
type State struct {
	Enabled     bool   `json:"enabled"`
	KeepDisplay bool   `json:"keep_display"`
	Since       string `json:"since,omitempty"`
	LastApplied string `json:"last_applied,omitempty"`
	LastErr     string `json:"last_error,omitempty"`
}

// Keeper owns the pinned assertion goroutine.
type Keeper struct {
	mu      sync.Mutex
	enabled bool
	display bool
	since   time.Time
	last    time.Time
	lastErr error

	cmds chan command
	done chan struct{}
	quit chan struct{}
}

type command struct {
	enable  bool
	display bool
	reply   chan State
}

// NewKeeper returns a keeper with nothing asserted yet.
func NewKeeper() *Keeper {
	return &Keeper{
		cmds: make(chan command, 1),
		done: make(chan struct{}),
		quit: make(chan struct{}),
	}
}

// Set turns protection on or off. display only matters when enabled: without it
// the system stays awake but the screen is allowed to blank.
func (k *Keeper) Set(enable, display bool) State {
	k.mu.Lock()
	started := k.enabled
	k.mu.Unlock()
	if !enable && !started {
		return k.State()
	}

	cmd := command{enable: enable, display: display, reply: make(chan State, 1)}
	select {
	case k.cmds <- cmd:
	case <-k.done:
		return k.State()
	}
	select {
	case st := <-cmd.reply:
		return st
	case <-time.After(3 * time.Second):
		return k.State()
	}
}

// State snapshots the current setting for health and tool output.
func (k *Keeper) State() State {
	k.mu.Lock()
	defer k.mu.Unlock()
	st := State{Enabled: k.enabled, KeepDisplay: k.display}
	if !k.since.IsZero() {
		st.Since = k.since.Format(time.RFC3339)
	}
	if !k.last.IsZero() {
		st.LastApplied = k.last.Format(time.RFC3339)
	}
	if k.lastErr != nil {
		st.LastErr = k.lastErr.Error()
	}
	return st
}

// Run drives the pinned thread. Call it in its own goroutine; it returns when
// Close is called.
func (k *Keeper) Run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(k.done)

	ticker := time.NewTicker(reassertEvery)
	defer ticker.Stop()

	for {
		select {
		case <-k.quit:
			k.apply(false, false)
			return
		case cmd := <-k.cmds:
			k.apply(cmd.enable, cmd.display)
			cmd.reply <- k.State()
		case <-ticker.C:
			st := k.State()
			if st.Enabled {
				k.apply(true, st.KeepDisplay)
			}
		}
	}
}

// Close releases the assertion and unpins the thread.
func (k *Keeper) Close() {
	select {
	case k.quit <- struct{}{}:
	case <-k.done:
	}
}

func (k *Keeper) apply(enable, display bool) {
	flags := uintptr(esContinuous)
	if enable {
		flags |= esSystemRequired
		if display {
			flags |= esDisplayRequired
		}
	} else {
		display = false
	}

	ret, _, _ := procSetThreadExecutionState.Call(flags)
	now := time.Now()

	k.mu.Lock()
	defer k.mu.Unlock()
	if ret == 0 || ret == ^uintptr(0) {
		// A group policy can forbid the assertion; report it instead of
		// claiming the machine will stay awake.
		k.enabled = false
		k.display = false
		k.lastErr = errors.New("SetThreadExecutionState 被拒绝（可能被组策略限制）")
	} else {
		k.lastErr = nil
		k.enabled = enable
		k.display = display
		if enable && k.since.IsZero() {
			k.since = now
		}
		if !enable {
			k.since = time.Time{}
		}
	}
	k.last = now
}
