package node

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"remote-win-mcp/internal/winsafe"
	"remote-win-mcp/internal/winui"
)

// Version is stamped by -ldflags at build time.
var Version = "0.1.0-dev"

// BuildStamp records when and with what toolchain a particular exe was cut.
// Two machines running "0.1.0" are not necessarily running the same bytes, and
// re-flashing a node is the usual first fix, so the build has to be reportable.
var BuildStamp = "undocumented build"

// Config is the fully resolved runtime settings for one controlled machine.
// Every guard here is a real switch: the server never silently rewrites an
// operator's choice, it refuses to start and says why.
type Config struct {
	Listen string
	// NodeName labels this machine to whoever is driving it. One agent can hold
	// five nodes; a hostname alone does not say which one is the build box.
	// Empty means the hostname, decided in Validate so an all-blank name is
	// refused instead of quietly replaced.
	NodeName         string
	Token            string
	AllowNoToken     bool
	AllowCIDRs       []string
	AllowedHosts     []string
	SaveDir          string
	AuditPath        string
	RPS              int
	TLSCert          string
	TLSKey           string
	DefaultMaxWidth  int
	DisableStreaming bool

	Enable       []string
	ConfirmTools []string
	YieldSeconds int
	YieldMaxWait int

	// Command execution and file access. Both groups stay off unless the
	// operator passes --enable exec,fs: a node that can run anything and touch
	// anything is a remote shell, and that is the operator's call to make.
	ExecTimeoutSec    int   // default per-command timeout
	ExecMaxTimeoutSec int   // ceiling an agent may ask for
	ExecMaxOutput     int   // bytes kept per stream
	MaxReadBytes      int   // largest inline read_file
	MaxUploadBytes    int64 // 0 means no ceiling
	JobLogDir         string
	JobTTLMin         int
	AllowQueryToken   bool

	// UI Automation. The ceilings here bound one tree read, because a desktop-wide
	// walk of a browser is easily tens of thousands of elements and every one of
	// them would land in the agent's context.
	UIDesktopRoot     bool
	UIMaxNodes        int
	UIDesktopMaxNodes int
	UIMaxDepth        int
	UIWalkBudgetMS    int
	UICacheTTLMin     int

	// Human-facing safety. The indicator bar and its hotkey exist so the person at
	// the machine always knows, and can always stop, what this node is doing;
	// DenyTools removes tools outright, with nothing an agent can ask for instead.
	Indicator        bool
	IndicatorHotkey  string
	IndicatorCorner  string
	IndicatorIdleSec int
	PauseTimeoutMin  int
	// PauseAllowsReads is phrased as the exception, not the rule: the zero value
	// of a hand-built Config must be the safe one, where a pause stops everything.
	PauseAllowsReads bool
	DenyTools        []string

	StartedAt time.Time
}

// Defaults for the safety layer. main.go uses the same numbers so a hand-built
// Config behaves like the binary.
const (
	DefaultIndicatorHotkey = "ctrl+alt+f9"
	DefaultIndicatorCorner = "br"
	// The bar hides after this much quiet so it does not sit on the operator's
	// screen forever; a paused bar never hides regardless.
	DefaultIndicatorIdleSec = 45
)

// Defaults for limits that a caller may leave unset. The flags in main.go use
// the same numbers, so a hand-built Config (tests, embedding) behaves like the
// binary instead of silently meaning "no ceiling".
const (
	DefaultMaxReadBytes = 1 << 20
	DefaultJobTTLMin    = 120
)

// applyDefaults fills limits left at zero. Only New() calls it, and only
// before Validate, so an explicit --max-read-bytes -1 is still refused.
func (c *Config) applyDefaults() {
	if c.MaxReadBytes == 0 {
		c.MaxReadBytes = DefaultMaxReadBytes
	}
	if c.JobTTLMin == 0 {
		c.JobTTLMin = DefaultJobTTLMin
	}
	// Zero means "not set", and the numbers live in winui so the package limits and
	// the flags cannot drift apart.
	if c.UIMaxNodes == 0 {
		c.UIMaxNodes = winui.DefaultMaxNodes
	}
	if c.UIDesktopMaxNodes == 0 {
		c.UIDesktopMaxNodes = winui.DefaultDesktopMaxNodes
	}
	if c.UIMaxDepth == 0 {
		c.UIMaxDepth = winui.DefaultMaxDepth
	}
	if c.UIWalkBudgetMS == 0 {
		c.UIWalkBudgetMS = winui.DefaultWalkMS
	}
	if c.UICacheTTLMin == 0 {
		c.UICacheTTLMin = winui.DefaultCacheMin
	}
}

