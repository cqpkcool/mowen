package tplimport

// aligned_test.go：**对齐成族**这一路的判据（2026-10-27 用户裁定「模板取的章节范围不对」⇒
// 章节层按 role 序列对齐、只有部分章节有的那一段落 {{with}} 可选段）。
//
// 为什么单独一本：族键逐字相同那条老路，看不见「七章里有六章多一段返回码说明」那种形状——
// 真机那份接口文档因此一章都没折（族=0），面板上仍是七坨字面量。对齐这条路有三件新东西会坏：
//   1. 搬进来的那一段（样板没有它）必须落在**它自己在原文里的那个位置**，不能跑到章尾；
//   2. 可选段那一层必须套在这一列自己那圈 {{range}} **外面**，落进体内就按条目找那一位，整段渲不出来；
//   3. 段名与段里的字段是一条路径上的两层（fam1.seg3.f12），改名只换一层就是「模板换了、数据没换」。
//
// 三条都只有一把尺抓得住：**逐字往返**（带顺序）。所以每一形都同时钉形状（账面与模板上有没有那枚
// {{with}}）与文字（渲回去与原文一字不差）。

import (
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/template/render"
)

// tailDocLands 三章的夹具：公共位四处（标题、正文、一张两列表、章末固定说明），
// 样板（第一章）之外各带一段**别人没有的**东西——第二章那处是**两枚同版式**的 14pt 段（夹在表与
// 章末说明之间），第三章那处是一枚 18pt 段（在**整章末尾**）。
//
// 这一份夹具同时钉住对齐成族那一路的六件会静默坏掉的事：
//
//	· 样板没有的那一段必须搬进样板区域（不搬＝那一章的这段文字整个没了）；
//	· 搬进来要落回它自己在原文里的那个位置：中段那处必须落在章末说明**之前**，
//	  末尾那处必须落在说明**之后**（只测其中一头，另一头的错位就看不见）；
//	· 那一段里有两枚同版式块 ⇒ 本列自己会套一圈 {{range}}，可选段那层 {{with}} 必须套在它**外面**；
//	· 第二枚搬进来的段必须落在**上一段那枚 {{end}} 之后**，否则它成了上一段的一部分，
//	  第三章没有上一段 ⇒ 这一章这段文字渲不出来；
//	· 那一段各章文字逐字相同 ⇒ 段里一个字段都没有，而空对象是假值 ⇒ 必须并成一枚字段才渲得出来；
//	· 外层 {{range .famN}} 的收尾必须越过**最后一列自己的那枚 {{end}}**：所以最后一列必须是可选段
//	  （公共位在末尾时 att 的末位就是整段末位，那条「越包装」的腿量不到）。
func tailDocLands() string {
	cell := func(s string) string { return `<td style="font-size:10pt"><span>` + s + `</span></td>` }
	para := func(style, s string) string {
		return `<p data-kind="paragraph" style="` + style + `"><span>` + s + `</span></p>`
	}
	head := func(s string) string {
		return `<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>` + s + `</span></p>`
	}
	ch := func(title, body string, mid string, end string) string {
		return head(title) + para("font-size:12pt", body) +
			`<table class="wp-tbl"><tbody>` +
			`<tr data-header="1">` + cell("名称") + cell("类型") + `</tr>` +
			`<tr>` + cell("宽度") + cell("int") + `</tr>` +
			`</tbody></table>` +
			mid + para("font-size:10pt;text-align:center", "本章固定说明：所有尺寸单位均为毫米。") + end
	}
	return `<!doctype html><html><head><style>.wp-doc{color:#111}</style></head><body><div class="wp-doc">` +
		`<section class="wp-sec">` + ch("第一章 总则", "总则适用范围见下。", "", "") + `</section>` +
		`<section class="wp-sec">` + ch("第二章 参数", "参数表随设备型号变化。",
		para("font-size:14pt", "返回码说明：400 表示失败。")+
			para("font-size:14pt", "返回码说明：200 表示成功。"), "") + `</section>` +
		`<section class="wp-sec">` + ch("第三章 附录", "附录只列一项。", "",
		para("font-size:18pt", "附录只列一项，没有返回码。")) + `</section>` +
		`</div></body></html>`
}

