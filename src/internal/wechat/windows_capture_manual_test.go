//go:build windows

package wechat

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestCaptureStressRealMachine 真机截屏诊断：同一进程内连截 N 次，统计成功率并对比多种方案。
// 仅在设了 MOWEN_WECHAT_REALMACHINE=1 时运行（需本机开着微信桌面端），CI 默认跳过。
//
// 用法：
//
//	cd src && MOWEN_WECHAT_REALMACHINE=1 go test ./internal/wechat/ -run TestCaptureStressRealMachine -v -count=1
func TestCaptureStressRealMachine(t *testing.T) {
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
	W := int(rect.Right - rect.Left)
	H := int(rect.Bottom - rect.Top)
	fmt.Printf("[hwnd=%v] rect=(%d,%d)-(%d,%d) size=%dx%d\n", hwnd, rect.Left, rect.Top, rect.Right, rect.Bottom, W, H)

	// 方案 A：现有实现（PrintWindow flag2→mdc，GetDIBits 用屏幕 DC），连截 10 次。
	okA := 0
	for i := 0; i < 10; i++ {
		img, err := c.captureOnce(hwnd)
		if err != nil {
			fmt.Printf("  A#%d FAIL: %v\n", i+1, err)
		} else {
			okA++
			fmt.Printf("  A#%d ok %v\n", i+1, img.Bounds().Size())
		}
		time.Sleep(60 * time.Millisecond)
	}
	fmt.Printf("方案A（现有）成功率 %d/10\n", okA)

	// 方案 B：PrintWindow flag2→mdc，GetDIBits 用 mdc（保留位图选入）。
	okB := 0
	for i := 0; i < 5; i++ {
		img, err := captureVariantB(hwnd, W, H)
		if err != nil {
			fmt.Printf("  B#%d FAIL: %v\n", i+1, err)
		} else {
			okB++
			fmt.Printf("  B#%d ok %v\n", i+1, img.Bounds().Size())
		}
		time.Sleep(60 * time.Millisecond)
	}
	fmt.Printf("方案B（GetDIBits 用 mdc）成功率 %d/5\n", okB)

	// 方案 C：BitBlt 从窗口 DC（要求窗口可见未被完全遮挡）。
	okC := 0
	for i := 0; i < 5; i++ {
		img, err := captureVariantC(hwnd, W, H)
		if err != nil {
			fmt.Printf("  C#%d FAIL: %v\n", i+1, err)
		} else {
			okC++
			fmt.Printf("  C#%d ok %v\n", i+1, img.Bounds().Size())
		}
		time.Sleep(60 * time.Millisecond)
	}
	fmt.Printf("方案C（BitBlt 窗口DC）成功率 %d/5\n", okC)

	// 方案 D：BitBlt 从屏幕 DC 按窗口矩形拷贝。
	okD := 0
	for i := 0; i < 5; i++ {
		img, err := captureVariantD(hwnd, W, H)
		if err != nil {
			fmt.Printf("  D#%d FAIL: %v\n", i+1, err)
		} else {
			okD++
			fmt.Printf("  D#%d ok %v\n", i+1, img.Bounds().Size())
		}
		time.Sleep(60 * time.Millisecond)
	}
	fmt.Printf("方案D（BitBlt 屏幕DC）成功率 %d/5\n", okD)

	// 查窗口身份 + 方案 E：置前后再截，单独落盘便于肉眼比对是否拿到「微信聊天内容」。
	var cb [256]uint16
	user32.NewProc("GetClassNameW").Call(uintptr(hwnd), uintptr(unsafe.Pointer(&cb[0])), 256)
	var tb [256]uint16
	user32.NewProc("GetWindowTextW").Call(uintptr(hwnd), uintptr(unsafe.Pointer(&tb[0])), 256)
	fmt.Printf("窗口身份: class=%q title=%q\n", windows.UTF16ToString(cb[:]), windows.UTF16ToString(tb[:]))

	_ = c.activateWindow(hwnd)
	time.Sleep(500 * time.Millisecond)
	if img, err := c.captureOnce(hwnd); err != nil {
		fmt.Printf("方案E（置前后截屏）FAIL: %v\n", err)
	} else {
		fmt.Printf("方案E（置前后截屏）ok %v\n", img.Bounds().Size())
		if dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR"); dir != "" {
			if pf, err := os.Create(dir + string(os.PathSeparator) + "last-shot-fg.png"); err == nil {
				_ = png.Encode(pf, img)
				pf.Close()
			}
		}
	}

	// A/B 对照：先把微信压到底 z 序（模拟被弹窗遮挡），再抬到顶，各截一张。
	// HWND_BOTTOM=1, HWND_TOP=0, SWP_NOSIZE=1, SWP_NOMOVE=2, SWP_NOACTIVATE=0x10
	updateZ := func(insertAfter uintptr) {
		user32.NewProc("SetWindowPos").Call(uintptr(hwnd), insertAfter, 0, 0, 0, 0, 0x1|0x2|0x10)
	}
	dumpTo := func(name string, img image.Image) {
		dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR")
		if dir == "" {
			return
		}
		if pf, err := os.Create(dir + string(os.PathSeparator) + name); err == nil {
			_ = png.Encode(pf, img)
			pf.Close()
		}
	}

	updateZ(1) // HWND_BOTTOM：模拟被别的窗口遮挡
	time.Sleep(400 * time.Millisecond)
	if img, err := c.captureOnce(hwnd); err != nil {
		fmt.Printf("方案F0（被遮挡时截屏）FAIL: %v\n", err)
	} else {
		fmt.Printf("方案F0（被遮挡时截屏）ok %v\n", img.Bounds().Size())
		dumpTo("last-shot-occluded.png", img)
	}

	updateZ(0) // HWND_TOP：抬 z 序但不抢焦点
	time.Sleep(400 * time.Millisecond)
	if img, err := c.captureOnce(hwnd); err != nil {
		fmt.Printf("方案F1（抬 z 序不抢焦点）FAIL: %v\n", err)
	} else {
		fmt.Printf("方案F1（抬 z 序不抢焦点）ok %v\n", img.Bounds().Size())
		dumpTo("last-shot-ztop.png", img)
	}
}

