// 段落样式写侧：把办公窗「开始」那一页点中的样式并进 a:pPr／a:rPr，其余字节一个字都不动。
//
// 为什么要在这一包另开一条写侧，而不是等 docproc 那条 CapPatch 长大：
// CapPatch 是**字节级 splice，只换那一枚 <a:t> 的正文**（见 impl/pptx_patch.go 顶部那三行）。
// 样式不住在 <a:t> 里——它住在同一段的 a:pPr（段落级）与每个 run 的 a:rPr（字符级），
// splice 改不动它。而这一族又没有 excelize 那样的现成读写器可借（pptx 的样式是 DrawingML
// 的一整棵子树，不是 styles.xml 里一枚样式号），所以只能自己做**元素级**的字节替换。
// 两条通道的代价不同，页面上的说法与撤法也不同：改字那一路其余字节不动，这一路把命中的那一段
// 整段重发一次（区间之外的 part 与字节仍逐字节原样重写，见 ooxml/archive.go 那条不变量）。
//
// 为什么重发只到「那一段」而不是整张幻灯片：段与段的字节区间天然不相交，
// 一批改动就能安全地交给一次 Splice；而整张重发会让两条不相干的改动互相盖掉。
//
// 记法与 docproc 那条改字**同源**：锚点仍是 s:张号.p:段号（两侧都 1 基）。
// 两边各写一份解析（那边在 impl.parsePptxAnchor，这一格在 parseDeckAnchor），
// **这里不假装共用一枚函数**，共用的是记法与「哪一段算可寻址」那一条判据——
// 判据住在 ooxml.PptxAddressableParaSpans，读取侧发号、改字侧定位、预览的 data-anchor
// 与本格的落点是它的四个读者；各自在自家写一遍排除清单，只要有一处对「表里的段落算不算」判断不同，
// 锚点就整体错位，而错位之后读还能读、写也能写，就是不报错。
//
// 为什么不收 .ppt：旧版二进制演示文稿的字符格式住在 Record 表里，这一层没有写回那一族的机器。
// CanStyle 对 .ppt 明着回一句原因，页面上就不许长那排钮。
package slideproc

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// ErrStyleRejected 是「这一批改动是请求那一侧不成形」的记号：锚点解不出／张号段号越界／
// 一个字段都没给／色号不成形／取值不在册，全都算这一类。
//
// 为什么要单独一个哨兵而不是让调用方去比字符串：这些错全部发生在**落盘之前**，文件一个字节没动。
// 调用方按它判 400 还是 500——回 500 会让人以为页面坏了，而那一步本该是「你说的这个我改不了」。
// 与 sheetproc 的 ErrStyleRejected、docproc 的 ErrAnchorStale 同一个判法。
var ErrStyleRejected = errors.New("样式改动被拒")

// rejectf 把一句原因套进那条记号里；原因照旧原样说，记号只挂在最外层。
func rejectf(f string, args ...any) error {
	return fmt.Errorf("%w：%s", ErrStyleRejected, fmt.Sprintf(f, args...))
}

