// 本文件是画布上「模型调用约束」那一格的配置层：把 workConfig 里的旋钮翻成这一次受约束生成的参数。
//
// 与 word_template_config.go / knowledge_config.go 同形状：这张白名单（modelConstraintConfigKeys）
// 就是「哪些旋钮真的接到了线上」的声明——前端面板只渲染表里的键（跨语言对齐由 web 包的契约测试钉住），
// 代码侧只读表里的键。两边不同批的代价是假旋钮：填了会被接受、看起来生效，实际没人读。
package nodes

import (
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// 约束节点 workConfig 的键名。五条都允许留空，留空的语义写在各条注释里，
// 而且**必须由节点输出回显**（「留空」和「填了个恰好等于缺省的值」要让看的人分得清）。
const (
	// mcThemeKey 选用的文档模板 id：取值域是「出厂 9 套 ∪ 全局模板库 <数据根>/template/ 里已上传的那些」（含目录树任意一层），
	// 也就是节点弹窗「模板」那一栏列得出来的东西。
	// 这一格归约束节点而不是渲染节点，是因为本节点的产出契约就是「JSON + 与之对应的那份 HTML 模板」：
	// 主题在产出模板的那一刻定，下游只管把这两样拼起来，不再另有一把选主题的尺。
	// 留没读到由执行那一刻的 resolveResumeTemplate 判（这一层看不到工作目录，只能把原值往下递）。
	mcThemeKey = "theme"
	// mcJsonNameKey 校验通过的文档数据落盘的文件名（留空＝mcDefaultJSONName）。
	// 可写 `{点分路径}`（2026-10-25 泛化）：落盘那一刻换成**这份数据里那条路径的值**，
	// 比如 `{title}/纪要.json`。命名只有这一型——旧的单段别名 `{name}` 已整枚摘掉（同日用户裁定）。
	// 出厂那两格写的是保留占位符 `{__fileStem__}`（2026-10-26 用户裁定）：值由本节点让模型在整理成稿
	// 这一刻起好的输出文件名主干，等价于「按这一次交付的名字建一层子目录，数据落进去」。
	// 取不到值时**不判死**：走五级回落链（模型主干 → 该路径的值 → 上传文档名 → 数据第一个文本 → 时间戳），
	// 回落那一级进 note 与账面（见 workspace.go 的 artifactNameSegs）。
	mcJsonNameKey = "jsonName"
	// mcTemplateNameKey 与之上那份 HTML **模板**（不是成品页面）落盘的文件名（留空＝mcDefaultTemplateName）。
	// 刻意与渲染节点的成品名不同名：两者都进产物清单，同名会让下游分不清拿哪份打印。
	// 同样只认 `{点分路径}`（出厂默认 `{__fileStem__}/{__fileStem__}-template.html`，与数据落在同一个目录里）。
	mcTemplateNameKey = "templateName"
	// mcRequireSectionsKey 必须由模型真正写出内容（非空）的顶层栏目，逗号分隔。
	// 取值域＝**此刻选中的那一份模板**推出来的顶层键（render.DocSchemaOf(...).Roots()，见节点执行那一刻）；
	// 表外名字不判死，只在产出里点名（手打错的代价不该是整轮失败）。
	// 为什么不在这一层分流：这一层只拿到节点，拿不到模板字节（用户上传的那一份住在全局模板库里），
	// 而泛化之后「有哪些栏目」根本不属于节点，属于那一份模板——按出厂清单分流就会把
	// 用户模板的栏目名一律读成「表外」，那一格配置静默失效。
	// 留空＝不额外要求，闸门只管结构，没有任何栏目被强制要有内容。
	mcRequireSectionsKey = "requireSections"
	// mcMaxRepairKey 不合规时最多**重问**几次（0＝只问一次，拿结论当产出）。
	// 上限 mcMaxRepairCeil：重问每一次都是一枚真实模型调用，画布上还可能把它接在回环里，
	// 不设顶就等于让一次格式没谈拢的生成无限烧钱。
	mcMaxRepairKey = "maxRepair"
)

// 留空时的缺省值。集中在这里，输出回显与解析回落读同一份，不写两遍字面量。
const (
	mcDefaultTheme        = "classic"
	mcDefaultJSONName     = "resume.json"
	mcDefaultTemplateName = "resume-template.html"
	// mcDefaultMaxRepair 没填那格时的重问次数：一次。
	// 填 0 与留空**不等价**（0＝完全不重问），所以解析那一手不能照 maxStyles 那样「>0 才收」，
	// 见 modelConstraintCfgOf 里对 Get 的取值域判断。
	mcDefaultMaxRepair = 1
	// mcMaxRepairCeil 重问次数上限（含第一次重问之外的次数）。
	mcMaxRepairCeil = 3
)

// modelConstraintConfigKeys 约束节点可配的旋钮清单（顺序即前端渲染顺序）。
var modelConstraintConfigKeys = []string{
	mcThemeKey, mcJsonNameKey, mcTemplateNameKey, mcRequireSectionsKey, mcMaxRepairKey,
}

// modelConstraintConfig 本节点这一次的取参，已兜过缺省与上限。
type modelConstraintConfig struct {
	// Theme 选中的模板 id（留空＝mcDefaultTheme）。
	// 这一层**不判它读不读得到**：配置层只拿到节点，拿不到员工工作目录，而用户上传的模板恰恰住在那里。
	// 真正的「读得到 / 回落缺省并点名原值」由执行那一刻的 resolveResumeTemplate 负责（两枚节点共用那一处）。
	Theme string
	// JSONName 配套数据落盘的相对路径（一层子目录+文件名，剔掉目录逃逸；认 `{点分路径}`，
	// 缺扩展名时补 .json）。留空＝mcDefaultJSONName。
	JSONName string
	// TemplateName HTML 模板落盘的相对路径（同一把尺，缺扩展名时补 .html）。
	// 与渲染节点的成品名刻意不同名：两者都进产物清单，同名会让下游分不清拿哪份打印。
	TemplateName string
	// RequireSectionsRaw 面板那一格填的栏目名：已去空白、去重、统一小写，**没在这层判认不认得**。
	// 认不认得要到执行那一刻按「这一份模板推出来的顶层键」分流，见 model_constraint.go 的 gateSections。
	RequireSectionsRaw []string
	// MaxRepair 生效的重问次数，0..mcMaxRepairCeil。
	MaxRepair int
	// RawTheme/MaxRepairRaw 面板原文回显：让「留空」与「恰好填了缺省值」在账面上分得开。
	RawTheme     string
	MaxRepairRaw string
}

// modelConstraintCfgOf 解析约束节点的配置。
//
// 三条回落口径与 wordTemplateCfgOf / compressCfgOf 同源：非法值不报错、回落到缺省，
// 因为这几格都是手打的文本，一个错字符把整轮任务判死的代价和收益不成比例。
// 唯一的例外是 MaxRepair：那里 0 是有意义的取值（不重问），所以先分辨「没填」与「填了 0」，
// 而不是拿 src.Int 把两者一起当成 0。
func modelConstraintCfgOf(n *loopdao.LoopNode) modelConstraintConfig {
	c := modelConstraintConfig{
		Theme:        mcDefaultTheme,
		JSONName:     mcDefaultJSONName,
		TemplateName: mcDefaultTemplateName,
		MaxRepair:    mcDefaultMaxRepair,
	}
	if n == nil {
		return c
	}
	src := n.WorkConfig()
	if src == nil {
		return c
	}
	c.RawTheme = strings.TrimSpace(src.Str(mcThemeKey))
	c.Theme = c.RawTheme
	if c.Theme == "" {
		c.Theme = mcDefaultTheme
	}
	// 主题这一格在这一层**不判读不读得到**：用户上传的模板住在全局模板库 <数据根>/template/ 里，
	// 而这里只拿到节点。在这一层按内置清单判非法，会把「面板里刚选上的那一份自己传的模板」提前回落成
	// classic——那一格配置就再也送不到线上。判非法与回落都在执行那一刻的 resolveResumeTemplate。
	c.JSONName = withExtension(safeArtifactRel(src.Str(mcJsonNameKey), mcDefaultJSONName), ".json")
	c.TemplateName = withExtension(safeArtifactRel(src.Str(mcTemplateNameKey), mcDefaultTemplateName), ".html")
	c.RequireSectionsRaw = parseSectionList(src.Str(mcRequireSectionsKey))
	// 「没填」的三种形状（键缺席 / null / 空串）在 Str 上都落成空串，一律留在缺省上：
	// 把留空读成 0 等于悄悄取消重问，而重问正是这一格唯一能把失败救回来的那一次。
	// 反过来，真填了 0 是合法取值（完全不重问），所以这里不能照 maxStyles 那样「Int>0 才收」。
	c.MaxRepairRaw = strings.TrimSpace(src.Str(mcMaxRepairKey))
	if c.MaxRepairRaw != "" {
		c.MaxRepair = clampRepair(src.Int(mcMaxRepairKey))
	}
	return c
}

// clampRepair 把重问次数收进 0..mcMaxRepairCeil（负数＝不重问，超过上限＝截到上限）。
func clampRepair(v int) int {
	if v < 0 {
		return 0
	}
	if v > mcMaxRepairCeil {
		return mcMaxRepairCeil
	}
	return v
}

// parseSectionList 把逗号（或顿号/分号/换行）分隔的栏目名收成一份去重清单。
// 大小写与空白先统一掉；重复的名字只留一次（判据与账面都只说一遍）。
// 这里**不判认不认得**：认不认得取决于这一刻用的是哪一份模板，而那一格字节在这一层还读不到
// （见 mcRequireSectionsKey 那条注释），分流住在节点执行的那一刻。
func parseSectionList(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n' || r == '、'
	}) {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// withExtension 文件名没有扩展名时补一枚；已有任何扩展名就不动（用户写 resume.txt 是他自己的选择，
// 这一层不替人改名，只保证「一个裸名字」不会落成没有后缀的文件）。
//
// 判「有没有扩展名」要先把 `{点分路径}` 整枚摘掉再看房点：2026-10-25 命名换成逐字路径之后
// `{basic.name}` 自己就带一个点，按整串里有没有点来判会把占位符读成后缀——
// 于是 `{basic.name}` 与 `{basic.name}/报告` 这种形状永远补不上 .html/.json，
// 落盘的是一份没有后缀的文件而没有任何人报死。
func withExtension(name, ext string) string {
	if name == "" {
		return strings.TrimPrefix(ext, ".")
	}
	if strings.Contains(namePlaceholderSpanRe.ReplaceAllString(name, ""), ".") {
		return name
	}
	return name + ext
}
