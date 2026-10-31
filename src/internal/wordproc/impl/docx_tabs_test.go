package impl

// 制表位这一族的判据（读侧累加 + 段内跳位定位 + 递给预览的那一串）。
//
// 夹具照真实那份 WOS 协议文档的目录条目写：TOC1 自带一枚 left 630 twips 与一枚
// right 8296 twips（leader=dot），而 8296/20＝414.8pt 恰好落在那份文档的版心右缘
// （595.3pt 纸宽 − 90pt×2 边距＝415.3pt）。页码贴不上右边缘、点线整条不见，
// 就是这一族缺席时目录那一页的样子。
//
// 数值一律从夹具里的 twips 手推到磅（/20），与 docx_layout_test.go 同一口径。

import (
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// tabsStyles 四层各写一批制表位：docDefaults、默认段落样式、TOC1、基于 TOC1 的 TOC2。
// 默认样式那一枚故意写成 w:val="end"（right 的另一种写法），TOC2 那两枚分别是
// w:val="clear"（撤掉继承的那枚）与 center（新增的落点）。
const tabsStyles = `<w:docDefaults><w:pPrDefault><w:pPr>` +
	`<w:tabs><w:tab w:val="left" w:pos="960"/></w:tabs></w:pPr></w:pPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Normal"/>` +
	`<w:pPr><w:tabs><w:tab w:val="end" w:pos="1134"/></w:tabs></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="TOC1"><w:name w:val="toc 1"/><w:basedOn w:val="a"/>` +
	`<w:pPr><w:tabs><w:tab w:val="left" w:pos="630"/>` +
	`<w:tab w:val="right" w:leader="dot" w:pos="8296"/></w:tabs></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="TOC2"><w:name w:val="toc 2"/><w:basedOn w:val="TOC1"/>` +
	`<w:pPr><w:tabs><w:tab w:val="clear" w:pos="8296"/>` +
	`<w:tab w:val="center" w:pos="4320"/></w:tabs></w:pPr></w:style>`

// tabsBody 八段，下标就是下面 p:N：
// 0 TOC1 带两枚跳位（目录条目的形状）；1 TOC2（clear 撤掉右位、中心位顶上）；
// 2 段自己写 clear 加一枚新位，同时钉「pPr 里的定义不算跳位」；3 段写的落点落在继承那枚的 0.5pt 内；
// 4 没写 pStyle（只剩 docDefaults 加默认样式那两层）；5 有落点表却一个 tab 都没跳；
// 6 认不出的对齐与前导（按 left 收、前导丢掉）；7 跳位写在段末（同一个 run 里文字后面）。
const tabsBody = `<w:p><w:pPr><w:pStyle w:val="TOC1"/></w:pPr>` +
	`<w:r><w:t>1.</w:t></w:r><w:r><w:tab/></w:r><w:r><w:t>协议说明</w:t></w:r>` +
	`<w:r><w:tab/><w:t>3</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="TOC2"/></w:pPr>` +
	`<w:r><w:t>1.1</w:t></w:r><w:r><w:tab/></w:r><w:r><w:t>范围</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="TOC1"/>` +
	`<w:tabs><w:tab w:val="clear" w:pos="8296"/><w:tab w:val="left" w:pos="720"/></w:tabs></w:pPr>` +
	`<w:r><w:t>a</w:t></w:r><w:r><w:tab/></w:r><w:r><w:t>b</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="TOC1"/><w:tabs><w:tab w:val="center" w:pos="631"/></w:tabs></w:pPr>` +
	`<w:r><w:t>x</w:t></w:r><w:r><w:tab/></w:r><w:r><w:t>y</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>正文</w:t></w:r><w:r><w:tab/></w:r><w:r><w:t>尾巴</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="TOC1"/></w:pPr><w:r><w:t>没有跳位</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:tabs><w:tab w:val="num" w:leader="space" w:pos="1000"/></w:tabs></w:pPr>` +
	`<w:r><w:t>表外</w:t></w:r><w:r><w:tab/></w:r><w:r><w:t>档</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>页</w:t><w:tab/></w:r></w:p>`

func measureTabs(t *testing.T) []spi.ParaLayout {
	t.Helper()
	lay, err := NewDocxEngine().Measure(docxWith(t, tabsBody, tabsStyles))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras) != 8 {
		t.Fatalf("段落数应该是 8，实得 %d", len(lay.Paras))
	}
	return lay.Paras
}

// tabPos 把读数那一串摊成「位置,对齐,前导」的短行，逐字比对用（差一磅、错一档都看得见）。
func tabPos(stops []spi.TabStop) string {
	parts := make([]string, 0, len(stops))
	for _, t := range stops {
		parts = append(parts, strconv.FormatFloat(t.PosPt, 'f', -1, 64)+","+t.Align+","+t.Leader)
	}
	return strings.Join(parts, ";")
}

