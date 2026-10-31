package impl

// 正文直接格式实测（readDirectSamples）的判据：一份「观感全在段落直接格式上」的模板，
// 要实测出正文与标题两组众数，且每条属性带 n/m 的命中数。
//
// 夹具形状：三段正文（直接字号 12pt，其中两段带「首行缩进 2 字符」）、两段套 heading 1 的标题。
// 命中的每个数值都是本层从夹具读出来的，不是对 OOXML 的复述——半磅与字符换算错一处，
// 并进样式后交付件的字号/缩进就会跟着错。

import (
	"encoding/json"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// directBodyXML 直接格式模板的正文：三段正文（字号直接写 12pt，两段带首行缩进 2 字符），
// 两段套 heading 1。样式表沿用 tplStyles（Normal 只有 10.5pt 与行距，heading 1 自带 16pt 加粗黑体）。
const directBodyXML = `<w:p><w:r><w:rPr><w:sz w:val="24"/></w:rPr><w:t>正文一</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:ind w:firstLineChars="200"/></w:pPr>` +
	`<w:r><w:rPr><w:sz w:val="24"/></w:rPr><w:t>正文二</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:ind w:firstLineChars="200"/></w:pPr>` +
	`<w:r><w:rPr><w:sz w:val="24"/></w:rPr><w:t>正文三</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>标题甲</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>标题乙</w:t></w:r></w:p>` +
	`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>`

// TestReadDirectSamples 一份空壳样式表模板要实测出正文与标题两组，值与命中数都对上。
func TestReadDirectSamples(t *testing.T) {
	tpl := tplRead(t, directBodyXML, tplStyles)
	if len(tpl.Direct) != 2 {
		t.Fatalf("应实测出 2 组（正文、heading 1；heading 3 只 1 段不成组），实得 %d 组：%+v",
			len(tpl.Direct), tpl.Direct)
	}
	body := tpl.Direct[0]
	if body.Kind != spi.DirectKindBody || body.StyleID != "a" || body.Paras != 3 {
		t.Fatalf("正文组应为 Kind=正文 StyleID=a 3 段，实得 %+v", body)
	}
	// 字号：三段直接写了 12pt，稠密读数 12pt 过半 → 并进补丁，命中数 3/3。
	if body.Char.SizePt == nil || *body.Char.SizePt != 12 {
		t.Fatalf("正文字号众数应为 12pt（w:sz=24 半磅、3/3 段），实得 %+v", body.Char.SizePt)
	}
	// 首行缩进：两段带 2 字符，2/3 过半 → 并进；两套单位只进 *Chars 那套（Word 认它）。
	if body.Para.IndentFirstChars == nil || *body.Para.IndentFirstChars != 2 {
		t.Fatalf("正文首行缩进众数应为 2 字符（2/3 段），实得 %+v", body.Para.IndentFirstChars)
	}
	if body.Para.IndentFirstPt != nil {
		t.Fatalf("首行缩进已有 *Chars，磅那套不该再进补丁（两套并存是隐形冲突）：%+v", body.Para.IndentFirstPt)
	}
	// 没过半众数的属性不进补丁：三段都没写对齐，align 框是空的。
	if body.Para.Align != nil {
		t.Fatalf("正文没写对齐，不该被发成明写：%+v", body.Para.Align)
	}
	// 命中数逐条带着：补丁只记值，把握住在这里。
	want := "首行缩进 2 字符（2/3 段）"
	found := false
	for _, n := range body.ParaNotes {
		if n == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("段落注记里缺 %q：%q", want, body.ParaNotes)
	}
	want = "字号 12pt（3/3 段）"
	found = false
	for _, n := range body.CharNotes {
		if n == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("字符注记里缺 %q：%q", want, body.CharNotes)
	}
	// heading 1 组：样式的 16pt 加粗黑体经链叠进稠密读数，两组段落全命中。
	h1 := tpl.Direct[1]
	if h1.Kind != "heading 1" || h1.StyleID != "1" || h1.Paras != 2 {
		t.Fatalf("标题组应为 heading 1 / id=1 / 2 段，实得 %+v", h1)
	}
	if h1.Char.Bold == nil || !*h1.Char.Bold {
		t.Fatalf("标题加粗应实测为 true（2/2 段），实得 %+v", h1.Char.Bold)
	}
	if h1.Char.SizePt == nil || *h1.Char.SizePt != 16 {
		t.Fatalf("标题字号应为 16pt（样式链给的，2/2 段），实得 %+v", h1.Char.SizePt)
	}
}

// TestReadDirectSamplesNoMajority 一半对一半的组没有多数答案：不并，也不装作有。
//
// 两段正文字号一个 12pt 一个 10.5pt，谁的票都过不了半——交出去就是拿一半冒充全体。
func TestReadDirectSamplesNoMajority(t *testing.T) {
	body := `<w:p><w:r><w:rPr><w:sz w:val="24"/></w:rPr><w:t>甲</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>乙</w:t></w:r></w:p>` +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>`
	tpl := tplRead(t, body, tplStyles)
	if len(tpl.Direct) != 1 {
		t.Fatalf("应只有正文 1 组，实得 %d 组", len(tpl.Direct))
	}
	if tpl.Direct[0].Char.SizePt != nil {
		t.Fatalf("字号平票（1/1 段），不该有众数：%+v", tpl.Direct[0].Char.SizePt)
	}
	for _, n := range tpl.Direct[0].CharNotes {
		if len(n) >= 5 && n[:5] == "字号 " {
			t.Fatalf("平票属性不该出现在注记里：%q", n)
		}
	}
}

// TestReadDirectSnapshotRoundTrip 实测要活过快照那一遭：Marshal 进 workConfig、
// 解回来还是同一份（节点执行时拿到的是解过的快照，丢一半就等于没采样）。
func TestReadDirectSnapshotRoundTrip(t *testing.T) {
	tpl := tplRead(t, directBodyXML, tplStyles)
	raw, err := json.Marshal(tpl)
	if err != nil {
		t.Fatal(err)
	}
	back := &spi.StyleTemplate{}
	if err := json.Unmarshal(raw, back); err != nil {
		t.Fatal(err)
	}
	if len(back.Direct) != len(tpl.Direct) {
		t.Fatalf("快照往返丢了实测：存 %d 组、取回 %d 组", len(tpl.Direct), len(back.Direct))
	}
	if back.Direct[0].Char.SizePt == nil || *back.Direct[0].Char.SizePt != 12 {
		t.Fatalf("往返后正文字号丢了：%+v", back.Direct[0].Char)
	}
	if len(back.Direct[0].ParaNotes) != len(tpl.Direct[0].ParaNotes) {
		t.Fatalf("往返后命中数注记丢了：%q", back.Direct[0].ParaNotes)
	}
}
