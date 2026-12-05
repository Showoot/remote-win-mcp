//go:build windows

package wininput

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time { return c.t }

func (c *fakeClock) Sleep(d time.Duration) { c.t = c.t.Add(d) }

func newTestYielder(clk *fakeClock, busy bool, p YieldPolicy, ready ReadyFunc) *Yielder {
	idle := func() (time.Duration, error) {
		if busy {
			return time.Millisecond, nil
		}
		return time.Minute, nil
	}
	return &Yielder{
		Policy: p,
		Act:    NewActivity(clk, idle),
		Clk:    clk,
		Ready:  ready,
	}
}

func TestAcquireProceedsWhenIdle(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	y := newTestYielder(clk, false, YieldPolicy{NeedIdle: 3 * time.Second, MaxWait: 15 * time.Second}, nil)

	out, err := y.Acquire(context.Background(), false)
	if err != nil {
		t.Fatalf("空闲时应放行: %v", err)
	}
	if out.YieldedMS != 0 || out.Forced {
		t.Fatalf("无需等待却记录了等待: %+v", out)
	}
	if !clk.t.Equal(time.Unix(0, 0)) {
		t.Fatal("空闲路径不应推进时钟")
	}
}

func TestAcquireWaitsForHumanToStop(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	busied := time.Unix(0, 0)
	idle := func() (time.Duration, error) {
		// 真人在时钟走到 1 秒后停手
		last := busied
		if !clk.t.After(busied.Add(time.Second)) {
			last = clk.t // 持续有输入
		}
		return clk.t.Sub(last), nil
	}
	y := &Yielder{
		Policy: YieldPolicy{NeedIdle: 3 * time.Second, MaxWait: 15 * time.Second, Poll: 250 * time.Millisecond},
		Act:    NewActivity(clk, idle),
		Clk:    clk,
	}

	out, err := y.Acquire(context.Background(), false)
	if err != nil {
		t.Fatalf("人类停手后应放行: %v", err)
	}
	if out.YieldedMS < 3000 {
		t.Fatalf("yielded_ms 应记录真实等待时长, 得到 %d", out.YieldedMS)
	}
}

func TestAcquireGivesUpOnActiveHuman(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	y := newTestYielder(clk, true, YieldPolicy{NeedIdle: 3 * time.Second, MaxWait: 15 * time.Second, Poll: time.Second}, nil)

	_, err := y.Acquire(context.Background(), false)
	if !errors.Is(err, ErrHumanActive) {
		t.Fatalf("人类持续活跃时应超时失败, 得到 %v", err)
	}
	if err.Error() != HumanActiveReason {
		t.Fatalf("失败原因需原样回传给 Agent: %q", err.Error())
	}
	waited := clk.t.Sub(time.Unix(0, 0))
	if waited < 15*time.Second {
		t.Fatalf("应等满 max_wait 再放弃, 实际 %s", waited)
	}
}

func TestAcquireForceSkipsWaiting(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	y := newTestYielder(clk, true, YieldPolicy{NeedIdle: 3 * time.Second, MaxWait: 15 * time.Second}, nil)

	out, err := y.Acquire(context.Background(), true)
	if err != nil {
		t.Fatalf("force 不应失败: %v", err)
	}
	if !out.Forced {
		t.Fatal("force 抢占要如实回传 forced=true")
	}
	if !clk.t.Equal(time.Unix(0, 0)) {
		t.Fatal("force 路径不应 Sleep")
	}
}

func TestYieldDisabledReallyDisables(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	y := newTestYielder(clk, true, YieldPolicy{NeedIdle: 0, MaxWait: 15 * time.Second}, nil)

	if _, err := y.Acquire(context.Background(), false); err != nil {
		t.Fatalf("--yield-seconds 0 应完全关闭等待: %v", err)
	}
	if !clk.t.Equal(time.Unix(0, 0)) {
		t.Fatal("关闭后不应 Sleep")
	}
}

func TestAcquireRefusesLockedDesktopEvenWhenForced(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	ready := func() (bool, string) { return false, "locked_or_secure_desktop" }
	y := newTestYielder(clk, false, YieldPolicy{NeedIdle: 3 * time.Second, MaxWait: 15 * time.Second}, ready)

	_, err := y.Acquire(context.Background(), true)
	var blocked *DesktopBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("锁屏必须报错而不是假装成功: %v", err)
	}
	if blocked.Reason != "locked_or_secure_desktop" {
		t.Fatalf("原因丢失: %+v", blocked)
	}
}

func TestAcquireReportsIdleCheckFailure(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	boom := errors.New("GetLastInputInfo 失败")
	y := &Yielder{
		Policy: YieldPolicy{NeedIdle: 3 * time.Second, MaxWait: 15 * time.Second},
		Act:    NewActivity(clk, func() (time.Duration, error) { return 0, boom }),
		Clk:    clk,
	}
	if _, err := y.Acquire(context.Background(), false); !errors.Is(err, boom) {
		t.Fatalf("测不到活跃度时应报错, 不得默认放行: %v", err)
	}
}

func TestActivityIgnoresAgentsOwnInput(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	humanAt := clk.t
	agentAt := time.Time{}
	idle := func() (time.Duration, error) {
		last := humanAt
		if agentAt.After(last) {
			last = agentAt
		}
		return clk.t.Sub(last), nil
	}
	a := NewActivity(clk, idle)

	// 与真实流程一致：Acquire 在注入前先测一次，此后 humanLast 才有人类的基线。
	if d, err := a.HumanIdle(); err != nil || d != 0 {
		t.Fatalf("首次测量应以当前事件为基线: idle=%s err=%v", d, err)
	}

	clk.t = clk.t.Add(5 * time.Second)
	agentAt = clk.t
	a.MarkInjection()
	clk.t = clk.t.Add(100 * time.Millisecond)

	if d, err := a.HumanIdle(); err != nil || d < 5*time.Second {
		t.Fatalf("自己的注入不该让 Agent 等自己: idle=%s err=%v", d, err)
	}

	clk.t = clk.t.Add(2 * time.Second)
	humanAt = clk.t
	if d, _ := a.HumanIdle(); d != 0 {
		t.Fatalf("真人刚动过就该判定为活跃, 得到 %s", d)
	}
}

func TestAcquireHonoursContextCancel(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	y := newTestYielder(clk, true, YieldPolicy{NeedIdle: 3 * time.Second, MaxWait: time.Hour, Poll: time.Second}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// 假时钟不真的睡觉，取消在下一轮检查时生效
		cancel()
	}()
	if _, err := y.Acquire(ctx, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("断开连接时应停止等待: %v", err)
	}
}
