package impl

// 编号这一族的结构围栏。行为用例（docx_numbering_test.go）量的是「解出来的号对不对」，
// 这一枚量的是**形状**：哪些位置必须存在、必须各几处、必须按什么次序。
//
// 为什么这一族非有围栏不可：
//   · 计数器与段落**必须同趟**（docx_measure.go 里那个游标）。另开一趟在页面上只是「偶尔跳号」，
//     而要用例覆盖就得造一份专门挑次序的夹具——按名字与行号数就行，且改坏的那一刻立刻红。
//   · 缩进叠加的**次序**是语义本身（编号那一级在样式链之后、段自己之前）。
//     换了次序行为用例只有一半会红（段自己没写缩进的那些段看起来一模一样），
//     「手动拖过标尺」的那些段被编号盖回去这件事就静默了。
//   · 认得的 `w:numFmt` 是一张**封闭集**。往表里加一枚而不加渲染分支，页面上就会出现
//     「解出格式名却画不出字」的那一段——那种坏法表本身看不出来，所以逐枚点名键集合。
//   · 类名 `.wp-num` 是前端两把尺子的豁免标记：出口与前端各写一份字面串，
//     两处拼写分叉的后果是「标记被算进字数、大纲里多出一串没人写的字」，
//     而那种坏法在**任一侧**的单测里都看不见（前端不跑 Go 测试，Go 测试不看浏览器）。
//   · 编号**没有**进写侧的补丁模型，`styleedit` 那一层一个字都不写。这不是省事：
//     只给读数加一位而发射器发不出，页面上就长出一枚「点了没反应」的钮——本仓最忌讳的形状。
//     与批次 42 的底纹同一条界线，理由见 docs/docx-numbering-read-side.md 的 §10。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// srcOfNum 现读一枚源文件（围栏一律现读源码，不抄常量：抄来的数会跟着代码改而说谎）。
func srcOfNum(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("围栏读不到 %s：%v", rel, err)
	}
	return string(b)
}

// lineOfNum 某串第一次出现的行号（1 起），找不到回 -1。围栏用它判**次序**而不是判存在。
func lineOfNum(src, needle string) int {
	i := strings.Index(src, needle)
	if i < 0 {
		return -1
	}
	return strings.Count(src[:i], "\n") + 1
}

// TestNumberingNotInTheWritePatchModel 写侧的两个补丁模型里都不许有编号那一位。
//
// 反向对照同一条测试里做：读数那一侧必须有 NumMarker 与 NumSuff，
// 否则「写侧没有」这句判据就成了空话（字段整枚消失时它也「没有」）。
func TestNumberingNotInTheWritePatchModel(t *testing.T) {
	for _, p := range []struct {
		name string
		typ  reflect.Type
	}{
		{"spi.CharPatch", reflect.TypeOf(spi.CharPatch{})},
		{"spi.ParaPatch", reflect.TypeOf(spi.ParaPatch{})},
	} {
		for _, f := range []string{"NumMarker", "NumSuff", "NumPr", "NumID", "Ilvl", "Numbering"} {
			if _, ok := p.typ.FieldByName(f); ok {
				t.Errorf("%s 长出了编号那一位（%s）：写侧发不出它，页面会多个假旋钮。"+
					"真要接进写侧，得同批改 styleedit 的 w:numPr 写入与 doc-format 字段表，并删掉这条围栏。", p.name, f)
			}
		}
	}
	pl := reflect.TypeOf(spi.ParaLayout{})
	for _, f := range []string{"NumMarker", "NumSuff"} {
		if _, ok := pl.FieldByName(f); !ok {
			t.Errorf("spi.ParaLayout 少了 %s：编号读数无处可放，读侧等于没接", f)
		}
	}
	// 写侧那一层一个字都不碰编号部件：它若开始写 numPr，这条围栏要连同 §10 那条界线一起改。
	files, err := os.ReadDir("../styleedit")
	if err != nil {
		t.Fatalf("围栏读不到 styleedit 目录：%v", err)
	}
	for _, e := range files {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		se := srcOfNum(t, "../styleedit/"+e.Name())
		if strings.Contains(se, "numPr") || strings.Contains(se, "numbering") {
			t.Errorf("%s 里出现了 numPr／numbering：编号的写侧没有配套的字段表与钮，先删掉写入", e.Name())
		}
	}
}

