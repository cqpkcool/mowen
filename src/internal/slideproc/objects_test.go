// 图片、图框与「抄自真稿子」那两批：外壳里除「文字形状」与「表格」之外的形状。
//
// 分工照其余几本：样式链在 style_test.go，六层文字链在 text_test.go，
// 放映序与占位符继承在 deck_test.go，DrawingML 表格的列宽/行高/合并/锚定在 table_test.go
// （那一本是从这一本拆出去的：这一本当时贴到了仓库那道单文件 1,000 行围栏）。
// 这一本管引用、字节闸、裁切、画不出那一族的点名，以及整页那一条 style 串自查。
//
// 这一族最容易静默出错的地方不是算错，是**取错元素**：媒体引用挂在 a:blip 的 r:embed/r:link 上，
// 而 p:graphicFrame 的版面框是它的**同级元素**（不在 p:spPr 里）——表格里那几样取错的形状同形
// （跨列挂 a:tc 而不是 a:tcPr、锚定反过来），判据在 table_test.go。
// 每一处取错都不报错，只在页面上少一格、少一枚图、整张表凭空消失，所以每条都配了反面对照。
//
// 期望值分两拨，注释里逐条写明出处：**抄自本机那份真稿**（slide10 的两枚连接线、slide19 的那张表）
// 的是手算；夹具造的按夹具的数手算。没有一条是拿实现跑出来的输出回填的。
package slideproc

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// fxPNG 夹具里那枚「包内的图」：8 字节 PNG 签名 + "夹具" 两个汉字，共 14 字节。
//
// 它内联进 HTML 后那串 base64 的期望值（iVBORw0KGgrlpLnlhbc=）是**用 node 独立算出来的**，
// 不是在测试里调 base64.StdEncoding.EncodeToString 回填的：编码器和被测代码共用一个函数时，
// 那个函数错了也照样全绿。
var fxPNG = append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}, []byte("夹具")...)

const fxPNGBase64 = "iVBORw0KGgrlpLnlhbc="

// ── 取数的把手 ───────────────────────────────────────────────────────

// deckAndSlide 一次取到 deck 与它的第一张读数。
//
// 与 fxModel 的分别是**留着 d**：内联字节总数与那几笔「画不出来」的账住在 deck 上，
// 只看 Viewed 的警告就只验得出「页面上说了什么」，验不出「数得对不对」。
// 警告另拿 d.report 现摊一份——Render 收尾走的正是同一条。
func deckAndSlide(t *testing.T, f fx) (*deck, *slideModel, *Viewed) {
	t.Helper()
	a := openOrFail(t, f)
	d, err := openDeck(a, DefaultMaxShapes)
	if err != nil {
		t.Fatalf("读放映序失败：%v", err)
	}
	m, err := loadSlide(d, d.slides[0], 1)
	if err != nil {
		t.Fatalf("读第 1 张失败：%v", err)
	}
	out := &Viewed{}
	d.report(out)
	return d, m, out
}

func openOrFail(t *testing.T, f fx) *ooxml.Archive {
	t.Helper()
	a, err := ooxml.Open(f.build(t))
	if err != nil {
		t.Fatalf("打开夹具失败：%v", err)
	}
	return a
}

// tagOf 取某一类元素自己的那个开标签（从 < 起到它自己的 > 止）。
// 一枚形状的声明只能在它自己的标签里核：整页 HTML 别处也写着 width 与 background。
func tagOf(t *testing.T, html, class string) string {
	t.Helper()
	i := strings.Index(html, `class="`+class+`"`)
	if i < 0 {
		t.Fatalf("HTML 里没有 class=%q：\n%s", class, html)
	}
	a := strings.LastIndex(html[:i], "<")
	e := strings.Index(html[i:], ">")
	if a < 0 || e < 0 {
		t.Fatalf("class=%q 那一枚元素的标签边界找不出来", class)
	}
	return html[a : i+e+1]
}

// cssNum 从一段标签里取某条声明的数值部分（"left:32.7pt" → 32.7）。
//
// 按属性名取数、按容差比，而不是把整串抄成期望值：单位与位数是 trimNum 那一步的事，
// 抄死它等于把格式化实现也钉住；判据要盯的是量级、正负与有没有落笔。
func cssNum(t *testing.T, tag, prop string) float64 {
	t.Helper()
	i := strings.Index(tag, prop+":")
	if i < 0 {
		t.Fatalf("标签里没有 %s：\n%s", prop, tag)
	}
	rest := tag[i+len(prop)+1:]
	// 读到 ; " ) > 为止：前三条是 CSS 串与 style 属性的边界，最后那条是标签自己的收尾
	// （<col style="width:25%"> 这一枚的尾巴就是 >）。
	end := strings.IndexAny(rest, `;" )>`)
	if end < 0 {
		end = len(rest)
	}
	s := rest[:end]
	for _, u := range []string{"pt", "%", "deg"} {
		s = strings.TrimSuffix(s, u)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("%s 的读数 %q 不是数：%v", prop, rest[:end], err)
	}
	return v
}

func hasCSS(tag, prop string) bool { return strings.Contains(tag, prop+":") }

// wantNum 按 1e-9 比。手算的磅数与角度到这个量级已经足够定案（EMU 换算是除法，
// 误差在 1e-12 以下），再往下比就是在比浮点尾巴。
func wantNum(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s = %v，期望 %v", what, got, want)
	}
}

// wantEMU 反向核一遍：页面上那个磅数乘回 12700 必须正好是文件里写的那枚整数。
// 这一条抓的是「EMU→磅换算错一档」——量级看着对、逐枚差一个 EMU 的那种错，cssNum 的容差抓不到。
func wantEMU(t *testing.T, what string, got float64, wantEMU int64) {
	t.Helper()
	if back := math.Round(got * 12700); back != float64(wantEMU) {
		t.Errorf("%s=%v 磅，乘回 EMU 是 %v，文件里写的是 %d", what, got, back, wantEMU)
	}
}

// rotateDeg 取 transform 里那一档角度。
//
// cssNum 量不了它：属性名是 transform，而数是写在 rotate( 的括号里的，
// 按 "rotate:" 去取会整条判据当场 Fatalf（我第一版就是这么错的）。
func rotateDeg(t *testing.T, tag string) float64 {
	t.Helper()
	i := strings.Index(tag, "rotate(")
	if i < 0 {
		t.Fatalf("标签里没有 rotate(：\n%s", tag)
	}
	rest := tag[i+len("rotate("):]
	e := strings.Index(rest, "deg")
	if e < 0 {
		t.Fatalf("rotate( 里没有 deg 收尾：\n%s", tag)
	}
	v, err := strconv.ParseFloat(rest[:e], 64)
	if err != nil {
		t.Fatalf("角度读数 %q 不是数：%v", rest[:e], err)
	}
	return v
}

// acctCount 页面上那笔账的读数：找到标签后取它后面第一串数字。
//
// 「%d 张图没画进字节（无媒体引用 1、包里没那个 part 0、…）」这一行把五笔账全列了出来，
// 每笔都带着数——所以 hasWarn(「关系在包外」) 永远为真，判据只能读数不能判在不在。
// 标签自己不带数字（"类型不内联（emf/wmf 那一族）0" 里，括号那串也不算数），
// 所以往后扫到第一串数字即可，不必按分隔符切表。
func acctCount(t *testing.T, v *Viewed, label string) int {
	t.Helper()
	for _, w := range v.Warnings {
		i := strings.Index(w, label)
		if i < 0 {
			continue
		}
		rest := w[i+len(label):]
		for j := 0; j < len(rest); j++ {
			if rest[j] >= '0' && rest[j] <= '9' {
				k := j
				for k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
					k++
				}
				n, err := strconv.Atoi(rest[j:k])
				if err != nil {
					t.Fatalf("账目读数 %q 不是数：%v", rest[j:k], err)
				}
				return n
			}
		}
	}
	t.Fatalf("警告里没有 %q 这一笔账：%s", label, strings.Join(v.Warnings, " | "))
	return -1
}

