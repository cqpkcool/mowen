//go:build windows

package engine

import (
	"fmt"
	"image"
	"strings"

	"github.com/mowen/mowen-go/src/internal/engine/winocr"
)

// windowsOcr 是「系统自带 OCR」（Windows.Media.Ocr）这一档的 OcrEngine 包装。
//
// 它只做两件事：把 winocr.Block 换成引擎层的 TextBlock，以及把 winocr 的构造失败
// 转成可见错误。选型那一层绝不接受「拿不到系统引擎就改用本地」——用户在配置里点的是哪一档，
// 跑的就是哪一档，否则配置面板等于摆设。
type windowsOcr struct {
	// e 已握手成功的系统 OCR 句柄。
	e *winocr.Engine
	// name 引擎标识，形如 windows/zh-Hans-CN，随工具输出给模型看。
	name string
}

// newWindowsOcr 按当前用户语言构造系统 OCR 引擎，是这一档唯一的入口。
func newWindowsOcr() OcrEngine { return windowsOcrOf(winocr.New()) }

// windowsOcrOf 把 winocr.New() 的两个返回值换成一台 OcrEngine，是「失败该怎么办」这条判定的本体。
//
// 为什么单独成一个函数：构造失败那一路在一台装了语言包的 Windows 上永远走不到，
// 判定不拆开就只能靠「换一台没有识别器的机器」来验——那种验证不算证据。
// 拆开后可以直接喂 err，把「拿不到系统引擎就改用本地」这种改法量成一条会红的判据。
//
// 契约：err 非空一律转成 misconfiguredOcr（Available=false、Recognize 如实报原因），
// 绝不回落到 NewOcrEngine 那条本地链——用户在面板里点的是哪一档，跑的就是哪一档。
func windowsOcrOf(e *winocr.Engine, err error) OcrEngine {
	if err != nil {
		return misconfiguredOcr{reason: err.Error()}
	}
	name := "windows"
	if tag := e.LanguageTag(); tag != "" {
		name = fmt.Sprintf("%s/%s", name, tag)
	}
	return &windowsOcr{e: e, name: name}
}

// Name 实现 OcrEngine。
func (w *windowsOcr) Name() string { return w.name }

// Available 实现 OcrEngine：句柄在就可用的，构造期已经验过三件事（工厂、引擎、自报名字）。
func (w *windowsOcr) Available() bool { return w.e != nil && w.e.Available() }

// Recognize 实现 OcrEngine：坐标货币与本地那一档一致（像素、左上角），调用方不需要区分引擎。
func (w *windowsOcr) Recognize(img image.Image) ([]TextBlock, error) {
	if !w.Available() {
		return nil, fmt.Errorf("系统 OCR 不可用：引擎未就绪")
	}
	blocks, err := w.e.Recognize(img)
	if err != nil {
		// winocr 的错误自带包名前缀，这里剥掉它，工具层拿到的是给人读的一句话。
		return nil, fmt.Errorf("%s", strings.TrimPrefix(err.Error(), "winocr: "))
	}
	return windowsBlocks(blocks), nil
}

// windowsBlocks 把 winocr.Block 逐枚换成引擎层的 TextBlock，是这一档的坐标货币换算本体。
//
// 为什么要单独成函数：这一行看上去是机械活，但它同时写四个字段，而调用方（desktop_perceive
// 与 image_ocr 的 blocks）拿 W/H 去算点击点与框。把 W 与 H 对调这种改法在真机上未必立刻看出
// 后果（正方形字块上量不出来），只有直接喂一枚已知非方形的块才量得出来。
func windowsBlocks(blocks []winocr.Block) []TextBlock {
	out := make([]TextBlock, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, TextBlock{Text: b.Text, X: b.X, Y: b.Y, W: b.W, H: b.H})
	}
	return out
}
