package tplimport

// templatize.go：本地结构层的**合成**那一半——把 structure.go 认出的同构章节族折成 {{range}}，
// 在此过程中「变」的位置挖成字段、「不变」的位置原样留成字面量，并把其余实例的文字抽进数据。
// 章节**对不齐**（只有部分章节才有的那一段）那一形住在 templatize_aligned.go。
//
// 它替代的是旧形状里「模型重写整份模板」那一趟，也修掉了旧槽位层的两个致命计数问题
// （2026-10-26 用户裁定「不要全量模板化；第 1 章与第 2 章段落样式字号都一致的，就用循环模板来实现」）：
//   · 旧 Slotize 给每一处「只有一个文本子节点」的位置都打槽交模型起名，实测一份 250KB 协议文档
//     有 1195 处（名额 slotMax=400 装不下），结果栏目几百个、循环零个；
//   · 新形状把模型的活缩到一件：**给机器名 f1/f2… 起个人话名**。版式字节、{{range}}、数据全在本地。
//
// 五条承重口径，改这一族前先读：
//  1. **变量性由差分证明，不由猜**。同一位置上各实例的文字不相等 ⇒ 它是数据位（挖成字段）；
//     逐字相等 ⇒ 它是字面量，一个字节都不动。这一条从机制上堵死「表头/固定文案被挖成 {{.field9}}」
//     那种事故：旧层靠白名单拦（`<th>` 不打槽，而 wordproc 根本不发 th，那条闸是死的），
//     这一层靠证据拦。
//  2. **一段连续同版式的块 ≥2 枚就是循环**，无论是「同族各实例里的这一段」还是「一张表里的这些行」。
//     样板只留第一枚当条目模板、包一层内层 {{range}}，其余实例的每一枚都成为一条数据。
//     字段数是**每条目一份**而不是每实例一份：9x9 表得到「1 个循环 × 9 个字段」，不是 81 个字段。
//     唯一的例外（mixedRun）：各实例此位枚数相同、且逐位一比既有全等位又有不等位 ⇒ 那是
//     「一具固定结构里夹着固定文案」，改走固定位逐枚裁决，那句全等的说明留在模板上当字面量。
//  3. **列表位的差分要跨全部条目算**，不是逐条目单独算。逐条单独算的话每条都「只有自己一个值」，
//     口径 1 会判它不变 ⇒ 循环里一个字都没挖出来，N 条数据渲染成同一个字。
//     这是本轮最容易写错的一处，structure_quality_test.go 的往返闸门只认「渲染文本 == 原文本」。
//  4. **合族只合叶子章节**：某章还管辖着子章节时，删掉它的非样板节点会连带删掉子章节的正文
//     （子章节的节点在文档序上落在父章的范围内，只是不在父章自己的块清单里）。
//     宁可少合族也不制造「内容没了但回执说成功」的丢稿——不合族的最坏后果只是栏目多。
//  5. **结构不齐的位置整块并成一格**（各实例这处的内容位数不等，或压根没有内容位）。
//     代价是那一段的内联标记（加粗、颜色）在渲染结果里消失，文字一个字不丢；
//     计入 Report.Collapsed 并点名所在块，据此能量出「这趟并了几次」。
//
// ⚠ 这一层不判「像不像模板」、不调模型、不落盘：产出是「一份模板 + 一份数据 + 一份候选改名清单」，
//    模型改名如何回灌进字段名住在调用方（分工见 import.go 口径 1）。

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// listMinRun 连续同版式的块达到几枚就折成循环位。
//
// 取 2 而不是旧骨架层的 4（skeletonFoldAt）：那一层折的是「给模型看的输入体积」，
// 判错了只是少给点上下文；这一层折的是**落盘模板的形状**，两枚同版式相邻块
// （表格的头两行数据、并列的两条要点）本来就是要重复的条目，留成两坨死内容才是被否掉的老形状。
// 唯一的例外见 mixedRun：各实例此位枚数相同、且逐位一比既有全等位又有不等位时，
// 这一段不是「同一条重复了 n 次」，而是「一具固定结构里夹着固定文案」，改走固定位。
const listMinRun = 2

// Candidate 一个待起名的位置（机器名 + 证据）。模型只能在候选集里改名，不能新增栏、不能造循环。
type Candidate struct {
	// Path 数据里的全路径机器名，例如 "fam1.f3"、"fam1.list2.f7"。
	Path string
	// Kind 这一格的身份：heading / block / row / cell（由所在块的标签与 data-kind 决定）。
	Kind string
	// Text 样板里那句话（截到 40 字）——模型据它起名，也是人核对候选对不对的唯一依据。
	Text string
	// Instances 这一格在数据里被填了几次（族实例数 × 所在循环条目数）。
	// 它是「没有全量模板化」的量化证据：循环项里的字段，Instances 等于条目总数而不是 1。
	Instances int
	// Why 一句人话理由（差分证据：几枚实例在这处给了几个不同的值）。
	Why string
}

