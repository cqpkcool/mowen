// Package export 简历的文件出口：一份数据 → pdf / docx / pptx 三种交付件。
//
// 画布上「文档转换」节点的落地层。它不调 LLM、也不判格式合法性（那是约束节点的事），
// 只把已经校验过的简历数据与已经渲染好的网页简历变成能发出去的文件。
//
// 三条出口的分工与依赖：
//   - pdf：吃上游 HTML，走 htmlprint（无头浏览器打印）。这是唯一保留「HTML 作输入」的一条，
//     因为 PDF 要的就是排版结果本身。打印用哪一枚浏览器由 htmlprint 那三档定
//     （显式覆盖 → **交付包里那枚版本钉死的 chrome-headless-shell** → 本机浏览器应急回退），
//     实际用的那一枚连同版本一起写进回执的 engine。
//   - docx / pptx：正文不走 HTML。HTML 是排版结果，从里面抠段落要么引一个 HTML 解析依赖、
//     要么写一份会漏的正则，两条都不如直接用手边那份**已校验的 JSON** 现搭 Markdown，
//     再把 Markdown 交给已经验过的写手（docproc 的 docx 引擎、pptxgen 的 OOXML 构造）。
//     但**版式走 HTML**：那一份页面的内联 CSS 里就写着这套模板的强调色、字族与页边距，
//     抽出来当读数传给写手（见 theme.go）——这是「PDF 忠实、Word 走形」那件事的正解，
//     而读数读不到时两条出口照常产出，只是维持写手自己的出厂形状。
//
// 一条硬规矩：Convert 逐格式独立成单，一条失败不拖其余。
// 用户勾了三种格式，Chrome 没装时也必须拿到 docx 与 pptx 两条成功回执 + 一条点名 Chrome 的失败，
// 而不是「整批失败」——那会让人以为转换节点坏了。
package export

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Format 一种交付格式（小写、不含点）。取值域只有下面三枚。
type Format string

const (
	// FormatPdf 网页简历直接打印成的 PDF（版式最忠实，用户投屏/打印都用它）。
	FormatPdf Format = "pdf"
	// FormatDocx 可继续编辑的 Word 文档。
	FormatDocx Format = "docx"
	// FormatPptx 演示文稿（按栏目切片的答辩型简历）。
	FormatPptx Format = "pptx"
)

// 每种格式的引擎记账名，进 Result.Engine。
//
// 回执上写「用了什么」而不是只写成功：同一份数据两条出口由不同实现产出，
// 用户说「Word 里字体不对」时，这条就是唯一起手线索。
//
// **pdf 那一枚不在这里**：它由 htmlprint 现读实际跑起来的那份浏览器给出
// （`bundled/<版本>` = 交付包里那枚 chrome-headless-shell，`system/<版本>` = 应急回退到本机浏览器）。
// 给它写常量等于推翻这条注释自己定的理由——两条不同代次的浏览器会在账面上长成一个名字。
const (
	EngineDocx = "docproc-native"
	EnginePptx = "pptxgen-ooxml"
)

// Formats 支持的输出格式（按产出次序）。节点配置的取值域、面板下拉与工具 schema 共用这一份。
func Formats() []string {
	out := make([]string, 0, 3)
	for _, f := range []Format{FormatPdf, FormatDocx, FormatPptx} {
		out = append(out, string(f))
	}
	return out
}

// FormatNames 各格式的人话名，与 Formats() 同序（下拉里 "pdf" 该显示成「PDF 文档」）。
func FormatNames() []string {
	return []string{"PDF 文档", "Word 文档", "PPT 演示文稿"}
}

// IsFormat 入参是否受支持的格式（大小写与空白由调用方先收过）。
func IsFormat(f string) bool {
	switch Format(f) {
	case FormatPdf, FormatDocx, FormatPptx:
		return true
	}
	return false
}

// Request 一次转换的输入。
type Request struct {
	// Data 已校验（render.ValidateDocData 通过）的配套数据：扶正后的字节 + 顶层栏目次序。
	// docx / pptx 两条由它现搭 Markdown（正文一个字都不从 HTML 抠，见包注释）。
	Data DocData
	// HTMLPath 上游渲染节点落盘的网页简历**绝对路径**。
	// pdf 那一条吃它的**排版结果**（直接把页面打印出去）；docx / pptx 两条吃它的**版式读数**
	// ——从内联 CSS 里抽出强调色、字族、页边距交给各自的写手（见 theme.go），
	// 正文一个字都不从它抠。留空时 pdf 回执点名「没有 HTML」，
	// 其余两条照常产出，只是 Word/PPT 维持写手自己的出厂形状。
	HTMLPath string
	// OutDir 输出目录（绝对路径，调用方负责它落在工作目录内）。
	OutDir string
	// Base 输出文件名主干（不含扩展名）。三条例子各落 Base.<格式>。
	Base string
	// Formats 用户勾选的格式；空切片＝三条全出。非法名原样带回一条失败回执（不静默丢）。
	Formats []string
	// Title 写进文档属性、并当作两条 Markdown 的一级标题；留空回落文件名主干，再空回落「文档」。
	// 2026-10-25 泛化：旧这一格留空时回落的是 basic.name（结构体里那枚姓名字段），
	// 而通用模板没有「哪一栏是姓名」这件事可认——回落主干既不用猜语义，又天然跟着落盘名走
	// （出厂画布的主干就是 `{basic.name}` 展开出来的那一段）。
	Title string
	// Paper PDF 纸张，取值域见 htmlprint.Papers()；留空按 A4。
	Paper string
	// Background PDF 是否连同 CSS 背景一起打印（模板的分栏底色靠它）。
	Background bool
}