// ParaStyle 一段话的样式改动。每一枚都是指针：nil＝这一项没被点名，原样留着。
//
// 为什么不用零值当「不改」：粗体关掉就是 false、字号没有 0、色号没有空串——真值与缺省撞在
// 一起时，「用户点了取消加粗」会被读成「这一项没给」，症状是点了不动而响应回 200。
//
// 前七枚是**字符级**（落在每个 run 的 a:rPr 上），后六枚是**段落级**（落在 a:pPr 上）。
// 分档不是排版好看：DrawingML 就是这两层，落到哪一层决定了「只有这段的某几个字变粗」
// 还是「整段连同随后打进去的字一起变粗」。
type ParaStyle struct {
	// Bold／Italic 开关本体。DrawingML 写 b="1"／b="0"——取消是**明写 0**而不是删属性，
	// 因为删掉就把决定权交回继承链，而母版常把标题定成粗体（理由见 text.go 里 tri 那一段）。
	Bold   *bool
	Italic *bool
	// Underline 取 "single"／"double"／""（＝取消，落 u="none"）。页面上的下拉与这里同一套币种。
	Underline *string
	// Strike 删除线，落 strike="sngStrike"／"noStrike"。
	Strike *bool
	// Size 字号，单位**磅**；落盘时乘 100（DrawingML 的 sz 是百分之一磅，尺子住在 nums.go）。
	Size *float64
	// Family 字体名（如 思源黑体、Calibri）。nil＝不动；空串被拒（这一项没有「取消」的说法）。
	Family *string
	// Color 字色 #RRGGBB；空串＝**明确撤掉这一段写死的颜色**，交回主题与母版（与 nil 是两件事）。
	Color *string
	// Align 对齐，认 left／center／right／justify／space-between（＝本包 alignOf 发出来的那五档）；
	// 空串＝删掉 algn 属性，交回继承链。
	Align *string
	// LinePct 行距，单位百分数（120＝120%）。落 a:lnSpc/a:spcPct@val＝它乘 1000。
	LinePct *float64
	// SpaceBefore／SpaceAfter 段前／段后距，单位磅（与行距是两档币制：这里落 spcPts，乘 100）。
	// 0 是**明写没有空隙**而不是「没给」——所以照 0 落，不删元素。
	SpaceBefore *float64
	SpaceAfter  *float64
	// Bullet 项目符号。true 落 a:buFont+a:buChar（圆点），false 落 a:buNone（明说不要符号）。
	// 三者在 a:pPr 里互斥，与本包 lvlProps 读的那三个分支同一套写法。
	Bullet *bool
	// Indent 左缩进，单位**磅**。落 a:pPr@marL＝磅乘 12700（EMU）。
	// nil＝不动；0 是**明写顶格**（marL="0"）而不是删属性——删了把决定权交回层级定义，
	// 而母版的第二级常自带缩进。
	Indent *float64
}

// Empty 这一段里一个字段都没给。判它而不是让引擎空跑一轮：空改动也要落盘的话，
// 文件的 mtime 会变而页面上什么都没变，那是最难查的一种「改了没反应」。
func (s ParaStyle) Empty() bool {
	return s.Bold == nil && s.Italic == nil && s.Underline == nil && s.Strike == nil &&
		s.Size == nil && s.Family == nil && s.Color == nil && s.Align == nil &&
		s.LinePct == nil && s.SpaceBefore == nil && s.SpaceAfter == nil && s.Bullet == nil &&
		s.Indent == nil
}

// hasRunLevel 这批改动里有没有字符级那七枚——决定「这一段没有 run」时要不要退到 defRPr。
func (s ParaStyle) hasRunLevel() bool {
	return s.Bold != nil || s.Italic != nil || s.Underline != nil || s.Strike != nil ||
		s.Size != nil || s.Family != nil || s.Color != nil
}

// ParaStyleEdit 一条改动：锚点 + 那一份样式。
type ParaStyleEdit struct {
	// Anchor s:张号.p:段号（见本文件头那条记法同源）。
	Anchor string
	Style  ParaStyle
}

// StyleReport 一次样式落盘的账。字段口径与 sheetproc 的 StyleReport 对齐（Applied + Warnings），
// 前端那份回执只按键名渲染，两形各发一套就等于把同一个通知写成两种协议。
type StyleReport struct {
	Applied  []string
	Warnings []string
}

// CanStyle 这一份文件能不能走样式写侧；回 nil 才算能。
//
// 判据只有一个出处：handler 把它折成版式响应里的 canStyle，前端按那一枚决定
// 「开始」那一页长真控件还是长那句说明。前端绝不许再抄一份扩展名清单——抄的那天就是
// 页面与引擎分叉的那天，而分叉不报错：钮照画，点下去引擎回「这一格画得了但改不了」。
func CanStyle(path string) error {
	if Owns(path) {
		return nil
	}
	ext := strings.ToLower(strings.TrimPrefix(lastExt(path), "."))
	if ext == "ppt" {
		return fmt.Errorf("旧版 .ppt 是二进制格式，这一层没有写回那一族的机器")
	}
	return fmt.Errorf("样式写侧只认 .pptx（收到 .%s）", ext)
}

