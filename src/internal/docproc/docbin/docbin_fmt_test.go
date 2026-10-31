package docbin

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

// 格式那一批判据：字符格式页、段落格式页、样式表与 piece 自带的 Prm。
// 夹具的字节形状照 wordcraft crates/docbin/src/tests.rs 的 rich_doc 一族造，
// 期望值取那边同名测试的断言（本模块没有的那几项——颜色、字号、边框——不在这里钉）。

// TestCharacterFormattingApplied ChpxFkp 按 CP 断出的三段：无格式 / 粗 / 粗+斜
// （tests.rs:615 character_formatting_applied 的强调版）。
func TestCharacterFormattingApplied(t *testing.T) {
	doc, err := Parse(richDoc(richSpec{
		text:   "plain bold ital\r",
		styles: []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
		fonts:  []string{"Times New Roman"},
		chpxRuns: [][2]any{
			{uint32(0), []byte(nil)},
			{uint32(6), grpprl([2]any{uint16(0x0835), []byte{0x01}})},
			{uint32(11), grpprl([2]any{uint16(0x0835), []byte{0x01}}, [2]any{uint16(0x0836), []byte{0x01}})},
		},
		papxEntries: [][3]any{{uint32(0), uint16(0), []byte(nil)}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	runs := doc.Paras[0].Runs
	if len(runs) != 3 {
		t.Fatalf("片段数=%d，应按格式边界切三段：%v", len(runs), dumpRuns(runs))
	}
	if runs[0].Text != "plain " || runs[0].Bold || runs[0].Italic {
		t.Errorf("第一段不该有格式：%+v", runs[0])
	}
	if runs[1].Text != "bold " || !runs[1].Bold {
		t.Errorf("第二段该是粗体：%+v", runs[1])
	}
	if runs[2].Text != "ital" || !runs[2].Bold || !runs[2].Italic {
		t.Errorf("第三段该是粗+斜：%+v", runs[2])
	}
}

// TestCharToggleKinds 开关型操作数的四种落法：0 关、1 开、0x80 保持、0x81 取反
// （fmt.rs:107-114；只认 0/1 的话，手动取消过加粗的老文档会整篇粗体回来）。
func TestCharToggleKinds(t *testing.T) {
	cases := []struct {
		name string
		op   byte
		want bool
	}{
		{"off", 0x00, false},
		{"on", 0x01, true},
		{"keep", 0x80, false}, // base 是零值，保持不变就是仍然不加粗
		{"invert", 0x81, true},
	}
	for _, c := range cases {
		doc, err := Parse(richDoc(richSpec{
			text:        "word\r",
			styles:      []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
			fonts:       []string{"Times New Roman"},
			chpxRuns:    [][2]any{{uint32(0), grpprl([2]any{uint16(0x0835), []byte{c.op}})}},
			papxEntries: [][3]any{{uint32(0), uint16(0), []byte(nil)}},
		}))
		if err != nil {
			t.Fatalf("%s：%v", c.name, err)
		}
		if got := doc.Paras[0].Runs[0].Bold; got != c.want {
			t.Errorf("sprmCFBold 操作数 %#02X（%s）读成 bold=%v，应为 %v", c.op, c.name, got, c.want)
		}
	}
}

// TestFontIndexResolvesToName sprmCRgFtc0 的操作数是**字体表下标**，不是字体名
// （tests.rs:638：下标 1 → 第二枚 FFN 的名字）。
func TestFontIndexResolvesToName(t *testing.T) {
	doc, err := Parse(richDoc(richSpec{
		text:        "mono\r",
		styles:      []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
		fonts:       []string{"Times New Roman", "Consolas"},
		chpxRuns:    [][2]any{{uint32(0), grpprl([2]any{uint16(0x4A4F), u16Bytes(1)})}},
		papxEntries: [][3]any{{uint32(0), uint16(0), []byte(nil)}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := doc.Paras[0].Runs[0].Font; got != "Consolas" {
		t.Errorf("字体读成 %q，应为下标 1 那条 \"Consolas\"", got)
	}
}

// TestUnderlineStrikeAndSuper 下划线、删除线与上标各自的落点（fmt.rs:127-174）。
func TestUnderlineStrikeAndSuper(t *testing.T) {
	doc, err := Parse(richDoc(richSpec{
		text:   "u s sup\r",
		styles: []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
		fonts:  []string{"Times New Roman"},
		chpxRuns: [][2]any{
			{uint32(0), grpprl([2]any{uint16(0x2A3E), []byte{0x01}})},                                    // 单下划线
			{uint32(2), grpprl([2]any{uint16(0x0837), []byte{0x01}}, [2]any{uint16(0x2A3E), []byte{0}})}, // 删除线，下划线归 0
			{uint32(4), grpprl([2]any{uint16(0x4845), u16Bytes(uint16(int16(24)))})},                     // +24 半点 = 上标
		},
		papxEntries: [][3]any{{uint32(0), uint16(0), []byte(nil)}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	runs := doc.Paras[0].Runs
	if len(runs) != 3 {
		t.Fatalf("片段数=%d：%v", len(runs), dumpRuns(runs))
	}
	if !runs[0].Underline || runs[0].Strike || runs[0].Superscript {
		t.Errorf("第一段只该有下划线：%+v", runs[0])
	}
	if runs[1].Underline || !runs[1].Strike {
		t.Errorf("第二段该是「下划线归零 + 删除线」：%+v", runs[1])
	}
	if !runs[2].Superscript {
		t.Errorf("第三段该是上标：%+v", runs[2])
	}
}

// TestParagraphStyleNameFromMark 段落标记的 istd → 样式表里的名字（tests.rs:656）。
// 键用样式原名：.doc 没有 docx 的 styleId 这一层。
//
// 第一枚**没人引用**的占位样式是刻意留的：它把 Normal 挤到下标 1，于是 heading 1 的父链
// 走的是一个非零 istdBase。少了这一枚，夹具里被断言过的那条父边永远取 0，
// 「w1 的位域到底右移了几位」这类改动就证不出东西（本轮变异台账 D18 第一次就是这么活的）。
func TestParagraphStyleNameFromMark(t *testing.T) {
	outline := grpprl([2]any{uint16(0x2640), []byte{0x00}}) // sprmPOutLvl 0 → 标题 1
	doc, err := Parse(richDoc(richSpec{
		text: "标题段\r正文段\r",
		styles: []fixtureStyle{
			{stk: 1, base: 0x0FFF, name: "没人引用的样式"},
			{stk: 1, base: 0x0FFF, name: "Normal"},
			{stk: 1, base: 1, name: "heading 1", papx: outline},
		},
		fonts:       []string{"Times New Roman"},
		chpxRuns:    [][2]any{{uint32(0), []byte(nil)}},
		papxEntries: [][3]any{{uint32(0), uint16(2), []byte(nil)}, {uint32(4), uint16(1), []byte(nil)}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Paras) != 2 {
		t.Fatalf("段落数=%d：%v", len(doc.Paras), paraTexts(doc))
	}
	if got := doc.Paras[0].StyleName; got != "heading 1" {
		t.Errorf("第一段样式=%q，应为 \"heading 1\"", got)
	}
	if got := doc.Paras[1].StyleName; got != "Normal" {
		t.Errorf("第二段样式=%q，应为 \"Normal\"", got)
	}
	if doc.Paras[0].HasOutline {
		t.Error("样式上的大纲级别不该落到段落上：段落自己没写 sprmPOutLvl，判级别要靠 Styles 那条链")
	}
	var h *StyleEntry
	for i := range doc.Styles {
		if doc.Styles[i].Name == "heading 1" {
			h = &doc.Styles[i]
		}
	}
	if h == nil || !h.HasOutline || h.OutlineLvl != 0 || h.Type != "paragraph" || h.BasedOn != "Normal" {
		t.Errorf("样式表那条该是 heading 1/大纲 0/段落/父为 Normal，实得 %+v", h)
	}
}

// TestOutlineLevelFromMarkAndClamp 段落标记直接写 sprmPOutLvl：原样递 0..8，超过 8 夹到 8
// （8 是正文级，判「不是标题」的这一步在 impl 那一份，两边共用同一个数）。
func TestOutlineLevelFromMarkAndClamp(t *testing.T) {
	mk := func(v byte) [3]any {
		return [3]any{uint32(0), uint16(0), grpprl([2]any{uint16(0x2640), []byte{v}})}
	}
	for _, c := range []struct {
		in   byte
		want int
	}{{0x00, 0}, {0x02, 2}, {0x08, 8}, {0x63, 8}} {
		doc, err := Parse(richDoc(richSpec{
			text:        "x\r",
			styles:      []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
			fonts:       []string{"Times New Roman"},
			chpxRuns:    [][2]any{{uint32(0), []byte(nil)}},
			papxEntries: [][3]any{mk(c.in)},
		}))
		if err != nil {
			t.Fatal(err)
		}
		p := doc.Paras[0]
		if !p.HasOutline || p.OutlineLvl != c.want {
			t.Errorf("sprmPOutLvl=%#02X 读成 %d/%v，应为 %d/true", c.in, p.OutlineLvl, p.HasOutline, c.want)
		}
	}
}

// TestTableMarksFromPapx 表格形状全靠段落标记：成员关系、格末、行末、深度、横向合并
// （tests.rs:987 table_assembled_from_marks 的「不拼行」版——拼行列归 impl）。
func TestTableMarksFromPapx(t *testing.T) {
	inTbl := grpprl([2]any{uint16(0x2416), []byte{0x01}})
	ttp := grpprl([2]any{uint16(0x2416), []byte{0x01}}, [2]any{uint16(0x2417), []byte{0x01}})
	merged := grpprl([2]any{uint16(0x2416), []byte{0x01}}, [2]any{uint16(0x5624), []byte{0, 2}})
	nested := grpprl([2]any{uint16(0x2416), []byte{0x01}},
		[2]any{uint16(0x2417), []byte{0x01}},
		[2]any{uint16(0x6649), []byte{2, 0, 0, 0}}) // sprmPItap = 2（4 字节带符号）

	doc, err := Parse(richDoc(richSpec{
		text:     "a\u0007b\u0007c\u0007d\u0007tail\r",
		styles:   []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
		fonts:    []string{"Times New Roman"},
		chpxRuns: [][2]any{{uint32(0), []byte(nil)}},
		papxEntries: [][3]any{
			{uint32(0), uint16(0), inTbl},  // a：格末
			{uint32(2), uint16(0), ttp},    // b：格末 + 行末
			{uint32(4), uint16(0), merged}, // c：横向合并 [0,2)
			{uint32(6), uint16(0), nested}, // d：嵌套深度 2 + 行末
			{uint32(8), uint16(0), nil},    // tail：出表
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Paras) != 5 {
		t.Fatalf("段落数=%d：%v", len(doc.Paras), paraTexts(doc))
	}
	for i, p := range doc.Paras[:4] {
		if !p.InTable || !p.CellMark {
			t.Errorf("第 %d 段该在表格里且是格末：%+v", i, p)
		}
	}
	if !doc.Paras[1].RowEnd || !doc.Paras[3].RowEnd {
		t.Errorf("行末标记应落在第 1、3 段：%v", []bool{doc.Paras[1].RowEnd, doc.Paras[3].RowEnd})
	}
	if doc.Paras[0].RowEnd || doc.Paras[2].RowEnd {
		t.Error("第 0、2 段不该带行末标记")
	}
	if len(doc.Paras[2].Merges) != 1 || doc.Paras[2].Merges[0] != (Merge{First: 0, Lim: 2}) {
		t.Errorf("sprmTMerge 折出的区间应为 [0,2)，实得 %v", doc.Paras[2].Merges)
	}
	if doc.Paras[3].Depth != 2 {
		t.Errorf("sprmPItap 应读出深度 2（impl 那一边据此降级成普通段落），实得 %d", doc.Paras[3].Depth)
	}
	last := doc.Paras[4]
	if last.InTable || last.CellMark || last.RowEnd || last.Depth != 0 || len(last.Merges) != 0 {
		t.Errorf("出表后那一段该是普通段落：%+v", last)
	}
	if last.Text() != "tail" {
		t.Errorf("表格外那段读成 %q，应为 \"tail\"", last.Text())
	}
}

// TestSectionEndMark 0x0C 是节末标记，同时也是那一段的段落标记（lib.rs 那一族）。
// 读侧只交「这一段末尾有一节结束」这个事实，画成分隔线归 impl。
func TestSectionEndMark(t *testing.T) {
	doc, err := Parse(richDoc(richSpec{
		text:        "first\u000Csecond\r",
		styles:      []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
		fonts:       []string{"Times New Roman"},
		chpxRuns:    [][2]any{{uint32(0), []byte(nil)}},
		papxEntries: [][3]any{{uint32(0), uint16(0), nil}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Paras) != 2 {
		t.Fatalf("段落数=%d：%v", len(doc.Paras), paraTexts(doc))
	}
	if !doc.Paras[0].SectionEnd || doc.Paras[1].SectionEnd {
		t.Errorf("节末标记应只落在第一段：%v", []bool{doc.Paras[0].SectionEnd, doc.Paras[1].SectionEnd})
	}
	if doc.Paras[0].Text() != "first" || doc.Paras[1].Text() != "second" {
		t.Errorf("节末两侧的文字读成 %v", paraTexts(doc))
	}
}

// TestListMarksFromPapx sprmPIlfo/sprmPIlvl 只交「第几层的第几个列表」，编号的画法不在这一层。
// 负数是同一种列表的另一种写法（保留本段缩进），折回同一个正数（lib.rs:574-579）。
func TestListMarksFromPapx(t *testing.T) {
	cases := []struct {
		operand []byte
		wantID  int
	}{{u16Bytes(3), 3}, {u16Bytes(0xFFFC), 4}, {u16Bytes(0), 0}}
	for _, c := range cases {
		doc, err := Parse(richDoc(richSpec{
			text:     "item\r",
			styles:   []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
			fonts:    []string{"Times New Roman"},
			chpxRuns: [][2]any{{uint32(0), []byte(nil)}},
			papxEntries: [][3]any{{uint32(0), uint16(0),
				grpprl([2]any{uint16(0x460B), c.operand}, [2]any{uint16(0x260A), []byte{2}})}},
		}))
		if err != nil {
			t.Fatal(err)
		}
		p := doc.Paras[0]
		if p.ListID != c.wantID || p.ListLevel != 2 {
			t.Errorf("sprmPIlfo=%v 读成 列表 %d 层 %d，应为 %d 层 2", c.operand, p.ListID, p.ListLevel, c.wantID)
		}
	}
}

// TestPiecePrmBoldApplied piece 自带的 Prm0：老写入器爱在 piece 级设格式，
// 少这一头的表现是「Word 里粗体的整句，预览里是正文」（tests.rs 的 prm 旋钮 + lib.rs:610-631）。
func TestPiecePrmBoldApplied(t *testing.T) {
	// Prm0 = isprm 0x55（sprmCFBold）左移一位，操作数在高位那字节 = 1（开）。
	doc, err := Parse(richDoc(richSpec{
		text:        "loud\r",
		styles:      []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
		fonts:       []string{"Times New Roman"},
		chpxRuns:    [][2]any{{uint32(0), []byte(nil)}},
		papxEntries: [][3]any{{uint32(0), uint16(0), nil}},
		prm:         0x01AA,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !doc.Paras[0].Runs[0].Bold {
		t.Errorf("piece 的 Prm0 没打上粗体：%+v", doc.Paras[0].Runs[0])
	}
}

// TestPrcGrpprlViaComplexPrm Prm1（最低位为 1）指 Clx 里那串 Prc 的下标：
// 这一条路只有 piece 级复杂格式的文件才走到，别让它默默失效。
func TestPrcGrpprlViaComplexPrm(t *testing.T) {
	doc, err := Parse(richDoc(richSpec{
		text:        "italic\r",
		styles:      []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
		fonts:       []string{"Times New Roman"},
		chpxRuns:    [][2]any{{uint32(0), []byte(nil)}},
		papxEntries: [][3]any{{uint32(0), uint16(0), nil}},
		prcs:        [][]byte{grpprl([2]any{uint16(0x0836), []byte{0x01}})},
		prm:         0x0001, // fComplex=1，下标 0
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !doc.Paras[0].Runs[0].Italic {
		t.Errorf("Prc 里的 grpprl 没打上斜体：%+v", doc.Paras[0].Runs[0])
	}
}

// TestUnknownIstdLeavesStyleNameEmpty istd 越界：样式名留空，由上层按普通段落处理。
// 猜一个样式名会让「这一段是标题」这种判据从根本没有的结构里长出来。
func TestUnknownIstdLeavesStyleNameEmpty(t *testing.T) {
	doc, err := Parse(richDoc(richSpec{
		text:        "x\r",
		styles:      []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}},
		fonts:       []string{"Times New Roman"},
		chpxRuns:    [][2]any{{uint32(0), []byte(nil)}},
		papxEntries: [][3]any{{uint32(0), uint16(7), nil}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Paras[0].StyleName != "" {
		t.Errorf("越界的 istd 不该配上样式名，实得 %q", doc.Paras[0].StyleName)
	}
}

// TestStyleTableMissingIsDegraded 没有样式表与格式页：正文照旧，不报错。
// 「这份文件只是丢了格式」与「这份文件读不出来」在用户那边必须是两句话。
func TestStyleTableMissingIsDegraded(t *testing.T) {
	doc, err := Parse(textDoc([]fixturePiece{{text: "still readable\r"}}, nil, 0))
	if err != nil {
		t.Fatalf("缺样式表与格式页不该报错：%v", err)
	}
	if len(doc.Paras) != 1 || doc.Paras[0].Text() != "still readable" {
		t.Errorf("正文读成 %v", paraTexts(doc))
	}
	if len(doc.Styles) != 0 {
		t.Errorf("样式表缺席时 Styles 应为空，实得 %v", doc.Styles)
	}
}

// TestStyleChainBrokenByCycle 样式链成环：走到重复就剪断，不能无限循环也不能崩。
// 夹具里 0 号父亲写自己，1 号父亲写 0，2 号父亲写 1 且 0 号父亲又指回 2。
func TestStyleChainBrokenByCycle(t *testing.T) {
	outline := grpprl([2]any{uint16(0x2640), []byte{0x01}})
	doc, err := Parse(richDoc(richSpec{
		text: "c\r",
		styles: []fixtureStyle{
			{stk: 1, base: 2, name: "A", papx: outline}, // A 的父亲是 C，C 的父亲链绕回 A
			{stk: 1, base: 0, name: "B"},
			{stk: 1, base: 0, name: "C"},
		},
		fonts:       []string{"Times New Roman"},
		chpxRuns:    [][2]any{{uint32(0), []byte(nil)}},
		papxEntries: [][3]any{{uint32(0), uint16(1), nil}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Paras[0].StyleName != "B" {
		t.Errorf("样式名读成 %q，应为 \"B\"", doc.Paras[0].StyleName)
	}
	for _, s := range doc.Styles {
		if s.Name == "A" && (!s.HasOutline || s.OutlineLvl != 1) {
			t.Errorf("A 自己写着大纲 1，链上算完反丢了：%+v", s)
		}
	}
}

// TestParseJunkNeverPanics 随机字节喂进去不许 panic（tests.rs:286 junk_bytes_never_panic）。
// 那边的 proptest 抽 256 例，这里按固定种子抽同样量级：种子写死，红了一定复现得出来。
func TestParseJunkNeverPanics(t *testing.T) {
	for seed := int64(1); seed <= 256; seed++ {
		r := rand.New(rand.NewSource(seed))
		buf := make([]byte, r.Intn(4096))
		for i := range buf {
			buf[i] = byte(r.Uint32())
		}
		_, _ = Parse(buf)
	}
}

// TestParseTruncatedAndFlippedNeverPanics 一份形状对的夹具：逐段截断、逐位翻牌，都不许 panic
// （tests.rs:291 truncated_file_never_panics 与 :302 flipped_bytes_never_panic）。
// 这一族盯的是各处上界与越界夹断——它们一旦被改坏，报错太轻、panic 太重，只有遍历能抓出来。
func TestParseTruncatedAndFlippedNeverPanics(t *testing.T) {
	good := richDoc(richSpec{
		text:   "a\u0007b\u0007t\r",
		styles: []fixtureStyle{{stk: 1, base: 0x0FFF, name: "Normal"}, {stk: 1, base: 0, name: "heading 1", papx: grpprl([2]any{uint16(0x2640), []byte{0x00}})}},
		fonts:  []string{"Times New Roman", "Arial"},
		chpxRuns: [][2]any{
			{uint32(0), grpprl([2]any{uint16(0x0835), []byte{0x01}})},
			{uint32(2), grpprl([2]any{uint16(0x0837), []byte{0x01}}, [2]any{uint16(0x2A3E), []byte{0}})}, // 删除线，下划线归 0
		},
		papxEntries: [][3]any{
			{uint32(0), uint16(0), grpprl([2]any{uint16(0x2416), []byte{0x01}})},
			{uint32(2), uint16(1), grpprl([2]any{uint16(0x2417), []byte{0x01}})},
			{uint32(4), uint16(0), nil},
		},
	})
	for n := 0; n < len(good); n += 61 {
		_, _ = Parse(good[:n])
	}
	r := rand.New(rand.NewSource(7))
	for k := 0; k < 512; k++ {
		at := r.Intn(len(good))
		bit := r.Intn(8)
		mut := make([]byte, len(good))
		copy(mut, good)
		mut[at] ^= 1 << bit
		_, _ = Parse(mut)
	}
}

// dumpRuns 诊断用：片段形状摊成一行。
func dumpRuns(runs []Run) []string {
	out := make([]string, 0, len(runs))
	for _, r := range runs {
		var f []string
		if r.Bold {
			f = append(f, "bold")
		}
		if r.Italic {
			f = append(f, "italic")
		}
		if r.Underline {
			f = append(f, "ul")
		}
		if r.Strike {
			f = append(f, "strike")
		}
		if r.Superscript {
			f = append(f, "sup")
		}
		if r.Font != "" {
			f = append(f, "font="+r.Font)
		}
		if r.Link != "" {
			f = append(f, "link="+r.Link)
		}
		out = append(out, strconv.Quote(r.Text)+"["+strings.Join(f, ",")+"]")
	}
	return out
}
