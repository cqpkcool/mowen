package handler

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/impl"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	wspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// ───────────────────────── 结构编辑（edit 那一族）与页面读数（pages） ─────────────────────────
//
// 办公窗「插入」与「布局」两页的每一枚控件都落在这两条端点上：
// edit 分支把 wordproc.Edit（插段 / 分页符 / 换文字 / 删段，此前只有 agent 工具走得到）接到 HTTP 上，
// pages 把每一节的版面读数递出来，让那一页的每枚下拉先指着文件里真正写着的那一档。
// 缺后者，工具栏只能显示缺省值——用户改过之后它继续说旧话，那是句假话而不是个瑕疵。
//
// 为什么单独一份文件：doc_preview_test.go 本就贴着体量围栏那 1,000 行，加上这一批就顶破
// （TestNoOversizedSourceFiles 按「新加一个三千行的测试文件不会有人拦」把测试文件一并计入）。
// 切在段落边界而不是登记 allowlist：这一批是同一族新端点的判据，与上面那些只读端点判据本就是两件事。

// docLayoutGET 直调 filesDocLayout。
func docLayoutGET(t *testing.T, h *WorkerHandler, query string) (int, string, string, jsonx.Object) {
	t.Helper()
	return callGET(t, NewFileHandler(h).filesDocLayout, query)
}

// TestFilesDocLayoutCarriesPageSetups 「布局」那一页每一枚控件的可回显前提。
//
// 判据现问 impl.PageFieldKeys()（那张字段表的本体），不在这里抄一遍字段清单，
// 于是「新增一列页面字段而忘记递读数」与「递了写侧不认的键」两个方向都会红。
func TestFilesDocLayoutCarriesPageSetups(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "pages.docx", "正文一段。\n")
	if st, _, msg, _ := docFormatPOST(t, h,
		`{"path":"pages.docx","page":{"margin_left_pt":88,"column_count":2}}`); st != 200 {
		t.Fatalf("页面设置应 200，实际 %d %q", st, msg)
	}
	st, code, msg, data := docLayoutGET(t, h, "?path=pages.docx")
	mustOK(t, st, code, msg, data)
	nsec, _ := data["sections"].(float64)
	list, ok := data["pages"].([]any)
	if !ok || len(list) != int(nsec) || len(list) == 0 {
		t.Fatalf("pages 必须与 sections 同长且非空（sections=%v pages=%#v）", data["sections"], data["pages"])
	}
	p0, ok := list[0].(map[string]any)
	if !ok {
		t.Fatalf("pages[0] 不是对象：%#v", list[0])
	}
	// 写了要能读回来：这两枚是「布局」那一页最常按的两档，读不回就是按下去不动。
	if got := p0["margin_left_pt"]; got != 88.0 {
		t.Errorf("改过的左边距没原样递回来，实得 %#v", got)
	}
	if got := p0["column_count"]; got != 2.0 {
		t.Errorf("改过的分栏数没原样递回来，实得 %#v", got)
	}
	want := map[string]bool{}
	for _, k := range impl.PageFieldKeys() {
		want[k] = true
	}
	for k := range p0 {
		// has_doc_grid 是唯一一枚读侧独有的键：文件里没有网格时 doc_grid_type 是空串，
		// 前端要分得开「没有网格」与「有网格但类型读不出」，两者都答「（空）」是同一句谎。
		if k == "has_doc_grid" {
			continue
		}
		if !want[k] {
			t.Errorf("pages 里递了写侧不认的键 %s：那一枚控件发回去必然被拒", k)
		}
	}
	for k := range want {
		if _, has := p0[k]; !has {
			t.Errorf("写侧有 %s 这一枚而 pages 没递出来：「布局」那一页这一档只能显示缺省值", k)
		}
	}
}