// Report 一趟合成的账面，数字全部现算、可复跑。
type Report struct {
	Sections      int // 认出的章节数
	DistinctRoles int // 全文不同版式身份数
	Families      int // 合并成的族数（严格同键 + 对齐出来的两型都算）
	Aligned       int // 其中按 role 序列**对齐**出来的族数（成员之间各缺几处、各多几处那一型）
	Segments      int // 落 {{with}} 的可选段数（只有部分章节有的那些位置）
	SkippedNested int // 因「成员含子章节」放弃的候选族数（口径 4）
	Loops         int // {{range}} 总层数（族循环 + 内层循环）
	Lists         int // 内层循环位数
	Vars          int // 挖出的字段数
	Literals      int // 差分证明不变、原样留着的位置数
	Collapsed     int // 口径 5：结构不齐、整块并成一格的位置数
	Merged        int // 被折掉、文字进了数据的非样板章节块数
	Blocks        int // 全文原子块数
	Leaves        int // 全文内容位数（旧层在这里打 1195 个槽）
	BeforeBytes   int // 输入 HTML 字节
	AfterBytes    int // 合成后模板字节（含 {{range}}，不含数据）
}

// Plan 一趟合成的产出。
type Plan struct {
	// Applied 是否真的合成了。false＝这份文档没有可合并的同构章节，Template 逐字等于输入。
	Applied bool
	// Template 合成后的 HTML（带 {{range}} 与 {{.字段}}），可直接交给 render。
	Template string
	// Data 与 Template 一一对应的数据：族名 → 章节实例数组 → 字段/嵌套条目数组。
	Data map[string]any
	// Cands 待改名清单，顺序＝字段在文档里出现的顺序。
	Cands []Candidate
	// Report 账面。
	Report Report
}

// String 账面那一行人话（进日志与回执）。
//
// 每个数都能被 structure_quality_test.go 那本判据现算复跑：它们是「这趟到底模板化了什么」
// 唯一的对外形状——不说循环数与字面量数，用户没法分辨这份产出是合成过的还是全量摊平的。
func (r Report) String() string {
	i := strconv.Itoa
	return "章=" + i(r.Sections) + "|版式=" + i(r.DistinctRoles) +
		"|族=" + i(r.Families) + "(对齐" + i(r.Aligned) + "、弃" + i(r.SkippedNested) + ")" +
		"|可选段=" + i(r.Segments) +
		"|循环=" + i(r.Loops) + "(内层" + i(r.Lists) + ")" +
		"|字段=" + i(r.Vars) + "|字面=" + i(r.Literals) + "|并格=" + i(r.Collapsed) +
		"|内容位=" + i(r.Leaves) + "|折掉块=" + i(r.Merged) +
		"|字节=" + i(r.BeforeBytes) + "→" + i(r.AfterBytes)
}