// ApplyParagraphStyles 逐条把样式并进去，一次落盘。
//
// 三条契约：
//   - 任一条锚点解不出来或取值不成形就**整批不落盘**（先把每个落点的字节全部算完，再动文件）。
//     半途而废的样子是「前两段改了后三段没改」，而页面上只有一句错，没人看得出哪几段已经动了。
//   - 读—并—写：每一枚属性只在被点名时覆盖，子元素按 schema 排位并进**已有**的那一枚元素里。
//     用一份新 a:rPr 整套盖上去会顺手抹掉没点名的字族、字符间距与超链接，那是拿一次加粗换掉一整件衣服。
//   - 落盘前留不下任何备份由调用方管（handler 那条快照就在调用点），本函数只负责改与存。
func ApplyParagraphStyles(fileAbs string, edits []ParaStyleEdit) (*StyleReport, error) {
	if err := CanStyle(fileAbs); err != nil {
		return nil, err
	}
	if len(edits) == 0 {
		return nil, rejectf("一条样式改动都没给")
	}
	a, err := ooxml.Open(fileAbs)
	if err != nil {
		return nil, fmt.Errorf("打开演示文稿失败（不是有效的 .pptx 包）：%w", err)
	}
	parts := slidePartsIn(a)
	if len(parts) == 0 {
		return nil, rejectf("这份 pptx 里排不出放映顺序（缺 %s 或其关系表，或 sldIdLst 为空）", ooxml.PartPresentation)
	}

	// 同一枚锚点出现多次就**并成一条**（后点名的字段盖前面的）：两段各给一枚 bold／align 是
	// 「这一段的这两件事都要改」，而不是两次改写。分成两次就会有两个替换区间落在同一段上，
	// 而 Splice 只认互不相交的区间——第二条会把第一条的结果整段盖掉。
	merged := mergeDeckEdits(edits)

	w := &deckWriter{a: a, parts: parts, rep: &StyleReport{}}
	for _, anchor := range merged.order {
		if err := w.plan(anchor, merged.styles[anchor]); err != nil {
			return nil, err
		}
	}
	if err := w.commit(); err != nil {
		return nil, err
	}
	return w.rep, nil
}

// deckMerge 同一锚点并出来的那一份改动，外加「第一次出现」的顺序（账要按用户给的次序报）。
type deckMerge struct {
	order  []string
	styles map[string]ParaStyle
}

// mergeDeckEdits 按锚点并批次。锚点原样当键用：形状对不对由 plan 那一条统一拒，
// 不在这里悄悄规范化——两遍折法就会有两种键，并批于是漏掉一半。
func mergeDeckEdits(edits []ParaStyleEdit) deckMerge {
	m := deckMerge{styles: map[string]ParaStyle{}}
	for _, e := range edits {
		key := e.Anchor
		if _, seen := m.styles[key]; !seen {
			m.order = append(m.order, key)
			m.styles[key] = e.Style
			continue
		}
		m.styles[key] = overlayStyle(m.styles[key], e.Style)
	}
	return m
}

// overlayStyle 把 later 里**点名了**的字段盖到 earlier 上；没点名的（nil）保留 earlier 的值。
// 逐枚写而不是反射或合表：这一条是「在场才覆盖」的全部实现，读代码的人要能一眼数完十三枚。
func overlayStyle(earlier, later ParaStyle) ParaStyle {
	out := earlier
	if later.Bold != nil {
		out.Bold = later.Bold
	}
	if later.Italic != nil {
		out.Italic = later.Italic
	}
	if later.Underline != nil {
		out.Underline = later.Underline
	}
	if later.Strike != nil {
		out.Strike = later.Strike
	}
	if later.Size != nil {
		out.Size = later.Size
	}
	if later.Family != nil {
		out.Family = later.Family
	}
	if later.Color != nil {
		out.Color = later.Color
	}
	if later.Align != nil {
		out.Align = later.Align
	}
	if later.LinePct != nil {
		out.LinePct = later.LinePct
	}
	if later.SpaceBefore != nil {
		out.SpaceBefore = later.SpaceBefore
	}
	if later.SpaceAfter != nil {
		out.SpaceAfter = later.SpaceAfter
	}
	if later.Bullet != nil {
		out.Bullet = later.Bullet
	}
	if later.Indent != nil {
		out.Indent = later.Indent
	}
	return out
}

// slidePartsIn 放映序里的 part 名。判据住在 ooxml.PresentationSlides（那里写了为什么只认 sldIdLst）。
func slidePartsIn(a *ooxml.Archive) []string {
	var out []string
	for _, s := range ooxml.PresentationSlides(a) {
		out = append(out, s.Part)
	}
	return out
}

// deckWriter 一趟改动：先把每个落点的字节全部算好挂着，最后一次性 splice + 落盘。
//
// 偏移一律对着**打开时**的原始字节算。中途若有人拿改过的字节重算偏移，
// 后面的替换就整体错位——而那正是这套字节改写唯一防不住的错。
type deckWriter struct {
	a     *ooxml.Archive
	parts []string
	rep   *StyleReport
	// reps 每个 part 一串替换；raws 存那份原始字节（splice 要拿原文当底）。
	reps  map[string][]ooxml.Replacement
	raws  map[string][]byte
	order []string // part 的先后：报错文案与账都要稳定，不能跟着 map 迭代走
}