// TestNumberingMarkerHasOneEmissionSite 标记只有一处发射点，且四种 span 形状都还在。
func TestNumberingMarkerHasOneEmissionSite(t *testing.T) {
	html := srcOfNum(t, "docx_html.go")
	if n := strings.Count(html, "numMarkerHTML(p)"); n != 1 {
		t.Errorf("numMarkerHTML 的调用点 %d 处，期望 1（多一处就是同一段画两枚号）", n)
	}
	// 四格：space／nothing／tab 无悬挂／tab 有悬挂。少一格意味着某一档 suff 落回默认画法，
	// 那种坏法在页面上是「空格档画成了贴紧档」，只有真文件对照才看得出来，先按字面数住。
	if n := strings.Count(html, `class="wp-num"`); n != 4 {
		t.Errorf("出口里 wp-num 的字面串 %d 枚，期望 4（四档形状各一枚）", n)
	}
	if n := strings.Count(html, "white-space:pre"); n != 1 {
		t.Errorf("space 档的 white-space:pre %d 处，期望 1（没了它，标记后那枚空格会被浏览器折叠掉）", n)
	}
	// 悬挂量的单位只能来自读数那两枚缩进，不许长出第三套（写死的磅值就是替文件编数）。
	body := html[strings.Index(html, "func numMarkerHTML"):]
	for _, want := range []string{"IndentFirstChars", "IndentFirstPt"} {
		if !strings.Contains(body, want) {
			t.Errorf("numMarkerHTML 不再读 %s：盒子宽度就成了编出来的数", want)
		}
	}
	if strings.Contains(body, "width:18pt") || strings.Contains(body, "width:36pt") {
		t.Error("numMarkerHTML 里出现了写死的盒子宽度：悬挂量必须现读")
	}
}

// TestNumberingCounterSharesTheParagraphPass 计数器与段落必须同趟，且警告在趟末报一次。
func TestNumberingCounterSharesTheParagraphPass(t *testing.T) {
	measure := srcOfNum(t, "docx_measure.go")
	for _, one := range []string{"newNumWalker(", "numWalk.step(", "numWalk.warn("} {
		if n := strings.Count(measure, one); n != 1 {
			t.Errorf("docx_measure.go 里 %s %d 处，期望 1：计数器多走一趟，两趟对「第几段属于哪个实例」"+
				"只要有一处口径不同，画面上就是 1. 2. 4.", one, n)
		}
	}
	loop := lineOfNum(measure, "for i := range d.paras {")
	step := lineOfNum(measure, "numWalk.step(ref)")
	warn := lineOfNum(measure, "numWalk.warn(out)")
	if loop < 0 || step < 0 || warn < 0 {
		t.Fatalf("围栏找不到锚点（for=%d step=%d warn=%d）：测量那一趟的形状变了，先更新判据再改代码", loop, step, warn)
	}
	if !(loop < step && step < warn) {
		t.Errorf("step(%d) 必须落在段落循环(%d)之内、warn(%d) 必须在循环走完以后——"+
			"warn 提前就漏掉后半篇的缺口，step 出圈就不是同趟推进", step, loop, warn)
	}
	// 标记与它的档必须成对落到读数上（只落 marker 不落 suff，出口就分不清四档）。
	if !strings.Contains(measure, "pl.NumMarker, pl.NumSuff = mk.marker, mk.suff") {
		t.Error("读数没有把标记与 suff 成对落到 ParaLayout：出口那一格会按缺省档画")
	}
}

