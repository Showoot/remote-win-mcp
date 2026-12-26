package node

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"remote-win-mcp/internal/imgout"
	"remote-win-mcp/internal/wininput"
	"remote-win-mcp/internal/winpower"
	"remote-win-mcp/internal/winproc"
	"remote-win-mcp/internal/winsafe"
	"remote-win-mcp/internal/winshot"
	"remote-win-mcp/internal/winui"
)

type ctxKey int

const (
	peerKey ctxKey = iota
	hostKey
	schemeKey
)

// Node is one controlled machine: an MCP server bound to this desktop.
type Node struct {
	cfg          *Config
	mcp          *server.MCPServer
	stream       *server.StreamableHTTPServer
	audit        *Audit
	auth         *Auth
	gate         *Gate
	yielder      *wininput.Yielder
	keeper       *winpower.Keeper
	safe         *winsafe.Service
	jobs         *winproc.Manager
	ui           *winui.Service
	dpiAwareness string
	log          *slog.Logger
	argMu        sync.Mutex
	argNames     map[string]map[string]bool
}

// callArgs carries the raw request plus transport metadata to a tool handler.
type callArgs struct {
	req    mcp.CallToolRequest
	peer   string
	host   string
	scheme string
}

// result is what a tool handler produces before it becomes MCP content.
type result struct {
	text    string
	content []mcp.Content
	bytes   int
}

// New assembles the server without starting it.
func New(cfg *Config, logger *slog.Logger) (*Node, error) {
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	audit, err := NewAudit(cfg.AuditPath, cfg.NodeName)
	if err != nil {
		return nil, fmt.Errorf("打开审计日志失败: %w", err)
	}
	auth, err := newAuth(cfg)
	if err != nil {
		return nil, err
	}
	gate, err := NewGate(cfg.Enable, cfg.ConfirmTools, cfg.DenyTools)
	if err != nil {
		return nil, err
	}

	n := &Node{
		cfg:          cfg,
		audit:        audit,
		auth:         auth,
		gate:         gate,
		keeper:       winpower.NewKeeper(),
		safe:         winsafe.New(cfg.safeOptions()),
		ui:           winui.NewService(cfg.uiOptions()),
		log:          logger,
		dpiAwareness: winshot.MakeProcessDPIAware(),
	}
	// The keeper must own one pinned thread for SetThreadExecutionState to mean
	// anything, so it runs for the lifetime of the node.
	if gate.Allowed("keep_awake") {
		go n.keeper.Run()
	}
	// The indicator likewise owns a pinned thread: it needs a window and a message
	// loop for the global hotkey, and that hotkey is the one control surface the
	// agent cannot reach, so it must not depend on the MCP transport.
	if cfg.Indicator {
		go n.safe.Run()
	} else {
		n.log.Warn("桌面指示条已关闭：被控机上的人看不到 AI 正在操作，也没有热键可暂停")
	}
	n.yielder = wininput.NewYielder(wininput.YieldPolicy{
		NeedIdle: time.Duration(cfg.YieldSeconds) * time.Second,
		MaxWait:  time.Duration(cfg.YieldMaxWait) * time.Second,
		Poll:     250 * time.Millisecond,
	}, func() (bool, string) { return winshot.State().Injectable() })
	if cfg.JobLogDir == "" {
		cfg.JobLogDir = filepath.Join(os.TempDir(), "remote-win-jobs")
	}
	n.jobs = winproc.NewManager(cfg.JobLogDir, time.Duration(cfg.JobTTLMin)*time.Minute)

	mcpSrv := server.NewMCPServer(
		// The node name goes here so an agent holding five entries can tell them
		// apart without reading health first.
		"remote-win-node "+cfg.NodeName,
		Version,
		server.WithToolCapabilities(false),
		server.WithRecovery(),
		server.WithInstructions(instructions(cfg)),
	)
	n.mcp = mcpSrv
	n.registerTools()
	n.registerInputTools()
	n.registerExecTools()
	n.registerFsTools()
	n.registerUITools()

	opts := []server.StreamableHTTPOption{
		server.WithSessionIdleTTL(30 * time.Minute),
		server.WithMaxRequestBodyBytes(8 << 20),
		server.WithStreamableHTTPLogger(logger),
		server.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			// The Host header is what makes file_url hand back an address the
			// caller can actually reach, so it travels with the request.
			ctx = context.WithValue(ctx, peerKey, clientIP(r).String())
			ctx = context.WithValue(ctx, hostKey, r.Host)
			ctx = context.WithValue(ctx, schemeKey, requestScheme(r, cfg))
			return ctx
		}),
	}
	if len(cfg.AllowedHosts) > 0 {
		opts = append(opts, server.WithAllowedHosts(cfg.AllowedHosts...))
	}
	if cfg.DisableStreaming {
		opts = append(opts, server.WithDisableStreaming(true))
	}
	n.stream = server.NewStreamableHTTPServer(mcpSrv, opts...)
	return n, nil
}

