package tplimport

// structure_quality_test.go：模板化质量的**往返闸门**——合成出来的模板配上抽出来的数据，
// 渲回去的纯文本必须与原文档逐字一致（顺序也一致）。
//
// 为什么拿这个当闸门（2026-10-26 用户裁定第 3 条「用文档测试模板化质量进行测试优化」）：
// 「模板化得好不好」有一百种说法，只有一件是会真出事的——**折完之后内容没了或串了位**。
// 删掉非样板实例、把内容位换成 {{.字段}}、把多枚条目并成一格，三种改写都可能丢字，
// 而它们共同的、也是唯一必然成立的判据就是这条往返：拿这份数据渲染这份模板，
// 得到的文本必须还是那份文档的文本。多一个字段、少一个 range 都会让它红，
// 而「栏目是不是起得好听」这种主观问题交给模型与用户，不在这里判。
//
// 十六本判据各挡一种失败形状（清单按编号留在全本，不随文件拆开放：
// 第 1 本的盘上那一半与第 11 本住在 structure_corpus_test.go，第 13~15 本住在 aligned_test.go）：
//  1. 往返一致（TestTemplatizeRoundTripFidelity / TestRealCorpusTemplatizeFidelity）：挡丢稿与串位；
//  2. 不许全量模板化（TestTemplatizeDoesNotFlattenSiblings）：字段数不随实例数与条目数长，
//     且同版式相邻块必须折出循环——这一条挡的正是「1195 个槽位、零个循环」那个被否掉的形状；
//  3. 固定文案不许挖成数据（TestTemplatizeKeepsLiteralText）：各实例逐字相同的位置必须留成字面量，
//     挡的是「28 张表的列名全变成 {{.field9}}」那次事故（现由差分证明，不靠白名单）；
//  4. 样式不同不许硬合（TestTemplatizeSameStyleOnlyFolds）：只有版式逐字相同的章节才配共用一个循环，
//     挡的是「第三章穿着第一章的衣服」——那种形状一字不丢，往返判据看不见；
//  5. 混合内容只并到最小那一层（TestTemplatizeDrillsToCells）：钻到格、并格也并到格，
//     挡的是「表格塌成一行」与「非样板实例里那句尾巴跟着节点一起没了」（实测丢 36 字）；
//  6. 段落级也要走差分（TestTemplatizeMixedRunKeepsLiteralParagraph）：一段同版式的块里
//     既有各章全等位又有不等位 ⇒ 那是固定结构，不许整段折成列表——挡的是真机那份三章 Word
//     里「本章固定说明」在落盘模板上 0 次（第 3 条那时只在叶子级生效，包内全绿、端到端才红）；
//  7. 块数不一照样折（TestTemplatizeUnequalBlockCountStillFolds）：族键比的是 run 压缩序列，
//     各章同一位多几枚同版式块仍是同一族——多出来的必须由内层循环接住。挡的是把「样式字号一致」
//     判窄成「块数也一致」：那样真接口文档那种 49 枚/38 枚的兄弟章会一章都不折（用户要的就是循环）；
//  8. 折完不许留空页（TestTemplatizeFoldLeavesNoBlankPage）：整章摘走后那张纸（wp-sec，带页面尺寸与
//     内距）空了必须连它自己一起往上删。这一形普查那 16 份量不出来——每份只有一节，
//     而壳留着就是预览里几页白纸，判据只能数张数（含壳套壳那一形，只删里层同样红）；
//  9. 成族必须连续（TestTemplatizeFamilyMustBeContiguous）：族是文档序里连着的一段，被别版式
//     那一章隔开的不许合。挡的是「字数相同、顺序不对」那 6 份——range 把条目渲在样板那处，
//     非连续成员会把后面的字面章节挪到前面，只有带顺序的往返看得见；
// 10. 标题的版式也进族键（TestTemplatizeHeadingStyleEntersFamilyKey）：正文同版式而标题字号不同的
//     两章不同键、不许合族——合了就是「第二章的标题穿着一章 16pt 的衣服」，那种形状文字一字不少，
//     只能按族数与产出字节判（与第 4 本同一族坏法，坏在标题那一枚上）；
// 11. 装得下另一份文档（TestTemplatizeHoldsAnotherDocument）：A 的模板配 B 的数据必须渲得出、
//     且 B 的每一枚内容字符串都落进渲染——前面十本都在同一份文档内成立，量的是自洽，
//     而下游唯一的消费者是「模型按 schema 填新内容」，自洽对泛化一个字都不保；
// 12. 一条循环必须是同类条目（TestTemplatizeLoopNeedsParallelItems）：空行、孤立符号与
//     「标签：值」那种说明行不许折成循环——每一枚是不同栏目，不是同一条目重复了 n 次。挡的是
//     真机那份接口文档里 ""、实例、提交数据:、{、} 被折成一条五项循环（落盘 schema 那根键 list19），
//     以及 描述：/请求方式：/请求地址： 被折成四项循环；反向那半（三枚无标签要点）必须仍成环；
// 13. 章节层对齐成族（aligned_test.go 的 TestTemplatizeAlignedFamilyKeepsRoundTrip）：
//     只有部分章节有的那一段必须落 {{with}} 可选段、且搬进样板区域时要落回它自己在原文里的位置。
//     挡的两形都是「文字静默消失」：可选段套进本列那圈 {{range}} 体内（dot 变成条目，那一位永远找不到）、
//     以及搬进来的段落接到章尾（顺序串位）——族键逐字相同那条老路根本走不到这一形；
// 14. 可选段在数据规则里是一层对象（TestTemplatizeAlignedFamilySchemaNestsSegment）：
//     平铺成条目上的一栏，就是叫模型把「只有部分章节有的那一处」当每章必填项；
// 15. 对齐那三条闸一条都不松（TestTemplatizeAlignedFamilyGates）：六形各挡一形——标题版式不同、
//     被别版式那一章隔开、只共标题（公共位不到两处）、公共位占比不到一半、层级不同、
//     以及被**已经折走的那一族**隔开（跨过去就把前后两章的文字挪到中间那族的位置上）。
//     其中「层级不同」那一形整份根本不成族（Applied=false，账面断言走不到），所以它另走一条
//     现算的尺：AlignedFamilies(nil) 必须空；两把尺都留着，撤掉层级闸的变异体才会红；
// 16. 严格族优先于对齐路（TestTemplatizeStrictFamilyPreemptsAligned）：逐位同 role 的两章必须记在
//     Families 那本账上、Aligned=0。挡的是「严格族末尾那一段不 flush」——那种坏法如今会被对齐
//     那条兜底路吸掉（同键的两章照样折成一族、往返照旧绿），只在账面上露出马脚。