// Templatize 把一份排好的 HTML 就地折成「模板 + 数据 + 候选清单」。
//
// 认不出结构时回 Applied=false 且 Template＝原文：这一层的失败形状只有「什么都没做」一种，
// 调用方据此走老路，不该因此多出一种错误。
func Templatize(doc string) (*Plan, error) {
	st, err := AnalyzeStructure(doc)
	if err != nil {
		return nil, err
	}
	p := &templatizer{data: map[string]any{}, rep: Report{
		Sections: len(st.Sections), DistinctRoles: len(st.rolesSeen),
		Blocks: st.blockCount, Leaves: st.leafCount, BeforeBytes: len(doc),
	}}

	// 口径 4：先记下谁有孩子，带孩子的成员所在的族整体放弃。
	hasChild := map[*Section]bool{}
	for _, s := range st.Sections {
		if s.Parent != nil {
			hasChild[s.Parent] = true
		}
	}
	// 第一趟：同构章节族（≥2 枚实例）折成外层循环。
	folded := map[*Section]bool{}
	for _, f := range st.Families() {
		nested := false
		for _, m := range f.Members {
			if hasChild[m] {
				nested = true
				break
			}
		}
		if nested {
			p.rep.SkippedNested++
			continue
		}
		f.Key = "fam" + strconv.Itoa(len(p.families)+1)
		p.families = append(p.families, f)
		for _, m := range f.Members {
			folded[m] = true
		}
		p.foldFamily(f)
	}
	// 第一趟半：**对齐成族**（2026-10-27 用户裁定「模板取的章节范围不对」）。
	// 严格族键要求 run 压缩序列逐位同 role，于是真机那份接口文档里 3.1~3.7 七章
	// （同一套版式、公共位 6/7，只因某一章多一段「返回码说明」）一章都没折，面板上仍是七坨字面量。
	// 这一趟把没被严格折掉的相邻同级章按 role 序列对齐：公共位照旧逐位差分，
	// 只有部分章节有的那些位置落 {{with}} 可选段、数据嵌到段名下。口径 4 在这一趟照样生效。
	for _, f := range st.AlignedFamilies(folded) {
		nested := false
		for _, m := range f.Members {
			if hasChild[m] {
				nested = true
				break
			}
		}
		if nested {
			p.rep.SkippedNested++
			continue
		}
		f.Key = "fam" + strconv.Itoa(len(p.families)+1)
		p.families = append(p.families, f)
		for _, m := range f.Members {
			folded[m] = true
		}
		p.foldAlignedFamily(f)
	}
	// 第二趟：**每一章单独也过一遍**——章与章不同构时（实测床带 6 枚接口章的参数表列数不同，
	// 按口径「只有版式等值才合族」合不起来），章内那一大串同形状的表行依然是可重复条目，
	// 照样该折成循环。只有一枚实例的章节不做逐位差分（一处只有一个取值，没有任何证据说它可变，
	// 留成字面量正是「不要全量模板化」），只有成段的同版式块与表行会折出内层循环。
	for _, sec := range st.Sections {
		if folded[sec] || len(sec.runs) == 0 || hasChild[sec] {
			continue
		}
		p.foldStandalone(sec)
	}
	if len(p.families) == 0 && p.rep.Lists == 0 {
		return &Plan{Applied: false, Template: doc, Report: p.rep}, nil
	}
	out, err := RenderStructureRoot(st)
	if err != nil {
		return &Plan{Applied: false, Template: doc, Report: p.rep}, nil
	}
	p.rep.AfterBytes = len(out)
	p.rep.Loops = p.rep.Families + p.rep.Lists
	return &Plan{Applied: true, Template: out, Data: p.data, Cands: p.cands, Report: p.rep}, nil
}

// templatizer 一趟合成的记账本：机器字段号、候选清单、账面都在这里长。
type templatizer struct {
	data     map[string]any
	cands    []Candidate
	rep      Report
	next     int      // 机器字段号，文档级递增，保证 f7 在全篇唯一
	prefix   []string // 当前所在的循环名栈，用来拼候选路径
	families []*Family
}

// newVar 取下一个机器字段名。
func (p *templatizer) newVar() string {
	p.next++
	return "f" + strconv.Itoa(p.next)
}

// path 候选路径：族名 + 循环名栈 + 字段名。
func (p *templatizer) path(fam, name string) string {
	var seg []string
	if fam != "" { // 空族名＝这一位在根对象上（章节没跟任何同构兄弟合并）
		seg = append(seg, fam)
	}
	seg = append(seg, p.prefix...)
	seg = append(seg, name)
	return strings.Join(seg, ".")
}

// foldFamily 折一族：逐位对齐成员的块段，把各成员的文字抽进 items，树上只留样板那一章。
func (p *templatizer) foldFamily(f *Family) {
	p.rep.Families++
	items := make([]map[string]any, len(f.Members))
	for i := range items {
		items[i] = map[string]any{}
	}
	// 族键相同 ⇒ 各成员的 run 压缩序列逐位同 role，位置对齐是有保证的（structure.go 口径 1）。
	for pos := range f.Sample.seq {
		var units [][]*Unit
		for _, m := range f.Members {
			if pos < len(m.runs) {
				units = append(units, m.runs[pos])
			} else {
				units = append(units, nil)
			}
		}
		p.foldRun(f.Key, units, items)
	}
	p.data[f.Key] = anySlice(items)

	// 非样板实例的节点从树上摘掉（口径 4 保证这里不会连坐子章节），文字已经在上面那趟里进了数据。
	for _, m := range f.Members[1:] {
		us := m.units()
		// 摘之前先把「这章站在哪张纸上」记下来：detach 之后节点就没有父了，想删壳也找不到起点。
		// 一章跨两张纸时两个宿主都要查，所以按出现序去重收齐。
		var hosts []*html.Node
		seenHost := map[*html.Node]bool{}
		for _, u := range us {
			if h := u.Node.Parent; h != nil && !seenHost[h] {
				seenHost[h] = true
				hosts = append(hosts, h)
			}
		}
		for _, u := range us {
			detach(u.Node)
			p.rep.Merged++
		}
		for _, h := range hosts {
			p.pruneBlankUp(h)
		}
	}
	// 外层包 range：{{range}} 在样板第一段之前、{{end}} 在最后一段之后。
	// 落在不同的 <section> 里也没关系——模板是**一条文本流**，动作配对看的是文本先后而不是 DOM 嵌套，
	// 中间夹着的 </section><section> 只会成为循环体的一部分。
	//
	// 首尾只认**还挂在树上的**那两枚：内层循环在上一趟里已经把样板多余的同版式块摘掉了，
	// 拿它当锚点会「找不到父节点」，于是整族不包 range——数据里有两枚实例、模板上却没有 range，
	// {{.f3}} 落到根对象上读出空值，那一族的正文整段消失（真机普查里丢了 462 字）。
	var att []*html.Node
	for _, u := range f.Sample.units() {
		if u.Node != nil && u.Node.Parent != nil {
			att = append(att, u.Node)
		}
	}
	if len(att) > 0 {
		wrapRange(att[0], att[len(att)-1], f.Key)
		p.prune(att[0])
	}
}

