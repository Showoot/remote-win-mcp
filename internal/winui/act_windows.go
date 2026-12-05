//go:build windows

package winui

import (
	"fmt"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// Action names accepted by Act. They are the vocabulary the agent sends, so
// renaming one means editing the tool description and the smoke test as well.
const (
	ActionInvoke   = "invoke"
	ActionToggle   = "toggle"
	ActionExpand   = "expand"
	ActionCollapse = "collapse"
	ActionSelect   = "select"
	ActionFocus    = "focus"
	ActionScroll   = "scroll_into_view"
	ActionSetValue = "set_value"
	ViaClickable   = "clickable_point"
	ViaCenter      = "rect_center"
)

// ActionNames lists what element_action accepts, for the tool description and for
// the "unsupported" reply.
var ActionNames = []string{
	ActionInvoke, ActionToggle, ActionExpand, ActionCollapse,
	ActionSelect, ActionFocus, ActionScroll, ActionSetValue,
}

// State is the projection used to show what an action changed. Returning two
// whole nodes would double the payload for a handful of fields.
type State struct {
	Name      string `json:"name,omitempty"`
	Value     string `json:"value,omitempty"`
	Toggle    string `json:"toggle,omitempty"`
	Expand    string `json:"expand,omitempty"`
	Selected  bool   `json:"selected,omitempty"`
	Enabled   bool   `json:"enabled"`
	Focused   bool   `json:"focused,omitempty"`
	Offscreen bool   `json:"offscreen,omitempty"`
}

func (n Node) state() State {
	return State{
		Name: n.Name, Value: n.Value, Toggle: n.Toggle, Expand: n.Expand,
		Selected: n.Selected, Enabled: n.Enabled, Focused: n.Focused,
		Offscreen: n.Offscreen,
	}
}

// Outcome is one action's evidence: the element before, the element now, and
// whether UI Automation carried the action out or only produced a coordinate for
// the caller to click.
type Outcome struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	Via     string `json:"via"`
	Before  State  `json:"before"`
	After   Node   `json:"after"`
	Changed bool   `json:"changed"`
	X       int    `json:"point_x,omitempty"`
	Y       int    `json:"point_y,omitempty"`
	Note    string `json:"note,omitempty"`
	TookMS  int64  `json:"took_ms"`
}

func (w *worker) entry(id string) (*entry, error) {
	e, err := w.lookup(id, time.Now())
	if err != nil {
		return nil, err
	}
	// A snapshot taken from a window that has since closed cannot point at a live
	// control. Desktop-rooted entries have no window to check, so they rely on the
	// provider erroring instead.
	if e.window != 0 && !windowAlive(e.window) {
		return nil, &StaleError{ID: id, Reason: "来源窗口已关闭"}
	}
	return e, nil
}

// info re-reads one cached element on demand.
func (w *worker) info(id string) (Node, error) {
	e, err := w.entry(id)
	if err != nil {
		return Node{}, err
	}
	node, err := w.nodeOf(e.element)
	if err != nil {
		return Node{}, w.translate(id, err)
	}
	node.ID = id
	return node, nil
}

// translate separates "the provider went away" from "you asked for something
// impossible", because an agent has to reply to those differently.
func (w *worker) translate(id string, err error) error {
	if stale(err) {
		return &StaleError{ID: id, Reason: "控件已失效（界面重绘或窗口已关闭）"}
	}
	return err
}

func patternFor(action string) (int32, *windows.GUID, bool) {
	switch action {
	case ActionInvoke:
		return patInvoke, &iidInvokePattern, true
	case ActionToggle:
		return patToggle, &iidTogglePattern, true
	case ActionExpand, ActionCollapse:
		return patExpandCollapse, &iidExpandPattern, true
	case ActionSelect:
		return patSelectionItem, &iidSelItemPattern, true
	case ActionScroll:
		return patScrollItem, &iidScrollItemPatt, true
	case ActionSetValue:
		return patValue, &iidValuePattern, true
	}
	return 0, nil, false
}

// live resolves a control pattern through GetCurrentPattern rather than the
// cached copy: the caller is about to act through it, so a pattern the provider
// only started supporting after the snapshot still has to be found.
func (w *worker) live(e obj, action string) (obj, error) {
	pat, iid, ok := patternFor(action)
	if !ok {
		return 0, nil
	}
	return e.pattern(pat, iid, action)
}

// act runs one control-pattern action and re-reads the element, so the reply
// shows the state the action produced instead of the state that was requested.
func (w *worker) act(id, action, arg string) (*Outcome, error) {
	started := time.Now()
	e, err := w.entry(id)
	if err != nil {
		return nil, err
	}
	before, err := w.nodeOf(e.element)
	if err != nil {
		return nil, w.translate(id, err)
	}

	if action == ActionFocus {
		if err := e.element.setFocus(); err != nil {
			return nil, w.translate(id, err)
		}
		return w.finish(e.element, id, action, "uia_set_focus", before, "", started)
	}

	p, err := w.live(e.element, action)
	if err != nil {
		return nil, w.translate(id, err)
	}
	if p == 0 {
		return nil, &UnsupportedError{ID: id, Action: action, Supported: before.Actions, Role: before.Role}
	}
	defer p.release()

	var note string
	switch action {
	case ActionInvoke:
		err = invoke(p)
	case ActionToggle:
		err = toggle(p)
	case ActionExpand:
		err = expand(p, true)
	case ActionCollapse:
		err = expand(p, false)
	case ActionSelect:
		err = selectItem(p)
	case ActionScroll:
		err = scrollIntoView(p)
	case ActionSetValue:
		if strings.ContainsRune(arg, 0) {
			return nil, fmt.Errorf("set_value 的文本里有 NUL 字符，无法写入")
		}
		if ro, rerr := valueIsReadonly(p); rerr == nil && ro {
			return nil, fmt.Errorf("%s 是只读控件，SetValue 会被拒绝；改用 click_element 聚焦后再输入", id)
		}
		if before.Password {
			note = "该控件标记为密码框，写入的内容会留在服务端审计日志的参数里"
		}
		err = setValueText(p, arg)
	}
	if err != nil {
		if stale(err) {
			return nil, &StaleError{ID: id, Reason: "执行期间控件被销毁"}
		}
		return nil, err
	}
	return w.finish(e.element, id, action, "uia_"+action, before, note, started)
}