// TestTabStopsAccumulateAlongChain 目录条目那一行的落点表：三层的四枚位全在场，按位置升序。
//
// 这一格钉的是「列表族不覆盖」：TOC1 写了自己的 tabs，链上继承来的那两枚（48pt 来自
// docDefaults、56.7pt 来自默认样式）必须还在——OverlayPara 那一条「非 nil 才覆盖」的语义
// 用在这里就会变成「样式一写 tabs 就清空祖先的」，症状是那 48pt 的落点凭空消失。
func TestTabStopsAccumulateAlongChain(t *testing.T) {
	p := measureTabs(t)[0]
	if got := tabPos(p.TabStops); got != "31.5,left,;48,left,;56.7,right,;414.8,right,dot" {
		t.Errorf("沿链累加出来的落点表错：%s", got)
	}
	// 两枚 <w:tab/> 分别落在第 1、第 2 个 run 之前（编号与读数里的 Run 锚点同一口径）。
	if got := fmtInts(p.TabMarks); got != "1,2" {
		t.Errorf("跳位字符定位错（应为 run 1、run 2 之前）：%s", got)
	}
}

// TestTabStopClearRemovesInherited 链上更近那层的 w:val="clear" 撤掉同位的那一枚，而它自己不当落点。
func TestTabStopClearRemovesInherited(t *testing.T) {
	p := measureTabs(t)[1]
	if got := tabPos(p.TabStops); got != "31.5,left,;48,left,;56.7,right,;216,center," {
		t.Errorf("TOC2 那条 clear 没撤掉 414.8 的右位，或 clear 自己留下了落点：%s", got)
	}
}

// TestTabStopDirectLayerClearAndAdd 段自己写的 clear 与新位：撤完只剩三份，且
// pPr/w:tabs/w:tab 的定义元素一枚都不许算成跳位字符（两处同名，只按 local 筛就数成三枚）。
func TestTabStopDirectLayerClearAndAdd(t *testing.T) {
	p := measureTabs(t)[2]
	if got := tabPos(p.TabStops); got != "31.5,left,;36,left,;48,left,;56.7,right," {
		t.Errorf("段自己写的那两枚没并进链上结果：%s", got)
	}
	if got := fmtInts(p.TabMarks); got != "1" {
		t.Errorf("制表位定义被数成了跳位字符：%s", got)
	}
}

// TestTabStopDedupeWithinHalfPoint 同一枚位的判定半径：段写的 631 twips＝31.55pt 与链上的
// 630 twips＝31.5pt 差 0.05pt，算同一枚，后写的（center）顶掉先写的（left）。
// 没有这道半径的话两枚几乎重合的位并排在场，第一枚永远命中、点线画在错的那一枚上。
func TestTabStopDedupeWithinHalfPoint(t *testing.T) {
	p := measureTabs(t)[3]
	if got := tabPos(p.TabStops); got != "31.55,center,;48,left,;56.7,right,;414.8,right,dot" {
		t.Errorf("0.5pt 内的同位替换没生效：%s", got)
	}
}

// TestTabStopDefaultsLayerParticipates 没写 pStyle 的那一段：落点表来自 docDefaults 加默认样式。
// 少了 docDefaults 那一层，这一格只剩 56.7pt 一枚，而它是全文缺省位——最常在正文里被跳到。
func TestTabStopDefaultsLayerParticipates(t *testing.T) {
	p := measureTabs(t)[4]
	if got := tabPos(p.TabStops); got != "48,left,;56.7,right," {
		t.Errorf("docDefaults 与默认段落样式那两层没累加：%s", got)
	}
}

// TestTabsWithoutTabMarkStillReadsStops 有落点表但一次没跳：两份读数各报各的，不许互相顶替。
// 出口在这一格仍发 data-tabs（它是文件里写明的事实），但不许凭空多出 .wp-tab。
func TestTabsWithoutTabMarkStillReadsStops(t *testing.T) {
	p := measureTabs(t)[5]
	if len(p.TabStops) != 4 {
		t.Errorf("落点表该有 4 枚，实得 %d", len(p.TabStops))
	}
	if p.TabMarks != nil {
		t.Errorf("这一段没有跳位字符，TabMarks 必须是空：%v", p.TabMarks)
	}
	got := mustRender(t, docxWith(t, tabsBody, tabsStyles), spi.RenderOptions{}).HTML
	i := strings.Index(got, `data-anchor="p:5"`)
	j := strings.Index(got, `data-anchor="p:6"`)
	if i < 0 || j < 0 || j <= i {
		t.Fatalf("取不到 p:5 那一段的区间：i=%d j=%d", i, j)
	}
	if !strings.Contains(got[i:j], `data-tabs=`) {
		t.Errorf("p:5 的落点表没发出去：%s", got[i:j])
	}
	if strings.Contains(got[i:j], `class="wp-tab"`) {
		t.Errorf("p:5 没有 tab 字符却画了跳位占位：%s", got[i:j])
	}
}

