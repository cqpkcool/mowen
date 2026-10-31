package tplimport

// structure.go：本地结构层的**识别**那一半——把一份排好的 HTML 切成章节树，并按版式身份找「同构章节族」。
//
// 这一层存在的理由（2026-10-26 用户裁定「不要全量模板化；第 1 章与第 2 章段落样式字号都一致的，
// 就用循环模板来实现」）：旧形状把整份骨架上**每一处**「只有一个非空文本子节点」的位置都打成槽位
// 交模型起名，实测一份 250KB 的协议文档有 1195 处这样的位置（名额上限 slotMax=400 都装不下），
// 而模型既看不出「这几章用的是同一套版式」，也没有任何判据阻止它把每一章摊平成独立字段——
// 得到的正是被否掉的那份形状：栏目几百个、循环零个。
//
// 三条承重口径：
//  1. **族键用 role 的 run 压缩序列**（连续的同 role 块折成一枚），它同时满足两件互相拉扯的事：
//     · 比「整章字节签名」宽——第 2 章多两段照样合族（实测三把尺：计数尺 classic 6 章 6 族、
//       集合尺 4 族、类型序列尺把版式差异全丢＝会假合并）；
//     · 比「role 集合」严——集合相等而顺序不同（P T P T 对 P P T T）的章节合族会**打乱原文顺序**，
//       那是假合并，文本还原闸门（structure_quality_test.go）第一个抓到它。
//  2. **表格的内部形状进 role**。表是这个语料里最主要的重复结构（实测 9x9 表 81 枚单元格、
//     协议文档每张参数表 3~20 行）。把「行的压缩形状」编进 table 的 role，两件事才同时成立：
//     形状不同的表不会被硬合；形状相同、行数不同的表**能在行级折成循环**。
//  3. **没有 data-outline 就不合族**：整篇正文样式的文档没有「同级章节」这件事，
//     产出＝原文、零循环（与 source.go:321 那条退路同一口径），不硬造结构。
//
// ⚠ 识别这一半不碰模板语法、不叫模型、不落盘：它只回答「结构事实是什么」。
//    差分定变量位、折循环、抽数据住在 templatize.go。

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// sigProps 版式承重属性：role 只看这些。
//
// 为什么不能看全部内联样式：wordproc 给每一枚 <p> 无条件写 margin-top/margin-bottom
// （docx_html.go:493-529），还给容器塞 max-width/box-sizing 这类引擎常量——
// 全收会让「同样的段落样式」因一个恒定框算参数判成不同版式，一族都合不起来。
var sigProps = map[string]bool{
	"font-size": true, "font-family": true, "color": true, "text-align": true,
	"margin-top": true, "margin-bottom": true, "line-height": true, "font-weight": true,
	"padding-left": true, "padding-right": true, "margin-left": true, "margin-right": true,
	"text-indent": true, "border-top": true, "border-bottom": true, "width": true,
	"background-color": true, "font-style": true, "text-decoration-line": true,
}

// contentBlockTags 能当「一块」的标签。容器（div.wp-doc、section.wp-sec）不进这一列的判据是
// 「它有没有块级后代」，见 collectStructBlocks。
var contentBlockTags = map[string]bool{
	"p": true, "div": true, "section": true, "table": true, "ul": true, "ol": true,
	"pre": true, "blockquote": true,
}

// atomicStructTags 内部形状由这一层自己解释的块：表格按行、列表按条目，不当成一堆正文段落。
var atomicStructTags = map[string]bool{
	"table": true, "ul": true, "ol": true, "pre": true, "blockquote": true,
}

// skipStructTags 整枝不看：版式、脚本、元信息不是内容。
var skipStructTags = map[string]bool{
	"style": true, "script": true, "head": true, "meta": true, "link": true, "title": true,
}

// structWSRe 归一空白：连续空白与不间断空格压成一个空格（wordproc 给空段落塞 &#160;）。
var structWSRe = regexp.MustCompile(`[\s\x{00A0}\x{200B}]+`)