// tdTags 一张表里所有 <td 开标签，按文档顺序。
func tdTags(t *testing.T, html string) []string {
	t.Helper()
	var out []string
	for rest := html; ; {
		i := strings.Index(rest, "<td")
		if i < 0 {
			return out
		}
		e := strings.Index(rest[i:], ">")
		if e < 0 {
			t.Fatalf("<td 没有收尾：\n%s", html)
		}
		out = append(out, rest[i:i+e+1])
		rest = rest[i+e:]
	}
}

// cellAround 含 needle 的那一整格（从它的 <td 起到 </td> 前）。
// tdTags 只到开标签为止，段落的 text-align 住在格子里，所以那一族得连内文一起取。
func cellAround(t *testing.T, html, needle string) string {
	t.Helper()
	i := strings.Index(html, needle)
	if i < 0 {
		t.Fatalf("HTML 里没有 %q：\n%s", needle, html)
	}
	a := strings.LastIndex(html[:i], "<td")
	if a < 0 {
		t.Fatalf("%q 之前找不到 <td", needle)
	}
	e := strings.Index(html[i:], "</td>")
	if e < 0 {
		t.Fatalf("%q 之后找不到 </td>", needle)
	}
	return html[a : i+e]
}

// colTags 一张表里所有 <col 开标签，按文档顺序。
//
// 单开一支而不是在整页 HTML 上找 "width:"：版面框自己的那枚 div 也写着 width，
// 拿整页去量列宽，量到的是表的宽。
func colTags(t *testing.T, html string) []string {
	t.Helper()
	var out []string
	for rest := html; ; {
		i := strings.Index(rest, "<col ")
		if i < 0 {
			return out
		}
		e := strings.Index(rest[i:], ">")
		if e < 0 {
			t.Fatalf("<col 没有收尾：\n%s", html)
		}
		out = append(out, rest[i:i+e+1])
		rest = rest[i+e:]
	}
}

// paddingVals 取 td 那条 padding 的四个数（CSS 的次序是 上 右 下 左）。
func paddingVals(t *testing.T, tag string) []float64 {
	t.Helper()
	i := strings.Index(tag, "padding:")
	if i < 0 {
		t.Fatalf("标签里没有 padding：\n%s", tag)
	}
	rest := tag[i+len("padding:"):]
	end := strings.IndexAny(rest, `;"`)
	if end < 0 {
		end = len(rest)
	}
	var out []float64
	for _, v := range strings.Fields(rest[:end]) {
		n, err := strconv.ParseFloat(strings.TrimSuffix(v, "pt"), 64)
		if err != nil {
			t.Fatalf("padding 读数 %q 不是数：%v", v, err)
		}
		out = append(out, n)
	}
	return out
}

// ── 图片：包内字节内联，包外一概不取 ──────────────────────────────────

func TestPictureInlinesPackageBytes(t *testing.T) {
	f := fx{
		media: map[string][]byte{"ppt/media/image1.png": fxPNG},
		slides: []fxSlide{{spTree: fxPic("图片 1",
			fxBox(40, 20, 100, 50)+fxGeom("rect", ""),
			fxBlip("embed", "rId2")+fxSrcRect(0, 0, 0, 0)+fxStretch())}},
	}
	d, m, _ := deckAndSlide(t, f)
	sh := onlyShape(t, m)
	if sh.kind != "pic" {
		t.Fatalf("kind=%q，期望 pic", sh.kind)
	}
	if !bytes.Equal(sh.pic.data, fxPNG) {
		t.Errorf("内联的字节与包里的不是同一串（%d vs %d 字节）", len(sh.pic.data), len(fxPNG))
	}
	if sh.pic.mime != "image/png" {
		t.Errorf("mime=%q", sh.pic.mime)
	}
	if d.bytes != len(fxPNG) {
		t.Errorf("闸上的累计字节 d.bytes=%d，放行了一枚 %d 字节的图就该是 %d", d.bytes, len(fxPNG), len(fxPNG))
	}
	// 上面那三条都在模型层，这一条起才落到页面：data URI、形状自己没被裁掉的框。
	rendered := fxRender(t, f)
	if got := strings.Count(rendered.HTML, "<img "); got != 1 {
		t.Fatalf("<img> 有 %d 枚，期望 1 枚", got)
	}
	if !strings.Contains(rendered.HTML, `<img src="data:image/png;base64,`+fxPNGBase64+`" alt="">`) {
		t.Errorf("data URI 那串对不上：\n%s", rendered.HTML)
	}
	// 这台产品的所有文档端点都不鉴权，所以「图只能住在这段 HTML 里」是安全边界而不是写法偏好：
	// 包内 part 名一旦落到 src 上，就等于多开了一条按 part 名取字节的口子。
	if strings.Contains(rendered.HTML, "ppt/media") || strings.Contains(rendered.HTML, `src="/`) {
		t.Errorf("页面里出现了按 part 取字节的媒体路径：\n%s", rendered.HTML)
	}
	tag := tagOf(t, rendered.HTML, "ws-sh ws-sh-pic")
	wantEMU(t, "left", cssNum(t, tag, "left"), fxEmu(40))
	wantEMU(t, "width", cssNum(t, tag, "width"), fxEmu(100))
	// overflow 必须在：裁切那一族靠它把溢出版面框的那半张图切掉（picHTML 里这条曾写在拼串之后，
	// 于是静默失效，裁过的图盖住了旁边的形状）。
	if !strings.Contains(tag, "overflow:hidden") {
		t.Errorf("图片盒子没有 overflow:hidden：\n%s", tag)
	}
	mustNotWarn(t, rendered, "没画进字节")
}