// Validate refuses dangerous combinations instead of degrading quietly.
func (c *Config) Validate() error {
	if c.Listen == "" {
		return errors.New("listen address is empty")
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("bad --listen %q: want host:port", c.Listen)
	}
	bindsLoopback := host == "127.0.0.1" || host == "localhost" || host == "::1"

	if c.NodeName == "" {
		c.NodeName = hostname()
	} else if strings.TrimSpace(c.NodeName) == "" {
		return fmt.Errorf("bad --node-name %q: 空白不是名字；留空才会用计算机名 %s", c.NodeName, hostname())
	} else if strings.IndexFunc(c.NodeName, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		// The audit log is one JSON object per line and health prints the name
		// inline; a control character in it breaks both.
		return errors.New("bad --node-name: 不能含控制字符（审计日志一行一条）")
	} else if len(c.NodeName) > 64 {
		return fmt.Errorf("bad --node-name: %d 字节太长，最多 64（它出现在每条审计行里）", len(c.NodeName))
	}

	if c.Token == "" && !c.AllowNoToken && !bindsLoopback {
		return fmt.Errorf("refusing to expose the desktop on %s without a token.\n"+
			"   set --token / REMOTE_WIN_MCP_TOKEN, or pass --allow-no-token if this is deliberate", c.Listen)
	}
	if len(c.AllowCIDRs) > 0 && bindsLoopback {
		return errors.New("--allow-ips has entries but --listen is loopback-only; no remote peer can ever connect")
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return errors.New("--tls-cert and --tls-key must be given together")
	}
	if c.DefaultMaxWidth < 0 {
		return errors.New("--default-max-width must be zero (no limit) or positive")
	}
	for _, name := range c.Enable {
		if !isKnownGroup(strings.ToLower(strings.TrimSpace(name))) {
			return fmt.Errorf("--enable has unknown group %q; known groups: %s",
				name, strings.Join(KnownGroups(), ", "))
		}
	}
	if c.YieldSeconds < 0 {
		return errors.New("--yield-seconds must be zero (never wait) or positive")
	}
	if c.YieldMaxWait < 0 {
		return errors.New("--yield-max-wait must be positive")
	}
	if c.YieldSeconds > 0 && c.YieldMaxWait < c.YieldSeconds {
		return errors.New("--yield-max-wait must be at least --yield-seconds, otherwise an idle human can never be waited out")
	}
	if c.ExecTimeoutSec < 0 || c.ExecMaxTimeoutSec < 0 {
		return errors.New("--exec-timeout / --exec-max-timeout must be zero (no limit) or positive")
	}
	if c.ExecTimeoutSec > 0 && c.ExecMaxTimeoutSec > 0 && c.ExecMaxTimeoutSec < c.ExecTimeoutSec {
		return errors.New("--exec-max-timeout is below --exec-timeout, so the default can never be honoured")
	}
	if c.ExecMaxOutput < 0 {
		return errors.New("--exec-max-output must be zero (keep everything) or positive")
	}
	if c.MaxReadBytes < 0 {
		return errors.New("--max-read-bytes must be positive; it is the ceiling on one inline read_file reply")
	}
	if c.MaxUploadBytes < 0 {
		return errors.New("--max-upload-bytes must be zero (no ceiling) or positive")
	}
	if c.JobTTLMin < 0 {
		return errors.New("--job-ttl-min must be positive")
	}
	if c.UIMaxNodes < 0 || c.UIDesktopMaxNodes < 0 || c.UIMaxDepth < 0 || c.UICacheTTLMin < 0 {
		return errors.New("--uia-max-nodes / --uia-desktop-max-nodes / --uia-max-depth / --uia-cache-ttl-min must be zero (use the built-in default) or positive")
	}
	if c.UIWalkBudgetMS < 0 {
		return errors.New("--uia-walk-budget-ms must be positive: without a deadline one unresponsive app can pin the UIA thread forever")
	}
	if c.IndicatorIdleSec < 0 {
		return errors.New("--indicator-idle-sec must be zero (never hide) or positive")
	}
	if c.PauseTimeoutMin < 0 {
		return errors.New("--pause-timeout-min must be zero (only a press at the machine resumes) or positive")
	}
	if c.Indicator {
		// A kill switch that cannot bind is worse than none: the operator believes
		// Ctrl+Alt+F9 will save them. So a malformed key stops startup, while an
		// explicitly empty --indicator-hotkey is honoured as "bar only, no switch".
		if c.IndicatorHotkey != "" {
			if _, err := winsafe.ValidateHotkey(c.IndicatorHotkey); err != nil {
				return fmt.Errorf("--indicator-hotkey 无效: %w", err)
			}
		}
		if c.IndicatorCorner != "" && !winsafe.CornerKnown(c.IndicatorCorner) {
			return fmt.Errorf("--indicator-corner %q 不认识，可用: %s",
				c.IndicatorCorner, strings.Join(winsafe.KnownCorners(), ", "))
		}
	}
	return nil
}

