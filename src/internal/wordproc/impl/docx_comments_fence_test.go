package impl

// 批注这一族的结构围栏。行为用例（docx_comments_test.go）量的是「解出来的串与画出的气泡对不对」，
// 这一枚量的是**形状**：发射点几处、警告一处出处、两枚常量各认谁、跨语言的类名是不是同一串。
//
// 为什么这一族非有围栏不可：
//   · 批注缺口的三句话必须只有**一个**出口。measureParas 被正文、页眉、页脚、模板页型各走一遍
//     （实测五处调用点），把它挂在那里，一份文档的同一条警告会在模型上下文里出现四遍；
//     挂回 measureWithDoc 又是另一处漂移。按行号钉住比按记忆安全。
//   · 高亮与气泡各只有一处发射点。多一处就是同一段画两层底色或一枚气泡出现两遍，
//     而那种坏法在页面上「看着还挺对」——两份出处才是问题。
//   · 气泡的两枚几何数（离右缘 8pt、宽 260pt）来自参考侧写死的数，只许在常量那一处出现；
//     前端避让那一趟必须把它们**读回来**（margin-left / offsetWidth），不许再写一遍。
//   · 配色档位按文件序，不按作者名 hash（参考侧的 color_idx 出自盘外内核，见 §实现文档）。
//     谁哪天改成 hash，同一作者的两串相邻批注就撞成同一档，而画面只是「颜色重了」。
//   · 类名 wp-cmt / wp-cmt-box 是 Go 侧发射、前端两处豁免与 08e 避让那一趟共同指的同一事物。
//     跨语言：前端不跑 Go 测试，Go 测试不看浏览器，任一侧改拼写的坏法在**两侧**单测里都看不见。
//   · 版式那棵树的排版样式全由后端 inline 发出（20-doc-layout.css 顶部那条裁定），
//     所以 .wp-cmt 在任何一片 CSS 里都不许出现——写了就有第二个出处。
//   · 批注**没有**进写侧的补丁模型，styleedit 那一层一个字都不写。与编号、底纹同一条界线。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// fenceSrcCmt 现读一枚源文件（围栏一律现读源码，不抄常量：抄来的数会跟着代码改而说谎）。
func fenceSrcCmt(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("围栏读不到 %s：%v", rel, err)
	}
	return string(b)
}

// fenceLineCmt 某串第一次出现的行号（1 起），找不到回 -1。围栏用它判**次序**。
func fenceLineCmt(src, needle string) int {
	i := strings.Index(src, needle)
	if i < 0 {
		return -1
	}
	return strings.Count(src[:i], "\n") + 1
}

// fenceBodyCmt 从含 start 的那一行起、到它那一层的收尾括号为止的函数体（含起始行）。
func fenceBodyCmt(t *testing.T, src, start string) string {
	t.Helper()
	i := fenceLineCmt(src, start)
	if i < 0 {
		t.Fatalf("围栏找不到锚点（%s）：这一族的形状变了，先更新判据再改代码", start)
	}
	at := 0
	for k := 1; k < i; k++ {
		j := strings.Index(src[at:], "\n")
		if j < 0 {
			t.Fatalf("围栏行号越界（%s 报在第 %d 行）", start, i)
		}
		at += j + 1
	}
	body := src[at:]
	// 两种缩进都要认：Go 那一侧的顶层函数收在顶格 }，前端分片整份套在一枚 IIFE 里，
	// 函数收在两空格的 }。少了后者，切出来的「函数体」会一路拖到文件末尾，
	// 那条「不许出现某某字面串」就成了全文件判据——该红的红不了。
	end := len(body)
	for _, close := range []string{"\n}\n", "\n  }\n"} {
		if j := strings.Index(body, close); j >= 0 && j < end {
			end = j
		}
	}
	return body[:end]
}