import (
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/mowen/mowen-go/src/internal/template/render"
)

// plainText 一份 HTML 的全部可见文字，按文档序拼好后归一空白（往返比对用的唯一尺子）。
//
// 只看 body：头里的 <style>/<title> 在两边都逐字保留，算进去只会把「版式字节被动过」
// 与「内容丢了」两种错混成一个判决。
func plainText(t *testing.T, doc string) string {
	t.Helper()
	root, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	body := firstElement(root, "body")
	if body == nil {
		t.Fatalf("没有 body")
	}
	var sb strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
			return
		}
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "style", "script", "head", "title":
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for c := body.FirstChild; c != nil; c = c.NextSibling {
		walk(c)
	}
	// 空白全剔：字段边界、循环边界处的空格本来就会变（「A」+「B」拼成「AB」），
	// 留着它们只会把「模板少了 range」这种真错淹在噪声里。字与字的**顺序**仍然是硬判据。
	return strings.Join(strings.Fields(structNormText(sb.String())), "")
}

// assertLoopShapeMatchesData 模板里的循环/可选段动作是否成对，且每个「实例数 ≥2 的数据键」都有一枚 range。
//
// 这一条抓的是普查里真发生过的一种静默死法：数据里有两枚实例、模板上却没有对应的 range，
// 于是 {{.f3}} 落到根对象上读出空值，那一族的正文整段消失而渲染「成功」。
// 只比文本长度抓不到它（还可能因为多出空值渲染而变长），所以按结构判。
// {{with}} 与 {{range}} 共用同一枚 {{end}}，所以开动作要两型一起数。
func assertLoopShapeMatchesData(t *testing.T, pl *Plan) {
	t.Helper()
	opens := strings.Count(pl.Template, "{{range ") + strings.Count(pl.Template, "{{with ")
	ends := strings.Count(pl.Template, "{{end}}")
	if opens != ends {
		t.Fatalf("range/with=%d 与 end=%d 不成对：模板语法坏了", opens, ends)
	}
	for k, v := range pl.Data {
		items, ok := v.([]any)
		if !ok || len(items) < 2 {
			continue
		}
		if !strings.Contains(pl.Template, "{{range ."+k+"}}") {
			t.Errorf("数据 %s 有 %d 枚实例，模板里却没有 {{range .%s}}：这些实例渲不出来", k, len(items), k)
		}
	}
}

// renderPlan 用抽出来的数据渲染合成的模板，拿到那份「应该等于原文」的 HTML。
func renderPlan(t *testing.T, p *Plan) string {
	t.Helper()
	b, err := json.Marshal(p.Data)
	if err != nil {
		t.Fatalf("数据编不成 JSON：%v", err)
	}
	out, err := render.RenderBytes([]byte(p.Template), "quality", b)
	if err != nil {
		t.Fatalf("渲染失败：%v\n模板片段：%s", err, clipRunes(p.Template, 600))
	}
	return string(out)
}

// --- 夹具：三章同版式、表格行数不同、每章都带一句一模一样的说明行 ---

// qualityDoc 是一份手写的最小 wordproc 形状（<div class="wp-doc"> → <section class="wp-sec"> → <p>，
// 表格只有 tbody、头行带 data-header）。三章的版式逐字相同，块数与表行数不同。
func qualityDoc() string {
	cell := func(s string) string { return `<td style="font-size:10pt"><span>` + s + `</span></td>` }
	dataRow := func(a, b string) string { return "<tr>" + cell(a) + cell(b) + "</tr>" }
	headRow := `<tr data-header="1">` + cell("名称") + cell("类型") + `</tr>`
	para := func(style, s string) string {
		return `<p data-kind="paragraph" style="` + style + `"><span>` + s + `</span></p>`
	}
	head := func(s string) string {
		return `<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>` + s + `</span></p>`
	}
	ch := func(title, body string, rows string) string {
		return head(title) + para("font-size:12pt", body) +
			para("font-size:10pt;text-align:center", "本章固定说明：所有尺寸单位均为毫米。") +
			`<table class="wp-tbl"><tbody>` + headRow + rows + `</tbody></table>`
	}
	return `<!doctype html><html><head><style>.wp-doc{color:#111}</style></head><body><div class="wp-doc">` +
		`<section class="wp-sec">` + ch("第一章 总则", "总则适用范围见下。",
		dataRow("宽度", "int")+dataRow("高度", "int")) + `</section>` +
		`<section class="wp-sec">` + ch("第二章 参数", "参数表随设备型号变化。",
		dataRow("温度", "float")+dataRow("湿度", "float")+dataRow("电量", "int")) + `</section>` +
		`<section class="wp-sec">` + ch("第三章 附录", "附录只列一项。",
		dataRow("备注", "string")) + `</section>` +
		`</div></body></html>`
}

func TestTemplatizeRoundTripFidelity(t *testing.T) {
	doc := qualityDoc()
	before := plainText(t, doc)

	pl, err := Templatize(doc)
	if err != nil {
		t.Fatalf("Templatize 报错：%v", err)
	}
	if !pl.Applied {
		t.Fatalf("三章同版式必须合族，这里 Applied=false（账面 %+v）", pl.Report)
	}
	assertLoopShapeMatchesData(t, pl)
	after := plainText(t, renderPlan(t, pl))
	if after != before {
		t.Fatalf("往返文本不一致：合成+渲染丢了或串了内容\n原=%d字 渲=%d字\n原: %s\n渲: %s",
			len(before), len(after), clipRunes(before, 300), clipRunes(after, 300))
	}
	if !strings.Contains(pl.Template, "{{range .fam1}}") {
		t.Errorf("族循环没包上：\n%s", clipRunes(pl.Template, 400))
	}
}

