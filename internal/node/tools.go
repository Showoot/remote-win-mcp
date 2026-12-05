package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"remote-win-mcp/internal/imgout"
	"remote-win-mcp/internal/winshot"
)

// addTool registers one tool, naming the --deny-tools switch in its description
// when the operator has hard-switched it off. The tool stays in tools/list: an
// agent that finds it missing goes looking for a substitute (typically
// run_command), while one that reads "已关闭" stops at the boundary the
// operator drew. Call-side refusal is unchanged (reason=tool_denied).
func (n *Node) addTool(tool mcp.Tool, handler server.ToolHandlerFunc) {
	if n.gate.Denied(tool.Name) {
		tool.Description = "【本机已用 --deny-tools 关闭：调用只会返回 tool_denied，改参数或换工具都绕不过，需要时被控机上删掉这一项并重启节点】" + tool.Description
	}
	n.mcp.AddTool(tool, handler)
}

// registerTools exposes the P0 surface: is the machine reachable, what does its
// desktop look like, and a capture of it. Everything else in the roadmap builds
// on these three.
func (n *Node) registerTools() {
	n.addTool(
		mcp.NewTool("health",
			mcp.WithDescription("检查被控机是否在线、MCP 服务是否就绪、当前桌面会话能否被操作。第一次连接后先调这个。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithOpenWorldHintAnnotation(false),
		),
		n.wrap("health", n.toolHealth),
	)

	n.addTool(
		mcp.NewTool("get_screen_info",
			mcp.WithDescription("返回显示器列表（序号、名称、分辨率、DPI、是否主屏）、虚拟桌面边界，以及桌面会话状态。截图或点击之前先调用，用来确定坐标系和显示器序号。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithIdempotentHintAnnotation(true),
		),
		n.wrap("get_screen_info", n.toolScreenInfo),
	)

	n.addTool(
		mcp.NewTool("screenshot",
			mcp.WithDescription("截取被控机屏幕，返回图片内容。坐标一律是物理像素的虚拟桌面绝对坐标（副屏在左侧时 x 可为负）。默认截整块虚拟桌面；用 monitor 只截某个显示器，或用 region 截指定矩形区域。图太大时务必设 max_width，否则 base64 会占满上下文。"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithInteger("monitor", mcp.Description("显示器序号，取自 get_screen_info.monitors[].index。不传则截整个虚拟桌面。")),
			mcp.WithArray("region",
				mcp.Description("区域裁剪 [x, y, width, height]，物理像素绝对坐标，优先级高于 monitor。"),
				mcp.MinItems(4), mcp.MaxItems(4),
				mcp.WithIntegerItems(),
			),
			mcp.WithInteger("max_width", mcp.Description("输出图像宽度上限，等比缩放。0 表示不缩放按原始分辨率返回。默认取服务端配置。")),
			mcp.WithString("format", mcp.Enum("png", "jpeg"), mcp.Description("编码格式，默认 png。jpeg 体积更小适合看布局，png 适合读文字。")),
			mcp.WithInteger("quality", mcp.Description("jpeg 质量 1-100，默认 80。")),
			mcp.WithString("save_name", mcp.Description("把图片同时存到被控机磁盘，只写文件名（如 shot-01.png），落在服务端 --save-dir 目录下；返回被控机绝对路径。")),
		),
		n.wrap("screenshot", n.toolScreenshot),
	)
}

// toolHealth reports readiness in one round trip.
func (n *Node) toolHealth(ctx context.Context, args callArgs) (result, error) {
	info, infoErr := winshot.Collect(n.dpiAwareness)
	warnings := n.desktopWarnings(info, infoErr)
	injectable, blockReason := info.Desktop.Injectable()
	out := map[string]any{
		"ok":             infoErr == nil,
		"version":        Version,
		"build":          BuildStamp,
		"node_name":      n.cfg.NodeName,
		"hostname":       hostname(),
		"uptime_seconds": int(time.Since(n.cfg.StartedAt).Seconds()),
		"dpi_awareness":  n.dpiAwareness,
		"monitor_count":  len(info.Monitors),
		"desktop":        info.Desktop,
		"injectable":     injectable,
		"capabilities":   n.gate.AvailableTools(),
		"enabled_groups": n.gate.EnabledGroups(),
		"confirm_tools":  n.gate.ConfirmTools(),
		"keep_awake":     n.keeper.State(),
		"safety":         n.safe.State(),
		"yield":          map[string]any{"idle_seconds": n.cfg.YieldSeconds, "max_wait_seconds": n.cfg.YieldMaxWait},
		"config":         n.cfg.Summary(),
		"audit_log":      n.audit.Path(),
		"warnings":       warnings,
	}
	// Stats() starts the COM worker on first use, so only ask when the group is on:
	// a node that never enables uia should never load UIAutomationCore.
	if n.gate.Allowed("get_ui_tree") {
		out["uia"] = n.ui.Stats()
	}
	if !injectable {
		out["block_reason"] = blockReason
	}
	if infoErr != nil {
		out["error"] = infoErr.Error()
	}
	return jsonResult(out), nil
}

// toolScreenInfo returns display geometry plus session state.
func (n *Node) toolScreenInfo(ctx context.Context, args callArgs) (result, error) {
	info, err := winshot.Collect(n.dpiAwareness)
	if err != nil {
		return result{}, err
	}
	info.Hostname = hostname()
	out := map[string]any{
		"ok":         true,
		"hostname":   info.Hostname,
		"monitors":   info.Monitors,
		"virtual":    info.Virtual,
		"primary":    info.Primary,
		"desktop":    info.Desktop,
		"coordinate": "物理像素，虚拟桌面绝对坐标；左上角为 (virtual.x, virtual.y)，副屏在左侧时 x 可为负",
	}
	if w := n.desktopWarnings(info, nil); len(w) > 0 {
		out["warnings"] = w
	}
	return jsonResult(out), nil
}

// toolScreenshot captures, scales, encodes and optionally saves a frame.
func (n *Node) toolScreenshot(ctx context.Context, args callArgs) (result, error) {
	req := args.req
	info, err := winshot.Collect(n.dpiAwareness)
	if err != nil {
		return result{}, fmt.Errorf("读取显示器信息失败: %w", err)
	}

	target, err := resolveRect(req, info)
	if err != nil {
		return result{}, err
	}

	started := time.Now()
	img, err := winshot.Capture(target.Rect)
	if err != nil {
		return result{}, err
	}
	captureMS := time.Since(started).Milliseconds()

	maxWidth := req.GetInt("max_width", n.cfg.DefaultMaxWidth)
	scaled := imgout.FitWidth(img, maxWidth)
	b := scaled.Bounds()

	format := imgout.Format(strings.ToLower(req.GetString("format", "png")))
	raw, err := imgout.Encode(scaled, format, req.GetInt("quality", 80))
	if err != nil {
		return result{}, err
	}

	summary := map[string]any{
		"source_rect":     target.Rect,
		"source_label":    target.Label,
		"captured_size":   fmt.Sprintf("%dx%d", img.Bounds().Dx(), img.Bounds().Dy()),
		"returned_size":   fmt.Sprintf("%dx%d", b.Dx(), b.Dy()),
		"format":          string(format),
		"bytes":           len(raw),
		"capture_ms":      captureMS,
		"dpi_awareness":   n.dpiAwareness,
		"monitors":        len(info.Monitors),
		"desktop_session": info.Desktop.InputDesktop,
	}
	if name, err := n.saveImage(raw, req.GetString("save_name", "")); err != nil {
		summary["save_error"] = err.Error()
	} else if name != "" {
		summary["saved_to"] = name
	}
	if w := n.desktopWarnings(info, nil); len(w) > 0 {
		summary["warnings"] = w
	}

	meta, _ := json.MarshalIndent(summary, "", "  ")
	content := []mcp.Content{
		mcp.NewTextContent(string(meta)),
		mcp.NewImageContent(base64.StdEncoding.EncodeToString(raw), imgout.MimeType(format)),
	}
	return result{content: content, bytes: len(raw)}, nil
}

// captureTarget names the region chosen and why.
type captureTarget struct {
	Rect  winshot.Rect
	Label string
}

func resolveRect(req mcp.CallToolRequest, info winshot.ScreenInfo) (captureTarget, error) {
	if region := req.GetIntSlice("region", nil); len(region) == 4 {
		r := winshot.Rect{X: region[0], Y: region[1], W: region[2], H: region[3]}
		if r.W <= 0 || r.H <= 0 {
			return captureTarget{}, fmt.Errorf("region 的宽高必须为正数，收到 %v", region)
		}
		return captureTarget{Rect: r, Label: "region"}, nil
	}
	// An Agent that just read list_windows naturally passes the hwnd here.  If
	// we ignored it, it would get the whole desktop and believe it was looking
	// at that window, so refuse and point at the argument that does crop.
	if raw := hwndArg(req, "hwnd"); raw != "" {
		return captureTarget{}, newToolError("bad_hwnd", "screenshot 没有 hwnd 参数",
			"截某个窗口就把它在 list_windows/wait_for_window 里的 rect 填进 region=[x,y,w,h]，不传 region/monitor 才是整屏")
	}
	if _, given := req.GetArguments()["monitor"]; !given {
		return captureTarget{Rect: info.Virtual, Label: "virtual-desktop"}, nil
	}
	idx := req.GetInt("monitor", -1)
	for _, m := range info.Monitors {
		if m.Index == idx {
			return captureTarget{
				Rect:  winshot.Rect{X: m.X, Y: m.Y, W: m.Width, H: m.Height},
				Label: fmt.Sprintf("monitor[%d] %s", m.Index, m.Name),
			}, nil
		}
	}
	valid := make([]int, 0, len(info.Monitors))
	for _, m := range info.Monitors {
		valid = append(valid, m.Index)
	}
	return captureTarget{}, fmt.Errorf("没有序号为 %d 的显示器，可用序号: %v", idx, valid)
}

// saveImage writes the encoded frame under --save-dir. Only a bare filename is
// accepted so a prompt-injected argument cannot escape the directory.
func (n *Node) saveImage(raw []byte, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if n.cfg.SaveDir == "" {
		return "", errors.New("服务端未配置 --save-dir，无法落盘；去掉 save_name 参数即可")
	}
	if name != filepath.Base(name) || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) {
		return "", fmt.Errorf("save_name 只能是纯文件名，收到 %q", name)
	}
	path := filepath.Join(n.cfg.SaveDir, name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path, nil
	}
	return abs, nil
}

// desktopWarnings turns session state into instructions the agent can act on.
func (n *Node) desktopWarnings(info winshot.ScreenInfo, err error) []string {
	w := []string{}
	if err != nil {
		w = append(w, "无法枚举显示器: "+err.Error())
		return w
	}
	st := info.Desktop
	if st.InputDesktop == "" {
		w = append(w, "读不到输入桌面名，可能处于安全桌面或服务会话中")
	} else if !st.Interactive {
		w = append(w, fmt.Sprintf("当前输入桌面是 %q（锁屏/UAC/切换用户），截图会是黑屏且注入的键鼠无效。需要有人解锁登录，或以登录用户身份运行本服务", st.InputDesktop))
	}
	if !st.SameSession {
		w = append(w, fmt.Sprintf("本进程会话 %d 与控制台会话 %d 不同，截到的是自己会话的桌面而非用户看到的画面。请以登录用户身份运行，或让服务在会话 %d 内拉起本进程",
			st.ProcessSessionID, st.ConsoleSessionID, st.ConsoleSessionID))
	}
	if st.ConnectState == "Disconnected" {
		w = append(w, "控制台会话已 Disconnected（RDP 窗口被最小化或断开），此时画面是黑的、注入无人接收：让远程桌面窗口保持打开")
	}
	if n.dpiAwareness != "per_monitor_v2" {
		w = append(w, "进程 DPI 感知为 "+n.dpiAwareness+"，缩放非 100% 时坐标会偏移")
	}
	return w
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return h
}

func jsonResult(v any) result {
	buf, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		buf = []byte(fmt.Sprintf(`{"ok":false,"error":%q}`, err.Error()))
	}
	return result{text: string(buf)}
}
