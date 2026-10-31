//go:build windows

package winocr

import (
	"errors"
	"image"
	"image/color"
	"testing"
)

// 本文件是不需要真 OCR 就能证的那几件判据本体。
//
// 为什么要单独一本：活体那本（ocr_live_test.go）只在开了 MOWEN_WINOCR_E2E_LIVE 的机器上跑，
// 而在它 skip 的机器上「go test」照样返回 0。下面这几条在任何 Windows 上都真跑，
// 拦的正是那些「链子接错但一个错都不报」的改法：颜色顺序、GUID 字节序、名字自检。

// TestToBGRAExchangesRedAndBlue 钉像素货币：Go 的 RGBA 进来，WinRT 的 Bgra8 出去。
//
// 这一枚判据的价值在于它拦到的东西没有别的症状：R 与 B 不调换，深色底上的浅字会变成
// 浅底上的深字，OCR 一个字都认不出，而整条链的 HRESULT 全是 0 —— 只有把已知颜色喂进去
// 再读回来才看得见。
func TestToBGRARewritesChannelOrder(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	src.SetNRGBA(0, 0, pureRed)  // 纯红
	src.SetNRGBA(1, 0, pureBlue) // 纯蓝
	out, w, h, err := toBGRA(src)
	if err != nil {
		t.Fatalf("toBGRA 失败：%v", err)
	}
	if w != 2 || h != 1 {
		t.Fatalf("尺寸读成 %dx%d，应为 2x1", w, h)
	}
	if len(out) != 8 {
		t.Fatalf("字节数 %d，应为 2 像素 × 4 通道", len(out))
	}
	if got := out[0:4]; got[0] != 0 || got[1] != 0 || got[2] != 255 || got[3] != 255 {
		t.Errorf("纯红出来是 %v，应为 [0 0 255 255]（B,G,R,A）—— R/B 没调换", got)
	}
	if got := out[4:8]; got[0] != 255 || got[1] != 0 || got[2] != 0 || got[3] != 255 {
		t.Errorf("纯蓝出来是 %v，应为 [255 0 0 255]（B,G,R,A）", got)
	}
}

// pureRed / pureBlue 是两枚已知颜色：调换与否只在这两枚上量得出来。
var (
	pureRed  = color.NRGBA{R: 255, A: 255}
	pureBlue = color.NRGBA{B: 255, A: 255}
)

// TestToBGRARejectsUslessInput 尺寸非法与 nil 图都要在进工位之前就被拒。
func TestToBGRARejectsUslessInput(t *testing.T) {
	if _, _, _, err := toBGRA(nil); err == nil {
		t.Error("nil 图像被当成可用输入")
	}
	if _, _, _, err := toBGRA(image.NewRGBA(image.Rect(0, 0, 0, 5))); err == nil {
		t.Error("零宽图像被放行，会造出一枚长度 0 的 Buffer")
	}
}

// TestGuidParsesByteOrder 钉 GUID 的字节序拆法。
//
// Data4 是「第 4 段 2 字节 + 第 5 段 6 字节」按大端十六进制逐字节切，抄错一位的表现是
// QI 永远失败而 HRESULT 只说「没有这个接口」，从现场根本回推不到这一行。
func TestGuidParsesByteOrder(t *testing.T) {
	g := guid("00000035-0000-0000-C000-000000000046")
	if g.Data1 != 0x00000035 || g.Data2 != 0 || g.Data3 != 0 {
		t.Fatalf("前三段拆错：%v", g)
	}
	want := [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}
	if g.Data4 != want {
		t.Errorf("Data4 = % X，应为 % X", g.Data4, want)
	}
	// 引擎静态接口那一枚是探针现问回来的（与 windows.media.ocr.h:682 同值），尾字节最容易被写反。
	if got := iidOcrEngineStatics.Data4; got != ([8]byte{0x99, 0x40, 0x69, 0x91, 0x20, 0xD4, 0x28, 0xA8}) {
		t.Errorf("IOcrEngineStatics 的 Data4 = % X，与头文件 9940-699120d428a8 不符", got)
	}
}

// TestGuidRejectsMalformedLiteral 段数或尾段长度不对必须当场 panic，不能静默给零值 GUID。
func TestGuidRejectsMalformedLiteral(t *testing.T) {
	for _, bad := range []string{"5BFFA85A-3384-3540-9940", "5BFFA85A-3384-3540-9940-699120D428A"} {
		if !panics(func() { guid(bad) }) {
			t.Errorf("非法字面量 %q 没有当场炸，零值 GUID 会被带到 QI 那一步", bad)
		}
	}
}

// panics 回报 f 是否抛出 panic。
func panics(f func()) (hit bool) {
	defer func() {
		if r := recover(); r != nil {
			hit = true
		}
	}()
	f()
	return false
}

// TestClassNameMismatchJudgement 名字自检的判定本体：空串放行、相符放行、不符必须是
// 带 errUnavailable 的错误（上层据此把它转成面板上读得懂的文案）。
func TestClassNameMismatchJudgement(t *testing.T) {
	if err := classNameMismatch("", "Windows.Media.Ocr.OcrEngine", "引擎对象"); err != nil {
		t.Errorf("系统不报名字时被当成了失败：%v", err)
	}
	if err := classNameMismatch("Windows.Media.Ocr.OcrEngine", "Windows.Media.Ocr.OcrEngine", "引擎对象"); err != nil {
		t.Errorf("名字相符却报错：%v", err)
	}
	err := classNameMismatch("Windows.Foundation.IReference`1<Double>", "Windows.Media.Ocr.OcrEngine", "引擎对象")
	if err == nil {
		t.Fatal("名字不符却放行了 —— 槽位错位会被带到下一环")
	}
	if !errors.Is(err, errUnavailable) {
		t.Errorf("错误没带 errUnavailable 标记，上层分不出「这台机器没有」与「调用写错」：%v", err)
	}
}

// TestZeroEngineIsNotSilentlyUsable 一枚没握手过的引擎句柄必须把调用变成错误，
// 而不是返回「识别成功、结果为空」——后者在桌面上长得和「图上没字」一模一样。
func TestZeroEngineIsNotSilentlyUsable(t *testing.T) {
	var e *Engine
	if e.Available() {
		t.Error("nil 句柄自称可用")
	}
	if _, err := (&Engine{}).Recognize(image.NewRGBA(image.Rect(0, 0, 1, 1))); err == nil {
		t.Error("未握手的句柄返回了无错误的空结果")
	}
}