// foldStandalone 只折这一章内部的重复段，不包外层 range、不删任何节点。
//
// 数据直接挂在这份 Plan 的根上（dests 只有一枚、就是根对象），于是键名就是 listN：
// {{range .list3}} 与 {{range .fam1}} 同层，面板与下游读的都是同一份 JSON 根。
func (p *templatizer) foldStandalone(sec *Section) {
	root := p.data
	for pos := range sec.seq {
		p.foldRun("", [][]*Unit{sec.runs[pos]}, []map[string]any{root})
	}
}

// foldRun 对齐一个位置上的块段：口径 2 在此裁决它是循环位还是固定位。
//
// units[i] 是第 i 枚实例在该位置的那一段（同 role 的连续块）。
// 循环位的条目模板取 units[0][0]（样板那一段的第一枚），其余各枚（含样板自己的第二枚起）删掉。
//
// 两件事要分开问：**位置对得上吗**（各实例此位枚数相同）与**这一段是同类条目吗**（见 splitRun）。
func (p *templatizer) foldRun(fam string, units [][]*Unit, dests []map[string]any) {
	n := len(units[0])
	if n == 0 {
		return // 样板这一位是空的：各实例同位即使有内容也不折（族键相同 ⇒ 不会走到这里，留作硬护栏）
	}
	same := true
	for _, u := range units[1:] {
		if len(u) != n {
			same = false
			break
		}
	}
	// 表格的列是**位置**，不是「同一段重复了几次」：一个 role 的连续三列是三个栏目，
	// 折成循环位会把表头的字面量挖成字段（实测「名称/类型」那一行被整个折进 listN）。
	// 列数不齐时逐位对不上，才只剩循环位这一种形状。
	if units[0][0].Kind == UnitCell {
		if same {
			p.foldSlots(fam, units, dests, 0, n)
		} else {
			p.foldLoop(fam, units, dests)
		}
		return
	}
	// 枚数齐 ⇒ 按意义逐段裁：真正的并列条目成环，空行、孤立符号与「标签：值」那一类落固定位。
	if same {
		for _, g := range splitRun(units, n) {
			if g.list {
				p.foldLoop(fam, sliceRun(units, g.from, g.to), dests)
			} else {
				p.foldSlots(fam, units, dests, g.from, g.to)
			}
		}
		return
	}
	// 枚数不齐 ⇒ 位置对不上，没有「逐位」可裁，只剩整段循环这一种形状。
	p.foldLoop(fam, units, dests)
}

// foldSlots 逐位落固定位：区间 [from,to) 上每一枚走差分裁决（各实例全等留字面，不等挖字段）。
func (p *templatizer) foldSlots(fam string, units [][]*Unit, dests []map[string]any, from, to int) {
	for j := from; j < to; j++ {
		insts := make([]*Unit, len(units))
		for i := range units {
			insts[i] = units[i][j]
		}
		p.foldUnit(fam, insts[0], insts, dests)
	}
}

// foldLoop 整段做循环位：条目模板取 units[0][0]，其余各枚的节点摘掉、文字进条目数组。
func (p *templatizer) foldLoop(fam string, units [][]*Unit, dests []map[string]any) {
	list := p.newList()
	var items []*Unit
	var rows []map[string]any
	perMember := make([][]map[string]any, len(units))
	for i, us := range units {
		for _, u := range us {
			row := map[string]any{}
			items = append(items, u)
			rows = append(rows, row)
			perMember[i] = append(perMember[i], row)
		}
	}
	// 前缀只在循环体内有效：出了这一段，候选路径就该回到外层。
	p.prefix = append(p.prefix, list)
	p.foldUnit(fam, units[0][0], items, rows)
	p.prefix = p.prefix[:len(p.prefix)-1]
	for i := range units {
		// 条目数组挂在**该实例**那一份数据上（items[i] 与 units[i] 同一序）。
		if len(perMember[i]) == 0 {
			dests[i][list] = []any{}
			continue
		}
		dests[i][list] = anySlice(perMember[i])
	}
	// 树的形状：样板那一段只留第一枚，range 包住它。
	tmpl := units[0][0]
	for _, u := range units[0][1:] {
		detach(u.Node)
	}
	wrapRange(tmpl.Node, tmpl.Node, list)
}

