// 样式引用、主题色与主题字体：把文件里那几串编号与算子折成页面上的颜色与面孔。
//
// 这一族的期望值全部是**手算**的，夹具的 XML 全部是**逐字抄自本机那份 25 页真稿**
// （《服务介绍.pptx》）的：样式引用错一位、算子走错通道、编号族搞混，症状都不是报错
// 而是「颜色看着差不多、其实换了档」，只有拿真文件写下的那串数对拍才量得出来。
//
// 盯的错法分四支：
//   - 编号族搞混：fillRef/lnRef 是 1 基、越界收到最后一条，bgRef 是 1001 基，
//     而 idx="0" 是**明写的答复**（这一格什么都不给），不是「这一层没写」；
//   - 算子走错通道：tint/shade 逐通道线性，lumMod/lumOff 走 HSL 亮度；通道值落笔必须两位十六进制；
//   - fontRef/@idx 当数字读：真文件写的是 "minor"/"major" 这两个字面 token；
//     同理 "+mn-lt" 是主题引用而不是字体名；
//   - 圆角按长边、或把 adj 当定值磅数：roundRect 的 adj 是**短边**的千分比×100。
package slideproc

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// ── 抄自真稿子的片段（改动只在注释里点名）─────────────────────────────

// realSpRoundRect 逐字抄自 ppt/slides/slide2.xml 的 id="248"「矩形: 圆角 48」。
//
// 与文件唯一的差别：段落里补了一枚带字的 run。真文件那一枚形状没有文字，只有一个
// 空段落加 endParaRPr，而这一族要看的是 font-family / font-size 有没有落笔——
// 没有 run 就没得看。版面框、prstGeom、noFill、四条样式引用一律原样。
const realSpRoundRect = `<p:sp><p:nvSpPr><p:cNvPr id="248" name="矩形: 圆角 48"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>` +
	`<p:spPr><a:xfrm><a:off x="415636" y="1961445"/><a:ext cx="11440391" cy="4605610"/></a:xfrm>` +
	`<a:prstGeom prst="roundRect"><a:avLst/></a:prstGeom><a:noFill/></p:spPr>` +
	`<p:style><a:lnRef idx="2"><a:schemeClr val="accent1"><a:shade val="15000"/></a:schemeClr></a:lnRef>` +
	`<a:fillRef idx="1"><a:schemeClr val="accent1"/></a:fillRef>` +
	`<a:effectRef idx="0"><a:schemeClr val="accent1"/></a:effectRef>` +
	`<a:fontRef idx="minor"><a:schemeClr val="lt1"/></a:fontRef></p:style>` +
	`<p:txBody><a:bodyPr rtlCol="0" anchor="ctr"/><a:lstStyle/>` +
	`<a:p><a:pPr algn="ctr"/>` +
	`<a:r><a:rPr lang="zh-CN"/><a:t>圆角框</a:t></a:r>` +
	`<a:endParaRPr lang="zh-CN" altLang="en-US"><a:ln><a:solidFill>` +
	`<a:schemeClr val="bg2"/></a:solidFill></a:ln></a:endParaRPr></a:p></p:txBody></p:sp>`

// realMasterBg 抄自 ppt/slideMasters/slideMaster1.xml 的那枚 p:bg。
const realMasterBg = `<p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg>`

// realClrMap 抄自同一份母版的 p:clrMap。语义色能不能解出全看这张表，
// 而它的写法（bg1 指向 lt1、tx1 指向 dk1）正是「白底」与「黑字」的出处。
const realClrMap = `<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`

// realAccent3Fill 抄自 ppt/slides/slide16.xml 的填充（那份稿子里这一串出现十次）。
const realAccent3Fill = `<a:solidFill><a:schemeClr val="accent3">` +
	`<a:lumMod val="60000"/><a:lumOff val="40000"/></a:schemeClr></a:solidFill>`

// ── 取数的把手 ───────────────────────────────────────────────────────

