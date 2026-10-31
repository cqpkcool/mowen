// 文字那一族：六层继承链、两档单位、三态开关、行距与段距、缩进、项目符号、锚定与内边距。
//
// 盯的都是「链上读错一处就整片静默变形」的错法：字号小一号、缩进凭空多出 18 磅、
// 明说取消的粗体被母版默认盖回来、段后距当成没写而沿用上一段。
// 这几条没有一条会报错，页面上看着仍是一份正常文稿——所以判据只能量读数，不能量「有没有红」。
//
// 期望值全部由用例自己按**文件里的写法**算出来（sz="2800"→28 磅、marL="228600"→18 磅），
// 不从实现里抄：换算一旦记错，抄实现的期望值会和代码共享同一个错。
package slideproc

import (
	"strings"
	"testing"
)

// dtDefault 最后一档文字默认（presentation.xml/defaultTextStyle），12 磅。
// 单开一条常量：链的「剥到最远处」那几步每步都要它，重抄就会抄漂。
const dtDefault = `<p:defaultTextStyle><a:lvl1pPr><a:defRPr sz="1200"/></a:lvl1pPr></p:defaultTextStyle>`

// baseTx 只带母版文字默认的一份稿子：标题 44、正文 18、普通形状 14（单位＝百分之一磅）。
// 用例拿它当底子，「链上唯一写过的一档」才始终数得清。
func baseTx(slides ...fxSlide) fx {
	return fx{masterTx: fxTxStyles(4400, 1800, 1400), slides: slides}
}

// ownPara 本张那一枚 body 占位符形状，段落由用例给（本形状自己的 lstStyle 用 ownLstPara）。
func ownPara(paras string) fx {
	return baseTx(fxSlide{spTree: fxShape("body", fxBox(60, 120, 700, 200), "", paras)})
}

// ownLstPara 同上，但带上本形状自己的那一份 a:lstStyle（六层链的第二层）。
func ownLstPara(lstStyle string, paras ...string) fx {
	return baseTx(fxSlide{spTree: fxOwnLst(lstStyle, paras...)})
}

// fxOwnLst 一枚写了自己 lstStyle 的 body 占位符（要放进 layoutSpTree/masterSpTree 时用它）。
func fxOwnLst(lstStyle string, paras ...string) string {
	return fxShapeNv("2", "正文框", `<p:ph type="body"/>`, fxBox(60, 120, 700, 200), "",
		fxLst(lstStyle, paras...))
}

// phLst 版式/母版上那枚占位符，只带 lstStyle（不带文字：它们不参与绘制，只递继承）。
func phLst(name, lstStyle string) string {
	return fxShapeNv("2", name, `<p:ph type="body"/>`, fxBox(50, 100, 860, 380), "", fxLst(lstStyle))
}

