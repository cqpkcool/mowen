package nuphus

import (
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 本文件钉 windows 这一档在**工具层**的接线：不查模型配置表、原样把档位交给工厂、
// 三处 OCR 出口报出同一只引擎。
//
// 为什么单独一本：bind_test.go 那几本已经把 local / off / model 三档的入口判据铺好了，
// 唯独 windows 是「既不查表、也不建远程客户端」的第三种形状。
// ocrSelection 里那一句 `if kind != "model"` 是这一档唯一的通道，把它改成
// `kind != "model" && kind != "windows"` 不会有编译错——windows 会掉进查表那一段，
// 拿着一个根本不存在的 id 变成 misconfigured，面板上点「系统自带」从此永远没反应。

// TestWindowsTierDoesNotQueryModelConfigTable 钉「选系统自带就不碰 DAO」，
// 并且落到的引擎确实是 windows 那一族（而不是本地链或桩）。
func TestWindowsTierDoesNotQueryModelConfigTable(t *testing.T) {
	dao := &fakeModelConfigDao{row: &daosvc.ModelConfigRow{ID: "mc-1"}}
	bindDaoForTest(t, dao)
	// 三格里刻意把远程那两格也填上：切到 windows 后它们不该再被读，更不该被拿去查表。
	ctx := services.OfConfig(t.TempDir(), ocrConfigOf(t, "windows", "mc-1", "识别并返回带 rect 的 JSON 数组"))

	e := resolveOcr(ctx)
	if dao.hitCount() != 0 {
		t.Fatalf("windows 档查了 %d 次模型配置表 —— 这一档压根没有「模型配置行」这个概念", dao.hitCount())
	}
	name := e.Name()
	// 两种合法出口：真起了系统引擎（windows/<语言>），或本机/本平台没有（misconfigured）。
	// 其余任何名字都意味着换档没生效。
	if !strings.HasPrefix(name, "windows") && name != "misconfigured" {
		t.Fatalf("windows 档拿到引擎 %q，实际走的是别的那条链", name)
	}
	if runtime.GOOS == "windows" && name == "misconfigured" {
		// 本机是 Windows 却拿不到系统 OCR：不判红（多半是没装识别器），但原因必须能被读出来，
		// 免得下次有人把它当成「接线断了」。
		if _, err := e.Recognize(image.NewRGBA(image.Rect(0, 0, 4, 4))); err == nil {
			t.Fatal("misconfigured 那一支返回了无错误的空结果")
		} else {
			t.Logf("本机系统 OCR 不可用，原因：%v", err)
		}
	}
}

// TestOcrSelectionKeepsKindForEveryTier 钉「清单上每一档」的 kind 逐字透传，只有 model 那一档才带提示词。
//
// 这条是 helper 级判据（不调 COM、不起引擎），因此它拦的是最隐蔽的一种改法：
// ocrSelection 里把 kind 写成常量或做了一次「归一化」（例如 windows→local），
// 工厂那侧的 case 就永远等不到那枚取值——面板看得见、实际跑的是另一只。
//
// 档位清单现读 config 的 schema（ocrTierWords），不在本文件抄第二份：抄一份的结果是
// 加一档时这条尺照旧全绿，而它压根没问过那一档。
func TestOcrSelectionKeepsKindForEveryTier(t *testing.T) {
	tiers := ocrTierWords(t)
	if len(tiers) < 4 {
		t.Fatalf("从 schema 读出 %d 档（%v）—— 少得说明读法漂了，这条尺在空转", len(tiers), tiers)
	}
	for _, tier := range tiers {
		sel := ocrSelection(ocrConfigOf(t, tier, "", "带 rect 的提示词"))
		if sel.Kind != tier {
			t.Errorf("档位 %s 传给工厂的是 %q —— 选型输入被中途改写过", tier, sel.Kind)
		}
		wantPrompt := ""
		if tier == "model" {
			wantPrompt = "带 rect 的提示词"
		}
		if sel.Prompt != wantPrompt {
			t.Errorf("%s 档的提示词应是 %q，实际 %q", tier, wantPrompt, sel.Prompt)
		}
		// 非远程档永远不该带 MissingReason：那条文案是给「选了远程却查不到那一行」准备的，
		// 套到本地/系统自带/关闭这几档上会变成一句谁也修不了的错。
		if tier != "model" && sel.MissingReason != "" {
			t.Errorf("%s 档被写出了缺配置的原因：%q", tier, sel.MissingReason)
		}
	}
}

// TestThreeOcrConsumersReportSameWindowsEngine 钉「三处一起切」在 windows 档同样成立：
// image_ocr / desktop_ocr / desktop_perceive 在同一份配置下报出同一个读数。
//
// 读数是「engine 字段」或「整条工具的报错原文」二者之一，取哪一个由这台机器有没有识别器决定，
// 但三处必须一致——只要有一路把 resolveOcr 换回 engine.NewOcrEngine()，同一个画布里就会出现
// 「读图走系统 OCR、桌面感知走本地」的半截状态，而每一步看着都正常。
// 本地链的名字（stub / byok-vision / *-onnx）既不以 windows 开头也不含「系统」，
// 所以「整条换档失效」在这一条上直接判红，不需要再单列一根尺。
func TestThreeOcrConsumersReportSameWindowsEngine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "w.png")
	if err := writeTestPNG(p, 8, 8); err != nil {
		t.Fatalf("造测试图失败: %v", err)
	}
	cfg := ocrConfigOf(t, "windows", "", "")

	cases := []struct {
		name string
		run  func(jsonx.Object, *services.ToolContext) (string, error)
	}{
		{"image_ocr", imageOcr},
		{"desktop_ocr", desktopOcr},
		{"desktop_perceive", desktopPerceive},
	}

	probe := ""
	readings := map[string]string{}
	for i, c := range cases {
		// 每处出口各起一份 ctx：三处共用 ctx 会把「谁改了 ctx」这类串扰读成一致。
		out, err := c.run(jsonx.NewObject().Put("path", p), services.OfConfig(dir, cfg))
		if err != nil {
			readings[c.name] = "error:" + err.Error()
		} else {
			obj := jsonx.ParseObject(out)
			if obj == nil {
				t.Fatalf("%s 返回非 JSON: %q", c.name, out)
			}
			readings[c.name] = obj.Str("engine")
			if readings[c.name] == "" {
				t.Fatalf("%s 的输出没有 engine 字段（可见出口没了，三处是否同引擎无从判断）: %s", c.name, out)
			}
		}
		if i == 0 {
			probe = readings[c.name]
		} else if readings[c.name] != probe {
			t.Fatalf("%s 报出 %q，与第一处 %q 不同 —— 这一路没跟着 windows 档切",
				c.name, readings[c.name], probe)
		}
	}
	if !strings.HasPrefix(probe, "windows") && !strings.Contains(probe, "系统") {
		t.Fatalf("windows 档三处出口报出的读数是 %q —— 既不像系统引擎，也没交代为什么用不了（本地链的名字会落在这里）", probe)
	}
}
