//go:build windows

package winui

import (
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// read is one property expressed as its cached and current vtable slots. The
// cached getter is tried first: after a BuildCache walk it is a memory read. If
// a provider left the cache empty the current getter still answers, at the cost
// of one round trip.
type read struct{ cached, current int }

var (
	rdControlType = read{sElemCachedControlType, sElemCurrentControlType}
	rdName        = read{sElemCachedName, sElemCurrentName}
	rdAutoID      = read{sElemCachedAutomationId, sElemCurrentAutomationId}
	rdClass       = read{sElemCachedClassName, sElemCurrentClassName}
	rdHelp        = read{sElemCachedHelpText, sElemCurrentHelpText}
	rdFramework   = read{sElemCachedFrameworkId, sElemCurrentFrameworkId}
	rdItemStatus  = read{sElemCachedItemStatus, sElemCurrentItemStatus}
	rdRect        = read{sElemCachedBoundingRect, sElemCurrentBoundingRect}
	rdEnabled     = read{sElemCachedIsEnabled, sElemCurrentIsEnabled}
	rdOffscreen   = read{sElemCachedIsOffscreen, sElemCurrentIsOffscreen}
	rdFocusable   = read{sElemCachedIsKeyboardFocus, sElemCurrentIsKeyboardFocus}
	rdFocused     = read{sElemCachedHasKeyboardFocus, sElemCurrentHasKeyboardFocus}
	rdPassword    = read{sElemCachedIsPassword, sElemCurrentIsPassword}
	rdHwnd        = read{sElemCachedNativeWindowHandle, sElemCurrentNativeWindow}
)

func (w *worker) str(e obj, r read) string {
	if s, err := e.stringProp(r.cached); err == nil {
		return s
	}
	s, _ := e.stringProp(r.current)
	return s
}

func (w *worker) num(e obj, r read) int32 {
	if v, err := e.intProp(r.cached); err == nil {
		return v
	}
	v, _ := e.intProp(r.current)
	return v
}

func (w *worker) flag(e obj, r read) bool {
	if v, err := e.boolProp(r.cached); err == nil {
		return v
	}
	v, _ := e.boolProp(r.current)
	return v
}

func (w *worker) rect(e obj, r read) Rect {
	if v, err := e.rectProp(r.cached); err == nil {
		return rectTo(v)
	}
	v, _ := e.rectProp(r.current)
	return rectTo(v)
}

func rectTo(r rect) Rect {
	return Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
}

// rawRow is a visited element plus the COM reference that has to be either
// handed to the cache or released.
type rawRow struct {
	node   Node
	handle obj
	keep   bool
	parent int // index into rows of the nearest kept ancestor, -1 for the root
}

// walkState carries the budget so a deep tree cannot pin the COM thread.
type walkState struct {
	w        *worker
	rows     []rawRow
	visited  int
	skipped  int
	stack    []int
	maxRows  int
	maxDepth int
	deadline time.Time
	stop     string
	filter   Filter
}

func (st *walkState) rowOf(e obj, depth int) (rawRow, error) {
	roleID := st.w.num(e, rdControlType)
	name := strings.TrimSpace(st.w.str(e, rdName))
	hwndVal := uintptr(0)
	if v, err := e.hwndProp(sElemCachedNativeWindowHandle); err == nil {
		hwndVal = v
	} else if v, err := e.hwndProp(sElemCurrentNativeWindow); err == nil {
		hwndVal = v
	}
	row := rawRow{
		node: Node{
			Depth:        depth,
			Role:         ControlTypeName(roleID),
			Name:         name,
			AutomationID: st.w.str(e, rdAutoID),
			Class:        st.w.str(e, rdClass),
			HelpText:     st.w.str(e, rdHelp),
			Framework:    st.w.str(e, rdFramework),
			ItemStatus:   st.w.str(e, rdItemStatus),
			Rect:         st.w.rect(e, rdRect),
			Enabled:      st.w.flag(e, rdEnabled),
			Offscreen:    st.w.flag(e, rdOffscreen),
			Focusable:    st.w.flag(e, rdFocusable),
			Focused:      st.w.flag(e, rdFocused),
			Password:     st.w.flag(e, rdPassword),
			HWND:         hwndVal,
		},
		handle: e,
		parent: -1,
	}
	row.node.Actions, row.node.Value, row.node.Toggle, row.node.Expand, row.node.Selected = st.w.patternFacts(e)
	return row, nil
}

// patternFacts lists the control patterns an element answers and reads the small
// amount of state the agent needs to decide what to click.
func (w *worker) patternFacts(e obj) (actions []string, value string, toggle string, expand string, selected bool) {
	for _, pat := range w.patterns {
		var (
			iid  *windows.GUID
			name string
		)
		switch pat {
		case patInvoke:
			iid, name = &iidInvokePattern, "invoke"
		case patValue:
			iid, name = &iidValuePattern, "value"
		case patToggle:
			iid, name = &iidTogglePattern, "toggle"
		case patExpandCollapse:
			iid, name = &iidExpandPattern, "expand"
		case patSelectionItem:
			iid, name = &iidSelItemPattern, "select"
		case patScrollItem:
			iid, name = &iidScrollItemPatt, "scroll"
		}
		// A cached pattern that is absent, or that fails to resolve, means this
		// element does not support it. Neither is a walk error.
		p, err := e.cachedPattern(pat, iid)
		if err != nil || p == 0 {
			continue
		}
		actions = append(actions, name)
		switch pat {
		case patValue:
			// A provider that skips the cached copy still answers the current getter,
			// so the state arrives even when the walk paid for nothing. One round trip
			// per control, only on the miss.
			if v, err := p.stringProp(sPatternFirst + 3); err == nil { // get_CachedValue
				value = v
			} else if v, err := valueText(p); err == nil {
				value = v
			}
		case patToggle:
			if v, err := p.intProp(sPatternFirst + 2); err == nil { // get_CachedToggleState
				toggle = ToggleStateName(v)
			} else if v, err := toggleState(p); err == nil {
				toggle = ToggleStateName(v)
			}
		case patExpandCollapse:
			if v, err := p.intProp(sPatternFirst + 3); err == nil { // get_CachedExpandCollapseState
				expand = ExpandStateName(v)
			} else if v, err := expandState(p); err == nil {
				expand = ExpandStateName(v)
			}
		case patSelectionItem:
			if v, err := p.boolProp(sPatternFirst + 5); err == nil { // get_CachedIsSelected
				selected = v
			} else if v, err := itemSelected(p); err == nil {
				selected = v
			}
		}
		p.release()
	}
	return actions, value, toggle, expand, selected
}

func (e obj) cachedPattern(patternID int32, iid *windows.GUID) (obj, error) {
	var p uintptr
	if err := call(e, sElemGetCachedPattern, uintptr(uint32(patternID)), uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, nil // not in the cache means not supported here
	}
	raw := obj(p)
	if raw == 0 {
		return 0, nil
	}
	out, err := queryInterface(raw, iid, "QueryInterface(pattern)")
	raw.release()
	if err != nil {
		return 0, nil
	}
	return out, nil
}

// matches applies the filter to one row. An empty filter keeps everything that
// is on screen.
func (f Filter) matches(row rawRow) bool {
	n := row.node
	if !f.IncludeOffscreen && n.Offscreen {
		return false
	}
	if f.Role != "" && n.Role != f.Role {
		return false
	}
	if f.NameContains != "" && !containsFold(n.Name, f.NameContains) {
		return false
	}
	if f.AutomationID != "" && !equalFold(n.AutomationID, f.AutomationID) {
		return false
	}
	if f.ClassContains != "" && !containsFold(n.Class, f.ClassContains) {
		return false
	}
	if f.InteractiveOnly && !interactive(n) {
		return false
	}
	return true
}

// interactive is the "a bot could do something with this" test used by
// interactive_only=true.
func interactive(n Node) bool {
	if len(n.Actions) > 0 || n.Focusable || n.Role == "edit" || n.Role == "combobox" {
		return true
	}
	switch n.Role {
	case "button", "checkbox", "radiobutton", "menuitem", "tabitem", "hyperlink", "listitem", "treeitem", "splitbutton":
		return true
	}
	return false
}

func containsFold(hay, needle string) bool {
	return strings.Contains(strings.ToLower(hay), strings.ToLower(needle))
}

func equalFold(a, b string) bool { return strings.EqualFold(a, b) }

// walk visits parent's children depth-first, stopping at the first budget that
// runs out and recording which one it was.
func (st *walkState) walk(parent obj, depth int) error {
	if depth > st.maxDepth {
		st.stop = "depth"
		return nil
	}
	child, err := firstChild(st.w.walker, parent, st.w.cache)
	if err != nil {
		return err
	}
	for child != 0 {
		st.visited++
		if st.visited > st.maxRows {
			child.release()
			st.stop = "nodes"
			return nil
		}
		if time.Now().After(st.deadline) {
			child.release()
			st.stop = "budget"
			return nil
		}
		row, err := st.rowOf(child, depth)
		if err != nil {
			child.release()
			return err
		}
		row.parent = st.top()
		keep := st.filter.matches(row)
		row.keep = keep
		index := len(st.rows)
		st.rows = append(st.rows, row)
		if keep {
			st.stack = append(st.stack, index)
		}
		if err := st.walk(child, depth+1); err != nil {
			return err
		}
		if keep {
			st.stack = st.stack[:len(st.stack)-1]
		}
		next, err := nextSibling(st.w.walker, child, st.w.cache)
		if err != nil {
			return err
		}
		// child's reference moved into st.rows, so it must not be released here —
		// the row owns it until the snapshot either caches or frees it.
		child = next
		if st.stop != "" {
			return nil
		}
	}
	return nil
}

func (st *walkState) top() int {
	if len(st.stack) == 0 {
		return -1
	}
	return st.stack[len(st.stack)-1]
}

// snapshot walks the subtree under hwnd (or the desktop when hwnd is 0), keeps
// the rows that match the filter, and hands out the ids the action calls use.
// tree=true additionally returns the ancestors of every match so the flat list
// still reads as a hierarchy; tree=false, used by find_elements, returns matches
// only.
func (w *worker) snapshot(hwnd uintptr, f Filter, tree bool) (*Snapshot, error) {
	var (
		root    obj
		err     error
		ceiling = w.opts.MaxNodes
	)
	if hwnd == 0 {
		// Whole-desktop walks are the easy way to blow up a context window, so
		// they answer to their own ceiling and to an explicit operator switch.
		if !w.opts.AllowDesktop {
			return nil, &DesktopNotAllowedError{}
		}
		ceiling = w.opts.DesktopMaxNodes
		root, err = w.auto.desktopRoot()
	} else {
		root, err = w.auto.elementFromWindow(hwnd)
	}
	if err != nil {
		return nil, err
	}
	defer root.release()

	cachedRoot, cacheErr := root.updatedCache(w.cache)
	if cacheErr != nil {
		cachedRoot = root // fall back to current-property reads for this node
	} else {
		defer cachedRoot.release()
	}

	started := time.Now()
	maxRows := pick(f.MaxNodes, ceiling)
	maxDepth := pick(f.MaxDepth, w.opts.MaxDepth)
	st := &walkState{
		w:        w,
		filter:   f,
		maxRows:  maxRows,
		maxDepth: maxDepth,
		deadline: started.Add(w.opts.WalkBudget),
		stack:    []int{-1},
	}
	rootRow, err := st.rowOf(cachedRoot, 0)
	if err != nil {
		return nil, err
	}
	// The root itself is not a cached handle we can hand out, so it is described
	// separately and its children carry the walk.
	rootRow.handle = 0
	st.rows = append(st.rows, rootRow)
	if err := st.walk(cachedRoot, 1); err != nil {
		releaseRows(st.rows)
		return nil, err
	}

	snap := &Snapshot{
		ID:      newID(),
		Visited: st.visited,
		TookMS:  time.Since(started).Milliseconds(),
	}
	snap.Root = w.rootInfo(cachedRoot, rootRow.node, hwnd)

	// Matched counts real filter hits; the rows list additionally carries the
	// ancestors that give a tree snapshot its shape.
	keep := make([]bool, len(st.rows))
	for i, row := range st.rows {
		if i == 0 {
			continue
		}
		if !row.keep {
			continue
		}
		snap.Matched++
		keep[i] = true
		if tree {
			for p := row.parent; p > 0; p = st.rows[p].parent {
				keep[p] = true
			}
		}
	}

	for i := range st.rows {
		if i == 0 {
			continue // snap.Root describes it
		}
		row := &st.rows[i]
		if !keep[i] {
			row.handle.release()
			snap.Skipped++
			continue
		}
		node := row.node
		node.ID = w.remember(row.handle, hwnd, node.Role, node.Name)
		row.handle = 0 // ownership moved into the element cache
		snap.Nodes = append(snap.Nodes, node)
	}
	releaseRows(st.rows)

	switch st.stop {
	case "nodes":
		snap.Truncated = "nodes"
		snap.Note = "节点数先到上限，树没走完：换 interactive_only=true 或 role/name_contains 缩小范围，或让操作员调大 --uia-max-nodes"
	case "depth":
		snap.Truncated = "depth"
		snap.Note = "到达 max_depth，下面还有更深的子树没读"
	case "budget":
		snap.Truncated = "budget"
		snap.Note = "遍历超时预算用完（--uia-walk-budget-ms），返回的是已读到的部分"
	}
	return snap, nil
}

func pick(given, ceiling int) int {
	if given <= 0 {
		return ceiling
	}
	if ceiling > 0 && given > ceiling {
		return ceiling
	}
	return given
}

func releaseRows(rows []rawRow) {
	for i := range rows {
		rows[i].handle.release() // zeroes in place, so a second pass is a no-op
	}
}

func (w *worker) rootInfo(e obj, n Node, hwnd uintptr) Root {
	kind := "window"
	if hwnd == 0 {
		kind = "desktop"
	}
	return Root{
		Kind:      kind,
		HWND:      hwnd,
		Title:     n.Name,
		Role:      n.Role,
		Framework: n.Framework,
		ProcessID: w.processID(e),
	}
}

func (w *worker) processID(e obj) int32 {
	if v, err := e.intProp(sElemCachedProcessId); err == nil && v != 0 {
		return v
	}
	v, _ := e.intProp(sElemCurrentProcessId)
	return v
}

// nodeOf re-reads one element into a fresh cache and renders it, so a caller
// asking about a single id gets values from now instead of the values the
// snapshot that minted the id happened to see.
func (w *worker) nodeOf(e obj) (Node, error) {
	fresh, err := e.updatedCache(w.cache)
	if err == nil {
		defer fresh.release()
	} else {
		fresh = e
	}
	st := &walkState{w: w, filter: w.filterNone()}
	row, err := st.rowOf(fresh, 0)
	if err != nil {
		return Node{}, err
	}
	return row.node, nil
}

func (w *worker) filterNone() Filter { return Filter{IncludeOffscreen: true} }