// TestSixLayerTextChain 一段文字的读数由近到远叠出来：本段 pPr → 本形状 lstStyle →
// 版式占位符 lstStyle → 母版占位符 lstStyle → 母版 txStyles → defaultTextStyle。
// 少一层，那份「什么都没刷过」的稿子就有一族默认值落不到预览上（症状是满屏网页缺省 16 磅黑字）。
func TestSixLayerTextChain(t *testing.T) {
	f := fx{
		masterTx:     fxTxStyles(4400, 1800, 1800),
		presExtra:    dtDefault,
		masterSpTree: phLst("母版正文", `<a:lvl1pPr><a:defRPr sz="2200"><a:solidFill><a:srgbClr val="333333"/></a:solidFill></a:defRPr></a:lvl1pPr>`),
		layoutSpTree: phLst("版式正文", `<a:lvl1pPr><a:defRPr sz="2600"><a:latin typeface="版式字"/></a:defRPr></a:lvl1pPr>`),
		slides: []fxSlide{{spTree: fxOwnLst(`<a:lvl1pPr><a:defRPr sz="3000"/></a:lvl1pPr>`,
			fxP("", "", fxRun("本段", "")))}},
	}
	sh := onlyShape(t, fxModel(t, f))
	if len(sh.paras) != 1 {
		t.Fatalf("读到 %d 段，期望 1", len(sh.paras))
	}
	p := sh.paras[0]
	// 第 2 层（本形状 lstStyle）赢过第 3~6 层。
	if p.defSize != 30 {
		t.Errorf("段落字号=%v，期望 30（本形状那一层赢）", p.defSize)
	}
	// run 没写 sz 就吃段落继承那一档：两处不一致时，预览上同一框里会有两套字。
	if p.runs[0].size != 30 {
		t.Errorf("run 字号=%v，期望与段落同为 30", p.runs[0].size)
	}
	// 字体：本形状那层没写 latin，所以第 3 层（版式）那一枚是答案；颜色只有第 4 层写过。
	if got := p.runs[0].family; got != "版式字" {
		t.Errorf("字体=%q，期望 版式字（版式那层先读到）", got)
	}
	if got := p.runs[0].color; got != "#333333" {
		t.Errorf("颜色=%q，期望母版占位符那层解出 #333333", got)
	}

	// 第 1 层（本段自己的 pPr）比本形状的 lstStyle 更近。
	own := baseTx(fxSlide{spTree: fxOwnLst(`<a:lvl1pPr><a:defRPr sz="3000"/></a:lvl1pPr>`,
		fxP("", `<a:defRPr sz="3600"/>`, fxRun("本段", "")))})
	if got := onlyShape(t, fxModel(t, own)).paras[0].defSize; got != 36 {
		t.Errorf("本段 pPr 的字号=%v，期望 36（最近的一层）", got)
	}

	// 逐层撤掉，读数必须顺着往远处走，而不是跳层或停在空值上。
	noOwn := baseTx(fxSlide{spTree: fxShape("body", fxBox(60, 120, 700, 200), "",
		fxP("", "", fxRun("本段", "")))})
	noOwn.presExtra, noOwn.masterTx, noOwn.masterSpTree, noOwn.layoutSpTree = dtDefault, fxTxStyles(4400, 1800, 1800),
		phLst("母版正文", ""), phLst("版式正文", `<a:lvl1pPr><a:defRPr sz="2600"/></a:lvl1pPr>`)
	if got := onlyShape(t, fxModel(t, noOwn)).paras[0].defSize; got != 26 {
		t.Errorf("撤掉本形状那层后字号=%v，期望 26（版式那层）", got)
	}
	noOwn.layoutSpTree = phLst("版式正文", "")
	if got := onlyShape(t, fxModel(t, noOwn)).paras[0].defSize; got != 18 {
		t.Errorf("再撤掉版式那层后字号=%v，期望 18（母版 txStyles 的 bodyStyle）", got)
	}
	noOwn.masterTx = ""
	if got := onlyShape(t, fxModel(t, noOwn)).paras[0].defSize; got != 12 {
		t.Errorf("整条占位符与 txStyles 都没写时字号=%v，期望 12（defaultTextStyle 是最后一档）", got)
	}

	// 普通形状（不挂 p:ph）吃 otherStyle：这条是 ECMA-376 定的，也是 PowerPoint 的实际行为。
	plain := baseTx(fxSlide{spTree: fxShape("", fxBox(60, 120, 700, 200), "",
		fxP("", "", fxRun("插进去的文本框", "")))})
	if got := onlyShape(t, fxModel(t, plain)).paras[0].defSize; got != 14 {
		t.Errorf("普通形状的字号=%v，期望 14（otherStyle 那一节）", got)
	}
}

// TestDrawingMlSizeIsHundredthsOfAPoint DrawingML 的 sz 是**百分之一磅**，docx 的 w:sz 是半磅。
// 两条像得离谱、只差一倍：按半磅读整份稿子的字小一号，而预览看着仍像那份稿子。
func TestDrawingMlSizeIsHundredthsOfAPoint(t *testing.T) {
	m := fxModel(t, ownPara(fxP("", "", fxRun("大", `sz="2800"`))))
	if got := m.shapes[0].paras[0].runs[0].size; got != 28 {
		t.Errorf("sz=2800 读成 %v 磅，期望 28（按半磅读会得到 14）", got)
	}
	// 段落级默认（defRPr）与 run 级同一个刻度，两处不许一把尺子两个分度。
	lst := fxModel(t, ownLstPara(`<a:lvl1pPr><a:defRPr sz="1550"/></a:lvl1pPr>`, fxP("", "", fxRun("半号", ""))))
	if got := lst.shapes[0].paras[0].defSize; got != 15.5 {
		t.Errorf("defRPr sz=1550 读成 %v，期望 15.5（小数那一半也要照文件）", got)
	}
	// 落进 CSS 的还是磅：浏览器侧没有「半磅」这一档。
	if v := fxRender(t, ownLstPara(`<a:lvl1pPr><a:defRPr sz="1550"/></a:lvl1pPr>`, fxP("", "", fxRun("半号", "")))); !strings.Contains(v.HTML, "font-size:15.5pt") {
		t.Errorf("HTML 里没有 font-size:15.5pt\n%s", v.HTML)
	}
}