func TestPictureByteGates(t *testing.T) {
	mb := make([]byte, 1<<20)     // 正好卡在单图闸上：闸是「超过」不是「达到」
	over := make([]byte, 1<<20+1) // 超一字节
	four := map[string][]byte{
		"ppt/media/image1.png": mb, "ppt/media/image2.png": mb,
		"ppt/media/image3.png": mb, "ppt/media/image4.png": mb,
	}
	pic := func(rid string) string {
		return fxPic("图片", fxBox(10, 10, 100, 100), fxBlip("embed", rid))
	}

	t.Run("达到单图闸放行、超过一格就拦", func(t *testing.T) {
		one := fx{media: map[string][]byte{"ppt/media/image1.png": mb},
			slides: []fxSlide{{spTree: pic("rId2")}}}
		d, _, _ := deckAndSlide(t, one)
		if d.bytes != 1<<20 {
			t.Errorf("正好 1MB 的图没放行（d.bytes=%d）", d.bytes)
		}
		if got := strings.Count(fxRender(t, one).HTML, "<img "); got != 1 {
			t.Errorf("达到闸值的图被拦了：<img> %d 枚（闸是「超过」不是「达到」）", got)
		}
		two := fx{media: map[string][]byte{"ppt/media/image1.png": over},
			slides: []fxSlide{{spTree: pic("rId2")}}}
		d2, _, v2 := deckAndSlide(t, two)
		if d2.bytes != 0 || d2.picTooBig != 1 {
			t.Errorf("超一字节却被放行或没记上账：d.bytes=%d, picTooBig=%d", d2.bytes, d2.picTooBig)
		}
		mustWarn(t, v2, "撞字节闸 1")
		// 占位框里那句原因要说得出是哪一张为什么没进（原因串来自 picRes.why，只住在页面上）。
		if html := fxRender(t, two).HTML; !strings.Contains(html, "图片（超过字节闸）") {
			t.Errorf("占位框没写原因：%s", html)
		}
	})

	t.Run("总量闸跨张累计，第四枚撞闸", func(t *testing.T) {
		var tree strings.Builder
		for _, rid := range []string{"rId2", "rId3", "rId4", "rId5"} {
			tree.WriteString(pic(rid))
		}
		f := fx{media: four, slides: []fxSlide{{spTree: tree.String()}}}
		d, m, v := deckAndSlide(t, f)
		if d.bytes != 3<<20 {
			t.Errorf("总量闸回的是 d.bytes=%d，期望 %d", d.bytes, 3<<20)
		}
		if got := len(m.shapes); got != 4 {
			t.Fatalf("四枚形状只读到 %d 枚", got)
		}
		for i, sh := range m.shapes {
			inlined := sh.pic.data != nil
			if want := i < 3; inlined != want {
				t.Errorf("第 %d 枚 inlined=%v，期望 %v", i+1, inlined, want)
			}
		}
		// 闸上的那一句要说得清「几张没进、为什么」：三张放行、第四张撞闸。
		mustWarn(t, v, "撞字节闸 1")
		if hasWarn(v, "撞字节闸 2") {
			t.Errorf("总量闸多拦了一枚：%s", strings.Join(v.Warnings, " | "))
		}
		if got := strings.Count(fxRender(t, f).HTML, "<img "); got != 3 {
			t.Errorf("<img> 有 %d 枚，前三枚应放行", got)
		}
	})
}

func TestPictureReferenceAccounting(t *testing.T) {
	// extRel 是一条包外关系（外链图）；goneRel 指向包里不存在的 part。
	extRel := `<Relationship Id="rId50" Type="` + relNS + `/image" ` +
		`Target="https://example.org/a.png" TargetMode="External"/>`
	goneRel := `<Relationship Id="rId50" Type="` + relNS + `/image" Target="../media/gone.png"/>`

	cases := []struct {
		name     string
		blip     string
		extraRel string
		media    map[string][]byte
		wantWhy  string
		acct     string // 页面上那一笔账的标签
		acctN    int    // 它的读数
		wantIn   bool
		notAcct  string // 这一笔绝不吃到（读数必须是 0）
	}{
		{
			name: "无引用", blip: fxBlip("", ""),
			wantWhy: "没有媒体引用", acct: "无媒体引用", acctN: 1, notAcct: "关系在包外",
		},
		{
			name: "引用属性写着但值为空", blip: fxBlipRaw(`r:embed=""`, ""),
			wantWhy: "没有媒体引用", acct: "无媒体引用", acctN: 1,
		},
		{
			name: "关系表里查不到那条 rId", blip: fxBlip("embed", "rId50"),
			wantWhy: "关系查不到目标", acct: "无媒体引用", acctN: 1,
		},
		{
			// 这一条就是本轮修掉的错账：旧写法先把 r:link 预记成「外链」，走到关系解析又记一次
			// 「无引用」，页面上的「外链 N 张」比真数大一倍。
			name: "r:link 指向包外", blip: fxBlip("link", "rId50"), extraRel: extRel,
			wantWhy: "目标在包外", acct: "关系在包外", acctN: 1, notAcct: "无媒体引用",
		},
		{
			// 链接关系也可以是包内的（链到另一张 slide 的 media）。预记成外链就会把这张真图丢掉。
			name: "r:link 指向包内", blip: fxBlip("link", "rId2"), media: map[string][]byte{
				"ppt/media/image1.png": fxPNG},
			wantWhy: "", wantIn: true,
		},
		{
			name: "关系在、part 不在包里", blip: fxBlip("embed", "rId50"), extraRel: goneRel,
			wantWhy: "包里没有那个 part", acct: "包里没那个 part", acctN: 1,
		},
		{
			// 名单外的类型（emf/wmf 这一族 PowerPoint 矢量格式）不猜 MIME：
			// 猜一个类型写进 data: URI，就是把我们的猜测当成可信声明。
			name: "emf 不内联", blip: fxBlip("embed", "rId2"),
			media:   map[string][]byte{"ppt/media/x.emf": fxPNG},
			wantWhy: "类型不内联", acct: "类型不内联", acctN: 1,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := fx{
				media: c.media,
				slides: []fxSlide{{spTree: fxPic("图片 X", fxBox(10, 10, 100, 100), c.blip),
					extraRel: c.extraRel}},
			}
			_, m, _ := deckAndSlide(t, f)
			sh := onlyShape(t, m)
			if c.wantWhy != "" && sh.pic.why != c.wantWhy {
				t.Errorf("why=%q，期望 %q", sh.pic.why, c.wantWhy)
			}
			if c.wantWhy == "" && len(sh.pic.data) == 0 {
				t.Errorf("这一档本该内联，却没拿到字节（why=%q）", sh.pic.why)
			}
			rendered := fxRender(t, f)
			// 那一行警告把五笔账全列出来了（没笔都写着数，包括 0），所以判据只能读数，
			// 不能判「这句话在不在」——在的话永远在，不在的账也永远写着 0。
			if c.acct != "" {
				if got := acctCount(t, rendered, c.acct); got != c.acctN {
					t.Errorf("账上 %s=%d，期望 %d：%s", c.acct, got, c.acctN, strings.Join(rendered.Warnings, " | "))
				}
			}
			if c.notAcct != "" {
				if got := acctCount(t, rendered, c.notAcct); got != 0 {
					t.Errorf("多吃了一笔账 %s=%d：%s", c.notAcct, got, strings.Join(rendered.Warnings, " | "))
				}
			}
			if c.wantIn {
				// 真内联成了的那张：整行「N 张图没画进字节」都不该出现——那一行只在有账时才摊开。
				if hasWarn(rendered, "没画进字节") {
					t.Errorf("内联成功的一张仍被记进了账：%s", strings.Join(rendered.Warnings, " | "))
				}
			}
			if strings.Count(rendered.HTML, "<img ") > 0 != c.wantIn {
				t.Errorf("页面内联与否=%v，期望 %v", strings.Count(rendered.HTML, "<img ") > 0, c.wantIn)
			}
			if c.wantWhy != "" {
				// 占位框要带着文件里的形状名与原因：只有「图片」两个字的话，
				// 用户分不清是哪一枚图、为什么没出来。
				if !strings.Contains(rendered.HTML, `图片 X（`+c.wantWhy+`）`) {
					t.Errorf("占位框没点名：%s", rendered.HTML)
				}
			}
			// 包外地址既不取字节，也不能出现在页面上：那等于替文件去访问它，
			// 顺带把「这份稿子链到哪个域」透给预览页里任何一段脚本。
			if strings.Contains(rendered.HTML, "example.org") {
				t.Errorf("外链地址漏进页面了：%s", rendered.HTML)
			}
		})
	}
}