// TestTabAlignAndLeaderTables 表外的对齐按 left 收、表外的前导整条丢掉。
//
// 这一格是安全判据不是宽容判据：这一串要原样进 HTML 的 data-tabs 属性，浏览器按它选分支。
// 文档里写什么就透传什么，等于让任意属性值决定选择形状——同一条链上 w:color 为此只认 RRGGBB。
func TestTabAlignAndLeaderTables(t *testing.T) {
	p := measureTabs(t)[6]
	// w:val="num" 与 w:leader="space" 都在表外：位留下（50pt）、对齐归 left、前导归空。
	if !strings.Contains(tabPos(p.TabStops), "50,left,;") {
		t.Errorf("表外取值没收进缺省档：%s", tabPos(p.TabStops))
	}
	for _, s := range p.TabStops {
		switch s.Align {
		case "left", "center", "right", "decimal", "bar":
		default:
			t.Errorf("对齐漏进了表外值：%q", s.Align)
		}
		switch s.Leader {
		case "", "dot", "hyphen", "underscore", "middleDot":
		default:
			t.Errorf("前导漏进了表外值：%q", s.Leader)
		}
	}
}

// TestTabStopsCappedAt64 一条样式里最多收 64 枚（wordcraft props.rs:285 的 take(64)）。
// 上界挡的是「一份坏文件把一次同步渲染撑爆」，而它只在真的过一遍读取时才成立，所以造 65 枚。
func TestTabStopsCappedAt64(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<w:p><w:pPr><w:tabs>`)
	for i := 1; i <= 65; i++ {
		b.WriteString(`<w:tab w:val="left" w:pos="`)
		b.WriteString(strconv.Itoa(i))
		b.WriteString(`"/>`)
	}
	b.WriteString(`</w:tabs></w:pPr><w:r><w:t>多</w:t></w:r><w:r><w:tab/></w:r><w:r><w:t>枚</w:t></w:r></w:p>`)
	lay, err := NewDocxEngine().Measure(docxWith(t, b.String(), ""))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if n := len(lay.Paras[0].TabStops); n != 64 {
		t.Errorf("65 枚制表位该只收 64 枚，实得 %d", n)
	}
}

// TestRenderHTMLTabsAttr 出口递给预览的那两份：属性里是落点表，run 之间是跳位占位。
//
// 钉的是「谁先谁后」而不只是「都在场」：占位排在第 0 个 run 之后、第 1 个之前，
// 点线才会画在「1.」与「协议说明」之间；排错了位在 HTML 里看不出来，只在页面上偏一格。
func TestRenderHTMLTabsAttr(t *testing.T) {
	got := mustRender(t, docxWith(t, tabsBody, tabsStyles), spi.RenderOptions{}).HTML
	i := strings.Index(got, `data-anchor="p:0"`)
	j := strings.Index(got, `data-anchor="p:1"`)
	if i < 0 || j < 0 || j <= i {
		t.Fatalf("取不到 p:0 那一段的区间：i=%d j=%d", i, j)
	}
	seg := got[i:j]
	if !strings.Contains(seg, `data-tabs="31.5,left,;48,left,;56.7,right,;414.8,right,dot"`) {
		t.Errorf("落点表那一串属性值错：%s", seg)
	}
	if n := strings.Count(seg, `class="wp-tab"`); n != 2 {
		t.Errorf("跳位占位该有两枚，实得 %d：%s", n, seg)
	}
	k := strings.Index(seg, `class="wp-tab"`)
	if !(strings.Contains(seg, "1.") && k > strings.Index(seg, ">1.<") && k < strings.Index(seg, ">协议说明<")) {
		t.Errorf("第一枚跳位没排在 1. 与协议说明之间：%s", seg)
	}
}

// TestTabMarkAfterLastRun 跳位写在段末的那种写法（<w:r><w:t>页</w:t><w:tab/></w:r>）：
// 它的偏移量比最后一个 run 还靠后，定位只能是 len(runs)，
// 于是出口靠的是 run 循环**之后**那一次补发，而不是循环里的那一道 <=。
// 真实目录条目里这一枚常贴在页码前面（文字与 tab 同在一个 run），少补那一次就整条断线。
func TestTabMarkAfterLastRun(t *testing.T) {
	p := measureTabs(t)[7]
	if got := fmtInts(p.TabMarks); got != "1" {
		t.Errorf("段末跳位该定位在最后一个 run 之后（len(runs)=1），实得 %s", got)
	}
	got := mustRender(t, docxWith(t, tabsBody, tabsStyles), spi.RenderOptions{}).HTML
	i := strings.Index(got, `data-anchor="p:7"`)
	if i < 0 {
		t.Fatalf("取不到 p:7 那一段：%s", got)
	}
	seg := got[i:]
	k := strings.Index(seg, `class="wp-tab"`)
	if k < strings.Index(seg, ">页<") {
		t.Errorf("段末那枚跳位没补发在文字之后（k=%d）：%s", k, seg)
	}
}

func fmtInts(v []int) string {
	out := make([]string, 0, len(v))
	for _, n := range v {
		out = append(out, strconv.Itoa(n))
	}
	return strings.Join(out, ",")
}
