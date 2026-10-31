package engine

import (
	"image"
	"runtime"
	"strings"
	"testing"
)

// TestWindowsTierNeverSilentlyBecomesLocal 钉「选了 windows 档就跑系统 OCR，跑不了就报错」。
//
// 这一条拦的是两种静默：
//  1. NewOcrEngineFor 里那一行 case 被删或写错串 ⇒ 落到 default，悄悄回到本地那一条链，
//     面板上显示的是「系统自带」，干活的却是 PP-OCRv4，用户与模型都看不见；
//  2. 引擎不可用时 Recognize 返回「无错误的空结果」⇒ 桌面感知会把「这台机器没配好」
//     读成「这张图上没有字」，然后照着空画面往下决策。
//
// 判据只认引擎自报名字，不去构造本地那一只（构造它会加载几 GB 模型，测试就跑不动了）：
// 本地链的名字是 stub / byok-vision / *-onnx 这一族，与 windows 分支的两种合法出口互斥。
func TestWindowsTierNeverSilentlyBecomesLocal(t *testing.T) {
	e := NewOcrEngineFor(OcrSelection{Kind: "windows"})
	if e == nil {
		t.Fatal("windows 档返回 nil 引擎")
	}
	name := e.Name()
	if !strings.HasPrefix(name, "windows") && name != "misconfigured" {
		t.Fatalf("选 windows 档拿到的引擎自报 %q —— 换档没生效，实际走的是别的那条链", name)
	}
	if e.Available() {
		// 本机真的起了系统 OCR：平台理由那一半判据在这台机器上不适用，但名字必须带语言后缀。
		if !strings.HasPrefix(name, "windows/") {
			t.Errorf("可用的系统 OCR 引擎名字没带语言后缀：%q（面板与工具输出靠它交代真的走了哪一只）", name)
		}
	} else if runtime.GOOS != "windows" {
		_, err := e.Recognize(image.NewRGBA(image.Rect(0, 0, 10, 10)))
		if err == nil {
			t.Fatal("不可用的引擎返回了无错误的空结果")
		}
		// 报错必须点名平台，否则用户看不出「该换档」还是「图上是空的」。
		if !strings.Contains(err.Error(), "Windows") {
			t.Errorf("非 Windows 平台的报错没点名平台：%v", err)
		}
	}
	// 无论可用与否，一张不存在的图像都必须是错误，不能是「识别成功、零个字」。
	if _, err := e.Recognize(nil); err == nil {
		t.Error("Recognize(nil) 返回了无错误的空结果 —— 调用方会把「链子坏了」读成「图上没字」")
	}
}
