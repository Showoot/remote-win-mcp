package node

import (
	"context"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/server"
	"remote-win-mcp/internal/winsafe"
)

// winwin.Activate reports "not foreground" for a handle that is not a window at
// all, so without the guard an agent gets ok=true/activated=false and keeps
// retrying a window that closed two calls ago.
func TestActivateRefusesDeadHandle(t *testing.T) {
	n := p3Node(t, []string{"screen", "input", "window"}, nil, nil)
	call := n.wrap("activate_window", n.toolActivateWindow)
	// "1" and 999999999 are not windows; the numeric forms are what list_windows
	// hands back, so they must reach the same verdict as the strings.
	for _, raw := range []any{"1", "999999999", float64(1), 999999999, int64(1)} {
		res, _ := call(context.Background(), argReq(map[string]any{"hwnd": raw}))
		body := decodedError(t, res)
		if body["reason"] != "window_not_found" {
			t.Errorf("hwnd %v: 应报 window_not_found，得到 %v", raw, body)
			continue
		}
		if hint, _ := body["hint"].(string); !strings.Contains(hint, "list_windows") {
			t.Errorf("hwnd %v: 提示要指出重新取句柄的办法: %q", raw, hint)
		}
	}
}

// 同一个"句柄已经不是一个窗口"，窗口工具侧从 0.1.7 起叫 window_not_found，UIA 侧从
// P3 起叫 window_gone。Agent 照着 reason 分支就得两个词都认，而这两个词在字面上像两件
// 事（gone 像是"也许还会回来"）。0.1.8 按用户点头收成一句，这条用例是防它再长回来的锚。
func TestDeadHandleSaysTheSameThingOnBothSides(t *testing.T) {
	n := p3Node(t, []string{"screen", "input", "window", "uia"}, nil, nil)
	for _, tc := range []struct {
		name string
		call server.ToolHandlerFunc
	}{
		{"activate_window", n.wrap("activate_window", n.toolActivateWindow)},
		{"close_window", n.wrap("close_window", n.toolCloseWindow)},
		{"get_ui_tree", n.wrap("get_ui_tree", n.toolUITree)},
		{"find_elements", n.wrap("find_elements", n.toolFindElements)},
	} {
		res, _ := tc.call(context.Background(), argReq(map[string]any{
			"hwnd": "1", "name_contains": "不存在", "role": "button",
		}))
		body := decodedError(t, res)
		if body["reason"] == "window_gone" {
			t.Errorf("%s: window_gone 不能复活，同一个意思只有一个词", tc.name)
			continue
		}
		if body["reason"] != "window_not_found" {
			t.Errorf("%s: 死句柄要报 window_not_found，得到 %v", tc.name, body)
			continue
		}
		if hint, _ := body["hint"].(string); !strings.Contains(hint, "list_windows") {
			t.Errorf("%s: 提示要指路重新取句柄: %q", tc.name, hint)
		}
	}
}

// A denied tool stays in tools/list on purpose, but the listing has to say so:
// the alternative is an agent that cannot see the tool and reaches for
// run_command instead of asking the operator to lift the flag.
func TestDeniedToolSaysSoInToolsList(t *testing.T) {
	denied := p4Node(t, allGroupsForTest(), nil, []string{"delete_file", "run_command"}, winsafe.Options{})
	plain := p4Node(t, allGroupsForTest(), nil, nil, winsafe.Options{})

	for _, name := range []string{"delete_file", "run_command"} {
		tool, ok := denied.mcp.ListTools()[name]
		if !ok {
			t.Fatalf("tools/list 必须有 %s，被硬关也要看得见", name)
		}
		if !strings.Contains(tool.Tool.Description, "--deny-tools") {
			t.Errorf("%s 的描述要点名开关: %q", name, tool.Tool.Description)
		}
		if !strings.HasPrefix(tool.Tool.Description, "【") {
			t.Errorf("%s 的禁用说明要放在最前面，Agent 截断描述时也看得见: %q", name, tool.Tool.Description)
		}
		base, ok := plain.mcp.ListTools()[name]
		if !ok {
			t.Fatalf("对照组少了 %s", name)
		}
		if !strings.HasSuffix(tool.Tool.Description, base.Tool.Description) {
			t.Errorf("%s 的标注只能是前缀，原文一个字不能改", name)
		}
		// 调用面不变：还是 tool_denied，不是新增一种拒绝
		res, _ := denied.wrap(name, stubHandler(new(bool)))(context.Background(), argReq(nil))
		if body := decodedError(t, res); body["reason"] != "tool_denied" {
			t.Errorf("%s 调用侧应继续报 tool_denied，得到 %v", name, body)
		}
	}

	// 没被关的工具不能被顺带加上标注
	for name, st := range denied.mcp.ListTools() {
		if name == "delete_file" || name == "run_command" {
			continue
		}
		if strings.Contains(st.Tool.Description, "--deny-tools") {
			t.Errorf("%s 没在 --deny-tools 里，描述却被改了: %q", name, st.Tool.Description)
		}
	}
}

func allGroupsForTest() []string {
	return []string{"screen", "input", "window", "power", "exec", "fs", "uia"}
}
