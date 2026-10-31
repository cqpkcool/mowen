package tplimport

// templatize_aligned.go：合成侧的**对齐**那一形——章节的 role 序列不完全相同（有的章节多一段、
// 少的章节那段落在别处）时，仍按严格族那套把公共位折进同一圈 {{range}}，
// 只有部分成员才有的位置落成一枚 {{with .segN}} 可选段。
//
// 为什么要另开一本（老路的族键要求逐字相同，于是「七章里有六章多一段返回码说明」那种形状
// 一章都折不动，面板上仍是七坨字面量）：判据不能松成「族键差不多就并」——
// {{range}} 会把每枚条目都渲在样板那处，硬并就是每章穿别人的衣服。
// 所以对齐由三闸守着（连着、同 level、同标题版式，且公共位数量与占比都够），
// 尺子仍是**逐字往返相等**（aligned_test.go）。
//
// 三条包装律（这一路的丢稿全都坏在包装序上，文字却一字不少 ⇒ 只有往返抓得住）：
//  1. 搬下一列之前必须越过上一列自己的那几枚 {{end}} 文本（regionTail）：
//     否则搬进来的那段落到上一段体内，本族里没有上一段的那些章节就渲不出这一段；
//  2. {{with .segN}} 必须套在本列自己那圈 {{range .listN}} 的**外面**（regionHead）：
//     套进体内就是「按条目找那一位」，整段渲不出来；
//  3. 外层 {{range .famN}} 的起点取**第一枚对齐列的** regionHead（不是样板末段之后）：
//     起点落在包装之后，前面那些列就掉在循环体外，只渲一次。
//
// 还有一条判据上的坑：空对象是假值 ⇒ 一段里各章文字逐字相同（一个字段都没挖出来）时，
// {{with}} 永远不进那一支，这段文字在渲染结果里整个没了。
// 所以 segBlank 必须把它并成一枚字段（optionalLiteral），缺席的条目给空值。

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// foldAlignedFamily 折一族**对齐**出来的章节：公共位按严格族那套折，只有部分成员有的位置落可选段。
//
// 三条形状口径（与 foldFamily 同源，只有「缺段落」这一件是新的）：
//  1. 全员都在的列 ⇒ 字段直接落在那一族的条目上，模板上不加任何条件；
//  2. 只有部分成员有的列 ⇒ 数据上嵌一层段名（items[i]["segN"] = {字段…}），
//     模板上把这一列包进 {{with .segN}}——缺席的那枚条目渲不出这一处；
//  3. 样板自己不有的列 ⇒ 第一枚有它的成员那段节点**搬进**样板区域（graft）。
//     搬而不是复制：那段版式字节是它自己的，抄一份样板的衣服给它穿，就是判据第 4、10 本
//     盯着的「穿着别人的版式」那一形；搬过来之后它仍是原字节，只是换了宿主。
func (p *templatizer) foldAlignedFamily(f *Family) {
	p.rep.Families++
	p.rep.Aligned++
	items := make([]map[string]any, len(f.Members))
	for i := range items {
		items[i] = map[string]any{}
	}
	// 先收齐「每一章站在哪张纸上」：这一族会把节点搬走、会把样板多余的同版式块摘掉，
	// 之后再问父节点就问不到了，而那张纸空了必须连它自己一起删（判据第 8 本）。
	var hosts []*html.Node
	seenHost := map[*html.Node]bool{}
	for _, m := range f.Members[1:] {
		for _, u := range m.units() {
			if h := u.Node.Parent; h != nil && !seenHost[h] {
				seenHost[h] = true
				hosts = append(hosts, h)
			}
		}
	}
	grafted := map[*html.Node]bool{}
	var att []*html.Node // 模板上活下来的节点，按文档序；外层 {{range}} 的首枚就取这里
	var tail *html.Node  // 这一段模板的尾巴：下一列搬进来时接在它之后
	// advance 收下这一列活下来的节点，并把尾巴推到「这一列自己那几枚 {{end}}」之后。
	//
	// 为什么必须越过 {{end}}：{{range .listN}} 与 {{with .segN}} 的收尾文本就插在这一列最后一枚
	// 节点之后，下一列若直接接在那枚节点身上，便落进了这一层的体内——那一层的条目/段里
	// 根本没有下一列那一位，整列渲不出来（往返当场丢字，实测接口文档每章末尾那张表就是这么没的）。
	advance := func(surv []*html.Node) {
		att = append(att, surv...)
		tail = regionTail(surv[len(surv)-1])
	}
	for _, pos := range f.Positions {
		present := 0
		for _, us := range pos.Cells {
			if us != nil {
				present++
			}
		}
		optional := present < len(f.Members) // 只有部分成员有这一处 ⇒ 落 {{with}} 可选段
		units := make([][]*Unit, 0, present)
		dests := make([]map[string]any, 0, present)
		seg := ""
		for i, us := range pos.Cells {
			if us == nil {
				continue
			}
			units = append(units, us)
			if !optional {
				dests = append(dests, items[i])
				continue
			}
			if seg == "" {
				seg = p.newSeg()
			}
			m := map[string]any{}
			items[i][seg] = m
			dests = append(dests, m)
		}
		if len(units) == 0 {
			continue
		}
		// 样板在这列没有块段 ⇒ 把第一枚有它的成员那段搬进样板区域，接在上一列之后。
		if pos.Cells[0] == nil && tail != nil {
			ref := tail
			if ref.Parent != nil {
				for _, u := range units[0] {
					detach(u.Node)
					ref.Parent.InsertBefore(u.Node, ref.NextSibling)
					grafted[u.Node] = true
					ref = u.Node
				}
				tail = ref
			}
		}
		if optional {
			// 候选路径要穿过这一层：fam1.seg3.f12，否则改名层按「fam1.f12」去数据里走会走空，
			// 模板换了名而数据没换 ⇒ 渲染时那一格读不到值。
			// 这一层必须盖到**这一段所有写字的动作**结束（含 optionalLiteral 那枚并出来的字段），
			// 早一步退栈就会让字段的路径少一层——实测改名后模板换了、数据没换，整段渲成空。
			p.prefix = append(p.prefix, seg)
		}
		p.foldRun(f.Key, units, dests)
		var surv []*html.Node
		for _, u := range units[0] {
			if u.Node != nil && u.Node.Parent != nil {
				surv = append(surv, u.Node)
			}
		}
		if len(surv) == 0 {
			if optional {
				p.prefix = p.prefix[:len(p.prefix)-1]
			}
			continue
		}
		if optional {
			if segBlank(dests) {
				// 这一列各位都被差分判成固定文案 ⇒ 段里一个字段都没有，而**空对象是假值**，
				// {{with}} 会把整段跳掉、那段文字从此渲不出来。各章「有这一处 / 没这一处」本身就是
				// 差分证据，所以整段并成一枚字段：缺席的条目给空值，这段文字才有落点。
				surv = p.optionalLiteral(f.Key, units, surv, dests, pos.Role)
			}
			// 段名那一层必须套在这一列自己那圈 {{range}} **外面**：range 的体里 dot 是条目，
			// 而段名挂在族条目上——with 落进 range 体内就按条目去找那一位，永远找不到 ⇒ 整列渲不出来。
			wrapWith(regionHead(surv[0]), surv[len(surv)-1], seg)
			p.prefix = p.prefix[:len(p.prefix)-1]
		}
		advance(surv)
	}
	p.data[f.Key] = anySlice(items)

	for _, m := range f.Members[1:] {
		for _, u := range m.units() {
			if grafted[u.Node] {
				continue // 已经搬进样板区域当条目模板用了，再摘就把模板摘了
			}
			detach(u.Node)
			p.rep.Merged++
		}
	}
	for _, h := range hosts {
		p.pruneBlankUp(h)
	}
	if len(att) > 0 {
		// 外层 range 包住整段：首尾都取「越过本段自己那几圈包装之后」的位置（收尾取尾巴，
		// 起始取越过起始文本之前的那一枚），否则外层的 {{end}} 会插在内层那几枚之前、
		// 或外层的 {{range}} 插在内层 {{with}} 之后——两层各差一位，解析就串了。
		wrapRange(regionHead(att[0]), tail, f.Key)
		p.prune(att[0])
	}
}

