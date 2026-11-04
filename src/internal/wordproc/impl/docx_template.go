package impl

// 模板样式读侧：把一份 .docx 的 styles.xml 交成「原样发得回 word_typeset 的那一张表」。
//
// 与 Measure 那条读侧的分工：那条要回答「这一段现在长什么样」，所以它把 docDefaults →
// basedOn 链 → 直接格式折成一份稠密读数；这一条要回答「模板自己写了哪几条样式、各写了什么」，
// 所以它交的是**未折叠的稀疏补丁**（spi.StyleDef）。折叠过的读数发回去会把继承压平，
// 用户在 Word 里改一处标题字号、副标题跟着动那层关系就没了。
//
// 三条承重口径，改这一层前先读：
//  1. 产出次序是「被继承的在前」，不是文件里的出现次序。写侧 planStyle 认 defined ∪ planned，
//     而 planned 是**按请求顺序**累加的：一次请求里基于在后头的样式，前一条就会被整条跳过
//     （跳过只在回执里点名，模型那边看不见就照着交）。所以这里必须先做一遍拓扑。
//  2. 悬空引用当场清空并说明。basedOn/next 指向这张表里压根没有的 id 时，写侧一定判「样式不在
//     该文档里」而跳过整条；Word 自己读这种链是当作没有继承（见 chainOf 那段），
//     所以清空它既与 Word 同口径，又让这条样式本身发得出去。
//  3. 搬不走的属性逐条点名，绝不静默。制表位（tabs 压根不进 ParaPatch）与段落边框四边
//     （写侧没有对应旋钮）都在模板里真写着，只能进 Dropped；不点名的话这一层就成了
//     「读出来一堆、发回去少一批」而没人知道少了什么。

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// templateCarryKinds 这一层搬得走的两个族。
//
// 表样式与编号样式只点名不搬：表样式的属性住在 w:tblPr 与 w:tblStylePr（条件格式那一族连
// 读侧都还没参与，Measure 末尾那条警告点名过），编号那一族的定义住在 numbering.xml——
// 读侧现在解得出标记与那一级的缩进（docx_numbering.go），但 StyleDef 的形状里没有对应字段，
// 所以搬运这一族仍然只能点名：发出去就成了「声称搬走了其实没有」。
var templateCarryKinds = map[string]bool{styleKindPara: true, styleKindChar: true}

// ReadStyles 把 fileAbs 那份文档的样式表读成一张可直接发回 word_typeset 的模板表。
//
// 读不到 styles.xml **不是**错误：那种文档照样打得开，只是没有任何命名样式，
// 交出一张空表并由 Warnings 说明——空表与「文件坏了」必须由不同的话分开。
func (e *docxEngine) ReadStyles(fileAbs string) (*spi.StyleTemplate, error) {
	d, err := loadDocument(fileAbs)
	if err != nil {
		return nil, err
	}
	// 警告临时落在一份 Layout 上：readStyleSheet 的三条「读不出来」全往那里记，
	// 为这一趟另开一条警告通道就是第二把尺子。
	lay := &spi.Layout{Format: "docx", Engine: e.Name()}
	ss := readStyleSheet(d, lay)
	t := &spi.StyleTemplate{
		Engine:   e.Name(),
		Source:   filepath.Base(fileAbs),
		Defaults: spi.DefaultsPatch{Char: ss.def.char, Para: ss.def.para},
		Warnings: lay.Warnings,
	}
	t.Styles = collectStyles(ss, t)
	// 另三半在样式表之后读：它们复用这一趟已经解好的 ss（页眉的居中与下边线住在名为 Header
	// 的段落样式里），再解一遍 styles.xml 就是第二把尺子。三族都不报错——读不出就记一条说明，
	// 快照照旧交：样式表那一半是主产物，其余族缺了只该让读者知道缺了哪一块。
	t.Pages = readPageKinds(d, ss, t)
	t.HfStyles = readHfStyles(d, ss, t)
	// 直接观感实测放在最后：它走 measureParas 的稠密读数（docDefaults → 样式链 → 直接格式），
	// 样式表先收齐它才有得叠。采样失败只记说明，快照照旧交。
	t.Direct = readDirectSamples(d, ss, t)
	return t, nil
}

