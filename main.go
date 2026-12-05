package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"remote-win-mcp/internal/node"
	"remote-win-mcp/internal/winui"
)

const usage = `remote-win-node %s —— 局域网内被 Windows 机器上的 MCP 服务端

用法:
  remote-win-node serve [flags]     启动 Streamable HTTP MCP 服务端
  remote-win-node selftest [--out 文件]  只测 Win32 截图，不走 MCP
  remote-win-node token             生成一个 token
  remote-win-node token             生成一个 token
  remote-win-node version [--json]  版本号、构建戳、Go 版本与这个 exe 的路径

serve 主要 flags:
  --listen        监听地址，默认 0.0.0.0:8765
  --node-name     这台被控机对 Agent 的名字，默认计算机名；同时连多台时靠它路由与分日志
  --token         访问令牌，也可用环境变量 REMOTE_WIN_MCP_TOKEN
  --allow-ips     允许的来源 IP/CIDR，逗号分隔；留空表示不限
  --allowed-hosts 允许的 Host 头，逗号分隔（防 DNS rebinding）
  --save-dir      screenshot 的 save_name 落盘目录
  --audit-log     审计日志路径，默认与可执行文件同目录的 audit.jsonl
  --tls-cert/--tls-key  启用 HTTPS
  --enable        启用的能力组，默认 screen,input,window,power,uia
                  exec=跑命令，fs=读写文件，两者都要显式打开；uia=读控件树，默认开
  --confirm-tools 需要 confirm=true 的工具，默认 close_window,run_command,delete_file
  --yield-seconds 真人需连续空闲几秒才注入，默认 3，0 关闭让位
  --yield-max-wait 最多等几秒后放弃并返回 human_active，默认 15
  --exec-timeout / --exec-max-timeout / --exec-max-output
                  命令默认超时、Agent 可要求的上限、单流回传字节数
  --max-read-bytes    read_file 单次内联上限，更大的文件走 /files/get
  --max-upload-bytes  /files/upload 上限，0 表示不限
  --job-log-dir / --job-ttl-min  后台任务日志目录与保留分钟数
  --uia-max-nodes / --uia-desktop-max-nodes / --uia-max-depth / --uia-walk-budget-ms
                  控件树单次读取的元素上限、整桌面读取上限、深度上限、遍历时间预算毫秒
  --uia-cache-ttl-min  元素 id 在服务端缓存多少分钟
  --uia-desktop-root   允许 hwnd=desktop 遍历整个桌面（默认只允许具体窗口）
  --indicator          桌面“AI 控制中”指示条 + 全局热键暂停，默认开；--indicator=false 关闭
  --indicator-hotkey   暂停热键，默认 ctrl+alt+f9，写法同 press_keys；留空则只留指示条
  --indicator-corner   指示条位置 tl/tr/bl/br，默认 br
  --indicator-idle-sec 多久没调用就隐藏指示条，默认 45，0 表示常驻
  --pause-timeout-min  暂停后自动恢复的分钟数，默认 0=只能由人再按一次热键
  --pause-allows-reads 暂停后仍放行只读工具；默认截图也拦
  --deny-tools         彻底关闭的工具，逗号分隔，如 delete_file,run_command；调用只会得到 tool_denied
  --allow-query-token 允许 ?token= 传令牌（令牌会进审计日志，慎用）

例子:
  remote-win-node token
  remote-win-node serve --token <T> --allow-ips 192.0.2.0/24 --enable screen,input,window,power,uia,exec,fs

装成"登录后自动起"的常驻节点不用手搓命令，用随包脚本（被控机管理员 PowerShell）:
  powershell -ExecutionPolicy Bypass -File scripts\install-node.ps1 -AllowIps 192.0.2.0/24 -NodeName build-01
  powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1 -Ports 8765
它只会注册"该用户登录时启动"的任务，不提供以服务账号跑的方式——那样端口通、握手正常，
只有截图全黑、SendInput 静默无效。

--enable 是整份替换而不是追加：一旦显式写出，没列出的组就全关。想在开 exec/fs 的同时
保留控件树，记得把 uia 也写进去。

开了 --enable exec,fs 之后，这台机器对拿到 token 的人就是一个远程 shell
加全盘读写。请只在内网监听、配好 --allow-ips，并事后看 audit.jsonl。

指示条和暂停热键是给坐在被控机前的人用的：按下 ctrl+alt+f9 之后，节点拒绝一切写操作
（默认连截图、读控件树也拒），Agent 传任何参数都解不开，只能由人再按一次，或者你重启节点。
--deny-tools 比 --enable 更硬：能力组开着、工具仍在 tools/list 里（描述开头写明是被 --deny-tools 关的，好让 Agent 知道边界在操作员手里而不是自己换个工具绕），调用也只会得到 tool_denied。
`

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}

	switch cmd {
	case "serve":
		os.Exit(runServe(args))
	case "selftest":
		os.Exit(runSelfTest(args))
	case "token":
		tok, err := node.GenerateToken()
		if err != nil {
			fmt.Fprintln(os.Stderr, "生成失败:", err)
			os.Exit(1)
		}
		fmt.Println(tok)
	case "version":
		os.Exit(runVersion(args))
	case "help":
		fmt.Printf(usage, node.Version)
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n\n", cmd)
		fmt.Printf(usage, node.Version)
		os.Exit(2)
	}
}

func logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

const (
	// exec 与 fs 不在默认值里：能跑任意命令、能写任意文件的节点等于一个远程
	// shell，必须由操作员显式打开。uia 反过来——读控件树是只读的、比截图便宜，
	// 默认开更有用，要限制的是它的规模。
	defaultEnable  = "screen,input,window,power,uia"
	defaultConfirm = "close_window,run_command,delete_file"
)

func runServe(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	cfg := &node.Config{}
	var allowIPs, allowedHosts, enable, confirmTools, denyTools string
	fs.StringVar(&cfg.Listen, "listen", envOr("REMOTE_WIN_MCP_LISTEN", "0.0.0.0:8765"), "监听地址")
	fs.StringVar(&cfg.NodeName, "node-name", envOr("REMOTE_WIN_MCP_NODE_NAME", ""),
		"这台被控机对 Agent 的名字，默认用计算机名；同时连多台时靠它区分")
	fs.StringVar(&cfg.Token, "token", os.Getenv("REMOTE_WIN_MCP_TOKEN"), "访问令牌")
	fs.BoolVar(&cfg.AllowNoToken, "allow-no-token", false, "明确允许无令牌运行（非回环地址时必需此开关）")
	fs.StringVar(&allowIPs, "allow-ips", os.Getenv("REMOTE_WIN_MCP_ALLOW_IPS"), "允许的来源 IP/CIDR，逗号分隔")
	fs.StringVar(&allowedHosts, "allowed-hosts", "", "允许的 Host 头，逗号分隔")
	fs.StringVar(&cfg.SaveDir, "save-dir", os.Getenv("REMOTE_WIN_MCP_SAVE_DIR"), "截图落盘目录")
	fs.StringVar(&cfg.AuditPath, "audit-log", os.Getenv("REMOTE_WIN_MCP_AUDIT"), "审计日志路径，默认与可执行文件同目录的 audit.jsonl")
	fs.IntVar(&cfg.RPS, "rps", envInt("REMOTE_WIN_MCP_RPS", 20), "每来源 IP 每秒请求上限，0 关闭")
	fs.StringVar(&cfg.TLSCert, "tls-cert", "", "证书文件")
	fs.StringVar(&cfg.TLSKey, "tls-key", "", "私钥文件")
	fs.IntVar(&cfg.DefaultMaxWidth, "default-max-width", envInt("REMOTE_WIN_MCP_MAX_WIDTH", 1600), "截图默认宽度上限，0 不缩放")
	fs.BoolVar(&cfg.DisableStreaming, "disable-streaming", false, "关闭 SSE 流式响应")
	fs.StringVar(&enable, "enable", envOr("REMOTE_WIN_MCP_ENABLE", defaultEnable),
		"启用的能力组，逗号分隔（screen/input/window/power/uia/exec/fs）")
	fs.StringVar(&confirmTools, "confirm-tools", envOr("REMOTE_WIN_MCP_CONFIRM", defaultConfirm),
		"必须带 confirm=true 才执行的工具，逗号分隔")
	fs.IntVar(&cfg.YieldSeconds, "yield-seconds", envInt("REMOTE_WIN_MCP_YIELD_SECONDS", 3),
		"真人需连续空闲多少秒后才注入；0 表示关闭让位等待")
	fs.IntVar(&cfg.YieldMaxWait, "yield-max-wait", envInt("REMOTE_WIN_MCP_YIELD_MAX_WAIT", 15),
		"最多等多少秒，超时返回 human_active")
	fs.IntVar(&cfg.ExecTimeoutSec, "exec-timeout", envInt("REMOTE_WIN_MCP_EXEC_TIMEOUT", 120),
		"run_command 默认超时秒数，到点杀掉整个进程树；0 表示不限")
	fs.IntVar(&cfg.ExecMaxTimeoutSec, "exec-max-timeout", envInt("REMOTE_WIN_MCP_EXEC_MAX_TIMEOUT", 900),
		"Agent 能要求的最长超时秒数")
	fs.IntVar(&cfg.ExecMaxOutput, "exec-max-output", envInt("REMOTE_WIN_MCP_EXEC_MAX_OUTPUT", 131072),
		"stdout/stderr 各自最多回传字节数，超出保留首尾；0 表示全量")
	fs.IntVar(&cfg.MaxReadBytes, "max-read-bytes", envInt("REMOTE_WIN_MCP_MAX_READ", node.DefaultMaxReadBytes),
		"read_file 单次内联上限字节数")
	fs.Int64Var(&cfg.MaxUploadBytes, "max-upload-bytes", envInt64("REMOTE_WIN_MCP_MAX_UPLOAD", 0),
		"/files/upload 单文件上限字节数，0 表示不限")
	fs.StringVar(&cfg.JobLogDir, "job-log-dir", os.Getenv("REMOTE_WIN_MCP_JOB_DIR"),
		"后台任务日志目录，默认 %TEMP%\\remote-win-jobs")
	fs.IntVar(&cfg.JobTTLMin, "job-ttl-min", envInt("REMOTE_WIN_MCP_JOB_TTL_MIN", node.DefaultJobTTLMin),
		"已结束任务的日志保留多少分钟")
	fs.BoolVar(&cfg.AllowQueryToken, "allow-query-token", false,
		"允许 ?token= 传令牌（方便浏览器/curl 直接下载，但令牌会进审计日志）")
	fs.BoolVar(&cfg.UIDesktopRoot, "uia-desktop-root", false,
		"允许 hwnd=desktop 遍历整个桌面控件树（元素数量大，默认只允许具体窗口）")
	fs.IntVar(&cfg.UIMaxNodes, "uia-max-nodes", envInt("REMOTE_WIN_MCP_UIA_MAX_NODES", winui.DefaultMaxNodes),
		"读一个窗口的控件树最多打开多少元素")
	fs.IntVar(&cfg.UIDesktopMaxNodes, "uia-desktop-max-nodes",
		envInt("REMOTE_WIN_MCP_UIA_DESKTOP_MAX_NODES", winui.DefaultDesktopMaxNodes),
		"整桌面遍历的元素上限")
	fs.IntVar(&cfg.UIMaxDepth, "uia-max-depth", envInt("REMOTE_WIN_MCP_UIA_MAX_DEPTH", winui.DefaultMaxDepth),
		"控件树遍历深度上限")
	fs.IntVar(&cfg.UIWalkBudgetMS, "uia-walk-budget-ms",
		envInt("REMOTE_WIN_MCP_UIA_WALK_BUDGET", winui.DefaultWalkMS),
		"单次遍历的时间预算毫秒，超时返回已读到的部分并标 truncated=budget")
	fs.IntVar(&cfg.UICacheTTLMin, "uia-cache-ttl-min", envInt("REMOTE_WIN_MCP_UIA_CACHE_TTL", winui.DefaultCacheMin),
		"元素 id 在服务端缓存多少分钟")
	fs.BoolVar(&cfg.Indicator, "indicator", envBool("REMOTE_WIN_MCP_INDICATOR", true),
		"在被控机桌面显示“AI 控制中”指示条，并注册一个全局热键作为暂停开关")
	fs.StringVar(&cfg.IndicatorHotkey, "indicator-hotkey", envOr("REMOTE_WIN_MCP_HOTKEY", node.DefaultIndicatorHotkey),
		"暂停/恢复的全局热键，写法同 press_keys（ctrl+alt+f9）；留空表示只要指示条、不要热键")
	fs.StringVar(&cfg.IndicatorCorner, "indicator-corner", envOr("REMOTE_WIN_MCP_CORNER", node.DefaultIndicatorCorner),
		"指示条停在哪个角：tl/tr/bl/br")
	fs.IntVar(&cfg.IndicatorIdleSec, "indicator-idle-sec", envInt("REMOTE_WIN_MCP_INDICATOR_IDLE", node.DefaultIndicatorIdleSec),
		"连续多少秒没有工具调用就隐藏指示条，0 表示常驻；暂停中的红条不会被隐藏")
	fs.IntVar(&cfg.PauseTimeoutMin, "pause-timeout-min", envInt("REMOTE_WIN_MCP_PAUSE_TIMEOUT", 0),
		"暂停多少分钟后自动恢复，0 表示只能由人在机器前再按一次热键")
	fs.BoolVar(&cfg.PauseAllowsReads, "pause-allows-reads", false,
		"暂停后仍允许只读工具（截图、读控件树等）；默认连只读也拦")
	fs.StringVar(&denyTools, "deny-tools", os.Getenv("REMOTE_WIN_MCP_DENY_TOOLS"),
		"彻底关闭的工具名，逗号分隔（如 delete_file,run_command）；这些调用永远返回 tool_denied")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg.AllowCIDRs = node.SplitList(allowIPs)
	cfg.AllowedHosts = node.SplitList(allowedHosts)
	cfg.Enable = node.SplitList(enable)
	cfg.ConfirmTools = node.SplitList(confirmTools)
	cfg.DenyTools = node.SplitList(denyTools)
	cfg.StartedAt = time.Now()

	log := logger()
	n, err := node.New(cfg, log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := n.Serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "运行失败:", err)
		return 1
	}
	return 0
}

