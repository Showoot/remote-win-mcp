package node

import (
	"errors"
	"fmt"
	"github.com/mark3labs/mcp-go/mcp"
	"sort"
	"strconv"
	"strings"
)

// Capability groups gate the destructive-ish surface behind an operator choice.
// A tool that is not listed here is read-only and always available.
var toolGroups = map[string]string{
	"move_mouse":        "input",
	"click":             "input",
	"drag":              "input",
	"scroll":            "input",
	"press_keys":        "input",
	"type_text":         "input",
	"activate_window":   "window",
	"close_window":      "window",
	"move_window":       "window",
	"show_window":       "window",
	"keep_awake":        "power",
	"get_screen_info":   "screen",
	"screenshot":        "screen",
	"list_windows":      "window",
	"wait_for_window":   "window",
	"get_cursor_pos":    "input",
	"run_command":       "exec",
	"job_status":        "exec",
	"job_logs":          "exec",
	"kill_job":          "exec",
	"list_dir":          "fs",
	"stat_path":         "fs",
	"read_file":         "fs",
	"write_file":        "fs",
	"delete_file":       "fs",
	"file_url":          "fs",
	"get_ui_tree":       "uia",
	"find_elements":     "uia",
	"element_info":      "uia",
	"click_element":     "uia",
	"set_element_value": "uia",
	"element_action":    "uia",
	"wait_for_element":  "uia",
	"health":            "",
}

// KnownGroups lists the --enable values an operator may pass.
func KnownGroups() []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range toolGroups {
		if g == "" || seen[g] {
			continue
		}
		seen[g] = true
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}

// writeTools are the calls that change something on the controlled machine:
// input, windows, power state, processes, files and UI controls. The indicator
// bar labels them 写入, and the hotkey pause turns them away. Everything else
// only reads, which is why screenshot and get_ui_tree are deliberately absent.
var writeTools = map[string]bool{
	"move_mouse":        true,
	"click":             true,
	"drag":              true,
	"scroll":            true,
	"press_keys":        true,
	"type_text":         true,
	"activate_window":   true,
	"close_window":      true,
	"move_window":       true,
	"show_window":       true,
	"keep_awake":        true,
	"run_command":       true,
	"kill_job":          true,
	"write_file":        true,
	"delete_file":       true,
	"click_element":     true,
	"set_element_value": true,
	"element_action":    true,
}

// IsWrite reports whether a tool changes machine state.
func IsWrite(tool string) bool { return writeTools[tool] }