// plan 一条改动算成一段替换。所有取值校验都在这一步，成则记账、败则整批不落盘。
func (w *deckWriter) plan(anchor string, st ParaStyle) error {
	if st.Empty() {
		return rejectf("%s 那一条里一个字段都没给（至少要点名一项：bold／align／bullet…）", anchor)
	}
	slideNo, paraNo, err := parseDeckAnchor(anchor)
	if err != nil {
		return err
	}
	if slideNo > len(w.parts) {
		return rejectf("这份演示只有 %d 张幻灯片，没有 %s", len(w.parts), anchor)
	}
	part := w.parts[slideNo-1]
	raw, ok := w.a.Data(part)
	if !ok {
		return rejectf("第 %d 张幻灯片的 part %s 不在这份包里", slideNo, part)
	}
	paras, _, err := ooxml.PptxAddressableParaSpans(raw)
	if err != nil {
		return fmt.Errorf("第 %d 张幻灯片的段落枚举失败：%w", slideNo, err)
	}
	if paraNo > len(paras) {
		return rejectf("第 %d 张只有 %d 个可寻址段落，没有 %s", slideNo, len(paras), anchor)
	}
	elems, _, err := ooxml.Scan(raw, nil)
	if err != nil {
		return fmt.Errorf("第 %d 张幻灯片解析失败：%w", slideNo, err)
	}
	p := paras[paraNo-1]
	ed, note, err := deckParaEdit(elems, p, anchor, st)
	if err != nil {
		return err
	}
	body, err := rewriteElem(raw, elems, p, ed)
	if err != nil {
		return fmt.Errorf("改 %s 那一段：%w", anchor, err)
	}
	if w.reps == nil {
		w.reps = map[string][]ooxml.Replacement{}
		w.raws = map[string][]byte{}
	}
	if _, seen := w.raws[part]; !seen {
		w.order = append(w.order, part)
		w.raws[part] = raw
	}
	w.reps[part] = append(w.reps[part], ooxml.Replacement{Start: p.Start, End: p.End, Text: body})
	if note != "" {
		w.rep.Warnings = append(w.rep.Warnings, note)
	}
	w.rep.Applied = append(w.rep.Applied, anchor)
	return nil
}

// commit 落盘：每个 part 一次 splice，整包一次 Save。
//
// 落盘前一条判据必须过：同一 part 里的替换区间**两两不相交**。相交说明有两个落点套在一起
// （段落嵌段落——文件里真能出现这种形状），而 Splice 是倒序应用的，相交时后一条会把前一条
// 的结果整段盖掉：改了两段而只落了一段，响应的 applied 里却写着两枚。
func (w *deckWriter) commit() error {
	if len(w.rep.Applied) == 0 {
		return nil // 一条都没落地就不碰原件
	}
	for _, part := range w.order {
		reps := w.reps[part]
		sort.SliceStable(reps, func(i, j int) bool { return reps[i].Start < reps[j].Start })
		for i := 1; i < len(reps); i++ {
			if reps[i].Start < reps[i-1].End {
				return rejectf("两个落点套在一起（%s），这一批不落盘：样式一次只改一段的范围", part)
			}
		}
		w.a.Put(part, ooxml.Splice(w.raws[part], reps))
	}
	if err := w.a.Save(); err != nil {
		return fmt.Errorf("样式已并进内存但落盘失败（原件未改动）：%w", err)
	}
	return nil
}