// captureVariantB 与 captureOnce 相同，但 GetDIBits 用内存 DC（位图保持选入）。
func captureVariantB(hwnd windows.HWND, W, H int) (image.Image, error) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	gdi32 := windows.NewLazySystemDLL("gdi32.dll")
	hdc, _, _ := user32.NewProc("GetDC").Call(0)
	defer user32.NewProc("ReleaseDC").Call(0, hdc)
	mdc, _, _ := gdi32.NewProc("CreateCompatibleDC").Call(hdc)
	defer gdi32.NewProc("DeleteDC").Call(mdc)
	hbmp, _, _ := gdi32.NewProc("CreateCompatibleBitmap").Call(hdc, uintptr(W), uintptr(H))
	if hbmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap 失败")
	}
	defer gdi32.NewProc("DeleteObject").Call(hbmp)
	gdi32.NewProc("SelectObject").Call(mdc, hbmp)
	if r, _, _ := user32.NewProc("PrintWindow").Call(uintptr(hwnd), mdc, 2); r == 0 {
		return nil, fmt.Errorf("PrintWindow 失败")
	}
	return dibToRGBA(hdc, hbmp, W, H)
}

// captureVariantC 用 BitBlt 从窗口 DC 抓取。
func captureVariantC(hwnd windows.HWND, W, H int) (image.Image, error) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	gdi32 := windows.NewLazySystemDLL("gdi32.dll")
	screenDC, _, _ := user32.NewProc("GetDC").Call(0)
	defer user32.NewProc("ReleaseDC").Call(0, screenDC)
	wdc, _, _ := user32.NewProc("GetWindowDC").Call(uintptr(hwnd))
	if wdc == 0 {
		return nil, fmt.Errorf("GetWindowDC 失败")
	}
	defer user32.NewProc("ReleaseDC").Call(uintptr(hwnd), wdc)
	mdc, _, _ := gdi32.NewProc("CreateCompatibleDC").Call(screenDC)
	defer gdi32.NewProc("DeleteDC").Call(mdc)
	hbmp, _, _ := gdi32.NewProc("CreateCompatibleBitmap").Call(screenDC, uintptr(W), uintptr(H))
	if hbmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap 失败")
	}
	defer gdi32.NewProc("DeleteObject").Call(hbmp)
	gdi32.NewProc("SelectObject").Call(mdc, hbmp)
	// SRCCOPY = 0x00CC0020
	if r, _, _ := gdi32.NewProc("BitBlt").Call(mdc, 0, 0, uintptr(W), uintptr(H), wdc, 0, 0, 0x00CC0020); r == 0 {
		return nil, fmt.Errorf("BitBlt(窗口DC) 失败")
	}
	gdi32.NewProc("SelectObject").Call(mdc, 0)
	return dibToRGBA(screenDC, hbmp, W, H)
}

