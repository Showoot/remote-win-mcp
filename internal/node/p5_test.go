package node

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// p5Node builds a node with an operator-chosen label, which is the whole of P5-1:
// one agent holding several machines has to be able to tell them apart.
func p5Node(t *testing.T, name string, deny []string) *Node {
	t.Helper()
	cfg := p2Config(t, []string{"screen", "fs"}, nil)
	cfg.NodeName = name
	cfg.DenyTools = deny
	n, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = n.audit.Close(); n.jobs.Close(); n.ui.Close() })
	return n
}

func TestNodeNameFallsBackToHostname(t *testing.T) {
	cfg := p2Config(t, []string{"screen"}, nil)
	cfg.NodeName = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if cfg.NodeName != hostname() {
		t.Errorf("留空应落到计算机名，得到 %q 想要 %q", cfg.NodeName, hostname())
	}
	if got, _ := cfg.Summary()["node_name"].(string); got != cfg.NodeName {
		t.Errorf("Summary().node_name = %q", got)
	}
	// A name is only useful if the operator sees it on the first line they read.
	n := p5Node(t, "build-box", nil)
	if n.cfg.NodeName != "build-box" {
		t.Errorf("New 改写了显式名字: %q", n.cfg.NodeName)
	}
}

func TestNodeNameRejectsUnusableLabels(t *testing.T) {
	cases := []struct {
		name, value, want string
	}{
		{"纯空格", "   ", "留空"},
		{"制表符", "a\tb", "控制字符"},
		{"换行", "build\nbox", "控制字符"},
		{"超长", strings.Repeat("x", 65), "64"},
	}
	for _, tc := range cases {
		cfg := p2Config(t, []string{"screen"}, nil)
		cfg.NodeName = tc.value
		err := cfg.Validate()
		if err == nil {
			t.Errorf("%s 应拒绝启动", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), "--node-name") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s 的错误应提到 --node-name 和 %q: %v", tc.name, tc.want, err)
		}
	}
	// These are ordinary names an operator really types.
	for _, ok := range []string{"build-box", "GPU 机 02", "gpu-node.01", strings.Repeat("y", 64)} {
		cfg := p2Config(t, []string{"screen"}, nil)
		cfg.NodeName = ok
		if err := cfg.Validate(); err != nil {
			t.Errorf("--node-name %q 不该报错: %v", ok, err)
		}
	}
}

// TestNodeNameReachesTheAgent covers the three places a caller can see the label:
// serverInfo from initialize, health, and instructions.
func TestNodeNameReachesTheAgent(t *testing.T) {
	n := p5Node(t, "build-box", nil)

	initReq, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "unit-test", "version": "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res := n.mcp.HandleMessage(context.Background(), initReq)
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("initialize 响应无法序列化: %v", err)
	}
	// initialize is the first thing an agent reads, and it never has to call health
	// to learn which machine it is talking to.
	if !strings.Contains(string(raw), "remote-win-node build-box") {
		t.Errorf("serverInfo.name 没带节点名: %s", raw)
	}

	h, err := n.toolHealth(context.Background(), callArgs{req: argReq(nil)})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(h.text), &body); err != nil {
		t.Fatalf("health 不是 JSON: %v", err)
	}
	if body["node_name"] != "build-box" {
		t.Errorf("health.node_name = %v", body["node_name"])
	}
	if body["hostname"] != hostname() {
		t.Errorf("health.hostname = %v，想要 %q", body["hostname"], hostname())
	}
	cfgSection, _ := body["config"].(map[string]any)
	if cfgSection["node_name"] != "build-box" {
		t.Errorf("health.config.node_name = %v", cfgSection["node_name"])
	}

	text := instructions(n.cfg)
	if !strings.Contains(text, "build-box") || !strings.Contains(text, hostname()) {
		t.Errorf("instructions 要同时给出名字和计算机名: %s", firstLines(text, 3))
	}
	// An unnamed Config (never validated) must not print an empty label.
	bare := instructions(&Config{Listen: "127.0.0.1:8765", Enable: []string{"screen"}})
	if strings.Contains(bare, "名字是 （") || !strings.Contains(bare, hostname()) {
		t.Errorf("未命名时要退回计算机名: %s", firstLines(bare, 3))
	}
}

func TestAuditLinesCarryNodeName(t *testing.T) {
	n := p5Node(t, "gpu-node", nil)
	ran := false
	if _, err := n.wrap("screenshot", stubHandler(&ran))(context.Background(), argReq(nil)); err != nil {
		t.Fatal(err)
	}
	if rec := readLastAudit(t, n); rec["node"] != "gpu-node" {
		t.Errorf("调用行的 node = %v: %v", rec["node"], rec)
	}
	// Refusals are the lines that matter most during an incident review, and they
	// are written by a different path.
	denied := p5Node(t, "gpu-03", []string{"delete_file"})
	never := false
	res, _ := denied.wrap("delete_file", stubHandler(&never))(context.Background(),
		argReq(map[string]any{"path": `C\nope\x.txt`, "confirm": true}))
	if !res.IsError || never {
		t.Errorf("delete_file 应被硬关闭: %v", res)
	}
	if rec := readLastAudit(t, denied); rec["node"] != "gpu-03" || rec["event"] != "refuse" {
		t.Errorf("拒绝行的 node = %v: %v", rec["node"], rec)
	}
	// A record that already names a machine wins over the stamp — that is how a
	// future multi-name audit writer would work.
	manual := p5Node(t, "gpu-04", nil)
	manual.audit.Write(auditRecord{Event: "node", Node: "其它机器"})
	if rec := readLastAudit(t, manual); rec["node"] != "其它机器" {
		t.Errorf("显式 node 不该被覆盖: %v", rec)
	}
}

func firstLines(s string, n int) string {
	all := strings.Split(strings.TrimSpace(s), "\n")
	if len(all) > n {
		all = all[:n]
	}
	return strings.Join(all, "\n")
}