// parseDeckAnchor 把 s:张号.p:段号 拆成两个 1 基数。
//
// 记法与 docproc 那条改字同源，但不共用函数（本文件头写了这条取舍）。run 级后缀**不收**：
// 页面上点的是一整段，而 run 级样式在本引擎里没有对应的出口——收下再静默忽略就是画一枚假旋钮。
func parseDeckAnchor(s string) (int, int, error) {
	t := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "<!--"), "-->"))
	if !strings.HasPrefix(t, "s:") {
		return 0, 0, rejectf("锚点 %q 形状不对，期望 s:张号.p:段号", s)
	}
	head, rest, hasPara := strings.Cut(strings.TrimPrefix(t, "s:"), ".")
	slideNo, err := deckOneBased(head, "幻灯片号", s)
	if err != nil {
		return 0, 0, err
	}
	if !hasPara {
		return 0, 0, rejectf("锚点 %q 没指到段落：一张幻灯片里有多个段落，样式必须写成 s:%d.p:段号", s, slideNo)
	}
	paraPart, tail, hasRun := strings.Cut(rest, ".")
	if hasRun && strings.TrimSpace(tail) != "" {
		return 0, 0, rejectf("样式那一层只到段落，认不出 %q 里多出来的那一段（这一族的字符格式随整段一起改）", s)
	}
	if !strings.HasPrefix(paraPart, "p:") && !strings.HasPrefix(paraPart, "p：") {
		return 0, 0, rejectf("锚点 %q 形状不对：第二段要写成 p:段号", s)
	}
	num := strings.TrimLeft(strings.TrimPrefix(paraPart, "p"), ":：")
	paraNo, err := deckOneBased(num, "段落号", s)
	if err != nil {
		return 0, 0, err
	}
	return slideNo, paraNo, nil
}

// deckOneBased 张号与段号都从 1 起（与 PowerPoint 界面的「第几张第几段」对齐）。
// 解析失败必须报错，不许默认成 0——默认成 0 会把样式打到每张的第一段上。
func deckOneBased(s, what, anchor string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, rejectf("锚点 %q 的%s不是整数（收到 %q）", anchor, what, s)
	}
	if n < 1 {
		return 0, rejectf("锚点 %q 的%s从 1 开始（与幻灯片界面编号一致），写成了 %d", anchor, what, n)
	}
	return n, nil
}

// ──── 改动的规格：属性与子元素两层，递归到 srgbClr 那第三层为止 ────

// attrEdit 一枚属性的下场。drop＝删掉那一行。
//
// 「取消」在这一族里到底删不删属性是有分别的，而且两族各走一边：
// 开关（b／i）与下划线（u）写**明值 0／none**，删属性会把决定权交回继承链，
// 而母版的标题样式常写着粗体、正文样式常写着单线——删了就等于「取消」变成了「没主见」；
// 而对齐（algn）没有「取消」这一档，页面上那枚「交回缺省」要的就是删属性。
type attrEdit struct {
	name  string // 属性名按文件里的写法（这一族全是无前缀的：b／i／u／sz／strike／algn／typeface／val／char）
	value string
	drop  bool
}

// childEdit 一类子元素的下场，按 local 名定位。
type childEdit struct {
	// local 子元素的 local 名（不带前缀；前缀从被改写那枚元素自己抄，见 rewriteElem）。
	local string
	// drop 已存在的这一类整段删掉。与 merge 同时给时 drop 优先。
	drop bool
	// merge 已存在→就地并（递归）；不存在→按这一份规格新建。nil＝这一类不归本次改动管。
	merge *nodeEdit
	// each 每一枚同名子元素都并（a:p 下面有好几个 a:r 就是这个形状）。
	// 带着这一枚就**不会新建**：给「每个 run」的改动在没有 run 的段落里凭空造一枚 a:r，
	// 那是往文档里塞一个空文字，而用户只是点了加粗。
	each bool
}

// nodeEdit 一枚元素的合并改写规格：属性若干 + 子元素若干。
type nodeEdit struct {
	attrs    []attrEdit
	children []childEdit
}