// captureVariantD 用 BitBlt 从屏幕 DC 按窗口矩形抓取。
func captureVariantD(hwnd windows.HWND, W, H int) (image.Image, error) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	gdi32 := windows.NewLazySystemDLL("gdi32.dll")
	var rect windows.Rect
	user32.NewProc("GetWindowRect").Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect)))
	screenDC, _, _ := user32.NewProc("GetDC").Call(0)
	defer user32.NewProc("ReleaseDC").Call(0, screenDC)
	mdc, _, _ := gdi32.NewProc("CreateCompatibleDC").Call(screenDC)
	defer gdi32.NewProc("DeleteDC").Call(mdc)
	hbmp, _, _ := gdi32.NewProc("CreateCompatibleBitmap").Call(screenDC, uintptr(W), uintptr(H))
	if hbmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap 失败")
	}
	defer gdi32.NewProc("DeleteObject").Call(hbmp)
	gdi32.NewProc("SelectObject").Call(mdc, hbmp)
	if r, _, _ := gdi32.NewProc("BitBlt").Call(mdc, 0, 0, uintptr(W), uintptr(H), screenDC, uintptr(rect.Left), uintptr(rect.Top), 0x00CC0020); r == 0 {
		return nil, fmt.Errorf("BitBlt(屏幕DC) 失败")
	}
	gdi32.NewProc("SelectObject").Call(mdc, 0)
	return dibToRGBA(screenDC, hbmp, W, H)
}

// TestUIATreeRealMachine 真机探测：微信（Qt）窗口是否暴露 UI Automation 树。
// 若可读到精确消息文本，就比「截屏+OCR」可靠得多（不受遮挡/字号/对比度影响）。
// 之所以用 Go 起脚本而不是手敲命令：hwnd 只有运行期才知道，脚本内容需要纯 ASCII 写入。
func TestUIATreeRealMachine(t *testing.T) {
	if os.Getenv("MOWEN_WECHAT_REALMACHINE") == "" {
		t.Skip("需要真机微信：设 MOWEN_WECHAT_REALMACHINE=1")
	}
	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	hwnd := c.findWeChatWindow()
	if hwnd == 0 {
		t.Fatalf("未找到微信主窗口")
	}
	tmp, err := os.MkdirTemp("", "wechat-uia")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	psPath := filepath.Join(tmp, "uia.ps1")
	script := `[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
$h = [IntPtr][int64]$args[0]
$root = [System.Windows.Automation.AutomationElement]::FromHandle($h)
if ($null -eq $root) { Write-Output "ROOT_NULL"; exit 1 }
Write-Output ("ROOT: " + $root.Current.ControlType.ProgrammaticName + " name=[" + $root.Current.Name + "]")
$walker = [System.Windows.Automation.TreeWalker]::ControlViewWalker
$script:count = 0
function Walk($el, $depth) {
  if ($null -eq $el) { return }
  if ($depth -gt 7) { return }
  if ($script:count -gt 300) { return }
  $script:count++
  $ct = "?"; $nm = ""; $aid = ""; $cls = ""
  try { $ct = $el.Current.ControlType.ProgrammaticName } catch {}
  try { $nm = $el.Current.Name } catch {}
  try { $aid = $el.Current.AutomationId } catch {}
  try { $cls = $el.Current.ClassName } catch {}
  Write-Output (("  " * $depth) + $ct + " id=[" + $aid + "] cls=[" + $cls + "] " + $nm)
  $child = $null
  try { $child = $walker.GetFirstChild($el) } catch {}
  while ($null -ne $child) {
    Walk $child ($depth + 1)
    try { $child = $walker.GetNextSibling($child) } catch { $child = $null }
  }
}
Walk $root 0
Write-Output ("TOTAL_NODES: " + $script:count)
`
	if err := os.WriteFile(psPath, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, serr bytes.Buffer
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", psPath,
		fmt.Sprintf("%d", hwnd))
	cmd.Stdout = &out
	cmd.Stderr = &serr
	if err := cmd.Run(); err != nil {
		fmt.Printf("uia exit err=%v, stderr=%s\n", err, serr.String())
	}
	fmt.Printf("── UIA 树 ──\n%s\n", out.String())
}