// collectStyles 装 Styles，并把每一处「模板里写了但没搬走」写进 t 的点名清单。
//
// 四步：族过滤 → 悬空引用当场清 → 稳定拓扑（被继承的在前）→ 属性级点名。前两步在排之前做，
// 因为拓扑只认「这张表里真有的 id」，留着悬空引用去排就会自己判自己成环。
func collectStyles(ss *styleSheet, t *spi.StyleTemplate) []spi.StyleDef {
	defined := make(map[string]bool, len(ss.order))
	for _, id := range ss.order {
		defined[id] = true
	}
	var skippedKinds []string
	defs := make([]spi.StyleDef, 0, len(ss.order))
	for _, id := range ss.order {
		en := ss.byID[id]
		label := styleLabel(en)
		if !templateCarryKinds[en.kind] {
			skippedKinds = append(skippedKinds, label+"（"+en.kind+"）")
			continue
		}
		// 悬空引用：写侧遇到「指向表里没有的 id」是整条跳过，而 Word 读它是「没有更多继承」
		// （见 chainOf 那段）。清掉它既与 Word 同口径，也让这条样式本身发得出去。
		st := spi.StyleDef{
			ID: en.id, Name: en.name, BasedOn: en.basedOn, Next: en.next,
			IsPara: en.kind == styleKindPara, Para: en.para, Char: en.char,
		}
		for _, ref := range []struct{ kind, val string }{{"basedOn", st.BasedOn}, {"next", st.Next}} {
			if ref.val == "" || ref.val == en.id {
				continue
			}
			switch {
			case !defined[ref.val]:
				t.Drop(label, ref.kind+" 指向的 "+ref.val+" 不在这张样式表里（按 Word 的读法当作没有继承，已清掉）")
				if ref.kind == "basedOn" {
					st.BasedOn = ""
				} else {
					st.Next = ""
				}
			case en.kind == styleKindPara && !templateCarryKinds[ss.byID[ref.val].kind]:
				// 引用指向一条表样式/编号样式：那条搬不走，引用照发——交付文件里恰好有同 id
				// 的样式时它就接上了，没有时这一层不替 Word 猜。
				t.Drop(label, ref.kind+" 指向的 "+ref.val+" 是 "+ss.byID[ref.val].kind+" 族，本层不搬，继承是否生效取决于交付文件里有没有同一条")
			}
		}
		// 两处属性级搬迁缺口，逐条点名（数量比「大概有些边框没搬」有用，所以报条数）。
		if n := paraBorderCount(st.Para); n > 0 {
			t.Drop(label, "段落边框 "+strconv.Itoa(n)+" 条（这一层的写侧没有对应旋钮）")
		}
		if n := len(en.tabs); n > 0 {
			t.Drop(label, "制表位 "+strconv.Itoa(n)+" 枚（样式自带的制表位不在补丁形状里，搬不过去）")
		}
		if en.num != nil {
			// 读数现在会吃这一枚（那条样式的段落因此带上编号标记），但交付的模板里没有
			// 编号定义可搬——不点名的话，「样式搬全了」就成了假话。
			t.Drop(label, "编号引用 w:numId="+en.num.NumID+"（编号的定义住在 numbering.xml，"+
				"StyleDef 的形状里没有它，搬不走；套上这条样式的段落会失去标记）")
		}
		defs = append(defs, st)
	}
	if len(skippedKinds) > 0 {
		t.Warn("该文档还有 %d 条样式不参与搬运（族不是段落/字符）：%s。",
			len(skippedKinds), strings.Join(skippedKinds, "、"))
	}
	return orderForReplay(defs, t)
}

// styleLabel 一条样式给人看的那一行的名字。
//
// 优先 w:name：内置样式的 id 是模板自己起的（中文模板里 Heading1 的 id 常是 "1"、"a3"），
// 只报 id 用户读不出是哪条；名字缺席时才回落 id，并说明是「文件没写名字」而不是「这条没名字」。
func styleLabel(en styleEntry) string {
	if nm := strings.TrimSpace(en.name); nm != "" {
		return nm
	}
	return "样式 " + en.id + "（该文档没写 w:name）"
}

// paraBorderCount 这条样式自己写了几枚段落边框。
func paraBorderCount(p spi.ParaPatch) int {
	n := 0
	for _, b := range []*spi.Border{p.BorderTop, p.BorderBottom, p.BorderLeft, p.BorderRight} {
		if b != nil {
			n++
		}
	}
	return n
}

// orderForReplay 把样式排成「被继承的在前」，稳定：同一批就绪的样式保持文件里的先后。
//
// 必须排而不是照抄文件顺序：写侧 planStyle 认 defined ∪ planned，而 planned 按请求顺序累加——
// 子样式排在父样式之前时，那一条会被整条跳过并在回执里点名，模型那边看不见就照着交第二次。
// 回第二项是「排到底了没有」：基于环（两条样式互相 basedOn）排不出来，
// 那种文件在 Word 里照打（链走 32 层封顶就断），这里只能按文件顺序交出去并如实说一声。
func orderForReplay(defs []spi.StyleDef, t *spi.StyleTemplate) []spi.StyleDef {
	pending := make(map[string]bool, len(defs))
	for _, d := range defs {
		pending[d.ID] = true
	}
	out := make([]spi.StyleDef, 0, len(defs))
	for len(pending) > 0 {
		advanced := false
		for _, d := range defs {
			if !pending[d.ID] || refsStillPending(d, pending) {
				continue
			}
			out = append(out, d)
			delete(pending, d.ID)
			advanced = true
		}
		if !advanced {
			for _, d := range defs {
				if pending[d.ID] {
					out = append(out, d)
					t.Drop(orLabel(d), "继承关系成了环（basedOn/next 互相指），复刻顺序只能按文件先后")
				}
			}
			return out
		}
	}
	return out
}

// refsStillPending 这条样式引用的 id 里还有没交出去的（自己指自己不算：那是「没有更多继承」）。
func refsStillPending(d spi.StyleDef, pending map[string]bool) bool {
	for _, ref := range []string{d.BasedOn, d.Next} {
		if ref != "" && ref != d.ID && pending[ref] {
			return true
		}
	}
	return false
}

// orLabel 拓扑那一步只剩 StyleDef 时的名字（拿不到 styleEntry，就用写侧那枚 Name/id）。
func orLabel(d spi.StyleDef) string {
	if nm := strings.TrimSpace(d.Name); nm != "" {
		return nm
	}
	return "样式 " + d.ID
}