// TestTriSwitchesCanBeCancelledExplicitly b/i 是可以**明说取消**的：母版把标题定成粗体，
// 本段写 b="0" 就是不要粗。折成 bool 时「取消」与「没写」分不开，继承层那个真值会盖到明说不要的那一段上。
func TestTriSwitchesCanBeCancelledExplicitly(t *testing.T) {
	lvlBold := `<a:lvl1pPr><a:defRPr b="1" i="1" sz="2400"/></a:lvl1pPr>`
	// 没写＝吃继承。
	on := onlyShape(t, fxModel(t, ownLstPara(lvlBold, fxP("", "", fxRun("字", ""))))).paras[0].runs[0]
	if !on.bold || !on.ital {
		t.Errorf(`链上 b/i=1 没吃到：bold=%v ital=%v`, on.bold, on.ital)
	}
	// 明写 b="0"／i="0"＝取消。
	off := onlyShape(t, fxModel(t, ownLstPara(lvlBold, fxP("", "", fxRun("字", `b="0" i="0"`))))).paras[0].runs[0]
	if off.bold || off.ital {
		t.Errorf(`b="0"/i="0" 被继承层的 b="1" 盖了回来：bold=%v ital=%v`, off.bold, off.ital)
	}
	// 反方向同理：继承层关掉，run 上明写才是覆盖。
	flip := onlyShape(t, fxModel(t, ownLstPara(`<a:lvl1pPr><a:defRPr b="0"/></a:lvl1pPr>`,
		fxP("", "", fxRun("字", `b="1"`))))).paras[0].runs[0]
	if !flip.bold {
		t.Error(`run 上 b="1" 没盖过继承层的 b="0"`)
	}
	// 下划线与删除线同一族：u="none" 是取消近处那一条，不是「没写」。
	r := onlyShape(t, fxModel(t, ownLstPara(
		`<a:lvl1pPr><a:defRPr u="sng" strike="sngStrike"/></a:lvl1pPr>`,
		fxP("", "", fxRun("字", `u="none" strike="noStrike"`))))).paras[0].runs[0]
	if r.under || r.strike {
		t.Errorf(`u="none"/strike="noStrike" 没取消成：under=%v strike=%v`, r.under, r.strike)
	}
	// 这一条钉的是**比较侧的大小写**：文件里的 token 是驼峰的，写成 "noStrike" 去比
	// ToLower 过的串永远不中。症状与 appear.go 里 roundRect 那一枚同型——
	// 不是报错，是每一处明说不要删除线的文字都带上删除线。
	if strikeOf("noStrike") || !strikeOf("sngStrike") {
		t.Errorf("strikeOf 的 token 判错：noStrike=%v sngStrike=%v", strikeOf("noStrike"), strikeOf("sngStrike"))
	}
	// 取消不掉时也不许反过来：链上写着下划线、run 什么都没写就得带着它。
	keep := onlyShape(t, fxModel(t, ownLstPara(
		`<a:lvl1pPr><a:defRPr u="sng"/></a:lvl1pPr>`, fxP("", "", fxRun("字", ""))))).paras[0].runs[0]
	if !keep.under {
		t.Error("链上的下划线没吃到")
	}
}

// rawPara 一枚整段自己写的 a:p：fxP 那两个入参只够写 pPr，run 里带子元素时就得连段落一起拼。
func rawPara(inner string) string { return "<a:p>" + inner + "</a:p>" }

// TestRunOverridesParagraphColorAndFamily run 上的 rPr 是**覆盖**而不是补齐，而且它带子元素
// （solidFill 与 latin 住在 rPr 里面）——fxRun 只写得出属性，所以这一处用 rawPara。
func TestRunOverridesParagraphColorAndFamily(t *testing.T) {
	f := ownPara(rawPara(`<a:r><a:rPr lang="zh-CN" sz="2000"><a:solidFill><a:srgbClr val="FF0000"/></a:solidFill>` +
		`<a:latin typeface="Arial"/></a:rPr><a:t>红字</a:t></a:r>`))
	p := onlyShape(t, fxModel(t, f)).paras[0]
	if p.defSize != 18 {
		t.Errorf("段落缺省字号=%v，期望 18（母版 bodyStyle；run 上的 sz 不该往回盖段落）", p.defSize)
	}
	if r := p.runs[0]; r.size != 20 || r.color != "#ff0000" || r.family != "Arial" {
		t.Errorf("run 覆盖得 %v/%q/%q，期望 20/#ff0000/Arial", r.size, r.color, r.family)
	}
	// 含空格或连字符的家族名必须整体加引号，否则浏览器只认第一个词，静默回退到默认字体。
	// 引号只能是**单引号**：这串住在 style="……" 里，双引号会当场把属性截断。
	spFx := ownPara(rawPara(`<a:r><a:rPr lang="zh-CN"><a:latin typeface="Microsoft YaHei"/>` +
		`</a:rPr><a:t>微软雅黑</a:t></a:r>`))
	if got := fxModel(t, spFx).shapes[0].paras[0].runs[0].family; got != "Microsoft YaHei" {
		t.Errorf("字体名=%q，期望原样", got)
	}
	v := fxRender(t, spFx)
	if !strings.Contains(v.HTML, `font-family:'Microsoft YaHei'`) {
		t.Errorf("带空格的字体名没加引号：\n%s", v.HTML)
	}
	if strings.Contains(v.HTML, `font-family:"`) {
		t.Errorf("字体名用了双引号，会把 style 属性截断：\n%s", v.HTML)
	}
}