func TestTemplatizeDoesNotFlattenSiblings(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil || !pl.Applied {
		t.Fatalf("这份夹具必须合成（applied=%v err=%v）", pl.Applied, err)
	}
	st, err := AnalyzeStructure(qualityDoc())
	if err != nil {
		t.Fatalf("结构读不出：%v", err)
	}
	old := st.leafCount // 旧层在这里打槽：合不合并都这么多
	if pl.Report.Vars >= old {
		t.Errorf("字段数 %d 没有低于内容位数 %d：还是在摊平成独立栏目", pl.Report.Vars, old)
	}
	if pl.Report.Lists == 0 {
		t.Error("一个循环都没有：同版式的表行没折成 range")
	}
	if pl.Report.Literals == 0 {
		t.Error("没有任何位置被判为字面量：差分证据没起作用")
	}
	// 字段数不随条目数长：再加一章（同版式、多两行），字段总数必须纹丝不动。
	two := strings.Replace(qualityDoc(), `</div></body></html>`,
		`<section class="wp-sec">`+
			`<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>第四章 追加</span></p>`+
			`<p data-kind="paragraph" style="font-size:12pt"><span>追加一章的正文。</span></p>`+
			`<p data-kind="paragraph" style="font-size:10pt;text-align:center"><span>本章固定说明：所有尺寸单位均为毫米。</span></p>`+
			`<table class="wp-tbl"><tbody><tr data-header="1"><td style="font-size:10pt"><span>名称</span></td><td style="font-size:10pt"><span>类型</span></td></tr>`+
			`<td-rows></td-rows></tbody></table></section></div></body></html>`, 1)
	two = strings.Replace(two, `<td-rows></td-rows>`,
		`<tr><td style="font-size:10pt"><span>甲</span></td><td style="font-size:10pt"><span>int</span></td></tr>`+
			`<tr><td style="font-size:10pt"><span>乙</span></td><td style="font-size:10pt"><span>int</span></td></tr>`+
			`<tr><td style="font-size:10pt"><span>丙</span></td><td style="font-size:10pt"><span>int</span></td></tr>`, 1)
	pl2, err := Templatize(two)
	if err != nil || !pl2.Applied {
		t.Fatalf("四章夹具没合成（applied=%v err=%v）", pl2.Applied, err)
	}
	if pl2.Report.Vars != pl.Report.Vars {
		t.Errorf("多一章多三行，字段数从 %d 涨到 %d：条目在长栏目，循环没起作用", pl.Report.Vars, pl2.Report.Vars)
	}
	if got := plainText(t, renderPlan(t, pl2)); got != plainText(t, two) {
		t.Errorf("四章夹具往返不一致（丢了 %d 字）", len(plainText(t, two))-len(got))
	}
	if pl2.Report.AfterBytes >= pl2.Report.BeforeBytes {
		t.Errorf("模板字节没瘦：%d → %d", pl2.Report.BeforeBytes, pl2.Report.AfterBytes)
	}
}

func TestTemplatizeKeepsLiteralText(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil || !pl.Applied {
		t.Fatalf("夹具没合成（applied=%v err=%v）", pl.Applied, err)
	}
	for _, c := range pl.Cands {
		if c.Text == "名称" || c.Text == "类型" {
			t.Errorf("表头列名被挖成了数据位 %s（三处逐字相同，口径 1 应判它不变）", c.Path)
		}
		if strings.Contains(c.Text, "本章固定说明") {
			t.Errorf("固定说明被挖成了数据位 %s", c.Path)
		}
	}
	// 字面量必须还在模板字节里（不在数据里）——否则「渲染出来才有它」，人打开模板看到的是空位。
	for _, lit := range []string{"名称", "类型", "本章固定说明：所有尺寸单位均为毫米。"} {
		if !strings.Contains(pl.Template, lit) {
			t.Errorf("模板字节里没有字面量 %q：它被挖走而没留在版式上", lit)
		}
	}
	if !strings.Contains(pl.Template, `{{range .list`) {
		t.Error("表行没折成内层循环")
	}
}

// paraRunDoc 两章同版式，每章两枚**版式逐字相同**的正文段（同 font-size、同 data-kind）。
//
// 为什么这一格不能复用 qualityDoc：那份夹具的两段一上来就带着不同 style（12pt 与 10pt;center），
// 于是它们从来不同 role、也从来不成段——真机那份 docx 两段都是 11pt 才落进同一段。
// 夹具与产品共享同一个盲区，那条形状当时只在端到端红、包内全绿。
//
// litSame 决定第二枚正文是不是各章全等，两头的形状各打一次：
//   - 全等 ⇒ 这一段是「一具固定结构里夹着固定文案」，走固定位：那句留在模板上、另一段成字段，不出内层循环；
//   - 不等 ⇒ 两段都是数据，仍是「同一段重复了 n 次」那种列表，该折出内层 {{range}}。
func paraRunDoc(litSame bool) string {
	heads := []string{"第一章", "第二章"}
	bodies := []string{"第一章的可变正文。", "第二章的可变正文。"}
	lits := []string{"本章固定说明：所有尺寸单位均为毫米。", "本章固定说明：所有尺寸单位均为毫米。"}
	varies := []string{"第一章的第二段正文。", "第二章的第二段正文。"}
	seconds := lits
	if !litSame {
		seconds = varies
	}
	head := func(s string) string {
		return `<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>` + s + `</span></p>`
	}
	para := func(s string) string {
		return `<p data-kind="paragraph" style="font-size:11pt"><span>` + s + `</span></p>`
	}
	ch := func(i int) string {
		return head(heads[i]) + para(bodies[i]) + para(seconds[i])
	}
	return `<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc">` +
		`<section class="wp-sec">` + ch(0) + `</section>` +
		`<section class="wp-sec">` + ch(1) + `</section>` +
		`</div></body></html>`
}