// structNormText 比对与样本用的归一文本。
func structNormText(s string) string { return strings.TrimSpace(structWSRe.ReplaceAllString(s, " ")) }

// findAttr 取属性值（大小写不敏感；net/html 已把属性名小写，这里仍按 EqualFold 走，
// 免得夹具里写 Data-Outline 时行为不可预期）。
func findAttr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val, true
		}
	}
	return "", false
}

// Unit 结构比较与对齐的统一单位：一节里的块、一张表里的行、一行里的格，全都是 Unit。
//
// 三层用同一把尺是因为「可重复」这件事在三层的形状逐字相同：
// 一串同 role 的兄弟节点，各实例要么数量相等（逐位差分），要么不等（折成列表位）。
type Unit struct {
	// Node 树里的原节点（合成阶段直接改它的子树，不重新序列化再解析）。
	Node *html.Node
	// Role 版式身份：标签 + data-kind + 排序后的版式属性 +（表格）内部行的压缩形状。不含文字。
	Role string
	// Leaves 节点内所有「唯一子节点是非空文本」的元素，按文档序。
	// 取值口径与 Slotize:111 逐字相同（混合内容不算：一段话里加粗的那个词不是内容位）。
	Leaves []*html.Node
	// Text 整块纯文本（进候选样本，以及行内样式并掉时当取值来源）。
	Text string
	// Kind 这一枚是什么：block / row / cell（合成阶段据此决定要不要往下一层递归）。
	Kind string
}

// Section 一章：一枚带 data-outline 的标题 + 它管辖到下一枚同级/更高级标题之前的块。
type Section struct {
	// Level data-outline 的值（0＝最高级章节）。
	Level int
	// Heading 标题块（必非空——没有标题就不成一章）。
	Heading *Unit
	// Blocks 管辖范围内的正文块（按文档序，不含标题）。
	Blocks []*Unit
	// Parent 所属上一级章节（顶层为 nil）。成族不看它——看的是族键相同且在文档序里连着（见 Families）。
	Parent *Section
	// seq / runs 由 buildShape 生成：role 的 run 压缩序列，以及与之一一对应的每段块列表。
	seq  []string
	runs [][]*Unit
}

// buildShape 生成 run 压缩序列（标题是该章的第一段）。
func (s *Section) buildShape() {
	all := make([]*Unit, 0, len(s.Blocks)+1)
	if s.Heading != nil {
		all = append(all, s.Heading)
	}
	all = append(all, s.Blocks...)
	s.seq = s.seq[:0]
	s.runs = s.runs[:0]
	for _, u := range all {
		if n := len(s.seq); n > 0 && s.seq[n-1] == u.Role {
			s.runs[len(s.runs)-1] = append(s.runs[len(s.runs)-1], u)
			continue
		}
		s.seq = append(s.seq, u.Role)
		s.runs = append(s.runs, []*Unit{u})
	}
}

// units 该章按文档序的全部块（含标题）——外层 {{range}} 要包住这一整段节点。
func (s *Section) units() []*Unit {
	out := make([]*Unit, 0, len(s.Blocks)+1)
	if s.Heading != nil {
		out = append(out, s.Heading)
	}
	return append(out, s.Blocks...)
}

// seqKey 族键：run 压缩序列逐字拼接。标题算第一枚（见 buildShape），所以每一章都有键、
// 而且「只有标题的章」与「标题＋正文的章」永远不同键。
func (s *Section) seqKey() string { return strings.Join(s.seq, "\u0001") }

// Family 一族同构章节（实例数 ≥2）。
type Family struct {
	// Key 数据里那一族的数组键名（机器名 fam1…；模型改名只能在候选集里改）。
	Key string
	// Level 这一族的 outline 层级。
	Level int
	// Sample 样板＝族内文档序最前的实例。合成只留它，其余实例整段删掉。
	Sample *Section
	// Aligned true＝这一族不是「族键逐字相同」而是按 role 序列**对齐**出来的（见 AlignedFamilies）。
	// 成员之间允许各缺几处、各多几处，那些位置在模板上落 {{with}} 可选段、在数据里嵌套到段名下。
	Aligned bool
	// Positions 对齐出来的列，只有 Aligned 才有；严格族留空（合成走 Sample.seq 逐位那条老路）。
	Positions []AlignPos
	// Members 族内全部实例（含样板，按文档序）。
	Members []*Section
}