// mixedRun 这一段同版式的块是不是「一具固定结构里夹着固定文案」。
//
// 只在各实例此位枚数相同（same）时问：逐位比各实例在那一位上的整块文字——
// **既有**各实例全等的一位、**又有**不等的一位 ⇒ 它是「第一段各章不同、第二段各章全等」那种段，
// 不是「同一段重复了 n 次」那种列表，该走固定位逐枚裁决（口径 1 在段落级生效）。
//
// 为什么旧形状要加这一句：旧裁决只看 n≥listMinRun 就折循环，于是一章里那句各章全等的固定说明
// 被当成列表的一条数据搬走，模板上那句字面量整个消失（实测一份三章 Word 落盘的模板里
// 「本章固定说明」出现 0 次——正是用户否掉的「全量模板化」在段落级的那个残留形状）。
// 全等与不等必须**同时**存在才改道：全等的一位都没有 ⇒ 那是真列表（9x9 表、逐条不同的列表项），
// 仍按口径 2 折循环，字段数才不会随条目数长。
func mixedRun(units [][]*Unit, from, to int) bool {
	var hasLit, hasVar bool
	for j := from; j < to; j++ {
		vals := make([]string, len(units))
		for i := range units {
			vals[i] = units[i][j].Text
		}
		if allEqual(vals) {
			hasLit = true
		} else {
			hasVar = true
		}
	}
	return hasLit && hasVar
}

// entryRun 该位上连续几枚块切成的一段；list＝这一段是不是「同一条目重复了 n 次」。
type entryRun struct {
	from, to int
	list     bool
}

// sliceRun 取各实例在 [from,to) 那一段（与 units 同序、等长）。
func sliceRun(units [][]*Unit, from, to int) [][]*Unit {
	out := make([][]*Unit, len(units))
	for i := range units {
		if to <= len(units[i]) {
			out[i] = units[i][from:to]
		}
	}
	return out
}

// splitRun 按意义把一个位置上的 n 枚同版式块切成几段，逐段裁成环还是落固定位。
//
// 为什么要这一层：旧裁决只问「相邻同版式满两枚没有」，于是两种不同的东西被折成同一个形状——
// ① 一行空行与一个孤立符号（实测一份接口文档把 ""、实例、提交数据:、{、} 五枚折成一条五项循环，
// 落盘 schema 里那根键就是 list19）；
// ② 一坨「标签：值」的说明行（实测 描述：/请求方式：/请求地址：/请求参数 被折成一条四项循环）。
// ② 的每一枚是**不同的栏目**而不是同一条目的重复，① 的那些块根本没有条目可重复，
// 都该落固定位：单实例章节里差分只有一个取值 ⇒ 原样留字面；成族之后各实例在同一位给了不同值
// ⇒ 挖成各自栏目的字段（描述、请求方式、请求地址各一枚）。
// 真正的并列条目（要点、逐行不同的代码、表行）仍成环，字段数不随条目数长。
func splitRun(units [][]*Unit, n int) []entryRun {
	var out []entryRun
	for from := 0; from < n; {
		if !entryLike(units, from) {
			out = append(out, entryRun{from: from, to: from + 1})
			from++
			continue
		}
		to := from
		for to < n && entryLike(units, to) {
			to++
		}
		out = append(out, entryRun{from: from, to: to,
			list: to-from >= listMinRun && !slotLabels(units, from, to) && !mixedRun(units, from, to)})
		from = to
	}
	return out
}

// entryLike 第 j 位是不是「一条有内容的条目」：任一实例在该位给出两个以上实义字符，
// 且那行不是「提交数据:」这种只管领下文的小标题（它后面跟的是代码，自己不成条目）。
func entryLike(units [][]*Unit, j int) bool {
	for _, us := range units {
		if j < len(us) && entryText(us[j].Text) {
			return true
		}
	}
	return false
}

// entryText 判据见 entryLike：结尾不是冒号，且汉字/字母/数字满两枚。
func entryText(t string) bool {
	t = strings.TrimSpace(t)
	if t == "" {
		return false
	}
	r := []rune(t)
	if strings.ContainsAny(string(r[len(r)-1]), "：:") {
		return false
	}
	return contentLen(t) >= 2
}