// requestScheme reports the scheme to write into generated file URLs. TLS off
// at a reverse proxy shows up as X-Forwarded-Proto, so honour that instead of
// handing back an http:// URL the caller cannot use.
func requestScheme(r *http.Request, cfg *Config) string {
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		return p
	}
	if cfg != nil && cfg.TLSCert != "" {
		return "https"
	}
	return "http"
}

// groupOn reports whether a capability group was actually switched on.
func groupOn(cfg *Config, group string) bool {
	for _, g := range cfg.Enable {
		if strings.EqualFold(strings.TrimSpace(g), group) {
			return true
		}
	}
	return false
}

// cornerName turns --indicator-corner into words an agent can relay to a human.
func cornerName(corner string) string {
	switch strings.ToLower(strings.TrimSpace(corner)) {
	case "tl":
		return "左上"
	case "tr":
		return "右上"
	case "bl":
		return "左下"
	case "br", "":
		return "右下"
	}
	return corner
}

func instructions(cfg *Config) string {
	var b strings.Builder
	// Validate fills NodeName in, but instructions is also reachable from a Config
	// that never went through it (tests, and any future caller), and an empty name
	// would read as a broken sentence rather than as "use the hostname".
	name := cfg.NodeName
	if name == "" {
		name = hostname()
	}
	b.WriteString("你正在通过局域网控制一台 Windows 机器（被控机），它不是你的本机。\n")
	fmt.Fprintf(&b, "这台机器的名字是 %s（hostname=%s）；同时连多台时请按这个名字确认你在对哪台说话，"+
		"结论与文件路径都不要跨机器套用。\n", name, hostname())
	b.WriteString("建议顺序：health 确认在线 -> get_screen_info 拿显示器与坐标边界 -> screenshot 看画面。\n")
	b.WriteString("截图后先读 warnings 字段：桌面被锁定时截图是黑的，注入操作也不会生效，此时应提示用户解锁而不是反复重试。\n")
	b.WriteString("返回图片较大时请带 max_width，重复看同一屏幕用 region 或 monitor 缩小范围。\n")
	b.WriteString("坐标一律是虚拟桌面的物理像素绝对坐标（副屏在左侧时 x 为负）；点击前用 list_windows 拿窗口矩形，比按截图猜坐标可靠。\n")
	b.WriteString("输入类工具（click/type_text/press_keys/drag/scroll/move_mouse）执行前会判断桌面是否可注入：" +
		"锁屏、UAC 安全桌面、RDP 断开都会直接返回 reason 而不是假装成功。\n")
	fmt.Fprintf(&b, "被控机上有人操作时默认让位等待：连续空闲 %ds 才注入，最多等 %ds；等不到返回 reason=human_active，"+
		"请提示用户而不是立刻重试。紧急任务可带 force=true 抢占（会打断对方）。\n",
		cfg.YieldSeconds, cfg.YieldMaxWait)
	b.WriteString("写操作返回统一结构：ok/status/action/result/after/yielded_ms/warnings。after 是执行后读回的真实游标位置与前台窗口，" +
		"用它判断是否真的生效。\n")
	b.WriteString("参数名写错不会让调用失败，但会出现在 warnings 里，并指出本工具的正确名字——看到这种警告就按它改，" +
		"别把「没用到这个参数」的结果当成过滤后的结果。文件过滤在 list_dir 叫 pattern（支持 glob 与子串），" +
		"控件名字过滤在 UIA 工具叫 name_contains（只认子串）。\n")
	b.WriteString("键鼠永远打进当前前台窗口，不跟着你之前提到的 hwnd 走。所以 type_text/press_keys 要先 activate_window，" +
		"再带 expect_hwnd 或 expect_title；对不上服务端会返回 reason=focus_mismatch 而不是把字打进别人正在编辑的文档。\n")
	b.WriteString("长时间任务先 keep_awake(enable=true) 防息屏休眠，结束 keep_awake(enable=false)。它防不了人手动锁屏。\n")
	if cfg.Indicator {
		key := cfg.IndicatorHotkey
		if disp, err := winsafe.ValidateHotkey(key); err == nil {
			key = disp
		}
		fmt.Fprintf(&b, "被控机桌面 %s 角有一条 %q 指示条，写明最近一次工具与它是写入还是只读。"+
			"人在机器前按 %s 会立刻暂停这台机器：此后调用返回 reason=paused_by_operator，"+
			"没有任何参数能解除，只能由人再按一次",
			cornerName(cfg.IndicatorCorner), "AI 控制中", key)
		if cfg.PauseTimeoutMin > 0 {
			fmt.Fprintf(&b, "，或等 %d 分钟自动恢复", cfg.PauseTimeoutMin)
		} else {
			b.WriteString("（本机未设自动恢复）")
		}
		if cfg.PauseAllowsReads {
			b.WriteString("；暂停期间只读工具仍可用。")
		} else {
			b.WriteString("；暂停期间连截图与读控件树都拦。")
		}
		b.WriteString("看到 paused_by_operator 就停下来告知用户，重试只会增加拦截计数。\n")
	} else {
		b.WriteString("本机关闭了 --indicator：桌面上没有指示条，也没有热键暂停开关。要提醒操作员这是有意选择，Agent 停下与否只取决于对话。\n")
	}
	if len(cfg.DenyTools) > 0 {
		fmt.Fprintf(&b, "本机用 --deny-tools 硬关闭了这些工具: %s。它们仍在 tools/list 里，但调用一律返回 reason=tool_denied，"+
			"换参数或换工具都绕不过，只能由操作员改启动参数重启。\n", strings.Join(cfg.DenyTools, ", "))
	}
	if groupOn(cfg, "exec") {
		b.WriteString("run_command 默认 shell=cmd（启动快，支持 && 与重定向）；要管道到 PowerShell 对象、$env: 之类就带 shell=powershell；" +
			"shell=direct 不经过解释器。超时是 job object 级的，命令 spawn 的子进程会一起被干掉。" +
			"stdout/stderr 按系统控制台码页解码并在结果里写明 codepage，不需要你指定编码。\n")
		b.WriteString("跑很久的命令带 background=true 立刻拿 job_id，之后 job_status 看状态、job_logs 看输出、kill_job 结束，不要占着一次 MCP 调用等。\n")
	} else {
		b.WriteString("本机未启用 exec：run_command/job_* 会返回 capability_disabled。需要时让被控机带 --enable screen,input,window,power,uia,exec 重启。\n")
	}
	if groupOn(cfg, "fs") {
		b.WriteString("文件工具按操作员的决定可以访问整机任意绝对路径，没有目录限制——所以覆盖/删除前要自己确认清楚。" +
			"read_file 自动识别 utf-8/utf-16/ANSI(cp936) 并回写 encoding；写文件默认落 UTF-8。" +
			"delete_file 默认送回收站（可恢复），permanent=true 才彻底删。\n")
		fmt.Fprintf(&b, "大文件不要走 MCP 消息：用 file_url 拿 GET /files/get（支持 Range 续传）与 PUT /files/upload 的地址，上限 --max-upload-bytes=%d。内联 read_file 上限 --max-read-bytes=%d。\n",
			cfg.MaxUploadBytes, cfg.MaxReadBytes)
	} else {
		b.WriteString("本机未启用 fs：list_dir/read_file/write_file/delete_file/file_url 与 /files 端点都会返回 capability_disabled。需要时带 --enable ...,fs 重启。\n")
	}
	if groupOn(cfg, "uia") {
		b.WriteString("get_ui_tree(hwnd) / find_elements 读控件树：一行一个元素，带 id、role、name、rect 与支持的 actions。" +
			"想知道界面上有什么可点，先用它而不是截图猜坐标。\n")
		b.WriteString("click_element 优先走 UIA 控制模式（Invoke/Toggle/Expand/Select）：不需要目标窗口在前台，也不会移动鼠标；" +
			"控件不提供任何模式时才返回坐标并补一次真实点击——那一步仍然打进当前前台窗口，所以要先 activate_window。via 字段说明这次走的哪条路。\n")
		b.WriteString("往文本框里写字优先 set_element_value（ValuePattern.SetValue）：不占剪贴板、不受输入法影响、不需要先聚焦；" +
			"控件只读或被应用忽略时再退回 type_text。\n")
		fmt.Fprintf(&b, "单次读取最多打开 %d 个元素（整桌面 %d），深度上限 %d，遍历预算 %dms；元素 id 在服务端缓存 %d 分钟，"+
			"界面一变就要重新取（element_stale / element_not_found）。\n",
			cfg.UIMaxNodes, cfg.UIDesktopMaxNodes, cfg.UIMaxDepth, cfg.UIWalkBudgetMS, cfg.UICacheTTLMin)
		if cfg.UIDesktopRoot {
			b.WriteString("本机允许 hwnd=desktop 做整桌面遍历（--uia-desktop-root），但优先还是传具体窗口句柄，范围小得多。\n")
		}
	} else {
		b.WriteString("本机未启用 uia：get_ui_tree/find_elements/click_element 等都会返回 capability_disabled。" +
			"需要时让被控机带 --enable screen,input,window,power,uia 重启。\n")
	}
	enable, confirm := cfg.Enable, cfg.ConfirmTools
	if len(enable) == 0 {
		enable = []string{"(无)"}
	}
	if len(confirm) == 0 {
		confirm = []string{"(无)"}
	}
	fmt.Fprintf(&b, "本机启用能力组: %s；需要 confirm=true 的工具: %s。\n",
		strings.Join(enable, ", "), strings.Join(confirm, ", "))
	b.WriteString("建议 MCP 客户端请求超时设到 30s 以上，否则让位等待会被客户端先掐断。\n")
	if cfg.TokenRequired() {
		b.WriteString("所有请求需带 Authorization: Bearer <token>。\n")
	}
	return b.String()
}