// AlignPos 对齐族里的一列：同一枚版式身份在各成员里的那一段块。
//
// 严格族不需要它（族键逐字相同 ⇒ 位置天然对齐）；对齐族靠它表达「这一处只有部分章节有」——
// Cells 里那一枚 nil 就是缺段落，模板上因此要落 {{with}}，数据上要把这一位的字段嵌到段名下。
type AlignPos struct {
	// Role 这一列的版式身份。
	Role string
	// Cells 与 Family.Members 同长同序；nil＝那一枚成员在这处没有块段。
	Cells [][]*Unit
}

// alignCol 对齐过程中的一列（成族后导出为 AlignPos）。
type alignCol struct {
	role  string
	cells [][]*Unit
}

// 两把对齐闸的取值，2026-10-27 用户裁定「本地对齐＋可选段」时定的口径：
const (
	// alignMinCommon 一枚成员至少要给出几处公共位置才配进对齐族。取 2：只共到标题那一枚不算证据
	// ——每一章都有标题，「除了标题没一处相同」的两章折成一族就是被否掉的「全量模板化」换了个形状。
	// 实测那份量尺是判据第 9 本（gapDoc：三章只共标题）——阈值低于 2 它立刻红。
	alignMinCommon = 2
	// alignMinOverlap 公共位占「较短那条序列」的下限。居家安全那份七枚接口章实测 0.86~0.90，
	// 全语料 78 对相邻同级章的比值分布在 0.25/0.5/0.75/1.0 四档（见 scratch/tpldump/align.txt），
	// 取 0.5 落在「过半相同」这一头：低一档就把只有标题相同的那对也收进来了。
	alignMinOverlap = 0.5
)

// AlignedFamilies 把**没被严格合族**的相邻同级章节按 role 序列对齐后成族（≥2 枚）。
//
// 为什么要有这一条路（2026-10-27 用户裁定「模板取的章节范围不对」）：严格族键要求 run 压缩序列
// **逐位同 role**，于是真机那份接口文档里 3.1~3.7 七章——同一套版式、公共位 6/7，
// 只因某一章多一段「返回码说明」或某一章没「请求示例」——一章都没折，
// 得到的仍是「每章一坨字面量」那堵面板。缺的那几处不该成为不折的理由，它是可选段。
//
// 三条闸与严格族同源，一条都不放松：
//  1. **文档序里连着**（skip 里那些已折的章也算隔断，理由与 Families 那本账一样：
//     {{range}} 把条目渲在样板那处，跨过去就串位）；
//  2. **同 level 且标题版式相同**（seq[0] 就是标题那一枚；判据第 10 本那条口径在对齐路上照抄）；
//  3. 公共位 ≥ alignMinCommon 且占比 ≥ alignMinOverlap。
//
// 列的顺序由逐枚成员**增量并入**得到：新成员独有的那一段插在它与上一枚公共位之间，
// 于是每一枚成员自己的列序在合并后的表上仍严格递增——文字次序是往返判据唯一的尺，这里不能靠运气。
func (st *Structure) AlignedFamilies(skip map[*Section]bool) []*Family {
	var fams []*Family
	var run []*Section
	var cols []alignCol
	flush := func() {
		if len(run) >= 2 {
			pos := make([]AlignPos, len(cols))
			for i, c := range cols {
				pos[i] = AlignPos{Role: c.role, Cells: c.cells}
			}
			fams = append(fams, &Family{
				Level: run[0].Level, Sample: run[0], Members: run,
				Aligned: true, Positions: pos,
			})
		}
		run, cols = nil, nil
	}
	for _, s := range st.Sections {
		if skip[s] {
			flush()
			continue
		}
		if len(run) == 0 {
			run = []*Section{s}
			cols = startCols(s)
			continue
		}
		merged, ok := mergeCols(cols, run[0].Level, s)
		if !ok {
			flush()
			run = []*Section{s}
			cols = startCols(s)
			continue
		}
		run = append(run, s)
		cols = merged
	}
	flush()
	return fams
}