// constStringsCmt 从源文件里抓一批字符串常量的字面值（按名取，抓不到就算缺席）。
func constStringsCmt(t *testing.T, rel string, names ...string) map[string]string {
	t.Helper()
	src := fenceSrcCmt(t, rel)
	fset := token.NewFileSet()
	pf, err := parser.ParseFile(fset, rel, src, parser.DeclarationErrors)
	if err != nil {
		t.Fatalf("%s 解析不过，围栏无从判起：%v", rel, err)
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	got := map[string]string{}
	ast.Inspect(pf, func(n ast.Node) bool {
		vd, ok := n.(*ast.GenDecl)
		if !ok || vd.Tok != token.CONST {
			return true
		}
		for _, sp := range vd.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
				continue
			}
			if !want[vs.Names[0].Name] {
				continue
			}
			bl, ok := vs.Values[0].(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				t.Errorf("常量 %s 的值不是字面串：%v", vs.Names[0].Name, vs.Values[0])
				continue
			}
			v, err := strconv.Unquote(bl.Value)
			if err != nil {
				t.Errorf("常量 %s 的字面串解不开（%s）：%v", vs.Names[0].Name, bl.Value, err)
				continue
			}
			got[vs.Names[0].Name] = v
		}
		return true
	})
	for _, n := range names {
		if _, ok := got[n]; !ok {
			t.Errorf("围栏没抓到常量 %s：它改名或消失时，指向它的判据会静默通过", n)
		}
	}
	return got
}

// TestCommentsNotInTheWritePatchModel 写侧的两个补丁模型里都不许有批注那一位。
//
// 反向对照在同一条测试里做：读数那一侧必须有 Cmt 与 CmtOpens，
// 否则「写侧没有」这句判据就成了空话（字段整枚消失时它也「没有」）。
func TestCommentsNotInTheWritePatchModel(t *testing.T) {
	for _, p := range []struct {
		name string
		typ  reflect.Type
	}{
		{"spi.CharPatch", reflect.TypeOf(spi.CharPatch{})},
		{"spi.ParaPatch", reflect.TypeOf(spi.ParaPatch{})},
	} {
		for _, f := range []string{"Cmt", "CmtOpens", "Comment", "CommentRange", "Done"} {
			if _, ok := p.typ.FieldByName(f); ok {
				t.Errorf("%s 长出了批注那一位（%s）：写侧发不出它，页面会多个假旋钮。"+
					"真要接进写侧，得同批改 styleedit 的锚点写入与前端那枚「解决」钮，并删掉这条围栏。", p.name, f)
			}
		}
	}
	cl := reflect.TypeOf(spi.CharLayout{})
	for _, f := range []string{"Cmt"} {
		if _, ok := cl.FieldByName(f); !ok {
			t.Errorf("spi.CharLayout 少了 %s：哪几串盖住这一枚 run 的读数无处可放", f)
		}
	}
	pl := reflect.TypeOf(spi.ParaLayout{})
	if _, ok := pl.FieldByName("CmtOpens"); !ok {
		t.Error("spi.ParaLayout 少了 CmtOpens：气泡挂在哪一段的读数无处可放")
	}
	// 写侧那一层一个字都不碰批注部件：它若开始写锚点，这条围栏要连同写侧那条界线一起改。
	files, err := os.ReadDir("../styleedit")
	if err != nil {
		t.Fatalf("围栏读不到 styleedit 目录：%v", err)
	}
	for _, e := range files {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		se := fenceSrcCmt(t, "../styleedit/"+e.Name())
		for _, needle := range []string{"commentRange", "w:comment", "comments.xml"} {
			if strings.Contains(se, needle) {
				t.Errorf("%s 里出现了 %s：批注的写侧没有配套的字段表与钮，先删掉写入", e.Name(), needle)
			}
		}
	}
}

