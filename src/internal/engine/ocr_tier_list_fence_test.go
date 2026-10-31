package engine

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
)

// TestOcrEngineTierListRoutesSomewhere 钉「面板清单上的每一档，工厂都真的认得」。
//
// 这一条拦的是清单与工厂各自长大：config 的 ai.ocr.engine 是面板与落盘白名单的唯一出处，
// 而 NewOcrEngineFor 那一串 case 住在本包。有人加一档只改了一处时，症状是「面板上能选、
// 落库也成功、跑起来仍是 local」（default 那一条分支就是它的藏身处），三处 OCR 出口
// 一个错都不报。所以这里**现读那张表**再逐档问工厂，不在本文件里抄第二份清单。
//
// 判据是「不许与 local 那条链同名」，不是「必须等于某个具体名字」：本包测试的二进制里
// 没有对 onnx 子包的空白导入，所以点名档一律是 misconfigured（没登记），而 local 取决于
// 这台机器有没有模型。钉死名字会把运气当合同；同名才是那条真刀的落点。
func TestOcrEngineTierListRoutesSomewhere(t *testing.T) {
	c := config.NewAiManagementConfig(t.TempDir())
	var tiers []string
	for _, it := range c.AllConfig().Arr("schema").Objects() {
		if it.Str("name") == "ocrEngine" {
			tiers = it.StrList("options")
			if len(tiers) == 0 {
				t.Fatal("ocrEngine 那一格没有 options —— enum 的白名单就是它，没了它这条判据无从可判")
			}
		}
	}
	if len(tiers) < 4 {
		t.Fatalf("从 schema 里读出 %d 档，少得说明读法漂了（判据本身就会空转）：%v", len(tiers), tiers)
	}

	localName := NewOcrEngine().Name()
	stub := StubOcr{}.Name()
	for _, tier := range tiers {
		if tier == "local" {
			continue
		}
		e := NewOcrEngineFor(OcrSelection{Kind: tier})
		if e == nil {
			t.Fatalf("档位 %q 拿到 nil 引擎", tier)
		}
		// off 的合法落点就是桩，而「这台机器没本地引擎」时的 local 也是桩：两个名字重合时
		// 这一格不可判（不是判据松，是这台机器上没有可区分的东西）。有真本地引擎时它照常生效。
		if tier == "off" && localName == stub {
			t.Logf("本机 local 链落点是 %q：与 off 同名，这一格在这台机器上不可判", stub)
			continue
		}
		if e.Name() == localName {
			t.Errorf("档位 %q 拿到的引擎与 local 那条链同名（%q）—— 工厂里少了这一档的 case，"+
				"面板上选了它、落库也成功，跑起来的却是 local", tier, localName)
		}
	}
}
