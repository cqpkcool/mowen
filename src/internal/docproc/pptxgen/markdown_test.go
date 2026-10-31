package pptxgen

import (
	"strings"
	"testing"
)

// TestParseMarkdownHeadingSplit 整篇没有 `---` 时按一级标题切分。
//
// 这是切分规则的另一半：`---` 那条由 tool/impl 的往返测试覆盖（它同批验 Build 与 docproc 读回），
// 这条留在本包自证「规则搬家了但没变」——两条都住在规则自己的包里才算钉住。
func TestParseMarkdownHeadingSplit(t *testing.T) {
	md := "# 封面\n副标题\n# 第一章\n内容\n# 第二章\n更多内容"
	slides := ParseMarkdown(md)
	if len(slides) != 3 {
		t.Fatalf("按 # 切分应得 3 张，实际 %d", len(slides))
	}
	if slides[0].Title != "封面" || slides[2].Title != "第二章" {
		t.Fatalf("标题解析错误：%q / %q", slides[0].Title, slides[2].Title)
	}
	if len(slides) != 3 || slides[1].Blocks[0].Text != "内容" {
		t.Fatalf("第二张正文 = %+v，想要一条「内容」", slides[1].Blocks)
	}
}

// TestParseMarkdownKinds 一张片里各写一条三种版式，逐块点名 kinds。
//
// 判据按 kinds 逐枚比而不是「有几块」：整条规则被回退掉时块数照旧，只有版式会一起变回去。
// 用例走 `---` 分支——简历导出（SlideMarkdown）用的正是这一支。
func TestParseMarkdownKinds(t *testing.T) {
	md := "---\n## 小节标题\n- 项目符号\n1. 有序项剥掉序号\n普通正文"
	slides := ParseMarkdown(md)
	if len(slides) != 1 {
		t.Fatalf("应得 1 张，实际 %d：%s", len(slides), dumpSlides(slides))
	}
	s := slides[0]
	if s.Title != "小节标题" {
		t.Fatalf("标题 = %q，想要「小节标题」（这一片没有一级标题，## 提为片头）", s.Title)
	}
	want := []Kind{KindBullet, KindBullet, KindText}
	if len(s.Blocks) != len(want) {
		t.Fatalf("正文块数 = %d，想要 %d：%+v", len(s.Blocks), len(want), s.Blocks)
	}
	for i, k := range want {
		if s.Blocks[i].Kind != k {
			t.Fatalf("第 %d 块版式 = %q，想要 %q", i, s.Blocks[i].Kind, k)
		}
	}
	// 序号前缀必须整段剥掉：老规则按「第一个空格/点/括号」切片，`1.` 里先命中的是点本身，
	// 于是正文带着孤零零的 `. `。这里断言剥干净的样子，留那条缺陷的写法会直接红。
	if s.Blocks[1].Text != "有序项剥掉序号" {
		t.Fatalf("有序项输出 = %q，想要 \"有序项剥掉序号\"（前缀残留会让放映时多一个点）", s.Blocks[1].Text)
	}
}

// TestParseMarkdownPromotesFirstBlockToTitle 一张片没有标题时，第一项被提为标题而不是留空标题。
func TestParseMarkdownPromotesFirstBlockToTitle(t *testing.T) {
	slides := ParseMarkdown("- 只有项目符号的一项\n- 第二项")
	if len(slides) != 1 {
		t.Fatalf("应得 1 张，实际 %d", len(slides))
	}
	if slides[0].Title != "只有项目符号的一项" {
		t.Fatalf("标题 = %q，想要第一项被提为标题", slides[0].Title)
	}
	if len(slides[0].Blocks) != 1 || slides[0].Blocks[0].Text != "第二项" {
		t.Fatalf("剩余正文 = %+v，想要只剩第二项", slides[0].Blocks)
	}
}

// TestParseMarkdownBlankOnly 全空白与纯分隔符不产出任何片：调用方据此报错，
// 而不是写出一份「能打开但一张片都没有」的 pptx（那在 doc_read 复述时看着像成功）。
func TestParseMarkdownBlankOnly(t *testing.T) {
	for _, md := range []string{"", "   \n\n  ", "---\n---\n"} {
		if got := ParseMarkdown(md); len(got) != 0 {
			t.Fatalf("输入 %q 解析出 %d 张，想要 0 张", md, len(got))
		}
	}
}