// TestDPIRealMachine 真机探测：进程 DPI 感知与窗口真实像素尺寸。
// 若进程 DPI-unaware 而系统缩放 >100%，GetWindowRect 会给「虚拟化（偏小）」坐标，
// 截出来的图等于被降采样，字号变小 → OCR 认不出。这是一条可能的根本原因。
func TestDPIRealMachine(t *testing.T) {
	if os.Getenv("MOWEN_WECHAT_REALMACHINE") == "" {
		t.Skip("需要真机微信：设 MOWEN_WECHAT_REALMACHINE=1")
	}
	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	hwnd := c.findWeChatWindow()
	if hwnd == 0 {
		t.Fatalf("未找到微信主窗口")
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	gdi32 := windows.NewLazySystemDLL("gdi32.dll")

	dpi, _, _ := user32.NewProc("GetDpiForWindow").Call(uintptr(hwnd))
	smCX, _, _ := user32.NewProc("GetSystemMetrics").Call(0)     // SM_CXSCREEN
	smCY, _, _ := user32.NewProc("GetSystemMetrics").Call(1)     // SM_CYSCREEN
	smFullX, _, _ := user32.NewProc("GetSystemMetrics").Call(78) // SM_CXVIRTUALSCREEN
	screenDC, _, _ := user32.NewProc("GetDC").Call(0)
	logPixelsX, _, _ := gdi32.NewProc("GetDeviceCaps").Call(screenDC, 88) // LOGPIXELSX
	logPixelsY, _, _ := gdi32.NewProc("GetDeviceCaps").Call(screenDC, 90) // LOGPIXELSY
	user32.NewProc("ReleaseDC").Call(0, screenDC)

	var rect windows.Rect
	user32.NewProc("GetWindowRect").Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect)))
	fmt.Printf("GetDpiForWindow=%v\n", dpi)
	fmt.Printf("GetSystemMetrics: CXSCREEN=%v CYSCREEN=%v CXVIRTUAL=%v\n", smCX, smCY, smFullX)
	fmt.Printf("GetDeviceCaps: LOGPIXELSX=%v LOGPIXELSY=%v\n", logPixelsX, logPixelsY)
	fmt.Printf("GetWindowRect=%v → %dx%d\n", rect, rect.Right-rect.Left, rect.Bottom-rect.Top)

	// 屏幕区域实拍对照：同一矩形从屏幕 DC BitBlt，看是否与 PrintWindow 尺寸/清晰度不同。
	if img, err := c.captureOnce(hwnd); err == nil {
		fmt.Printf("PrintWindow 截屏尺寸=%v\n", img.Bounds().Size())
	} else {
		fmt.Printf("PrintWindow 截屏失败: %v\n", err)
	}
	if img, err := captureVariantD(hwnd, int(rect.Right-rect.Left), int(rect.Bottom-rect.Top)); err == nil {
		fmt.Printf("屏幕 BitBlt 截屏尺寸=%v\n", img.Bounds().Size())
		if dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR"); dir != "" {
			dumpPNG(dir, "dpi-screen-bitblt.png", img)
		}
	} else {
		fmt.Printf("屏幕 BitBlt 截屏失败: %v\n", err)
	}
}

