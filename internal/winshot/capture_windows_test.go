//go:build windows

package winshot

import (
	"image"
	"testing"
)

// Capture 只会走第一条成功的路径，所以这里把两条路径分别直接调一遍：
// 一条是内存回读的 DIB section，一条是 GetDIBits 的兼容位图。任一条坏了
// （选位图/翻转行/GetDIBits 前置 deselect），在这台机器上就该被抓住。
func TestCapturePathsAgree(t *testing.T) {
	st := State()
	if !st.Interactive {
		t.Skipf("输入桌面是 %q（锁屏/UAC/服务会话），抓不到真画面", st.InputDesktop)
	}
	MakeProcessDPIAware()
	full := VirtualBounds()
	if full.W < 480 || full.H < 320 {
		t.Skipf("虚拟屏幕 %dx%d 比测试区域还小", full.W, full.H)
	}
	r := Rect{X: full.X, Y: full.Y, W: 480, H: 320}

	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		t.Fatal("GetDC(NULL) 失败")
	}
	defer procReleaseDC.Call(0, hdc)
	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	if memDC == 0 {
		t.Fatal("CreateCompatibleDC 失败")
	}
	defer procDeleteDC.Call(memDC)

	dib, err := captureDIBSection(memDC, hdc, r)
	if err != nil {
		t.Fatalf("captureDIBSection: %v", err)
	}
	ddb, err := captureDDB(memDC, hdc, r)
	if err != nil {
		t.Fatalf("captureDDB: %v", err)
	}

	if diff := meanAbsDiff(dib, ddb); diff > 6.0 {
		t.Errorf("两条抓图路径差得太远（平均通道差 %.2f），有一路颜色通道或行序错了", diff)
	}
	if _, err := Capture(r); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if p := LastCapturePath(); p != "dib_section" && p != "compat_bitmap" {
		t.Errorf("LastCapturePath = %q，期望 dib_section 或 compat_bitmap", p)
	}
}

func meanAbsDiff(a, b *image.RGBA) float64 {
	if !a.Rect.Eq(b.Rect) {
		return 255
	}
	var total int64
	n := 0
	for y := a.Rect.Min.Y; y < a.Rect.Max.Y; y += 2 {
		for x := a.Rect.Min.X; x < a.Rect.Max.X; x += 2 {
			pa, pb := a.PixOffset(x, y), b.PixOffset(x, y)
			for c := 0; c < 3; c++ {
				d := int(a.Pix[pa+c]) - int(b.Pix[pb+c])
				if d < 0 {
					d = -d
				}
				total += int64(d)
			}
			n += 3
		}
	}
	if n == 0 {
		return 255
	}
	return float64(total) / float64(n)
}