// TestPPrOwnDefaultsAreNotSticky 本段的 pPr 只作用在**这一段**：
// 把它存成 reader 上的状态，下一段没写就沿用上一段——而 PowerPoint 每段都重走一遍链。
func TestPPrOwnDefaultsAreNotSticky(t *testing.T) {
	m := fxModel(t, ownPara(
		fxP("", `<a:defRPr sz="4000"/><a:spcBef><a:spcPts val="600"/></a:spcBef>`+
			`<a:spcAft><a:spcPts val="1200"/></a:spcAft>`, fxRun("第一段写了 40 磅", ""))+
			fxP("", "", fxRun("第二段什么都没写", ""))))
	p := m.shapes[0].paras
	if len(p) != 2 {
		t.Fatalf("读到 %d 段，期望 2", len(p))
	}
	if p[0].defSize != 40 || p[0].spcBef != 6 || p[0].spcAft != 12 {
		t.Errorf("第一段=%v/%v/%v，期望 40/6/12", p[0].defSize, p[0].spcBef, p[0].spcAft)
	}
	// 第二段的 18 磅来自夹具母版的 bodyStyle——链上唯一写过的那一档，不是上一段的 40。
	if p[1].defSize != 18 || p[1].spcBef != 0 || p[1].spcAft != 0 {
		t.Errorf("第二段=%v/%v/%v，期望 18/0/0（不许沿用上一段）", p[1].defSize, p[1].spcBef, p[1].spcAft)
	}
}

// TestLineAndParagraphSpacingTwoCurrencies a:lnSpc / a:spcBef / a:spcAft 各有两档币：
// a:spcPct 是千分比×100（120000＝120%），a:spcPts 是**磅×100**（600＝6 磅）。
// 折成同一个数时，绝对值会被当成倍数画。
func TestLineAndParagraphSpacingTwoCurrencies(t *testing.T) {
	two := fxP("", `<a:lnSpc><a:spcPct val="120000"/></a:lnSpc>`, fxRun("倍数", "")) +
		fxP("", `<a:lnSpc><a:spcPts val="600"/></a:lnSpc>`, fxRun("绝对", ""))
	p := fxModel(t, ownPara(two)).shapes[0].paras
	if p[0].lnPct != 120 || p[0].lnPctPts {
		t.Errorf("spcPct 120000 读成 %v/pts=%v，期望 120 且不是磅", p[0].lnPct, p[0].lnPctPts)
	}
	if p[1].lnPct != 6 || !p[1].lnPctPts {
		t.Errorf("spcPts 600 读成 %v/pts=%v，期望 6 磅", p[1].lnPct, p[1].lnPctPts)
	}

	// 段前段后各一枚、各一档币：只读一枚时「段前 6 磅、段后 20%」在页面上只剩一头有空隙。
	sp := fxModel(t, ownPara(fxP("", `<a:spcBef><a:spcPts val="600"/></a:spcBef>`+
		`<a:spcAft><a:spcPct val="20000"/></a:spcAft>`, fxRun("两头", "")))).shapes[0].paras[0]
	if sp.spcBef != 6 || !sp.spcBefPts {
		t.Errorf("段前=%v/pts=%v，期望 6 磅", sp.spcBef, sp.spcBefPts)
	}
	if sp.spcAft != 20 || sp.spcAftPts {
		t.Errorf("段后=%v/pts=%v，期望 20（百分比那一档）", sp.spcAft, sp.spcAftPts)
	}

	// 落 CSS：行高两档都照文件（line-height 的百分比本来就是按字号算的，浏览器这一条对）；
	// 段距的百分比**必须落 em**——CSS 里 margin 的百分比（含上下）按 containing block 的宽度算，
	// 「段后 20%」写成 20% 会在 700 磅宽的文本框里变成 140 磅的空隙。
	v := fxRender(t, ownPara(two+fxP("", `<a:spcBef><a:spcPts val="600"/></a:spcBef>`+
		`<a:spcAft><a:spcPct val="20000"/></a:spcAft>`, fxRun("两头", ""))))
	for _, want := range []string{"line-height:120%", "line-height:6pt",
		"margin-top:6pt", "margin-bottom:0.2em"} {
		if !strings.Contains(v.HTML, want) {
			t.Errorf("HTML 里没有 %q\n%s", want, v.HTML)
		}
	}
	if strings.Contains(v.HTML, "margin-bottom:20%") {
		t.Errorf("段距的百分比落成了百分号写法（会按框宽算）：\n%s", v.HTML)
	}
}