// startCols 样板那一章的全部位置各成一列。
func startCols(s *Section) []alignCol {
	cols := make([]alignCol, len(s.seq))
	for i, r := range s.seq {
		cols[i] = alignCol{role: r, cells: [][]*Unit{s.runs[i]}}
	}
	return cols
}

// lcsPairs 两条 role 序列的最长公共子序列，回 (a 下标, b 下标) 的配对，两侧各自严格递增。
//
// 为什么是公共**子序列**而不是公共前缀：章节里多出来的那一段可以出现在任何位置
// （实测接口文档的参数表在前、返回示例在后，两种都有），前缀只能并到第一处不同为止。
func lcsPairs(a, b []string) [][2]int {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			switch {
			case a[i] == b[j]:
				dp[i][j] = dp[i+1][j+1] + 1
			case dp[i+1][j] >= dp[i][j+1]:
				dp[i][j] = dp[i+1][j]
			default:
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out [][2]int
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case a[i] == b[j]:
			out = append(out, [2]int{i, j})
			i, j = i+1, j+1
		case dp[i+1][j] >= dp[i][j+1]:
			i++
		default:
			j++
		}
	}
	return out
}

// mergeCols 把一枚成员的 role 序列并进当前列表。回 ok=false＝这一章不配进这一段（闸见 AlignedFamilies）。
func mergeCols(cols []alignCol, level int, s *Section) ([]alignCol, bool) {
	if len(cols) == 0 || s.Level != level || cols[0].role != s.seq[0] {
		return nil, false // 层级与标题版式：与严格族同一条口径
	}
	roles := make([]string, len(cols))
	for i, c := range cols {
		roles[i] = c.role
	}
	pairs := lcsPairs(roles, s.seq)
	shortest := len(cols)
	if len(s.seq) < shortest {
		shortest = len(s.seq)
	}
	if len(pairs) < alignMinCommon || float64(len(pairs)) < alignMinOverlap*float64(shortest) {
		return nil, false
	}
	j := len(cols[0].cells) // 新成员在每列里的下标
	// 每一列都要把 cells 扩到 j+1 枚：直接 append 会共用底层数组，下一枚成员就改到别人的那一格。
	grow := func(c alignCol) alignCol {
		nc := make([][]*Unit, len(c.cells), j+1)
		copy(nc, c.cells)
		return alignCol{role: c.role, cells: append(nc, nil)}
	}
	out := make([]alignCol, 0, len(cols)+len(s.seq))
	lastP, lastQ := -1, -1
	for _, pr := range append(pairs, [2]int{len(cols), len(s.seq)}) {
		p, q := pr[0], pr[1]
		for c := lastP + 1; c < p; c++ {
			out = append(out, grow(cols[c])) // 这一处新成员没有：留空，合成时落可选段
		}
		for r := lastQ + 1; r < q; r++ {
			// 新成员独有的那一段。与上一列同 role 就并成一列（多枚成员各缺各的那几处，
			// 同一处该共用一个段名，否则字段数会随实例数长）。
			// 注：这一形不可能与「穿堂而过的那一列」撞上——若本区间里某枚已有列与新列同 role，
			// 把它们配上一对就是更长的公共子序列，与 LCS 的极大性矛盾，所以命中的只会是本区间新建的列。
			if n := len(out); n > 0 && out[n-1].role == s.seq[r] && out[n-1].cells[j] == nil {
				out[n-1].cells[j] = s.runs[r]
				continue
			}
			nc := make([][]*Unit, j+1)
			nc[j] = s.runs[r]
			out = append(out, alignCol{role: s.seq[r], cells: nc})
		}
		if p < len(cols) {
			c := grow(cols[p])
			c.cells[j] = s.runs[q]
			out = append(out, c)
		}
		lastP, lastQ = p, q
	}
	return out, true
}