// styleAround 取包含 needle 的那条 style="…" 里的内容。
// 一枚形状的声明只能在它自己的 style 串里核：整页 HTML 别处也写着 background。
func styleAround(t *testing.T, html, needle string) string {
	t.Helper()
	i := strings.Index(html, needle)
	if i < 0 {
		t.Fatalf("HTML 里没有 %q：\n%s", needle, html)
	}
	a := strings.LastIndex(html[:i], `style="`)
	if a < 0 {
		t.Fatalf("%q 之前找不到 style 属性开头", needle)
	}
	rest := html[a+len(`style="`):]
	e := strings.Index(rest, `">`)
	if e < 0 {
		t.Fatalf("%q 那条 style 没有收尾", needle)
	}
	return rest[:e]
}

// ptVal 把 "60.44228493700788pt" 这样的读数折回一个数，好按容差核。
//
// 这里特意**不**去核对它的小数位数：那串是 trimNum 给的「能 round-trip 回同一个 float 的
// 最短写法」，把它抄成期望值就等于把实现里的格式化步骤也抄了一遍。
// 要盯的是量级（按长边还是短边、按百分比还是按磅数），那才是换算错的地方。
func ptVal(t *testing.T, s string) float64 {
	t.Helper()
	if !strings.HasSuffix(s, "pt") {
		t.Fatalf("%q 不是磅值串", s)
	}
	v, err := strconv.ParseFloat(strings.TrimSuffix(s, "pt"), 64)
	if err != nil {
		t.Fatalf("%q 读不成数：%v", s, err)
	}
	return v
}

// noDuplicateProps 同一条 style 串里绝不出现第二个同名属性。
//
// 这不是洁癖：CSS 的重复属性名是**后者作废**还是**前者作废**要看有没有 !important，
// 而页面上看着都还行——直到有一处把 force("width") 写了两遍（一次形状框、一次表格框），
// 前端读到的宽度就成了碰运气的那一个。css.go 顶部承诺过这条，这里就是它的判据。
func noDuplicateProps(t *testing.T, html string) {
	t.Helper()
	for _, seg := range strings.Split(html, `style="`) {
		e := strings.Index(seg, `"`)
		if e < 0 {
			continue // 结尾那一段（没有配对的引号）不是 style 串
		}
		seen := map[string]bool{}
		for _, decl := range strings.Split(seg[:e], ";") {
			colon := strings.Index(decl, ":")
			if colon < 0 {
				continue
			}
			name := strings.TrimSpace(decl[:colon])
			if name == "" {
				continue
			}
			if seen[name] {
				t.Errorf("style 串里 %q 写了两遍：%s", name, seg[:e])
			}
			seen[name] = true
		}
	}
}

// spOne 一枚形状：版面框固定，spExtra 叠在它后面（填充、描边、轮廓这些），
// 段落里就一个字——样式引用这一族的判据量的是颜色与面孔，文字内容不参与。
func spOne(phType, spExtra, style string) string {
	return fxShape(phType, fxBox(60, 40, 800, 90)+spExtra, style, fxP("", "", fxRun("字", "")))
}

// deckOne 一张只放着这一枚形状的幻灯片。
func deckOne(sp string) fx {
	return fx{slides: []fxSlide{{spTree: sp}}}
}

// shapeOne 取那一枚形状的读数。
func shapeOne(t *testing.T, f fx) shape {
	t.Helper()
	return onlyShape(t, fxModel(t, f))
}

// fillOfShape 递一枚只写着这串额外 spPr 的形状，回它的底色。
// 母版带上真稿子那张 clrMap：语义色（bg1/tx1）解不解得出来，全看这张表在不在。
func fillOfShape(t *testing.T, spExtra string) string {
	t.Helper()
	f := deckOne(spOne("title", spExtra, ""))
	f.masterClrMap = realClrMap
	return shapeOne(t, f).fill
}

// ── 真稿子那一枚圆角框：整条样式链对拍 ─────────────────────────────────