// Handler exposes the HTTP surface for tests and embedding.
func (n *Node) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", n.auth.Middleware(n.stream))
	mux.Handle("/files/get", n.auth.Middleware(http.HandlerFunc(n.handleFileGet)))
	mux.Handle("/files/upload", n.auth.Middleware(http.HandlerFunc(n.handleFileUpload)))
	mux.HandleFunc("/healthz", n.plainHealth)
	return mux
}

// plainHealth is a non-MCP endpoint so the operator can curl the port from the
// other machine and separate "network path" failures from "protocol" failures.
func (n *Node) plainHealth(w http.ResponseWriter, r *http.Request) {
	if !n.auth.ipAllowed(clientIP(r)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if n.auth.token != "" && !n.auth.tokenMatches(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	st := winshot.State()
	injectable, reason := st.Injectable()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// node_name goes here too: a fleet probe reads /healthz first to separate
	// "network path" from "protocol", and it still needs to say which machine answered.
	// build belongs here for the same reason — two nodes can both say 0.1.4 while
	// being cut from different bytes, and a rollout check should not need an MCP
	// handshake to notice.
	fmt.Fprintf(w, `{"ok":true,"version":%q,"build":%q,"node_name":%q,"hostname":%q,"input_desktop":%q,"interactive":%t,"same_session":%t,"connect_state":%q,"injectable":%t,"reason":%q,"keep_awake":%t}`,
		Version, BuildStamp, n.cfg.NodeName, hostname(), st.InputDesktop, st.Interactive, st.SameSession,
		st.ConnectState, injectable, reason, n.keeper.State().Enabled)
}

// wrap adds audit logging and error translation around a tool handler.
func (n *Node) wrap(name string, fn func(context.Context, callArgs) (result, error)) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		peer, _ := ctx.Value(peerKey).(string)
		started := time.Now()

		host, _ := ctx.Value(hostKey).(string)
		scheme, _ := ctx.Value(schemeKey).(string)
		client := clientInfo(req)
		// Audit has to show what the caller actually sent, so snapshot the
		// arguments before the guard rewrites aliases into canonical names.
		sent := cloneArgs(req.GetArguments())
		argWarns := n.argGuard(name, req)
		// Two refusals run ahead of every handler and are both audited, so the
		// operator can see the agent asked even when the answer was no.
		if n.gate.Denied(name) {
			return n.refuse(name, peer, client, started, req, errDenied(name)), nil
		}
		if n.safe.Refused(IsWrite(name)) {
			n.safe.Blocked()
			return n.refuse(name, peer, client, started, req, n.pausedError(name)), nil
		}
		res, err := fn(ctx, callArgs{req: req, peer: peer, host: host, scheme: scheme})
		// Marked whatever the outcome was: a write that failed halfway did touch
		// the machine, and the bar exists to show the human what was attempted.
		// health is left out because it only asks this node about itself, and an
		// agent polling it would otherwise keep the bar lit forever.
		if GroupOf(name) != "" {
			n.safe.Mark(name, client, IsWrite(name))
		}
		rec := auditRecord{Event: "tool", Tool: name, Peer: peer, Millis: time.Since(started).Milliseconds(), Details: sanitizeArgs(sent), Client: client}
		if err != nil {
			rec.OK = false
			rec.Status = "failed"
			rec.Error = err.Error()
			if te, isToolErr := asToolError(err); isToolErr {
				rec.Reason = te.Reason
				n.audit.Write(rec)
				return structuredError(name, te), nil
			}
			n.audit.Write(rec)
			return errorResult(err), nil
		}
		rec.OK = true
		rec.Status = "ok"
		rec.Bytes = res.bytes
		n.audit.Write(rec)

		content := res.content
		if len(argWarns) > 0 {
			res = withWarnings(res, argWarns)
			content = res.content
		}
		if len(content) == 0 {
			content = []mcp.Content{mcp.NewTextContent(res.text)}
		}
		return &mcp.CallToolResult{Content: content}, nil
	}
}

