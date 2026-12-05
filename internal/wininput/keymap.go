//go:build windows

package wininput

import (
	"fmt"
	"sort"
	"strings"
)

// Key is one virtual key plus the extended-key flag that arrows, navigation
// keys and the right-hand modifiers need. Omitting the flag makes those keys
// silently do nothing in many applications.
type Key struct {
	Name string
	Vk   uint16
	Ext  bool
}

func (k Key) downFlags() uint32 {
	if k.Ext {
		return keyExtended
	}
	return 0
}

func (k Key) upFlags() uint32 {
	if k.Ext {
		return keyUp | keyExtended
	}
	return keyUp
}

// Virtual key codes referenced by the table below.
const (
	vkBack      = 0x08
	vkTab       = 0x09
	vkClear     = 0x0C
	vkEnter     = 0x0D
	vkShift     = 0x10
	vkControl   = 0x11
	vkMenu      = 0x12
	vkPause     = 0x13
	vkCapital   = 0x14
	vkEscape    = 0x1B
	vkSpace     = 0x20
	vkPrior     = 0x21
	vkNext      = 0x22
	vkEnd       = 0x23
	vkHome      = 0x24
	vkLeft      = 0x25
	vkUp        = 0x26
	vkRight     = 0x27
	vkDown      = 0x28
	vkSelect    = 0x29
	vkPrint     = 0x2A
	vkExecute   = 0x2B
	vkSnapshot  = 0x2C
	vkInsert    = 0x2D
	vkDelete    = 0x2E
	vkHelp      = 0x2F
	vkNum0      = 0x30
	vkScroll    = 0x46
	vkNumLock   = 0x90
	vkOem1      = 0xBA
	vkOemPlus   = 0xBB
	vkOemComma  = 0xBC
	vkOemMinus  = 0xBD
	vkOemPeriod = 0xBE
	vkOem2      = 0xBF
	vkOem3      = 0xC0
	vkOem4      = 0xDB
	vkOem5      = 0xDC
	vkOem6      = 0xDD
	vkOem7      = 0xDE
	vkLWin      = 0x5B
	vkRWin      = 0x5C
	vkApps      = 0x5D
	vkMultiply  = 0x6A
	vkAdd       = 0x6B
	vkSeparator = 0x6C
	vkSubtract  = 0x6D
	vkDecimal   = 0x6E
	vkDivide    = 0x6F
	vkF1        = 0x70
)

var keyTable = buildKeyTable()

func buildKeyTable() map[string]Key {
	t := map[string]Key{}
	add := func(ext bool, vk uint16, names ...string) {
		for _, n := range names {
			t[n] = Key{Name: n, Vk: vk, Ext: ext}
		}
	}

	add(false, vkShift, "shift")
	add(false, vkControl, "ctrl", "control")
	add(false, vkMenu, "alt", "menu")
	add(true, vkMenu, "altgr", "ralt")
	add(false, vkLWin, "win", "cmd", "super")
	add(true, vkRWin, "rwin")
	add(true, vkApps, "menu_key", "appsmenu")

	add(false, vkBack, "backspace", "back")
	add(false, vkTab, "tab")
	add(false, vkEnter, "enter", "return")
	add(false, vkEscape, "esc", "escape")
	add(false, vkSpace, "space")
	add(false, vkCapital, "capslock")
	add(true, vkNumLock, "numlock")
	add(false, vkScroll, "scrolllock")

	add(true, vkPrior, "pageup", "pgup")
	add(true, vkNext, "pagedown", "pgdn")
	add(true, vkEnd, "end")
	add(true, vkHome, "home")
	add(true, vkLeft, "left", "arrowleft")
	add(true, vkUp, "up", "arrowup")
	add(true, vkRight, "right", "arrowright")
	add(true, vkDown, "down", "arrowdown")
	add(true, vkInsert, "insert", "ins")
	add(true, vkDelete, "delete", "del")
	add(true, vkSnapshot, "printscreen", "prtsc")
	add(false, vkPause, "pause")

	add(false, vkOemMinus, "minus", "-")
	add(false, vkOemPlus, "equals", "=")
	add(false, vkOemComma, "comma", ",")
	add(false, vkOemPeriod, "period", ".")
	add(false, vkOem2, "slash", "/")
	add(false, vkOem1, "semicolon", ";")
	add(false, vkOem7, "quote", "apostrophe", "'")
	add(false, vkOem3, "backtick", "`")
	add(false, vkOem4, "bracketleft", "[")
	add(false, vkOem5, "backslash", "\\")
	add(false, vkOem6, "bracketright", "]")

	add(false, vkMultiply, "multiply", "*")
	add(false, vkAdd, "add", "plus")
	add(false, vkSeparator, "separator")
	add(false, vkSubtract, "subtract")
	add(false, vkDecimal, "decimal")
	add(true, vkDivide, "divide")

	for i := 0; i < 26; i++ {
		c := string(rune('a' + i))
		add(false, uint16(vkA+i), c)
	}
	for i := 0; i < 10; i++ {
		add(false, uint16(vkNum0+i), fmt.Sprintf("%d", i))
	}
	for i := 0; i < 24; i++ {
		add(false, uint16(vkF1+i), fmt.Sprintf("f%d", i+1))
	}
	for i := 0; i < 10; i++ {
		add(false, uint16(0x60+i), fmt.Sprintf("num%d", i))
	}
	return t
}

// vkA is the base for the letter block (0x41).
const vkA = 0x41

// Lookup resolves one key name.
func Lookup(name string) (Key, error) {
	key, ok := keyTable[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return Key{}, fmt.Errorf("未知按键 %q", name)
	}
	return key, nil
}

// ParseCombo turns "ctrl+shift+esc" into an ordered key list. The first
// entries are held down and released in reverse, so order matters only for
// the trigger key, which conventionally comes last.
func ParseCombo(spec string) ([]Key, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("组合键为空")
	}
	// A bare "+" is a key, not a separator.
	parts := splitCombo(spec)
	keys := make([]Key, 0, len(parts))
	for _, p := range parts {
		k, err := Lookup(p)
		if err != nil {
			return nil, fmt.Errorf("%w（可用按键示例: %s）", err, strings.Join(SampleKeys(), ", "))
		}
		keys = append(keys, k)
	}
	return keys, nil
}

func splitCombo(spec string) []string {
	if spec == "+" {
		return []string{"plus"}
	}
	parts := strings.Split(spec, "+")
	out := make([]string, 0, len(parts))
	for i, p := range parts {
		if p == "" && i > 0 && i < len(parts)-1 {
			out = append(out, "plus") // "ctrl++"
			continue
		}
		out = append(out, p)
	}
	return out
}

// SampleKeys lists names for error messages; the full table is too long to
// dump into an agent's context.
func SampleKeys() []string {
	names := []string{"ctrl", "alt", "shift", "win", "enter", "esc", "tab", "space",
		"backspace", "delete", "up", "down", "left", "right", "pageup", "f1..f24", "a-z", "0-9"}
	return names
}

// KeyNames returns every accepted name, sorted, for documentation.
func KeyNames() []string {
	out := make([]string, 0, len(keyTable))
	for k := range keyTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
