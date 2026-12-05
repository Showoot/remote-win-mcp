package winui

import (
	"errors"
	"time"
)

// Rect is a physical-pixel rectangle in virtual-desktop absolute coordinates,
// the same frame the screenshot and input tools use.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// Empty marks elements UIA reported without geometry.
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// Center is where a real mouse click would land.
func (r Rect) Center() (int, int) { return r.X + r.W/2, r.Y + r.H/2 }

// Node is one row of a tree snapshot. It is deliberately flat: an agent reads
// the list once and then acts on IDs instead of re-querying the desktop.
type Node struct {
	ID           string   `json:"id"`
	Depth        int      `json:"depth"`
	Role         string   `json:"role"`
	Name         string   `json:"name,omitempty"`
	AutomationID string   `json:"automation_id,omitempty"`
	Class        string   `json:"class,omitempty"`
	Value        string   `json:"value,omitempty"`
	Rect         Rect     `json:"rect"`
	Enabled      bool     `json:"enabled"`
	Offscreen    bool     `json:"offscreen,omitempty"`
	Focusable    bool     `json:"focusable,omitempty"`
	Focused      bool     `json:"focused,omitempty"`
	Password     bool     `json:"password,omitempty"`
	Selected     bool     `json:"selected,omitempty"`
	Toggle       string   `json:"toggle,omitempty"`
	Expand       string   `json:"expand,omitempty"`
	Actions      []string `json:"actions,omitempty"`
	HelpText     string   `json:"help,omitempty"`
	ItemStatus   string   `json:"item_status,omitempty"`
	Framework    string   `json:"framework,omitempty"`
	HWND         uintptr  `json:"hwnd,omitempty"`
}

// Root describes what a snapshot was taken from.
type Root struct {
	Kind      string  `json:"kind"`
	HWND      uintptr `json:"hwnd,omitempty"`
	Title     string  `json:"title,omitempty"`
	Role      string  `json:"role"`
	Framework string  `json:"framework,omitempty"`
	ProcessID int32   `json:"process_id,omitempty"`
}

// Snapshot is one read of a subtree plus the accounting needed to tell whether
// the read was complete. Visited counts every element the walk opened, Matched
// the ones the filter accepted, and Skipped the rows dropped from the reply —
// which differs from Matched only because a tree keeps the ancestors too.
type Snapshot struct {
	ID        string `json:"snapshot"`
	Root      Root   `json:"root"`
	Nodes     []Node `json:"nodes"`
	Visited   int    `json:"visited"`
	Matched   int    `json:"matched"`
	Skipped   int    `json:"skipped"`
	Truncated string `json:"truncated,omitempty"`
	Note      string `json:"note,omitempty"`
	TookMS    int64  `json:"took_ms"`
}

// Filter narrows a snapshot. Zero values mean "don't filter", never "match
// nothing".
type Filter struct {
	Role             string
	NameContains     string
	AutomationID     string
	ClassContains    string
	InteractiveOnly  bool
	IncludeOffscreen bool
	MaxDepth         int
	MaxNodes         int
}

// Options are the operator-set limits handed to NewService. Zero fields fall
// back to the package defaults so tests and embedding stay short.
type Options struct {
	MaxNodes        int
	DesktopMaxNodes int
	MaxDepth        int
	WalkBudget      time.Duration
	CacheTTL        time.Duration
	MaxCached       int
	AllowDesktop    bool
}

// Defaults for the winui limits, mirrored by the flags in main.go.
const (
	DefaultMaxNodes        = 400
	DefaultDesktopMaxNodes = 800
	DefaultMaxDepth        = 14
	DefaultWalkMS          = 5000
	DefaultCacheMin        = 10
	DefaultMaxCached       = 4000
)

func (o Options) withDefaults() Options {
	if o.MaxNodes <= 0 {
		o.MaxNodes = DefaultMaxNodes
	}
	if o.DesktopMaxNodes <= 0 {
		o.DesktopMaxNodes = DefaultDesktopMaxNodes
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = DefaultMaxDepth
	}
	if o.WalkBudget <= 0 {
		o.WalkBudget = time.Duration(DefaultWalkMS) * time.Millisecond
	}
	if o.CacheTTL <= 0 {
		o.CacheTTL = time.Duration(DefaultCacheMin) * time.Minute
	}
	if o.MaxCached <= 0 {
		o.MaxCached = DefaultMaxCached
	}
	return o
}

// ErrClosed means the service was shut down while a request was queued.
var ErrClosed = errors.New("winui: 服务已关闭")

// NotFoundError reports an element id the cache no longer holds.
type NotFoundError struct{ ID string }

func (e *NotFoundError) Error() string { return "winui: 缓存里没有 " + e.ID }

// StaleError reports an element whose UIA provider has gone away: the window
// closed, the control was destroyed, or the page re-rendered.
type StaleError struct {
	ID     string
	Reason string
}

func (e *StaleError) Error() string {
	return "winui: 元素 " + e.ID + " 已失效（" + e.Reason + "）"
}

// UnsupportedError reports the element does not implement the pattern the action
// needs, along with what it does implement.
type UnsupportedError struct {
	ID        string
	Action    string
	Supported []string
	Role      string
}

func (e *UnsupportedError) Error() string {
	return "winui: " + e.ID + " 不支持 " + e.Action
}

// DesktopNotAllowedError is returned for root=desktop when the operator has not
// opened it up with --uia-desktop-root.
type DesktopNotAllowedError struct{}

func (e *DesktopNotAllowedError) Error() string {
	return "winui: 未启用整桌面遍历（服务端 --uia-desktop-root）"
}

// BusyError means the single COM worker was still busy with another request when
// this one gave up waiting.
type BusyError struct{ Waiting time.Duration }

func (e *BusyError) Error() string {
	return "winui: UIA 工作线程繁忙，等了 " + e.Waiting.String()
}
