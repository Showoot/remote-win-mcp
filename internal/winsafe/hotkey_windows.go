//go:build windows

package winsafe

import (
	"fmt"
	"strings"
	"sync"

	"remote-win-mcp/internal/wininput"
)

// Hotkey specs reuse the very same vocabulary press_keys accepts, so nobody has
// to learn a second key language: "ctrl+alt+f9".
const (
	modAlt     = 0x0001
	modControl = 0x0002
	modShift   = 0x0004
	modWin     = 0x0008
	// modNoRepeat stops the hotkey re-firing while the key is held down; without
	// it a stuck key toggles the pause state dozens of times a second.
	modNoRepeat = 0x4000
)

var modifierVK = map[uint16]uint32{
	0x10: modShift,   // VK_SHIFT
	0x11: modControl, // VK_CONTROL
	0x12: modAlt,     // VK_MENU
	0x5B: modWin,     // VK_LWIN
	0x5C: modWin,     // VK_RWIN
}

// hotkey is one parsed RegisterHotKey binding.
type hotkey struct {
	Mods uint32
	VK   uint16
	Spec string
}

// parseHotkey turns "ctrl+alt+f9" into a modifier mask plus exactly one trigger.
func parseHotkey(spec string) (hotkey, error) {
	raw := strings.TrimSpace(spec)
	if raw == "" {
		return hotkey{}, fmt.Errorf("热键为空")
	}
	keys, err := wininput.ParseCombo(raw)
	if err != nil {
		return hotkey{}, err
	}
	out := hotkey{Spec: strings.ToLower(raw), Mods: modNoRepeat}
	var trigger wininput.Key
	have := false
	for _, k := range keys {
		if m, isMod := modifierVK[k.Vk]; isMod {
			out.Mods |= m
			continue
		}
		if have {
			return hotkey{}, fmt.Errorf("热键 %q 里有多个非修饰键（%s 和 %s）", raw, trigger.Name, k.Name)
		}
		trigger, have = k, true
	}
	if !have {
		return hotkey{}, fmt.Errorf("热键 %q 只有修饰键，RegisterHotKey 需要一个触发键", raw)
	}
	// A modifier-free hotkey grabs a plain key for the whole desktop: bare F9
	// would break every application that uses it. The operator asked for a kill
	// switch, so refuse rather than quietly accept something that disruptive.
	if out.Mods == modNoRepeat {
		return hotkey{}, fmt.Errorf("热键 %q 不带修饰键，会全局抢下 %s；请写成 ctrl+alt+%s 这类组合",
			raw, trigger.Name, strings.ToLower(trigger.Name))
	}
	out.VK = trigger.Vk
	return out, nil
}

// ValidateHotkey is the node's startup check: it accepts a spec only if it would
// really bind, and returns the display form for logs and health output.
func ValidateHotkey(spec string) (string, error) {
	hk, err := parseHotkey(spec)
	if err != nil {
		return "", err
	}
	return hk.canonical(), nil
}

// KnownCorners lists --indicator-corner values. place() reads a prefix and a
// suffix, so anything outside this set silently means "bottom left" — the node
// refuses those instead of accepting a typo the operator believes took effect.
func KnownCorners() []string { return []string{"tl", "tr", "bl", "br"} }

// CornerKnown reports whether a corner string is one of the four anchors.
func CornerKnown(corner string) bool {
	for _, c := range KnownCorners() {
		if c == strings.ToLower(strings.TrimSpace(corner)) {
			return true
		}
	}
	return false
}

// canonical renders the parsed binding for the overlay, e.g. "Ctrl+Alt+F9".
// An unparsed (zero) binding renders as "" so callers can fall back to the raw
// flag value instead of printing "0x00".
func (h hotkey) canonical() string {
	if h.VK == 0 {
		return ""
	}
	var parts []string
	if h.Mods&modControl != 0 {
		parts = append(parts, "Ctrl")
	}
	if h.Mods&modAlt != 0 {
		parts = append(parts, "Alt")
	}
	if h.Mods&modShift != 0 {
		parts = append(parts, "Shift")
	}
	if h.Mods&modWin != 0 {
		parts = append(parts, "Win")
	}
	parts = append(parts, vkName(h.VK))
	return strings.Join(parts, "+")
}

var (
	vkOnce  sync.Once
	vkTable map[uint16]string
)

// vkName labels the trigger key using wininput's own table, the single place
// these names exist. Unknown codes fall back to hex instead of guessing.
func vkName(vk uint16) string {
	vkOnce.Do(func() {
		vkTable = map[uint16]string{}
		for _, name := range wininput.KeyNames() {
			k, err := wininput.Lookup(name)
			if err != nil {
				continue
			}
			if _, seen := vkTable[k.Vk]; !seen {
				vkTable[k.Vk] = strings.ToUpper(name)
			}
		}
	})
	if n, ok := vkTable[vk]; ok {
		return n
	}
	return fmt.Sprintf("0x%02X", vk)
}
