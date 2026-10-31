package impl

// 命名样式参与版式的判据（ECMA-376 §17.7.2 那条取层次序）。
//
// 这一族测的是「文件没往段落上写、而 Word 会从样式表里拿的那几个数」。
// 每个期望值都带着它自己那一层的算式：样式写的是半点或 twips，
// 读数报的是磅，谁继承谁的、谁盖掉谁的，错了就断在数值上而不是断在代码上。
//
// 与 docx_layout_test.go 的分工：那份钉「该段自己写的属性读得对不对」，
// 这一份钉「没写的那些从样式表补得对不对」，两边共用同一套补法（spi.Overlay*）。

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// chainStyles 一张有继承关系的样式表：
//   - "a" 是默认段落样式（Normal 的角色，id 不叫 Normal，中文模板就是这样）：10.5pt、段后 6pt、1.5 倍行距；
//   - "1" 基于 "a"：16pt 加粗、居中、段前 18pt、段前分页、1 级；
//   - "2" 基于 "1"：14pt、左对齐、段前 12pt、2 级——加粗与那个深蓝必须继承下来；
//   - "Hyperlink" 是字符样式：单下划线＋ 0563C1，另外故意带一条 w:pPr（右对齐）——
//     它是「字符样式被段落样式 basedOn」那格的靶子：段落属性那一路不许收它；
//   - "3" 是段落样式却 basedOn 那枚字符样式，"Emph" 是字符样式却 basedOn 段落样式 "1"：
//     跨类的两条各钉一路，一钉「段落链不收字符样式」，一钉「字符链两类都收」；
//   - "Header" 只写居中（页眉那一行在 Word 里居中就是它给的）；
//   - "cyc1"/"cyc2" 互相 basedOn，"self" 指向自己：两条都必须终止而不是转死。
const chainStyles = `<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Normal"/>` +
	`<w:pPr><w:spacing w:after="120" w:line="360" w:lineRule="auto"/></w:pPr>` +
	`<w:rPr><w:sz w:val="21"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/><w:basedOn w:val="a"/>` +
	`<w:pPr><w:jc w:val="center"/><w:spacing w:before="360"/><w:outlineLvl w:val="0"/><w:pageBreakBefore/></w:pPr>` +
	`<w:rPr><w:b/><w:sz w:val="32"/><w:color w:val="0F4761"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="2"><w:name w:val="heading 2"/><w:basedOn w:val="1"/>` +
	`<w:pPr><w:jc w:val="left"/><w:spacing w:before="240"/><w:outlineLvl w:val="1"/><w:snapToGrid w:val="0"/></w:pPr>` +
	`<w:rPr><w:sz w:val="28"/></w:rPr></w:style>` +
	`<w:style w:type="character" w:styleId="Hyperlink">` +
	`<w:pPr><w:jc w:val="right"/></w:pPr>` +
	`<w:rPr><w:u w:val="single"/><w:color w:val="0563C1"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="3"><w:name w:val="cross kind"/><w:basedOn w:val="Hyperlink"/>` +
	`<w:pPr><w:spacing w:before="600"/></w:pPr><w:rPr><w:sz w:val="26"/></w:rPr></w:style>` +
	`<w:style w:type="character" w:styleId="Emph"><w:name w:val="emph"/><w:basedOn w:val="1"/>` +
	`<w:rPr><w:i/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Header"><w:pPr><w:jc w:val="center"/></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="cyc1"><w:basedOn w:val="cyc2"/>` +
	`<w:pPr><w:jc w:val="right"/></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="cyc2"><w:basedOn w:val="cyc1"/></w:style>` +
	`<w:style w:type="paragraph" w:styleId="self"><w:basedOn w:val="self"/><w:rPr><w:i/></w:rPr></w:style>` +
	// 同名重复的第二条：装载按先出现的那条算（read/mod.rs:758-760），所以这一枚 22pt 不许生效。
	`<w:style w:type="paragraph" w:styleId="2"><w:rPr><w:sz w:val="44"/></w:rPr></w:style>`