// Structure 一份文档的结构事实。
type Structure struct {
	// root 整棵解析出来的树（Templatize 直接改它、最后序列化它）。
	root *html.Node
	// Sections 全部章节，按文档序。
	Sections []*Section
	// Loose 第一枚标题之前的顶层块（封面、抬头）——本层不为它们造族。
	Loose []*Unit
	// blockCount / leafCount 账面用的全文计数。
	blockCount int
	leafCount  int
	// rolesSeen 全文出现过的不同 role 数（版式种类数，用来解释「这份为什么合不了族」）。
	rolesSeen map[string]struct{}
}

// Families 按**文档序里连续的、族键相同的一段**成族（≥2 枚）。
//
// 为什么是「连续」而不是「同 parent 同键」（2026-10-27 定形，实测改坏一轮才定下来）：
// 合成的形状是「整段摘走非样板实例、每枚条目都渲在样板那一处」，等于把这一段搬到样板的位置。
// 所以成员在文档序里必须连着——中间夹着任何一章（不同键、或某章的孩子），渲出来的文字顺序就变了。
// 「同 parent 同键」从来不是连续的代理：1.1/1.2/1.5 同键而 1.3/1.4 不同键时，老规矩照样会把
// 1.5 提到 1.3 之前。把 parent 那一圈去掉、只按 level 分组一试，语料立刻有 6 份文档
// 「字数相同、顺序不对」，就是这个形状现形（往返判据抓的正是带顺序的拼接）。
//
// parent 现在不比了，理由是它在连续之下**恒真**：相邻两枚同级章节，后一枚的 parent 就是前一枚的
// parent（弹栈只弹 Level≥自己的，弹掉的正是前一枚）。所以收益（族 5→6、弃 1→0）全部来自
// 「必须连续」——它把「族里有带孩子的成员」那种族切成不带孩子的连着那一段，那段就可折了；
// 去掉 parent 那一圈账面一字不变，只是少一面假的承重墙。
//
// 族序＝样板的文档序（fam1 必须是文档里最先出现那族），这样落盘的 {{range}} 顺序可读。
func (st *Structure) Families() []*Family {
	var fams []*Family
	var run []*Section
	prevLevel, prevKey := -1, ""
	flush := func() {
		if len(run) >= 2 {
			fams = append(fams, &Family{Level: run[0].Level, Sample: run[0], Members: run})
		}
		run = nil
	}
	for _, s := range st.Sections {
		key := s.seqKey()
		if prevLevel != s.Level || prevKey != key {
			flush()
		}
		run = append(run, s)
		prevLevel, prevKey = s.Level, key
	}
	flush()
	return fams
}

// newUnit 把一枚元素包成 Unit。kind 由标签定：table→row 的宿主是 block，tr→row，td/th→cell。
func newUnit(n *html.Node, kind string) *Unit {
	return &Unit{Node: n, Role: unitRole(n, kind), Leaves: structLeaves(n), Text: structText(n), Kind: kind}
}