// TestCommentsWarnHasOneSiteInMeasureWithDoc 三句缺口话只有一个出口，且它挂在 measureWithDoc 里。
//
// measureParas 是五条调用点共用的那一段（正文／页眉／页脚／模板页型／模板直出），
// 挂在那里的同一条警告会在一份文档的 Warnings 里出现四遍——而这些话要进模型上下文。
func TestCommentsWarnHasOneSiteInMeasureWithDoc(t *testing.T) {
	measure := fenceSrcCmt(t, "docx_measure.go")
	call := `d.comments().cmtWarnTexts()`
	if n := strings.Count(measure, call); n != 1 {
		t.Errorf("docx_measure.go 里 %s %d 处，期望 1：多一处就是同一句话在一份文档里报两遍", call, n)
	}
	// 整包里除了定义它的那一枚函数，不许有第二个调用点（含 docx_html.go）。
	html := fenceSrcCmt(t, "docx_html.go")
	if n := strings.Count(html, "cmtWarnTexts"); n != 0 {
		t.Errorf("docx_html.go 里 cmtWarnTexts %d 处，期望 0：预览那一路靠 lay.Warnings 继承，另开一处就两份出处", n)
	}
	withDoc := fenceLineCmt(measure, "func (e *docxEngine) measureWithDoc(")
	paras := fenceLineCmt(measure, "func measureParas(")
	at := fenceLineCmt(measure, call)
	if withDoc < 0 || paras < 0 || at < 0 {
		t.Fatalf("围栏找不到函数锚点（measureWithDoc=%d measureParas=%d 调用=%d）", withDoc, paras, at)
	}
	if !(withDoc < at && at < paras) {
		t.Errorf("警告调用(%d)必须落在 measureWithDoc(%d) 之内、measureParas(%d) 之前——"+
			"落到 measureParas 里就被四种故事各跑一遍", at, withDoc, paras)
	}
	// 三句话逐枚点名（少了哪一句，页面上「画不出来」与「本来就没批注」就是同一张脸）。
	h := fenceSrcCmt(t, "docx_comments_html.go")
	for _, want := range []string{
		"在包里但结构读不出",             // ①部件坏了
		"但批注部件里没有那几条",           // ②引到了却解不出串
		"却没写 w:commentRangeEnd", // ③只写了开锚点
	} {
		if !strings.Contains(h, want) {
			t.Errorf("批注警告里少了那一句（%s）：画不出气泡时，文档级警告指不到原因", want)
		}
	}
	if n := strings.Count(fenceBodyCmt(t, h, "func (st *commentStore) cmtWarnTexts()"),
		"out = append(out,"); n != 3 {
		t.Errorf("cmtWarnTexts 里 append %d 处，期望 3：警告条数与三种缺口一一对应，多一条就是噪声", n)
	}
}

// TestCommentsEmissionSitesAreSingle 高亮与气泡各只有一处发射点，类名各只有一处字面串。
func TestCommentsEmissionSitesAreSingle(t *testing.T) {
	html := fenceSrcCmt(t, "docx_html.go")
	for _, one := range []string{"cmtHighlightHTML(", "cmtBubbleHTML("} {
		if n := strings.Count(html, one); n != 1 {
			t.Errorf("docx_html.go 里 %s %d 处，期望 1：多一处就是同一段描两层底色、或一枚气泡画两遍", one, n)
		}
	}
	// 高亮取的是清单上**第一枚**的色，不是把几枚的色叠起来（CSS 只有一层 background）。
	if !strings.Contains(html, "rc.cmt.colorOf(r.Cmt[0])") {
		t.Error("高亮不再取 r.Cmt[0] 的色：底色层没有第二层可画，叠色就是替文件编一个它没写的合成色")
	}
	cmts := fenceSrcCmt(t, "docx_comments_html.go")
	for cls, want := range map[string]int{`class="wp-cmt"`: 1, `class="wp-cmt-box"`: 1} {
		if n := strings.Count(cmts, cls); n != want {
			t.Errorf("出口里 %s 的字面串 %d 枚，期望 %d（一枚高亮层、一枚气泡，各一处）", cls, n, want)
		}
	}
}

