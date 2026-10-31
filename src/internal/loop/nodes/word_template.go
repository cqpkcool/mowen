package nodes

// 画布上的「Word 样式加载」节点（第 15 类）：把这份 .docx 自己写的命名样式读成一张表，
// 连同文档默认值投给下一次模型生成，交付件因此按模板的样式排版，而不是按模型的品味排版。
//
// 为什么它是一枚节点而不是一枚工具：工具要模型先想到去调它，而「这次要照模板做」是画布级的
// 事实——播种进画布就恒成立。与 knowledge 同族，它自己一次 LLM 都不调，也不占工具白名单。
//
// 四条承重口径，改这一层前先读：
//  1. 注入走 Inject() 而不是只写 LastOutput：model 节点从不把 lastOutput 拼进上下文
//     （见 NodeContext.PendingInject 那段说明）。样式表只落 LastOutput 的话，下游模型根本收不到，
//     而画布上每一步看起来都正常——knowledge/plan/summarize 那批节点历史上踩过的同一个坑。
//  2. 交出去的键名必须与 word_typeset 收的同一个形状（id/name/type/based_on/next/para/char），
//     顺序还必须「被继承的在前」。这两条都由 wordproc 的模板读侧保证，本节点只负责点名，
//     不在这里重新排一遍——两处排序就会漂移。
//  3. 只有一条取数路：节点自己内嵌的样式快照（workConfig.templateStyles）。
//     2026-10-20 用户裁定砍掉了第二路——原先「快照没有就按工作目录找 .docx、留空还自动发现」
//     那条老路：它让同一枚节点在「上传了但没保存」「模板被挪走」「目录里多了份文件」三种情形下
//     静默换一份模板，而回执长得几乎一样。现在没有快照就是没有模板：要么按下面第 4 条收尾，
//     要么报死指路。本节点执行时一个文件都不碰，工作目录与 .tb-uploads 那一格一并退场。
//  4. 没有模板怎么收尾看 missingTemplate 那一格：skip 档投一句「本轮没有模板」给模型并以 passed
//     收尾，其余（含留空）报死——静默跳过等于把「按模板排版」那句提示词留给模型自己圆。
//     快照解不开不看这一格：那是「这一份坏了」而不是「本轮没有模板」，两件事合成一档就会把坏模板
//     吞成静默。
//  5. 搬不走的属性（段落边框、样式自带制表位）必须出声。
//     这一族的规矩是「宁可比目标窄、也不静默少搬」，同源口径见 wordproc 读侧
//     src/internal/wordproc/spi/style_template.go:22 那条「搬不走的字段绝不静默」。

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// WordTemplateExecutor Word 样式加载节点。
type WordTemplateExecutor struct{}

// Type 本执行器负责的节点类型键。
func (e *WordTemplateExecutor) Type() string { return loopdao.LoopNodeWordTemplate }

