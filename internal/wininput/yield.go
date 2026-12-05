//go:build windows

package wininput

import (
	"context"
	"errors"
	"sync"
	"time"
)

// HumanActiveReason is the message an agent gets when a real person keeps
// using the machine past the wait budget. It is deliberately a sentence the
// agent can relay to a human without reinterpreting it.
const HumanActiveReason = "Human is actively using the remote PC, operation aborted."

// ErrHumanActive means the yield budget ran out, not that injection failed.
var ErrHumanActive = errors.New(HumanActiveReason)

// DesktopBlockedError reports a condition no retry can wait out: the console is
// locked, on a secure desktop, or detached. A person has to intervene.
type DesktopBlockedError struct {
	Reason string
}

func (e *DesktopBlockedError) Error() string {
	return "被控机桌面当前不可注入 (" + e.Reason + ")，需要人工处理"
}

// Clock decouples the waiting loop from wall time so tests can run a 15 second
// budget in microseconds.
type Clock interface {
	Now() time.Time
	Sleep(time.Duration)
}

// RealClock is the production clock.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now() }

func (RealClock) Sleep(d time.Duration) { time.Sleep(d) }

// injectGrace absorbs the difference between the system timer resolution
// GetLastInputInfo reports and the wall clock the agent stamps itself with.
const injectGrace = 60 * time.Millisecond

// Activity answers "when did a *human* last touch this machine". GetLastInputInfo
// counts injected input too, so two agent actions in a row would otherwise make
// the agent wait for itself. The fix is to remember our own injection stamps and
// only credit later events to a person.
type Activity struct {
	mu           sync.Mutex
	clk          Clock
	idle         func() (time.Duration, error)
	lastInjected time.Time
	humanLast    time.Time
}

// NewActivity wires an idle source; nil means the platform's own reading.
func NewActivity(clk Clock, idle func() (time.Duration, error)) *Activity {
	if clk == nil {
		clk = RealClock{}
	}
	if idle == nil {
		idle = IdleSince
	}
	return &Activity{clk: clk, idle: idle}
}

var defaultActivity = NewActivity(RealClock{}, IdleSince)

// DefaultActivity is the instance every SendInput path marks.
func DefaultActivity() *Activity { return defaultActivity }

// MarkInjection records that the agent just produced input on this desktop.
func (a *Activity) MarkInjection() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastInjected = a.clk.Now()
}

// HumanIdle returns how long the machine has been free of input that the agent
// did not inject itself.
func (a *Activity) HumanIdle() (time.Duration, error) {
	idle, err := a.idle()
	if err != nil {
		return 0, err
	}
	now := a.clk.Now()
	lastEvent := now.Add(-idle)

	a.mu.Lock()
	defer a.mu.Unlock()
	// GetLastInputInfo ticks at the system timer resolution, so an event that is
	// only microseconds newer than our own injection is almost certainly ours.
	if lastEvent.After(a.lastInjected.Add(injectGrace)) || a.humanLast.IsZero() {
		a.humanLast = lastEvent
	}
	return now.Sub(a.humanLast), nil
}

// YieldPolicy is the resolved --yield-* configuration.
type YieldPolicy struct {
	// NeedIdle is how long the human must have been idle before the agent acts.
	// Zero switches the whole mechanism off.
	NeedIdle time.Duration
	MaxWait  time.Duration
	Poll     time.Duration
}

// ReadyFunc reports whether the desktop accepts input, returning the blocking
// reason when it does not.
type ReadyFunc func() (bool, string)

// Yielder is the gate every write action passes through.
type Yielder struct {
	Policy YieldPolicy
	Act    *Activity
	Clk    Clock
	Ready  ReadyFunc
}

// NewYielder builds a production yielder from configuration.
func NewYielder(p YieldPolicy, ready ReadyFunc) *Yielder {
	return &Yielder{Policy: p, Act: defaultActivity, Clk: RealClock{}, Ready: ready}
}

// Outcome tells the agent what waiting cost.
type Outcome struct {
	YieldedMS int64 `json:"yielded_ms,omitempty"`
	Forced    bool  `json:"forced,omitempty"`
}

// Acquire waits out a busy human. force skips the wait but never the
// lock-screen check, because waiting is optional and injecting into a locked
// desktop is not.
func (y *Yielder) Acquire(ctx context.Context, force bool) (Outcome, error) {
	if y == nil {
		return Outcome{}, nil
	}
	if y.Ready != nil {
		if ok, reason := y.Ready(); !ok {
			return Outcome{}, &DesktopBlockedError{Reason: reason}
		}
	}
	if y.Policy.NeedIdle <= 0 {
		return Outcome{}, nil
	}

	clk := y.Clk
	if clk == nil {
		clk = RealClock{}
	}
	act := y.Act
	if act == nil {
		act = defaultActivity
	}
	poll := y.Policy.Poll
	if poll <= 0 {
		poll = 250 * time.Millisecond
	}

	start := clk.Now()
	deadline := start.Add(y.Policy.MaxWait)
	for {
		idle, err := act.HumanIdle()
		if err != nil {
			return Outcome{YieldedMS: elapsedMS(clk, start)}, err
		}
		if idle >= y.Policy.NeedIdle {
			return Outcome{YieldedMS: elapsedMS(clk, start)}, nil
		}
		if force {
			return Outcome{YieldedMS: elapsedMS(clk, start), Forced: true}, nil
		}
		if !clk.Now().Before(deadline) {
			return Outcome{YieldedMS: elapsedMS(clk, start)}, ErrHumanActive
		}
		if ctx != nil && ctx.Err() != nil {
			return Outcome{YieldedMS: elapsedMS(clk, start)}, ctx.Err()
		}
		clk.Sleep(poll)
		poll *= 2
		if poll > time.Second {
			poll = time.Second
		}
	}
}

func elapsedMS(clk Clock, from time.Time) int64 {
	return clk.Now().Sub(from).Milliseconds()
}