// TestParseMarkdownNoRuleSplitsOnLevelOneOnly 没有 `---` 时只有 `#` 一级标题切张，
// `##` 及更深留在本片当片内小节——与 ppt_write 工具文案那句「每个一级标题起一张新片」同一条尺子。
//
// 判据按「张数 + 第二块起的 kinds 与文本」逐枚点名，不数块：把 `##` 也拿去切张时张数会变（这条红），
// 而把片内小节整个丢掉时 kinds 会变（那条也红），两种回退都拦得住。
func TestParseMarkdownNoRuleSplitsOnLevelOneOnly(t *testing.T) {
	md := "# 片头\n## 第一节\n内容一\n## 第二节\n内容二"
	slides := ParseMarkdown(md)
	if len(slides) != 1 {
		t.Fatalf("只有一枚一级标题，应得 1 张（## 不切张），实际 %d：%s", len(slides), dumpSlides(slides))
	}
	s := slides[0]
	if s.Title != "片头" {
		t.Fatalf("片头标题 = %q，想要「片头」：%s", s.Title, dumpSlides(slides))
	}
	want := []struct {
		kind Kind
		text string
	}{
		{KindHeading, "第一节"},
		{KindText, "内容一"},
		{KindHeading, "第二节"},
		{KindText, "内容二"},
	}
	if len(s.Blocks) != len(want) {
		t.Fatalf("片内块数 = %d，想要 %d：%s", len(s.Blocks), len(want), dumpSlides(slides))
	}
	for i, w := range want {
		if s.Blocks[i].Kind != w.kind || s.Blocks[i].Text != w.text {
			t.Fatalf("第 %d 块 = %q:%q，想要 %q:%q", i, s.Blocks[i].Kind, s.Blocks[i].Text, w.kind, w.text)
		}
	}
}

// TestParseMarkdownOrderedPrefixStripped 有序项整段剥前缀：`1.` 与 `2)` 都不留残字符。
//
// 为什么单独一条而不并进 TestParseMarkdownKinds：那条只喂 `1.`，把剥法改回
// 「第一个空格/点/括号」时 `2)` 这一枚不参与判断；`1.2. 没有空格` 则是反向判据——
// 它不是列表项，被当成有序项会把正文切成空串。
func TestParseMarkdownOrderedPrefixStripped(t *testing.T) {
	slides := ParseMarkdown("# 片\n- 项目符号\n1. 做 X\n2) 做 Y\n1.2. 这不是列表")
	if len(slides) != 1 {
		t.Fatalf("应得 1 张，实际 %d：%s", len(slides), dumpSlides(slides))
	}
	b := slides[0].Blocks
	if len(b) != 4 {
		t.Fatalf("块数 = %d，想要 4：%s", len(b), dumpSlides(slides))
	}
	if b[0].Kind != KindBullet || b[0].Text != "项目符号" {
		t.Fatalf("第 0 块 = %q:%q，想要 bullet:项目符号", b[0].Kind, b[0].Text)
	}
	if b[1].Kind != KindBullet || b[1].Text != "做 X" {
		t.Fatalf("`1.` 那枚 = %q:%q，想要 bullet:做 X（前缀一点不留）", b[1].Kind, b[1].Text)
	}
	if b[2].Kind != KindBullet || b[2].Text != "做 Y" {
		t.Fatalf("`2)` 那枚 = %q:%q，想要 bullet:做 Y（前缀括号不留）", b[2].Kind, b[2].Text)
	}
	if b[3].Kind != KindText || b[3].Text != "1.2. 这不是列表" {
		t.Fatalf("序号后没有空白的行 = %q:%q，想要 text:1.2. 这不是列表（当列表项会把正文切空）", b[3].Kind, b[3].Text)
	}
}

// TestParseMarkdownRuleWinsOverHash 同时有 `---` 与 `#` 时只按 `---` 切（规则打架时的次序）。
func TestParseMarkdownRuleWinsOverHash(t *testing.T) {
	md := "---\n# 片头\n## 小节\n内容"
	slides := ParseMarkdown(md)
	if len(slides) != 1 {
		t.Fatalf("出现 `---` 就必须只按它切，期望 1 张，实际 %d：%s", len(slides), dumpSlides(slides))
	}
	if len(slides[0].Blocks) != 2 || slides[0].Blocks[0].Kind != KindHeading {
		t.Fatalf("片内小标题应留在本片正文：%+v", slides[0].Blocks)
	}
}

func dumpSlides(slides []Slide) string {
	var b strings.Builder
	for _, s := range slides {
		b.WriteString(s.Title)
		b.WriteString("|")
		for _, blk := range s.Blocks {
			b.WriteString(string(blk.Kind) + ":" + blk.Text + ";")
		}
		b.WriteString(" @@")
	}
	return b.String()
}
