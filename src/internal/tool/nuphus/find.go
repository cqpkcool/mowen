package nuphus

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/engine"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// desktop_find 是「按图找位置」与「按色找位置」两条纯像素通道的工具出口。
//
// 它与 desktop_perceive / desktop_ocr 的分工是三份不同的判据，不能互相顶替：
// OCR 认的是屏幕上写着什么，本工具认的是「这张小图 / 这个颜色出现在哪儿」，
// 且完全不读模型 —— 因此交付包没带 ONNX Runtime 时它照样工作（那正是把算法放在
// engine 核心层而不是 onnx/ 子包的原因）。
func desktopFind(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(args.Str("mode")))
	imgPath, err := resolveOptionalInputFile(ctx, args.Str("image"))
	if err != nil {
		return "", err
	}
	frame, err := loadImage(imgPath)
	if err != nil {
		return "", err
	}

	var res engine.LocateResult
	switch mode {
	case "image":
		tplPath, err := resolveInputFile(ctx, args.Str("template"))
		if err != nil {
			return "", err
		}
		tpl, err := loadImage(tplPath)
		if err != nil {
			return "", err
		}
		res = engine.FindImage(frame, tpl)
		if !res.Found {
			return findMiss(res, fmt.Sprintf(
				"模板匹配未命中：全图最接近的窗口平均逐通道绝对差已不小于阈值 %.0f（0~255 通道值）。"+
					"多半是目标尺寸/DPI 与模板不一致，或那块区域这会儿根本不一样——换 desktop_perceive 认文字，"+
					"或重新截一枚同尺寸的模板。", engine.ImageMatchThreshold)), nil
		}
	case "color":
		target, ok := engine.ParseHexRGB(args.Str("color"))
		if !ok {
			return "", fmt.Errorf("color 需要 6 位十六进制（如 #ff0000），得到 %q", args.Str("color"))
		}
		delta, err := colorDelta(args)
		if err != nil {
			return "", err
		}
		dir, err := engine.ParseScanDirection(args.Str("direction"))
		if err != nil {
			return "", err
		}
		res = engine.FindColor(frame, target, delta, dir)
		if !res.Found {
			return findMiss(res, fmt.Sprintf(
				"画面里没有落在该容差盒内的像素（逐通道容差 dr=%d dg=%d db=%d）。"+
					"可先 desktop_ocr 确认这块区域现在写着什么，或放宽 delta。", delta.DR, delta.DG, delta.DB)), nil
		}
	default:
		return "", fmt.Errorf(`mode 只能是 "image" 或 "color"，得到 %q`, args.Str("mode"))
	}

	out := jsonx.NewObject().
		Put("found", true).
		Put("method", string(res.Method)).
		Put("x", res.X).
		Put("y", res.Y).
		Put("w", res.W).
		Put("h", res.H).
		Put("center", jsonx.NewObject().Put("x", res.CenterX()).Put("y", res.CenterY())).
		Put("confidence", res.Confidence)
	return out.JSON(), nil
}

// colorDelta 决定用哪一份容差：三段逐通道 delta（更具体）优先于标量 tolerance。
// 两者都不给时取 0 —— 也就是严格相等。这里刻意不默认一个「常用值」：
// 容差是会把命中点挪到别的控件上的东西，宁可让调用方显式说出它允许多大偏差。
func colorDelta(args jsonx.Object) (engine.DeltaColor, error) {
	if s := strings.TrimSpace(args.Str("delta")); s != "" {
		d, ok := engine.ParseDeltaColor(s)
		if !ok {
			return engine.DeltaColor{}, fmt.Errorf("delta 需要 6 位十六进制的三段容差（如 203040 = dr=0x20 dg=0x30 db=0x40），得到 %q", s)
		}
		return d, nil
	}
	if args.Has("tolerance") {
		n := args.Int("tolerance")
		if n < 0 || n > 255 {
			return engine.DeltaColor{}, fmt.Errorf("tolerance 需在 0~255 之间，得到 %d", n)
		}
		return engine.NewDeltaColor(uint8(n)), nil
	}
	return engine.DeltaColor{}, nil
}

// resolveOptionalInputFile 空串直接透传（调用方以「空 = 截全屏」解释），非空才做工作目录解析。
func resolveOptionalInputFile(ctx *services.ToolContext, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	return resolveInputFile(ctx, raw)
}

func findMiss(res engine.LocateResult, why string) string {
	return jsonx.NewObject().
		Put("found", false).
		Put("method", string(res.Method)).
		Put("x", 0).
		Put("y", 0).
		Put("w", 0).
		Put("h", 0).
		Put("confidence", 0).
		Put("note", why).JSON()
}