// TestOCRLineAnchorRealMachine 真机验证「文本行锚定」：自己按暗像素做行投影切出每行文本，
// 再逐行放大+二值化交给 OCR（单行大图是 OCR 的最佳输入，远比整图版面分析稳）。
func TestOCRLineAnchorRealMachine(t *testing.T) {
	if os.Getenv("MOWEN_WECHAT_REALMACHINE") == "" {
		t.Skip("需要真机微信：设 MOWEN_WECHAT_REALMACHINE=1")
	}
	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	hwnd := c.findWeChatWindow()
	if hwnd == 0 {
		t.Fatalf("未找到微信主窗口")
	}
	chat, err := c.captureChatArea(hwnd)
	if err != nil {
		t.Fatalf("截屏+裁剪失败: %v", err)
	}
	dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR")

	bands := textLineBands(chat, 140, 2)
	fmt.Printf("裁剪图=%v 检出文本行=%d\n", chat.Bounds().Size(), len(bands))
	w := chat.Bounds().Dx()
	for i, bd := range bands {
		left := float64(bd.Min.X) / float64(w)
		right := float64(bd.Max.X) / float64(w)
		// 逐行：外扩 2px → 4 倍双线性 → 全局二值化 @140
		line := cropImage(chat, image.Rect(bd.Min.X-2, bd.Min.Y-2, bd.Max.X+2, bd.Max.Y+2))
		up := binarize(scaleBilinear(line, 4), 140)
		lines, oerr := c.ocrLines(up)
		text := ""
		if len(lines) > 0 {
			text = lines[0].Text
		}
		fmt.Printf("  行#%02d L=%.3f R=%.3f h=%d  → OCR=%q (err=%v)\n", i, left, right, bd.Dy(), text, oerr)
		if dir != "" {
			if pf, e := os.Create(filepath.Join(dir, fmt.Sprintf("line-%02d.png", i))); e == nil {
				_ = png.Encode(pf, up)
				pf.Close()
			}
		}
	}
}

// textLineBands 按「暗像素行投影」切出文本行矩形（darkThresh 判定暗像素，gap 允许的行空隙）。
// 返回的矩形 x 范围取该行暗像素的左右边界。
func textLineBands(img image.Image, darkThresh, gap int) []image.Rectangle {
	b := img.Bounds()
	darkCount := make([]int, b.Dy())
	minX := make([]int, b.Dy())
	maxX := make([]int, b.Dy())
	for y := 0; y < b.Dy(); y++ {
		minX[y], maxX[y] = -1, -1
		for x := 0; x < b.Dx(); x++ {
			if luma(img, x, y) < darkThresh {
				darkCount[y]++
				if minX[y] < 0 {
					minX[y] = x
				}
				maxX[y] = x
			}
		}
	}
	var out []image.Rectangle
	y := 0
	for y < b.Dy() {
		if darkCount[y] == 0 {
			y++
			continue
		}
		start := y
		lastDark := y
		for y < b.Dy() && y-lastDark <= gap {
			if darkCount[y] > 0 {
				lastDark = y
			}
			y++
		}
		end := lastDark + 1
		x0, x1 := -1, -1
		for yy := start; yy < end; yy++ {
			if minX[yy] >= 0 && (x0 < 0 || minX[yy] < x0) {
				x0 = minX[yy]
			}
			if maxX[yy] > x1 {
				x1 = maxX[yy]
			}
		}
		if x0 >= 0 && x1 > x0 {
			out = append(out, image.Rect(x0, start, x1+1, end))
		}
	}
	return out
}