// TestFilesDocLayoutCarriesDefaults 办公窗「设计」那一页每一枚控件的可回显与可落盘前提。
//
// 三条判据各钉一处断口：
//  ① 写了要能原样读回来（默认字号、默认西文字体、默认段后距、行距那一对）——读不回就是按下去不动；
//  ② 递出的每一枚键名必须在写侧那两张字段表里（现问 impl.CharFieldKeys()/ParaFieldKeys()，
//     不在这里抄清单）：抄的那份会落后，而落后的清单在测试里比代码更可信，是最难查的假绿；
//  ③ 值里不许出现 0 与空串。读数侧那一格是 builtin=false 的形状（只报 styles.xml 真写了的），
//     零值就是「文件没说」——把它当内容递出去，前端那一框就分不开「读不出」与「文件里真写了 0」，
//     而页面上那句「这份文件写着 11 磅」成了假话（11pt 是 Word 自己的行为缺省，不是内容）。
func TestFilesDocLayoutCarriesDefaults(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "defaults.docx", "正文一段。\n")
	body := `{"path":"defaults.docx",` +
		`"default_char":{"size_pt":13,"font":"Georgia"},` +
		`"default_para":{"space_after_pt":9,"line_rule":"auto","line_value":1.5}}`
	if st, _, msg, _ := docFormatPOST(t, h, body); st != 200 {
		t.Fatalf("文档默认值应 200，实际 %d %q", st, msg)
	}
	st, code, msg, data := docLayoutGET(t, h, "?path=defaults.docx")
	mustOK(t, st, code, msg, data)
	obj, ok := data["defaults"].(map[string]any)
	if !ok {
		t.Fatalf("defaults 必须是一个对象（没写时也该回一枚空对象，前端按'这一档读不出'处理）：%#v", data["defaults"])
	}
	for k, wantV := range map[string]any{
		"size_pt": 13.0, "font": "Georgia", "space_after_pt": 9.0,
		"line_rule": "auto", "line_value": 1.5,
	} {
		if got := obj[k]; got != wantV {
			t.Errorf("改过的默认值 %s 没原样递回来：期望 %#v 实得 %#v", k, wantV, got)
		}
	}
	// ② 键名与写侧同源。行距那一对是**成对**的：只递 line_rule 而页面发不回 line_value，
	// 后端那句「与 line_value 必须一起给」就会把整条顶回去。
	allowed := map[string]bool{}
	for _, k := range append(impl.CharFieldKeys(), impl.ParaFieldKeys()...) {
		allowed[k] = true
	}
	for k := range obj {
		if !allowed[k] {
			t.Errorf("defaults 里递了写侧不认的键 %s：那一枚控件发回去必然被整条拒掉", k)
		}
	}
	if (obj["line_rule"] == nil) != (obj["line_value"] == nil) {
		t.Errorf("行距那一对只递了一半（%#v / %#v）：写侧要两枚一起给", obj["line_rule"], obj["line_value"])
	}
	// ③ 不许把「没说」递成 0 或空串。
	for k, v := range obj {
		if v == nil || v == "" || v == 0.0 {
			t.Errorf("defaults 里 %s 递了 %v：文件没说这一档时这一枚键根本不许出现，" +
				"前端要拿'键不在'画空框（0 与'读不出'必须分家）", k, v)
		}
	}
	// 正对照：上面三条在空对象上都恒绿，所以要求这一趟真读出东西。
	if len(obj) < 5 {
		t.Fatalf("正对照失败：defaults 只读出 %d 枚键（%#v）——写侧没落地，或读数侧那一格换了名字", len(obj), obj)
	}
}

// TestFilesDocFormatEditInsertsPageBreak 「插入·分页符」真的往盘上加了一段带 <w:br w:type="page"/> 的段落。
//
// 三段判据各钉一处断口：① 盘上的段落数（Edit 是否真落地）；② 读数里那一面翻侧（段首的翻页落在
// PageBreakBefore 那一枚，判据名以 docx_measure.go 为准）；③ 纸面上带着同一件事实的 data 属性
// （改了盘、预览不画，用户看到的还是旧纸面）。
func TestFilesDocFormatEditInsertsPageBreak(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := docxIn(t, work, "ins.docx", "第一段。\n\n第二段。\n")
	lay0, err := wordproc.Default().Measure(path)
	if err != nil {
		t.Fatalf("夹具复读失败：%v", err)
	}
	before := len(lay0.Paras)
	st, code, msg, data := docFormatPOST(t, h,
		`{"path":"ins.docx","edit":{"inserts":[{"anchor":"p:0","before":true,"break":"page"}]}}`)
	mustOK(t, st, code, msg, data)
	if applied, _ := data["applied"].([]any); len(applied) == 0 {
		t.Fatalf("applied 为空，说明那一条插入被整族跳过：%#v", data)
	}
	lay, err := wordproc.Default().Measure(path)
	if err != nil {
		t.Fatalf("改动后复读失败：%v", err)
	}
	if len(lay.Paras) != before+1 {
		t.Fatalf("插一段应让段落数从 %d 变 %d，实得 %d", before, before+1, len(lay.Paras))
	}
	brk := 0
	for _, p := range lay.Paras {
		// 两枚都算：读侧把「段首的 <w:br w:type="page"/>」归到 PageBreakBefore（断点就在这段之前），
		// 只有「段中」那枚才归 HasPageBreak（docx_measure.go 那一处 if has, before）。这里插的正是段首那一支，
		// 只认 HasPageBreak 的话这一格会红，而盘上确实多了一页。
		if p.HasPageBreak || p.PageBreakBefore {
			brk++
		}
	}
	if brk != 1 {
		t.Fatalf("应恰有一段带手工分页符，实得 %d：%+v", brk, lay.Paras)
	}
	_, _, _, ld := docLayoutGET(t, h, "?path=ins.docx")
	html, _ := ld["html"].(string)
	if !regexp.MustCompile(`data-page-break(-before)?="1"`).MatchString(html) {
		t.Errorf("版式 HTML 里没有带翻页的那枚 data 属性：盘上有翻页而纸面看不见\n%s", html)
	}
}