func TestPictureHoleWithoutName(t *testing.T) {
	// cNvPr@name 为空串是真文件里有的形状（占位符图片框常没名字）。
	// 那一档只说「图片（原因）」——名字是文件给的，文件没给就不许编一个。
	_, m, _ := deckAndSlide(t, fx{slides: []fxSlide{{spTree: fxPic("",
		fxBox(10, 10, 100, 100), fxBlip("", ""))}}})
	if got := m.shapes[0].name; got != "" {
		t.Fatalf("name=%q，期望空串", got)
	}
	html := fxRender(t, fx{slides: []fxSlide{{spTree: fxPic("",
		fxBox(10, 10, 100, 100), fxBlip("", ""))}}}).HTML
	if !strings.Contains(html, `>图片（没有媒体引用）</span>`) {
		t.Errorf("没名字的图占了个别的名字：%s", html)
	}
}

// ── 裁切：srcRect 的四条边 ───────────────────────────────────────────

func TestSrcRectCropFactors(t *testing.T) {
	// 一份带裁切的图：srcRect 说的是「源图被切掉的千分比×100」，页面用「放大 + 位移」表达，
	// 所以递出去的是**剩下的那部分占比**（1 − 两边之和）与**切掉的那一截起点**。
	f := func(sr string) fx {
		return fx{
			media:  map[string][]byte{"ppt/media/image1.png": fxPNG},
			slides: []fxSlide{{spTree: fxPic("图片", fxBox(10, 10, 100, 100), fxBlip("embed", "rId2")+sr)}},
		}
	}
	// 四条判据各管一对数：fx/fy 决定放大倍数，ox/oy 决定位移起点。
	// 少了后面那一枚，「切掉左边 30%」会画成「切掉右边 30%」——形状与尺寸全对，只有内容是错的。
	cases := []struct {
		name, sr       string
		wantFx, wantFy *float64
		wantOx, wantOy *float64
	}{
		// 真稿子里三种形状都有：一处没裁、只切上边、四条全写。
		{"没裁", fxSrcRect(0, 0, 0, 0), nil, nil, nil, nil},
		{"只切上边（slide15）", fxSrcRect(0, 14103, 0, 0), nil, p64(0.85897), nil, p64(0.14103)},
		{"四边全写（slide10）", fxSrcRect(29555, 47668, 36894, 20444),
			p64(0.33551), p64(0.31888000000000005), p64(0.29555), p64(0.47668)},
		// 只切右边：放大照旧，位移取缺省 0（左缘不动就是正确答案，落一个 0 只是多带一截字节）。
		{"只切右边", fxSrcRect(0, 0, 30000, 0), p64(0.7), nil, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tag := tagOf(t, fxRender(t, f(c.sr)).HTML, "ws-sh ws-sh-pic")
			for _, p := range []struct {
				prop string
				want *float64
			}{{"--ws-fx", c.wantFx}, {"--ws-fy", c.wantFy}, {"--ws-ox", c.wantOx}, {"--ws-oy", c.wantOy}} {
				if p.want == nil {
					// 这一边没裁就不该落笔：写了 fx:1 也是「什么都不做」，
					// 但前端那一条 CSS 会把「没裁」与「裁到 100%」读成同一件事；
					// ox 那一枚的缺省 0 由 CSS 的 var(--ws-ox, 0) 兜住，写出来只是多带一截字节。
					if hasCSS(tag, p.prop) {
						t.Errorf("这一边没裁却落笔了 %s：\n%s", p.prop, tag)
					}
					continue
				}
				wantNum(t, p.prop, cssNum(t, tag, p.prop), *p.want)
			}
		})
	}
	t.Run("整边切光时不落到 0", func(t *testing.T) {
		// l=100000 是「左边整条切掉」，剩下占比为 0；递一个 0 给前端就是把图缩成没有，
		// 而文件那句说的是这一边切完了——两种读法都得由文件自己说，我们不多话。
		// 位移那一条必须跟着一起不写：fx 不在，CSS 的缺省倍数是 1，这时单写一个 ox=1
		// 就是把整张图推出框外——那画的是「图没了」，而文件说的是「切完了」，两件事。
		tag := tagOf(t, fxRender(t, f(fxSrcRect(100000, 0, 0, 0))).HTML, "ws-sh ws-sh-pic")
		for _, prop := range []string{"--ws-fx", "--ws-ox"} {
			if hasCSS(tag, prop) {
				t.Errorf("%s 写出了值（这一边整条切光，两条都该闭嘴）：\n%s", prop, tag)
			}
		}
	})
}

// p64 造一个指向 v 的指针：裁切那张表里用 nil 表示「这一条不该落笔」，用 &0 表示「落笔且值为 0」。
func p64(v float64) *float64 { return &v }

// ── 图框：画不出的那一族按文件的框留占位并点名 ─────────────────────────

func TestGraphicFrameHolesNameEachFamily(t *testing.T) {
	// 对照：table 那一支真画成表格、认不出的那一支不撞任何一条现成的警告——
	// 少了这两条，下面那几条 mustWarn/notWarn 就都是恒真的。
	t.Run("对照：table 真画、unknown 不记任何一笔账", func(t *testing.T) {
		tbl := fx{slides: []fxSlide{{spTree: fxFrame("表格", "", fxURITable,
			fxTbl("", []int64{1270000}, fxRow(20, fxTc("", "", "", fxP("", "", fxRun("甲", ""))))),
			fxFrameBox(60, 40, 300, 150))}}}
		_, m, v := deckAndSlide(t, tbl)
		if len(m.shapes) != 1 || m.shapes[0].kind != "table" {
			t.Fatalf("uri=table 画成了 %v", shapeNames(m))
		}
		mustNotWarn(t, v, "没画")
		_, mu, vu := deckAndSlide(t, fx{slides: []fxSlide{{spTree: fxFrame("图框", "", fxURIUnknown,
			`<a:hlinkClick r:id=""/>`, fxFrameBox(60, 40, 300, 150))}}})
		if mu.shapes[0].kind != "hole" {
			t.Fatalf("认不出的图框没留占位：%v", shapeNames(mu))
		}
		mustNotWarn(t, vu, "没画")
	})

	cases := []struct{ uri, label, warn string }{
		{fxURIChart, "图表", "处图表没画"},
		{fxURIDiagram, "SmartArt 图形", "处 SmartArt 图形没画"},
		{fxURIVideo, "音频/视频", "处音频/视频没画"},
		{fxURIMedia, "音频/视频", "处音频/视频没画"},
		{fxURIOle, "嵌入对象", "处嵌入对象（OLE）没画"},
		{fxURIMath, "公式", "处公式没画"},
		{"http://example.org/schemas/mysteryshape", "图框（mysteryshape）", ""},
	}
	for _, c := range cases {
		f := fx{slides: []fxSlide{{spTree: fxFrame("图框", "", c.uri,
			`<a:hlinkClick r:id=""/>`, fxFrameBox(60, 40, 300, 150))}}}
		_, m, v := deckAndSlide(t, f)
		sh := onlyShape(t, m)
		if sh.kind != "hole" {
			t.Fatalf("uri=%s 画成 kind=%q，期望 hole", c.uri, sh.kind)
		}
		if sh.label != c.label {
			t.Errorf("占位框里写的是 %q，期望 %q", sh.label, c.label)
		}
		// 位置与尺寸照文件：用户要的是「这里有一张图表，多大、在哪」，那两样我们真读得到。
		html := fxRender(t, f).HTML
		tag := tagOf(t, html, "ws-hole")
		wantEMU(t, "left", cssNum(t, tag, "left"), fxEmu(60))
		wantEMU(t, "height", cssNum(t, tag, "height"), fxEmu(150))
		if !strings.Contains(html, `<span>`+c.label+`</span>`) {
			t.Errorf("占位框里没写名字：%s", html)
		}
		if c.warn != "" {
			mustWarn(t, v, c.warn)
		}
	}
}