// TestNumberingIndentLayeringOrder 四层叠加里那一层的**次序**是语义（口径 ②）。
func TestNumberingIndentLayeringOrder(t *testing.T) {
	measure := srcOfNum(t, "docx_measure.go")
	lvl := lineOfNum(measure, "merged = spi.OverlayPara(merged, mk.para)")
	own := lineOfNum(measure, "merged = spi.OverlayPara(merged, own)")
	if lvl < 0 || own < 0 {
		t.Fatalf("围栏找不到叠加锚点（编号级=%d 段自己=%d）", lvl, own)
	}
	if lvl > own {
		t.Errorf("编号那一级(%d)叠在了段自己(%d)之后：用户手动拖过标尺的那些段会被编号的缩进盖回去", lvl, own)
	}
	// mk.lvl 那道闸必须在：fmt=none／图片标记／格式认不出这三档照样带缩进，
	// 少了这道闸就等于把它们连同缩进一起丢掉。
	if !strings.Contains(measure, "if mk.lvl {") {
		t.Error("缩进那一层不再判 mk.lvl：解不出标记的档会连缩进一起丢，而 Word 里那些段照样缩进")
	}
	// 引用来源的两层次序：段自己写的优先，没写才问样式链（列表段落样式把 numPr 住在样式里）。
	self := lineOfNum(measure, "wml.NumPrOf(d.raw, pPr)")
	chain := lineOfNum(measure, "ss.numRefOf(paraStyle)")
	if self < 0 || chain < 0 || self > chain {
		t.Errorf("引用来源次序坏了（段自己 %d、样式链 %d）：样式链先问就会顶住段自己写的那枚 numPr", self, chain)
	}
}

// TestNumberingSupportedFormatSet 认得的 w:numFmt 是封闭集，逐枚点名。
//
// 往表里加一枚而不加渲染分支，页面上就是「解出格式名却画不出字」；
// 从表里删一枚，那一族的段会突然静默不画——两种坏法表自己看不出来。
func TestNumberingSupportedFormatSet(t *testing.T) {
	src := srcOfNum(t, "docx_numbering.go")
	fset := token.NewFileSet()
	pf, err := parser.ParseFile(fset, "docx_numbering.go", src, parser.DeclarationErrors)
	if err != nil {
		t.Fatalf("docx_numbering.go 解析不过，围栏无从判起：%v", err)
	}
	var keys []string
	ast.Inspect(pf, func(n ast.Node) bool {
		// 顶层 var 在 go/ast 里是 GenDecl（没有 ValueDecl 这一枚类型）。
		vd, ok := n.(*ast.GenDecl)
		if !ok || vd.Tok != token.VAR {
			return true
		}
		for _, sp := range vd.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "numFmtSupported" || len(vs.Values) != 1 {
				continue
			}
			lit, ok := vs.Values[0].(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, e := range lit.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.BasicLit)
				if !ok {
					t.Errorf("numFmtSupported 的键不是字面串（%v）：判据按字面串比", kv.Key)
					continue
				}
				name, err := strconv.Unquote(key.Value)
				if err != nil {
					t.Errorf("numFmtSupported 的键解析不开（%s）：%v", key.Value, err)
					continue
				}
				keys = append(keys, name)
				if bl, ok := kv.Value.(*ast.Ident); !ok || bl.Name != "true" {
					t.Errorf("numFmtSupported 里 %s 的值不是 true：这一族认得却不出数", name)
				}
			}
		}
		return true
	})
	if len(keys) == 0 {
		t.Fatal("围栏没抓到 numFmtSupported 的键：那张表改名或消失时，这条判据会静默通过")
	}
	want := []string{"decimal", "decimalZero", "lowerLetter", "lowerRoman", "ordinal", "upperLetter", "upperRoman"}
	sort.Strings(keys)
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("认得的 w:numFmt 集合与文档里那张表不同：\n实得 %v\n期望 %v\n"+
			"（改代码就同批改 docs/docx-numbering-read-side.md §6 与警告那一句的支持集文案）", keys, want)
	}
	// bullet／none 不在这张表里：它们在 renderMarker 上面就分派走了（表里混进来就是第二套判据）。
	for _, f := range []string{"bullet", "none"} {
		if strings.Contains(strings.Join(keys, ","), f) {
			t.Errorf("numFmtSupported 里混进了 %s：那一族由 renderMarker 直接处理，不该有两把尺子", f)
		}
	}
}

