package nodes

import (
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// 本文件是画布上「Word 样式加载」那一格的配置层：把 workConfig 里的模板键翻成一次样式读数请求。
//
// 与 knowledge_config.go 同形状：这张白名单就是「哪些旋钮真的接到了线上」的声明——前端面板只渲染
// 表里的键（跨语言对齐由 web 包的契约测试钉住），代码侧只读表里的键。两边不同批的代价是假旋钮：
// 填了会被接受、看起来生效，实际没人读。

// word-template 节点 workConfig 的键名。四枚都允许留空，留空的语义写在各条注释里，
// 而且**必须由节点输出回显**（「留空」和「填了个恰好等于缺省的值」要让看的人分得清）。
//
// 2026-10-20 用户裁定：样式表在**上传那一刻**就被读成快照存进 wtTemplateStylesKey 这一格
// （面板上那颗「上传模板」按钮 → 回执里的快照 → 保存时写进节点），原文档不落盘；
// 执行时**只**读它，不碰文件系统。同一批裁定的第二刀：原先「快照没有就按工作目录找 .docx、
// 留空还自动发现」那条老路一并撤掉——没有快照就是没有模板。
const (
	// wtTemplateStylesKey 内嵌样式表快照：整张 spi.StyleTemplate 的 JSON 文本，
	// 由上传路由读出、前端原样存入，本节点执行时解回同一份结构——键名只有 encoding/json
	// 这一处出处，中间不存在第二把转换尺。非空时节点完全不碰文件系统，
	// 只按 maxStyles 在这份快照上砍尾巴（白名单那一格 2026-10-20 已退场，不再收窄）。
	wtTemplateStylesKey = "templateStyles"
	// wtStyleFilterKey 旧版「样式名白名单」（逗号分隔，按样式的 w:name 比）。
	// **已退场**（2026-10-20 用户裁定）：模板在上传那一刻已把整张样式表读成快照，再叠一层白名单
	// 是第二道尺，而默认留空又等于什么都不做——面板上这一格已删。它不再参与筛选；
	// 之所以还解析它，是为了在节点产出里点名「旧白名单已退场」（不点名的话，存量画布里收窄过的节点
	// 升级后会静默从「收窄」变成「整张表全收」，用户只看到条数变多、不知道为什么）。
	// 它不进 wordTemplateConfigKeys（那张表是「面板渲染哪些键」的声明）。
	wtStyleFilterKey = "styleFilter"
	// wtMaxStylesKey 注入清单的条数上限。留空 / 非正数＝用 wtDefaultMaxStyles。
	wtMaxStylesKey = "maxStyles"
	// wtMissingTemplateKey 「本节点没有内嵌快照（还没传过模板）」这一种情形怎么收尾。
	// 取值域只有两枚：wtMissingTemplateSkip / wtMissingTemplateError。留空＝error，
	// 于是存量画布（从没写过这一格的）行为一字不变，只有出厂那张需要模板的画布播种成 skip。
	// 它**只管「没有模板」**：快照在却解不开仍然报死，因为那是「这一份坏了」而不是「本轮没有模板」，
	// 两件事合成一档就会把坏快照吞成静默。
	wtMissingTemplateKey = "missingTemplate"
	// wtTemplatePathKey 旧版「模板 .docx 的路径」（相对这个员工的工作目录）。
	// **已退场**：按工作目录找文件那条路 2026-10-20 一并撤掉，本节点执行时不再读它。
	// 之所以还解析它，是为了在「没有模板」那句报错里点名——老画布手填过路径的节点升级后
	// 不会再被读取，不点名的话那句「没有模板」看起来像模板丢了（静默改变存量行为）。
	// 它不进 wordTemplateConfigKeys（那张表是「面板渲染哪些键」的声明）。
	wtTemplatePathKey = "templatePath"
)

// wtMissingTemplateSkip / wtMissingTemplateError 是 wtMissingTemplateKey 的取值域。
//
// skip：投一句「本轮没有模板」给下游模型并以 passed 收尾——引擎见 finish="error" 会把整轮判死
// （services/engine_run.go 那一段 break），而出厂画布上这颗节点排在最前面，
// 于是「还没传模板的员工」连一次都跑不起来。
// error：本族的出厂语义（没有模板就报死，并把「去哪儿补」写进原因）。
const (
	wtMissingTemplateSkip  = "skip"
	wtMissingTemplateError = "error"
)

// wordTemplateConfigKeys 模板节点可配的旋钮清单（顺序即前端渲染顺序）。
//
// templateStyles 在清单里但没有输入格：它是机器写入的键（上传回执 → 保存），
// 前端读回分支会保留/写入它，跨语言围栏把它当「机器键」单独认（见
// static_word_template_config_contract_test.go 的说明）。templatePath 刻意不在表里：
// 面板已经不渲染它，留在这里等于声明一根前端没有的旋钮。
var wordTemplateConfigKeys = []string{wtMaxStylesKey, wtMissingTemplateKey, wtTemplateStylesKey}

// wtDefaultMaxStyles 没配 maxStyles 时的条数上限。
//
// 40 不是拍脑袋：本机工作区里现存那几份真 .docx 的 styles.xml 数出来是 11 / 15 / 24 条
// （.mowen/workspace/WENDANGGUANLI/8种AI Agent Loop调研报告.docx、同目录 TCP穿透打洞原理调研.docx、
// .mowen/workspace/ZHISHIKU/kb-uploads/Android Studio项目下载及环境搭建.docx），
// 也就是一份真模板的典型量级；上限只管「往一次模型生成里塞多少条」，
// 触顶时节点会点名剩下哪几条，不会静默截断。
const wtDefaultMaxStyles = 40

// wordTemplateConfig 本节点这一次的取模板参数。
type wordTemplateConfig struct {
	// TemplateJSON 内嵌样式表快照的原文（spi.StyleTemplate 的 JSON），已去首尾空白。
	// 空＝本节点还没传过模板，按 Missing 那档收尾（跳过或报死），不做任何文件查找。
	TemplateJSON string
	// LegacyFilter 旧版 styleFilter 那一格的原文（已去首尾空白）。**只用于产出里点名**：
	// 白名单这一格已退场，筛选不再看它；但存量节点升级后不点名就会静默从「只收白名单那几条」
	// 变成「整张表全收」，用户只看到条数变多、不知道为什么。
	LegacyFilter string
	// MaxStyles 条数上限，已兜过缺省值，恒 >0。
	MaxStyles int
	// Missing 「没有内嵌快照」这一档的收尾方式，取值只有 wtMissingTemplateSkip / wtMissingTemplateError
	// （非法值与留空同样落 error）。只影响「没有模板」那一条路径，快照解不开不看它。
	Missing string
	// TemplatePath 旧版 templatePath 那一格的原文（已去首尾空白）。**只用于报错时点名**：
	// 那条按工作目录找文件的老路已撤掉，这里保留它是为了不让存量节点静默变成「模板丢了」。
	TemplatePath string
}

// wordTemplateCfgOf 解析模板节点的配置。
//
// 三条回落口径与 compressCfgOf / knowledgeCfgOf 同源：非法值不报错、回落到缺省，
// 因为这几格都是手打的文本，一个错字符把整轮任务判死的代价和收益不成比例。
// 「空串 / null 都算没填」在 maxStyles 上尤其要紧：把留空当成 0 就等于一条都不注入。
func wordTemplateCfgOf(n *loopdao.LoopNode) wordTemplateConfig {
	c := wordTemplateConfig{MaxStyles: wtDefaultMaxStyles, Missing: wtMissingTemplateError}
	if n == nil {
		return c
	}
	src := n.WorkConfig()
	if src == nil {
		return c
	}
	c.TemplateJSON = strings.TrimSpace(src.Str(wtTemplateStylesKey))
	c.TemplatePath = strings.TrimSpace(src.Str(wtTemplatePathKey))
	c.LegacyFilter = strings.TrimSpace(src.Str(wtStyleFilterKey))
	if v := src.Int(wtMaxStylesKey); v > 0 {
		c.MaxStyles = v
	}
	// 只认 skip 这一个字面值，其余（含打错的 "Skip"、"跳过"）一律当 error：
	// 这一格决定「整轮跑不跑得起来」，把拼错读成 skip 就是让一颗本该报死的节点静默放行。
	if strings.TrimSpace(src.Str(wtMissingTemplateKey)) == wtMissingTemplateSkip {
		c.Missing = wtMissingTemplateSkip
	}
	return c
}