// TestCaptureOcclusionCompare 真机对照：裸截 vs 置前后截，逐像素比对是否相同。
// 用于判定 PrintWindow 结果是否受遮挡/z 序影响。需 MOWEN_WECHAT_REALMACHINE=1。
func TestCaptureOcclusionCompare(t *testing.T) {
	if os.Getenv("MOWEN_WECHAT_REALMACHINE") == "" {
		t.Skip("需要真机微信：设 MOWEN_WECHAT_REALMACHINE=1")
	}
	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	hwnd := c.findWeChatWindow()
	if hwnd == 0 {
		t.Fatalf("未找到微信主窗口")
	}
	dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR")

	// 先把 mowen 主窗口（Electron: 类名 Chrome_WidgetWin_1 / 标题含「工作助手」）置前，制造遮挡。
	user32 := windows.NewLazySystemDLL("user32.dll")
	enum := user32.NewProc("EnumWindows")
	getName := user32.NewProc("GetClassNameW")
	getTitle := user32.NewProc("GetWindowTextW")
	isVis := user32.NewProc("IsWindowVisible")
	var appHwnd windows.HWND
	cb := func(h windows.HWND, l uintptr) uintptr {
		if h == hwnd {
			return 1
		}
		if r, _, _ := isVis.Call(uintptr(h)); r == 0 {
			return 1
		}
		var cb2 [256]uint16
		getName.Call(uintptr(h), uintptr(unsafe.Pointer(&cb2[0])), 256)
		var tb [256]uint16
		getTitle.Call(uintptr(h), uintptr(unsafe.Pointer(&tb[0])), 256)
		title := windows.UTF16ToString(tb[:])
		cls := windows.UTF16ToString(cb2[:])
		if strings.Contains(title, "工作助手") || (appHwnd == 0 && strings.HasPrefix(cls, "Chrome_WidgetWin")) {
			appHwnd = h
		}
		return 1
	}
	enum.Call(windows.NewCallback(cb), 0)
	fmt.Printf("app window hwnd=%v\n", appHwnd)
	if appHwnd != 0 {
		user32.NewProc("SetForegroundWindow").Call(uintptr(appHwnd))
		time.Sleep(600 * time.Millisecond)
	}

	imgRaw, err := c.captureOnce(hwnd)
	if err != nil {
		t.Fatalf("裸截失败: %v", err)
	}
	_ = c.activateWindow(hwnd)
	time.Sleep(600 * time.Millisecond)
	imgFg, err := c.captureOnce(hwnd)
	if err != nil {
		t.Fatalf("置前截失败: %v", err)
	}
	dumpPNG(dir, "cmp-raw.png", imgRaw)
	dumpPNG(dir, "cmp-fg.png", imgFg)

	a := imgRaw.(*image.RGBA)
	b := imgFg.(*image.RGBA)
	if len(a.Pix) != len(b.Pix) {
		fmt.Printf("尺寸不同 %v vs %v\n", a.Bounds().Size(), b.Bounds().Size())
		return
	}
	diff := 0
	for i := 0; i < len(a.Pix); i += 4 {
		if a.Pix[i] != b.Pix[i] || a.Pix[i+1] != b.Pix[i+1] || a.Pix[i+2] != b.Pix[i+2] {
			diff++
		}
	}
	fmt.Printf("像素差异数=%d / %d (%.2f%%)\n", diff, len(a.Pix)/4, float64(diff)*100/float64(len(a.Pix)/4))
}

func dumpPNG(dir, name string, img image.Image) {
	if dir == "" {
		return
	}
	if pf, err := os.Create(dir + string(os.PathSeparator) + name); err == nil {
		_ = png.Encode(pf, img)
		pf.Close()
	}
}

// TestOCRRegionRealMachine 真机验证「聊天区过滤 + 对方气泡选取」：打印每行坐标与最终结果。
// 需 MOWEN_WECHAT_REALMACHINE=1，且本机微信已打开某个 1:1 会话。
func TestOCRRegionRealMachine(t *testing.T) {
	if os.Getenv("MOWEN_WECHAT_REALMACHINE") == "" {
		t.Skip("需要真机微信：设 MOWEN_WECHAT_REALMACHINE=1")
	}
	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	hwnd := c.findWeChatWindow()
	if hwnd == 0 {
		t.Fatalf("未找到微信主窗口")
	}
	img, err := c.captureChatArea(hwnd)
	if err != nil {
		t.Fatalf("截屏+裁剪失败: %v", err)
	}
	// 与生产同一通道：双线性放大 3x + 自适应二值化（见 ReadNew 注释里的实测对照）
	lines, err := c.ocrLines(adaptiveBinarizeGray(asRGBA(img), ocrUpscale, ocrAdaptiveWindow, ocrAdaptiveC))
	if err != nil {
		t.Fatalf("OCR 失败: %v", err)
	}
	// 走生产同款判据：先按气泡底色标归属，再挑客户消息。
	markBubbleOwner(lines, img)
	fmt.Printf("聊天区裁剪图尺寸=%v 行数=%d\n", img.Bounds().Size(), len(lines))
	for i, l := range lines {
		mark := "  "
		if l.Ours {
			mark = "我方"
		}
		if !l.Ours && l.Left < incomingLeftRatio && !isNoiseLine(l.Text) {
			mark = "对方"
		}
		fmt.Printf("  [%s] #%02d L=%.3f T=%.3f R=%.3f B=%.3f %q\n", mark, i, l.Left, l.Top, l.Right, l.Bottom, l.Text)
	}
	text, top := pickCustomerMessage(lines)
	label := timeLabelAbove(lines, top)
	fmt.Printf(">>> 选中客户消息 = %q (top=%.3f 就近时间标签=%q) 去重键=%q 我方回读过滤=%v\n",
		text, top, label, label+"\x00"+text, text != "" && c.isOurOwnText(text))
}