// TestIndentTwoNumbers marL 与 indent 各管一头：前者是整段左边界，后者是首行相对它凸出多少
// （负值＝项目符号那一列）。折成一个数，悬挂缩进的列表就全歪。
func TestIndentTwoNumbers(t *testing.T) {
	// 228600 EMU = 18 磅。
	one := fxP(`lvl="0" marL="228600" indent="-228600"`, "", fxRun("一", ""))
	p := fxModel(t, ownPara(one)).shapes[0].paras[0]
	if p.marL != 18 || p.indent != -18 {
		t.Errorf("marL=%v indent=%v，期望 18/-18", p.marL, p.indent)
	}
	v := fxRender(t, ownPara(one))
	if !strings.Contains(v.HTML, "padding-left:18pt") || !strings.Contains(v.HTML, "text-indent:-18pt") {
		t.Errorf("HTML 里没有 padding-left:18pt 与 text-indent:-18pt\n%s", v.HTML)
	}

	// 本级那一档从继承链上来（lvl="1" 吃 lvl2pPr）：按 lvl1 读的话每一级都是第一级那一档。
	f := baseTx()
	f.layoutSpTree = fxShapeNv("2", "版式正文", `<p:ph type="body"/>`, fxBox(50, 100, 860, 380), "",
		fxLst(`<a:lvl1pPr marL="228600" indent="-228600"><a:buChar char="•"/></a:lvl1pPr>`+
			`<a:lvl2pPr marL="304800" indent="-304800"><a:buAutoNum type="arabicPeriod"/></a:lvl2pPr>`))
	f.slides = []fxSlide{{spTree: fxShape("body", fxBox(60, 120, 700, 200), "", fxP(`lvl="1"`, "", fxRun("二", "")))}}
	lv2 := onlyShape(t, fxModel(t, f)).paras[0]
	if lv2.marL != 24 || lv2.indent != -24 {
		t.Errorf("lvl=1 的缩进=%v/%v，期望 24/-24（lvl2pPr 那一档）", lv2.marL, lv2.indent)
	}
	if lv2.bullet != "1." {
		t.Errorf("lvl=1 的符号=%q，期望 1.（本级那一档的 buAutoNum）", lv2.bullet)
	}
}

// TestBulletsCharAutoNumAndNoneCancels 符号三型：buChar 用文件里那枚字符，
// buAutoNum 落一枚**静态**前缀（真序号要按同级重置规则现算，那套判据文件里没有，猜出来的号码
// 印在预览上会被当成事实），buNone 是明说关掉——它必须占住这一格，否则更远的继承层那枚圆点
// 会盖到用户显式关掉符号的那一段上。
func TestBulletsCharAutoNumAndNoneCancels(t *testing.T) {
	f := baseTx()
	f.layoutSpTree = phLst("版式正文", `<a:lvl1pPr><a:buChar char="•"/><a:buClr>`+
		`<a:solidFill><a:schemeClr val="accent1"/></a:solidFill></a:buClr></a:lvl1pPr>`)
	f.slides = []fxSlide{{spTree: fxShape("body", fxBox(60, 120, 700, 200), "",
		fxP("", "", fxRun("继承来的圆点", "")))}}
	p := onlyShape(t, fxModel(t, f)).paras[0]
	if p.bullet != "•" {
		t.Errorf("符号=%q，期望 •（版式那层的 buChar）", p.bullet)
	}
	// buClr 的形状是 <a:buClr><a:solidFill>…</a:solidFill></a:buClr>：
	// 整枚 buClr 直接递进 fillCSS 时既不是 solidFill 也不是颜色元素，那一处会判空。
	if p.buColor != "#4472c4" {
		t.Errorf("符号颜色=%q，期望 #4472c4（accent1 经主题解出）", p.buColor)
	}
	// 本段明写 buNone＝取消：链上那枚圆点不许再盖回来。
	off := onlyShape(t, fxModel(t, baseTx(fxSlide{spTree: fxOwnLst(
		`<a:lvl1pPr><a:buChar char="§"/></a:lvl1pPr>`,
		fxP("", `<a:buNone/>`, fxRun("关掉符号", "")))}))).paras[0]
	if off.bullet != "" {
		t.Errorf("buNone 那一段的符号=%q，期望空串", off.bullet)
	}
	// 自动编号那一族：认得出的型给出静态前缀，认不出的回空串（不替它编一枚符号）。
	if autoNumOf("arabicPeriod") != "1." || autoNumOf("bulletDisc") != "•" || autoNumOf("bogus") != "" {
		t.Errorf("autoNumOf 的映射错：%q %q %q", autoNumOf("arabicPeriod"), autoNumOf("bulletDisc"), autoNumOf("bogus"))
	}
	// 落 HTML：有符号才有多出来的那一枚 span。
	with := fxRender(t, f)
	if !strings.Contains(with.HTML, `<span class="ws-bu"`) || !strings.Contains(with.HTML, "•") {
		t.Errorf("HTML 里没画出项目符号：\n%s", with.HTML)
	}
	if s := fxRender(t, baseTx(fxSlide{spTree: fxOwnLst(`<a:lvl1pPr><a:buNone/></a:lvl1pPr>`,
		fxP("", "", fxRun("无符号", "")))})); strings.Contains(s.HTML, `class="ws-bu"`) {
		t.Errorf("buNone 却画出了符号：\n%s", s.HTML)
	}
}