func TestRealDeckShapeResolvesToHandComputedCSS(t *testing.T) {
	f := fx{
		masterClrMap: realClrMap,
		masterBg:     realMasterBg,
		masterTx:     fxTxStyles(4400, 1800, 1400),
		slides:       []fxSlide{{spTree: realSpRoundRect}},
	}
	sh := onlyShape(t, fxModel(t, f))

	// 底色：a:noFill 是本层写死的答案，p:style/a:fillRef idx="1"（accent1）不能补上来。
	// 混起来的症状是那份稿子里所有「无填充」的框全成了蓝底。
	if sh.fill != "" {
		t.Errorf("底色=%q，期望不写这一条（文件明写 a:noFill）", sh.fill)
	}
	// 描边：lnRef idx="2" → lnStyleLst 第二条（w=12700＝1 磅），色是 sc1=accent1 过 shade 15000。
	// 手算 4472c4 逐通道 ×0.15：0x44=68→10.2→10=0x0a；0x72=114→17.1→17=0x11；
	// 0xc4=196→29.4→29=0x1d ⇒ 0a111d。第一枚通道只有一位，靠 pad2 补成 0a，
	// 少了那一步整串成了五位，cssColor 按六位取片当场越界。
	if sh.line != "#0a111d" {
		t.Errorf("描边=%q，期望 #0a111d", sh.line)
	}
	if sh.lineW != 1 {
		t.Errorf("描边宽=%v 磅，期望 1（lnStyleLst 第二条 w=12700 EMU）", sh.lineW)
	}
	// 效果：effectRef idx="0" 是那份稿子 225 枚形状枚枚都写的「什么都不取」。
	// 记成「有一处阴影没画」就是凭空报一笔账，而这笔账页面上点名给用户看。
	v := fxRender(t, f)
	mustNotWarn(t, v, "阴影")

	// 版面框：文件里写的是 EMU 整数，必须原样换算。
	// 先换磅再乘回 12700 的写法（夹具那侧 fxEmu 就是这个形状）会把 415636 削成 415635，
	// 单枚看着没事，整页几百枚各自偏一点就成了「预览和放映对不齐」。
	for _, tc := range []struct {
		name string
		got  float64
		emu  int64
	}{
		{"x", sh.frm.x, 415636}, {"y", sh.frm.y, 1961445},
		{"cx", sh.frm.w, 11440391}, {"cy", sh.frm.h, 4605610},
	} {
		if back := math.Round(tc.got * 12700); int64(back) != tc.emu {
			t.Errorf("%s 折回 EMU=%v，文件里写的是 %d", tc.name, back, tc.emu)
		}
	}
	// 圆角：avLst 是空的 ⇒ 用规范给这一型的缺省 adj 16667＝**短边**的 16.667%。
	// 手算 min(900.8182, 362.6464)×0.16667 ≈ 60.4423。
	// 按长边算是 150.1，把 adj 当磅数算是 16.667——两种错都「看着有圆角」。
	if got := ptVal(t, sh.radius); math.Abs(got-60.4423) > 0.01 {
		t.Errorf("圆角=%v 磅，期望≈60.4423（短边 362.6464×16.667%%）", got)
	}
	if sh.kind != "text" {
		t.Errorf("kind=%q，期望 text（这一枚有文字）", sh.kind)
	}

	// 落进页面的那些条，逐枚点名。
	self := styleAround(t, v.HTML, "left:32.7272")
	for _, want := range []string{
		"left:32.7272", "top:154.4444", "width:900.8181", "height:362.6464",
		"border:1pt solid #0a111d", "border-radius:60.4422",
		"justify-content:center", // bodyPr@anchor="ctr"
	} {
		if !strings.Contains(self, want) {
			t.Errorf("这一枚形状的 style 串里没有 %q：\n%s", want, self)
		}
	}
	if strings.Contains(self, "background") {
		t.Errorf("a:noFill 的形状却写了底色：\n%s", self)
	}
	// 字号来自母版 txStyles 的 otherStyle（这枚不是占位符）：1400 百分之一磅＝14 磅。
	// 面孔来自 fontRef idx="minor" → 主题 minorFont 的 latin＝Calibri。
	seg := paraSeg(v.HTML, "s:1.p:1")
	for _, want := range []string{"font-size:14pt", "font-family:Calibri"} {
		if !strings.Contains(seg, want) {
			t.Errorf("段落里没写 %q：\n%s", want, seg)
		}
	}
	noDuplicateProps(t, v.HTML)
}