// chainBody 十段，各自走一条取层路径；段的顺序就是下面 p:N 的下标。
const chainBody = `<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>一级</w:t></w:r></w:p>` + // 0 全靠样式
	`<w:p><w:pPr><w:pStyle w:val="2"/></w:pPr><w:r><w:t>二级</w:t></w:r></w:p>` + // 1 隔代继承
	`<w:p><w:r><w:t>没样式</w:t></w:r></w:p>` + // 2 落到默认段落样式 "a"
	`<w:p><w:pPr><w:pStyle w:val="1"/><w:spacing w:before="60"/></w:pPr>` +
	`<w:r><w:rPr><w:sz w:val="24"/></w:rPr><w:t>覆盖</w:t></w:r></w:p>` + // 3 直接格式盖样式
	`<w:p><w:pPr><w:pStyle w:val="2"/></w:pPr>` +
	`<w:r><w:rPr><w:rStyle w:val="Hyperlink"/></w:rPr><w:t>链</w:t></w:r></w:p>` + // 4 字符链在段落链之上
	`<w:p><w:pPr><w:pStyle w:val="nope"/></w:pPr><w:r><w:t>悬空</w:t></w:r></w:p>` + // 5 悬空 id 不回落
	`<w:p><w:pPr><w:pStyle w:val="cyc1"/></w:pPr><w:r><w:t>环</w:t></w:r></w:p>` + // 6 成环要终止
	`<w:p><w:pPr><w:pStyle w:val="self"/></w:pPr><w:r><w:t>自指</w:t></w:r></w:p>` + // 7 自指要丢掉
	`<w:p><w:pPr><w:pStyle w:val="3"/></w:pPr><w:r><w:t>段落跨类</w:t></w:r></w:p>` + // 8 basedOn 字符样式：段落属性不收
	`<w:p><w:pPr><w:pStyle w:val="2"/></w:pPr>` +
	`<w:r><w:rPr><w:rStyle w:val="Emph"/></w:rPr><w:t>字符跨类</w:t></w:r></w:p>` // 9 字符样式 basedOn 段落样式：字符属性照收

func measureChain(t *testing.T) []spi.ParaLayout {
	t.Helper()
	lay, err := NewDocxEngine().Measure(docxWith(t, chainBody, chainStyles))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras) != 10 {
		t.Fatalf("段落数应该是 10，实得 %d", len(lay.Paras))
	}
	return lay.Paras
}

// TestStyleChainOwnProps 一段什么都不写时，那一眼「标题比正文大、还居中」必须全部来自样式。
func TestStyleChainOwnProps(t *testing.T) {
	p := measureChain(t)[0]
	// sz=32 半点 → 16pt；b 是开关元素；color 直接是 RRGGBB。
	r := p.Runs[0]
	if r.SizePt != 16 || !r.Bold || r.Color != "0F4761" {
		t.Errorf("标题样式那一条没参与：size=%v bold=%v color=%q", r.SizePt, r.Bold, r.Color)
	}
	// jc=center 与 spacing before=360（18pt）在段落这一层；after=120 与 line=360 从 "a" 继承。
	if p.Align != "center" || p.SpaceBeforePt != 18 || p.SpaceAfterPt != 6 {
		t.Errorf("段落层或继承层错：align=%q before=%v after=%v", p.Align, p.SpaceBeforePt, p.SpaceAfterPt)
	}
	if p.Line == nil || p.Line.Rule != spi.LineRuleAuto || p.Line.Value != 1.5 {
		t.Errorf("祖先那 1.5 倍行距没继承到：%+v", p.Line)
	}
	if !p.HasNavLevel || p.NavLevel != 0 || p.Kind != "heading" {
		t.Errorf("样式给的 outlineLvl 必须同时进导航与 kind：nav=%v lvl=%v kind=%q",
			p.HasNavLevel, p.NavLevel, p.Kind)
	}
	// 而直接读数那一对照旧只认该段自己写的（改了没反应的那条判据，见 docx_nav_test.go）。
	if p.HasOutline || p.OutlineLevel != 0 {
		t.Errorf("样式链的层级污染了稀疏读数那一对：has=%v lvl=%d", p.HasOutline, p.OutlineLevel)
	}
	// 段前分页住在样式里：不跟着读，预览就少翻一页，而那是整篇错位。
	if !p.PageBreakBefore {
		t.Error("样式里的 w:pageBreakBefore 没参与")
	}
	if p.StyleID != "1" {
		t.Errorf("样式 id 该是该段自己写的那一条，实得 %q", p.StyleID)
	}
}