// Execute 取数 → 按条数上限截 → 注入样式表。
//
// 取数只有一路：解 workConfig.templateStyles 里那份内嵌快照（2026-10-20 用户裁定——上传那一刻
// 读一次样式、存进节点、原文档不落盘；执行时一个文件都不碰）。没有快照就没有模板，按
// missingTemplate 那格收尾（详见 wtNoTemplateReason 与文件头口径 3/4），不再扫工作目录。
//
// 致命路径（没有快照且这一格配成 error、快照解不开）都走同一个 fail：
// 原因同时留在 node_run.error_msg、response_json.wordTemplate.fatal 与 finish="error" 三处，
// 少一处就是「报错了但看不见为什么」。
func (e *WordTemplateExecutor) Execute(ctx *NodeContext) (string, string, error) {
	cfg := wordTemplateCfgOf(ctx.Node)
	trace := jsonx.NewObject()
	fail := func(reason string) (string, string, error) {
		trace.Put("fatal", reason)
		recordWordTemplate(ctx, trace)
		ctx.MarkError(reason)
		return "", "error", nil
	}

	// 没有内嵌快照＝本节点还没传过模板。这一档看 missingTemplate：出厂画布上这颗节点排在最前面，
	// 还没传过模板的员工只要跑一次就被判死、连一轮对话都完不成，所以那一档播成 skip 走跳过；
	// 存量画布从没写过这一格，落 error。两档都要说清「去哪儿补」，一句「读模板失败」会让人去查
	// 工作目录，而那条路已经不在了。
	if cfg.TemplateJSON == "" {
		why := wtNoTemplateReason(cfg)
		trace.Put("missingTemplate", cfg.Missing).Put("embedded", false)
		if cfg.Missing == wtMissingTemplateSkip {
			// 跳过不是静默：把「本轮没有模板」与「下一步去哪儿做」原样递给模型，
			// 否则下游提示词里那句「按模板样式排版」会让它凭空编一张样式表。
			block := wtMissingTemplateNotice(why)
			out := "Word 样式加载：本轮没有可复刻的模板（已跳过）\n\n" + why + "\n\n" + block
			trace.Put("skipped", why)
			ctx.Inject(block)
			recordWordTemplate(ctx, trace)
			ctx.SetLastOutput(out)
			ctx.MarkDone(out)
			return out, "passed", nil
		}
		return fail(why)
	}
	// 快照解不开必须报死而不是悄悄走「没有模板」那一档——这一格是机器写入的，解不开只有一种
	// 可能：work_config_json 被改坏或版本错乱。静默放行会让节点拿着「本轮没有模板」跑完，
	// 账面上看不出快照坏了。
	tpl := &spi.StyleTemplate{}
	if err := json.Unmarshal([]byte(cfg.TemplateJSON), tpl); err != nil {
		return fail("内嵌模板样式快照解析失败：" + err.Error() +
			"（workConfig.templateStyles 不是一份完整的样式表 JSON——重新在面板上传一次模板即可修复）")
	}
	pickedBy := "节点内嵌模板（上传时已读取，原文档不保留）"
	rel := tpl.Source
	// embedded 记本轮到底有没有模板：明细那一屏靠这一格回答「这一轮读的是哪份快照 / 是不是跳过了」。
	// 生效读数而不是填的原文：rel 取的是快照里那份的展示名（上传那一刻的文件名）。
	trace.Put("template", rel).Put("pickedBy", pickedBy).Put("embedded", true)
	// 白名单那一格已退场（2026-10-20）：快照里有什么样式就收什么，只按 maxStyles 砍尾巴。
	// 存量节点若还挂着旧 styleFilter，点名一句，别让它静默从「只收白名单那几条」变成「整张表全收」。
	notes := wtRetiredFilterNote(cfg, tpl)
	kept, omitted := wtCap(tpl.Styles, cfg.MaxStyles)
	// 正文直接格式实测并进要发的这一批（快照有实测才有这一步；落点不在批里的逐条点名）。
	// 合并必须在截尾巴之后：上限砍掉的那几条不该拿到实测——它们根本不会被发出去。
	merged, dflt, directMerged, directNotes := wtFoldDirect(kept, tpl)
	// 账面全落进 response_json：出错时看得境，跑通时也答得出「模板里有几条、这轮交回几条、
	// 为什么少了」——只有输出文本没有账面，节点明细那一屏就是空的。
	trace.Put("engine", tpl.Engine).
		Put("templateStyles", len(tpl.Styles)).Put("injected", len(kept)).
		Put("dropped", len(tpl.Dropped)).Put("warnings", len(tpl.Warnings)).
		Put("maxStyles", cfg.MaxStyles).
		Put("capped", len(omitted)).Put("notes", len(notes)).
		// 页面族两格：这一轮读到几类页面、几枚页眉页脚。明细那一屏靠它回答「模板是不是三段式」，
		// 而零值也必须落账（0 类页面与「这一格没读」是两件事，后者只出现在旧快照上）。
		Put("pages", len(tpl.Pages)).Put("pageKinds", wtDistinctPageKinds(tpl.Pages)).
		Put("hfStyles", len(tpl.HfStyles)).
		// 直接观感实测两格：读到几组、并进去几组。存量快照（升级前上传的）没有这一半，两格都是 0。
		Put("direct", len(tpl.Direct)).Put("directMerged", directMerged)
	headline := wtHeadline(cfg, tpl, merged, omitted)
	block := wtInjectBlock(pickedBy, rel, tpl, merged, dflt, append(notes, directNotes...), omitted)
	if len(kept) == 0 {
		// 空表也要往模型那边递一句：否则模型读到的提示词仍是「按模板样式排版」，
		// 而上下文里一条样式都没有，它就只能凭空猜一套——那正是本节点要消灭的东西。
		block = wtEmptyTemplateNotice(tpl)
	}
	ctx.Inject(block)
	out := headline
	recordWordTemplate(ctx, trace)
	ctx.SetLastOutput(out)
	ctx.MarkDone(out)
	return out, "passed", nil
}

// wtRetiredFilterNote 旧版 styleFilter 那一格已退场；存量节点若还挂着它，产出里点名一句。
//
// 2026-10-20 用户裁定去掉白名单：模板在上传那一刻已把整张样式表读成快照，再叠一层按名字收窄
// 是第二道尺，且默认留空等于什么都不做。但存量画布上收窄过的节点升级后会静默从「只收白名单那几条」
// 变成「整张表全收」——用户只看到条数变多、不知道为什么，所以这里把旧值原样点名。
func wtRetiredFilterNote(cfg wordTemplateConfig, tpl *spi.StyleTemplate) []string {
	if cfg.LegacyFilter == "" {
		return nil
	}
	return []string{"旧版的样式白名单「" + cfg.LegacyFilter + "」已退场（这一格不再收窄），本轮按模板整张样式表收 " +
		strconv.Itoa(len(tpl.Styles)) + " 条"}
}

// wtCap 按条数上限砍尾巴：只截、不重排（「被继承的在前」是写侧的硬要求，重排就发不出去），
// 被截掉的逐条点名——上限的意义是控制上下文体积，不是悄悄少给。
func wtCap(kept []spi.StyleDef, max int) ([]spi.StyleDef, []string) {
	if max > 0 && len(kept) > max {
		var omitted []string
		for _, st := range kept[max:] {
			omitted = append(omitted, wtLabel(st))
		}
		return kept[:max:max], omitted
	}
	return kept, nil
}

// wtLabel 一条样式给人看的名字：优先 w:name，缺席时说明是「文档没写名字」而不是「这条没名字」。
func wtLabel(st spi.StyleDef) string {
	if n := strings.TrimSpace(st.Name); n != "" {
		return n
	}
	return "样式 " + st.ID + "（该文档没写 w:name）"
}

// wtClipList 列表显示用：超过 n 条截断，并把剩几条说成一项（而不是不说）。
func wtClipList(items []string, n int) []string {
	if n <= 0 || len(items) <= n {
		return items
	}
	return append(items[:n:n], fmt.Sprintf("…另有 %d 条", len(items)-n))
}