// clientInfo names the MCP client for the bar and the audit log.
func clientInfo(req mcp.CallToolRequest) string {
	meta := req.Params.Meta
	if meta == nil {
		return ""
	}
	ci := meta.ClientInfo()
	if ci == nil {
		return ""
	}
	return ci.Name + "/" + ci.Version
}

// refuse records and renders a call that never reached a handler.
func (n *Node) refuse(tool, peer, client string, started time.Time, req mcp.CallToolRequest, te *toolError) *mcp.CallToolResult {
	n.audit.Write(auditRecord{
		Event:   "refuse",
		Tool:    tool,
		Peer:    peer,
		Client:  client,
		Millis:  time.Since(started).Milliseconds(),
		Details: sanitizeArgs(req.GetArguments()),
		Status:  "refused",
		Reason:  te.Reason,
		Error:   te.Error(),
	})
	return structuredError(tool, te)
}

// pausedError explains how the machine gets un-paused, which is a question about
// this node's flags rather than about the tool that was refused.
func (n *Node) pausedError(tool string) *toolError {
	st := n.safe.State()
	key := st.HotkeyDisplay
	if key == "" {
		key = st.Hotkey
	}
	var hint string
	switch {
	case key == "":
		// --indicator-hotkey="" is a legal choice, so say what resumes instead.
		hint = "本机没配暂停热键（--indicator-hotkey 为空），只能由操作员重启节点恢复"
	case st.Running && !st.HotkeyBound:
		// The key is configured but user32 refused it, so promising a press here
		// would send the operator hunting for a hotkey that does nothing.
		hint = "热键 " + key + " 没能注册（可能被其它程序占用），只能由操作员重启节点恢复"
	default:
		hint = "让被控机上的人按 " + key + " 恢复。Agent 侧没有任何参数能解除暂停"
		if !st.BlocksReads {
			hint += "；这次因为是写操作才被拦，只读工具仍可用"
		}
	}
	if st.PauseTimeoutMin > 0 {
		hint = fmt.Sprintf("%s，或等 %d 分钟自动恢复", hint, st.PauseTimeoutMin)
	}
	return errPaused(tool, hint)
}

func errorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{mcp.NewTextContent(err.Error())},
	}
}

// structuredError keeps a refusal machine-readable: the agent branches on
// `reason`, a human reading the log gets the sentence in `error`.
func structuredError(tool string, te *toolError) *mcp.CallToolResult {
	body := map[string]any{
		"ok":     false,
		"status": "failed",
		"action": tool,
		"reason": te.Reason,
		"error":  te.Error(),
	}
	if te.Hint != "" {
		body["hint"] = te.Hint
	}
	buf, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		buf = []byte(te.Error())
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{mcp.NewTextContent(string(buf))},
	}
}

// Serve runs the listener until ctx is cancelled, then drains connections.
func (n *Node) Serve(ctx context.Context) error {
	srv := &http.Server{
		Addr:              n.cfg.Listen,
		Handler:           n.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(n.log.Handler(), slog.LevelWarn),
	}
	if n.cfg.TLSCert != "" {
		cert, err := tls.LoadX509KeyPair(n.cfg.TLSCert, n.cfg.TLSKey)
		if err != nil {
			return fmt.Errorf("加载证书失败: %w", err)
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}

	errCh := make(chan error, 1)
	go func() {
		n.log.Info("mcp node listening",
			"node", n.cfg.NodeName,
			"listen", n.cfg.Listen,
			"tls", n.cfg.TLSCert != "",
			"token", n.cfg.TokenRequired(),
			"audit", n.audit.Path(),
			"lan_addresses", lanAddresses(),
			"dpi", n.dpiAwareness)
		var err error
		if srv.TLSConfig != nil {
			err = srv.ListenAndServeTLS("", "")
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		n.stream.CloseSessions(shutdownCtx)
		_ = srv.Shutdown(shutdownCtx)
		n.keeper.Close()
		// Takes the indicator window and the global hotkey registration down;
		// leaving either behind would keep telling the human "AI 控制中".
		n.safe.Close()
		n.jobs.Close()
		// Releases every cached UIA element reference and ends the COM thread.
		n.ui.Close()
		_ = n.audit.Close()
		n.log.Info("mcp node stopped")
		return nil
	case err := <-errCh:
		_ = n.audit.Close()
		return err
	}
}

// SelfTest captures one screenshot to disk and prints what the desktop looks
// like, which separates Win32/GDI problems from MCP transport problems.
func (n *Node) SelfTest(path string) error {
	info, err := winshot.Collect(n.dpiAwareness)
	if err != nil {
		return err
	}
	enc, _ := json.MarshalIndent(info, "", "  ")
	fmt.Println(string(enc))
	if !info.Desktop.Interactive {
		fmt.Printf("warning: input desktop is %q, the capture below is probably black\n", info.Desktop.InputDesktop)
	}
	img, err := winshot.Capture(info.Virtual)
	if err != nil {
		return err
	}
	raw, err := imgout.Encode(imgout.FitWidth(img, 1600), imgout.PNG, 0)
	if err != nil {
		return err
	}
	if path == "" {
		path = "selftest.png"
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return err
	}
	fmt.Printf("wrote %s (%d bytes, %dx%d, capture_path=%s)\n",
		path, len(raw), img.Bounds().Dx(), img.Bounds().Dy(), winshot.LastCapturePath())
	return nil
}

// lanAddresses lists the routable v4 addresses to paste into the A-side config.
func lanAddresses() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipnet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			out = append(out, fmt.Sprintf("%s(%s)", v4.String(), iface.Name))
		}
	}
	return out
}