// TestTemplatizeMixedRunKeepsLiteralParagraph 一段同版式的相邻块里夹着各章全等的那枚时，
// 整段不许折成列表：全等那枚留成字面量，不等那枚挖成字段。
//
// 这一格钉的是口径 1 在**段落级**的生效（旧形状只在叶子级生效）：段落级一折成列表，
// 那句固定说明就成了列表的一条数据，模板上整个看不见它——真机那份三章 Word 实测 0 次。
// 反向那一半（两段都不同 ⇒ 仍折列表）同批钉住，防止改道过头把真列表拆成逐实例字段。
func TestTemplatizeMixedRunKeepsLiteralParagraph(t *testing.T) {
	const lit = "本章固定说明：所有尺寸单位均为毫米。"

	// ① 夹着固定文案：走固定位。
	doc := paraRunDoc(true)
	pl, err := Templatize(doc)
	if err != nil || !pl.Applied {
		t.Fatalf("夹具没合成（applied=%v err=%v）", pl.Applied, err)
	}
	if n := strings.Count(pl.Template, lit); n != 1 {
		t.Errorf("那句各章全等的说明在模板里出现 %d 次（该留一枚字面量：0 次＝被折进列表搬走，%d 次＝章节循环没折）", n, n)
	}
	if strings.Contains(pl.Template, "第一章的可变正文。") {
		t.Error("各章不同那段留在了模板字面量里：差分证据没把它挖成字段")
	}
	if strings.Contains(pl.Template, "{{range .list") || pl.Report.Lists != 0 {
		t.Errorf("这一段被折成了内层列表循环（Lists=%d，它是固定结构不是重复条目）：\n%s",
			pl.Report.Lists, clipRunes(pl.Template, 400))
	}
	assertLoopShapeMatchesData(t, pl)
	if got := plainText(t, renderPlan(t, pl)); got != plainText(t, doc) {
		t.Errorf("固定位那一半往返不一致：\n原: %s\n渲: %s",
			clipRunes(plainText(t, doc), 300), clipRunes(got, 300))
	}

	// ② 两段各章都不同：仍是列表，必须折出内层 range。
	doc2 := paraRunDoc(false)
	pl2, err := Templatize(doc2)
	if err != nil || !pl2.Applied {
		t.Fatalf("反向夹具没合成（applied=%v err=%v）", pl2.Applied, err)
	}
	if !strings.Contains(pl2.Template, "{{range .list") || pl2.Report.Lists == 0 {
		t.Errorf("两段都不等却没折出内层循环（Lists=%d）：真列表被拆成了逐实例字段\n%s",
			pl2.Report.Lists, clipRunes(pl2.Template, 400))
	}
	assertLoopShapeMatchesData(t, pl2)
	if got := plainText(t, renderPlan(t, pl2)); got != plainText(t, doc2) {
		t.Errorf("循环位那一半往返不一致：\n原: %s\n渲: %s",
			clipRunes(plainText(t, doc2), 300), clipRunes(got, 300))
	}
}

// mixedRowDoc 两章同版式，各带一张「表头行 + 两行数据」的表，其中一行的第一格写成混合内容
// （`<span><b>加粗</b>尾巴</span>`——那一格的内容位数与别的行相同，文字却不止在内容位里）。
//
// 这一枚夹具是「逐位差分安不安全」第二道判据的靶子，mixedFirst 决定它是哪一头的靶：
//   - 混合行在后 ⇒ 样板是干净那行，只数叶子数就会放行逐位差分，非样板实例里那句尾巴
//     跟着节点一起被摘掉（实测这份夹具丢 36 字）；
//   - 混合行在前 ⇒ 样板自己就不安全，只能整块并成一格，取值必须取整块文字，
//     取那一位会把尾巴丢在数据外。
//
// 两种形状都还要求 `<td>` 的壳子在模板里：并格并到「格」这一层，不并到「行」。
func mixedRowDoc(mixedFirst bool) string {
	plain := func(s string) string { return `<td style="font-size:10pt"><span>` + s + `</span></td>` }
	mixed := func(s, tail string) string {
		return `<td style="font-size:10pt"><span><b>` + s + `</b>` + tail + `</span></td>`
	}
	head := func(s string) string {
		return `<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>` + s + `</span></p>`
	}
	row1, row2 := plain("宽度")+plain("int"), mixed("高度", "（见表后注）")+plain("mm")
	if mixedFirst {
		row1, row2 = mixed("高度", "（见表后注）")+plain("mm"), plain("宽度")+plain("int")
	}
	tbl := func(row1, row2 string) string {
		return `<table class="wp-tbl"><tbody>` +
			`<tr data-header="1">` + plain("名称") + plain("类型") + `</tr>` +
			`<tr>` + row1 + `</tr><tr>` + row2 + `</tr>` +
			`</tbody></table>`
	}
	return `<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc">` +
		`<section class="wp-sec">` + head("第一章") + tbl(row1, row2) + `</section>` +
		`<section class="wp-sec">` + head("第二章") + tbl(row1, row2) + `</section>` +
		`</div></body></html>`
}

// TestTemplatizeDrillsToCells 混合内容只并掉那一格：一个字不丢，`<td>` 的壳子必须还在模板里。
//
// 判的是**字节形状与文字总量**，两头的靶子各打一次（样板安不安全决定走哪条分支）。
func TestTemplatizeDrillsToCells(t *testing.T) {
	for _, mixedFirst := range []bool{false, true} {
		doc := mixedRowDoc(mixedFirst)
		pl, err := Templatize(doc)
		if err != nil || !pl.Applied {
			t.Fatalf("mixedFirst=%v：两章同版式必须合族（applied=%v err=%v）", mixedFirst, pl.Applied, err)
		}
		assertLoopShapeMatchesData(t, pl)
		// 表头两格 + 条目模板那行的两格：数据行折成循环后，模板上只剩一枚实例行。
		if n := strings.Count(pl.Template, "<td"); n != 4 {
			t.Errorf("mixedFirst=%v：模板上只剩 %d 枚 <td>（该是 4）——整行被并成一格，表格的壳子没了（并格账面 %d）",
				mixedFirst, n, pl.Report.Collapsed)
		}
		if !strings.Contains(pl.Template, "{{range .list") {
			t.Errorf("mixedFirst=%v：数据行没折成内层循环", mixedFirst)
		}
		if got, want := plainText(t, renderPlan(t, pl)), plainText(t, doc); got != want {
			t.Errorf("mixedFirst=%v：往返不符：原 %d 字、渲 %d 字\n原: %s\n渲: %s", mixedFirst,
				len(want), len(got), clipRunes(want, 200), clipRunes(got, 200))
		}
	}
}

// styleDoc 三章夹具：前两章正文都是 12pt，第三章正文按 bodyStyle 给。
//
// 它是「不要全量模板化」那条裁定的量尺——只有版式逐字相同的章节才配用一个循环表达。
func styleDoc(bodyStyle string) string {
	head := func(s string) string {
		return `<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>` + s + `</span></p>`
	}
	para := func(style, s string) string {
		return `<p data-kind="paragraph" style="` + style + `"><span>` + s + `</span></p>`
	}
	return `<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc">` +
		`<section class="wp-sec">` + head("第一章") + para("font-size:12pt", "第一章正文。") + `</section>` +
		`<section class="wp-sec">` + head("第二章") + para("font-size:12pt", "第二章正文。") + `</section>` +
		`<section class="wp-sec">` + head("第三章") + para(bodyStyle, "第三章正文，字号与上面两章不同。") + `</section>` +
		`</div></body></html>`
}