// TestStyleChainInheritsTwoLevels 隔代继承：2 级拿到 1 级的加粗与颜色，只换掉自己点名的。
func TestStyleChainInheritsTwoLevels(t *testing.T) {
	p := measureChain(t)[1]
	r := p.Runs[0]
	// sz=28 半点 → 14pt 是自己的；b 与 color 都来自 1 级那一条。
	// 表尾还挂着一条同名的 "2"（22pt）：它必须整条被丢掉，实得 14pt 就是「按先出现的那条算」的证据。
	if r.SizePt != 14 || !r.Bold || r.Color != "0F4761" {
		t.Errorf("隔代继承断了：size=%v bold=%v color=%q", r.SizePt, r.Bold, r.Color)
	}
	// 1 级写的是居中，2 级点名 left；before 240 → 12pt 也换掉了继承的 18pt。
	if p.Align != "left" || p.SpaceBeforePt != 12 || p.SpaceAfterPt != 6 {
		t.Errorf("孙样式的点名没盖住祖先：align=%q before=%v after=%v", p.Align, p.SpaceBeforePt, p.SpaceAfterPt)
	}
	if !p.HasNavLevel || p.NavLevel != 1 {
		t.Errorf("2 级的导航层级错：nav=%v lvl=%v", p.HasNavLevel, p.NavLevel)
	}
	if !p.PageBreakBefore {
		t.Error("祖先那条段前分页没继承下来")
	}
	// 网格豁免也住在样式里：不跟着读，这一行在预览里会跟着行网格跳，Word 里却不跳。
	if !p.SnapToGridOff {
		t.Error("样式里的 w:snapToGrid w:val=0 没参与")
	}
}

// TestStyleChainDefaultStyleApplies 没写 pStyle 的段落吃到样式表自己标的那条默认段落样式。
//
// 这条是中文文档的正路：它的 Normal 的 id 是 "a"，字面 "Normal" 在表里根本不存在。
func TestStyleChainDefaultStyleApplies(t *testing.T) {
	p := measureChain(t)[2]
	r := p.Runs[0]
	if r.SizePt != 10.5 { // sz=21 半点 → 10.5pt（五号）
		t.Errorf("默认段落样式的字号没参与，实得 %v", r.SizePt)
	}
	if p.SpaceAfterPt != 6 || p.Line == nil || p.Line.Value != 1.5 {
		t.Errorf("默认段落样式的间距没参与：after=%v line=%+v", p.SpaceAfterPt, p.Line)
	}
	if p.Align != "" || p.HasNavLevel || p.Kind != "paragraph" || p.PageBreakBefore {
		t.Errorf("正文段被样式链改动过头了：%+v", p)
	}
	// 空段的行高吃同一层：夹具里没一处写段末标记，所以它按 Normal 的 10.5pt 撑。
	if p.MarkSizePt != 10.5 {
		t.Errorf("段末标记的字号没吃到样式链，实得 %v", p.MarkSizePt)
	}
}

// TestStyleChainDirectWins 直接格式永远在最后一层，而且只盖它点名的那一枚。
func TestStyleChainDirectWins(t *testing.T) {
	p := measureChain(t)[3]
	// sz=24 半点 → 12pt 盖掉样式的 16pt；before=60 → 3pt 盖掉 18pt。
	if p.Runs[0].SizePt != 12 {
		t.Errorf("直接字号没盖住样式，实得 %v", p.Runs[0].SizePt)
	}
	if p.SpaceBeforePt != 3 || p.SpaceAfterPt != 6 {
		t.Errorf("段前距没盖住（或段后被顺手改了）：before=%v after=%v", p.SpaceBeforePt, p.SpaceAfterPt)
	}
	// 没点名的那些照旧来自样式：加粗、居中、以及样式 id 本身。
	if !p.Runs[0].Bold || p.Align != "center" || p.StyleID != "1" {
		t.Errorf("直接格式把没点名的那几枚一起顶掉了：bold=%v align=%q style=%q",
			p.Runs[0].Bold, p.Align, p.StyleID)
	}
}

// TestStyleChainCharStyleOnTop 字符样式链排在段落样式链之上、直接格式之下（§17.7.2 的第三层）。
func TestStyleChainCharStyleOnTop(t *testing.T) {
	r := measureChain(t)[4].Runs[0]
	// Hyperlink 的下划线与颜色盖过 2 级那条深蓝色；字号仍来自段落链（2 级的 14pt）。
	if r.Underline != "single" || r.Color != "0563C1" {
		t.Errorf("字符样式没参与：u=%q color=%q", r.Underline, r.Color)
	}
	if r.SizePt != 14 {
		t.Errorf("段落链给的字号被字符链顶掉了，实得 %v", r.SizePt)
	}
}