// TestCommentBubbleGeometryComesFromConsts 气泡那两枚数只许住在常量里，前端必须把它们读回来。
//
// 数值本身按参考侧点名：main.rs:2642 rx=doc_w+8.0、main.rs:2647 rw=260.0。
// 抄在这一枚围栏里是为了让「改了常量」当场红——常量与参考侧的一致性由实现文档记账。
func TestCommentBubbleGeometryComesFromConsts(t *testing.T) {
	cmts := fenceSrcCmt(t, "docx_comments_html.go")
	vals := constFloatsCmt(t, "docx_comments_html.go", "cmtGapRightPt", "cmtWidthPt")
	if vals["cmtGapRightPt"] != 8.0 {
		t.Errorf("cmtGapRightPt=%v，期望 8.0（参考侧 main.rs:2642 rx=doc_w+8.0）", vals["cmtGapRightPt"])
	}
	if vals["cmtWidthPt"] != 260.0 {
		t.Errorf("cmtWidthPt=%v，期望 260.0（参考侧 main.rs:2647 rw=260.0）", vals["cmtWidthPt"])
	}
	bubble := fenceBodyCmt(t, cmts, "func cmtBubbleHTML(")
	for _, want := range []string{"ptText(cmtGapRightPt)", "ptText(cmtWidthPt)", "left:100%%"} {
		if !strings.Contains(bubble, want) {
			t.Errorf("cmtBubbleHTML 不再含 %s：位置与宽度必须现抄那两枚常量（left:100%% 是「贴着纸面右缘」的那枚数）", want)
		}
	}
	for _, bad := range []string{"margin-left:8pt", "width:260pt"} {
		if strings.Contains(bubble, bad) {
			t.Errorf("cmtBubbleHTML 里写死了 %s：常量与发射点就成了两处出处", bad)
		}
	}
	// 前端避让那一趟不许再写一遍这两枚数——它读 margin-left 与 offsetWidth。
	lay := fenceBodyCmt(t, fenceSrcCmt(t,
		"../../web/static/split/app.js/08e-doc-layout.js"), "function layoutDocComments(pane) {")
	for _, want := range []string{"marginLeft", "offsetWidth", "offsetTop", "offsetHeight"} {
		if !strings.Contains(lay, want) {
			t.Errorf("08e 的 layoutDocComments 不再读 %s：间距与留白必须从后端发的那一枚元素上抄回来", want)
		}
	}
	for _, bad := range []string{"260", "8pt"} {
		if strings.Contains(lay, bad) {
			t.Errorf("08e 的避让那一趟里出现了 %s：JS 里再写一遍就是第二把尺子，后端改了数而这里不跟着改时没有任何判据会红", bad)
		}
	}
}

// TestCommentsColorIsFileOrderNotHash 配色档位来自顶层清单的下标，不是作者名 hash。
//
// 参考侧那一枚 color_idx 出自盘外内核且明令壳侧不许重算 hash（main.rs:2603-2605）；
// 我们能钉住的是语义：一个出处、按串序、高亮与气泡同色。
func TestCommentsColorIsFileOrderNotHash(t *testing.T) {
	cmts := fenceSrcCmt(t, "docx_comments_html.go")
	palette := fenceBodyCmt(t, cmts, "var cmtPalette = []cmtColor{")
	if n := strings.Count(palette, "Line:"); n != 8 {
		t.Errorf("色板 %d 档，期望 8：档位是「第几串取模」，改了档数就等于替整本文件重新上色", n)
	}
	colorOf := fenceBodyCmt(t, cmts, "func (st *commentStore) colorOf(id string) cmtColor {")
	if !strings.Contains(colorOf, "st.pos[id]") || !strings.Contains(colorOf, "len(cmtPalette)") {
		t.Error("colorOf 不再按 st.pos 对色板取模：配色档必须与画气泡那份 order 同一出处")
	}
	// 只禁实现里的那把尺子，不禁注释——注释里那几句正是在解释「为什么不用 hash」。
	for _, bad := range []string{"fnv", "murmur", "crc32"} {
		if strings.Contains(colorOf, bad) {
			t.Errorf("colorOf 里出现了 %s：按作者名取档会把同一作者的两串相邻批注撞成同一色", bad)
		}
	}
	if strings.Contains(colorOf, "Author") {
		t.Error("colorOf 开始按作者取名：配色档必须来自顶层清单的下标，与画气泡那份 order 同一出处")
	}
	// 下标必须在「回复已摘出顶层」之后编：那里数一次、这里数一次就是两把尺子。
	cmtsSrc := fenceSrcCmt(t, "docx_comments.go")
	link := fenceLineCmt(cmtsSrc, "st.linkThreads(d)")
	idx := fenceLineCmt(cmtsSrc, "st.indexRoots()")
	if link < 0 || idx < 0 {
		t.Fatalf("围栏找不到装配次序锚点（linkThreads=%d indexRoots=%d）", link, idx)
	}
	if idx < link {
		t.Errorf("indexRoots(%d) 排在 linkThreads(%d) 之前：那时顶层还带着回复，第几串就数错了，配色与气泡次序分叉", idx, link)
	}
}

