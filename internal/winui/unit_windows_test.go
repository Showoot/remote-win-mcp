//go:build windows

package winui

import (
	"errors"
	"testing"
	"time"
)

func TestFilterMatches(t *testing.T) {
	row := func(n Node) rawRow { return rawRow{node: n} }
	offscreen := Node{Role: "button", Name: "关闭", Offscreen: true}
	button := Node{Role: "button", Name: "确定", AutomationID: "ok", Class: "Button", Actions: []string{"invoke"}}
	edit := Node{Role: "edit", Name: "", Class: "Edit"}
	plain := Node{Role: "text", Name: "说明", Class: "Static"}

	cases := []struct {
		name   string
		filter Filter
		row    Node
		want   bool
	}{
		{"empty keeps visible", Filter{}, button, true},
		{"offscreen dropped by default", Filter{}, offscreen, false},
		{"offscreen kept on request", Filter{IncludeOffscreen: true}, offscreen, true},
		{"role exact", Filter{Role: "button"}, button, true},
		{"role rejects other", Filter{Role: "edit"}, button, false},
		{"name substring", Filter{NameContains: "确"}, button, true},
		{"name case folded", Filter{NameContains: "button"}, Node{Role: "text", Name: "BUTTON hit"}, true},
		{"automation id folded", Filter{AutomationID: "OK"}, button, true},
		{"class substring", Filter{ClassContains: "sta"}, plain, true},
		{"interactive wants a handle on it", Filter{InteractiveOnly: true}, edit, true},
		{"interactive rejects a label", Filter{InteractiveOnly: true}, plain, false},
		{"interactive accepts focusable text", Filter{InteractiveOnly: true}, Node{Role: "text", Focusable: true}, true},
		{"filters combine", Filter{Role: "button", NameContains: "取消"}, button, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.filter.matches(row(c.row)); got != c.want {
				t.Errorf("matches(%+v) = %v, want %v", c.row, got, c.want)
			}
		})
	}
}

func TestNormalizeRole(t *testing.T) {
	cases := map[string]string{
		"Button":         "button",
		"BUTTON":         "button",
		"text box":       "edit",
		"edit":           "edit",
		"combo":          "combobox",
		"check-box":      "checkbox",
		"radiobutton":    "radiobutton",
		"50000":          "button",
		"999999":         "",
		"":               "",
		"definitely-not": "",
	}
	for in, want := range cases {
		if got := NormalizeRole(in); got != want {
			t.Errorf("NormalizeRole(%q) = %q, want %q", in, got, want)
		}
	}
	// Every canonical control name has to survive a round trip, or the role list in
	// the tool description lies.
	for id, name := range controlTypeNames {
		if got := NormalizeRole(name); got != name {
			t.Errorf("role %q (id %d) 不能被认回来: %q", name, id, got)
		}
	}
}

func TestNormalizeAction(t *testing.T) {
	cases := map[string]string{
		"click":          ActionInvoke,
		"Do_Default":     ActionInvoke,
		"toggle":         ActionToggle,
		"uncheck":        ActionToggle,
		"expand":         ActionExpand,
		"collapse":       ActionCollapse,
		"select":         ActionSelect,
		"set focus":      ActionFocus,
		"scrollIntoView": ActionScroll,
		"set-value":      ActionSetValue,
		"whichever":      "",
		"":               "",
	}
	for in, want := range cases {
		if got := NormalizeAction(in); got != want {
			t.Errorf("NormalizeAction(%q) = %q, want %q", in, got, want)
		}
	}
	for _, name := range ActionNames {
		if NormalizeAction(name) == "" {
			t.Errorf("列出的动作 %q 自己都不认得", name)
		}
	}
}

// The element cache is what makes "snapshot once, then act by id" cheap, and every
// entry it drops is a COM Release. A wrong bookkeeping here is a crash in the node,
// so the eviction rules get tested on their own, with obj(0) handles.
func TestElementCacheEvictsOldest(t *testing.T) {
	w := &worker{
		elements: map[string]*entry{},
		opts:     Options{MaxCached: 3, CacheTTL: time.Hour},
	}
	now := time.Now()
	ids := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		ids = append(ids, w.remember(0, 0, "button", "x"))
	}
	if w.cachedCount() != 3 {
		t.Fatalf("MaxCached=3 却缓存了 %d 个", w.cachedCount())
	}
	for _, id := range ids[:2] {
		if _, err := w.lookup(id, now); err == nil {
			t.Errorf("最旧的 %s 该被挤掉", id)
		} else {
			var nf *NotFoundError
			if !errors.As(err, &nf) {
				t.Errorf("要的是 NotFoundError，得到 %T", err)
			}
		}
	}
	if _, err := w.lookup(ids[4], now); err != nil {
		t.Errorf("最新的必须还在: %v", err)
	}
}

func TestElementCacheHonoursTTL(t *testing.T) {
	w := &worker{
		elements: map[string]*entry{},
		opts:     Options{MaxCached: 100, CacheTTL: 10 * time.Minute},
	}
	id := w.remember(0, 0, "button", "x")
	if _, err := w.lookup(id, time.Now()); err != nil {
		t.Fatalf("刚记下的不该过期: %v", err)
	}
	if _, err := w.lookup(id, time.Now().Add(time.Hour)); err == nil {
		t.Fatal("过了一小时必须按过期处理，否则缓存会一直攥着已销毁的控件")
	}
}

func TestElementCacheKeepsHotEntry(t *testing.T) {
	w := &worker{
		elements: map[string]*entry{},
		opts:     Options{MaxCached: 2, CacheTTL: time.Hour},
	}
	first := w.remember(0, 0, "button", "a")
	second := w.remember(0, 0, "button", "b")
	if _, err := w.lookup(first, time.Now()); err != nil {
		t.Fatalf("两个都该在: %v", err)
	}
	// Touching first makes it the hot one, so adding a third should drop second.
	third := w.remember(0, 0, "button", "c")
	if _, err := w.lookup(first, time.Now()); err != nil {
		t.Errorf("刚用过的不该被挤掉: %v", err)
	}
	if _, err := w.lookup(third, time.Now()); err != nil {
		t.Errorf("新加的该在: %v", err)
	}
	if _, err := w.lookup(second, time.Now()); err == nil {
		t.Error("最久没碰的该被挤掉")
	}
}