// TestAutofitScaleComesFromTheFile normAutofit@fontScale 是 PowerPoint **已经折过**那一版留下的数，
// 照它乘而不是再猜一版；写了 normAutofit 却没写比例＝它还没折，按 1 收。
func TestAutofitScaleComesFromTheFile(t *testing.T) {
	sh := fxShapeNv("2", "折过的框", `<p:ph type="body"/>`, fxBox(60, 120, 700, 200), "",
		`<p:txBody><a:bodyPr><a:normAutofit fontScale="62500"/></a:bodyPr><a:lstStyle/>`+
			fxP("", "", fxRun("条目", `sz="1800"`))+`</p:txBody>`)
	got := onlyShape(t, fxModel(t, baseTx(fxSlide{spTree: sh})))
	if got.tx.scale != 0.625 || !got.tx.scaleSet {
		t.Errorf("fontScale 读成 %v/set=%v，期望 0.625 且读到过", got.tx.scale, got.tx.scaleSet)
	}
	// 18 磅那一枚折成 11.25 磅落 CSS（段落那一档 18×0.625 同值）。
	if v := fxRender(t, baseTx(fxSlide{spTree: sh})); !strings.Contains(v.HTML, "font-size:11.25pt") {
		t.Errorf("HTML 里没有折过的 11.25pt\n%s", v.HTML)
	}
	// 段落与 run 是**两处**乘法，而上面那一条量不出区别：run 没写自己的字号时，
	// 页面上那个 11.25pt 无论来自哪一处都在。这一枚夹具让 run 另写一号（24 磅），
	// 于是 15pt 只能出自 run 那一处——少了这一条，「run 不乘比例」那个错就是静默的。
	own := fxShapeNv("2", "折过的框·run 另写一号", `<p:ph type="body"/>`, fxBox(60, 120, 700, 200), "",
		`<p:txBody><a:bodyPr><a:normAutofit fontScale="62500"/></a:bodyPr><a:lstStyle/>`+
			fxP("", "", fxRun("条目", `sz="2400"`))+`</p:txBody>`)
	h := fxRender(t, baseTx(fxSlide{spTree: own})).HTML
	if !strings.Contains(h, "font-size:15pt") {
		t.Errorf("run 那一档没乘折过的比例（24×0.625 应落 15pt）\n%s", h)
	}
	// 段落那一档单独立一条：上面那枚夹具里 run 也会落一枚 11.25pt，
	// 「段落不乘」被 run 那一处顶掉就量不出来。这一枚**没有 run**，
	// 空段落也要给自己定字号（项目符号那一枚更是永远不写 sz），9pt 只能出自段落那一处。
	empty := fxShapeNv("2", "折过的空段", `<p:ph type="body"/>`, fxBox(60, 120, 700, 200), "",
		`<p:txBody><a:bodyPr><a:normAutofit fontScale="50000"/></a:bodyPr><a:lstStyle/>`+
			fxP("", "", "")+`</p:txBody>`)
	if h2 := fxRender(t, baseTx(fxSlide{spTree: empty})).HTML; !strings.Contains(h2, "font-size:9pt") {
		t.Errorf("段落那一档没乘折过的比例（18×0.5 应落 9pt）\n%s", h2)
	}
	// 没写 fontScale＝PowerPoint 还没折这一框，按 1 收，字号一律不动。
	none := fxShapeNv("2", "没折的框", `<p:ph type="body"/>`, fxBox(60, 120, 700, 200), "",
		`<p:txBody><a:bodyPr><a:normAutofit/></a:bodyPr><a:lstStyle/>`+fxP("", "", fxRun("条目", `sz="1800"`))+`</p:txBody>`)
	tx := onlyShape(t, fxModel(t, baseTx(fxSlide{spTree: none}))).tx
	if !tx.scaleSet || tx.scale != 1 {
		t.Errorf("写了 normAutofit 没写比例：scale=%v/set=%v，期望 1 且读到过", tx.scale, tx.scaleSet)
	}
	// 链上没人写 normAutofit 时 scale 也是 1，但那是「没读到」，落 CSS 同样不乘。
	if boxFontScale(txBox{scale: 1, scaleSet: false}) != 1 {
		t.Error("没写 normAutofit 却乘了比例")
	}
}

