package winui

import "strconv"

// Control type ids come from UIA_ControlTypeIds in the Windows SDK. The short
// lowercase names are the vocabulary the agent sees in snapshots, so keep them
// stable.

var controlTypeNames = map[int32]string{
	50000: "button",
	50001: "calendar",
	50002: "checkbox",
	50003: "combobox",
	50004: "edit",
	50005: "hyperlink",
	50006: "image",
	50007: "listitem",
	50008: "list",
	50009: "menu",
	50010: "menubar",
	50011: "menuitem",
	50012: "progressbar",
	50013: "radiobutton",
	50014: "scrollbar",
	50015: "slider",
	50016: "spinner",
	50017: "statusbar",
	50018: "tab",
	50019: "tabitem",
	50020: "text",
	50021: "toolbar",
	50022: "tooltip",
	50023: "tree",
	50024: "treeitem",
	50025: "custom",
	50026: "group",
	50027: "thumb",
	50028: "datagrid",
	50029: "dataitem",
	50030: "document",
	50031: "splitbutton",
	50032: "window",
	50033: "pane",
	50034: "header",
	50035: "headeritem",
	50036: "table",
	50037: "titlebar",
	50038: "separator",
	50039: "semanticzoom",
	50040: "appbar",
}

// roleAliases cover the names an agent reaches for that are not the UIA term.
var roleAliases = map[string]string{
	"btn":      "button",
	"textbox":  "edit",
	"editbox":  "edit",
	"entry":    "edit",
	"input":    "edit",
	"radio":    "radiobutton",
	"combo":    "combobox",
	"dropdown": "combobox",
	"grid":     "datagrid",
	"link":     "hyperlink",
	"label":    "text",
	"icon":     "image",
}

// ControlTypeName maps a UIA control type to its short name. An id this Windows
// version added after the table keeps a numeric label rather than vanishing.
func ControlTypeName(id int32) string {
	if name, ok := controlTypeNames[id]; ok {
		return name
	}
	if id == 0 {
		return "unknown"
	}
	return "type-" + strconv.Itoa(int(id))
}

// NormalizeRole accepts "Button", "btn", "text box" or "50000" and returns the
// canonical short name, or "" when nothing matches.
func NormalizeRole(role string) string {
	compact := make([]rune, 0, len(role))
	for _, r := range role {
		switch {
		case r == ' ' || r == '-' || r == '_':
			continue
		case r >= 'A' && r <= 'Z':
			r += 'a' - 'A'
		}
		compact = append(compact, r)
	}
	key := string(compact)
	if key == "" {
		return ""
	}
	if id, err := strconv.Atoi(key); err == nil {
		if name, ok := controlTypeNames[int32(id)]; ok {
			return name
		}
		return ""
	}
	for _, name := range controlTypeNames {
		if name == key {
			return name
		}
	}
	return roleAliases[key]
}

var toggleStateNames = map[int32]string{0: "off", 1: "on", 2: "indeterminate"}

// ToggleStateName renders ToggleState for the response body.
func ToggleStateName(v int32) string {
	if name, ok := toggleStateNames[v]; ok {
		return name
	}
	return "unknown"
}

var expandStateNames = map[int32]string{
	0: "collapsed", 1: "expanded", 2: "partial", 3: "leaf_node",
}

// ExpandStateName renders ExpandCollapseState for the response body.
func ExpandStateName(v int32) string {
	if name, ok := expandStateNames[v]; ok {
		return name
	}
	return "unknown"
}
