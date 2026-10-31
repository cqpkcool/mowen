// Package wordproc 是 Word 版式能力的唯一出口：按扩展名选实现，六档操作各自回退。
//
// 为什么单独一个包而不是并入 docproc：docproc 管的是「文档里有什么字」（读成 Markdown、
// 按锚点换字、由 Markdown 新建），这一族管的是「这段字长什么样、排在哪儿」——
// 页面、分栏、行距、字号、样式。两边的锚点口径必须同源（都走 docproc/ooxml 的那套段落序号），
// 所以这里往下依赖 docproc/ooxml，而不是反过来或各抄一份。
//
// 落进文件的字节只有 OOXML 真有的那些量：属性级排版，不算行、不算页。
package wordproc

import (
	"errors"
	"fmt"
	"strings"

	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// Registry 扩展名 → 有序实现列表。
//
// 注册顺序就是回退顺序，所以工厂里 Register 的先后有语义：
// 把将来那条外部兜底实现排到第一位，会让纯 Go 这条高保真的永远轮不上。
type Registry struct {
	byExt map[dpi.Ext][]spi.Engine
}

// NewRegistry 空注册表。
func NewRegistry() *Registry {
	return &Registry{byExt: map[dpi.Ext][]spi.Engine{}}
}

// Register 按实现自报的 Ext 挂到队尾；同名不重复挂，装配图跑两遍也不会让回退链变长。
func (r *Registry) Register(e spi.Engine) {
	for _, existing := range r.byExt[e.Ext()] {
		if existing.Name() == e.Name() {
			return
		}
	}
	r.byExt[e.Ext()] = append(r.byExt[e.Ext()], e)
}

// Pick 该扩展名此刻可用的实现，按回退顺序。
//
// 两种「没有」必须分开：扩展名整族没人接（解法是换格式）与
// 实现存在但本机跑不起来（解法是补实现），话术不一样，混成一句就都得猜。
//
// 「没人接」这条不直接借 docproc 那句原文：它列的是**读成 Markdown** 的格式清单
// （docx/pptx/xlsx/pdf/.doc），而本模块只管「长什么样」，能读正文的 .doc 在这儿
// 反而没有版式可读。照搬那份清单会回一句「支持 .doc」却正好在拒 .doc——
// 用户只看见自相矛盾，看不出这是两件不同的事。
//
// 话术里也不许写「xlsx/pptx 没有版式读数」：预览那一格现在有三个读者（wordproc / sheetproc /
// slideproc），那两型确实画得出来。这一条路的边界是**改**——只有 .docx 有版式写侧。
func (r *Registry) Pick(ext dpi.Ext) ([]spi.Engine, error) {
	cands := r.byExt[ext]
	if len(cands) == 0 {
		return nil, fmt.Errorf("%w: .%s 在这一条路上没有实现（本模块只管 .docx 的版式读写——"+
			"能画出版式的另有 xlsx/pptx 两个读者，但它们没有写侧；旧版 .doc 能读正文但读不出页边距/字号这类版式）",
			dpi.ErrUnsupportedExt, ext)
	}
	var out []spi.Engine
	for _, e := range cands {
		if e.Available() {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: 处理 .%s 的实现此刻都不可用（%s）",
			dpi.ErrEngineUnavailable, ext, joinNames(cands))
	}
	return out, nil
}

// Supported 这份文件归不归本模块管。预览页与工具层都先问这一句，
// 好把「只管 .docx」当成答复而不是当成一次失败的操作。
func (r *Registry) Supported(path string) error {
	_, err := r.Pick(dpi.ExtOf(path))
	return err
}

// ──── 六档操作 ────
//
// 五条循环形状一样但各自写开，不收成泛型高阶函数：它们的返回类型各不相同，
// 绕成一个之后调用方要自己认出「哪档返回什么」，而写开是一眼能读完的事。
// 回退链的判据也只有一条：结构性事实短路，实现自己的失败才往下试。

// Edit 结构编辑：文字替换、段落插入与删除，一趟落盘。
func (r *Registry) Edit(fileAbs string, req *spi.EditRequest) (*spi.Report, error) {
	ext := dpi.ExtOf(fileAbs)
	cands, err := r.Pick(ext)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var tried []string
	for _, e := range cands {
		rep, err := e.Edit(fileAbs, req)
		if err == nil {
			return rep, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, e.Name())
	}
	return nil, fmt.Errorf(".%s 结构编辑失败（已依次尝试 %s）：%w",
		ext, strings.Join(tried, " → "), lastErr)
}

// Format 字符与段落格式。
func (r *Registry) Format(fileAbs string, req *spi.FormatRequest) (*spi.Report, error) {
	ext := dpi.ExtOf(fileAbs)
	cands, err := r.Pick(ext)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var tried []string
	for _, e := range cands {
		rep, err := e.Format(fileAbs, req)
		if err == nil {
			return rep, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, e.Name())
	}
	return nil, fmt.Errorf(".%s 格式改动失败（已依次尝试 %s）：%w",
		ext, strings.Join(tried, " → "), lastErr)
}

// Type 排版：页面设置、文档默认值与命名样式。
func (r *Registry) Type(fileAbs string, req *spi.TypesetRequest) (*spi.Report, error) {
	ext := dpi.ExtOf(fileAbs)
	cands, err := r.Pick(ext)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var tried []string
	for _, e := range cands {
		rep, err := e.Type(fileAbs, req)
		if err == nil {
			return rep, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, e.Name())
	}
	return nil, fmt.Errorf(".%s 排版失败（已依次尝试 %s）：%w",
		ext, strings.Join(tried, " → "), lastErr)
}

// Measure 版式读数。
func (r *Registry) Measure(fileAbs string) (*spi.Layout, error) {
	ext := dpi.ExtOf(fileAbs)
	cands, err := r.Pick(ext)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var tried []string
	for _, e := range cands {
		lay, err := e.Measure(fileAbs)
		if err == nil {
			return lay, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, e.Name())
	}
	return nil, fmt.Errorf(".%s 版式读数失败（已依次尝试 %s）：%w",
		ext, strings.Join(tried, " → "), lastErr)
}

// RenderHTML 按读数产出带版式的 HTML（预览页那一条）。
func (r *Registry) RenderHTML(fileAbs string, o spi.RenderOptions) (*spi.Rendered, error) {
	ext := dpi.ExtOf(fileAbs)
	cands, err := r.Pick(ext)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var tried []string
	for _, e := range cands {
		got, err := e.RenderHTML(fileAbs, o)
		if err == nil {
			return got, nil
		}
		if isUnsupported(err) {
			return nil, err
		}
		lastErr, tried = err, append(tried, e.Name())
	}
	return nil, fmt.Errorf(".%s 版式渲染失败（已依次尝试 %s）：%w",
		ext, strings.Join(tried, " → "), lastErr)
}

// ReadStyles 模板样式读侧：把一份文档的样式表读成搬得走的那一张。
//
// 与其余五档的分别：这一档刻意不进 spi.Engine 聚合接口——.doc 那族没有可寻址的 pPr，
// 硬塞进接口就是逼每条实现都装一个「我读不了」的空方法。所以这里按类型断言挑实现，
// 一条都不支持时报死并点名试过哪几档：静默回一张空表会被读成「这份文档没有样式」，
// 而那与「这一层读不了这种文件」是两种完全不同的结论。
func (r *Registry) ReadStyles(fileAbs string) (*spi.StyleTemplate, error) {
	ext := dpi.ExtOf(fileAbs)
	cands, err := r.Pick(ext)
	if err != nil {
		return nil, err
	}
	var tried []string
	for _, e := range cands {
		sr, ok := e.(spi.StyleReader)
		if !ok {
			tried = append(tried, e.Name())
			continue
		}
		got, err := sr.ReadStyles(fileAbs)
		if err != nil {
			if isUnsupported(err) {
				return nil, err
			}
			return nil, fmt.Errorf(".%s 模板样式读数失败：%w", ext, err)
		}
		return got, nil
	}
	return nil, fmt.Errorf("wordproc: 没有一档实现能读 .%s 的样式表（已尝试 %s）", ext, strings.Join(tried, " / "))
}

// ApplyTemplate 套用模板：把 templateAbs 的实测样式表整批套到 targetAbs 上。
//
// 与 ReadStyles 同一条路：按类型断言挑 TemplateApplier 实现，一条都不支持时报死并点名试过哪几档。
// 这一档不进 Engine 聚合接口（见 TemplateApplier 那段）：硬塞进去会逼每条实现都装一个空方法。
func (r *Registry) ApplyTemplate(targetAbs, templateAbs string) (*spi.Report, error) {
	cands, err := r.Pick(dpi.ExtOf(targetAbs))
	if err != nil {
		return nil, err
	}
	var tried []string
	for _, e := range cands {
		ta, ok := e.(spi.TemplateApplier)
		if !ok {
			tried = append(tried, e.Name())
			continue
		}
		got, err := ta.ApplyTemplate(targetAbs, templateAbs)
		if err != nil {
			if isUnsupported(err) {
				return nil, err
			}
			return nil, fmt.Errorf(".%s 套用模板失败：%w", dpi.ExtOf(targetAbs), err)
		}
		return got, nil
	}
	return nil, fmt.Errorf("wordproc: 没有一档实现能套用模板到 .%s（已尝试 %s）", dpi.ExtOf(targetAbs), strings.Join(tried, " / "))
}

// isUnsupported 结构性事实（这格式压根不归本模块管）而非本次尝试的失败。
// 只有前者值得让回退链短路——换下一条实现不会改变文件是什么格式。
func isUnsupported(err error) bool {
	return errors.Is(err, dpi.ErrUnsupportedExt)
}

func joinNames(es []spi.Engine) string {
	names := make([]string, 0, len(es))
	for _, e := range es {
		names = append(names, e.Name())
	}
	return strings.Join(names, " / ")
}
