// 本文件是画布上「渲染并导出」那一格的配置层。
//
// 与 model_constraint_config.go / word_template_config.go 同形状：这张白名单
// （templateRenderConfigKeys）就是「哪些旋钮真的接到了线上」的声明——前端面板只渲染表里的键，
// 代码侧只读表里的键；两边不同批的代价是假旋钮（填了被接受、看起来生效、实际没人读）。
//
// 2026-10-21 合并：原来「文档转换」那一格的五枚旋钮里，baseName 被**去掉**而不是搬过来——
// 三种格式与网页简历同目录、同主干（主干 = htmlName 去扩展名），「输出文件叫什么」
// 因此在整张画布上只有一处答案。搬过来就又是两条路：改了 htmlName 而 baseName 没改，
// 四种交付会分成两个名字落进同一个目录，而回执上每一步都是成功。
package nodes

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/htmlprint"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/template/export"
)

// template-render 节点 workConfig 的键名。六枚都允许留空，留空语义写在各条注释里。
const (
	// trModeKey 模板来源：取值域只有 trModeUpstream / trModeBuiltin 两枚。
	// 这一格刻意不做「上游没有就悄悄回落内置」：那会让「用我改过的那份模板」这句话
	// 在产物缺失时静默变成「用经典主题」，而两次的产出看起来都是成功。
	trModeKey = "templateMode"
	// trThemeKey 选用的模板 id（取值域＝模板库：内置 9 套 ∪ 全局模板库 <数据根>/template/ 里已上传的那些），
	// **只有 builtin 档读它**（upstream 档一律不碰，见 trNotUsedNote 那条回显）。
	// id→字节 由执行那一刻的 resolveResumeTemplate 解析（这一层既不读盘也拿不到数据根，判不了用户上传的那半）。
	trThemeKey = "theme"
	// trHTMLNameKey 网页交付件落盘的文件名（留空＝trDefaultHTMLName）。
	// 可写 `{点分路径}`（出厂默认 `{__fileStem__}/{__fileStem__}.html`）：落盘那一刻换成数据里那条路径的值，
	// 于是四种交付都落在**同一层子目录**里（出厂那一枚解出来就是上游约束节点让模型起的那个名字；
	// pdf / docx / pptx 与它同目录、同主干）。取不到时不报死，走与约束节点同一条回落链。
	trHTMLNameKey = "htmlName"
	// trFormatsKey 要出哪几种交付件，逗号分隔（pdf / docx / pptx）。
	// 留空＝三种全出（export 那一侧的语义，节点不另立一套「默认勾哪几种」）。
	trFormatsKey = "formats"
	// trPaperKey PDF 纸张，取值域见 htmlprint.Papers()。
	// 非法值**不在这里回落**：原样交给打印层，由 pdf 那一条回执点名「纸张 xx 不支持（可选 a4 / letter）」。
	// 悄悄换成 A4 打出一份、回执上却写着用户填的那个名字，是骗人（口径同 htmlprint.Options.Paper）。
	trPaperKey = "paper"
	// trPaperBackgroundKey PDF 是否连 CSS 背景一起打印。留空＝true（模板的分栏底色靠这一格）。
	trPaperBackgroundKey = "pdfBackground"
	// trTitleKey 写进文档属性的标题。留空＝export 那侧回落 basic.name，再空回落「简历」。
	trTitleKey = "docTitle"
)

// trModeUpstream / trModeBuiltin 模板来源两档。
//
// builtin 这个名字保留着不改（存量画布上那一格存的就是这两个字面量，改名等于把它们全判成非法值）：
// 它现在读作「用本节点在模板那一栏选中的那一份」，取值域是内置 9 套 ∪ 该员工上传的模板，
// 不再只有内置——名字与语义的这一段距离写在面板文案里，不靠读者猜。
const (
	trModeUpstream = "upstream"
	trModeBuiltin  = "builtin"
)

// 留空时的缺省值。
const (
	trDefaultTheme = mcDefaultTheme // 与约束节点同一枚缺省（classic）：两张画布不该各认一套默认主题
	// trDefaultHTMLName 没配 htmlName 时的落盘文件名。
	//
	// **不带占位符**：这一枚是「配置那一格留空」的账面口径，出厂画布自己会把 `{__fileStem__}/{__fileStem__}.html`
	// 写进 workConfig（见 seedResumeTemplate）。两件事分开放，面板上才分得清
	// 「留空＝本层一个通用名」与「画布默认＝按这一次交付的名字分目录」。
	trDefaultHTMLName = "resume.html"
)

// templateRenderConfigKeys 渲染并导出节点可配的旋钮清单（顺序即前端渲染顺序）。
var templateRenderConfigKeys = []string{
	trModeKey, trThemeKey, trHTMLNameKey, trFormatsKey, trPaperKey, trPaperBackgroundKey, trTitleKey,
}

