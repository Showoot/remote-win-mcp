//go:build windows

package winwin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MaxWait bounds a single wait so a typo cannot park an HTTP request forever.
const MaxWait = 60 * time.Second

// Want says which window counts as "the one we are waiting for".
type Want struct {
	TitleContains string
	TitleExact    string
	Process       string
	Not           HWND
}

// Empty reports that nothing was asked for, which is an error rather than a
// wildcard match on the first window in Z-order.
func (w Want) Empty() bool {
	return strings.TrimSpace(w.TitleContains) == "" &&
		strings.TrimSpace(w.TitleExact) == "" &&
		strings.TrimSpace(w.Process) == ""
}

// Match is case-insensitive, like every other string comparison an operator
// would type by hand.
func (w Want) Match(i Info) bool {
	if w.Not != 0 && i.HWND == uint64(w.Not) {
		return false
	}
	if w.TitleExact != "" && !strings.EqualFold(strings.TrimSpace(i.Title), strings.TrimSpace(w.TitleExact)) {
		return false
	}
	if w.TitleContains != "" && !strings.Contains(strings.ToLower(i.Title), strings.ToLower(w.TitleContains)) {
		return false
	}
	if w.Process != "" {
		want := strings.ToLower(w.Process)
		got := strings.ToLower(i.Process)
		if got != want && strings.TrimSuffix(got, ".exe") != strings.TrimSuffix(want, ".exe") {
			return false
		}
	}
	return true
}

// Lister supplies the current windows; tests inject a fake one.
type Lister func() ([]Info, error)

// Wait polls until a window matches. It is the primitive an agent uses for
// "the program finished starting" or "the dialog appeared", which is far
// cheaper than re-listing windows into its context every 200ms.
func Wait(ctx context.Context, w Want, timeout time.Duration, list Lister) (Info, error) {
	if w.Empty() {
		return Info{}, errors.New("wait_for_window 需要 title_contains / title_exact / process 之一")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if timeout > MaxWait {
		timeout = MaxWait
	}
	const interval = 200 * time.Millisecond

	deadline := time.Now().Add(timeout)
	for {
		windows, err := list()
		if err != nil {
			return Info{}, err
		}
		for _, i := range windows {
			if w.Match(i) {
				return i, nil
			}
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return Info{}, fmt.Errorf("等待 %s 超时（%s），当前前台是 %q", describeWant(w), timeout, ForegroundTitle())
		}
		if ctx != nil && ctx.Err() != nil {
			return Info{}, ctx.Err()
		}
		if remain < interval {
			time.Sleep(remain)
		} else {
			time.Sleep(interval)
		}
	}
}

func describeWant(w Want) string {
	parts := []string{}
	if w.TitleExact != "" {
		parts = append(parts, fmt.Sprintf("title=%q", w.TitleExact))
	}
	if w.TitleContains != "" {
		parts = append(parts, fmt.Sprintf("title~%q", w.TitleContains))
	}
	if w.Process != "" {
		parts = append(parts, fmt.Sprintf("process=%q", w.Process))
	}
	return strings.Join(parts, " ")
}

// WaitFor is the production entry point.
func WaitFor(ctx context.Context, w Want, timeout time.Duration) (Info, error) {
	return Wait(ctx, w, timeout, List)
}