// recordWordTemplate 把本次读数的账面并进 node_run.response_json（节点执行明细那一屏读它）。
func recordWordTemplate(ctx *NodeContext, trace jsonx.Object) {
	if ctx == nil || trace == nil {
		return
	}
	mergeNodeRunResponse(ctx, jsonx.NewObject().Put("wordTemplate", trace))
}

// ──── 页面族：页面类型与页眉页脚 ─────────────────────────────────────────────
//
// 这两族读的是「模板由什么拼起来」，与样式表回答的「一段套哪条样式长什么样」并列。
// 三处口径：
//  1. 页型是**判**出来的，所以注入块里必须带上判据与确定度（推测的绝不写成事实）；
//     人看的那一行只报类别与块数，判据留给注入块——抬头是清单，不是论证。
//  2. 页面设置按**节**报（section 从 0 起，与 word_typeset 的 section 同口径），不按页：
//     Go 侧算不出物理页边界（与 docx_page.go 顶部「不算行、不算页」同一条裁定）。
//  3. 页眉页脚读到但写不出去，必须在这一层明说。不点名的话，模型会把「清单里有页眉」
//     当成「我复刻了页眉」，交付件里一条横线都没有而回执说全对。

// wtDistinctPageKinds 这份模板有几种页面（按 Kind 去重；两块正文只算一类）。
func wtDistinctPageKinds(pages []spi.PageKind) int {
	seen := map[string]bool{}
	for _, p := range pages {
		seen[p.Kind] = true
	}
	return len(seen)
}

// wtPagesLine 页面结构那一行（给人看）：只报几类、几块、各几块。
func wtPagesLine(pages []spi.PageKind) string {
	if len(pages) == 0 {
		return ""
	}
	count := map[string]int{}
	var order []string
	for _, p := range pages {
		if count[p.Kind] == 0 {
			order = append(order, p.Kind)
		}
		count[p.Kind]++
	}
	seg := make([]string, 0, len(order))
	for _, k := range order {
		seg = append(seg, k+"×"+strconv.Itoa(count[k]))
	}
	return "页面：" + strconv.Itoa(len(order)) + " 类、" + strconv.Itoa(len(pages)) + " 块（" +
		strings.Join(seg, " · ") + "）"
}

// wtHfLine 页眉页脚那一行（给人看）：几枚、各是什么范围、有没有页码。
func wtHfLine(hfs []spi.HfStyle) string {
	if len(hfs) == 0 {
		return ""
	}
	seg := make([]string, 0, len(hfs))
	for _, h := range hfs {
		s := h.Kind + "（" + h.Scope
		if len(h.Sections) > 1 {
			s += "，" + strconv.Itoa(len(h.Sections)) + " 节共用"
		}
		if wtHfHasPageField(h) {
			s += "，含页码"
		}
		seg = append(seg, s+"）")
	}
	return "页眉页脚：" + strconv.Itoa(len(hfs)) + " 枚（" + strings.Join(seg, "、") + "）"
}

// wtHfHasPageField 这一枚页脚/页眉里有没有页码族的域。
func wtHfHasPageField(h spi.HfStyle) bool {
	for _, l := range h.Lines {
		if l.PageField {
			return true
		}
	}
	return false
}