// TestCommentsRelTailConsts 两枚关系类型尾巴与两枚缺省路径，逐枚点名。
//
// 判据的承重一句：尾巴按「/ + 名字」比，所以扩展那一枚写成 "/comments" 就会让找扩展的那一趟
// 拿回 comments.xml（里面没有 w15:commentEx，done 与层级全丢，页面上只是「每条都未解决」）。
func TestCommentsRelTailConsts(t *testing.T) {
	got := constStringsCmt(t, "docx_comments.go",
		"relTailComments", "relTailCommentsExt", "commentsPartWord", "commentsExPartWord")
	want := map[string]string{
		"relTailComments":    "/comments",
		"relTailCommentsExt": "/commentsExtended",
		"commentsPartWord":   "word/comments.xml",
		"commentsExPartWord": "word/commentsExtended.xml",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("常量 %s = %q，期望 %q", k, got[k], v)
		}
	}
	// 承重那条：两条尾巴互不为后缀，所以两趟查找各只命中自己那一条。
	if strings.HasSuffix(got["relTailCommentsExt"], got["relTailComments"]) {
		t.Error("扩展尾巴以批注尾巴结尾：那两趟查找就分不开，done 标志会整族丢")
	}
	if !strings.HasSuffix(got["commentsPartWord"], strings.TrimPrefix(got["relTailComments"], "/")+".xml") ||
		!strings.HasSuffix(got["commentsExPartWord"], strings.TrimPrefix(got["relTailCommentsExt"], "/")+".xml") {
		t.Error("关系类型尾巴与缺省路径名不再同族：关系表缺席时的兜底就会去找一个不存在的部件")
	}
}

// TestCommentsCoveringDedupesBySeenMap 「盖住了哪几串」按 root 去重，不是按相邻去重。
//
// 区间按起点排序，root 1 夹着 root 2 时次序是 1、2、1；相邻判据放过最后一枚，
// data-cid 上就写着「1 2 1」，前端拿它做映射会数出两枚同串。
func TestCommentsCoveringDedupesBySeenMap(t *testing.T) {
	cmts := fenceSrcCmt(t, "docx_comments.go")
	cov := fenceBodyCmt(t, cmts, "func (st *commentStore) covering(at int64) []string {")
	for _, want := range []string{"seen := map[string]bool{}", "if !seen[rid] {", "st.root[r.ID]"} {
		if !strings.Contains(cov, want) {
			t.Errorf("covering 不再含 %s：这一枚必须按 root 去重，且回的是 root id 而不是子串 id", want)
		}
	}
	if strings.Contains(cov, "out[len(out)-1]") {
		t.Error("covering 里回来了「只去相邻重复」那一版判据：叠着的区间漏最后一枚，data-cid 会写出重复 id")
	}
	// 同一口径必须在两处都成立：气泡挂哪一段（opensIn）与底色盖哪一枚 run（covering）。
	open := fenceBodyCmt(t, cmts, "func (st *commentStore) opensIn(from, to int64) []string {")
	for _, want := range []string{"seen := map[string]bool{}", "st.root[r.ID]"} {
		if !strings.Contains(open, want) {
			t.Errorf("opensIn 不再含 %s：两处数「第几串」就是两把尺子，气泡与底色会各说一套", want)
		}
	}
}