// deckParaEdit 造出「改这一段」的完整规格，并回一句说明（没有说明回空串）。
//
// 字符级那七枚落在每个 run 的 a:rPr 上；这一段**没有 run** 时落到 a:pPr/a:defRPr——
// 那是 PowerPoint 自己在空段落上的做法（光标处的格式写着 defRPr，随后打进去的字才带上它）。
// 不拒掉而是改落点并在账上点名：回一句「这一段没有文字」是废话，而用户那一档加粗确实定下来了。
func deckParaEdit(elems []ooxml.Element, p ooxml.Element, anchor string, st ParaStyle) (*nodeEdit, string, error) {
	runEd, err := runLevelEdit(st)
	if err != nil {
		return nil, "", err
	}
	paraEd, err := paraLevelEdit(st)
	if err != nil {
		return nil, "", err
	}
	if paraEd == nil {
		paraEd = &nodeEdit{}
	}
	hasRuns := paraHasRuns(elems, p)
	note := ""
	if st.hasRunLevel() && !hasRuns {
		defEd, derr := runLevelEdit(st)
		if derr != nil {
			return nil, "", derr
		}
		paraEd.children = append(paraEd.children, childEdit{local: "defRPr", merge: defEd})
		note = anchor + " 那一段里没有文字：字符样式写进了段落默认值（a:pPr/a:defRPr），随后打进去的字会带上它"
	}
	root := &nodeEdit{}
	if len(paraEd.attrs) > 0 || len(paraEd.children) > 0 {
		root.children = append(root.children, childEdit{local: "pPr", merge: paraEd})
	}
	if runEd != nil && hasRuns {
		// 字符级那七枚住在 **a:rPr** 里，不在 <a:r> 自己身上：直接把 runEd 当 a:r 的规格，
		// 症状是 b="1" 落到 <a:r b="1">（规范里没有这一枚属性，PowerPoint 整段忽略），
		// 而页面上看着加粗了——因为预览读的是我们自己那份字节。
		// 外面这一层带 each（每个 run 都要，且没有 run 就绝不新建），里面那层 rPr 不带
		// （文件里没写 rPr 的 run 是合法的，那时按规格新建一枚，排在 <a:t> 之前）。
		runWrap := &nodeEdit{children: []childEdit{{local: "rPr", merge: runEd}}}
		root.children = append(root.children,
			childEdit{local: "r", merge: runWrap, each: true},
			childEdit{local: "fld", merge: runWrap, each: true})
	}
	return root, note, nil
}

// paraHasRuns 这一段有没有承载文字的 run（a:r 或 a:fld）。a:br 不算：它没有 rPr 出口，
// 而 docproc 那条改字同样不把 br 当成一个 run（见 impl 的 pptxRuns 那段理由）。
func paraHasRuns(elems []ooxml.Element, p ooxml.Element) bool {
	for _, c := range directChildren(elems, p) {
		if c.Local == "r" || c.Local == "fld" {
			return true
		}
	}
	return false
}

// runLevelEdit 字符级那七枚 → 一枚 a:rPr／a:defRPr 的规格。没点名的字段一条都不产。
func runLevelEdit(st ParaStyle) (*nodeEdit, error) {
	var ed nodeEdit
	if st.Bold != nil {
		ed.attrs = append(ed.attrs, attrEdit{name: "b", value: deckOnOff(*st.Bold)})
	}
	if st.Italic != nil {
		ed.attrs = append(ed.attrs, attrEdit{name: "i", value: deckOnOff(*st.Italic)})
	}
	if st.Underline != nil {
		u, err := deckUnderline(*st.Underline)
		if err != nil {
			return nil, err
		}
		ed.attrs = append(ed.attrs, attrEdit{name: "u", value: u})
	}
	if st.Strike != nil {
		v := "noStrike"
		if *st.Strike {
			v = "sngStrike"
		}
		ed.attrs = append(ed.attrs, attrEdit{name: "strike", value: v})
	}
	if st.Size != nil {
		if *st.Size <= 0 || *st.Size > 409 {
			return nil, rejectf("字号要在 1 到 409 磅之间（收到 %v）", *st.Size)
		}
		ed.attrs = append(ed.attrs, attrEdit{name: "sz", value: itoaHundredths(*st.Size)})
	}
	if st.Family != nil {
		fam := strings.TrimSpace(*st.Family)
		if fam == "" {
			return nil, rejectf("字体名不能是空串（要回主题缺省就别点这一项）")
		}
		// latin 与 ea 同时写：预览读的是 latin 优先（见 text.go 的 rPrProps），
		// 而 PowerPoint 对中日韩字形看 ea。只写 latin 的症状是「页面上换了字体、放映时没换」。
		one := &nodeEdit{attrs: []attrEdit{{name: "typeface", value: fam}}}
		ed.children = append(ed.children,
			childEdit{local: "latin", merge: one},
			childEdit{local: "ea", merge: one})
	}
	if st.Color != nil {
		hex := strings.TrimSpace(*st.Color)
		if hex == "" {
			// 取消颜色＝把这一层写死的填充全删掉，交回继承链。留着 solidFill 就是「按了没生效」。
			ed.children = append(ed.children,
				dropLocals("solidFill", "noFill", "gradFill", "blipFill", "pattFill", "grpFill")...)
		} else {
			v, cerr := normalizeDeckColor(hex)
			if cerr != nil {
				return nil, cerr
			}
			ed.children = append(ed.children, dropLocals("noFill", "gradFill", "blipFill", "pattFill", "grpFill")...)
			// 里面那枚颜色元素先删别种再并 srgbClr：solidFill 里同时有 schemeClr 与 srgbClr 时
			// PowerPoint 只认头一枚，于是「点了蓝、落下去还是主题黑」。
			ed.children = append(ed.children, childEdit{local: "solidFill", merge: &nodeEdit{
				children: append(dropLocals("schemeClr", "sysClr", "prstClr", "hslobClr"),
					childEdit{local: "srgbClr", merge: &nodeEdit{attrs: []attrEdit{{name: "val", value: v}}}}),
			}})
		}
	}
	if len(ed.attrs) == 0 && len(ed.children) == 0 {
		return nil, nil
	}
	return &ed, nil
}