// ── 编号族：1 基、越界收口、idx="0" 是答复不是缺席 ──────────────────────

func TestStyleRefIdxIsOneBasedAndClampsLast(t *testing.T) {
	// lnStyleLst 那三条的 w 互不相同（6350/12700/19050 EMU＝0.5/1/1.5 磅），
	// 所以逐条点名能同时钉住「1 基」与「取错条」。色都递 accent4=#ffc000。
	one := func(idx string) shape {
		return shapeOne(t, deckOne(spOne("title", "",
			fxStyle("", fxRef("lnRef", idx, fxScheme("accent4")), "", ""))))
	}
	for _, tc := range []struct {
		idx  string
		want float64
	}{{"1", 0.5}, {"2", 1}, {"3", 1.5}, {"99", 1.5}} {
		sh := one(tc.idx)
		if sh.lineW != tc.want {
			t.Errorf("lnRef idx=%s 的宽=%v 磅，期望 %v", tc.idx, sh.lineW, tc.want)
		}
		if sh.line != "#ffc000" {
			t.Errorf("lnRef idx=%s 的颜色=%q，期望 #ffc000（accent4 原样，无算子）", tc.idx, sh.line)
		}
	}
}

// TestIdxZeroStopsThatChainLayer 是本族最容易静默出错的一档：
// 「这一格什么都不取」与「这一层没写」在 XML 里长得几乎一样，语义正好相反。
func TestIdxZeroStopsThatChainLayer(t *testing.T) {
	// 版式上那枚标题占位符带着 fillRef idx="1"（accent1）——深色版式的标题条就是这么写的。
	layPh := fxShapeID("3", "版式标题", "title", "", fxBox(60, 40, 800, 90),
		fxStyle(fxRef("fillRef", "1", fxScheme("accent1")), "", "", ""), "")
	own := func(style string) string {
		return fxShapeID("9", "本张标题", "title", "", fxBox(60, 40, 800, 90), style,
			fxP("", "", fxRun("字", "")))
	}
	fxOf := func(style string) fx {
		return fx{layoutSpTree: layPh, slides: []fxSlide{{spTree: own(style)}}}
	}

	// 本张明写 idx="0" ⇒ 链条到此为止：那是用户主动点的「无填充」，
	// 版式那层的 accent1 不能再补上来。
	if got := onlyShape(t, fxModel(t, fxOf(fxStyle(fxRef("fillRef", "0", ""), "", "", "")))).fill; got != "" {
		t.Errorf("fillRef idx=\"0\" 之后仍拿到底色 %q，期望不写", got)
	}
	// 对照一：本张整条 p:style 都没写 ⇒ 样式引用确实要从版式递下来。
	if got := onlyShape(t, fxModel(t, fxOf(""))).fill; got != "#4472c4" {
		t.Errorf("继承来的底色=%q，期望 #4472c4", got)
	}
	// 对照二：本张写 idx="1" 就是本张的答案（换成别的色槽就压过版式那一层）。
	if got := onlyShape(t, fxModel(t, fxOf(fxStyle(fxRef("fillRef", "1", fxScheme("accent5")), "", "", "")))).fill; got != "#5b9bd5" {
		t.Errorf("本张 fillRef 的底色=%q，期望 #5b9bd5（accent5）", got)
	}

	// 效果那一族同一语义：idx="0" 不许记账，idx="3" 必须点名。
	mustNotWarn(t, fxRender(t, fxOf(fxStyle("", "", fxRef("effectRef", "0", ""), ""))), "阴影")
	mustWarn(t, fxRender(t, fxOf(fxStyle("", "", fxRef("effectRef", "3", ""), ""))), "阴影")
	// spPr 里直接写 a:effectLst 也是同一笔账（不走样式引用的那条路）。
	shadow := deckOne(spOne("title", `<a:effectLst><a:outerShdw blurRad="57150"/></a:effectLst>`, ""))
	mustWarn(t, fxRender(t, shadow), "阴影")
}