// TestTemplatizeSameStyleOnlyFolds 版式（字号那类签字属性）不同的章节不许合进同一个循环。
//
// 盯的分叉：unitRole 里 sigProps 那一圈属性进不进版式身份。把它们摘掉照样能过往返判据
// （文字一字不少），但渲出来的是「第三章穿着第一章的衣服」——那一章的 11pt 在模板字节里
// 再也没有落点，非样板实例整段被删、版式随样板走。所以这里判的是**字节与实例数**，不是文字。
func TestTemplatizeSameStyleOnlyFolds(t *testing.T) {
	doc := styleDoc("font-size:11pt")
	pl, err := Templatize(doc)
	if err != nil || !pl.Applied {
		t.Fatalf("前两章同版式必须合族（applied=%v err=%v）", pl.Applied, err)
	}
	if pl.Report.Families != 1 {
		t.Errorf("三章里只有一对同版式兄弟，族数应为 1，实际 %d", pl.Report.Families)
	}
	famKey, famItems := "", 0
	for k, v := range pl.Data {
		items, ok := v.([]any)
		if ok && isMachineName(k) {
			famKey, famItems = k, len(items)
		}
	}
	if famKey == "" {
		t.Fatalf("数据里没有机器名形状的数组键（合成没造出族？）：%+v", pl.Data)
	}
	if famItems != 2 {
		t.Errorf("那族有 %d 枚实例，应为 2：第三章正文样式不同，不该被折进来", famItems)
	}
	for _, lit := range []string{"font-size:11pt", "第三章正文，字号与上面两章不同。"} {
		if !strings.Contains(pl.Template, lit) {
			t.Errorf("模板字节里没有 %q：第三章被并进了别的族的循环，它自己的版式或文字没了", lit)
		}
	}
	assertLoopShapeMatchesData(t, pl)
	if got, want := plainText(t, renderPlan(t, pl)), plainText(t, doc); got != want {
		t.Errorf("往返不符：原 %d 字、渲 %d 字", len(want), len(got))
	}
}

// secDoc 四章同版式的文档：版式逐字相同，可选「每章各自一张纸」与「最后一章多一枚正文块」。
//
// 两枚开关各照一种真文档形状：
//   - perSection：wordproc 按 Word 的分节符发 `<section class="wp-sec">`，一节＝一张纸面。
//     普查那 16 份恰好每份只有一节，所以「整章摘走后剩下的空纸」在账面量不出来（见那本普查）。
//   - extra：各章**块数**不同（接口文档里 2.1 有 49 枚块、2.6 只有 38 枚）。
//     族键比的是 run 压缩序列，连续同版式的多枚块压成一位，所以这一形照样合族——
//     多出来的那一枚必须由内层循环接住，不然重新填数据时它没处放。
func secDoc(perSection, extra bool) string {
	head := func(s string) string {
		return `<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>` + s + `</span></p>`
	}
	para := func(s string) string {
		return `<p data-kind="paragraph" style="font-size:12pt"><span>` + s + `</span></p>`
	}
	ch := func(name string, bodies ...string) string {
		var b strings.Builder
		b.WriteString(head(name))
		for _, s := range bodies {
			b.WriteString(para(s))
		}
		if perSection {
			return `<section class="wp-sec">` + b.String() + `</section>`
		}
		return b.String()
	}
	last := []string{"第四章正文。"}
	if extra {
		last = append(last, "第四章比别人多出来的那一段。")
	}
	body := ch("第一章", "第一章正文。") + ch("第二章", "第二章正文。") +
		ch("第三章", "第三章正文。") + ch("第四章", last...)
	if !perSection {
		body = `<section class="wp-sec">` + body + `</section>`
	}
	return `<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc">` +
		body + `</div></body></html>`
}

// famItemsOf 数据里那一枚章节级数组的长度（机器名形状 + 数组）。
func famItemsOf(t *testing.T, pl *Plan) int {
	t.Helper()
	for k, v := range pl.Data {
		items, ok := v.([]any)
		if ok && isMachineName(k) {
			return len(items)
		}
	}
	t.Fatalf("数据里没有机器名形状的数组键（合成没造出族？）：%+v", pl.Data)
	return 0
}

// TestTemplatizeUnequalBlockCountStillFolds 同版式各章块数不一 ⇒ 仍折成一枚循环，多出来的块进内层循环、一字不丢。
//
// 这一格钉的正是用户那句「第 1 章与第 2 章段落样式字号这些都一致的，就用循环模板来实现」里
// 最容易被判窄的那一半：块数不等**不是**不折的理由。合成把连续同版式的块压成一位，
// 于是四章的族键相同；第四章多出来的那段必须由内层 {{range}} 接住（各章的条目数不同），
// 否则重新填数据时它没有落点。判据两头都量：循环形状（四枚实例、内层在）与往返（文字逐字相等）。
func TestTemplatizeUnequalBlockCountStillFolds(t *testing.T) {
	doc := secDoc(false, true)
	pl, err := Templatize(doc)
	if err != nil || !pl.Applied {
		t.Fatalf("四章同版式必须合族（applied=%v err=%v）", pl.Applied, err)
	}
	if pl.Report.Families != 1 {
		t.Errorf("族数 %d，应为 1", pl.Report.Families)
	}
	if n := strings.Count(pl.Template, "{{range .fam"); n != 1 {
		t.Errorf("章节级循环 %d 枚，应为 1：\n%s", n, clipRunes(pl.Template, 400))
	}
	if got := famItemsOf(t, pl); got != 4 {
		t.Errorf("那族有 %d 枚实例，应为 4：块数不同的第四章没被折进来，用户要的循环没起作用", got)
	}
	// 多出来的那一段必须在**数据**里，而不是在模板字面量里（那会跟着每章重渲一遍）。
	if n := strings.Count(pl.Template, "第四章比别人多出来的那一段"); n != 0 {
		t.Errorf("模板字节里出现 %d 次那句多出来的正文，应为 0：它是数据，不是版式", n)
	}
	assertLoopShapeMatchesData(t, pl)
	if got, want := plainText(t, renderPlan(t, pl)), plainText(t, doc); got != want {
		t.Errorf("往返不符（多出来的块没处放就会丢字）：原 %d 字、渲 %d 字", len(want), len(got))
	}
}