// paraLevelEdit 段落级那六枚 → 一枚 a:pPr 的规格。
func paraLevelEdit(st ParaStyle) (*nodeEdit, error) {
	var ed nodeEdit
	if st.Align != nil {
		a := strings.TrimSpace(*st.Align)
		if a == "" {
			ed.attrs = append(ed.attrs, attrEdit{name: "algn", drop: true})
		} else {
			v, err := deckAlign(a)
			if err != nil {
				return nil, err
			}
			ed.attrs = append(ed.attrs, attrEdit{name: "algn", value: v})
		}
	}
	if st.Indent != nil {
		pt := *st.Indent
		if pt < 0 || pt > 500 {
			return nil, rejectf("左缩进要在 0 到 500 磅之间（收到 %v）", pt)
		}
		ed.attrs = append(ed.attrs, attrEdit{name: "marL", value: itoaEmu(pt)})
	}
	if st.LinePct != nil {
		pct := *st.LinePct
		if pct < 10 || pct > 1000 {
			return nil, rejectf("行距要在 10%% 到 1000%% 之间（收到 %v）", pct)
		}
		// lnSpc 里的 spcPts 先删：两枚同写时 PowerPoint 认头一枚，而我们新写的 spcPct 排在后面，
		// 于是页面上改了、放映时按旧的绝对磅值走。
		ed.children = append(ed.children, childEdit{local: "lnSpc", merge: &nodeEdit{
			children: append(dropLocals("spcPts"),
				childEdit{local: "spcPct", merge: &nodeEdit{attrs: []attrEdit{{name: "val", value: itoaThousandths(pct)}}}}),
		}})
	}
	if st.SpaceBefore != nil {
		v, err := deckSpacingPt(*st.SpaceBefore, "段前距")
		if err != nil {
			return nil, err
		}
		ed.children = append(ed.children, childEdit{local: "spcBef", merge: v})
	}
	if st.SpaceAfter != nil {
		v, err := deckSpacingPt(*st.SpaceAfter, "段后距")
		if err != nil {
			return nil, err
		}
		ed.children = append(ed.children, childEdit{local: "spcAft", merge: v})
	}
	if st.Bullet != nil {
		if *st.Bullet {
			// 配符号字体而不只配 buChar：buChar 缺 buFont 时画出来用的是各版本不一的缺省字体，
			// 页面上那枚圆点与放映时那枚就不一定是同一个字符的形状。
			ed.children = append(ed.children, dropLocals("buNone", "buAutoNum")...)
			ed.children = append(ed.children,
				childEdit{local: "buFont", merge: &nodeEdit{attrs: []attrEdit{{name: "typeface", value: "Arial"}}}},
				childEdit{local: "buChar", merge: &nodeEdit{attrs: []attrEdit{{name: "char", value: "•"}}}})
		} else {
			ed.children = append(ed.children, dropLocals("buFont", "buChar", "buAutoNum")...)
			ed.children = append(ed.children, childEdit{local: "buNone", merge: &nodeEdit{}})
		}
	}
	if len(ed.attrs) == 0 && len(ed.children) == 0 {
		return nil, nil
	}
	return &ed, nil
}

// deckSpacingPt 段前／段后距那一枚：单位磅，落 a:spcPts@val＝磅乘 100（与本包 spacingOf 反向）。
func deckSpacingPt(pt float64, what string) (*nodeEdit, error) {
	if pt < 0 || pt > 1000 {
		return nil, rejectf("%s要在 0 到 1000 磅之间（收到 %v）", what, pt)
	}
	return &nodeEdit{children: append(dropLocals("spcPct"),
		childEdit{local: "spcPts", merge: &nodeEdit{attrs: []attrEdit{{name: "val", value: itoaHundredths(pt)}}}})}, nil
}