// ── 亮度通道那一族算子 ───────────────────────────────────────────────

func TestLumOpsGoThroughTheLightnessChannel(t *testing.T) {
	// 真稿子那串 accent3：A5A5A5 过 lumMod 60000 再 lumOff 40000。
	// 手算（灰阶，L=(max+min)/2）：165/255=0.647058… → ×0.6=0.388235…
	// → +（1−0.388235…）×0.4=0.632941… → ×255=161.4 → 161=0xa1 ⇒ #a1a1a1。
	// 逐通道算的那一条路给的是另一个数（165×0.6×…），症状是整块灰比 PowerPoint 暗一档。
	if got := fillOfShape(t, realAccent3Fill); got != "#a1a1a1" {
		t.Errorf("accent3 的 lumMod/lumOff=%q，期望 #a1a1a1", got)
	}
	// tx1（过母版 clrMap＝dk1＝纯黑）过一遍 lumOff 60000：L 0→0.6 → 153 → 0x99。
	// 通道值写成十进制会得到 #153153153，短的那一支（灰阶只算一个数、写成一位）
	// 连长度都不对——这两种都在 cssColor 按六位取片时当场越界，所以两条都得是七串字符。
	dk := fillOfShape(t, fxFill(fxSchemeOps("tx1", `<a:lumMod val="100000"/><a:lumOff val="60000"/>`)))
	if dk != "#999999" {
		t.Errorf("tx1 的 lumOff=%q，期望 #999999", dk)
	}
	for _, got := range []string{dk, fillOfShape(t, realAccent3Fill)} {
		if len(got) != 7 || !strings.HasPrefix(got, "#") {
			t.Errorf("颜色串 %q 不是 #rrggbb 那一条形状", got)
		}
	}
	// tint/shade 走的是逐通道线性，不是亮度：白底过 tint 95000 仍是白（255×0.95+255×0.05）。
	if got := fillOfShape(t, fxFill(fxSchemeOps("bg1", `<a:tint val="95000"/>`))); got != "#ffffff" {
		t.Errorf("bg1 过 tint 95000=%q，期望 #ffffff", got)
	}
	// alpha 是不透明度，落成 rgba()：50% ⇒ 0.5。
	if got := fillOfShape(t, fxFill(fxSchemeOps("accent1", `<a:alpha val="50000"/>`))); got != "rgba(68,114,196,0.5)" {
		t.Errorf("半透明 accent1=%q，期望 rgba(68,114,196,0.5)", got)
	}
}

// ── 背景：编号自成一族（1001 起），语义色靠母版那张映射表 ────────────────

func TestMasterBgRefIdxIs1001Based(t *testing.T) {
	f := fx{masterClrMap: realClrMap, masterBg: realMasterBg,
		masterTx: fxTxStyles(4400, 1800, 1400)}
	v := fxRender(t, f)
	// bg1 → lt1，而现行 Office 主题的 lt1 是 sysClr window lastClr="FFFFFF" ⇒ 纯白。
	if !strings.Contains(v.HTML, "background:#ffffff") {
		t.Errorf("画布没按母版背景落成纯白：\n%s", v.HTML)
	}
	// bgFillStyleLst 的第一条是 solidFill、第三条才是渐变。编号没折掉那一千时
	// pickStyleIdx 会把 1001 当越界收到第三条 ⇒ 白底画成别的色，还多一条假警告。
	mustNotWarn(t, v, "渐变底画成了纯色")

	// 反向对照（不跑这一条，上面那句 notWarn 就成了恒真）：1003 才是那条渐变。
	v3 := fxRender(t, fx{masterClrMap: realClrMap, masterBg: fxBgRef("1003", "bg1"),
		masterTx: fxTxStyles(4400, 1800, 1400)})
	mustWarn(t, v3, "渐变底画成了纯色")
}