// TestTemplatizeFoldLeavesNoBlankPage 每章一张纸的文档折完之后，不许留下空纸壳。
//
// wordproc 按 Word 分节符发 `<section class="wp-sec">`，那一枚 section 带着页面尺寸与内距。
// 整章摘走之后如果壳还留着，模板预览/导出就是一页页什么都没有的白纸——普查那 16 份每份只有一节，
// 这件事在普查账面上量不出来，只能靠这一格。判据数的是**张数**：四章折成一族后只剩样板那一张。
func TestTemplatizeFoldLeavesNoBlankPage(t *testing.T) {
	doc := secDoc(true, false)
	pl, err := Templatize(doc)
	if err != nil || !pl.Applied {
		t.Fatalf("四章同版式必须合族（applied=%v err=%v）", pl.Applied, err)
	}
	if got := famItemsOf(t, pl); got != 4 {
		t.Fatalf("那族有 %d 枚实例，应为 4：夹具或合成退化了，下面那半判据就成了空转", got)
	}
	if n := strings.Count(pl.Template, `<section`); n != 1 {
		t.Errorf("模板里剩 %d 枚 <section>，应为 1：整章摘走后那张空纸壳没删，预览会多出 %d 页白纸",
			n, n-1)
	}
	if strings.Contains(pl.Template, `<section class="wp-sec"></section>`) {
		t.Errorf("模板里有空壳 section：\n%s", clipRunes(pl.Template, 400))
	}
	// 删壳不许把循环动作一起删掉：range 与 end 必须仍成对。
	if n, e := strings.Count(pl.Template, "{{range "), strings.Count(pl.Template, "{{end}}"); n != e {
		t.Errorf("range=%d 与 end=%d 不成对：删空壳把循环动作删掉了", n, e)
	}
	if got, want := plainText(t, renderPlan(t, pl)), plainText(t, doc); got != want {
		t.Errorf("往返不符：原 %d 字、渲 %d 字", len(want), len(got))
	}

	// 壳套壳那张：纸套在一页容器里，摘完整章之后**两层**都空了，只删最里层仍留下一张空页。
	// 这一格量的是往上那一条腿——只判一次就停的写法在这一形下会静默留下白纸。
	nested := strings.ReplaceAll(strings.ReplaceAll(doc,
		`<section class="wp-sec">`, `<div class="wp-page"><section class="wp-sec">`),
		`</section>`, `</section></div>`)
	pl2, err := Templatize(nested)
	if err != nil || !pl2.Applied {
		t.Fatalf("同一份形状套一层纸壳就该照旧合成（applied=%v err=%v）", pl2.Applied, err)
	}
	if got := famItemsOf(t, pl2); got != 4 {
		t.Fatalf("套壳那份只折进 %d 枚实例：夹具与不套壳那份不再同形，下面那半判据成了空转", got)
	}
	if n := strings.Count(pl2.Template, "<section"); n != 1 || strings.Count(pl2.Template, `class="wp-page"`) != 1 {
		t.Errorf("套壳那份剩 section=%d、wp-page=%d，各应为 1（外层壳空了也得跟着删）：\n%s",
			n, strings.Count(pl2.Template, `class="wp-page"`), clipRunes(pl2.Template, 400))
	}
	if got, want := plainText(t, renderPlan(t, pl2)), plainText(t, nested); got != want {
		t.Errorf("套壳那份往返不符：原 %d 字、渲 %d 字", len(want), len(got))
	}
}

// gapDoc 三章、两枚版式相同（16pt 标题 + 12pt 正文）与一枚不同（正文 14pt）。
//
// gap 决定那一枚异版式的住在**中间**还是**末尾**——这是「成族」那条规矩唯一的靶子：
//   - 中间 ⇒ 同版式那两枚在文档序里被隔开了，不成一段，不该合族；
//   - 末尾 ⇒ 同版式那两枚挨着，是一族两枚实例。
//
// 两形只差一个换序，其余字节逐字相同，所以「折不折」这件事在这一格里只由连续性决定。
func gapDoc(gap bool) string {
	head := func(s string) string {
		return `<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>` + s + `</span></p>`
	}
	para := func(style, s string) string {
		return `<p data-kind="paragraph" style="` + style + `"><span>` + s + `</span></p>`
	}
	odd := `<section class="wp-sec">` + head("乙章") + para("font-size:14pt", "乙章正文，字号与上面两章不同。") + `</section>`
	third := `<section class="wp-sec">` + head("丙章") + para("font-size:12pt", "丙章正文。") + `</section>`
	first := `<section class="wp-sec">` + head("甲章") + para("font-size:12pt", "甲章正文。") + `</section>`
	body := first + third + odd
	if gap {
		body = first + odd + third
	}
	return `<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc">` +
		body + `</div></body></html>`
}

// TestTemplatizeFamilyMustBeContiguous 族＝文档序里**连续**的、族键相同的一段，被隔开的不许合。
//
// 盯的分叉：Families() 按什么切段。这一格不是洁癖，是实测改坏的形状——把 parent 那一圈去掉、
// 只按 level 分组试过一次，普查立刻 6 份「原 8913 字，渲 8913 字」：字数相同、**顺序不对**。
// 根因是 {{range}} 把每枚条目都渲在样板那一处：非连续成员（甲、丙）被提到中间那章（乙）之前，
// 文字一字不少而次序换了。往返判据看的是**带顺序的**拼接，所以这一形只有它抓得到。
// 反向那一半（挨着的两枚必须合成一族两枚实例）同批钉住：只比 level 会让三枚并成一族，
// 把两枚异版式的也折进来，判据在族数与实例数两处同时红。
func TestTemplatizeFamilyMustBeContiguous(t *testing.T) {
	// ① 被隔开：同键也不同族，产出＝原文。
	doc := gapDoc(true)
	pl, err := Templatize(doc)
	if err != nil {
		t.Fatalf("Templatize 报错：%v", err)
	}
	if pl.Report.Families != 0 {
		t.Errorf("族数 %d，应为 0：甲、丙两章版式相同但被乙章隔开，不是一段", pl.Report.Families)
	}
	if pl.Applied {
		if got, want := plainText(t, renderPlan(t, pl)), plainText(t, doc); got != want {
			t.Errorf("把隔开的两枚折成了一族，渲回来串了位：\n原: %s\n渲: %s",
				clipRunes(want, 200), clipRunes(got, 200))
		}
		t.Errorf("Applied=true（账面 %+v）：这一形一具循环都不该有", pl.Report)
	}

	// ② 挨着：一族两枚实例，且往返仍是那把尺子。
	doc2 := gapDoc(false)
	pl2, err := Templatize(doc2)
	if err != nil || !pl2.Applied {
		t.Fatalf("挨着的两章同版式必须合族（applied=%v err=%v）", pl2.Applied, err)
	}
	if pl2.Report.Families != 1 {
		t.Errorf("族数 %d，应为 1", pl2.Report.Families)
	}
	if got := famItemsOf(t, pl2); got != 2 {
		t.Errorf("那族有 %d 枚实例，应为 2（丙章没折进来，或乙章被错折进来）", got)
	}
	assertLoopShapeMatchesData(t, pl2)
	if got, want := plainText(t, renderPlan(t, pl2)), plainText(t, doc2); got != want {
		t.Errorf("连续那一半往返不符：原 %d 字、渲 %d 字", len(want), len(got))
	}
}

