//go:build windows

package winui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"runtime"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

var moduser32 = windows.NewLazySystemDLL("user32.dll")

var procIsWindow = moduser32.NewProc("IsWindow")

func windowAlive(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindow.Call(hwnd)
	return r != 0
}

// Service owns the single OS thread that talks to UI Automation.
//
// COM is initialised once, on a thread pinned to a goroutine, and every request
// is serialised through it. Two reasons: cached UIA reads stay in one apartment
// instead of hopping between them, and concurrent tree walks against the same
// provider buy latency, not speed. A desktop only has one foreground anyway.
type Service struct {
	opts Options

	jobs chan *task

	mu      sync.Mutex
	started bool
	closed  bool
	stop    chan struct{}
	initErr error

	once sync.Once
	wg   sync.WaitGroup
}

type task struct {
	ctx      context.Context
	run      func(*worker) error
	done     chan struct{}
	enqueued time.Time
	err      error
}

// Stats is what health reports about the UIA layer.
type Stats struct {
	Started      bool   `json:"started"`
	Available    bool   `json:"available"`
	Error        string `json:"error,omitempty"`
	Cached       int    `json:"cached_elements"`
	Lookups      int64  `json:"element_lookups"`
	MaxNodes     int    `json:"max_nodes"`
	DesktopNodes int    `json:"desktop_max_nodes"`
	MaxDepth     int    `json:"max_depth"`
	WalkMS       int    `json:"walk_budget_ms"`
	CacheMin     int    `json:"cache_ttl_min"`
	DesktopOK    bool   `json:"desktop_root_allowed"`
}

// NewService returns a service that has not touched COM yet: the worker starts
// on the first request, so a node running in a disconnected session never loads
// UIAutomationCore at all.
func NewService(opts Options) *Service {
	return &Service{opts: opts.withDefaults(), jobs: make(chan *task)}
}

// Options exposes the effective limits.
func (s *Service) Options() Options { return s.opts }

// Stats renders the UIA layer for the health tool.
func (s *Service) Stats() Stats {
	s.mu.Lock()
	available := s.workerOKLocked()
	errText := ""
	if s.initErr != nil {
		errText = s.initErr.Error()
	}
	closed := s.closed
	s.mu.Unlock()

	st := Stats{
		Started:      s.startedFlag(),
		Available:    available,
		Error:        errText,
		MaxNodes:     s.opts.MaxNodes,
		DesktopNodes: s.opts.DesktopMaxNodes,
		MaxDepth:     s.opts.MaxDepth,
		WalkMS:       int(s.opts.WalkBudget / time.Millisecond),
		CacheMin:     int(s.opts.CacheTTL / time.Minute),
		DesktopOK:    s.opts.AllowDesktop,
	}
	if !closed && available {
		// Asking the worker for its cache size is a round trip, so only do it
		// when someone actually asked for health; a dead worker means zero.
		_ = s.call(context.Background(), func(w *worker) error {
			st.Cached = w.cachedCount()
			st.Lookups = w.lookups
			return nil
		})
	}
	return st
}

func (s *Service) startedFlag() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started
}

func (s *Service) workerOKLocked() bool { return s.started && s.initErr == nil }

func (s *Service) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if s.started && s.initErr == nil {
		return nil
	}
	// A previous attempt failed (locked desktop, missing DLL): retry rather than
	// keeping the node blind forever.
	s.stop = make(chan struct{})
	ready := make(chan error, 1)
	s.wg.Add(1)
	go s.run(ready, s.stop)
	err := <-ready
	if err != nil {
		s.started = false
		s.initErr = err
		return err
	}
	s.started = true
	s.initErr = nil
	return nil
}

func (s *Service) run(ready chan<- error, stop chan struct{}) {
	defer s.wg.Done()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	owned, err := coInit()
	if err != nil {
		ready <- err
		return
	}
	if owned {
		defer coUninit()
	}

	auto, err := newAutomation()
	if err != nil {
		ready <- err
		return
	}
	w, err := newWorker(auto, s.opts)
	if err != nil {
		auto.obj.release()
		ready <- err
		return
	}
	ready <- nil

	for {
		select {
		case t := <-s.jobs:
			if err := t.ctx.Err(); err != nil {
				t.err = err
			} else {
				t.err = t.run(w)
			}
			close(t.done)
		case <-stop:
			w.close()
			return
		}
	}
}