// regionTail 从 n 往后跳过紧跟着的那几枚纯 {{end}} 收尾文本，返回这一段模板真正的末位。
//
// 只认「整枚文本就是 {{end}}」：正文里的 {{end}} 只会出现在我们插进去的那一枚节点上，
// 文档自己不可能带（判据第 1 本的往返会先红）。
func regionTail(n *html.Node) *html.Node {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if s.Type == html.TextNode && strings.TrimSpace(s.Data) == "{{end}}" {
			n = s
			continue
		}
		break
	}
	return n
}

// regionHead 从 n 往前跳过紧跟着的那几枚 {{range}}/{{with}} 起始文本，返回这一段模板真正的首位。
//
// 与 regionTail 一对：往回遇到「上一段自己的 {{end}}」就停，所以跳掉的只会是本列刚套上的那几圈。
func regionHead(n *html.Node) *html.Node {
	for s := n.PrevSibling; s != nil; s = s.PrevSibling {
		if s.Type == html.TextNode {
			t := strings.TrimSpace(s.Data)
			if strings.HasPrefix(t, "{{range ") || strings.HasPrefix(t, "{{with ") {
				n = s
				continue
			}
		}
		break
	}
	return n
}

// segBlank 这一处可选段里是不是一个字段都没有（各成员在这处的文字逐字相同 ⇒ 差分判它不变）。
func segBlank(dests []map[string]any) bool {
	for _, m := range dests {
		if len(m) > 0 {
			return false
		}
	}
	return true
}

// optionalLiteral 把「只有部分章节有、各章文字又逐字相同」那一段并成一枚字段。
//
// 为什么不能留成字面量：{{with}} 的判真要看数据里那一位，而各章全等 ⇒ 段里没有任何字段 ⇒ 空对象 ⇒
// 整段被跳过，那段文字在渲染结果里消失（往返判据当场红）。取值就是那一段的原话，
// 缺席的章节不给这一位。回模板上活下来的节点（只剩第一枚）。
func (p *templatizer) optionalLiteral(fam string, units [][]*Unit, surv []*html.Node,
	dests []map[string]any, role string) []*html.Node {
	name := p.newVar()
	vals := make([]string, len(units))
	for i, us := range units {
		var sb strings.Builder
		for _, x := range us {
			sb.WriteString(x.Text)
		}
		vals[i] = structNormText(sb.String())
	}
	replaceChildrenWithText(surv[0], "{{."+name+"}}")
	for _, n := range surv[1:] {
		detach(n)
	}
	p.rep.Collapsed++
	p.put(fam, name, roleKind(role), vals[0], vals, dests,
		"这一处只有部分章节有（各章在这处文字相同，但缺席本身就是差分）")
	return surv[:1]
}

// newSeg 取下一个可选段的机器名（与循环名同一套机制：改名层要认它，候选路径要穿过它）。
func (p *templatizer) newSeg() string {
	p.rep.Segments++
	return "seg" + strconv.Itoa(p.rep.Segments)
}