// headStyleDoc 两章正文版式逐字相同（12pt），第二枚标题的字号按 differ 决定跟不跟第一枚不同。
//
// 这一形量的是「标题算不算进族键」：buildShape 把标题当该章的第一枚，所以正文一样、标题一个
// 16pt 一个 20pt 时两章**不同键**——它们不是同一套版式。
func headStyleDoc(differ bool) string {
	style2 := "font-size:16pt"
	if differ {
		style2 = "font-size:20pt"
	}
	para := func(s string) string {
		return `<p data-kind="paragraph" style="font-size:12pt"><span>` + s + `</span></p>`
	}
	head := func(style, s string) string {
		return `<p data-outline="0" data-kind="heading" style="` + style + `"><span>` + s + `</span></p>`
	}
	return `<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc">` +
		`<section class="wp-sec">` + head("font-size:16pt", "第一章") + para("第一章正文。") + `</section>` +
		`<section class="wp-sec">` + head(style2, "第二章") + para("第二章正文。") + `</section>` +
		`</div></body></html>`
}

// TestTemplatizeHeadingStyleEntersFamilyKey 正文同版式而标题不同字号的两章不许合族。
//
// 盯的分叉：buildShape 里标题进不进 seq。摘掉那一枚照样能过往返判据（两章的文字都在数据位里），
// 但渲出来的是「第二章的标题穿着一章 16pt 的衣服」——20pt 那枚在模板字节里再没有落点，
// 与「第三章穿着第一章的衣服」同一族坏法，只是坏在标题那一枚上，所以判的是**字节与族数**。
// 反向那一半（标题也相同 ⇒ 一族两枚）同批钉住：防止有人改成「标题一律不进族键」把两半都放开。
func TestTemplatizeHeadingStyleEntersFamilyKey(t *testing.T) {
	// ① 标题字号不同：不成族，产出＝原文。
	doc := headStyleDoc(true)
	pl, err := Templatize(doc)
	if err != nil {
		t.Fatalf("Templatize 报错：%v", err)
	}
	if pl.Report.Families != 0 {
		t.Errorf("族数 %d，应为 0：两章正文同版式而标题字号不同，族键该不同", pl.Report.Families)
	}
	if pl.Applied || pl.Template != doc {
		t.Errorf("Applied=%v：标题不同的两章被折成了一族（账面 %+v）", pl.Applied, pl.Report)
	}

	// ② 标题字号相同：一族两枚，往返逐字一致。
	doc2 := headStyleDoc(false)
	pl2, err := Templatize(doc2)
	if err != nil || !pl2.Applied {
		t.Fatalf("两章版式逐字相同必须合族（applied=%v err=%v）", pl2.Applied, err)
	}
	if pl2.Report.Families != 1 {
		t.Errorf("族数 %d，应为 1", pl2.Report.Families)
	}
	if got := famItemsOf(t, pl2); got != 2 {
		t.Errorf("那族有 %d 枚实例，应为 2", got)
	}
	assertLoopShapeMatchesData(t, pl2)
	if got, want := plainText(t, renderPlan(t, pl2)), plainText(t, doc2); got != want {
		t.Errorf("往返不符：原 %d 字、渲 %d 字", len(want), len(got))
	}
}

func TestTemplatizeNoOutlineIsNoOp(t *testing.T) {
	doc := `<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc">` +
		`<section class="wp-sec"><p data-kind="paragraph" style="font-size:12pt"><span>只有一段正文。</span></p>` +
		`<p data-kind="paragraph" style="font-size:12pt"><span>再来一段。</span></p></section></div></body></html>`
	pl, err := Templatize(doc)
	if err != nil {
		t.Fatalf("Templatize 报错：%v", err)
	}
	if pl.Applied {
		t.Errorf("没有 data-outline 的文档不该造族（账面 %+v）", pl.Report)
	}
	if pl.Template != doc {
		t.Errorf("Applied=false 时产出必须逐字等于输入")
	}
}

// TestTemplatizeSchemaIsLoopShaped 合成那趟产出的模板，推出来的数据规则必须是「数组 + 对象」那一型。
//
// 这一条是「不要全量模板化」在 schema 侧的落点：老形状推出来是几百枚平铺的 string 字段，
// 面板上就是一堵输入框；合成之后必须只剩几枚顶层键，其中循环位是 array、items 是那一族的字段对象。
// 判据取 render.DocSchemaOf 的真实输出（落盘的就是它），不在测试里重算形状。
func TestTemplatizeSchemaIsLoopShaped(t *testing.T) {
	pl, err := Templatize(qualityDoc())
	if err != nil || !pl.Applied {
		t.Fatalf("这份夹具必须合成（applied=%v err=%v）", pl.Applied, err)
	}
	if err := pl.Rename(map[string]string{"fam1": "章节", "fam1.f1": "章名", "fam1.f2": "章旨"}); err != nil {
		t.Fatalf("改名失败：%v", err)
	}
	js := render.DocSchemaOf([]byte(pl.Template)).JSONSchema("t")
	for _, want := range []string{`"type": "array"`, `"章节"`, `"章名"`, `"章旨"`} {
		if !strings.Contains(js, want) {
			t.Errorf("推出来的数据规则里没有 %s：%s", want, clipRunes(js, 600))
		}
	}
	// 顶层键的个数＝循环位 + 根上的字段，绝不会是「每章每段一枚」那种平铺形状。
	if n := len(pl.Data); n > 4 {
		t.Errorf("数据根上有 %d 枚顶层键：又摊平成老形状了（该是族/循环位那一型）", n)
	}
}

