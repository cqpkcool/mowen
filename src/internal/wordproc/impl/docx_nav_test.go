package impl

// 导航层级的判据（data-outline / 左侧大纲栏吃它）。
//
// 这一路的形状是「直接写的 w:outlineLvl 优先，没有就看 w:pStyle 指的样式在样式表里写的」，
// 而两种来源的**区别**正是要断的东西：读数里那一对（OutlineLevel/HasOutline）只认直接写的，
// 导航这一对（NavLevel/HasNavLevel）才带样式表回退。两边混起来，改格式时就会去改一条
// 文件里根本没有的直接属性——那条测不出错，只是「改了没反应」。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// navStyles 样式表：段落样式 "1" 声明 1 级（outlineLvl 0）、"2" 声明 2 级；
// 另有一枚**字符**样式也叫 "z"，同样写了 outlineLvl——它必须被忽略（导航按段落走）。
const navStyles = `<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/>` +
	`<w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="2"><w:name w:val="heading 2"/>` +
	`<w:pPr><w:outlineLvl w:val="1"/></w:pPr></w:style>` +
	`<w:style w:type="character" w:styleId="z">` +
	`<w:pPr><w:outlineLvl w:val="3"/></w:pPr></w:style>`

func TestNavLevelFromStyleTable(t *testing.T) {
	// 四段：① 只靠样式（"1" 声明 outlineLvl=0＝1 级）② 样式 "2" 声明 1＝2 级
	// ③ 直接写 outlineLvl=3（4 级），盖过样式 "1" 的 1 级
	// ④ 直接写 9＝显式退出大纲，样式写着 1 级也不回退。
	body := `<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>一</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="2"/></w:pPr><w:r><w:t>二</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="1"/><w:outlineLvl w:val="3"/></w:pPr><w:r><w:t>三</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="1"/><w:outlineLvl w:val="9"/></w:pPr><w:r><w:t>四</w:t></w:r></w:p>`
	path := docxWith(t, body, navStyles)
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras) != 4 {
		t.Fatalf("段落数应该是 4，实得 %d", len(lay.Paras))
	}
	// ① 样式表那一级：读数里「直接没写」与「导航有 1 级」必须同时成立，两者是不同的事实。
	p0 := lay.Paras[0]
	if !p0.HasNavLevel || p0.NavLevel != 0 {
		t.Errorf("样式表声明的层级没读出来：has=%v lvl=%d", p0.HasNavLevel, p0.NavLevel)
	}
	if p0.HasOutline || p0.OutlineLevel != 0 {
		t.Errorf("直接读数被样式表的层级污染了（那枚必须是「文件没直接写」）：%+v", p0)
	}
	if p0.Kind != "heading" {
		t.Errorf("有导航层级的段必须是 heading，实得 %q", p0.Kind)
	}
	// ② 另一条样式的 2 级＝NavLevel 1（0 基）。
	if p1 := lay.Paras[1]; !p1.HasNavLevel || p1.NavLevel != 1 {
		t.Errorf("第二条样式的层级错：has=%v lvl=%d", p1.HasNavLevel, p1.NavLevel)
	}
	// ③ 直接写的盖住样式：w:outlineLvl=3 是 4 级（0 基的 3）。
	if p2 := lay.Paras[2]; !p2.HasNavLevel || p2.NavLevel != 3 {
		t.Errorf("直接写的大纲级别没盖住样式表：has=%v lvl=%d", p2.HasNavLevel, p2.NavLevel)
	}
	// ④ 直接写 9＝升为正文文本：显式退出，不回退到样式的 1 级。
	p3 := lay.Paras[3]
	if p3.HasNavLevel {
		t.Errorf("outlineLvl=9 是显式退出大纲，不该回退到样式表：lvl=%d", p3.NavLevel)
	}
	if p3.Kind == "heading" {
		t.Errorf("退出了大纲的段不该再是 heading，实得 %q", p3.Kind)
	}
	// 直接读数要如实保留 9（稀疏读数里「写了 9」与「没写」是两个世界），
	// 与上面那句「导航里不在」并不矛盾：一个说文件写了什么，一个说大纲栏画不画。
	if !p3.HasOutline || p3.OutlineLevel != 9 {
		t.Errorf("直接读数应如实保留 9：has=%v lvl=%d", p3.HasOutline, p3.OutlineLevel)
	}
}

func TestNavLevelRendersDataOutline(t *testing.T) {
	body := `<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>章</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>正文</w:t></w:r></w:p>`
	path := docxWith(t, body, navStyles)
	got, err := NewDocxEngine().RenderHTML(path, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if !strings.Contains(got.HTML, `data-outline="0"`) {
		t.Errorf("版式 HTML 里没有 data-outline（大纲栏就只有一个平层）：%s", got.HTML)
	}
	// 正文段不该带上它——带上了大纲栏就会把每一段正文都列成条目。
	if strings.Count(got.HTML, "data-outline=") != 1 {
		t.Errorf("data-outline 只该出现在标题段上，实得 %d 处", strings.Count(got.HTML, "data-outline="))
	}
}

func TestNavLevelMissingStyleIsNotHeading(t *testing.T) {
	// w:pStyle 指到一条样式表里没有的 id：Word 静默回落 Normal，这里也必须当真。
	body := `<w:p><w:pPr><w:pStyle w:val="nope"/></w:pPr><w:r><w:t>无样式</w:t></w:r></w:p>`
	path := docxWith(t, body, navStyles)
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if lay.Paras[0].HasNavLevel || lay.Paras[0].Kind == "heading" {
		t.Errorf("指到不存在的样式不该算标题：%+v", lay.Paras[0])
	}
}

func TestNavLevelCharacterStyleIgnored(t *testing.T) {
	// 段落样式 "z" 的位置上放的是**字符**样式：导航窗格按段落走，字符样式的层级不参与。
	body := `<w:p><w:pPr><w:pStyle w:val="z"/></w:pPr><w:r><w:t>字符样式</w:t></w:r></w:p>`
	path := docxWith(t, body, navStyles)
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if lay.Paras[0].HasNavLevel {
		t.Errorf("字符样式上的 outlineLvl 不该进导航：%+v", lay.Paras[0])
	}
}