// TestBgChainNearestWins 背景沿「本张 → 版式 → 母版」由近到远，谁先写谁定案。
//
// 整条链都没有时必须点名并把画布留成透明——那时页面上显示的是预览页自己的深灰，
// 不说的话用户会把它当成文件里的背景色。
func TestBgChainNearestWins(t *testing.T) {
	near := `<p:bg><p:bgPr><a:solidFill><a:srgbClr val="123456"/></a:solidFill></p:bgPr></p:bg>`
	one := func(slideBg string) fx {
		return fx{masterClrMap: realClrMap, masterBg: realMasterBg,
			layoutBg: fxBgRef("1001", "dk2"), masterTx: fxTxStyles(4400, 1800, 1400),
			slides: []fxSlide{{bg: slideBg}}}
	}
	// 本张写的赢过版式，版式写的赢过母版：三处都各有颜色，看不出错，所以要逐档量。
	if v := fxRender(t, one(near)); !strings.Contains(v.HTML, "background:#123456") {
		t.Errorf("本张自己写的背景没赢过版式与母版：\n%s", v.HTML)
	}
	v2 := fxRender(t, one(""))
	if strings.Contains(v2.HTML, "background:#ffffff") || !strings.Contains(v2.HTML, "background:#44546a") {
		t.Errorf("版式背景没压过母版：\n%s", v2.HTML)
	}
	// 三处都没写 ⇒ 画布不落底色（那是预览页自己的深灰）+ 一句点名。
	f := fx{masterTx: fxTxStyles(4400, 1800, 1400)}
	v3 := fxRender(t, f)
	if !strings.Contains(v3.HTML, `style="width:960pt;height:540pt"`) {
		t.Errorf("没有背景的画布不该落任何底色声明：\n%s", v3.HTML)
	}
	mustWarn(t, v3, "背景色")
}

// ── 主题字体：fontRef 的 token 与 +mn-lt 那类引用 ──────────────────────

func TestFontRefIdxIsATokenNotANumber(t *testing.T) {
	pal := fxPal(t)
	// 真稿子枚枚写 "minor"/"major"；老文件写 1/2（与 fillRef 同一套 1 基）。
	// 按数字读第一类会得到 0 ⇒ 这一档永远取不到，症状是「预览里的字比 PowerPoint 扁」。
	for _, tc := range []struct{ idx, want string }{
		{"minor", "Calibri"}, {"major", "Calibri Light"},
		{"2", "Calibri"}, {"1", "Calibri Light"},
		{"0", ""}, {"", ""}, {"weird", ""},
	} {
		if got := pal.fontRefFamily(tc.idx); got != tc.want {
			t.Errorf("fontRef idx=%q 的面孔=%q，期望 %q", tc.idx, got, tc.want)
		}
	}
	// "+mn-lt"/"+mj-lt" 是**主题引用**而不是字体名：照字面写进 font-family 就得到一个
	// 不存在的面孔，浏览器静默回退。母版的 txStyles 里那份稿子就是这么写的（+mn-lt 十八处）。
	for _, tc := range []struct{ name, want string }{
		{"+mn-lt", "Calibri"}, {"+mj-lt", "Calibri Light"},
		{"+mn-ea", "等线"}, {"+mj-ea", "等线 Light"},
		{"+mn-cs", "Calibri"}, {"+mj-cs", "Calibri Light"}, // CSS 不分复杂文种，cs 并西文
		{"Arial", "Arial"},   // 真字体名原样
		{"+zz-lt", "+zz-lt"}, // 认不出的前缀原样，不悄悄换成 minor
		{"+mn", "+mn"},       // 短得不像引用就当名字留着
	} {
		if got := pal.typeface(tc.name); got != tc.want {
			t.Errorf("typeface(%q)=%q，期望 %q", tc.name, got, tc.want)
		}
	}
}