// KnownTools lists every tool name, for --deny-tools validation and logs.
func KnownTools() []string {
	out := make([]string, 0, len(toolGroups))
	for name := range toolGroups {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Gate answers what this node will do and what needs a human's sign-off.
type Gate struct {
	enabled      map[string]bool
	confirm      map[string]bool
	confirmTools []string
	deny         map[string]bool
	denied       []string
}

// NewGate resolves the --enable, --confirm-tools and --deny-tools lists.
func NewGate(enable, confirm, deny []string) (*Gate, error) {
	g := &Gate{
		enabled:      map[string]bool{},
		confirm:      map[string]bool{},
		confirmTools: confirm,
		deny:         map[string]bool{},
	}
	for _, name := range enable {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		if !isKnownGroup(name) {
			return nil, fmt.Errorf("--enable 含未知能力组 %q，可用: %s", name, strings.Join(KnownGroups(), ", "))
		}
		g.enabled[name] = true
	}
	for _, tool := range confirm {
		g.confirm[strings.ToLower(strings.TrimSpace(tool))] = true
	}
	for _, tool := range deny {
		name := strings.ToLower(strings.TrimSpace(tool))
		if name == "" {
			continue
		}
		// A typo in --deny-tools would silently leave the tool the operator
		// meant to block available, so refuse to start on an unknown name.
		if _, known := toolGroups[name]; !known {
			return nil, fmt.Errorf("--deny-tools 含未知工具 %q（名字要写全，如 delete_file）", tool)
		}
		g.deny[name] = true
		g.denied = append(g.denied, name)
	}
	sort.Strings(g.denied)
	return g, nil
}

func isKnownGroup(name string) bool {
	for _, g := range KnownGroups() {
		if g == name {
			return true
		}
	}
	return false
}

// Group returns the capability a tool belongs to ("" means always on).
func GroupOf(tool string) string { return toolGroups[tool] }

// Allowed reports whether the tool may run with the current --enable set.
func (g *Gate) Allowed(tool string) bool {
	if g == nil {
		return true
	}
	group := toolGroups[tool]
	if group == "" {
		return true
	}
	return g.enabled[group]
}

// NeedsConfirm reports whether the tool demands confirm=true.
func (g *Gate) NeedsConfirm(tool string) bool {
	if g == nil {
		return false
	}
	return g.confirm[tool]
}

// EnabledGroups renders the effective set for health and logs.
func (g *Gate) EnabledGroups() []string {
	if g == nil {
		return nil
	}
	var out []string
	for name, on := range g.enabled {
		if on {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// ConfirmTools lists the tools that require confirm=true.
func (g *Gate) ConfirmTools() []string {
	if g == nil {
		return nil
	}
	out := make([]string, 0, len(g.confirm))
	for name := range g.confirm {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Denied reports whether the operator switched this tool off entirely. Unlike a
// disabled capability group there is no flag an agent can ask for: the tool is
// simply not offered by this node, whatever tools/list says.
func (g *Gate) Denied(tool string) bool {
	if g == nil {
		return false
	}
	return g.deny[tool]
}

// DeniedTools lists the hard refusals for health and logs.
func (g *Gate) DeniedTools() []string {
	if g == nil {
		return nil
	}
	return g.denied
}

// AvailableTools lists the tools this node will actually run. Disabled ones are
// left out so health answers "what can I do here" in one read; they still show
// up in tools/list with a refusal that names the group to enable.
func (g *Gate) AvailableTools() []string {
	var out []string
	for name, group := range toolGroups {
		if g != nil && g.deny[name] {
			continue
		}
		if group == "" || g == nil || g.enabled[group] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// toolError carries a machine-readable reason alongside the human sentence, so
// an agent can branch on `reason` instead of parsing Chinese prose.
type toolError struct {
	Reason string `json:"reason"`
	Hint   string `json:"hint,omitempty"`
	msg    string
}

func (e *toolError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return e.Reason
}

// hwndArg reads a handle argument that may arrive as a JSON string or a JSON
// number. list_windows reports hwnd as a number, so an agent that pipes it
// straight into activate_window / get_ui_tree / expect_hwnd must not be told
// "hwnd 不能省略" — that read like a missing argument and hid which tool was
// actually at fault.
func hwndArg(req mcp.CallToolRequest, key string) string {
	var v any
	if args, ok := req.Params.Arguments.(map[string]any); ok {
		v = args[key]
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	}
	return ""
}

func newToolError(reason, msg, hint string) *toolError {
	return &toolError{Reason: reason, Hint: hint, msg: msg}
}

// errDisabled builds the refusal for a tool whose group is off. The tool stays
// visible in tools/list so the agent can tell the operator how to turn it on.
func errDisabled(tool string) *toolError {
	group := GroupOf(tool)
	return newToolError("capability_disabled",
		fmt.Sprintf("能力组 %q 未在本机启用，%s 不可用", group, tool),
		fmt.Sprintf("让被控机以 --enable %s 重启（其它需要的组要一起逗号列出，如 --enable screen,%s）", group, group))
}

func errNeedsConfirm(tool, why string) *toolError {
	return newToolError("confirmation_required",
		fmt.Sprintf("%s 需要人工确认后才能执行", tool),
		"向用户说明 "+why+"，得到同意后带 confirm=true 重发")
}

// errDenied is the refusal for a tool the operator put on --deny-tools. The hint
// points at the flag because no request-side argument can lift it.
func errDenied(tool string) *toolError {
	return newToolError("tool_denied",
		fmt.Sprintf("%s 已被本机 --deny-tools 硬关闭", tool),
		"这不是能力组的问题：要让该工具可用，请在被控机上去掉 --deny-tools 里的这一项并重启节点。换工具或改参数都不会绕过")
}

// errPaused is the refusal produced by the on-machine kill switch. The hint is
// built at the call site because how a human resumes depends on whether a hotkey
// is bound and on --pause-allows-reads.
func errPaused(tool, hint string) *toolError {
	return newToolError("paused_by_operator",
		fmt.Sprintf("被控机上的人已暂停 AI 操作，%s 不会执行", tool), hint)
}

func asToolError(err error) (*toolError, bool) {
	var te *toolError
	if errors.As(err, &te) {
		return te, true
	}
	return nil, false
}