// TestOCRVariantsRealMachine 真机对照：同一张聊天区裁剪图在不同预处理下的 OCR 结果。
// 用于定位「整窗能认出侧栏、却认不出聊天气泡」的原因（放大/灰度/二值化）。
func TestOCRVariantsRealMachine(t *testing.T) {
	if os.Getenv("MOWEN_WECHAT_REALMACHINE") == "" {
		t.Skip("需要真机微信：设 MOWEN_WECHAT_REALMACHINE=1")
	}
	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	hwnd := c.findWeChatWindow()
	if hwnd == 0 {
		t.Fatalf("未找到微信主窗口")
	}
	full, err := c.captureHWND(hwnd)
	if err != nil {
		t.Fatalf("截屏失败: %v", err)
	}
	chat, err := c.captureChatArea(hwnd)
	if err != nil {
		t.Fatalf("裁剪失败: %v", err)
	}

	run := func(name string, img image.Image) {
		lines, err := c.ocrLines(img)
		fmt.Printf("[%s] size=%v lines=%d err=%v\n", name, img.Bounds().Size(), len(lines), err)
		for _, l := range lines {
			fmt.Printf("    L=%.3f T=%.3f %q\n", l.Left, l.Top, l.Text)
		}
	}
	printLumaStats(chat, "聊天区裁剪图")
	if dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR"); dir != "" {
		dumpPNG(dir, "dbg-crop.png", chat)
		dumpPNG(dir, "dbg-bin160-3x.png", binarize(scaleBilinear(chat, 3), 160))
		dumpPNG(dir, "dbg-nn3x.png", scaleImage(chat, 3))
		dumpPNG(dir, "dbg-bilin3x.png", scaleBilinear(chat, 3))
	}
	run("整窗(对照)", full)
	run("裁剪原图", chat)
	run("裁剪放大3x最近邻", scaleImage(chat, 3))
	run("裁剪双线性3x", scaleBilinear(chat, 3))
	run("裁剪双线性3x+全局@160", binarize(scaleBilinear(chat, 3), 160))
	run("裁剪双线性3x+自适应w31c10", adaptiveBinarize(scaleBilinear(chat, 3), 31, 10))
	run("裁剪双线性3x+自适应w51c12", adaptiveBinarize(scaleBilinear(chat, 3), 51, 12))
	run("裁剪双线性2x+自适应w21c8", adaptiveBinarize(scaleBilinear(chat, 2), 21, 8))
	run("裁剪双线性4x+自适应w41c10", adaptiveBinarize(scaleBilinear(chat, 4), 41, 10))
	run("裁剪双线性5x+自适应w51c10", adaptiveBinarize(scaleBilinear(chat, 5), 51, 10))
}

// printLumaStats 打印亮度分布，用于判断 OCR 失败是「对比度不足」还是「字太小」。
func printLumaStats(img image.Image, name string) {
	var hist [8]int
	minV, maxV := 255, 0
	b := img.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			v := luma(img, x, y)
			hist[v/32]++
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
	}
	fmt.Printf("[%s] 亮度 min=%d max=%d 直方图(每32一档)=%v\n", name, minV, maxV, hist)
}

func luma(img image.Image, x, y int) int {
	r, g, bl, _ := img.At(x, y).RGBA()
	return int((299*r + 587*g + 114*bl) / 1000 >> 8)
}