// TestCommentsFrontendPlacementAndExemptions 避让那一趟排在翻页之后，两处豁免与出口同一串类名。
//
// 这一条跨语言：Go 侧发射 class="wp-cmt-box"，前端 08e 按 '.wp-cmt-box' 排纵向、
// 08g 那两处按 'wp-cmt-box' 拦进大纲与查找/字数。任一处拼写分叉的坏法是
// 「批注的文字被算进字数、大纲里多出一串没人写的字」，而两侧单测都看不见它。
func TestCommentsFrontendPlacementAndExemptions(t *testing.T) {
	lay := fenceSrcCmt(t, "../../web/static/split/app.js/08e-doc-layout.js")
	if n := strings.Count(lay, "'.wp-cmt-box'"); n != 2 {
		t.Errorf("08e 里 '.wp-cmt-box' 的选择器 %d 处，期望 2（先数有没有、再逐页取那一串气泡）", n)
	}
	def := fenceLineCmt(lay, "function layoutDocComments(pane) {")
	call := fenceLineCmt(lay, "layoutDocComments(pane);")
	pag := fenceLineCmt(lay, "paginateDocSection(sec);")
	if def < 0 || call < 0 || pag < 0 {
		t.Fatalf("围栏找不到落位锚点（定义=%d 调用=%d 翻页=%d）：08e 的形状变了，先更新判据再改代码", def, call, pag)
	}
	if n := strings.Count(lay, "layoutDocComments(pane);"); n != 1 {
		t.Errorf("避让那一趟的调用点 %d 处，期望 1：多一处会把已排好的 top 再按新值压一遍", n)
	}
	if call < pag {
		t.Errorf("避让(%d)排在翻页(%d)之前：翻页把整段连同它名下的气泡一起搬进新纸，翻之前量的 offsetTop 到落定那一刻全错位", call, pag)
	}
	// 没有批注时必须收回那条留白，否则同一块纸面先看带批注的文件、再看没批注的会白让出半栏。
	// 避让那一句：上一枚的下沿才是下一枚的起点。上面那几处字面串只数选择子与次序，
	// 少了这一句时它们全在——而页面上的坏法是三枚气泡叠成一叠（台账 L06 那格）。
	if !strings.Contains(lay, "top = prevBottom + gap") {
		t.Error("08e 不再按上一枚的下沿抬下一枚：同页相邻两枚气泡重叠，围栏那一趟抓不到")
	}

	if !strings.Contains(lay, "doc.style.paddingRight = ''") {
		t.Error("08e 不再在「没有批注」时清空 padding-right：上一份文件的留白会留在这一份上")
	}

	nav := fenceSrcCmt(t, "../../web/static/split/app.js/08g-doc-nav.js")
	if n := strings.Count(nav, "'wp-cmt-box'"); n != 2 {
		t.Errorf("前端豁免 %d 处，期望 2（大纲那一栏的文字、查找与字数共用的那把行尺子）", n)
	}
	// 被批注的正文那一层（wp-cmt）**不**在豁免里：那些字是文档正文，只是描了底色。
	find := fenceBodyCmt(t, nav, "function fmFindTextNodes(root) {")
	if strings.Contains(find, "cls.contains('wp-cmt')") {
		t.Error("查找与字数把 wp-cmt 也剔掉了：被批注的正文是文档的字，剔掉就真成了「数据没显示」")
	}

	cmtsHTML := fenceSrcCmt(t, "docx_comments_html.go")
	if !strings.Contains(cmtsHTML, `class="wp-cmt-box"`) {
		t.Error("出口不再发射 wp-cmt-box 类名，前端那三处判据就成了指向不存在事物的判据")
	}
	// 版式那棵树的排版样式全由后端 inline 发出：.wp-cmt 在任何一片 CSS 里都不许出现。
	dir := "../../web/static/split/style.css"
	cssFiles, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("围栏读不到 %s：%v", dir, err)
	}
	for _, e := range cssFiles {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".css") {
			continue
		}
		if strings.Contains(fenceSrcCmt(t, dir+"/"+e.Name()), ".wp-cmt") {
			t.Errorf("%s 里写了 .wp-cmt 的规则：这一族的样式必须写在发射的那一枚元素上", e.Name())
		}
	}
}

// constFloatsCmt 从源文件里抓一批浮点常量的字面值。
func constFloatsCmt(t *testing.T, rel string, names ...string) map[string]float64 {
	t.Helper()
	src := fenceSrcCmt(t, rel)
	fset := token.NewFileSet()
	pf, err := parser.ParseFile(fset, rel, src, parser.DeclarationErrors)
	if err != nil {
		t.Fatalf("%s 解析不过，围栏无从判起：%v", rel, err)
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	got := map[string]float64{}
	ast.Inspect(pf, func(n ast.Node) bool {
		vd, ok := n.(*ast.GenDecl)
		if !ok || vd.Tok != token.CONST {
			return true
		}
		for _, sp := range vd.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 || !want[vs.Names[0].Name] {
				continue
			}
			bl, ok := vs.Values[0].(*ast.BasicLit)
			if !ok {
				t.Errorf("常量 %s 的值不是字面量：%v", vs.Names[0].Name, vs.Values[0])
				continue
			}
			v, err := strconv.ParseFloat(bl.Value, 64)
			if err != nil {
				t.Errorf("常量 %s 的数解不开（%s）：%v", vs.Names[0].Name, bl.Value, err)
				continue
			}
			got[vs.Names[0].Name] = v
		}
		return true
	})
	for _, n := range names {
		if _, ok := got[n]; !ok {
			t.Errorf("围栏没抓到常量 %s：它改名或消失时，指向它的判据会静默通过", n)
		}
	}
	return got
}