// contentLen 数汉字/字母/数字：标点与符号不计，所以 "{}"、"()"、空行都不是条目。
func contentLen(t string) int {
	var n int
	for _, r := range t {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// labelOf 取「标签：值」那一族的栏目名——首个冒号之前的短串；不是那种形状回空串。
//
// 长度上下限是把「一行的前 12 个字里恰好有个冒号」那种（正文里的时间 12:30、句中的分隔）挡在外面：
// 栏目名短而整句长，句子不是栏目。
func labelOf(t string) string {
	t = strings.TrimSpace(t)
	i := strings.IndexAny(t, "：:")
	if i < 0 {
		return ""
	}
	lab := strings.TrimSpace(t[:i])
	if c := contentLen(lab); c < 2 || c > 12 {
		return ""
	}
	return lab
}

// slotLabels 这一段里有没有哪一枚实例给出了**两枚以上互不相同的栏目名**：那是不同栏目，不是一条目重复。
//
// 一枚实例这样看就得判固定位——各实例的栏目名若在同一位上对不齐，差分会把它们并成一格，
// 反而把「描述」和「请求方式」塞进同一个字段。同一栏目出现两次则相反：那是条目重复，仍走循环。
func slotLabels(units [][]*Unit, from, to int) bool {
	for _, us := range units {
		seen := map[string]bool{}
		dup := false
		for j := from; j < to && j < len(us); j++ {
			lab := labelOf(us[j].Text)
			if lab == "" {
				continue
			}
			if seen[lab] {
				dup = true
				break
			}
			seen[lab] = true
		}
		if !dup && len(seen) >= 2 {
			return true
		}
	}
	return false
}

// foldUnit 差分一枚块：各条目这处文字全等 ⇒ 字面量（一个字节不动），不等 ⇒ 挖字段。
//
// t 是被改写的那一枚（条目模板），len(insts)==len(dests) 且一一对应。
// 表格与行各往下钻一层（表→行、行→格），其余块只看内容位。
func (p *templatizer) foldUnit(fam string, t *Unit, insts []*Unit, dests []map[string]any) {
	if kids := childrenOfKind(t.Node); kids != nil {
		if p.foldChildren(fam, insts, dests, kids) {
			return
		}
		p.collapse(fam, t, insts, dests) // 内层对不齐：整块并成一格，文字不丢
		return
	}
	same := true
	for _, u := range insts[1:] {
		if len(u.Leaves) != len(t.Leaves) {
			same = false
			break
		}
	}
	// 逐位差分的第二个前提：**每一枚实例的文字都得完全落在内容位里**。
	// 只看叶子数会漏这一种：`<span><b>高度</b>（见表后注）</span>` 与 `<span>宽度</span>` 都是一枚叶子
	// （那枚 span / 那枚 b），比数一比就过，可括号那句不在任何内容位上——循环只留样板那一枚实例，
	// 别的实例里那句跟着节点一起被摘掉（实测这份夹具丢 36 字）。
	perLeaf := same && len(t.Leaves) > 0 && covered(t)
	if perLeaf {
		for _, u := range insts {
			if !covered(u) {
				perLeaf = false
				break
			}
		}
	}
	if !perLeaf {
		p.collapse(fam, t, insts, dests) // 口径 5
		return
	}
	for i, leaf := range t.Leaves {
		vals := make([]string, len(insts))
		for j, u := range insts {
			vals[j] = leafText(u.Leaves[i])
		}
		if allEqual(vals) {
			p.rep.Literals++ // 口径 1：差分证明它是固定文案
			continue
		}
		name := p.newVar()
		setLeafText(leaf, "{{."+name+"}}")
		p.put(fam, name, roleKind(t.Role), leafText(leaf), vals, dests,
			fmt.Sprintf("%d 处在这位置给了 %d 个不同的值", len(vals), distinct(vals)))
	}
}

// childrenOfKind 这枚块的「内层单位」取法：表取行、行取格，其余没有内层。
//
// 为什么只钻这两层：wordproc 的表格发的是 `<td><p><span>字</span></p></td>`，
// 一格的叶子数会因「有没有加粗」而不同，各实例叶子数一比就崩 ⇒ 整行被并成一格文字，
// `<td>` 的壳子全丢（实测床带文档并掉 66 行，渲染结果里表格塌成一行）。
// 钻到格之后比的是**一格**的叶子数，格内形状由 tr 的 role（`|cells=`）保证一致。
func childrenOfKind(n *html.Node) func(*html.Node) []*Unit {
	if n == nil {
		return nil
	}
	switch strings.ToLower(n.Data) {
	case "table":
		return rowUnits
	case "tr":
		return cellUnits
	}
	return nil
}

// foldChildren 把各实例的内层单位（行或格）按 role 对齐再交给 foldRun（于是内层与块级共用一把尺）。
//
// 内层的压缩序列已编进外层 role（structure.go 口径 2），所以各实例的**段序与段 role 逐位相同**；
// 只有每段的数量可以不同。对不齐就回 false，由调用处整块并成一格。
func (p *templatizer) foldChildren(fam string, insts []*Unit, dests []map[string]any, kids func(*html.Node) []*Unit) bool {
	groups := make([][]runGroup, len(insts))
	for i, u := range insts {
		in := kids(u.Node)
		if len(in) == 0 {
			return false
		}
		groups[i] = groupByRole(in)
	}
	for k, g := range groups[0] {
		var units [][]*Unit
		for i := range groups {
			if k >= len(groups[i]) || groups[i][k].role != g.role {
				return false
			}
			units = append(units, groups[i][k].units)
		}
		p.foldRun(fam, units, dests)
	}
	return true
}

// collapse 口径 5：各条目这处结构不齐 → 整块并成一格字段（文字全收，内联标记交出）。
func (p *templatizer) collapse(fam string, t *Unit, insts []*Unit, dests []map[string]any) {
	vals := make([]string, len(insts))
	for i, u := range insts {
		switch {
		case len(u.Leaves) == 1 && covered(u):
			vals[i] = leafText(u.Leaves[0])
		default:
			vals[i] = u.Text
		}
	}
	if allEqual(vals) {
		p.rep.Literals++
		return
	}
	name := p.newVar()
	if len(t.Leaves) == 1 && covered(t) {
		// 只有一枚内容位、且整块文字就是它：换文本，块的结构一个字节都不动。
		setLeafText(t.Leaves[0], "{{."+name+"}}")
	} else {
		replaceChildrenWithText(t.Node, "{{."+name+"}}")
	}
	p.rep.Collapsed++
	p.put(fam, name, roleKind(t.Role), t.Text, vals, dests, "各条目在这处的内部结构不齐，整块并成一格")
}

// put 记一笔：各条目的值写进对应那份数据，并登记一条候选。
func (p *templatizer) put(fam, name, kind, sample string, vals []string, dests []map[string]any, why string) {
	for i, v := range vals {
		if i < len(dests) {
			dests[i][name] = v
		}
	}
	p.rep.Vars++
	p.cands = append(p.cands, Candidate{
		Path: p.path(fam, name), Kind: kind, Text: clipRunes(strings.TrimSpace(sample), 40),
		Instances: len(vals), Why: why,
	})
}

// roleKind 从 role 读出这一格的身份，直接给候选用。
//
// role 的形状是 `unitKind:tag|data-kind|版式属性…`（见 structure.go 的 unitRole），
// 而 data-kind 是 wordproc 写的语义（paragraph / heading / list / tableCell / sectionBreak），
// 比让本地再猜一次「这是不是一行列表」准；没有 data-kind 时退回单元身份。
func roleKind(role string) string {
	parts := strings.SplitN(role, "|", 3)
	if len(parts) > 1 && parts[1] != "" {
		return parts[1]
	}
	if len(parts) > 0 {
		if k, _, found := strings.Cut(parts[0], ":"); found {
			return k
		}
	}
	return "block"
}

// newList 取下一个内层循环名（循环名的入栈与出栈住在调用处，只在循环体内拼路径）。
func (p *templatizer) newList() string {
	p.rep.Lists++
	return "list" + strconv.Itoa(p.rep.Lists)
}

// runGroup 一串单元里连续同 role 的一段。
type runGroup struct {
	role  string
	units []*Unit
}

// groupByRole 按连续同 role 分段（段序即下标，跨实例靠它对齐）。
func groupByRole(us []*Unit) []runGroup {
	var out []runGroup
	for _, u := range us {
		if n := len(out); n > 0 && out[n-1].role == u.Role {
			out[n-1].units = append(out[n-1].units, u)
			continue
		}
		out = append(out, runGroup{role: u.Role, units: []*Unit{u}})
	}
	return out
}

// wrapRange 在 first 之前、last 之后各插一枚文本节点，把这一段包成循环。
//
// 只插文本、不动块内部：块内部字节一个不改，版式才是本地算出来的那一份。
func wrapRange(first, last *html.Node, name string) {
	if first == nil || first.Parent == nil || last == nil || last.Parent == nil {
		return
	}
	first.Parent.InsertBefore(textNode("{{range ."+name+"}}"), first)
	last.Parent.InsertBefore(textNode("{{end}}"), last.NextSibling)
}

// wrapWith 把一段节点包成可选段：这一族里只有部分章节有这一处，条目里没那一位时整段不渲。
//
// 用 {{with}} 而不是 {{if}}：with 的体会把点换到那一位上，段里的字段因此写成 {{.f7}}（相对路径），
// 数据形状就是「条目 → 段名 → 字段」那一层嵌套；{{if}} 不会换点，字段得写成 {{.seg3.f7}}，
// 而改名层按路径逐 token 替换时，同一段里的字段与段名不在同一层，路径与数据就对不上。
func wrapWith(first, last *html.Node, name string) {
	if first == nil || first.Parent == nil || last == nil || last.Parent == nil {
		return
	}
	first.Parent.InsertBefore(textNode("{{with ."+name+"}}"), first)
	last.Parent.InsertBefore(textNode("{{end}}"), last.NextSibling)
}

// pruneEmpty 删掉折叠后变空的排版容器（div/section）。
//
// 为什么必须删：wordproc 按 A4 分页发 <section class="wp-sec">，整章摘走之后剩下的空 section
// 仍带着页面边框与内距——模板预览里会多出一页页什么都没有的白纸。
func (p *templatizer) prune(anchor *html.Node) {
	seen := map[*html.Node]bool{}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n == nil || n.Parent == nil || !seen[n.Parent] {
			return
		}
		seen[n.Parent] = true
		if isLayoutContainer(n.Parent) && blankAfter(n.Parent) {
			pn := n.Parent
			detach(pn)
			walk(pn) // 父级也可能因此空了
			return
		}
		walk(n.Parent)
	}
	walk(anchor)
}

// pruneBlankUp 从 n 这一枚**本身**起往上删空掉的排版容器。
//
// 与 prune 的差别只在起点：prune 查的是锚点的祖先（锚点自己还带着内容，不必查它），
// 传进来的这一枚是「孩子刚被整章摘完」的那张纸，它自己就是第一个候选。
// 循环而不是只判一次：一张纸套在另一张里、里面那层空了外头自然也就空了。
func (p *templatizer) pruneBlankUp(n *html.Node) {
	for n != nil && n.Parent != nil && isLayoutContainer(n) && blankAfter(n) {
		up := n.Parent
		detach(n)
		n = up
	}
}

// isLayoutContainer 值不值得为「它空了」删掉：只有排版容器算（div/section），段落自己空着是原样。
func isLayoutContainer(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	t := strings.ToLower(n.Data)
	return t == "div" || t == "section"
}

// blankAfter 这棵子树里除了空白、样式与循环动作，一个字的内容都不剩。
func blankAfter(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Type {
		case html.ElementNode:
			if !skipStructTags[strings.ToLower(c.Data)] {
				return false
			}
		case html.TextNode:
			if structNormText(c.Data) != "" {
				return false
			}
		}
	}
	return true
}