// TokenRequired reports whether callers must authenticate.
func (c *Config) TokenRequired() bool { return c.Token != "" }

// uiOptions projects the operator's UIA limits onto the winui service. Call it
// after applyDefaults so a hand-built Config behaves like the binary.
func (c *Config) uiOptions() winui.Options {
	return winui.Options{
		MaxNodes:        c.UIMaxNodes,
		DesktopMaxNodes: c.UIDesktopMaxNodes,
		MaxDepth:        c.UIMaxDepth,
		WalkBudget:      time.Duration(c.UIWalkBudgetMS) * time.Millisecond,
		CacheTTL:        time.Duration(c.UICacheTTLMin) * time.Minute,
		AllowDesktop:    c.UIDesktopRoot,
	}
}

// safeOptions projects the operator's safety choices onto the winsafe service.
// A corner left empty means winsafe's own default.
func (c *Config) safeOptions() winsafe.Options {
	corner := strings.ToLower(strings.TrimSpace(c.IndicatorCorner))
	if corner == "" {
		corner = DefaultIndicatorCorner
	}
	return winsafe.Options{
		Enabled:      c.Indicator,
		Hotkey:       strings.TrimSpace(c.IndicatorHotkey),
		Corner:       corner,
		IdleHide:     time.Duration(c.IndicatorIdleSec) * time.Second,
		PauseTimeout: time.Duration(c.PauseTimeoutMin) * time.Minute,
		BlocksReads:  !c.PauseAllowsReads,
	}
}

// Summary renders the effective configuration for logs and the health tool.
func (c *Config) Summary() map[string]any {
	return map[string]any{
		"listen":                c.Listen,
		"node_name":             c.NodeName,
		"token_required":        c.TokenRequired(),
		"allow_ips":             c.AllowCIDRs,
		"allowed_hosts":         c.AllowedHosts,
		"tls":                   c.TLSCert != "",
		"save_dir":              c.SaveDir,
		"default_max_width":     c.DefaultMaxWidth,
		"requests_per_second":   c.RPS,
		"audit_log":             c.AuditPath,
		"enable":                c.Enable,
		"confirm_tools":         c.ConfirmTools,
		"yield_seconds":         c.YieldSeconds,
		"yield_max_wait":        c.YieldMaxWait,
		"exec_timeout_sec":      c.ExecTimeoutSec,
		"exec_max_timeout_sec":  c.ExecMaxTimeoutSec,
		"exec_max_output":       c.ExecMaxOutput,
		"max_read_bytes":        c.MaxReadBytes,
		"max_upload_bytes":      c.MaxUploadBytes,
		"job_log_dir":           c.JobLogDir,
		"job_ttl_min":           c.JobTTLMin,
		"query_token_allowed":   c.AllowQueryToken,
		"uia_desktop_root":      c.UIDesktopRoot,
		"uia_max_nodes":         c.UIMaxNodes,
		"uia_desktop_max_nodes": c.UIDesktopMaxNodes,
		"uia_max_depth":         c.UIMaxDepth,
		"uia_walk_budget_ms":    c.UIWalkBudgetMS,
		"uia_cache_ttl_min":     c.UICacheTTLMin,
		"indicator":             c.Indicator,
		"indicator_hotkey":      c.IndicatorHotkey,
		"indicator_corner":      c.IndicatorCorner,
		"indicator_idle_sec":    c.IndicatorIdleSec,
		"pause_timeout_min":     c.PauseTimeoutMin,
		"pause_allows_reads":    c.PauseAllowsReads,
		"deny_tools":            c.DenyTools,
	}
}

// SplitList parses a comma separated flag value into trimmed entries.
func SplitList(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