// TestNumberingWarnSentencesMatchTheGaps 五族警告一句都不能少，且不许把「没画」写成「没编号」。
func TestNumberingWarnSentencesMatchTheGaps(t *testing.T) {
	src := srcOfNum(t, "docx_numbering.go")
	i := lineOfNum(src, "func (w *numWalker) warn(out *spi.Layout) {")
	if i < 0 {
		t.Fatal("没有 warn 那枚函数")
	}
	body := src[lineStart(src, i):]
	if j := strings.Index(body, "\n}\n"); j >= 0 {
		body = body[:j]
	}
	for _, want := range []string{
		"没有 %s 部件",         // ①没有部件但有引用
		"没定义的 w:numId",     // ②悬空引用
		"不在其中，那些段只画缩进",     // ③表外格式
		"w:numPicBulletId", // ④图片标记
		"Symbol／Wingdings", // ⑤特殊字形
	} {
		if !strings.Contains(body, want) {
			t.Errorf("警告里少了那一族（%s）：标记画不出来时，页面上「没有号」与「本来就没编号」是同一张脸，"+
				"只有这一句话能解释", want)
		}
	}
	if strings.Count(body, "out.Warn(") != 5 {
		t.Errorf("警告 %d 条，期望 5：文档级警告指不到具体某一段，多报一条就是噪声", strings.Count(body, "out.Warn("))
	}
}

// lineStart 第 line 行（1 起）在串里的起始下标。
func lineStart(src string, line int) int {
	at := 0
	for k := 1; k < line; k++ {
		i := strings.Index(src[at:], "\n")
		if i < 0 {
			return len(src)
		}
		at += i + 1
	}
	return at
}

// TestNumberingFrontendExemptionsShareTheClassName 出口与前端两处豁免用的是同一串类名。
//
// 这一条跨语言：Go 侧发射 class="wp-num"，前端 08g 那两处按 'wp-num' 拦。
// 两处拼写分叉的坏法是「标记被算进字数、大纲里多出一串没人写的字」，
// 而任一侧的单测都看不见它（前端不跑 Go 测试，Go 测试不看浏览器）。
func TestNumberingFrontendExemptionsShareTheClassName(t *testing.T) {
	nav := srcOfNum(t, "../../web/static/split/app.js/08g-doc-nav.js")
	if n := strings.Count(nav, "'wp-num'"); n != 2 {
		t.Errorf("前端豁免 %d 处，期望 2（大纲那一栏的文字、查找与字数共用的那把行尺子）", n)
	}
	// 同族豁免必须都还在：它们共用一条口径「不是这段写的字」。
	for _, cls := range []string{"'wp-hf'", "'wp-tab'"} {
		if !strings.Contains(nav, cls) {
			t.Errorf("前端少了 %s 那一族豁免：三样是同一口径，拆掉一样就会各数各的", cls)
		}
	}
	html := srcOfNum(t, "docx_html.go")
	if !strings.Contains(html, `class="wp-num"`) {
		t.Error("出口不再发射 wp-num 类名，前端那两处豁免就成了指向不存在事物的判据")
	}
	// 版式那棵树的排版样式全由后端 inline 发出（20-doc-layout.css 顶部那条裁定：
	// 全局 CSS 里那几枚 .wp- 选择子只管「纸的身份与外框」，一处 font-size/margin/padding 都不写）。
	// 所以 .wp-num 在任何一片 CSS 里都不许出现——写了就有第二个出处，同一份文档在预览与 Word 里长得不一样。
	dir := "../../web/static/split/style.css"
	cssFiles, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("围栏读不到 %s：%v", dir, err)
	}
	for _, e := range cssFiles {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".css") {
			continue
		}
		if strings.Contains(srcOfNum(t, dir+"/"+e.Name()), ".wp-num") {
			t.Errorf("%s 里写了 .wp-num 的规则：这一族的样式必须写在发射的那一枚元素上", e.Name())
		}
	}
}