// TestAnchorIsPerShapeNotPerDeck 竖排锚定住在**文本框**那一层：一枚框顶对齐、另一枚底对齐
// 是同一页上最常见的形状（标题顶格、脚注压底）。存成读取状态时后读的赢——
// 症状是整页文字挤在一起，而页面上没有任何一处说「这里读错了」。
func TestAnchorIsPerShapeNotPerDeck(t *testing.T) {
	f := baseTx(fxSlide{spTree: fxShapeNv("2", "顶对齐", `<p:ph type="title"/>`, fxBox(80, 50, 800, 90), "",
		fxBody(`anchor="t"`, fxP("", "", fxRun("标题", "")))) +
		fxShapeNv("3", "居中", `<p:ph type="body"/>`, fxBox(80, 220, 800, 90), "",
			fxBody(`anchor="ctr"`, fxP("", "", fxRun("正文", "")))) +
		fxShapeNv("4", "底对齐", `<p:ph type="body"/>`, fxBox(80, 400, 800, 90), "",
			fxBody(`anchor="b"`, fxP("", "", fxRun("脚注", ""))))})
	m := fxModel(t, f)
	if len(m.shapes) != 3 {
		t.Fatalf("读到 %d 枚形状，期望 3", len(m.shapes))
	}
	if top := byName(t, m, "顶对齐").tx.anchor; top != "t" {
		t.Errorf("顶对齐那枚的锚定=%q", top)
	}
	if ctr := byName(t, m, "居中").tx.anchor; ctr != "ctr" {
		t.Errorf("居中那枚的锚定=%q", ctr)
	}
	if bot := byName(t, m, "底对齐").tx.anchor; bot != "b" {
		t.Errorf("底对齐那枚的锚定=%q", bot)
	}
	// 三档都要出现在同一页上：折成同一个值时，页面看着仍是一张正常的幻灯片。
	v := fxRender(t, f)
	for _, want := range []string{"justify-content:flex-start", "justify-content:center",
		"justify-content:flex-end"} {
		if !strings.Contains(v.HTML, want) {
			t.Errorf("HTML 里没有 %q\n%s", want, v.HTML)
		}
	}
	// 链上谁都没写 anchor 时是规范缺省 t（顶对齐），而不是空串——空串会让 flex 落到 stretch。
	d := onlyShape(t, fxModel(t, ownPara(fxP("", "", fxRun("没写", ""))))).tx.anchor
	if d != "t" {
		t.Errorf("缺省锚定=%q，期望 t", d)
	}
}

// TestBodyPrInsetsFourKeys 四个内边距要**各读各的**：把 key 写成共享的那个，症状是四条都取
// lIns 的值——而 PowerPoint 那四条本来就是三个数（左右 7.2、上下 3.6 磅）。
// 断言量读数（txBox）：CSS 那串里 padding 的边序另钉一条。
func TestBodyPrInsetsFourKeys(t *testing.T) {
	// 1 磅 = 12700 EMU：10/4/20/8 磅，四个互不相同才看得出串台。
	// 要自己写 bodyPr 就得走 fxShapeNv（fxShape 那一枚入参是**段落**，外面那层 txBody 由它补）。
	f := baseTx(fxSlide{spTree: fxShapeNv("2", "四条框", `<p:ph type="body"/>`,
		fxBox(60, 120, 700, 200), "",
		fxBody(`lIns="127000" tIns="50800" rIns="254000" bIns="101600"`, fxP("", "", fxRun("四条", ""))))})
	tx := onlyShape(t, fxModel(t, f)).tx
	if tx.lIns != 10 || tx.tIns != 4 || tx.rIns != 20 || tx.bIns != 8 {
		t.Errorf("内边距=%v/%v/%v/%v，期望 10/4/20/8", tx.lIns, tx.tIns, tx.rIns, tx.bIns)
	}
	// 规范缺省（ECMA-376 的 a:bodyPr 属性定义）那一档只在链上没人写过时才落笔。
	d := onlyShape(t, fxModel(t, ownPara(fxP("", "", fxRun("没写", ""))))).tx
	if d.lIns != 7.2 || d.tIns != 3.6 || d.rIns != 7.2 || d.bIns != 3.6 {
		t.Errorf("缺省内边距=%v/%v/%v/%v，期望 7.2/3.6/7.2/3.6", d.lIns, d.tIns, d.rIns, d.bIns)
	}
	// 落 CSS 的边序是上/右/下/左（CSS 的写法），不是读数的 l/t/r/b。
	if v := fxRender(t, f); !strings.Contains(v.HTML, "padding:4pt 20pt 8pt 10pt") {
		t.Errorf("padding 边序不对：\n%s", v.HTML)
	}
}

// TestWrapNoneIsPerShape wrap="none" 与锚定同一条理由住在 txBox 上：
// 一次读到就把状态里的 nowrap 置真，这份后面的形状全不折行。
func TestWrapNoneIsPerShape(t *testing.T) {
	f := baseTx(fxSlide{spTree: fxShapeNv("2", "不折行", `<p:ph type="title"/>`, fxBox(80, 50, 800, 90), "",
		fxBody(`wrap="none"`, fxP("", "", fxRun("一行到底", "")))) +
		fxShapeNv("3", "照旧折", `<p:ph type="body"/>`, fxBox(80, 400, 800, 90), "",
			fxBody(`wrap="square"`, fxP("", "", fxRun("这一行会折", ""))))})
	m := fxModel(t, f)
	wrong, right := byName(t, m, "不折行").tx, byName(t, m, "照旧折").tx
	if !wrong.nowrap || !wrong.wrapSet {
		t.Errorf("wrap=none 那枚：nowrap=%v wrapSet=%v，期望两个都真", wrong.nowrap, wrong.wrapSet)
	}
	if right.nowrap || !right.wrapSet {
		t.Errorf("wrap=square 那枚：nowrap=%v wrapSet=%v，期望不折行为假但读到过", right.nowrap, right.wrapSet)
	}
	// 没写 wrap 的那一枚：wrapSet 为假＝沿用 PowerPoint 的 square，而不是「读到过 none」。
	if n := onlyShape(t, fxModel(t, ownPara(fxP("", "", fxRun("没写", ""))))).tx; n.wrapSet {
		t.Error("链上没人写 wrap，wrapSet 却是真")
	}
	if v := fxRender(t, f); !strings.Contains(v.HTML, "white-space:nowrap") {
		t.Errorf("wrap=none 没落成 white-space:nowrap：\n%s", v.HTML)
	}
}

