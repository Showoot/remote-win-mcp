package node

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"remote-win-mcp/internal/winshot"
)

func TestConfigValidateRefusesOpenDesktopWithoutToken(t *testing.T) {
	c := &Config{Listen: "0.0.0.0:8765"}
	if err := c.Validate(); err == nil {
		t.Fatal("暴露到所有网卡且无 token 时必须拒绝启动")
	}
	c.AllowNoToken = true
	if err := c.Validate(); err != nil {
		t.Fatalf("显式开关应放行: %v", err)
	}
	c.AllowNoToken = false
	c.Token = "secret"
	if err := c.Validate(); err != nil {
		t.Fatalf("有 token 应放行: %v", err)
	}
}

func TestConfigValidateKeepsLoopbackUsable(t *testing.T) {
	c := &Config{Listen: "127.0.0.1:8765"}
	if err := c.Validate(); err != nil {
		t.Fatalf("回环地址无 token 是本地开发场景: %v", err)
	}
}

func TestConfigValidateRejectsContradictions(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"ips 与回环冲突", Config{Listen: "127.0.0.1:8765", AllowCIDRs: []string{"192.168.1.0/24"}}},
		{"只给证书不给私钥", Config{Listen: "127.0.0.1:8765", TLSCert: "a.pem"}},
		{"负宽度上限", Config{Listen: "127.0.0.1:8765", DefaultMaxWidth: -1}},
		{"空监听地址", Config{}},
	}
	for _, tc := range cases {
		if err := tc.cfg.Validate(); err == nil {
			t.Errorf("%s: 应当报错", tc.name)
		}
	}
	if _, err := newAuth(&Config{Listen: "0.0.0.0:1", Token: "t", AllowCIDRs: []string{"not-an-ip"}}); err == nil {
		t.Error("坏 CIDR 应在构造鉴权器时报错")
	}
}

func TestSaveImageRejectsPathEscape(t *testing.T) {
	dir := t.TempDir()
	n := &Node{cfg: &Config{SaveDir: dir}}
	for _, bad := range []string{"..\\evil.png", "../evil.png", `C:\Windows\evil.png`, "a/b.png", ""} {
		if bad == "" {
			continue
		}
		if _, err := n.saveImage([]byte("x"), bad); err == nil {
			t.Errorf("save_name %q 应当被拒", bad)
		}
	}
	if _, err := n.saveImage([]byte("x"), "ok.png"); err != nil {
		t.Fatalf("合法文件名应成功: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ok.png")); err != nil {
		t.Fatalf("文件应落在 save-dir 内: %v", err)
	}
}

func TestSaveImageNeedsSaveDir(t *testing.T) {
	n := &Node{cfg: &Config{}}
	if _, err := n.saveImage([]byte("x"), "a.png"); err == nil {
		t.Fatal("未配置 --save-dir 时应明确报错而不是静默丢弃")
	}
}

func TestResolveRect(t *testing.T) {
	info := winshot.ScreenInfo{
		Virtual: winshot.Rect{X: -1080, Y: -294, W: 3640, H: 1920},
		Monitors: []winshot.Monitor{
			{Index: 0, X: -1080, Y: -294, Width: 1080, Height: 1920},
			{Index: 1, X: 0, Y: 0, Width: 2560, Height: 1440, IsPrimary: true},
		},
	}
	call := func(args map[string]any) mcp.CallToolRequest {
		r := mcp.CallToolRequest{}
		r.Params.Arguments = args
		return r
	}

	got, err := resolveRect(call(nil), info)
	if err != nil || got.Rect != info.Virtual {
		t.Fatalf("缺省应截虚拟桌面: %+v err=%v", got, err)
	}

	got, err = resolveRect(call(map[string]any{"monitor": float64(1)}), info)
	if err != nil || got.Rect != (winshot.Rect{X: 0, Y: 0, W: 2560, H: 1440}) {
		t.Fatalf("monitor=1 解析错误: %+v err=%v", got, err)
	}

	if _, err := resolveRect(call(map[string]any{"monitor": float64(7)}), info); err == nil {
		t.Fatal("不存在的显示器序号应报错")
	} else if !strings.Contains(err.Error(), "可用序号") {
		t.Fatalf("错误信息应列出可用序号: %v", err)
	}

	got, err = resolveRect(call(map[string]any{
		"monitor": float64(1),
		"region":  []any{float64(10), float64(20), float64(300), float64(400)},
	}), info)
	if err != nil || got.Rect != (winshot.Rect{X: 10, Y: 20, W: 300, H: 400}) {
		t.Fatalf("region 应优先于 monitor: %+v err=%v", got, err)
	}

	if _, err := resolveRect(call(map[string]any{
		"region": []any{float64(0), float64(0), float64(0), float64(100)},
	}), info); err == nil {
		t.Fatal("零宽区域应报错")
	}

	// hwnd 不是 screenshot 的参数，但 Agent 读完 list_windows 很自然会带它。
	// 静默忽略=回整屏却让它以为在看那个窗口，所以要说清楚。
	for _, raw := range []any{"123456", float64(123456)} {
		_, err := resolveRect(call(map[string]any{"hwnd": raw}), info)
		te, ok := asToolError(err)
		if !ok || te.Reason != "bad_hwnd" {
			t.Errorf("hwnd=%v 应报 bad_hwnd，得到 %v", raw, err)
			continue
		}
		if !strings.Contains(te.Hint, "region") {
			t.Errorf("提示要指出用 region 裁剪: %q", te.Hint)
		}
	}
	if got, err := resolveRect(call(map[string]any{
		"hwnd":   "123456",
		"region": []any{float64(1), float64(2), float64(30), float64(40)},
	}), info); err != nil || got.Rect != (winshot.Rect{X: 1, Y: 2, W: 30, H: 40}) {
		t.Fatalf("已经给了 region 就不该再拦 hwnd: %+v err=%v", got, err)
	}
}