func TestGraphicFrameWithoutGeomIsNotDrawn(t *testing.T) {
	f := fx{slides: []fxSlide{{spTree: fxFrame("表格 11", "", fxURITable,
		fxTbl("", []int64{1270000}, fxRow(20, fxTc("", "", "", fxP("", "", fxRun("甲", ""))))), "")}}}
	_, m, v := deckAndSlide(t, f)
	if len(m.shapes) != 0 {
		t.Fatalf("没有版面框的图框被画出来了：%s", shapeNames(m))
	}
	mustWarn(t, v, "都没写出版面框")
}

// ── 抄自真稿子：slide19 的那张表、slide10 的那两枚连接线 ───────────────

// realTbl 逐字抄自 ppt/slides/slide19.xml 第一张表（cNvPr id="210"「表格 11」）的 a:tbl，
// 保留 tblPr + tblGrid + 前两行（第三行与前两行同形，抄全只多占篇幅）。
//
// 这一枚的价值在它带着的三个「看着不像」的形状：gridSpan/hMerge 挂在 <a:tc> 上而旁边那枚
// <a:tcPr/> 是空的；gridCol 里挂着 a16:colId 的 extLst；格子里的字体是 a:latin+a:ea 两枚中文名。
// 这三样都不是照规范复述能想到的。
const realTbl = `<a:tbl><a:tblPr firstRow="1" bandRow="1"><a:tableStyleId>{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}</a:tableStyleId></a:tblPr><a:tblGrid>` +
	`<a:gridCol w="1233284"><a:extLst><a:ext uri="{9D8B030D-6E8A-4147-A177-3AD203B41FA5}"><a16:colId val="1"/></a:ext></a:extLst></a:gridCol>` +
	`<a:gridCol w="1870596"><a:extLst><a:ext uri="{9D8B030D-6E8A-4147-A177-3AD203B41FA5}"><a16:colId val="2"/></a:ext></a:extLst></a:gridCol>` +
	`</a:tblGrid>` +
	`<a:tr h="168019"><a:tc gridSpan="2"><a:txBody><a:bodyPr/><a:lstStyle/><a:p><a:pPr/><a:r><a:rPr lang="en-US" altLang="zh-CN" sz="1000" dirty="0"><a:latin typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/><a:ea typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/></a:rPr><a:t>HP DL360 Gen9</a:t></a:r><a:r><a:rPr lang="zh-CN" altLang="en-US" sz="1000" dirty="0"><a:latin typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/><a:ea typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/></a:rPr><a:t>参数</a:t></a:r><a:endParaRPr lang="zh-CN" altLang="en-US" sz="1000" dirty="0"><a:latin typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/><a:ea typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/></a:endParaRPr></a:p></a:txBody><a:tcPr/></a:tc><a:tc hMerge="1"><a:txBody><a:bodyPr/><a:p/></a:txBody><a:tcPr/></a:tc><a:extLst><a:ext uri="{0D108BD9-81ED-4DB2-BD59-A6C34878D82A}"><a16:rowId val="1"/></a:ext></a:extLst></a:tr>` +
	`<a:tr h="168019"><a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p><a:pPr algn="ctr"/><a:r><a:rPr lang="zh-CN" altLang="en-US" sz="1000" dirty="0"><a:latin typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/><a:ea typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/></a:rPr><a:t>产品类别</a:t></a:r><a:endParaRPr lang="zh-CN" altLang="en-US" sz="1000" dirty="0"><a:latin typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/><a:ea typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/></a:endParaRPr></a:p></a:txBody><a:tcPr/></a:tc><a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p><a:pPr/><a:r><a:rPr lang="zh-CN" altLang="en-US" sz="1000" dirty="0"><a:latin typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/><a:ea typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/></a:rPr><a:t>机架式</a:t></a:r><a:endParaRPr lang="zh-CN" altLang="en-US" sz="1000" dirty="0"><a:latin typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/><a:ea typeface="微软雅黑" panose="020B0503020204020204" pitchFamily="34" charset="-122"/></a:endParaRPr></a:p></a:txBody><a:tcPr/></a:tc><a:extLst><a:ext uri="{0D108BD9-81ED-4DB2-BD59-A6C34878D82A}"><a16:rowId val="2"/></a:ext></a:extLst></a:tr>` +
	`</a:tbl>`

// realTblXfrm 同一个 graphicFrame 的那枚版面框（slide19.xml 原样，前缀就是 p:）。
const realTblXfrm = `<p:xfrm><a:off x="1514386" y="2349271"/><a:ext cx="3103880" cy="731520"/></p:xfrm>`

func realTable() fx {
	return fx{masterClrMap: realClrMap,
		slides: []fxSlide{{spTree: fxFrame("表格 11", "", fxURITable, realTbl, realTblXfrm)}}}
}

func TestRealTableFragmentResolvesToHandComputedHTML(t *testing.T) {
	f := realTable()
	_, m, v := deckAndSlide(t, f)
	sh := onlyShape(t, m)
	cols := sh.tbl.cols
	// 1233284/3103880 与 1870596/3103880（手算，合计正好 1）。
	wantNum(t, "第一列占比", cols[0], 0.397336237225666)
	wantNum(t, "第二列占比", cols[1], 0.602663762774334)
	if math.Abs(cols[0]+cols[1]-1) > 1e-12 {
		t.Errorf("两列占比之和是 %v，不是 1", cols[0]+cols[1])
	}
	// 版面框四边照文件（EMU 整数往返还原本文件那四个整数，见 wantEMU）。
	html := fxRender(t, f).HTML
	tag := tagOf(t, html, "ws-tbl")
	wantEMU(t, "left", cssNum(t, tag, "left"), 1514386)
	wantEMU(t, "top", cssNum(t, tag, "top"), 2349271)
	wantEMU(t, "width", cssNum(t, tag, "width"), 3103880)
	wantEMU(t, "height", cssNum(t, tag, "height"), 731520)

	tbl := sh.tbl
	if len(tbl.rows) != 2 {
		t.Fatalf("读到 %d 行", len(tbl.rows))
	}
	wantNum(t, "行高", tbl.rows[0].h, 13.22984251968504) // 168019 EMU
	if tbl.rows[0].cells[0].colSpan != 2 || !tbl.rows[0].cells[1].hMerge {
		t.Errorf("第一行的合并没读出来：%+v / %+v", tbl.rows[0].cells[0], tbl.rows[0].cells[1])
	}

	tags := tdTags(t, html)
	// 第一行只画起点格（hMerge 那一格被接管），第二行两格 ⇒ 共 3 枚 <td>。
	if len(tags) != 3 {
		t.Fatalf("<td> 共 %d 枚，期望 3 枚（表头跨两列 + 第二行两格）", len(tags))
	}
	if !strings.Contains(tags[0], `colspan="2"`) {
		t.Errorf("表头那格没有 colspan：\n%s", tags[0])
	}
	// 一格里的两个 run（"HP DL360 Gen9" 与 "参数"）都在，字号是 sz=1000 → 10 磅。
	seg := html[strings.Index(html, `<td colspan="2"`):]
	for _, want := range []string{"HP DL360 Gen9", "参数", "font-size:10pt", "font-family:微软雅黑"} {
		if !strings.Contains(seg, want) {
			t.Errorf("表头那格里没有 %q", want)
		}
	}
	// 双引号会当场截断 style="…" 那个属性，所以带空格/连字符的家族名一律单引号。
	if strings.Contains(html, `font-family:"`) {
		t.Error("字体名用了双引号")
	}
	// 第二行左边那一格写着 pPr algn="ctr"，右边那格没写：只有前者该有 text-align:center。
	// 量的是「含这几个字的那一格」而不是往后取一段固定窗口：窗口大小是我猜的，
	// 页面多一行注释就把判据换掉了，取少了又抓不到。
	if !strings.Contains(cellAround(t, html, "产品类别"), "text-align:center") {
		t.Error("algn=ctr 没落成 text-align:center")
	}
	if strings.Contains(cellAround(t, html, "机架式"), "text-align:center") {
		t.Error("没写 algn 的那格被居中")
	}
	mustWarn(t, v, "1 张表格写着 tableStyleId")
	// 表里的段落不领锚点：docproc 的排除判据里有 a:tbl 那一条，写进来就会与那边错位。
	if strings.Contains(html, "data-anchor") {
		t.Error("表格格子里出现了 s:N.p:M 锚点")
	}
	noDuplicateProps(t, html)
}