// TestStyleChainDanglingIdStaysUnstyled w:pStyle 指向表里没有的 id：不回落默认样式。
//
// Word 在这里回落到 Normal，而读数跟着回落就会说出「样式表给了 10.5pt」这句文件没写的话；
// 与既有那条判据同一路（指到不存在的样式不该算它是标题）。
func TestStyleChainDanglingIdStaysUnstyled(t *testing.T) {
	p := measureChain(t)[5]
	if p.Runs[0].SizePt != wordCharSizePt {
		t.Errorf("悬空 id 该只剩内置缺省字号，实得 %v", p.Runs[0].SizePt)
	}
	if p.HasSpacing || p.Align != "" || p.HasNavLevel || p.PageBreakBefore {
		t.Errorf("悬空 id 被当成给了版式：%+v", p)
	}
}

// TestStyleChainCycleAndSelfReference 两种坏链都必须终止：互相 basedOn、以及指向自己。
//
// 环不剪断就是无限循环（读数直接挂住）；自指不丢掉就只是白叠一层，
// 但它是文件里真写了的东西，判据钉的是「它给了的那份格式仍在、且没转死」。
func TestStyleChainCycleAndSelfReference(t *testing.T) {
	paras := measureChain(t)
	if got := paras[6].Align; got != "right" {
		t.Errorf("成环的链没走到写属性的那一条，align=%q", got)
	}
	if r := paras[7].Runs[0]; !r.Italic {
		t.Error("自指样式自己的属性丢了")
	}
	// 两条都不许把内置缺省字号那句话说出来：样式表里另有默认，而这里走到了链的尽头。
	if paras[6].Runs[0].SizePt != wordCharSizePt {
		t.Errorf("环上那段的字号应该是内置缺省（链上没人写），实得 %v", paras[6].Runs[0].SizePt)
	}
}

// TestStyleChainRendersHeadings 出口那侧：样式链的数必须落到内联样式上，而不是只在读数里。
func TestStyleChainRendersHeadings(t *testing.T) {
	got := mustRender(t, docxWith(t, chainBody, chainStyles), spi.RenderOptions{})
	for _, needle := range []string{
		// 16pt 加粗深蓝、居中、段前 18pt 段后 6pt、1.5 倍行距、段前分页。
		`<span style="font-size:16pt;font-weight:bold;color:#0F4761">一级</span>`,
		`text-align:center`, `margin-top:18pt`, `margin-bottom:6pt`, `line-height:1.5`,
		`data-anchor="p:0" data-kind="heading" data-page-break-before="1" data-style="1" data-outline="0"`,
		// 14pt 那份继承来的加粗与颜色。
		`<span style="font-size:14pt;font-weight:bold;color:#0F4761">二级</span>`,
		// 字符链那枚：单下划线 + 链接蓝。
		`text-decoration-line:underline;text-decoration-style:solid`, `color:#0563C1`,
		// 没写 pStyle 的段落按默认样式的 10.5pt 画——正文比标题小这一眼就是它。
		`<span style="font-size:10.5pt">没样式</span>`,
	} {
		if !strings.Contains(got.HTML, needle) {
			t.Errorf("版式 HTML 里少了 %s，产出：\n%s", needle, got.HTML)
		}
	}
	// 反向判据：夹具一处字体都没写，样式链参与以后也不许凭空出现 font-family。
	if strings.Contains(got.HTML, "font-family") {
		t.Errorf("样式表没写字体时不许出现 font-family：\n%s", got.HTML)
	}
}

// TestHeaderStyleCentersHfStory 页眉那行的居中住在名为 Header 的样式里。
//
// 这条是「页眉在 Word 里居中带一条线、预览里贴左」的正解：部件里的段落写着
// w:pStyle="Header"，而那条样式只干一件事——居中。样式链不参与时预览永远画不出它。
func TestHeaderStyleCentersHfStory(t *testing.T) {
	body := `<w:p><w:r><w:t>正文</w:t></w:r></w:p>` +
		`<w:sectPr><w:headerReference w:type="default" r:id="rIdH"/>` +
		`<w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800" w:header="851" w:footer="992" w:gutter="0"/>` +
		`</w:sectPr>`
	header := `<w:p><w:pPr><w:pStyle w:val="Header"/></w:pPr><w:r><w:t>公司抬头</w:t></w:r></w:p>`
	file := docxWithHeaderPart(t, body, chainStyles, header)
	got := mustRender(t, file, spi.RenderOptions{})
	if !strings.Contains(got.HTML, `data-style="Header"`) {
		t.Errorf("页眉段落没带上它的样式 id：\n%s", got.HTML)
	}
	// 居中的那条 <p> 必须出现在页眉盒子里（wp-hf），而不是正文里。
	i := strings.Index(got.HTML, `class="wp-hf wp-header"`)
	if i < 0 {
		t.Fatalf("页眉盒子没画出来：\n%s", got.HTML)
	}
	hf := got.HTML[i:]
	if j := strings.Index(hf, `</div>`); j >= 0 {
		hf = hf[:j]
	}
	if !strings.Contains(hf, `text-align:center`) || !strings.Contains(hf, "公司抬头") {
		t.Errorf("Header 样式的居中没落到页眉上：%s", hf)
	}
	// 部件与正文共用一张样式表：这条警告一次都不许多出来。
	if n := strings.Count(strings.Join(got.Warnings, "\n"), "读不出结构"); n != 0 {
		t.Errorf("样式表被当成读不出（%d 次）：%+v", n, got.Warnings)
	}
}