// TestFieldUsesCachedText a:fld（页码、日期）用文件里那次刷新写下的缓存文本，不替它现算：
// 我们不知道那份稿子放映时是第几页，而算出来的号码印在预览上会被当成事实。
func TestFieldUsesCachedText(t *testing.T) {
	f := baseTx(fxSlide{spTree: fxShape("", fxBox(900, 500, 40, 20), "",
		`<a:p><a:fld id="{F}" type="slidenum"><a:rPr lang="zh-CN"/><a:t>7</a:t></a:fld></a:p>`)})
	v := fxRender(t, f)
	if !strings.Contains(v.HTML, `>7<`) {
		t.Errorf("没用上文件里那枚缓存文本 7：\n%s", v.HTML)
	}
	// 段内换行：a:br 没有文字，只断一行——折成空 run 会被「空段」那条判据当成整段吞掉。
	f2 := ownPara(fxP("", "", fxRun("上", "")+`<a:br/>`+fxRun("下", "")))
	if got := len(onlyShape(t, fxModel(t, f2)).paras[0].runs); got != 3 {
		t.Errorf("读到 %d 个 run，期望 3（上 / br / 下）", got)
	}
	if !strings.Contains(fxRender(t, f2).HTML, `<br>`) {
		t.Error("a:br 没落成换行")
	}
	// fld 里没有缓存文本时不落这个 run：印一枚空白会被读成「这一页没有页码」。
	empty := baseTx(fxSlide{spTree: fxShape("", fxBox(900, 500, 40, 20), "",
		`<a:p><a:fld id="{F}" type="slidenum"><a:rPr lang="zh-CN"/><a:t></a:t></a:fld></a:p>`)})
	if got := len(onlyShape(t, fxModel(t, empty)).paras[0].runs); got != 0 {
		t.Errorf("缓存文本为空却读到 %d 个 run，期望 0", got)
	}
}

// TestAlignEnumMap DrawingML 的对齐枚举与 CSS 不是一套词，而 "dist"（两端分散）在 CSS 里
// 只有 space-between 真把字撑开。认错一档的症状是「这一段看着没居中」，没人会去查枚举表。
func TestAlignEnumMap(t *testing.T) {
	cases := map[string]string{"l": "left", "ctr": "center", "r": "right", "just": "justify",
		"dist": "space-between", "min": "left", "max": "right"}
	for in, want := range cases {
		if got := alignOf(in); got != want {
			t.Errorf("alignOf(%q)=%q，期望 %q", in, got, want)
		}
	}
	if alignOf("bogus") != "" {
		t.Error("认不出的枚举回了缺省而不是空串：那等于替文件选了一种对齐")
	}
	// 本段写的 algn 赢过链上任何一层（继承是先到先得，本段 pPr 最近）。
	f := baseTx()
	f.layoutSpTree = phLst("版式正文", `<a:lvl1pPr algn="ctr"/>`)
	f.slides = []fxSlide{{spTree: fxShape("body", fxBox(60, 120, 700, 200), "",
		fxP(`algn="r"`, "", fxRun("本段右对齐", "")))}}
	if got := onlyShape(t, fxModel(t, f)).paras[0].align; got != "right" {
		t.Errorf("本段 algn=r 得 %q，期望 right（版式那层的 ctr 不该盖过来）", got)
	}
}

// TestEmptyParaKeepsALine 空段在 PowerPoint 里就是一条空行：画成 <br> 占位，
// 吞掉它会让框里后面的文字整片上移。
func TestEmptyParaKeepsALine(t *testing.T) {
	v := fxRender(t, ownPara(fxP("", "", "")+fxP("", "", fxRun("第二段", ""))))
	segs := strings.Split(v.HTML, `<p class="ws-p"`)
	if len(segs) != 3 {
		t.Fatalf("读到 %d 段（含前置那截）：%s", len(segs), v.HTML)
	}
	if !strings.Contains(segs[1], "<br>") {
		t.Errorf("空段没占一行：%s", segs[1])
	}
	// 全是空格的段落也要占位：HTML 会把连续空格折叠掉，那等于替文件改了内容，
	// 所以那一串换成不换行空格（U+00A0）。
	sp := fxRender(t, ownPara(fxP("", "", fxRun("   ", ""))))
	if !strings.Contains(sp.HTML, "  ") {
		t.Errorf("纯空格段落没换成不换行空格 U+00A0：\n%s", sp.HTML)
	}
	if strings.Contains(sp.HTML, ">   <") {
		t.Errorf("空格原样落进 HTML（浏览器会折叠掉）：\n%s", sp.HTML)
	}
}