// 两枚抄自 slide10.xml 的连接线：竖着的那枚把框写成 cx="1" 再叠 flipH，
// 横着的那枚写成 cy="0" 且带一枚尾箭头。这两种「看着像 0」的框是最容易把整条线判没的形状。
const realCxnVertical = `<p:cxnSp><p:nvCxnSpPr><p:cNvPr id="13" name="直接连接符 28"/><p:cNvCxnSpPr><a:stCxn id="14" idx="2"/></p:cNvCxnSpPr><p:nvPr/></p:nvCxnSpPr><p:spPr><a:xfrm flipH="1"><a:off x="2890084" y="3992104"/><a:ext cx="1" cy="1610360"/></a:xfrm><a:prstGeom prst="line"><a:avLst/></a:prstGeom><a:ln w="28575"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill></a:ln></p:spPr><p:style><a:lnRef idx="1"><a:schemeClr val="accent1"/></a:lnRef><a:fillRef idx="0"><a:schemeClr val="accent1"/></a:fillRef><a:effectRef idx="0"><a:schemeClr val="accent1"/></a:effectRef><a:fontRef idx="minor"><a:schemeClr val="tx1"/></a:fontRef></p:style></p:cxnSp>`

const realCxnHorizontal = `<p:cxnSp><p:nvCxnSpPr><p:cNvPr id="15" name="直接箭头连接符 30"/><p:cNvCxnSpPr/><p:nvPr/></p:nvCxnSpPr><p:spPr><a:xfrm><a:off x="3171389" y="5602464"/><a:ext cx="4883006" cy="0"/></a:xfrm><a:prstGeom prst="straightConnector1"><a:avLst/></a:prstGeom><a:ln w="28575"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:tailEnd type="triangle"/></a:ln></p:spPr><p:style><a:lnRef idx="1"><a:schemeClr val="accent1"/></a:lnRef><a:fillRef idx="0"><a:schemeClr val="accent1"/></a:fillRef><a:effectRef idx="0"><a:schemeClr val="accent1"/></a:effectRef><a:fontRef idx="minor"><a:schemeClr val="tx1"/></a:fontRef></p:style></p:cxnSp>`

func realCxn(sp string) fx {
	return fx{masterClrMap: realClrMap, slides: []fxSlide{{spTree: sp}}}
}

func TestRealConnectorsAreOneLineNotABox(t *testing.T) {
	t.Run("竖线：cx=1 加 flipH", func(t *testing.T) {
		f := realCxn(realCxnVertical)
		_, m, v := deckAndSlide(t, f)
		sh := onlyShape(t, m)
		if sh.kind != "line" {
			t.Fatalf("kind=%q，期望 line", sh.kind)
		}
		html := fxRender(t, f).HTML
		tag := tagOf(t, html, "ws-sh ws-sh-line")
		// 文件的框是外接框，线走对角：flipH 把起点搬到框的右边。
		wantEMU(t, "left", cssNum(t, tag, "left"), 2890084+1)
		wantNum(t, "长度", cssNum(t, tag, "width"), 126.8)
		// 那一枚 cx="1" EMU（＝0.0000787 磅）让这根「竖线」不是数学上的 90 度：
		// 差 3.6e-5 度。判据盯的是它落在 90 那一侧（flipH 起了作用），不是它正好等于 90。
		ang := rotateDeg(t, tag)
		if math.Abs(ang-90) > 1e-3 || ang < 90 {
			t.Errorf("角度=%v，期望略大于 90（flipH 后的那一侧）", ang)
		}
		wantNum(t, "线宽", cssNum(t, tag, "height"), 2.25) // 28575 EMU
		// 线的粗细要把那一横半磅压回位置：top = y − 线宽/2，否则 2.25 磅的线会整体下移 1.125 磅。
		wantNum(t, "top", cssNum(t, tag, "top"), 314.3388976377953-2.25/2)
		if !strings.Contains(tag, "background:#000000") {
			t.Errorf("tx1 没解成黑：%s", tag)
		}
		// 描边是那一根线本身，绝不能再套一个边框盒子（border 在 line 这一支整条不写）。
		if hasCSS(tag, "border") {
			t.Errorf("连接线被画成了带边框的盒子：%s", tag)
		}
		mustNotWarn(t, v, "都没写出版面框")
	})
	t.Run("横线：cy=0 且带尾箭头", func(t *testing.T) {
		f := realCxn(realCxnHorizontal)
		_, m, v := deckAndSlide(t, f)
		sh := onlyShape(t, m)
		if sh.kind != "line" {
			t.Fatalf("cy=0 的框被判成 kind=%q——那一枚框是合法尺寸（cx>0），不该整枚丢掉", sh.kind)
		}
		tag := tagOf(t, fxRender(t, f).HTML, "ws-sh ws-sh-line")
		wantEMU(t, "left", cssNum(t, tag, "left"), 3171389)
		wantNum(t, "长度", cssNum(t, tag, "width"), 384.4886614173228)
		wantNum(t, "角度", rotateDeg(t, tag), 0)
		// 箭头不画，但必须点名：方向在这一族里是文件写的信息，画不出来≠没有。
		mustWarn(t, v, "处描边写着箭头")
	})
	t.Run("对照：没有箭头的描边不记这一笔", func(t *testing.T) {
		f := realCxn(realCxnVertical)
		mustNotWarn(t, fxRender(t, f), "处描边写着箭头")
	})
}