// click is what click_element asks for: use the element's own control pattern if
// it has one, otherwise hand back a coordinate for the caller to SendInput.
func (w *worker) click(id string) (*Outcome, error) {
	started := time.Now()
	e, err := w.entry(id)
	if err != nil {
		return nil, err
	}
	before, err := w.nodeOf(e.element)
	if err != nil {
		return nil, w.translate(id, err)
	}

	for _, action := range []string{ActionInvoke, ActionToggle, ActionExpand, ActionSelect} {
		if action == ActionExpand && before.Expand == "expanded" {
			continue // an already-open combo should not be re-opened by a click
		}
		p, perr := w.live(e.element, action)
		if perr != nil {
			return nil, w.translate(id, perr)
		}
		if p == 0 {
			continue
		}
		var aerr error
		switch action {
		case ActionInvoke:
			aerr = invoke(p)
		case ActionToggle:
			aerr = toggle(p)
		case ActionExpand:
			aerr = expand(p, true)
		case ActionSelect:
			aerr = selectItem(p)
		}
		p.release()
		if aerr == nil {
			return w.finish(e.element, id, "click", "uia_"+action, before, "", started)
		}
		if stale(aerr) {
			return nil, &StaleError{ID: id, Reason: "点击瞬间控件被销毁"}
		}
		// A provider that advertises the pattern and then refuses it falls through
		// to the coordinate path, which is what a user's click would have done.
	}
	return w.pointFor(e.element, id, before, started)
}

// pointFor resolves where a physical click has to land. GetClickablePoint is the
// honest answer when the provider has one; otherwise the rectangle centre, with a
// note that occlusion is possible.
func (w *worker) pointFor(e obj, id string, before Node, started time.Time) (*Outcome, error) {
	out := &Outcome{ID: id, Action: "click", Before: before.state(), After: before}
	pt, ok, err := e.clickablePoint()
	if err != nil {
		ok = false
	}
	switch {
	case ok:
		out.Via = ViaClickable
		out.X, out.Y = int(pt.X), int(pt.Y)
		out.Note = "该控件没有可用的控制模式，只给坐标：要用 click 工具注入，而键鼠永远打进当前前台窗口，先 activate_window"
	case !before.Rect.Empty():
		out.Via = ViaCenter
		out.X, out.Y = before.Rect.Center()
		out.Note = "GetClickablePoint 无结果，用矩形中心兜底：若被别的窗口挡住，先 activate_window 或关掉遮挡"
	default:
		return nil, fmt.Errorf("%s 既不支持控制模式也没有可用矩形，无法定位点击点", id)
	}
	out.TookMS = time.Since(started).Milliseconds()
	return out, nil
}

// finish re-reads the element after a successful action. changed=false on an
// invoke is normal — a button that opens a dialog does not change its own state —
// so the caller still has to look at the desktop.
func (w *worker) finish(e obj, id, action, via string, before Node, note string, started time.Time) (*Outcome, error) {
	out := &Outcome{
		ID: id, Action: action, Via: via, Before: before.state(),
		After: before, Note: note, TookMS: time.Since(started).Milliseconds(),
	}
	after, err := w.nodeOf(e)
	if err != nil {
		// The action itself worked; only the confirmation read failed. Saying so
		// beats reporting a failure the agent will try to undo.
		out.Note = strings.TrimSpace(out.Note + " 执行后重新读取失败: " + err.Error())
		return out, nil
	}
	after.ID = id
	out.After = after
	out.Changed = after.state() != before.state()
	out.TookMS = time.Since(started).Milliseconds()
	return out, nil
}

// NormalizeAction accepts the spellings an agent reaches for. An unrecognised
// name returns "" so the caller can list what is available.
func NormalizeAction(name string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	key = strings.ReplaceAll(key, "-", "_")
	key = strings.ReplaceAll(key, " ", "_")
	for strings.Contains(key, "__") {
		key = strings.ReplaceAll(key, "__", "_")
	}
	switch key {
	case "click", "press", "invoke", "do_default", "default":
		return ActionInvoke
	case "toggle", "check", "uncheck":
		return ActionToggle
	case "expand", "open":
		return ActionExpand
	case "collapse", "close":
		return ActionCollapse
	case "select", "pick", "choose":
		return ActionSelect
	case "focus", "set_focus":
		return ActionFocus
	case "scroll_into_view", "scroll", "scrollintoview":
		return ActionScroll
	case "value", "set_value", "setvalue", "write_value":
		return ActionSetValue
	}
	return ""
}