// TestThemeTypefaceReachesTheRun 母版写的 +mn-lt 一路落到页面上得是解出来的那个名字。
//
// 上面那条测的是换算本身；这一条测的是「换算有没有被递到 run 上」——
// 中间任何一层把主题引用当字体名原样带过来，页面上就是一条没人认识的 font-family。
func TestThemeTypefaceReachesTheRun(t *testing.T) {
	masterTx := `<p:titleStyle><a:lvl1pPr algn="l"><a:defRPr sz="4400">` +
		`<a:latin typeface="+mj-lt"/></a:defRPr></a:lvl1pPr></p:titleStyle>` +
		`<p:bodyStyle><a:lvl1pPr algn="l"><a:defRPr sz="1800">` +
		`<a:latin typeface="+mn-lt"/></a:defRPr></a:lvl1pPr></p:bodyStyle>` +
		`<p:otherStyle><a:lvl1pPr><a:defRPr sz="1400"/></a:lvl1pPr></p:otherStyle>`
	// 标题占位符吃 titleStyle（+mj-lt），正文占位符吃 bodyStyle（+mn-lt）：两枚都得是解出来的名字。
	// 带空格的「Calibri Light」还要整体加引号（单引号，理由见 quoteFamily），
	// 否则浏览器只认第一个词。
	f := fx{masterTx: masterTx, slides: []fxSlide{{spTree: spOne("title", "", "") + spOne("body", "", "")}}}
	v := fxRender(t, f)
	for _, tc := range []struct{ anchor, want string }{
		{"s:1.p:1", "font-family:'Calibri Light'"},
		{"s:1.p:2", "font-family:Calibri"},
	} {
		seg := paraSeg(v.HTML, tc.anchor)
		if !strings.Contains(seg, tc.want) {
			t.Errorf("%s 里没写 %q：\n%s", tc.anchor, tc.want, seg)
		}
		if strings.Contains(seg, "+m") {
			t.Errorf("%s 把主题引用原样写进了 font-family：\n%s", tc.anchor, seg)
		}
	}
}

// ── 圆角：短边百分比，缺省 adj 只有一个出处 ────────────────────────────

func TestRoundRectRadiusIsPercentOfShortSide(t *testing.T) {
	// 扁框：短边是高。
	radius := func(w, h float64, adj string) float64 {
		sp := fxShape("", fxBox(10, 10, w, h)+fxGeom("roundRect", adj), "", fxP("", "", fxRun("字", "")))
		return ptVal(t, shapeOne(t, deckOne(sp)).radius)
	}
	// 缺省 adj 16667 ⇒ 100×40 的框半径 40×0.16667≈6.6668；按长边算是 16.667。
	if got := radius(100, 40, ""); math.Abs(got-6.6668) > 0.01 {
		t.Errorf("扁框圆角=%v，期望≈6.6668（短边 40×16.667%%）", got)
	}
	// 竖框：短边是宽，同一条规则给出 100×0.16667。
	if got := radius(40, 100, ""); math.Abs(got-6.6668) > 0.01 {
		t.Errorf("竖框圆角=%v，期望≈6.6668（短边 40×16.667%%）", got)
	}
	// 文件明写 adj 时照文件的数（50000＝半个短边）。
	if got := radius(100, 40, "50000"); math.Abs(got-20) > 0.01 {
		t.Errorf("adj=50000 的圆角=%v，期望 20", got)
	}
	// 直角矩形不写这一条：写了就成了替文件加圆角。
	rect := fxShape("", fxBox(10, 10, 100, 40), "", fxP("", "", fxRun("字", "")))
	if got := shapeOne(t, deckOne(rect)).radius; got != "" {
		t.Errorf("rect 的圆角=%q，期望不写", got)
	}
	// 认不出的预设（penta）按外接矩形画并逐名点名——名字要说得出，不然红起来无从查。
	penta := fxShape("", fxBox(10, 10, 100, 40)+fxGeom("penta", ""), "", fxP("", "", fxRun("字", "")))
	v := fxRender(t, deckOne(penta))
	mustWarn(t, v, "penta")
	noDuplicateProps(t, v.HTML)
}

