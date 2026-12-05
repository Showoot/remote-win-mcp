//go:build windows

package winui

import "context"

// The exported surface the node layer calls. Every method runs its body on the
// COM worker thread and honours ctx while waiting for it, so a client that hangs
// up cannot wedge the node's UIA access for the next caller.

// Snapshot returns the tree under hwnd (0 for the whole desktop) when tree=true,
// which also keeps the ancestors of every match so the flat list still reads as a
// hierarchy.
func (s *Service) Snapshot(ctx context.Context, hwnd uintptr, f Filter, tree bool) (*Snapshot, error) {
	var snap *Snapshot
	err := s.call(ctx, func(w *worker) error {
		got, err := w.snapshot(hwnd, f, tree)
		snap = got
		return err
	})
	return snap, err
}

// Search returns only the elements matching f, without the surrounding tree.
func (s *Service) Search(ctx context.Context, hwnd uintptr, f Filter) (*Snapshot, error) {
	return s.Snapshot(ctx, hwnd, f, false)
}

// Info re-reads one cached element so a caller can check a control it already
// has an id for.
func (s *Service) Info(ctx context.Context, id string) (Node, error) {
	var node Node
	err := s.call(ctx, func(w *worker) error {
		got, err := w.info(id)
		node = got
		return err
	})
	return node, err
}

// Click prefers the element's own control pattern and only falls back to a
// coordinate, which is why the outcome says how it was done.
func (s *Service) Click(ctx context.Context, id string) (*Outcome, error) {
	var out *Outcome
	err := s.call(ctx, func(w *worker) error {
		got, err := w.click(id)
		out = got
		return err
	})
	return out, err
}

// Act runs one named action against a cached element. arg is only used by
// set_value.
func (s *Service) Act(ctx context.Context, id, action, arg string) (*Outcome, error) {
	var out *Outcome
	err := s.call(ctx, func(w *worker) error {
		got, err := w.act(id, action, arg)
		out = got
		return err
	})
	return out, err
}

// DesktopAllowed tells the node layer whether root=desktop is open on this
// instance, so it can say so in the tool description instead of letting the
// agent discover the refusal.
func (s *Service) DesktopAllowed() bool { return s.opts.AllowDesktop }