// unitRole 一枚元素的版式身份。
func unitRole(n *html.Node, kind string) string {
	tag := strings.ToLower(n.Data)
	kindAttr := attrVal(n, "data-kind")
	var props []string
	if a, ok := findAttr(n, "style"); ok {
		for _, d := range strings.Split(a, ";") {
			d = strings.TrimSpace(strings.ToLower(d))
			k, _, found := strings.Cut(d, ":")
			if d == "" || !found || !sigProps[k] {
				continue
			}
			props = append(props, d)
		}
	}
	sort.Strings(props)
	base := kind + ":" + tag + "|" + kindAttr + "|" + strings.Join(props, "|")
	switch tag {
	case "table":
		// 表的内部行的压缩形状进 role（口径 2）：形状不同不会被硬合，形状相同行数不同能在行级折循环。
		base += "|rows=" + compressRoles(rowUnits(n))
	case "tr":
		base += "|cells=" + compressRoles(cellUnits(n))
		// 表头行要单独成身份：wordproc 用 <tr data-header="1"> 标头行（docx_html.go 那一族），
		// 而它的单元格样式与数据行常常一致——不进 role 的话头行会被折进数据行的循环里，
		// 于是「名称/类型」这排固定列名变成一条普通数据（口径 1 的差分在此处救不回来，
		// 因为循环项之间它确实各处不同值：第一章的列名与第二章的列名不是一回事）。
		if v, ok := findAttr(n, "data-header"); ok {
			base += "|hdr=" + v
		}
	case "td", "th":
		if v, ok := findAttr(n, "colspan"); ok {
			base += "|cs=" + v
		}
	}
	return base
}

// compressRoles 一串 Unit 的 role 的 run 压缩序列（连续同 role 折成一枚）。
func compressRoles(us []*Unit) string {
	var out []string
	for _, u := range us {
		if n := len(out); n > 0 && out[n-1] == u.Role {
			continue
		}
		out = append(out, u.Role)
	}
	return strings.Join(out, "\u0002")
}

// tbodyOf 表的行宿主节点：wordproc 只发 <tbody>（docx_html.go:348），没有就用 table 自己。
func tbodyOf(tbl *html.Node) *html.Node {
	for c := tbl.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			switch strings.ToLower(c.Data) {
			case "tbody", "thead", "tr":
				return c
			}
		}
	}
	return tbl
}

// rowUnits 一张表的行（按文档序）。非 table 节点回 nil。
func rowUnits(tbl *html.Node) []*Unit {
	if tbl == nil || !strings.EqualFold(tbl.Data, "table") {
		return nil
	}
	host := tbodyOf(tbl)
	var out []*Unit
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "tr") {
			out = append(out, newUnit(n, UnitRow))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	if strings.EqualFold(host.Data, "tr") {
		out = append(out, newUnit(host, UnitRow))
		return out
	}
	walk(host)
	return out
}

// cellUnits 一行的格（td/th，按文档序）。vMerge 续格已被 wordproc 跳过，这里不用管。
func cellUnits(tr *html.Node) []*Unit {
	if tr == nil || !strings.EqualFold(tr.Data, "tr") {
		return nil
	}
	var out []*Unit
	for c := tr.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			t := strings.ToLower(c.Data)
			if t == "td" || t == "th" {
				out = append(out, newUnit(c, UnitCell))
			}
		}
	}
	return out
}

// Unit 的三种身份（进 role 前缀，也决定合成阶段要不要往下一层递归）。
const (
	UnitBlock = "block" // 一节里的顶层块
	UnitRow   = "row"   // 一张表里的行
	UnitCell  = "cell"  // 一行里的格
)