// TestTemplatizeAlignedFamilyKeepsRoundTrip 章节层按 role 序列对齐成族：缺的那段落 {{with}}，
// 搬进来的那一段必须落回它原来的位置，且整份逐字往返相等。
func TestTemplatizeAlignedFamilyKeepsRoundTrip(t *testing.T) {
	doc := tailDocLands()
	before := plainText(t, doc)
	pl, err := Templatize(doc)
	if err != nil || !pl.Applied {
		t.Fatalf("这三章必须对齐成族（applied=%v err=%v）", pl.Applied, err)
	}
	// 账面：一族、对齐来的、两枚可选段（第二章那处与第三章那处）。族键那条老路在这里合不成
	// （三章的 run 压缩序列各不相同）。
	if pl.Report.Aligned != 1 || pl.Report.Segments != 2 {
		t.Errorf("对齐族=%d 可选段=%d，应为 1 与 2：这一路没被走到，判据就是空转（账面 %s）",
			pl.Report.Aligned, pl.Report.Segments, pl.Report.String())
	}
	if n := famItemsOf(t, pl); n != 3 {
		t.Errorf("族循环里 %d 枚条目，应为 3（三章都要被接住，少一枚就是有一章没折进族）", n)
	}
	// 模板形状：外层 range + 两枚 with，且搬进来的那两段**不许留成模板上的字面量**
	// （留成字面量＝三章都渲它，别的章节凭空多一句）。
	if !strings.Contains(pl.Template, "{{range .fam1}}") {
		t.Errorf("族循环没包上：\n%s", clipRunes(pl.Template, 500))
	}
	if n := strings.Count(pl.Template, "{{with .seg"); n != 2 {
		t.Errorf("模板上有 %d 枚 {{with .seg，应为 2（两处只有部分章节有的那一段）：\n%s",
			n, clipRunes(pl.Template, 700))
	}
	for _, lit := range []string{"返回码说明：400 表示失败。", "附录只列一项，没有返回码。"} {
		if strings.Contains(pl.Template, lit) {
			t.Errorf("某一章独有的那句留在模板上当字面量了（%s）：别的章节会跟着渲出这句", lit)
		}
	}
	assertLoopShapeMatchesData(t, pl)
	if got := plainText(t, renderPlan(t, pl)); got != before {
		t.Errorf("往返不符（原 %d 字，渲 %d 字）：\n原: %s\n渲: %s",
			len(before), len(got), clipRunes(before, 300), clipRunes(got, 300))
	}
	// 改名那一趟要能穿过段名这一层：路径是 fam1.seg1.fN，只换一层就是「模板换了、数据没换」。
	assertRenamedStillRoundTrips(t, "对齐族夹具", pl, before)
	for _, tail := range []string{"seg1", "seg2"} {
		if refsOf(pl.Template, tail) > 0 {
			t.Errorf("起全名之后模板上还留着段名 %s：改名层没把 {{with .%s}} 这一形算进引用", tail, tail)
		}
	}
}

// TestTemplatizeAlignedFamilySchemaNestsSegment 推出来的数据规则里，可选段必须是**条目对象下面的一层对象**，
// 不是平铺在条目上的一栏（平铺了就是叫模型把「只有部分章节有的那一处」当每章必填项）。
func TestTemplatizeAlignedFamilySchemaNestsSegment(t *testing.T) {
	pl, err := Templatize(tailDocLands())
	if err != nil || !pl.Applied {
		t.Fatalf("合成失败（applied=%v err=%v）", pl.Applied, err)
	}
	js := render.DocSchemaOf([]byte(pl.Template)).JSONSchema("t")
	// 两枚段名都要推出来，且形状＝对象（里面装着那一段的字段），不是字符串、也不是数组。
	for _, seg := range []string{`"seg1"`, `"seg2"`} {
		i := strings.Index(js, seg)
		if i < 0 {
			t.Fatalf("数据规则里没有可选段那一层（%s 没被推出来）：%s", seg, clipRunes(js, 800))
		}
		if after := js[i : i+120]; !strings.Contains(after, `"type": "object"`) {
			t.Errorf("可选段 %s 推出来的形状不是对象（段名往后 120 字：%s）——{{with}} 那一层没被当成一层对象",
				seg, clipRunes(after, 120))
		}
	}
}

