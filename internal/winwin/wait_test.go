//go:build windows

package winwin

import (
	"context"
	"strings"
	"testing"
	"time"

	"remote-win-mcp/internal/winshot"
)

func sample() []Info {
	return []Info{
		{HWND: 100, Title: "无标题 - 记事本", Process: "notepad.exe", Rect: winshot.Rect{X: 10, Y: 20, W: 300, H: 400}},
		{HWND: 200, Title: "Qoder", Process: "Qoder.exe"},
		{HWND: 300, Title: "任务视图", Process: "SearchHost.exe"},
	}
}

func TestParseHWND(t *testing.T) {
	if h, err := ParseHWND("197254"); err != nil || h != 197254 {
		t.Fatalf("应接受 list_windows 回传的十进制句柄: %v %v", h, err)
	}
	for _, bad := range []string{"", "  ", "0", "abc", "0x1000", "-3", "12abc", "12 34", "1e5"} {
		if _, err := ParseHWND(bad); err == nil {
			t.Fatalf("%q 应当被拒绝", bad)
		}
	}
}

func TestWantMatch(t *testing.T) {
	list := sample()
	cases := []struct {
		want Want
		hwnd uint64
	}{
		{Want{TitleContains: "记事本"}, 100},
		{Want{TitleExact: " qoder "}, 200},
		{Want{Process: "notepad"}, 100},
		{Want{Process: "SearchHost.exe"}, 300},
		{Want{TitleContains: "notepad"}, 0},
	}
	for _, c := range cases {
		var hit Info
		found := false
		for _, i := range list {
			if c.want.Match(i) {
				hit, found = i, true
				break
			}
		}
		if (c.hwnd == 0) == found {
			t.Fatalf("%+v 命中 %v，期望 hwnd=%d", c.want, found, c.hwnd)
		}
		if found && hit.HWND != c.hwnd {
			t.Fatalf("%+v 命中了 %d，期望 %d", c.want, hit.HWND, c.hwnd)
		}
	}
}

func TestWantExcludesSelf(t *testing.T) {
	w := Want{TitleContains: "记事本", Not: 100}
	if w.Match(sample()[0]) {
		t.Fatal("Not 应当排除触发等待的窗口，否则会立刻命中自己")
	}
}

func TestWantEmptyIsAnError(t *testing.T) {
	if !(Want{}).Empty() {
		t.Fatal("空条件必须报错，而不是匹配 Z 序第一个窗口")
	}
	if (Want{Process: "x"}).Empty() {
		t.Fatal("有条件时不该判空")
	}
}

func TestWaitFindsWindow(t *testing.T) {
	calls := 0
	list := func() ([]Info, error) {
		calls++
		if calls < 3 {
			return sample()[:1], nil
		}
		return sample(), nil
	}
	got, err := Wait(context.Background(), Want{TitleContains: "Qoder"}, 5*time.Second, list)
	if err != nil {
		t.Fatalf("应等到窗口出现: %v", err)
	}
	if got.HWND != 200 {
		t.Fatalf("命中错误窗口: %+v", got)
	}
	if calls < 3 {
		t.Fatalf("应当轮询而不是只查一次: %d", calls)
	}
}

func TestWaitTimeoutCarriesContext(t *testing.T) {
	list := func() ([]Info, error) { return sample(), nil }
	_, err := Wait(context.Background(), Want{TitleContains: "不存在的窗口"}, 300*time.Millisecond, list)
	if err == nil {
		t.Fatal("等不到时必须失败")
	}
	if !strings.Contains(err.Error(), "超时") || !strings.Contains(err.Error(), "title~") {
		t.Fatalf("错误信息要能让 Agent 知道在等什么: %v", err)
	}
}

func TestWaitRejectsEmptyWant(t *testing.T) {
	_, err := Wait(context.Background(), Want{}, time.Second, func() ([]Info, error) { return sample(), nil })
	if err == nil {
		t.Fatal("空条件应直接拒绝")
	}
	if !strings.Contains(err.Error(), "title_contains") {
		t.Fatalf("错误要提示可用参数: %v", err)
	}
}

func TestMaxWaitIsSafeForClients(t *testing.T) {
	// 单次等待必须远小于 MCP 客户端默认超时，否则 Agent 只看到请求失败。
	if MaxWait > time.Minute {
		t.Fatalf("上限应是 60s 而不是 %s", MaxWait)
	}
}

func TestMatchIgnoresCaseAndExeSuffix(t *testing.T) {
	w := Want{Process: "NOTEPAD"}
	if !w.Match(sample()[0]) {
		t.Fatal("进程名比较应忽略大小写与 .exe 后缀")
	}
}