// structLeaves 节点内所有「唯一子节点是非空文本」的元素，按文档序。
func structLeaves(root *html.Node) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			t := strings.ToLower(n.Data)
			if skipStructTags[t] {
				return
			}
			if soleTextChild(n) != nil {
				out = append(out, n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

// structText 节点纯文本（子树拼接、归一空白）。
func structText(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			sb.WriteString(x.Data)
			return
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return structNormText(sb.String())
}

// hasBlockDescendant 这棵子树里（不含自己）还有没有块级内容元素。
func hasBlockDescendant(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		t := strings.ToLower(c.Data)
		if skipStructTags[t] {
			continue
		}
		if contentBlockTags[t] {
			return true
		}
		if hasBlockDescendant(c) {
			return true
		}
	}
	return false
}

// collectStructBlocks 按文档序取「原子块」：容器往下钻，叶子块收下。
//
// 为什么要钻容器：wordproc 发的是 <div class="wp-doc"> → <section class="wp-sec"> → <p>，
// 不钻的话整页被当成一枚 div 块，结构一个字都读不出来（第一版就栽在这）。
func collectStructBlocks(n *html.Node, out *[]*html.Node) {
	if n.Type != html.ElementNode {
		return
	}
	tag := strings.ToLower(n.Data)
	if skipStructTags[tag] {
		return
	}
	if !contentBlockTags[tag] {
		// 非块级（span/a/img/文本宿主）：它的文字由所属块收，这里不下钻。
		return
	}
	// **表格、列表是原子块，绝不往里钻**：wordproc 把单元格内容也排成 <td><p><span>，
	// 往里钻的话「一格段落」会被当成正文块收下，于是整张表的壳子留在树上、它的每一格文字
	// 却成了章节的普通块——折循环时壳子被 range 重复打印（每枚实例一次），
	// 而其余实例的格子里只剩空壳（实测床带文档渲染后反而多 513 字）。
	// 表的可重复形状由 rowUnits 在合成阶段按行看（unitRole 里那份 rows=）。
	if atomicStructTags[tag] || !hasBlockDescendant(n) {
		*out = append(*out, n)
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		collectStructBlocks(c, out)
	}
}

// AnalyzeStructure 把一份 HTML 切成章节树并数好账面。
//
// 没有 data-outline 的文档 → Sections 空、Loose 收下全部块：于是零族零循环，产出＝原文。
func AnalyzeStructure(doc string) (*Structure, error) {
	root, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		return nil, fmt.Errorf("这份 HTML 解析不过，读不出结构：%w", err)
	}
	body := firstElement(root, "body")
	if body == nil {
		return nil, errors.New("这份 HTML 没有 body，读不出结构")
	}
	var nodes []*html.Node
	for c := body.FirstChild; c != nil; c = c.NextSibling {
		collectStructBlocks(c, &nodes)
	}
	st := &Structure{root: root, rolesSeen: map[string]struct{}{}}
	var stack []*Section
	for _, n := range nodes {
		u := newUnit(n, UnitBlock)
		st.blockCount++
		st.leafCount += len(u.Leaves)
		st.rolesSeen[u.Role] = struct{}{}
		if lvl, ok := outlineLevelAttr(n); ok {
			for len(stack) > 0 && stack[len(stack)-1].Level >= lvl {
				stack = stack[:len(stack)-1]
			}
			s := &Section{Level: lvl, Heading: u}
			if len(stack) > 0 {
				s.Parent = stack[len(stack)-1]
			}
			stack = append(stack, s)
			st.Sections = append(st.Sections, s)
			continue
		}
		if len(stack) == 0 {
			st.Loose = append(st.Loose, u)
			continue
		}
		top := stack[len(stack)-1]
		top.Blocks = append(top.Blocks, u)
	}
	for _, s := range st.Sections {
		s.buildShape()
	}
	return st, nil
}

// outlineLevelAttr 读 data-outline（0 基）。只认纯数字：脏值（"3abc"）按「没有层级」处理，
// 绝不兜底成 0——把一段正文当成最高级标题会切错整棵章节树。
func outlineLevelAttr(n *html.Node) (int, bool) {
	v, ok := findAttr(n, "data-outline")
	if !ok {
		return 0, false
	}
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n2, err := strconv.Atoi(v)
	if err != nil {
		return 0, false
	}
	return n2, true
}

// firstElement 按标签名找第一个元素（body/head 这种唯一的用）。
func firstElement(root *html.Node, tag string) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, tag) {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

// RenderStructureRoot 把改完的树序列化回一份完整 HTML（Templatize 用）。
//
// 单独一只手而不是就地 Render：net/html 的 Render 会补 <!doctype>，与 ensureHTMLDoc 那一份
// 逐字对不上时（模型路径的判据会读出来）要知道差异出在哪一层。
func RenderStructureRoot(st *Structure) (string, error) {
	var sb strings.Builder
	if err := html.Render(&sb, st.root); err != nil {
		return "", fmt.Errorf("序列化合成后的模板失败：%w", err)
	}
	return sb.String(), nil
}