// styledPara 一枚块：版式（写进 style 的那个串）与文字。首枚必须是标题那一枚。
type styledPara struct{ style, text string }

// styledDocLv 按「每章 = 标题 + 若干枚块」拼一份文档（对齐那三条闸的夹具形状）。
// lvs 逐章给出 outline 层级；为 nil 或短于章数的那几章按 0 级。
func styledDocLv(lvs []int, chs [][]styledPara) string {
	var sb strings.Builder
	sb.WriteString(`<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc">`)
	for i, ch := range chs {
		lv := 0
		if i < len(lvs) {
			lv = lvs[i]
		}
		sb.WriteString(`<section class="wp-sec">`)
		for j, q := range ch {
			if j == 0 {
				sb.WriteString(`<p data-outline="` + strconv.Itoa(lv) +
					`" data-kind="heading" style="` + q.style + `"><span>` + q.text + `</span></p>`)
				continue
			}
			sb.WriteString(`<p data-kind="paragraph" style="` + q.style + `"><span>` + q.text + `</span></p>`)
		}
		sb.WriteString(`</section>`)
	}
	sb.WriteString(`</div></body></html>`)
	return sb.String()
}

// styledDoc 各章同为顶级（0 级）的便捷写法。
func styledDoc(chs [][]styledPara) string { return styledDocLv(nil, chs) }

// TestTemplatizeStrictFamilyPreemptsAligned 逐位同 role 的那两章走的是**严格族**那条路，
// 不许落到对齐路上（对齐那本账只兜「差那么几处」的形状）。
//
// 为什么要单独钉：严格族末尾不 flush 那种坏法，如今会被对齐那条兜底路吸掉——同键的两章照样折成一族、
// 往返照旧绿，只是账面把它记成「对齐来的」。这条记录下游看得见（面板上那族的身份、以及
// 「这一族是按版式对齐折的、里面有可选段」这个说法），谎报就是错。
func TestTemplatizeStrictFamilyPreemptsAligned(t *testing.T) {
	doc := styledDoc([][]styledPara{
		{{"font-size:16pt", "第一章"}, {"font-size:12pt", "甲"}, {"font-size:14pt", "甲"}},
		{{"font-size:16pt", "第二章"}, {"font-size:12pt", "乙"}, {"font-size:14pt", "乙"}},
	})
	pl, err := Templatize(doc)
	if err != nil || !pl.Applied {
		t.Fatalf("这两章逐位同 role，必须成族（applied=%v err=%v）", pl.Applied, err)
	}
	if pl.Report.Families != 1 {
		t.Errorf("族=%d，应为 1（账面 %s）", pl.Report.Families, pl.Report.String())
	}
	if pl.Report.Aligned != 0 {
		t.Errorf("对齐族=%d，应为 0：同键的两章被记成「对齐来的」——严格族那本账末尾漏了 flush 就是这么露出来的",
			pl.Report.Aligned)
	}
	if got, want := plainText(t, renderPlan(t, pl)), plainText(t, doc); got != want {
		t.Errorf("往返不符（原 %d 字，渲 %d 字）", len(want), len(got))
	}
}