func TestRateWindowBlocksBurst(t *testing.T) {
	rl := newRateWindow(3)
	ip := parse("10.0.0.5")
	for i := 0; i < 3; i++ {
		if !rl.allow(ip) {
			t.Fatalf("第 %d 次应放行", i+1)
		}
	}
	if rl.allow(ip) {
		t.Fatal("超过 rps 应被拒")
	}
	if !rl.allow(parse("10.0.0.6")) {
		t.Fatal("限流按来源地址独立计数")
	}
	rl.started = time.Now().Add(-2 * time.Second)
	if !rl.allow(ip) {
		t.Fatal("窗口滚动后应恢复")
	}
}

func TestIPAllowlist(t *testing.T) {
	a, err := newAuth(&Config{Listen: "0.0.0.0:8765", Token: "t", AllowCIDRs: []string{"192.168.1.0/24", "10.8.0.7"}})
	if err != nil {
		t.Fatal(err)
	}
	if !a.ipAllowed(parse("192.168.1.55")) {
		t.Error("网内地址应放行")
	}
	if !a.ipAllowed(parse("10.8.0.7")) {
		t.Error("单 IP 应放行")
	}
	if a.ipAllowed(parse("172.16.0.1")) {
		t.Error("网外地址应拒绝")
	}
}

func TestSplitList(t *testing.T) {
	if got := SplitList(" a , ,b "); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("解析错误: %v", got)
	}
	if got := SplitList("   "); got != nil {
		t.Fatalf("空串应得 nil: %v", got)
	}
}

func TestBearerTokenExtraction(t *testing.T) {
	if got := parseBearer("Bearer   abc123"); got != "abc123" {
		t.Fatalf("Bearer 解析错误: %q", got)
	}
	if got := parseBearer("bearer abc"); got != "abc" {
		t.Fatalf("大小写不敏感: %q", got)
	}
	if got := parseBearer("Basic abc"); got != "" {
		t.Fatalf("非 Bearer 应忽略: %q", got)
	}
}

func parse(s string) net.IP {
	ip := net.ParseIP(s)
	if ip == nil {
		panic("bad test ip " + s)
	}
	return ip
}