// scaleBilinear 双线性放大（平滑边缘，比最近邻更利于 OCR）。
func scaleBilinear(src image.Image, n int) image.Image {
	b := src.Bounds()
	w, h := b.Dx()*n, b.Dy()*n
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := float64(y) / float64(n)
		y0 := int(sy)
		fy := sy - float64(y0)
		if y0 >= b.Dy()-1 {
			y0, fy = b.Dy()-2, 1
		}
		for x := 0; x < w; x++ {
			sx := float64(x) / float64(n)
			x0 := int(sx)
			fx := sx - float64(x0)
			if x0 >= b.Dx()-1 {
				x0, fx = b.Dx()-2, 1
			}
			p00 := luma(src, x0, y0)
			p10 := luma(src, x0+1, y0)
			p01 := luma(src, x0, y0+1)
			p11 := luma(src, x0+1, y0+1)
			top := float64(p00)*(1-fx) + float64(p10)*fx
			bot := float64(p01)*(1-fx) + float64(p11)*fx
			v := uint8(top*(1-fy) + bot*fy)
			dst.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return dst
}

// adaptiveBinarize 局部均值自适应二值化（窗口 window，偏置 c）：每个像素与「邻域均值 - c」
// 比较。比全局阈值稳——气泡底色与页面底色不同，全局阈值会把其中一侧的文字一起吃掉。
func adaptiveBinarize(src image.Image, window, c int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	// 积分图求邻域和
	integral := make([]int64, (w+1)*(h+1))
	at := func(x, y int) int64 { return integral[y*(w+1)+x] }
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			integral[(y+1)*(w+1)+(x+1)] = at(x, y+1) + at(x+1, y) - at(x, y) + int64(luma(src, x, y))
		}
	}
	half := window / 2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		y0, y1 := maxInt(0, y-half), minInt(h, y+half+1)
		for x := 0; x < w; x++ {
			x0, x1 := maxInt(0, x-half), minInt(w, x+half+1)
			sum := at(x1, y1) - at(x0, y1) - at(x1, y0) + at(x0, y0)
			area := int64((x1 - x0) * (y1 - y0))
			mean := sum / area
			if int64(luma(src, x, y)) < mean-int64(c) {
				dst.Set(x, y, color.RGBA{0, 0, 0, 255})
			} else {
				dst.Set(x, y, color.RGBA{255, 255, 255, 255})
			}
		}
	}
	return dst
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// contrastStretch 按分位数做对比度拉伸（保留灰阶，不做硬二值）。
func contrastStretch(src image.Image, upscale int) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx()*upscale, b.Dy()*upscale))
	lo, hi := uint32(255), uint32(0)
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bb, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			v := uint32((299*r + 587*g + 114*bb) / 1000 >> 8)
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	if hi <= lo {
		hi = lo + 1
	}
	for y := 0; y < dst.Bounds().Dy(); y++ {
		for x := 0; x < dst.Bounds().Dx(); x++ {
			r, g, bb, _ := src.At(b.Min.X+x/upscale, b.Min.Y+y/upscale).RGBA()
			v := uint32((299*r + 587*g + 114*bb) / 1000 >> 8)
			if v < lo {
				v = lo
			}
			if v > hi {
				v = hi
			}
			n := uint8((v - lo) * 255 / (hi - lo))
			dst.Set(x, y, color.RGBA{n, n, n, 255})
		}
	}
	return dst
}

// scaleImage 最近邻放大（整数倍），提升小字号的 OCR 命中率。
func scaleImage(src image.Image, n int) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx()*n, b.Dy()*n))
	for y := 0; y < dst.Bounds().Dy(); y++ {
		for x := 0; x < dst.Bounds().Dx(); x++ {
			dst.Set(x, y, src.At(b.Min.X+x/n, b.Min.Y+y/n))
		}
	}
	return dst
}

// binarize 按亮度阈值二值化（黑字白底）。
func binarize(src image.Image, threshold uint32) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bb, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			v := (299*r + 587*g + 114*bb) / 1000 >> 8
			if v < threshold {
				dst.Set(x, y, color.RGBA{0, 0, 0, 255})
			} else {
				dst.Set(x, y, color.RGBA{255, 255, 255, 255})
			}
		}
	}
	return dst
}