// TestTemplatizeAlignedFamilyGates 对齐那三条闸一条都不许松（公共位占比另说，见下）。
//
// 六形各挡一种「硬并成一族」的形状，坏法都是**族数平白多一族、每章穿别人的衣服**，
// 文字却一字不少（往返看不见），所以只能按账面判：这一形必须 Aligned=0。
// 每一形都要单独点名它被哪条闸挡住：公共位那两把闸（数量与占比）会连带挡掉一些本来
// 就不配的形，只留一条形状专挡层级闸与标题闸，否则撤掉那两条闸的变异体照样绿。
func TestTemplatizeAlignedFamilyGates(t *testing.T) {
	cases := []struct {
		name string
		// lvs 逐章的 outline 层级（nil＝全 0 级）。
		lvs []int
		// direct 这份夹具里**没有**任何一章会被严格族折走 ⇒ 可以撇开 Templatize 的
		// Applied 闸门，直接现算「对齐那本账折出几族」并要求 0。
		direct bool
		chs    [][]styledPara
	}{
		// 各章正文两处全对得上，只有标题那枚版式不同：挡它的**只有**标题闸
		// （公共位 2/3 已过另两把闸），所以这一形必须多给一枚正文。
		{"标题版式不同", nil, true, [][]styledPara{
			{{"font-size:16pt", "第一章"}, {"font-size:12pt", "甲"}, {"font-size:14pt", "甲"}},
			{{"font-size:20pt", "第二章"}, {"font-size:12pt", "乙"}, {"font-size:14pt", "乙"}},
		}},
		{"被别版式那一章隔开", nil, true, [][]styledPara{
			{{"font-size:16pt", "第一章"}, {"font-size:12pt", "甲"}},
			{{"font-size:16pt", "第二章"}, {"font-size:14pt", "乙"}},
			{{"font-size:16pt", "第三章"}, {"font-size:12pt", "丙"}},
		}},
		{"只共标题（公共位不到两处）", nil, true, [][]styledPara{
			{{"font-size:16pt", "第一章"}, {"font-size:12pt", "甲"}},
			{{"font-size:16pt", "第二章"}, {"font-size:14pt", "乙"}},
		}},
		{"公共位占比不到一半", nil, true, [][]styledPara{
			{{"font-size:16pt", "第一章"}, {"font-size:12pt", "甲"},
				{"font-size:14pt", "甲"}, {"font-size:18pt", "甲"}, {"font-size:20pt", "甲"}},
			{{"font-size:16pt", "第二章"}, {"font-size:12pt", "乙"},
				{"font-size:22pt", "乙"}, {"font-size:24pt", "乙"},
				{"font-size:26pt", "乙"}, {"font-size:28pt", "乙"}},
		}},
		// 同版式不同层级：{{range}} 会把子章渲进父章的条目里，层级那条闸单独挡这一形。
		// 这一形两章谁也不成族 ⇒ Applied=false，账面上的断言根本走不到，所以它靠下面那条
		// 「现算族数」的尺（direct）——两把尺都留着，撤掉层级闸的变异体才会红。
		{"层级不同（同版式也不并族）", []int{0, 1}, true, [][]styledPara{
			{{"font-size:16pt", "第一章"}, {"font-size:12pt", "甲"}, {"font-size:14pt", "甲"}},
			{{"font-size:16pt", "第二章"}, {"font-size:12pt", "乙"}, {"font-size:14pt", "乙"}},
		}},
		// 中间那两章已经被严格族折走（在 skip 里）：对齐那一路必须把它们当隔断，
		// 跨过去折成一族，第一、四章的文字就都落在第二章原来的位置上（串位＝往返红）。
		{"被已折成的那族隔开（跨过去就串位）", nil, false, [][]styledPara{
			{{"font-size:16pt", "第一章"}, {"font-size:12pt", "甲"}, {"font-size:14pt", "甲"}},
			{{"font-size:16pt", "第二章"}, {"font-size:12pt", "乙"}},
			{{"font-size:16pt", "第三章"}, {"font-size:12pt", "丙"}},
			{{"font-size:16pt", "第四章"}, {"font-size:12pt", "丁"}, {"font-size:14pt", "丁"}},
		}},
	}
	for _, c := range cases {
		doc := styledDocLv(c.lvs, c.chs)
		pl, err := Templatize(doc)
		if err != nil {
			t.Fatalf("%s：Templatize 报错 %v", c.name, err)
		}
		if c.direct {
			st, err := AnalyzeStructure(doc)
			if err != nil {
				t.Fatalf("%s：结构层报错 %v", c.name, err)
			}
			// skip 给空表：这几形里没有任何一章被严格族折走，所以这条尺与产品码那趟同值。
			if n := len(st.AlignedFamilies(nil)); n != 0 {
				t.Errorf("%s：对齐那本账折出 %d 族，应为 0（这一形不该并成一族）", c.name, n)
			}
		}
		if pl.Applied && pl.Report.Aligned != 0 {
			t.Errorf("%s：对齐成族 %d，应为 0（这一形不该并成一族，并了就是每章穿别人的衣服）",
				c.name, pl.Report.Aligned)
		}
		if pl.Applied {
			assertLoopShapeMatchesData(t, pl)
			if got, want := plainText(t, renderPlan(t, pl)), plainText(t, doc); got != want {
				t.Errorf("%s：往返不符（原 %d 字，渲 %d 字）", c.name, len(want), len(got))
			}
		}
	}
}