// leafText 一枚内容位的当前文本（归一空白）。
func leafText(n *html.Node) string {
	if t := soleTextChild(n); t != nil {
		return structNormText(t.Data)
	}
	return structNormText(structText(n))
}

// covered 这枚块的全部文字是不是都落在内容位里（比之前把空白全剔掉，多枚 span 之间的空格不算差别）。
//
// 它是「逐位差分安全不安全」的第二道判据：假 ⇒ 块里还有不在任何内容位上的文字
// （`<b>粗</b>后面那句`），那种块不能逐位挖，只能整块并成一格——循环只保留样板那一枚实例，
// 其余实例里落在内容位外的文字会跟着节点一起被摘掉。
func covered(u *Unit) bool {
	var sb strings.Builder
	for _, l := range u.Leaves {
		sb.WriteString(leafText(l))
	}
	join := func(s string) string { return strings.Join(strings.Fields(s), "") }
	return join(sb.String()) == join(u.Text)
}

// setLeafText 换一枚内容位的文本；它已不是「唯一文本子节点」时整块并成一格。
func setLeafText(n *html.Node, s string) {
	if t := soleTextChild(n); t != nil {
		t.Data = s
		return
	}
	replaceChildrenWithText(n, s)
}

// replaceChildrenWithText 清空子节点、只留一枚文本节点（口径 5 的落点）。
func replaceChildrenWithText(n *html.Node, s string) {
	if n == nil {
		return
	}
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		n.RemoveChild(c)
		c = next
	}
	n.AppendChild(textNode(s))
}

// detach 把节点从父节点摘掉。
func detach(n *html.Node) {
	if n != nil && n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
}

// anySlice 把 []map[string]any 换成模板与 JSON 都认的 []any。
//
// 为什么不直接放 []map[string]any：两种写法 text/template 都能跑，但这份数据还要过
// encoding/json（落盘成 <id>.data.json 与给面板读）——形状只留一种，
// 面板才不用猜某一枚条目到底是对象还是数组。
func anySlice(ms []map[string]any) []any {
	out := make([]any, len(ms))
	for i, m := range ms {
		out[i] = m
	}
	return out
}

// allEqual 逐字相等才算不变（口径 1）。
func allEqual(xs []string) bool {
	for _, x := range xs[1:] {
		if x != xs[0] {
			return false
		}
	}
	return true
}

// distinct 不同取值的个数（候选的 Why 用它说话）。
func distinct(xs []string) int {
	seen := make(map[string]bool, len(xs))
	for _, x := range xs {
		seen[x] = true
	}
	return len(seen)
}
