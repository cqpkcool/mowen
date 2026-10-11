//go:build windows

package wechat

import (
	"fmt"
	"image"
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestSendProbeRealMachine 真机验证发送链路的前半段：置前 → 点击输入框 → 粘贴，**不按 Enter**。
//
// 为什么做成「不回车」的探针：发送链路（坐标/焦点/剪贴板）是最容易静默失效的一环，
// 但直接往客户会话里发一条测试消息是不可接受的。这里把文本粘进输入框、用 OCR 确认
// 真的落进去了，再 Ctrl+A/Delete 清空，既能反复调参又不污染会话。
// 后半段（Enter + 终验）由 Send 自己走，真跑一次即可。
//
// 用法：MOWEN_WECHAT_REALMACHINE=1 MOWEN_WECHAT_SHOT_DIR=<目录> go test -run TestSendProbeRealMachine -v ./internal/wechat/
func TestSendProbeRealMachine(t *testing.T) {
	if os.Getenv("MOWEN_WECHAT_REALMACHINE") == "" {
		t.Skip("需要真机微信：设 MOWEN_WECHAT_REALMACHINE=1")
	}
	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	hwnd := c.findWeChatWindow()
	if hwnd == 0 {
		t.Fatalf("未找到微信主窗口")
	}
	user32 := windows.NewLazySystemDLL("user32.dll")

	var rect windows.Rect
	user32.NewProc("GetWindowRect").Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect)))
	if ok, why := desktopSessionUsable(); !ok {
		t.Fatalf("桌面会话不可交互，后续键盘鼠标注入都不会生效: %s", why)
	}
	fmt.Printf("窗口 rect=%v 逻辑尺寸=%dx%d dpiScale=%.2f\n", rect,
		rect.Right-rect.Left, rect.Bottom-rect.Top, dpiScaleOf(hwnd, user32))

	if err := c.activateWindow(hwnd); err != nil {
		t.Fatalf("置前失败: %v", err)
	}
	fmt.Printf("[1] 置前 OK（已回读 GetForegroundWindow 确认）\n")

	if err := c.clickInputArea(hwnd); err != nil {
		t.Fatalf("点击输入框失败: %v", err)
	}
	ok, why := c.focusIsInside(hwnd)
	fmt.Printf("[2] 焦点校验=%v (%s)\n", ok, why)
	if !ok {
		t.Fatalf("点击输入框后焦点不在微信内（%s）——若坐标算错，Ctrl+V 会粘进别的窗口", why)
	}

	probe := "发送链路自检ABC123"
	before, err := c.captureHWND(hwnd)
	if err != nil {
		t.Fatalf("基线截图失败: %v", err)
	}
	if err := c.setClipboard(probe); err != nil {
		t.Fatalf("写剪贴板失败: %v", err)
	}
	time.Sleep(sendPasteDelay)
	c.tapKey(windows.VK_CONTROL, 'V')
	time.Sleep(sendSettleDelay)
	after, err := c.captureHWND(hwnd)
	if err != nil {
		t.Fatalf("粘贴后截图失败: %v", err)
	}
	fmt.Printf("[3] 粘贴后像素变化=%d（判据：> 自噪声+%d）\n", pixelsChanged(before, after), sendMinChangedPixels)

	// 输入框在聊天区裁剪下界之下，单独裁底部再 OCR。
	bottom := cropImage(after, image.Rect(after.Bounds().Min.X,
		after.Bounds().Min.Y+int(float64(after.Bounds().Dy())*chatAreaBottomRatio),
		after.Bounds().Max.X, after.Bounds().Max.Y))
	lines, ocrErr := c.ocrLines(adaptiveBinarizeGray(asRGBA(bottom), ocrUpscale, ocrAdaptiveWindow, ocrAdaptiveC))
	all := ""
	for _, l := range lines {
		all += l.Text
	}
	fmt.Printf("[4] 输入框 OCR 行数=%d err=%v 全文=%q 含自检串=%v\n",
		len(lines), ocrErr, all, strings.Contains(stripAllSpace(all), stripAllSpace(probe)))
	if dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR"); dir != "" {
		dumpPNG(dir, "sendprobe-after-paste.png", after)
	}

	// 清空，不留残留。
	c.tapKey(windows.VK_CONTROL, 'A')
	time.Sleep(80 * time.Millisecond)
	c.tapKey(0, windows.VK_DELETE)
	time.Sleep(300 * time.Millisecond)
	if cleaned, err := c.captureHWND(hwnd); err == nil {
		cb := cropImage(cleaned, image.Rect(cleaned.Bounds().Min.X,
			cleaned.Bounds().Min.Y+int(float64(cleaned.Bounds().Dy())*chatAreaBottomRatio),
			cleaned.Bounds().Max.X, cleaned.Bounds().Max.Y))
		cl, _ := c.ocrLines(adaptiveBinarizeGray(asRGBA(cb), ocrUpscale, ocrAdaptiveWindow, ocrAdaptiveC))
		allc := ""
		for _, l := range cl {
			allc += l.Text
		}
		fmt.Printf("[5] 清空后输入框 OCR=%q 残留=%v\n", allc, strings.Contains(stripAllSpace(allc), stripAllSpace(probe)))
	}
}