func TestGateHonoursEnable(t *testing.T) {
	g, err := NewGate([]string{"screen"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Allowed("screenshot") {
		t.Error("screen 组已启用，screenshot 应放行")
	}
	if g.Allowed("click") || g.Allowed("list_windows") {
		t.Error("未启用的 input/window 组应全部拒绝")
	}
	if !g.Allowed("health") {
		t.Error("health 不属于任何组，应始终可用")
	}
	got := strings.Join(g.AvailableTools(), ",")
	if !strings.Contains(got, "screenshot") || !strings.Contains(got, "health") {
		t.Fatalf("已启用组与 health 都应出现在可用清单: %v", g.AvailableTools())
	}
	if strings.Contains(got, "click") || strings.Contains(got, "list_windows") {
		t.Fatalf("未启用组不该进可用清单: %v", g.AvailableTools())
	}
}

func TestGateRejectsUnknownGroup(t *testing.T) {
	// 拼错 imput 不能静默当成"没开"，否则运维会以为自己开了
	if _, err := NewGate([]string{"imput"}, nil, nil); err == nil {
		t.Fatal("未知能力组应拒绝启动")
	}
	c := &Config{Listen: "127.0.0.1:8765", Enable: []string{"imput"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "screen") {
		t.Fatalf("Validate 要指出可用组: %v", err)
	}
}

func TestGateConfirmToolsAreIndependent(t *testing.T) {
	g, err := NewGate([]string{"window"}, []string{"close_window"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !g.NeedsConfirm("close_window") || g.NeedsConfirm("activate_window") {
		t.Fatal("确认要求应只落在名单里的工具")
	}
	te := errNeedsConfirm("close_window", "会关闭窗口")
	if te.Reason != "confirmation_required" || !strings.Contains(te.Hint, "confirm=true") {
		t.Fatalf("确认拒绝要给出可执行的下一步: %+v", te)
	}
	if !g.Allowed("close_window") {
		t.Fatal("确认门禁不该影响可用性判定")
	}
}

func TestDisabledGroupExplainsHowToEnable(t *testing.T) {
	te := errDisabled("type_text")
	if te.Reason != "capability_disabled" {
		t.Fatalf("原因字段错误: %+v", te)
	}
	if !strings.Contains(te.Hint, "--enable input") {
		t.Fatalf("提示应包含开启方法: %q", te.Hint)
	}
}

func TestInjectHintPerReason(t *testing.T) {
	for _, reason := range []string{"locked_or_secure_desktop", "wrong_session", "console_disconnected", "unknown_desktop"} {
		if injectHint(reason) == "" {
			t.Errorf("%s 必须有给人类的处置建议", reason)
		}
	}
	if injectHint("human_active") != "" {
		t.Error("未知原因不该编造提示")
	}
}

func TestConfigRejectsUnreachableYieldWindow(t *testing.T) {
	// 等待上限小于所需空闲时长时，让位永远不可能成功
	c := &Config{Listen: "127.0.0.1:8765", YieldSeconds: 5, YieldMaxWait: 2}
	if err := c.Validate(); err == nil {
		t.Fatal("应拒绝这种自相矛盾的配置")
	}
	c.YieldMaxWait = 15
	if err := c.Validate(); err != nil {
		t.Fatalf("合法组合应放行: %v", err)
	}
	c.YieldSeconds = -1
	if err := c.Validate(); err == nil {
		t.Fatal("负数空闲应拒绝")
	}
}

func TestSummaryExposesP1Switches(t *testing.T) {
	c := &Config{
		Listen: "127.0.0.1:8765", Enable: []string{"input"},
		ConfirmTools: []string{"close_window"}, YieldSeconds: 3, YieldMaxWait: 15,
	}
	got, err := json.Marshal(c.Summary())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"enable"`, `"confirm_tools"`, `"yield_seconds"`, `"yield_max_wait"`} {
		if !strings.Contains(string(got), key) {
			t.Errorf("health 的 config_summary 缺少 %s，Agent 无从得知本机策略", key)
		}
	}
}

func TestExpectFocusOnlyBlocksWhenAsked(t *testing.T) {
	p := &prepared{}
	req := func(args map[string]any) callArgs {
		r := mcp.CallToolRequest{}
		r.Params.Arguments = args
		return callArgs{req: r}
	}
	if err := p.expectFocus(req(nil)); err != nil {
		t.Fatalf("不带核对参数不该拦： %v", err)
	}
	if err := p.expectFocus(req(map[string]any{"expect_hwnd": "abc"})); err == nil {
		t.Fatal("坏句柄应报错")
	} else if te, ok := asToolError(err); !ok || te.Reason != "bad_hwnd" {
		t.Fatalf("坏句柄应给 bad_hwnd: %+v", err)
	}
	// 句柄合法但不可能是前台窗口时必须拦住，这是打错窗口的唯一硬防线
	err := p.expectFocus(req(map[string]any{"expect_hwnd": "1"}))
	te, ok := asToolError(err)
	if !ok || (te.Reason != "focus_mismatch" && te.Reason != "no_foreground") {
		t.Fatalf("对不上目标应拒绝注入: %+v ok=%v", err, ok)
	}
	if te.Reason == "focus_mismatch" && !strings.Contains(te.Hint, "activate_window") {
		t.Errorf("提示要给可执行的下一步: %q", te.Hint)
	}
}