// call runs fn on the COM thread and waits for it, honouring ctx.
func (s *Service) call(ctx context.Context, fn func(*worker) error) error {
	if err := s.start(); err != nil {
		return err
	}
	t := &task{ctx: ctx, run: fn, done: make(chan struct{}), enqueued: time.Now()}
	s.mu.Lock()
	stop := s.stop
	s.mu.Unlock()
	select {
	case s.jobs <- t:
	case <-ctx.Done():
		return ctx.Err()
	case <-stop:
		return ErrClosed
	}
	select {
	case <-t.done:
		return t.err
	case <-ctx.Done():
		// The COM call is in flight and cannot be interrupted, so the worker
		// finishes it and drops the result. Saying so beats pretending the action
		// never happened: the agent must not assume nothing changed.
		return &BusyError{Waiting: time.Since(t.enqueued)}
	}
}

// Close shuts the worker down and releases every cached element.
func (s *Service) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		stop := s.stop
		running := s.started && s.initErr == nil
		s.mu.Unlock()
		if running && stop != nil {
			close(stop)
		}
		s.wg.Wait()
	})
}

// worker holds the COM objects that live for the thread's lifetime, plus the
// element cache the follow-up calls read from. Everything in here is touched
// only from the worker goroutine, so it needs no locking.
type worker struct {
	auto     automation
	walker   obj
	cache    obj
	patterns []int32
	elements map[string]*entry
	order    []string
	lookups  int64
	opts     Options
}

type entry struct {
	element obj
	window  uintptr // the window the snapshot came from, for liveness
	role    string
	name    string
	id      string
	added   time.Time
	last    time.Time
}

func newWorker(auto automation, opts Options) (*worker, error) {
	walker, err := auto.controlViewWalker()
	if err != nil {
		return nil, err
	}
	w := &worker{
		auto:     auto,
		walker:   walker,
		elements: map[string]*entry{},
		opts:     opts,
		patterns: []int32{patInvoke, patValue, patToggle, patExpandCollapse, patSelectionItem, patScrollItem},
	}
	cache, err := auto.newCache(w.patterns...)
	if err != nil {
		walker.release()
		return nil, err
	}
	w.cache = cache
	return w, nil
}

func (w *worker) close() {
	for _, e := range w.elements {
		e.element.release()
	}
	w.elements = map[string]*entry{}
	w.order = nil
	w.cache.release()
	w.walker.release()
	w.auto.obj.release()
}

// newID mints the short handle an agent passes back. Random rather than
// sequential so an id from an expired snapshot cannot land on a new element.
func newID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "e-now"
	}
	return "e" + hex.EncodeToString(b[:])
}

// remember keeps an element alive so a follow-up call can act on it without
// re-walking the tree. Oldest entries are released first once the cap or the TTL
// is exceeded.
func (w *worker) remember(e obj, window uintptr, role, name string) string {
	now := time.Now()
	id := newID()
	w.elements[id] = &entry{element: e, window: window, role: role, name: name, id: id, added: now, last: now}
	w.order = append(w.order, id)
	w.evict(now)
	return id
}

func (w *worker) evict(now time.Time) {
	for len(w.order) > 0 {
		oldest := w.elements[w.order[0]]
		if len(w.order) <= w.opts.MaxCached && now.Sub(oldest.last) < w.opts.CacheTTL {
			break
		}
		oldest.element.release()
		delete(w.elements, oldest.id)
		w.order = w.order[1:]
	}
}

// lookup resolves an id and refreshes its eviction position.
func (w *worker) lookup(id string, now time.Time) (*entry, error) {
	w.evict(now)
	e, ok := w.elements[id]
	if !ok {
		return nil, &NotFoundError{ID: id}
	}
	e.last = now
	w.touch(id)
	w.lookups++
	return e, nil
}

// touch moves an id to the back of the eviction queue, so a control the caller keeps
// working on outlives one that an old snapshot merely mentioned first.
func (w *worker) touch(id string) {
	for i, other := range w.order {
		if other != id {
			continue
		}
		w.order = append(append(w.order[:i], w.order[i+1:]...), id)
		return
	}
	w.order = append(w.order, id)
}

func (w *worker) cachedCount() int { return len(w.elements) }