// templateRenderConfig 本节点这一次的取参，已兜过缺省。
type templateRenderConfig struct {
	// Mode 生效的模板来源，恒为 trModeUpstream / trModeBuiltin 之一（非法值回落 upstream）。
	Mode string
	// Theme 选中的模板 id（只在 Mode==builtin 时被读；留空＝trDefaultTheme）。
	// 与约束节点同一格同名同一个键：两张画布不该各认一套默认主题，也不该各有一套选模板的尺。
	// 这一层不判它读不读得到（看不到员工工作目录），回落与点名都在 resolveResumeTemplate。
	Theme string
	// HTMLName 落盘文件名（已收成 basename，或「一层子目录 / basename」；缺扩展名时补 .html），
	// 其中的每一枚 `{点分路径}` 由执行那一刻换成数据里那条路径的值（旧别名 {name} 已整枚摘掉）。
	HTMLName string
	// Formats 勾选的格式（原样交给 export.NormalizeSelection 语义：空切片＝三种全出）。
	Formats []string
	// BadFormats 勾选里不在取值域的那些名字（**保留**给产出点名，不静默丢）。
	// 它们仍然会被拼进交给 export 的那份清单（见节点的 trSelection），由 export 还一条失败回执。
	BadFormats []string
	// Paper PDF 纸张原文（留空＝htmlprint.DefaultPaper；非法值原样下传）。
	Paper string
	// Background PDF 是否打印背景。
	Background bool
	// Title 文档标题（可空）。
	Title string
	// InvalidMode 用户填了但认不出来的模板来源（回显用；空＝填的对，或留空）。
	InvalidMode string
	// ModeRaw/ThemeRaw 面板原文：让「留空」与「恰好填了缺省值」在账面上分得开。
	ModeRaw  string
	ThemeRaw string
	// FormatsRaw 「留空」与「恰好填了三种」要在账面上分得开。
	FormatsRaw string
}

// templateRenderCfgOf 解析本节点的配置（非法值不报错、回落缺省，口径同 modelConstraintCfgOf）。
//
// 唯一在这一层判不了的是 theme：模板库的后半（该员工上传的那些）住在员工工作目录里，配置层只拿到节点、
// 看不见那处目录。所以 theme 在这里只收原文，「读不读得到 / 回落缺省并点名原值」全在执行那一刻的
// resolveResumeTemplate——两枚节点共用那一处，面板上同一行不可能一枚解得开、另一枚解不开。
func templateRenderCfgOf(n *loopdao.LoopNode) templateRenderConfig {
	c := templateRenderConfig{
		Mode: trModeUpstream, Theme: trDefaultTheme, HTMLName: trDefaultHTMLName,
		Paper: htmlprint.DefaultPaper, Background: true,
	}
	if n == nil {
		return c
	}
	src := n.WorkConfig()
	if src == nil {
		return c
	}
	c.ModeRaw = src.Str(trModeKey)
	switch c.ModeRaw {
	case "":
	case trModeUpstream, trModeBuiltin:
		c.Mode = c.ModeRaw
	default:
		// 认不出来的模式（含大小写错、含手打的中文）一律走上游那一档并报死在产出里由调用方决定：
		// 回落 builtin 更危险——那会让人以为「我填错了但页面照样出来了」。
		c.InvalidMode = c.ModeRaw
		c.Mode = trModeUpstream
	}
	c.ThemeRaw = src.Str(trThemeKey)
	c.Theme = c.ThemeRaw
	if c.Theme == "" {
		c.Theme = trDefaultTheme
	}
	// 与约束节点同一口径：这一层只收原文，id 读不读得到由执行那一刻的 resolveResumeTemplate 判
	// （用户上传的那半住在员工工作目录里，配置层看不见）。
	// 用 safeArtifactRel 而不是「只取最后一段」那一手：{basic.name}/{basic.name}.html 这种「一层子目录 + 文件名」
	// 要留住那一段目录，按 basename 收会在这一层就把子目录削掉（且没有任何报错）。
	c.HTMLName = withExtension(safeArtifactRel(src.Str(trHTMLNameKey), trDefaultHTMLName), ".html")
	c.FormatsRaw = strings.TrimSpace(src.Str(trFormatsKey))
	c.Formats, c.BadFormats = splitFormatList(c.FormatsRaw)
	if p := strings.TrimSpace(src.Str(trPaperKey)); p != "" {
		c.Paper = strings.ToLower(p)
	}
	c.Background = src.BoolOr(trPaperBackgroundKey, true)
	c.Title = strings.TrimSpace(src.Str(trTitleKey))
	return c
}

// trNotUsedNote builtin 档之外那句「本轮没被读」的实话。
//
// 为什么要有：模板那一栏选中的那一份在 upstream 档确实没人读。面板上选着 a、产出里却是上游的模板，
// 不点出来就会被读成「我选的模板被忽略了＝配置没接上线」。这一句由本节点写进产出与账面。
func trNotUsedNote(cfg templateRenderConfig) string {
	if cfg.Mode == trModeBuiltin {
		return ""
	}
	if cfg.ThemeRaw == "" {
		return ""
	}
	return "模板那一栏选中的（" + cfg.ThemeRaw + "）本轮没被读：模板来源是 upstream，用的模板来自上游产物清单"
}

// splitFormatList 逗号分隔的格式名 → （受支持的、认不出来的）。
// 去重、去空白、吃掉用户手打的点（".pdf" 与 "pdf" 是同一个意思），大小写统一；
// 两段的次序都按用户填写的次序，账面读起来才对得上他勾的那一遍。
func splitFormatList(raw string) (ok, bad []string) {
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '、' || r == '\n' || r == ' '
	}) {
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(part), "."))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if export.IsFormat(name) {
			ok = append(ok, name)
			continue
		}
		bad = append(bad, name)
	}
	return ok, bad
}
