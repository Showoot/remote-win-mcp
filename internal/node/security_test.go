package node

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 带请求体的调用被拒时，客户端必须读到状态码本身。handler 带着未读的 body
// 返回的话，Go 的 server 会用 RST 断开，urllib 那类"先读完请求才读响应"的
// 客户端就只看到 connection reset，把鉴权失败误诊成网络故障（实测局域网机器
// 上 smoke.py 第 7 步就是这么炸的，回环上却恰好能读到 401）。
func TestRejectionWithBodyIsReadable(t *testing.T) {
	a, err := newAuth(&Config{Token: "right-token"})
	if err != nil {
		t.Fatal(err)
	}
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusAccepted)
	})
	srv := httptest.NewServer(a.Middleware(echo))
	defer srv.Close()

	payload := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for _, tc := range []struct {
		name  string
		token string
		want  int
	}{
		{"wrong token", "Bearer definitely-wrong", http.StatusUnauthorized},
		{"missing token", "", http.StatusUnauthorized},
	} {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if tc.token != "" {
			req.Header.Set("Authorization", tc.token)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s: 请求没被拒成状态码，而是连接失败: %v", tc.name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%s: 状态码 %d，期望 %d（%s）", tc.name, resp.StatusCode, tc.want, body)
		}
		if !strings.Contains(string(body), "token") {
			t.Errorf("%s: 拒绝理由里该说清是 token 问题，得到 %s", tc.name, body)
		}
		// 正文是中文。不声明 charset，客户端只能猜编码（多数猜本机码页），
		// 于是最需要这句话的时候它正好是乱码。
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "charset=utf-8") {
			t.Errorf("%s: 拒绝响应没带 charset=utf-8，得到 %q", tc.name, ct)
		}
	}

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer right-token")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("对的 token 应放行，得到 %d", resp.StatusCode)
	}
}