// TestStyleChainCrossKindParagraphSide 段落样式 basedOn 字符样式：段落与字符两路都不许收它。
//
// 这一格钉的是 paraChain 里那枚 kind 判据（出处 resolve.rs:281）。它不是纸上的讲究：
// 样式表里 <w:pPr> 出现在字符样式上是合法写法（Word 自己就写，页眉那条 Header 样式
// 同时带段落与字符两族），漏了这道闸就等于让一枚字符样式去改段落的对齐与间距。
func TestStyleChainCrossKindParagraphSide(t *testing.T) {
	p := measureChain(t)[8]
	// Hyperlink 那条写着右对齐：段落链不许把它收进来，所以对齐仍是「没写」。
	if p.Align != "" {
		t.Errorf("字符样式的 w:pPr 混进了段落链：align=%q", p.Align)
	}
	// 同理，它的字符属性（链接蓝）也不该顺段落链下来——段落链给 run 的那一份只走 kind 为段落的样式。
	if r := p.Runs[0]; r.Color != "" || r.Underline != "" {
		t.Errorf("字符样式的属性顺段落链漏了下来：color=%q u=%q", r.Color, r.Underline)
	}
	// 自己那一条照旧参与：sz=26 半点 → 13pt，before=600 → 30pt。
	if p.Runs[0].SizePt != 13 || p.SpaceBeforePt != 30 {
		t.Errorf("跨类样式自己那一份没读到：size=%v before=%v", p.Runs[0].SizePt, p.SpaceBeforePt)
	}
	// 而它 basedOn 的是字符样式，所以 "a" 那条段后 6pt 与 1.5 倍行距都不该出现——
	// 链上没有别的段落样式，缺省就是缺省，不是「继承自 Normal」。
	if p.SpaceAfterPt != 0 || p.Line != nil {
		t.Errorf("凭空多出一层段落样式：after=%v line=%+v", p.SpaceAfterPt, p.Line)
	}
}

// TestStyleChainCrossKindCharSide 字符样式 basedOn 段落样式：字符属性照收（resolve.rs:347）。
//
// 与上一条正好相反的那一路，两处共用一条判据会有一边没牙：段落样式的字符属性
// （标题的加粗与深蓝）本来就是 run 的基线，字符样式挂在它上面只是再叠一层。
func TestStyleChainCrossKindCharSide(t *testing.T) {
	r := measureChain(t)[9].Runs[0]
	if !r.Bold || !r.Italic || r.Color != "0F4761" {
		t.Errorf("字符链没收下段落样式那一层：bold=%v italic=%v color=%q", r.Bold, r.Italic, r.Color)
	}
	// 叠的顺序：段落链（2 级的 14pt）→ 字符链（1 级的 16pt，Emph 自己没写字号）→ 直接格式。
	if r.SizePt != 16 {
		t.Errorf("字符链上那枚段落样式的字号没盖过段落链，实得 %v", r.SizePt)
	}
}

