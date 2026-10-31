package engine

import (
	"image"
	"strings"
	"testing"
)

// TestV6TierNeverSilentlyBecomesAnotherModel 钉「选了 v6 档就只跑 v6 那一本，起不来就报错」。
//
// 这一条拦的是三种静默，每一种在界面上都看不出来：
//  1. 工厂里那一行 case 被删或写错串 ⇒ 落到 default，悄悄回到 local 那条链
//     （本地 v4 → BYOK → 桩）：面板上写 PP-OCRv6，干活的仍是 v4，而两本的阈值与外扩系数不同，
//     连「检出的框长什么样」都跟着变；
//  2. 那一本的模型不在盘上 ⇒ 降级到 v4 或远程兜底：用户换档就是为了换模型，降级会让
//     「切了档」与「没切」的结果一模一样；
//  3. 非 cgo 构建（onnx 子包的 init 压根没跑）⇒ 当成「没这一档」按 local 处理。
//
// 判据只认引擎自报的名字：合法出口只有两个——v6 那一本自己的名字，或 misconfigured
// （它会把「缺了哪几个文件、在哪个目录」原话带回来）。local 那条链的三个名字
// （paddle-ocr-onnx / byok-vision / stub）都与 v6 的前缀互斥，所以三种静默一并拦住。
func TestV6TierNeverSilentlyBecomesAnotherModel(t *testing.T) {
	e := NewOcrEngineFor(OcrSelection{Kind: OcrTierV6})
	if e == nil {
		t.Fatal("v6 档返回 nil 引擎")
	}
	name := e.Name()
	if !strings.HasPrefix(name, "paddle-ocr-v6") && name != "misconfigured" {
		t.Fatalf("选 v6 档拿到的引擎自报 %q —— 换档没生效，实际走的是 local 那条链上的别家", name)
	}
	if name == "misconfigured" {
		// 不可用必须是错误，不能是「识别成功、零个字」：后者会被桌面感知读成「这张图上没文字」，
		// 然后照着空画面往下决策。
		_, err := e.Recognize(image.NewRGBA(image.Rect(0, 0, 10, 10)))
		if err == nil {
			t.Fatal("v6 档的引擎不可用，Recognize 却返回了无错误的空结果")
		}
		// 原因里必须点名是哪一档：这一条拦「三条出口合成一条空话」——非 cgo 构建那一条的文案
		// 是现算的（"本次构建没有登记 %s 档的引擎…"），一旦有人把 !ok 那一支并进 e==nil 那一支，
		// 带出去的就是构造期缓存的空原因，用户看到的是一句「OCR 引擎未正确配置：」后面什么都没有。
		if !strings.Contains(err.Error(), OcrTierV6) {
			t.Errorf("v6 档的报错原话是 %q，里头没点名是哪一档 —— 文案得说清「缺了哪一本、为什么」", err.Error())
		}
		if e.Available() {
			t.Error("名字是 misconfigured 却报 Available()=true —— 两个读数在互相打脸")
		}
	}
}