// assertRenamedStillRoundTrips 把这份 Plan 的**每一条**候选都改名，再渲一次比对同一份原文文字。
//
// 三条各自会坏的路径都由这一格抓：
//  · 只改了模板没改数据 ⇒ 渲染出的文字变短；
//  · 按 token 替换串了台（两处共用一枚号）⇒ 文字变长或变短；
//  · 循环位与它的字段改到了两份键上 ⇒ 整族渲成空。
// 判据里不许出现「应该有几个名字」这种硬编码数字——真机语料的形状会变，硬数字会先坏掉的是判据。
func assertRenamedStillRoundTrips(t *testing.T, name string, pl *Plan, want string) {
	t.Helper()
	mapping := allNamesOf(pl)
	if len(mapping) == 0 {
		t.Fatalf("%s：合成了模板却一条候选都没有，改名这一环没被走到", name)
	}
	if bad := pl.RenameProbe(mapping); len(bad) > 0 {
		t.Errorf("%s：候选清单上的路径本该全部能改，RenameProbe 却报：%s", name, strings.Join(bad, "；"))
		return
	}
	if err := pl.Rename(mapping); err != nil {
		t.Errorf("%s：改名失败：%v", name, err)
		return
	}
	for _, tail := range machineTokens(pl) {
		if refsOf(pl.Template, tail) > 0 {
			t.Errorf("%s：起全名之后模板上还留着机器名 %s", name, tail)
		}
	}
	if got := plainText(t, renderPlan(t, pl)); got != want {
		t.Errorf("%s：改名后往返不符（原 %d 字，渲 %d 字）", name, len(want), len(got))
	}
	js := render.DocSchemaOf([]byte(pl.Template)).JSONSchema(name)
	if js == "{}" || !strings.Contains(js, `"type": "array"`) {
		t.Errorf("%s：推不出数组形状的数据规则（schema 前 %d 字：%s）——面板上会是一堵平铺输入框",
			name, 400, clipRunes(js, 400))
	}
}

// oneChapterDoc 一章的夹具：一枚 16pt 标题 + 若干枚**版式逐字相同**的 11pt 正文段。
//
// 只有一章 ⇒ 不成族，段落成什么形状完全由 foldRun 那一段自己判，正是这一本判据单独的靶。
func oneChapterDoc(paras ...string) string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><style>x{}</style></head><body><div class="wp-doc"><section class="wp-sec">`)
	b.WriteString(`<p data-outline="0" data-kind="heading" style="font-size:16pt"><span>第一章</span></p>`)
	for _, one := range paras {
		b.WriteString(`<p data-kind="paragraph" style="font-size:11pt"><span>` + one + `</span></p>`)
	}
	b.WriteString(`</section></div></body></html>`)
	return b.String()
}

// TestTemplatizeLoopNeedsParallelItems 一条循环必须装「同一条目重复了 n 次」，不是一块内容的几行。
//
// 真机那份接口文档（章=16、族=0）里旧裁决折出过两种循环：
//   - ""、实例、提交数据:、{、} 这五枚折成一条五项循环（落盘 schema 里那根键就叫 list19，
//     面板上模型面对的是「list19 有几条、每条一个字段」这种没有任何意义的题）；
//   - 描述：用户列表 / 请求方式：POST / 请求地址：/openapi/... 折成一条四项循环
//     （每一枚是**不同栏目**，填新数据时它们各自要换值，不该共用一个条目字段）。
//
// 两头都要钉：前两形一枚都不许挖走、产出逐字等于输入；第三形（无标签的并列要点）必须仍成环且
// 条目数＝3——少了这一头，这条闸就收成了「整族不折」那个被否掉的形状。
func TestTemplatizeLoopNeedsParallelItems(t *testing.T) {
	// ① 空行与孤立符号不成条目。
	doc := oneChapterDoc("", "实例", "提交数据:", "{", "}")
	pl, err := Templatize(doc)
	if err != nil {
		t.Fatalf("Templatize 报错：%v", err)
	}
	if pl.Applied || pl.Report.Lists != 0 || pl.Template != doc {
		t.Errorf("空行与花括号被折成了数据（Lists=%d Vars=%d applied=%v）：\n%s",
			pl.Report.Lists, pl.Report.Vars, pl.Applied, clipRunes(pl.Template, 400))
	}
	// ② 「标签：值」是各一枚一栏，不是同一条目的重复。
	doc2 := oneChapterDoc("描述：用户列表", "请求方式：POST", "请求地址：/openapi/v1/personList")
	pl2, err := Templatize(doc2)
	if err != nil {
		t.Fatalf("Templatize 报错：%v", err)
	}
	if pl2.Report.Lists != 0 {
		t.Errorf("三枚不同栏目的说明行折成了内层循环（Lists=%d）：\n%s",
			pl2.Report.Lists, clipRunes(pl2.Template, 400))
	}
	for _, lit := range []string{"描述：用户列表", "请求方式：POST", "请求地址：/openapi/v1/personList"} {
		if !strings.Contains(pl2.Template, lit) {
			t.Errorf("栏目行 %q 不在模板里：它被整个搬进数据，这一栏在模板上没了落点", lit)
		}
	}
	// ③ 反向：无标签的并列要点仍必须成环。
	doc3 := oneChapterDoc("支持多轮对话。", "支持工具调用。", "支持流式返回。")
	pl3, err := Templatize(doc3)
	if err != nil {
		t.Fatalf("Templatize 报错：%v", err)
	}
	if !pl3.Applied || pl3.Report.Lists != 1 {
		t.Fatalf("三枚并列要点没折成一条循环（applied=%v Lists=%d）：闸收得过头，真列表被拆成了逐实例字段",
			pl3.Applied, pl3.Report.Lists)
	}
	items := 0
	for _, v := range pl3.Data {
		if l, ok := v.([]any); ok {
			items = len(l)
		}
	}
	if items != 3 {
		t.Errorf("循环里 %d 枚条目，应为 3", items)
	}
	assertLoopShapeMatchesData(t, pl3)
	if got, want := plainText(t, renderPlan(t, pl3)), plainText(t, doc3); got != want {
		t.Errorf("往返不符：\n原: %s\n渲: %s", clipRunes(want, 200), clipRunes(got, 200))
	}
}