func TestCxnSpIsOneDiagonalNotTwoEdges(t *testing.T) {
	// 合成一份外接框 200×100 的对角线：长度 hypot＝223.6068，角度 atan2(100,200)＝26.565051。
	// 摆一个矩形去当「一条线」会凭空多出一笔，而这一根正是 PowerPoint 画的那一根。
	line := func(box string) string {
		return fxCxn("连接符", box+fxGeom("line", "")+fxLn(1, fxScheme("accent2")))
	}
	tagFor := func(box string) string {
		return tagOf(t, fxRender(t, fx{slides: []fxSlide{{spTree: line(box)}}}).HTML, "ws-sh ws-sh-line")
	}
	diag := tagFor(fxBoxR(100, 50, 200, 100, 0, false, false))
	wantNum(t, "长度", cssNum(t, diag, "width"), 223.60679774997897)
	wantNum(t, "角度", rotateDeg(t, diag), 26.56505117707799)
	wantNum(t, "top", cssNum(t, diag, "top"), 49.5) // 50 − 1pt 线宽的一半
	if !strings.Contains(diag, "transform-origin:0 50%") {
		t.Error("旋转原点不在左端中点：整根线会绕中心偏出去")
	}
	// flipH/flipV 搬的是起点与角度，不是长度：镜像之后线还是那么长。
	flipped := tagOf(t, fxRender(t, fx{slides: []fxSlide{{spTree: line(
		fxBoxR(100, 50, 200, 100, 0, true, false))}}}).HTML, "ws-sh ws-sh-line")
	wantNum(t, "flipH 后 left", cssNum(t, flipped, "left"), 300)
	wantNum(t, "flipH 后角度", rotateDeg(t, flipped), 153.43494882292202)
	vflipped := tagOf(t, fxRender(t, fx{slides: []fxSlide{{spTree: line(
		fxBoxR(100, 50, 200, 100, 0, false, true))}}}).HTML, "ws-sh ws-sh-line")
	wantNum(t, "flipV 后 top", cssNum(t, vflipped, "top"), 149.5) // 50+100−0.5
	wantNum(t, "flipV 后角度", rotateDeg(t, vflipped), -26.56505117707799)

	// 老文件的连接线把自己写成矩形轮廓：cxnSp + rect 仍然只画那一根线。
	old := tagOf(t, fxRender(t, fx{slides: []fxSlide{{spTree: fxCxn("连接符",
		fxBox(100, 50, 200, 100)+fxGeom("rect", ""))}}}).HTML, "ws-sh ws-sh-line")
	wantNum(t, "老文件角度", rotateDeg(t, old), 26.56505117707799)
}

// ── 整页：同一枚 style 串里不许出现第二个同名属性 ─────────────────────

func TestNoDuplicatePropsAcrossObjectShapes(t *testing.T) {
	// 形状框的 width/height 与表格/图片各自那一份是同一个坑（本轮就踩过一次：
	// tableHTML 又写了一遍宽高）。这一条把整个混编页兜住，而不只兜那两支。
	f := fx{
		media: map[string][]byte{"ppt/media/image1.png": fxPNG},
		slides: []fxSlide{{spTree: fxPic("图片", fxBox(10, 10, 100, 50), fxBlip("embed", "rId2")+fxSrcRect(10000, 0, 0, 0)) +
			fxFrame("表格", "", fxURITable,
				fxTbl("", []int64{1270000, 1270000}, fxRow(20,
					fxTc(`gridSpan="2"`, `anchor="ctr"`, "", fxP("", "", fxRun("甲", ""))))),
				fxFrameBox(200, 10, 300, 100)) +
			fxFrame("图表", "", fxURIChart, "", fxFrameBox(20, 200, 100, 60)) +
			fxCxn("连接符", fxBoxR(300, 200, 100, 50, 30, false, false)+fxGeom("line", "")+
				fxLn(1.5, fxScheme("accent1"))),
		}},
	}
	v := fxRender(t, f)
	for _, want := range []string{"ws-sh-pic", "ws-tbl", "ws-hole", "ws-sh-line"} {
		if !strings.Contains(v.HTML, want) {
			t.Fatalf("混编页里少了 %s 这一型：\n%s", want, v.HTML)
		}
	}
	noDuplicateProps(t, v.HTML)
}

// ── 直线连接符的 a:xfrm@rot：端点必须按参考那「先翻转后旋转」的一式算 ────

// TestLineEndpointUsesXfrmRotLikeReference 钉住 lineHTML 把 rot 并进角度与起点。
//
// 期望值出自**参考实现自己的那一式**（roe-desktop/crates/slint-shell/src/geom.rs:141
// line_endpoints；:140 那句注释「先翻转后旋转（与后端渲染一致）」就是次序的裁定），
// 由 scratch/pptxrot/geom_oracle.py 逐行转写后现算，不是照 ECMA-376 叙述的另一版。
//
// 病是怎么来的：frame.rot 在 model.go:54 解析（度的 60000 分之一），矩形那一支经
// rotateCSS（html.go:96）落到了页面上，而线那一支只按外接框对角取 atan2，rot 一个字没读
// ⇒ 同一枚字段两处出口一处生效一处失踪：文件转了 30°，页面上那根线还是原角度，
// 而且没有一条警告会说它没转（tally 只记画不出的轮廓，不记转没转）。
func TestLineEndpointUsesXfrmRotLikeReference(t *testing.T) {
	tagFor := func(rot float64, fh, fv bool) string {
		return tagOf(t, fxRender(t, fx{slides: []fxSlide{{spTree: fxCxn("连接符",
			fxBoxR(100, 50, 200, 100, rot, fh, fv)+fxGeom("line", "")+
				fxLn(1, fxScheme("accent2")))}}}).HTML, "ws-sh ws-sh-line")
	}
	// 长度与 rot、flip 都无关：旋转与镜像都是保距变换，三个角度量的必须是同一根。
	const diag = 223.60679774997897

	t.Run("对照：rot=0 仍是外接框对角", func(t *testing.T) {
		tag := tagFor(0, false, false)
		wantNum(t, "left", cssNum(t, tag, "left"), 100)
		wantNum(t, "top", cssNum(t, tag, "top"), 49.5)
		wantNum(t, "长度", cssNum(t, tag, "width"), diag)
		wantNum(t, "角度", rotateDeg(t, tag), 26.565051177077990)
	})

	t.Run("rot=30：角度加上去且起点绕自身中心转", func(t *testing.T) {
		tag := tagFor(30, false, false)
		// 夹具退化守卫：rot 没进版面框时 left 会退回对照那一格的 100，
		// 那四条判据就变成「和自己的旧行为比」——先钉死它真转了。
		if math.Abs(cssNum(t, tag, "left")-100) < 1e-9 {
			t.Fatalf("起点没动（left 仍为 100）：夹具的 rot 没解析进来，这一格白写")
		}
		wantNum(t, "left", cssNum(t, tag, "left"), 138.397459621556123)
		wantNum(t, "top", cssNum(t, tag, "top"), 6.198729810778069)
		wantNum(t, "长度", cssNum(t, tag, "width"), diag)
		wantNum(t, "角度", rotateDeg(t, tag), 56.565051177077983)
	})

	t.Run("rot=90：竖过来", func(t *testing.T) {
		tag := tagFor(90, false, false)
		wantNum(t, "left", cssNum(t, tag, "left"), 250)
		wantNum(t, "top", cssNum(t, tag, "top"), -0.5)
		wantNum(t, "长度", cssNum(t, tag, "width"), diag)
		wantNum(t, "角度", rotateDeg(t, tag), 116.565051177077990)
	})

	// 次序是这一族的承重墙：换序（先旋转后翻转）后 left 与角度各差出去一大截
	// （261.602540378443905 / 123.434948822922038，同一份 oracle 的 ORDER-SWAPPED 段），
	// 所以这一格量的确实是次序，而不是只看长度。不带 flip 时两式同值（oracle 里
	// rot30 noflip 那两行 left 相同）⇒ 只有 rot 叠 flip 才分得开，夹具必须两样都写。
	t.Run("rot=30 且 flipH：先翻转再旋转", func(t *testing.T) {
		tag := tagFor(30, true, false)
		wantNum(t, "left", cssNum(t, tag, "left"), 311.602540378443905)
		wantNum(t, "top", cssNum(t, tag, "top"), 106.198729810778062)
		wantNum(t, "长度", cssNum(t, tag, "width"), diag)
		wantNum(t, "角度", rotateDeg(t, tag), -176.565051177078004)
	})

	t.Run("rot=-45 且 flipV", func(t *testing.T) {
		tag := tagFor(-45, false, true)
		wantNum(t, "left", cssNum(t, tag, "left"), 164.644660940672622)
		wantNum(t, "top", cssNum(t, tag, "top"), 205.566017177982133)
		wantNum(t, "长度", cssNum(t, tag, "width"), diag)
		wantNum(t, "角度", rotateDeg(t, tag), -71.565051177077990)
	})
}

