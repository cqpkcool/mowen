//go:build windows

package tray

import (
	"github.com/mowen/mowen-go/src/internal/brandmark"
	"image"
	"image/color"
	"testing"
)

// TestNewHIconProducesARealIcon 走一遍「像素 → DIB → HICON」的全程，但不挂到 shell。
//
// 这一串全是 GDI 句柄活：错一步的表现不是 panic 而是**句柄为 0**，
// 于是 Shell_NotifyIcon 拿着一枚空图标，任务栏上什么也没有 —— 没有任何报错可看。
func TestNewHIconProducesARealIcon(t *testing.T) {
	size := trayIconSize()
	if size <= 0 {
		t.Fatalf("SM_CXSMICON 给了 %d，托盘没有可用尺寸", size)
	}
	for _, alert := range []bool{false, true} {
		h, err := newHIcon(brandmark.Render(size, alert))
		if err != nil {
			t.Fatalf("alert=%v 时造图标失败: %v", alert, err)
		}
		if h == 0 {
			t.Fatalf("alert=%v 时拿到了空句柄：shell 会画出一片空白", alert)
		}
		if !destroyIcon(h) {
			t.Error("DestroyIcon 失败（句柄泄漏，托盘重启几次就攒出一堆 GDI 对象）")
		}
	}
}

func TestNewHIconRejectsNonSquare(t *testing.T) {
	if _, err := newHIcon(image.NewNRGBA(image.Rect(0, 0, 0, 0))); err == nil {
		t.Error("0×0 位图也「成功」了：这正是图标位置一片空白的那类失败")
	}
	if _, err := newHIcon(image.NewNRGBA(image.Rect(0, 0, 8, 4))); err == nil {
		t.Error("非正方形也放行了：ICONINFO 的 Cx/Cy 只取了宽，结果是图标被拉变形")
	}
}

// TestWritePremultipliedBGRA 钉住字节序与预乘。
//
// 这两条错了都不会报错，只会让图标颜色不对：按 R,G,B,A 写得到一枚橙红色的 M，
// 不预乘则半透明的羽化边发白。而颜色对不对，只有真机上看得到 —— 所以判据放在字节上。
func TestWritePremultipliedBGRA(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 128, B: 0, A: 128})
	img.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 0, B: 255, A: 255})
	buf := make([]byte, 2*4)
	writePremultipliedBGRA(img, buf)

	if got := buf[0:4]; got[0] != 0 || got[1] != 64 || got[2] != 128 || got[3] != 128 {
		t.Errorf("半透明像素 [255,128,0,128] 应写成 BGRA 预乘 [0,64,128,128]，实际 %v", got)
	}
	// 纯蓝：B 通道必须落在**第一个字节**。写反成 RGB 时这里会是 [0,0,255,255]，
	// 而在任务栏上看到的就是「M 变成橙色」，谁也不会想到是字节序。
	if got := buf[4:8]; got[0] != 255 || got[1] != 0 || got[2] != 0 || got[3] != 255 {
		t.Errorf("纯蓝不透明像素应写成 [255,0,0,255]（B,G,R,A），实际 %v —— 通道序写反了", got)
	}
}