// TestFilesDocFormatEditUndo 插进去的那一段也撤得回来。
//
// 这条测的不是 Edit 而是这一族共用的快照：edit 分支与格式分支走同一个入口，
// 快照在两条分支之前就留好了（整个文件的字节），所以新分支一行快照代码都不必写。
// 有人把 edit 挪到快照之前或另开一条不带快照的路，这一格就红——症状是「插入撤不回」。
func TestFilesDocFormatEditUndo(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := docxIn(t, work, "undo.docx", "第一段。\n\n第二段。\n")
	n0 := len(mustMeasureDocx(t, path).Paras)
	if st, _, msg, _ := docFormatPOST(t, h,
		`{"path":"undo.docx","edit":{"inserts":[{"anchor":"p:1","break":"page"}]}}`); st != 200 {
		t.Fatalf("插入应 200，实际 %d %q", st, msg)
	}
	if n1 := len(mustMeasureDocx(t, path).Paras); n1 != n0+1 {
		t.Fatalf("插入后段落数应为 %d，实得 %d", n0+1, n1)
	}
	st, code, msg, data := docFormatPOST(t, h, `{"path":"undo.docx","undo":true}`)
	mustOK(t, st, code, msg, data)
	if canRedo, _ := data["canRedo"].(bool); !canRedo {
		t.Errorf("撤一步之后应能重做（canRedo=false 时那枚按钮会灰着，而用户刚撤错了一步）")
	}
	if n2 := len(mustMeasureDocx(t, path).Paras); n2 != n0 {
		t.Fatalf("撤销后段落数应回到 %d，实得 %d", n0, n2)
	}
}

// TestFilesDocFormatEditsText 「改当前段文字」这一条真的换了正文。
//
// 段级锚点的语义在这里一并钉住：整段文字并进第一个 run、其余 run 清空，
// 于是段内局部加粗会丢——那是段级改写的定义（与 docproc 的段级改写同口径），
// 界面上说「改这一段」而不是「改这一段里的这几个字」就是为了不说谎。
func TestFilesDocFormatEditsText(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "txt.docx", "原来这句话。\n")
	st, code, msg, data := docFormatPOST(t, h,
		`{"path":"txt.docx","edit":{"texts":[{"anchor":"p:0","old_text":"原来这句话。","new_text":"换了的一句话"}]}}`)
	mustOK(t, st, code, msg, data)
	_, _, _, ld := docLayoutGET(t, h, "?path=txt.docx")
	html, _ := ld["html"].(string)
	if !strings.Contains(html, "换了的一句话") {
		t.Errorf("新文字没出现在纸面上\n%s", html)
	}
	if strings.Contains(html, "原来这句话") {
		t.Errorf("旧文字还在纸上：替换没落地\n%s", html)
	}
}

// TestFilesDocFormatEditStaleTextIs400 old_text 与盘上不符是**用户那一侧**的错：
// 回 400 带引擎原话、且文件一个字节都不许动。回 500 的症状是用户以为预览页坏了。
func TestFilesDocFormatEditStaleTextIs400(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := docxIn(t, work, "stale.docx", "原来这句话。\n")
	raw := mustReadFile(t, path)
	st, _, msg, _ := docFormatPOST(t, h,
		`{"path":"stale.docx","edit":{"texts":[{"anchor":"p:0","old_text":"记错了的原文","new_text":"新话"}]}}`)
	if st != 400 {
		t.Fatalf("锚点过期应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "原来这句话") {
		t.Fatalf("拒绝语要点名盘上现在那句，用户才知道怎么改：实际 %q", msg)
	}
	if !bytes.Equal(raw, mustReadFile(t, path)) {
		t.Error("锚点过期的那次调用把文件改了：Edit 必须在落地之前就停")
	}
}

// TestFilesDocFormatEditRejectsEmptyAndNoAnchor 两记空拳：edit 三族全空、以及 inserts 缺 anchor。
//
// 后一条尤其要钉在「共用解析器」上：预览页与 word_edit 说的是同一套话（同一份 wordEditRequest），
// 端点这一侧若自己再写一遍校验，就会分叉成「工具收得下、工具栏被拒」或反过来。
func TestFilesDocFormatEditRejectsEmptyAndNoAnchor(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "noop.docx", "一段话。\n")
	if st, _, msg, _ := docFormatPOST(t, h, `{"path":"noop.docx","edit":{}}`); st != 400 {
		t.Fatalf("edit 三族全空应 400，实际 %d %q", st, msg)
	}
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"noop.docx","edit":{"inserts":[{"text":"没有锚点的一段"}]}}`)
	if st != 400 {
		t.Fatalf("缺 anchor 应 400，实际 %d %q", st, msg)
	}
	if !strings.Contains(msg, "anchor") {
		t.Fatalf("拒绝语要点名缺的是 anchor，实际 %q", msg)
	}
}

// mustMeasureDocx 复读一份 docx 的读数，读不出直接 Fatal（夹具自己坏了要当场说）。
func mustMeasureDocx(t *testing.T, path string) *wspi.Layout {
	t.Helper()
	lay, err := wordproc.Default().Measure(path)
	if err != nil {
		t.Fatalf("复读失败：%v", err)
	}
	return lay
}

// mustReadFile 整个文件读成字节，给「这次调用不许改盘」那种判据用。
func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", path, err)
	}
	return raw
}