// TestStyleChainTerminationAndOrder 直接给 helper 下判据：链的形状（顺序、去重、封顶）。
//
// 为什么这一段不看 Measure 的输出：成环与自指在**输出**上是等价的——走满 32 层再 reverse
// 之后，最后叠上去的仍是请求的那条样式，读数一字不差。只有链本身的长度能证明那两道闸真的在。
// 判据不落在输出上的保护，留着就是「测试杀不掉的那一行」（本仓那条老规矩）。
func TestStyleChainTerminationAndOrder(t *testing.T) {
	ss := &styleSheet{byID: map[string]styleEntry{}, normalID: "Normal"}
	add := func(id, kind, base string) { ss.byID[id] = styleEntry{id: id, kind: kind, basedOn: base} }
	add("a", styleKindPara, "")
	add("1", styleKindPara, "a")
	add("2", styleKindPara, "1")
	add("cyc1", styleKindPara, "cyc2")
	add("cyc2", styleKindPara, "cyc1")
	add("self", styleKindPara, "self")
	// 一条 40 层的深链：封顶要生效，且必须停在最祖先那一侧的 32 枚之内。
	for i := 0; i < 40; i++ {
		base := ""
		if i > 0 {
			base = "d" + strconv.Itoa(i-1)
		}
		add("d"+strconv.Itoa(i), styleKindPara, base)
	}

	ids := func(l []styleEntry) []string {
		out := make([]string, 0, len(l))
		for _, e := range l {
			out = append(out, e.id)
		}
		return out
	}
	if got := ids(ss.chainOf("2")); strings.Join(got, ",") != "a,1,2" {
		t.Errorf("链该是先祖先后自己，实得 %v", got)
	}
	if got := ids(ss.chainOf("cyc1")); len(got) != 2 {
		t.Errorf("互相 basedOn 该只收两枚就断，实得 %v", got)
	}
	if got := ids(ss.chainOf("self")); len(got) != 1 {
		t.Errorf("自指该收成一条，实得 %v", got)
	}
	if got := ss.chainOf("nope"); len(got) != 0 {
		t.Errorf("悬空 basedOn 该是空链，实得 %v", got)
	}
	if got := len(ss.chainOf("d39")); got != styleChainMax {
		t.Errorf("深链没封顶在 %d 枚，实得 %d", styleChainMax, got)
	}
	// paraChain 的 kind 闸：链上那枚字符样式必须整条消失，而不是只丢段落属性。
	add("ch", styleKindChar, "1")
	if got := ids(ss.paraChain("ch")); strings.Join(got, ",") != "a,1" {
		t.Errorf("段落链收了字符样式，实得 %v", got)
	}
}

// TestStyleChainNormalBeatsDefaultFlag 字面 "Normal" 与 w:default="1" 同时存在时，前者赢。
//
// 中文模板通常只有后者，Word 模板两条都有——这时候若按 default 那枚走，
// 整篇正文的字号会跟着模板里那条「正文样式」跑，而不是 Word 认的 Normal。
// 出处：wordcraft crates/docx/src/read/mod.rs:732-741（先看有没有 Normal，没有才 alias 默认那条）。
func TestStyleChainNormalBeatsDefaultFlag(t *testing.T) {
	styles := `<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Body"/>` +
		`<w:rPr><w:sz w:val="24"/></w:rPr></w:style>` + // 12pt，但它不是 Normal
		`<w:style w:type="paragraph" w:styleId="Normal"><w:name w:val="Normal"/>` +
		`<w:rPr><w:sz w:val="21"/></w:rPr></w:style>` // 10.5pt，Word 兜底用的是它
	file := docxWith(t, `<w:p><w:r><w:t>没写样式</w:t></w:r></w:p>`, styles)
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if got := lay.Paras[0].Runs[0].SizePt; got != 10.5 {
		t.Errorf("没写 pStyle 的段落该落字面 Normal（10.5pt），实得 %v", got)
	}
}

// docxWithHeaderPart 装配一份带 word/header1.xml 的文档：正文、样式表、关系表与那枚部件。
//
// 与 docxWith 分开写，是因为夹具要多一份关系表才能走通 r:id → part 那一路；
// 把 docxWith 改成可选带 rels 会让所有既有调用点多一枚空参数，噪音比这条判据大。
func docxWithHeaderPart(t *testing.T, body, styles, header string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "in.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		"word/_rels/document.xml.rels", "word/header1.xml", "word/styles.xml"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="` + relsNS + `/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + `<w:document ` + wNS + `><w:body>` + body + `</w:body></w:document>`),
		"word/_rels/document.xml.rels": []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rIdH" Type="` + relsNS + `/header" Target="header1.xml"/></Relationships>`),
		"word/header1.xml": []byte(xmlHead + `<w:hdr ` + wNS + `>` + header + `</w:hdr>`),
		"word/styles.xml":  []byte(xmlHead + `<w:styles ` + wNS + `>` + styles + `</w:styles>`),
	}
	if err := ooxml.Build(file, order, parts); err != nil {
		t.Fatalf("装配夹具失败：%v", err)
	}
	return file
}