// dropLocals 一串「这一类子元素整段删掉」。写成 helper 而不是逐枚展开：互斥那一族有六七个成员，
// 展开六遍就会有一处漏掉一个成员，而漏掉的成员不报错——它只是把新写的颜色盖在后面。
func dropLocals(names ...string) []childEdit {
	out := make([]childEdit, 0, len(names))
	for _, n := range names {
		out = append(out, childEdit{local: n, drop: true})
	}
	return out
}

// deckOnOff DrawingML 开关的字面值：1／0。文件里 PowerPoint 自己就写这两个数，跟着它写。
func deckOnOff(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// deckUnderline 页面的币种（single／double／空）→ DrawingML 的 ST_TextUnderlineType。
// 只认这三档是刻意的取值域：文件里还有 wavy／dotted 那一族，而页面上那一枚下拉只有三项，
// 收下第五种写法就是画一枚点不到的假旋钮。
func deckUnderline(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "none":
		return "none", nil
	case "single":
		return "sng", nil
	case "double":
		return "dbl", nil
	}
	return "", rejectf("下划线只认 single／double／空（收到 %q）", s)
}

// deckAlignWords 页面上那一排对齐钮的取值域，也是**唯一**一份「页面词 → ST_TextAlignType」的表。
//
// 为什么收成一张表而不是 switch：这一族的五个词由三处读者要——本格落盘、页面上那五枚钮
// （15i 的 alignBtn），以及围栏 ⑲ 比对的「页面上按得出的那一档引擎认不认」。写成 switch 之后
// 另两处只能各抄一遍，抄错的那一处不会让任何请求变红：页面上多一枚钮发一个引擎不认的词，
// 用户看到的是「点了只回一句对齐只认…」。
// 与本包 alignOf（读侧那一支）严格互逆：预览发出去的那五个 CSS 词原样发回来必须落回同一档。
var deckAlignWords = map[string]string{
	"left":          "l",
	"center":        "ctr",
	"right":         "r",
	"justify":       "just",
	"space-between": "dist",
}

// DeckAlignWords 页面词那五个（升序）。给围栏 ⑲ 现问，不给它抄清单的机会。
func DeckAlignWords() []string {
	out := make([]string, 0, len(deckAlignWords))
	for w := range deckAlignWords {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

// deckAlign 页面的币种 → DrawingML 的 algn。空串不在表里：它走的是「删掉 algn，交回继承链」那一条，
// 由调用方（paraLevelEdit）单独判。
func deckAlign(s string) (string, error) {
	if v, ok := deckAlignWords[strings.ToLower(strings.TrimSpace(s))]; ok {
		return v, nil
	}
	return "", rejectf("对齐只认 %s／空（收到 %q）", strings.Join(DeckAlignWords(), "／"), s)
}

// normalizeDeckColor 收 #RRGGBB、RRGGBB 与那串 AARRGGBB，落成**大写 6 位** hex。
//
// 尺子与本包读侧的 normHex 同一枚（8 位就剥掉前两位 alpha），两边同口径，写出去的颜色才读得回来。
// 落 srgbClr 而不是 schemeClr：用户点的是一枚**具体颜色**，主题色号是另一件事——
// 写 schemeClr 会让「用户点了蓝、改了主题之后这一行字跟着变色」变成一条他没许过的承诺。
func normalizeDeckColor(in string) (string, error) {
	hex := normHex(strings.TrimPrefix(strings.TrimSpace(in), "#"))
	if hex == "" {
		return "", rejectf("色号应为 #RRGGBB（收到 %q）", in)
	}
	return strings.ToUpper(hex), nil
}

// itoaHundredths 磅 → 百分之一磅那串整数（18.5 → "1850"）。四舍五入：页面上那枚数字框
// 允许打 18.333，而文件里只能落整数——留着小数点写进去是非法的 sz。
func itoaHundredths(pt float64) string {
	return strconv.FormatInt(int64(math.Round(pt*100)), 10)
}

// itoaThousandths 百分数 → 千分比×100 那串整数（120 → "120000"）。
func itoaThousandths(pct float64) string {
	return strconv.FormatInt(int64(math.Round(pct*1000)), 10)
}

// itoaEmu 磅 → EMU 那串整数（18 → "228600"）。DrawingML 的 marL／indent 吃 EMU，
// 与本包 emuToPt（nums.go:41，除以 12700）互逆。
func itoaEmu(pt float64) string {
	return strconv.FormatInt(int64(math.Round(pt*12700)), 10)
}