// Result 一种格式的独立回执。
type Result struct {
	Format Format `json:"format"`
	// Path 成功时的绝对路径；失败为空。
	Path string `json:"path,omitempty"`
	// Bytes 产出字节数（0 且无 Err 属于不该出现，判据见 convertOne）。
	Bytes int `json:"bytes"`
	// Engine 实际用了哪个引擎，见上面那段口径（docx/pptx 是两枚常量，pdf 是现读的浏览器身份）。
	Engine string `json:"engine,omitempty"`
	// Err 人话失败原因，成功为空。模型与面板都读它，必须点名可修的下一步（缺 Chrome / 缺 HTML）。
	Err string `json:"err,omitempty"`
}

// OK 这一条是否真的产出了文件。
func (r Result) OK() bool { return r.Err == "" && r.Path != "" }

// Convert 按勾选逐格式独立成单，返回与「勾选」等长的回执（次序按 Formats() 定，不跟着勾选乱）。
//
// 契约：不返回 error——「转换失败」是逐格式的事实，压成一个 error 就丢掉了「哪条成了」。
// 勾选一个都不认时返回一条 Err（见 normalizeSelection），调用方据此回「没勾任何格式」。
func Convert(req Request) []Result {
	selected, bad := normalizeSelection(req.Formats)
	out := make([]Result, 0, len(selected)+len(bad))
	for _, f := range []Format{FormatPdf, FormatDocx, FormatPptx} {
		if !selected[f] {
			continue
		}
		out = append(out, convertOne(req, f))
	}
	// 用户勾了但不存在的格式：必须原样还一条失败回执，而不是「悄悄少了那一条」——
	// 少了的那条最容易被读成「转换节点支持它但这次没出」，那是查不动的。
	for _, name := range bad {
		out = append(out, Result{Format: Format(name),
			Err: fmt.Sprintf("不支持的格式 %q（可选 %s）", name, strings.Join(Formats(), " / "))})
	}
	return out
}

// normalizeSelection 勾选去重、定序。返回受支持的集合与被拒绝的原始名（按字典序，输出稳定）。
func normalizeSelection(list []string) (map[Format]bool, []string) {
	set := make(map[Format]bool, 3)
	var bad []string
	if len(list) == 0 {
		for _, f := range []Format{FormatPdf, FormatDocx, FormatPptx} {
			set[f] = true
		}
		return set, nil
	}
	seen := map[string]bool{}
	for _, raw := range list {
		n := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "."))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if IsFormat(n) {
			set[Format(n)] = true
			continue
		}
		bad = append(bad, n)
	}
	sort.Strings(bad)
	if len(set) == 0 && len(bad) > 0 {
		// 一个合法的都没勾上：把整批判成失败，别让调用方拿到空回执数组去猜「是没勾还是没跑」。
		return nil, bad
	}
	return set, bad
}

// dstPath 某格式的目标绝对路径：输出目录 + 文件名主干 + 该格式的扩展名。
func dstPath(req Request, f Format) string {
	return filepath.Join(req.OutDir, strings.TrimSpace(req.Base)+extensionOf(f))
}

// convertOne 一种格式的一次独立成单：自己成功或自己失败，绝不把失败传染给别的格式。
// 导出层唯一的分派点，由 Convert 按勾选逐个调用。
func convertOne(req Request, f Format) Result {
	if g := outDirGuard(req); g != "" {
		return Result{Format: f, Err: g}
	}
	dst := dstPath(req, f)
	switch f {
	case FormatPdf:
		return toPdf(req, dst)
	case FormatDocx:
		return toDocx(req, dst)
	case FormatPptx:
		return toPptx(req, dst)
	}
	return Result{Format: f, Err: fmt.Sprintf("内部错误：格式 %s 没有对应的写手", f)}
}

// statOK 写完立刻按盘上事实回执（存在且非 0 字节）。
//
// 「写函数返回 nil」不算成功：三条出口各有各的落盘方式（docproc 直接写、pptxgen 打包、
// Chrome 给字节由这里写），只有盘上的尺寸是它们共同的出口判据。
func statOK(f Format, engine, path string) Result {
	fi, err := os.Stat(path)
	if err != nil {
		return Result{Format: f, Engine: engine, Err: fmt.Sprintf("写完即不可读：%s", err)}
	}
	if fi.Size() == 0 {
		return Result{Format: f, Engine: engine, Err: "生成的文件是 0 字节"}
	}
	return Result{Format: f, Path: path, Bytes: int(fi.Size()), Engine: engine}
}

func extensionOf(f Format) string { return "." + string(f) }

// baseName 输出主干的人话校验（缺目录/缺主干是所有格式共同的前置条件，先判一次）。
func outDirGuard(req Request) string {
	if strings.TrimSpace(req.OutDir) == "" {
		return "没有可用的输出目录"
	}
	if strings.TrimSpace(req.Base) == "" {
		return "没有给出输出文件名主干"
	}
	if !filepath.IsAbs(req.OutDir) {
		return fmt.Sprintf("输出目录必须是绝对路径（收到 %q）", req.OutDir)
	}
	return ""
}

// title 文档属性标题与两条 Markdown 的一级标题：显式给的 > 文件名主干 > 「文档」。
//
// 文档属性不能是空串，所以最后一档必须有。旧的「回落 basic.name 再拼『 的简历』」整枚退役
// （2026-10-25 泛化）：通用数据里没有哪一栏是姓名这件事可认，猜出来的抬头比空着的更坏——
// 它会把一份接口文档写成「xxx 的简历」。文件名主干是调用方已经定好的那一格，跟着它走不会猜错。
func title(req Request) string {
	if t := strings.TrimSpace(req.Title); t != "" {
		return t
	}
	if b := strings.TrimSpace(req.Base); b != "" {
		return b
	}
	return "文档"
}
