package node

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// countBody 给请求体套一层计数器。拒绝类响应要连"服务端有没有把流读干"一起断言：
// 只回状态码不排空的话，Go 的 server 在 handler 返回后最多再读 256KB，剩下的字节
// 会让它直接 RST。客户端此时看到的是 connection reset，把 409/403 误诊成网络故障
// ——0.1.2 在鉴权路上踩过一次，这次 /files/upload 的 409 与 Host 拒绝又踩了一次。
type countBody struct {
	src io.Reader
	n   atomic.Int64
}

func (c *countBody) Read(p []byte) (int, error) {
	n, err := c.src.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func (c *countBody) Close() error { return nil }

// drainPayload 必须大于 Go server 自己收尾排空的 256KB，否则即使服务端一行排空代码
// 都没有，用例也能"过测"。
func drainPayload() []byte { return bytes.Repeat([]byte("remote-win-drain-"), 20000) } // ~320KB

func TestUploadConflictDrainsBody(t *testing.T) {
	n, cfg := p2Node(t, []string{"fs"}, nil)
	srv := httptest.NewServer(n.Handler())
	defer srv.Close()

	target := filepath.Join(cfg.SaveDir, "dup.bin")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	payload := drainPayload()
	body := &countBody{src: bytes.NewReader(payload)}
	req, err := http.NewRequest(http.MethodPut, srv.URL+"/files/upload?path="+target, body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(payload))
	req.Header.Set("Authorization", "Bearer p2-test-token")

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("重名上传该拿到 409，却成了连接故障: %v", err)
	}
	var out map[string]any
	if derr := json.NewDecoder(resp.Body).Decode(&out); derr != nil {
		t.Fatalf("409 的提示读不出来: %v", derr)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || out["reason"] != "file_exists" {
		t.Fatalf("冲突回报不对: %d %v", resp.StatusCode, out)
	}
	if got := body.n.Load(); got != int64(len(payload)) {
		t.Errorf("服务端只读走 %d/%d 字节，余下的会让 Go 断连", got, len(payload))
	}
	if onDisk, _ := os.ReadFile(target); string(onDisk) != "old" {
		t.Errorf("被拒的上传不该留下内容: %q", onDisk)
	}
}

func TestUploadMethodRejectDrainsBody(t *testing.T) {
	n, cfg := p2Node(t, []string{"fs"}, nil)
	srv := httptest.NewServer(n.Handler())
	defer srv.Close()

	payload := drainPayload()
	body := &countBody{src: bytes.NewReader(payload)}
	req, err := http.NewRequest(http.MethodPost,
		srv.URL+"/files/upload?path="+filepath.Join(cfg.SaveDir, "verb.bin"), body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(payload))
	req.Header.Set("Authorization", "Bearer p2-test-token")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("错误方法该拿到 405，却成了连接故障: %v", err)
	}
	var out map[string]any
	if derr := json.NewDecoder(resp.Body).Decode(&out); derr != nil {
		t.Fatalf("405 的提示读不出来: %v", derr)
	}
	resp.Body.Close()
	if out["reason"] != "use_put" {
		t.Errorf("应回 reason=use_put 并给出 curl 写法: %v", out)
	}
	if got := body.n.Load(); got != int64(len(payload)) {
		t.Errorf("服务端只读走 %d/%d 字节", got, len(payload))
	}
	if _, statErr := os.Stat(filepath.Join(cfg.SaveDir, "verb.bin")); statErr == nil {
		t.Error("被拒的上传不该落盘")
	}
}

func TestHostRejectDrainsBodyAndStaysReadable(t *testing.T) {
	a, err := newAuth(&Config{Token: "right-token", AllowedHosts: []string{"gpu-node.local:8765", ".lab.example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusAccepted)
	})
	srv := httptest.NewServer(a.Middleware(echo))
	defer srv.Close()

	// httptest 的客户端默认 Host 是 127.0.0.1:port，不在白名单里，正好用来复现
	// "换了地址访问这台节点"。以前这一步交给 mcp-go 的 Host 门禁，它回 403 前不读
	// 请求体，于是 Agent 侧只看到 connection reset，分不清是被拒还是网络断了。
	payload := drainPayload()
	body := &countBody{src: bytes.NewReader(payload)}
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp", body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(payload))
	req.Header.Set("Authorization", "Bearer right-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("Host 不在白名单应拿到可读的 403，却成了连接故障: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("状态码 = %d，期望 403: %s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "--allowed-hosts") {
		t.Errorf("拒绝理由要点名开关，操作员才知道改哪: %s", raw)
	}
	if got := body.n.Load(); got != int64(len(payload)) {
		t.Errorf("服务端只读走 %d/%d 字节，余下的会让 Go 断连", got, len(payload))
	}

	// 同一个白名单里的 Host 要照常放行，证明加这道门没有把合法请求一起挡掉。
	okReq, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	okReq.Host = "gpu-node.local:8765"
	okReq.Header.Set("Authorization", "Bearer right-token")
	okResp, err := srv.Client().Do(okReq)
	if err != nil {
		t.Fatal(err)
	}
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusAccepted {
		t.Errorf("白名单内的 Host 应放行，得到 %d", okResp.StatusCode)
	}

	// 子域写法同样放行：README 里 .corp.example.com 这类条目就是给用户这么用的，
	// 这道门不能把 /mcp 之外合法的主名一起挡掉。
	sub, err := http.NewRequest(http.MethodGet, srv.URL+"/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	sub.Host = "node1.lab.example.com"
	sub.Header.Set("Authorization", "Bearer right-token")
	subResp, err := srv.Client().Do(sub)
	if err != nil {
		t.Fatal(err)
	}
	subResp.Body.Close()
	if subResp.StatusCode != http.StatusAccepted {
		t.Errorf("白名单子域应放行，得到 %d", subResp.StatusCode)
	}
}

func TestFileEndpointInheritsHostGate(t *testing.T) {
	a, err := newAuth(&Config{Token: "right-token", AllowedHosts: []string{"gpu-node.local:8765"}})
	if err != nil {
		t.Fatal(err)
	}
	handler := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("/files 上的 Host 拒绝不该走到 handler")
	}))
	srv := httptest.NewServer(handler)
	defer srv.Close()

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/files/get?path=C:\\x", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer right-token")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(raw), "--allowed-hosts") {
		t.Errorf("/files 要与 /mcp 用同一套 Host 规则: %d %s", resp.StatusCode, raw)
	}
}