// TestLinePartsOwnWidthBeatsStyleRef 本层 a:ln 写了宽度时，样式引用那一条不再补数。
func TestLinePartsOwnWidthBeatsStyleRef(t *testing.T) {
	own := spOne("title", fxLn(2.25, fxScheme("accent2")),
		fxStyle("", fxRef("lnRef", "1", fxScheme("accent1")), "", ""))
	sh := shapeOne(t, deckOne(own))
	if sh.lineW != 2.25 {
		t.Errorf("线宽=%v，期望本层写的 2.25（样式引用不能再改它）", sh.lineW)
	}
	if sh.line != "#ed7d31" {
		t.Errorf("描边=%q，期望本层写的 accent2", sh.line)
	}
	// 明写 noFill 的描边连样式引用一起关掉：那是用户点了「无线条」。
	none := spOne("title", `<a:ln><a:noFill/></a:ln>`,
		fxStyle("", fxRef("lnRef", "2", fxScheme("accent1")), "", ""))
	if got := shapeOne(t, deckOne(none)).line; got != "" {
		t.Errorf("明写无描边却拿到 %q", got)
	}
}

// TestStyleIdxFoldingHelperIsOneBasedAndClampsBothEnds 编号折叠那一步直接给用例，不隔着渲染量。
//
// 为什么单开这一条：上面那几条量的是「画出来的色」，而 pickStyleIdx 越界收回之后递进去的
// 是一枚**下标**——把折 0 基那一步删掉，下标就成了 n，直接踩在切片外面，
// 症状是一条 panic 而不是某条断言红。崩溃能挡住这一族，但它不指认判据，
// 台账上那一格就成了「红得不明不白」（而红得不明不白的格，下一次改坏就没人敢信它）。
func TestStyleIdxFoldingHelperIsOneBasedAndClampsBothEnds(t *testing.T) {
	one := func(name string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s=%d，期望 %d", name, got, want)
		}
	}
	// 1 基：文件写 1 取第一条。
	one("pickStyleIdx(1,3)", pickStyleIdx(1, 3), 0)
	one("pickStyleIdx(2,3)", pickStyleIdx(2, 3), 1)
	one("pickStyleIdx(3,3)", pickStyleIdx(3, 3), 2)
	// 两端都要收口：收成 0（越下界）与收成 n-1（越上界），不许把下标递出切片。
	one("pickStyleIdx(0,3)", pickStyleIdx(0, 3), 0)
	one("pickStyleIdx(-4,3)", pickStyleIdx(-4, 3), 0)
	one("pickStyleIdx(9,3)", pickStyleIdx(9, 3), 2)
	one("pickStyleIdx(1,1)", pickStyleIdx(1, 1), 0)
	one("pickStyleIdx(404,1)", pickStyleIdx(404, 1), 0)
	// 背景那一批自成一族（真实文件写 1001 起），折掉那一千之后仍走上面那一份收口。
	one("pickBgIdx(1001,3)", pickBgIdx(1001, 3), 0)
	one("pickBgIdx(1003,3)", pickBgIdx(1003, 3), 2)
	// 折完仍是 1 基的少数文件（写 1/2/3）：同一份收口，不再另起一套。
	one("pickBgIdx(2,3)", pickBgIdx(2, 3), 1)
	one("pickBgIdx(1008,3)", pickBgIdx(1008, 3), 2)
	// 这一条钉的是「不许把下标递出去」：n=0 时切片是空的，任何下标都越界，
	// 而调用方那边有 len()==0 的早退（见 styleLineRef 开头）——helper 这里只保证不返回负数。
	if got := pickStyleIdx(1, 1); got < 0 {
		t.Errorf("pickStyleIdx 回了负下标 %d", got)
	}
}