func runSelfTest(args []string) int {
	fs := flag.NewFlagSet("selftest", flag.ContinueOnError)
	out := fs.String("out", "selftest.png", "输出 PNG 路径")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg := &node.Config{Listen: "127.0.0.1:0", AuditPath: filepath.Join(os.TempDir(), "remote-win-selftest-audit.jsonl")}
	n, err := node.New(cfg, logger())
	if err != nil {
		fmt.Fprintln(os.Stderr, "初始化失败:", err)
		return 1
	}
	if err := n.SelfTest(*out); err != nil {
		fmt.Fprintln(os.Stderr, "自检失败:", err)
		return 1
	}
	return 0
}

func runVersion(args []string) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "输出 JSON，给部署脚本读")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *asJSON {
		out, err := json.Marshal(map[string]any{
			"version":    node.Version,
			"build":      node.BuildStamp,
			"go":         runtime.Version(),
			"platform":   runtime.GOOS + "/" + runtime.GOARCH,
			"executable": selfExe(),
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "序列化失败:", err)
			return 1
		}
		fmt.Println(string(out))
		return 0
	}
	fmt.Println(node.Version)
	fmt.Println("build:", node.BuildStamp)
	fmt.Println("go:", runtime.Version(), runtime.GOOS+"/"+runtime.GOARCH)
	fmt.Println("exe:", selfExe())
	return 0
}

// selfExe resolves the path the operator has to copy onto the controlled
// machine, which is the thing they actually need when installing a node.
func selfExe() string {
	exe, err := os.Executable()
	if err != nil {
		return "unknown"
	}
	if abs, err := filepath.Abs(exe); err == nil {
		return abs
	}
	return exe
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt64(key string, fallback int64) int64 {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	var n int64
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
		return fallback
	}
	return n
}

func envBool(key string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "":
		return fallback
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
		return fallback
	}
	return n
}