// wtPagesBlock 投给模型的【Word 页面结构】。
func wtPagesBlock(pages []spi.PageKind) string {
	if len(pages) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("【Word 页面结构】这份模板由 " + strconv.Itoa(wtDistinctPageKinds(pages)) +
		" 类页面、共 " + strconv.Itoa(len(pages)) + " 块组成。\n")
	sb.WriteString("块是按分节符与显式分页符切出来的（Go 侧没有字体度量，算不出物理页边界，所以报的是段落区间）；" +
		"「确定」的判据是文件里写明的事实，「推测」的是版式特征推的——推测那几条照做之前先看判据。\n")
	for _, p := range pages {
		sb.WriteString("- " + p.Kind + "（" + p.Certainty + "，第 " + strconv.Itoa(p.Section) +
			" 节，第 " + strconv.Itoa(p.From) + "–" + strconv.Itoa(p.To) + " 段，共 " +
			strconv.Itoa(p.Paras) + " 段）：")
		if line := wtPageSetupLine(p); line != "" {
			sb.WriteString(line)
		}
		sb.WriteString("\n")
		if len(p.Evidence) > 0 {
			sb.WriteString("  判据：" + strings.Join(p.Evidence, "；") + "\n")
		}
		if len(p.HfRefs) > 0 {
			sb.WriteString("  这一节引用：" + strings.Join(p.HfRefs, "、") + "\n")
		}
		if len(p.StyleUses) > 0 {
			sb.WriteString("  用到的样式：" + strings.Join(p.StyleUses, "、") + "\n")
		}
		if p.Sample != "" {
			sb.WriteString("  开头文字：" + p.Sample + "\n")
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// wtPageSetupLine 一类页面的版面量：纸张、四边距、页眉页脚距离、分栏、页码起始、首页不同。
//
// 单位用厘米：Word 的中文界面显示的就是厘米，模型据此填 page 参数时要先换算成磅——
// 这一步换算写在注入块的口径里（见 wtHfBlock 尾部），不在这里塞一串磅值让人自己乘。
func wtPageSetupLine(p spi.PageKind) string {
	var seg []string
	ps := p.Page
	if ps.PageWPt > 0 && ps.PageHPt > 0 {
		orient := "竖排"
		if ps.Landscape {
			orient = "横排"
		}
		seg = append(seg, "纸张 "+wtCm(ps.PageWPt)+"×"+wtCm(ps.PageHPt)+" "+orient)
	}
	if ps.MarginTopPt > 0 || ps.MarginLeftPt > 0 {
		seg = append(seg, "页边距 上"+wtCm(ps.MarginTopPt)+"／下"+wtCm(ps.MarginBottomPt)+
			"／左"+wtCm(ps.MarginLeftPt)+"／右"+wtCm(ps.MarginRightPt))
	}
	if ps.GutterPt > 0 {
		seg = append(seg, "装订线 "+wtCm(ps.GutterPt))
	}
	if ps.HeaderPt > 0 || ps.FooterPt > 0 {
		seg = append(seg, "页眉距边界 "+wtCm(ps.HeaderPt)+"、页脚距边界 "+wtCm(ps.FooterPt))
	}
	if ps.ColumnCount > 1 {
		seg = append(seg, "分栏 "+strconv.Itoa(ps.ColumnCount))
	}
	if ps.PageNumStart > 0 {
		seg = append(seg, "页码从 "+strconv.Itoa(ps.PageNumStart)+" 起")
	} else if len(seg) > 0 {
		seg = append(seg, "页码接着上一节")
	}
	if ps.TitlePage {
		seg = append(seg, "首页页眉页脚不同")
	}
	if len(seg) == 0 {
		return "这一节没有 w:sectPr，页面按 Word 缺省"
	}
	out := strings.Join(seg, "，")
	if p.PageFallback {
		out += "（其中缺项是替 Word 补的缺省，不是模板写的）"
	}
	return out
}

// wtHfBlock 投给模型的【Word 页眉页脚】。
func wtHfBlock(hfs []spi.HfStyle) string {
	if len(hfs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("【Word 页眉页脚】读到 " + strconv.Itoa(len(hfs)) + " 枚部件：\n")
	for _, h := range hfs {
		sb.WriteString("- " + h.Kind + "（" + h.Scope + "，第 " + wtSectionsText(h.Sections) + " 节")
		if h.HasOffset {
			if h.Kind == "页脚" {
				sb.WriteString("，距下边界 " + wtCm(h.OffsetPt))
			} else {
				sb.WriteString("，距上边界 " + wtCm(h.OffsetPt))
			}
		}
		sb.WriteString("，部件 " + h.Part + "）\n")
		if len(h.Lines) == 0 {
			sb.WriteString("  ·（这枚部件里没有段落）\n")
		}
		for _, l := range h.Lines {
			sb.WriteString("  · " + wtHfLineText(l) + "\n")
		}
		for _, n := range h.Notes {
			sb.WriteString("  · 读不出来：" + n + "\n")
		}
	}
	sb.WriteString("口径：页眉页脚的**内容**与它们自己的直接格式，这一层一个旋钮都没有（word_typeset 动不了页眉页脚），" +
		"别声称已复刻。能落地的是 page 的 header_pt / footer_pt / title_page / page_num_start / page_num_fmt（按节发，" +
		"上面的厘米要换成磅：1cm ≈ 28.35pt），以及把页眉横线这类写成命名样式再让段引用（样式表里若有 " +
		"header / footer 那两条，照发即可）。")
	return sb.String()
}

// wtSectionsText 节号列表念成人话：「0、1、2」；连续三段以上折成区间「0–4」。
func wtSectionsText(secs []int) string {
	if len(secs) == 0 {
		return "—"
	}
	if len(secs) >= 3 && secs[len(secs)-1]-secs[0] == len(secs)-1 {
		return strconv.Itoa(secs[0]) + "–" + strconv.Itoa(len(secs)-1+secs[0])
	}
	parts := make([]string, 0, len(secs))
	for _, s := range secs {
		parts = append(parts, strconv.Itoa(s))
	}
	return strings.Join(parts, "、")
}

// wtHfLineText 页眉页脚里一段的样子。与 wtStyleLine 同一套口径：逐枚点名写了的属性，
// 没写的绝不出现（页眉常常只写了个样式名，把「没写」说成「写了空字体」会骗人）。
func wtHfLineText(l spi.HfLine) string {
	seg := make([]string, 0, 8)
	if txt := strings.TrimSpace(l.Text); txt != "" {
		seg = append(seg, "「"+wtClip(txt, 40)+"」")
	} else {
		seg = append(seg, "（空段）")
	}
	if l.StyleID != "" {
		seg = append(seg, "样式 "+l.StyleID)
	}
	if l.Align != "" {
		seg = append(seg, "对齐 "+l.Align)
	}
	seg = append(seg, wtCharSeg(spi.CharPatch{
		Font: strPtr(l.Font), FontEastAsia: strPtr(l.FontEastAsia), SizePt: floatPtr(l.SizePt),
		Bold: boolPtr(l.Bold), Italic: boolPtr(l.Italic), Color: strPtr(l.Color), Underline: strPtr(l.Underline),
	})...)
	if b := l.BorderBottom; b.Val != "" {
		line := "下边线 " + b.Val
		if b.SzEighthPt > 0 {
			line += " " + strconv.FormatFloat(b.SzEighthPt/8, 'f', -1, 64) + "pt"
		}
		seg = append(seg, line)
	}
	if len(l.TabStops) > 0 {
		seg = append(seg, "制表位 "+strconv.Itoa(len(l.TabStops))+" 枚")
	}
	if l.PageField {
		seg = append(seg, "含页码域")
	}
	if len(seg) == 0 {
		return "（这一段没有任何可报的属性）"
	}
	return strings.Join(seg, "，")
}

// wtCm 磅 → 厘米（保留一位小数；恰好是整厘米时去掉 .0，例如 21.0cm 写成 21cm）。
// 先按一位小数四舍五入再判整：twips→cm 的浮点误差会让 21cm 算成 21.0008，
// 直接判整会留下难看的 21.0cm。
func wtCm(pt float64) string {
	v := pt / 28.3465
	r := math.Round(v*10) / 10
	if r == float64(int64(r)) {
		return strconv.FormatFloat(r, 'f', 0, 64) + "cm"
	}
	return strconv.FormatFloat(r, 'f', 1, 64) + "cm"
}

// wtClip 按字截断并补一个省略号（复用 knowledge 那枚 clipRunes：同一族「按字计」的口径，
// 不在这里再写一份截断规则；它自己不加省略号，加不加由读者决定）。
func wtClip(s string, n int) string {
	if runeLen(s) <= n {
		return s
	}
	return clipRunes(s, n) + "…"
}

// 下面三枚是「空值＝没写」的打点：wtCharSeg 收 *T，而 HfLine 存的是值。
// 0 / false / "" 都按没写处理——页眉页脚这一段没写的属性不该被报成「写了 0pt」。
func strPtr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

func floatPtr(v float64) *float64 {
	if v == 0 {
		return nil
	}
	return &v
}

func boolPtr(v bool) *bool {
	if !v {
		return nil
	}
	return &v
}

// wtFoldDirect 把实测样本并进这一轮要发出去的那一批（样式表与文档默认值）。
//
// 落点：样本的 StyleID 指哪条就并进哪条（交付文件里段落引用的就是那条样式，
// 众数并进它才真的生效）；正文那组找不到默认段落样式时落进文档默认值——
// 没有 Normal 的模板里，它是没写 pStyle 段落的唯一承接层。落点不在这一批里
// （被条数上限截掉、或样式表里压根没有）就不并并逐条点名：静默少并一回，
// 交付件就静默歪一次，而账面上看起来一切正常。
//
// 样本赢过样式自己的定义（OverlayPara/OverlayChar 的覆盖语义）：实测是「这份模板的段落
// 实际长什么样」，命名样式是空壳的模板全靠这一并才能对上纸面——样式表里那个 10.5pt
// 的 Normal 输给正文段落实测出的 12pt，正是本节点存在的意义。
func wtFoldDirect(kept []spi.StyleDef, tpl *spi.StyleTemplate) (
	[]spi.StyleDef, spi.DefaultsPatch, int, []string) {
	if len(tpl.Direct) == 0 {
		return kept, tpl.Defaults, 0, nil
	}
	out := make([]spi.StyleDef, len(kept))
	copy(out, kept)
	dflt := tpl.Defaults
	var notes []string
	n := 0
	for _, s := range tpl.Direct {
		target := -1
		for i := range out {
			if out[i].ID == s.StyleID && out[i].IsPara {
				target = i
				break
			}
		}
		if target < 0 {
			if s.Kind == spi.DirectKindBody {
				dflt.Para = spi.OverlayPara(dflt.Para, s.Para)
				dflt.Char = spi.OverlayChar(dflt.Char, s.Char)
				n++
				continue
			}
			notes = append(notes, s.Kind+"（样式 "+s.StyleID+"）的直接观感实测没有落点："+
				"那条样式不在这一批里（被条数上限截掉或样式表里没有），这一组没有并入")
			continue
		}
		out[target].Para = spi.OverlayPara(out[target].Para, s.Para)
		out[target].Char = spi.OverlayChar(out[target].Char, s.Char)
		n++
	}
	return out, dflt, n, notes
}

// wtDirectHeadline 实测那一行（给人看）：几组、各几段。快照没有这一半（存量节点）就不出行。
func wtDirectHeadline(direct []spi.DirectSample) string {
	if len(direct) == 0 {
		return ""
	}
	seg := make([]string, 0, len(direct))
	for _, s := range direct {
		seg = append(seg, s.Kind+"×"+strconv.Itoa(s.Paras))
	}
	return "正文直接格式：实测 " + strconv.Itoa(len(direct)) + " 组（" + strings.Join(seg, " · ") +
		"），已并入下面交回的样式表"
}

// wtHeadline 节点输出（给人看的那一份）：只列样式本身——几条、逐条带着属性，
// 不夹文档默认值、四条硬口径、word_typeset 操作说明或搬不走的属性（那些只进投给模型的注入块，
// 见 wtInjectBlock）。用户要的是「这一轮读到了哪些样式」，不是一份排版说明书。
//
// 抬头就是个标题，不点模板名、不点「哪来的」、不报引擎（2026-10-20 用户裁定：只描述样式内容）：
// 「节点内嵌模板（上传时已读取，原文档不保留）」「引擎 wordproc-native-docx」这些是取数出处，
// 面板节点的配置格与明细那一屏（trace 的 template / pickedBy / engine）都答得出来，
// 铺在这一屏只会把「读到了什么样式」挤到括号后面去。
func wtHeadline(cfg wordTemplateConfig, tpl *spi.StyleTemplate,
	kept []spi.StyleDef, omitted []string) string {
	var sb strings.Builder
	sb.WriteString("Word 样式加载\n")
	// 页面族两行排在最前面：它们回答的是「这份模板由什么拼起来」，读者拿到这一屏第一个问题
	// 往往就是它（封面有没有单占一节、目录是不是真目录域），而样式清单是第二个问题。
	// 空值不出行（旧快照与「文件里没有节」都不该刷出一行「页面：0 类」）。
	if line := wtPagesLine(tpl.Pages); line != "" {
		sb.WriteString(line + "\n")
	}
	if line := wtHfLine(tpl.HfStyles); line != "" {
		sb.WriteString(line + "\n")
	}
	if line := wtDirectHeadline(tpl.Direct); line != "" {
		sb.WriteString(line + "\n")
	}
	sb.WriteString(fmt.Sprintf("样式：模板自己定义的段落/字符族 %d 条，本轮交回 %d 条", len(tpl.Styles), len(kept)))
	if len(omitted) > 0 {
		sb.WriteString(fmt.Sprintf("；另有 %d 条因 maxStyles=%d 未列出：%s",
			len(omitted), cfg.MaxStyles, strings.Join(wtClipList(omitted, 8), "、")))
	}
	sb.WriteString("\n")
	for _, st := range kept {
		sb.WriteString(wtStyleLine(st) + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// wtDefaultsBrief 文档默认值那一行的短摘。
//
// 只点西文字体 / 中文字体 / 字号这三枚最常拿来对齐的，其余靠 JSON 原文：
// 这一行是给人核对「读到的是哪一档」的，不是完整清单——完整清单就是下面那块 JSON。
func wtDefaultsBrief(d spi.DefaultsPatch) string {
	var seg []string
	if s := wtStrOf(d.Char.Font); s != "" {
		seg = append(seg, "西文 "+s)
	}
	if s := wtStrOf(d.Char.FontEastAsia); s != "" {
		seg = append(seg, "中文 "+s)
	}
	if s := wtNum(d.Char.SizePt, "pt"); s != "" {
		seg = append(seg, "字号 "+s)
	}
	if s := wtNum(d.Para.SpaceBeforePt, "pt"); s != "" {
		seg = append(seg, "段前 "+s)
	}
	if s := wtNum(d.Para.SpaceAfterPt, "pt"); s != "" {
		seg = append(seg, "段后 "+s)
	}
	if len(seg) == 0 {
		return "该文档没写 w:docDefaults（全部走写侧的出厂默认）"
	}
	return strings.Join(seg, "，")
}

// wtStrOf 解引用 *string；nil＝这条没写。
func wtStrOf(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// wtNum 解引用 *float64 并带单位；nil＝这条没写（0 与没写是两件事，0 会照实打成「0pt」）。
func wtNum(p *float64, unit string) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', -1, 64) + unit
}

// wtSeg 带值的一段：值为空就整段都不出（「西文 ，」这种半截话比少一段更难读，
// 而它一多，模型会以为这条样式真的写了空字体）。
func wtSeg(label, val string) string {
	if strings.TrimSpace(val) == "" {
		return ""
	}
	return label + val
}

// wtFlag 布尔旋钮的一条摘要：nil 时返回空串（这条样式没写它），显式写了才打话。
//
// 写了 false 也必须出声：把「模板显式关了加粗」读成「模板没提加粗」，模型就会按自己的品味补上。
func wtFlag(p *bool, yes string) string {
	if p == nil {
		return ""
	}
	if *p {
		return yes
	}
	return "不" + yes
}

// wtCharSeg 字符族摘要：逐枚点名写了的属性，顺序固定（同一份模板两次运行要说同一句话）。
func wtCharSeg(c spi.CharPatch) []string {
	var out []string
	add := func(segs ...string) {
		for _, s := range segs {
			if s != "" {
				out = append(out, s)
			}
		}
	}
	add(wtSeg("西文 ", wtStrOf(c.Font)), wtSeg("中文 ", wtStrOf(c.FontEastAsia)), wtSeg("字号 ", wtNum(c.SizePt, "pt")))
	add(wtFlag(c.Bold, "加粗"), wtFlag(c.Italic, "斜体"), wtFlag(c.Strike, "删除线"))
	add(wtSeg("下划线 ", wtStrOf(c.Underline)), wtSeg("颜色 ", wtStrOf(c.Color)), wtSeg("高亮 ", wtStrOf(c.Highlight)))
	add(wtFlag(c.Caps, "全大写"), wtFlag(c.SmallCaps, "小型大写"), wtFlag(c.Hidden, "隐藏"))
	add(wtSeg("上下标 ", wtStrOf(c.VertAlign)), wtSeg("字间距 ", wtNum(c.SpacingPt, "pt")))
	add(wtSeg("缩放 ", wtNum(c.ScalePct, "%")), wtSeg("起算字距 ", wtNum(c.KernPt, "pt")))
	return out
}

// wtParaSeg 段落族摘要：同上，逐枚点名。
//
// 缩进有两套单位（磅 / 字符），两套都照原样打：中文模板的「首行缩进 2 字符」换成磅就换了字号。
func wtParaSeg(p spi.ParaPatch) []string {
	var out []string
	add := func(segs ...string) {
		for _, s := range segs {
			if s != "" {
				out = append(out, s)
			}
		}
	}
	add(wtSeg("对齐 ", wtStrOf(p.Align)))
	if p.Line != nil {
		add("行距 " + strconv.FormatFloat(p.Line.Value, 'f', -1, 64) + "（" + p.Line.Rule + "）")
	}
	add(wtSeg("段前 ", wtNum(p.SpaceBeforePt, "pt")), wtSeg("段后 ", wtNum(p.SpaceAfterPt, "pt")))
	add(wtSeg("左缩进 ", wtPair(p.IndentLeftPt, p.IndentLeftChars)),
		wtSeg("右缩进 ", wtPair(p.IndentRightPt, p.IndentRightChars)),
		wtSeg("首行缩进 ", wtPair(p.IndentFirstPt, p.IndentFirstChars)))
	add(wtFlag(p.KeepNext, "与下段同页"), wtFlag(p.KeepLines, "段中不分页"),
		wtFlag(p.WidowControl, "孤行控制"), wtFlag(p.PageBreakBefore, "段前分页"))
	if p.OutlineLevel != nil {
		add("大纲级别 " + strconv.Itoa(*p.OutlineLevel))
	}
	add(wtFlag(p.Kinsoku, "中文禁则"), wtFlag(p.WordWrap, "中西文断行"),
		wtFlag(p.SnapToGrid, "对齐网格"), wtFlag(p.ContextualSpacing, "同样式不叠加段后距"))
	return out
}

// wtPair 缩进的两套单位合成一句：磅与字符都写了就都说，一个都没写回空串。
func wtPair(pt, chars *float64) string {
	a, b := wtNum(pt, "pt"), wtNum(chars, "字符")
	switch {
	case a != "" && b != "":
		return a + "／" + b
	case a != "":
		return a
	case b != "":
		return b
	}
	return ""
}

// wtStyleLine 一条样式给人看的摘要行。
//
// **必须点名属性**：只报 id 与名字的清单等于没报——模型据此无法判断「这条和我打算用的那条
// 是不是同一回事」，也写不出「照模板的标题 1」这种可核对的话。
func wtStyleLine(st spi.StyleDef) string {
	kind := "字符"
	if st.IsPara {
		kind = "段落"
	}
	seg := []string{"id=" + st.ID}
	if st.BasedOn != "" {
		seg = append(seg, "基于 id="+st.BasedOn)
	}
	if st.Next != "" {
		seg = append(seg, "回车落到 id="+st.Next)
	}
	seg = append(seg, wtCharSeg(st.Char)...)
	seg = append(seg, wtParaSeg(st.Para)...)
	return "- " + wtLabel(st) + "（" + kind + "族，" + strings.Join(seg, "，") + "）"
}

// wtDirectBlock 投给模型的【Word 正文直接格式】。
//
// 为什么这一块必须在注入块里点名：实测众数已经并进上面的 styles 数组，数组形状与
// 「styles.xml 原样」不再一一对应——不说明的话，读者（与模型）会拿样式清单去对着
// styles.xml 疑心「这条字号是哪来的」。逐条带 n/m 的命中数就是给这份并轨留的对账单。
func wtDirectBlock(direct []spi.DirectSample) string {
	if len(direct) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("【Word 正文直接格式】这份模板有 " + strconv.Itoa(len(direct)) +
		" 组段落的实测观感（按出处样式分组；观感写在段落直接格式上的模板，只靠命名样式复刻不全）。\n" +
		"下面的众数已经按出处并入上面的 styles 数组（实测赢过样式自己的定义），数组就是最终形状，整批原样发即可：\n")
	for _, s := range direct {
		sb.WriteString("- " + s.Kind + "（样式 " + s.StyleID + "，" + strconv.Itoa(s.Paras) + " 段）")
		if len(s.CharNotes) > 0 {
			sb.WriteString("｜字符：" + strings.Join(s.CharNotes, "，"))
		}
		if len(s.ParaNotes) > 0 {
			sb.WriteString("｜段落：" + strings.Join(s.ParaNotes, "，"))
		}
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// wtInjectBlock 投给下一次模型生成的那一大块。
//
// 形状是「可读清单 + 可直接发的 JSON」两份，不是只要 JSON：
// 只给 JSON，模型得自己数属性才能决定哪条对应它的哪个标题；只给清单，它就得手拼一份
// 键名可能与 word_typeset 不同的补丁（拼出 pBdr 之类就发不出去）。两份同批、同源，
// 都出自 tpl/kept 这同一批数，不存在各写一遍会漂移的那件事。
//
// kept 传的是并完实测的那一批（wtFoldDirect 的产出），dflt 同理——两份 JSON 交的必须是
// 真正要发的那一份，而不是快照原文：并轨之后的数组才是模型该整批发的东西。
func wtInjectBlock(pickedBy, rel string, tpl *spi.StyleTemplate,
	kept []spi.StyleDef, dflt spi.DefaultsPatch, notes, omitted []string) string {
	var sb strings.Builder
	sb.WriteString("【Word 样式清单】模板：" + rel + "（" + pickedBy + "，" +
		fmt.Sprintf("%d 条段落/字符族样式，本轮 %d 条", len(tpl.Styles), len(kept)) + "）\n")
	sb.WriteString("要让交付件按这份模板排版：把下面的 styles 数组**整份**交给 word_typeset 的 styles 参数，" +
		"defaults 那块交给它的 defaults 参数——键名与它收的完全一致（id/name/type/based_on/next/para/char）。\n")
	sb.WriteString("四条硬口径：\n")
	sb.WriteString("1. 认样式认 name，不认 id。内置样式的 id 是模板自己起的短名（中文模板里「标题 1」的 id 常常是 1 或 a3），" +
		"与交付文件里的 id 没有任何关系。整批原样发是可以的，前提是数组里**被继承的在前**——" +
		"本清单已按这个顺序排好，别重排，也别只发其中一条（父不在同一批时 based_on 会被判成悬空）。\n")
	sb.WriteString("2. 清单里没点名的属性＝这份模板没写它，走文档默认值（defaults 那一块）。别自己补，" +
		"补进去的就是「模板里没有、却写进了交付件」。\n")
	sb.WriteString("3. 段落边框（pBdr）与样式自带的制表位读得到、但这一层发不出去，下面逐条点名了；" +
		"缺它们就明说做不到，别说「已复刻」。若上面出现「引用已清掉」，照清过之后的形状发。\n")
	sb.WriteString("4. 页面设置（纸张/边距/分栏/页码/首页不同）走 word_typeset 的 page 参数，按下面「页面结构」逐节发" +
		"（section 从 0 起，-1 是最后一节）；页眉页脚的**内容**这一层写不出去——它一个旋钮都没有，" +
		"能对齐的只有位置与页码（page 的 header_pt/footer_pt/title_page/page_num_start/page_num_fmt），" +
		"别声称已复刻；目录域也不在样式表里：交付件的目录用 doc_write 单独一行 [TOC] 落成真域。\n")
	sb.WriteString("\n样式 " + fmt.Sprintf("%d", len(kept)) + " 条（父在前）：\n")
	if len(kept) == 0 {
		sb.WriteString("（这一条都没收进来）\n")
	}
	for _, st := range kept {
		sb.WriteString(wtStyleLine(st) + "\n")
	}
	if len(omitted) > 0 {
		sb.WriteString("因条数上限没列出的：" + strings.Join(wtClipList(omitted, 8), "、") + "\n")
	}
	for _, n := range notes {
		sb.WriteString("注意：" + n + "\n")
	}
	for _, w := range tpl.Warnings {
		sb.WriteString("提示：" + w + "\n")
	}
	sb.WriteString("\n文档默认值（defaults 参数）：\n" + spi.DefaultsJSONOf(dflt) + "\n")
	sb.WriteString("\nstyles 数组（本轮交回的 " + fmt.Sprintf("%d", len(kept)) + " 条，父在前，整份原样发）：\n" + spi.StylesJSONOf(kept) + "\n")
	// 直接观感实测排在 styles 数组之后：模型读到数组时它已经并完了，这一块是那份并轨的对账单。
	if block := wtDirectBlock(tpl.Direct); block != "" {
		sb.WriteString("\n" + block + "\n")
	}
	// 页面族排在样式表之后：模型的第一步动作永远是发 styles（那是复刻的主体），
	// 页面结构是第二步（按节发 page）。两块的顺序与它要发的两次调用顺序一致。
	if block := wtPagesBlock(tpl.Pages); block != "" {
		sb.WriteString("\n" + block + "\n")
	}
	if block := wtHfBlock(tpl.HfStyles); block != "" {
		sb.WriteString("\n" + block + "\n")
	}
	if len(tpl.Dropped) > 0 {
		sb.WriteString("\n搬不走的属性（" + fmt.Sprintf("%d", len(tpl.Dropped)) + " 处）：\n")
		for _, d := range wtClipList(tpl.Dropped, 12) {
			sb.WriteString("- " + d + "\n")
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// wtEmptyTemplateNotice 一条样式都没交回时投给模型的那句。
//
// 与 knowledge 的零召回告知同一动机：上下文里没有样式、又没有任何说明，模型就只好按提示词
// 「照模板排版」凭空编一份样式表——那比「这份模板确实没东西」坏得多。
// 白名单那一格退场后，「一条都没收进来」只剩一种来源：模板本身没定义命名样式。
func wtEmptyTemplateNotice(tpl *spi.StyleTemplate) string {
	why := "这份模板的 styles.xml 里没有段落/字符族的命名样式"
	sb := strings.Builder{}
	sb.WriteString("（本轮没有可复刻的 Word 样式：" + why + "。" +
		"别自行发明一套样式，本轮按文档默认值排版即可。）")
	if len(tpl.Warnings) > 0 {
		sb.WriteString("\n" + strings.Join(tpl.Warnings, "\n"))
	}
	return sb.String()
}

// wtNoTemplateReason 本节点没有内嵌快照时，报死原因 / 跳过说明共用的那句。
//
// 与 wtEmptyTemplateNotice 是两件不同的事：那条是「有模板但表里一条都没收进来」，这句是
// 「这个节点根本还没传过模板」。两者共用一句「本轮没有样式」的话，模型和用户都分不清
// 该去补白名单还是该去传模板。
//
// 旧版 templatePath 那一格还留着值时**必须点名**：老画布里手填过路径的节点，升级后不会再被读取，
// 而那句「没有模板」看起来像模板丢了——点名旧键退场，是它不静默的唯一出口。
func wtNoTemplateReason(cfg wordTemplateConfig) string {
	why := "这个节点还没有内嵌模板样式（workConfig.templateStyles 是空的），本节点执行时不做任何文件查找，" +
		"所以这一轮没有模板可读"
	if cfg.TemplatePath != "" {
		why += "。它还留着旧版的 templatePath（" + cfg.TemplatePath +
			"）：按工作目录找 .docx 那条老路已经撤掉了，这一格现在没人读——" +
			"在节点配置里重新上传一份 .docx 并点「保存」，样式快照就会存进本节点"
	}
	return why + "。"
}

// wtMissingTemplateNotice 本节点没有内嵌快照时投给模型的那句（missingTemplate=skip 那一档）。
//
// 为什么跳过也必须投：下游提示词里那句「按模板样式排版」还在，上下文里却一句说明都没有的话，
// 模型就会凭空编一张样式表——那比「这一轮确实没有模板」坏得多。
// why 直接带上 wtNoTemplateReason 的原话，告知就得答得出下一步去哪儿做。
func wtMissingTemplateNotice(why string) string {
	return "（本轮没有可复刻的 Word 样式：" + why + "\n" +
		"别自行发明一套样式，也别声称已按模板排版：要补模板就在这个节点的配置里上传一份 .docx 并点「保存」" +
		"（样式快照会存进本节点，原文档不保留）；这一轮不需要模板的话，把本节点从画布上删掉即可。）"
}