// ── rot 这一枚字段在每一支出口上都要生效 ────────────────────────────

// TestRotAppliesToEveryDrawnKind 钉住图片、表格与占位框也吃到 a:xfrm@rot。
//
// 病与直线那一格同源，只是更隐蔽：rot 由 model.go:54 解析、由 rotateCSS（html.go:160）落成
// CSS，而那一行**住在 kind 那个 switch 之后**——pic／table／hole 三支在 switch 里就 return 了，
// 永远走不到它。真稿子的依据（scratch/pptxrot/rot_owner.py 现量）：12 枚 rot≠0 里
// 3 枚是 p:pic（slide8 90°、slide14 10.693°、slide15 130.8°），9 枚是 p:sp 的预设轮廓。
// 所以这不是假想形状：那份稿子里三张转过的图，页面上一直是横平竖直的。
func TestRotAppliesToEveryDrawnKind(t *testing.T) {
	// 图框那一族的版面框住在 p:graphicFrame 同级（写的是 <p:xfrm>，见 fxFrameBox 那条注释）。
	frameBox := func(rotDeg int) string {
		return fmt.Sprintf(`<p:xfrm rot="%d"><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></p:xfrm>`,
			rotDeg*60000, fxEmu(60), fxEmu(40), fxEmu(300), fxEmu(150))
	}
	cases := []struct {
		name, spTree, class string
		media               map[string][]byte
	}{
		{"图片", fxPic("图片 1",
			fxBoxR(40, 20, 100, 50, 90, false, false)+fxGeom("rect", ""),
			fxBlip("embed", "rId2")+fxSrcRect(0, 0, 0, 0)+fxStretch(),
		), "ws-sh ws-sh-pic", map[string][]byte{"ppt/media/image1.png": fxPNG}},
		{"表格", fxFrame("表格", "", fxURITable,
			fxTbl("", []int64{1270000}, fxRow(20, fxTc("", "", "", fxP("", "", fxRun("甲", ""))))),
			frameBox(90)), "ws-tbl", nil},
		{"画不出的占位框", fxFrame("图框", "", fxURIChart, `<a:hlinkClick r:id=""/>`,
			frameBox(90)), "ws-hole", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := fx{media: c.media, slides: []fxSlide{{spTree: c.spTree}}}
			tag := tagOf(t, fxRender(t, f).HTML, c.class)
			if !hasCSS(tag, "transform") {
				t.Fatalf("%s 的标签里根本没有 transform：rot 又被那一支提前 return 绕过了\n%s", c.name, tag)
			}
			if got := rotateDeg(t, tag); got != 90 {
				t.Errorf("%s 的角度 = %v，期望 90", c.name, got)
			}
			// 对照：rot 不写时不该凭空多出一条 transform（恒有 transform 会让上面两条恒真）。
			flat := fx{media: c.media, slides: []fxSlide{{spTree: strings.Replace(c.spTree,
				fmt.Sprintf(` rot="%d"`, 90*60000), "", 1)}}}
			if hasCSS(tagOf(t, fxRender(t, flat).HTML, c.class), "transform") {
				t.Errorf("去掉 rot 之后仍写着 transform：那一条不是从 rot 来的")
			}
		})
	}
}

// TestLineRotNotAppliedTwice 钉住直线只有一份旋转。
//
// 端点算式（lineHTML）已经把 rot 乘进去了，所以那支的 style 里再出现一条 rotate() 就是转两遍；
// 而上一格刚把 transform 提到 kind 那个 switch **之前**——直线那一支现在也路过它了。
// 两处的数还各不相同（一次 90 的偏差在这里是「角度 180、起点回原位」），单看页面不容易发现。
func TestLineRotNotAppliedTwice(t *testing.T) {
	tag := tagOf(t, fxRender(t, fx{slides: []fxSlide{{spTree: fxCxn("连接符",
		fxBoxR(100, 50, 200, 100, 30, false, false)+fxGeom("line", "")+
			fxLn(1, fxScheme("accent2")))}}}).HTML, "ws-sh ws-sh-line")
	if n := strings.Count(tag, "rotate("); n != 1 {
		t.Errorf("一条线里有 %d 枚 rotate(（期望 1 枚：rot 在端点里，不在 CSS 里）\n%s", n, tag)
	}
	wantNum(t, "角度", rotateDeg(t, tag), 56.565051177077983)
}

// TestFlipOrderMatchesReferenceCSS 钉住翻转那两枚落在 CSS 里的**写法与次序**。
//
// 为什么次序是判据而不是风格：CSS 的 transform 列表按「右起先作用」乘，
// 于是 `rotate(θ) scaleX(-1)` 是 R·F（先翻再转），而 `scaleX(-1) rotate(θ)` 是 F·R（先转再翻）——
// 两式对同一枚翻转过又转过的形状给出**不同**的落点。参考那侧同样把次序写成一次：
// roe-desktop/crates/slint-shell/src/geom.rs:141 的 pt() 先乘符号再乘旋转矩阵，
// :140 的注释「先翻转后旋转（与后端渲染一致）」点的就是这一条。
// 四支出口（带正文的轮廓／图片／表格／占位框）都验一遍：这一族曾经只有第一支吃得到。
func TestFlipOrderMatchesReferenceCSS(t *testing.T) {
	// 30 度 + 左右翻 + 上下翻：三样都在一条 style 串里才看得出次序。
	const want = "transform:rotate(30deg) scaleX(-1) scaleY(-1)"
	boxR30 := fxBoxR(100, 50, 200, 100, 30, true, true)
	frameR30 := fmt.Sprintf(`<p:xfrm rot="%d" flipH="1" flipV="1"><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></p:xfrm>`,
		30*60000, fxEmu(60), fxEmu(40), fxEmu(300), fxEmu(150))
	cases := []struct{ name, spTree, class string }{
		{"带正文的那一支", fxShape("", boxR30+fxGeom("rect", ""), "", fxText("", "正文")), "ws-sh ws-sh-text"},
		{"图片", fxPic("图片 1", boxR30+fxGeom("rect", ""),
			fxBlip("embed", "rId2")+fxStretch()), "ws-sh ws-sh-pic"},
		{"表格", fxFrame("表格", "", fxURITable,
			fxTbl("", []int64{1270000}, fxRow(20, fxTc("", "", "", fxP("", "", fxRun("甲", ""))))),
			frameR30), "ws-tbl"},
		{"画不出的占位框", fxFrame("图框", "", fxURIChart, `<a:hlinkClick r:id=""/>`, frameR30), "ws-hole"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := fx{media: map[string][]byte{"ppt/media/image1.png": fxPNG},
				slides: []fxSlide{{spTree: c.spTree}}}
			tag := tagOf(t, fxRender(t, f).HTML, c.class)
			if !strings.Contains(tag, want) {
				t.Errorf("%s 的 transform 不是那一条次序\n期望含: %s\n标签: %s", c.name, want, tag)
			}
			// 反向：换序写出来的那一串一模一样的三个数都不许出现（浏览器按 F·R 乘，落点不同）。
			if strings.Contains(tag, "scaleX(-1) rotate(30deg)") {
				t.Errorf("%s 写成了先转后翻（F·R）：%s", c.name, tag)
			}
		})
	}
}
