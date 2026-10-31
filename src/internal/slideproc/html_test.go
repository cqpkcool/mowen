// 出口层：预览页上「画出来的那一版」必须与 docproc 读到的那一版同源。
//
// 分工写在 slideproc.go 顶部：docproc 管「这一段写着什么」，这一包管它穿什么衣服、
// 在画布的哪个位置、多大。两边的段落记法（s:张号.p:段号）一旦分叉，用户在预览里抄下那枚锚点
// 交给 docproc 的定点改写，打到的就是另一段，而两边都会报告成功。
//
// 所以这一本的判据全是**跨包**的：期望值不从本包自己的读数里回填，
// 要么拿 docproc 那条读取现算，要么去 wordproc 的源码里问那两条字节闸——
// 拿本包的输出去钉本包的输出，改坏了也照样全绿。
package slideproc

import (
	"html"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	docspi "github.com/mowen/mowen-go/src/internal/docproc/spi"

	"github.com/mowen/mowen-go/src/internal/docproc"
)

// ── 把两边都摊成「锚点 → 这段文字」 ──────────────────────────────────

// buSpanRe 预览页上那一枚项目符号。docproc 侧把它写成 Markdown 的 "- "，
// 两边都不该把它算进段落文字里，所以取文字前先整枚摘掉。
var buSpanRe = regexp.MustCompile(`<span class="ws-bu"[^>]*>[^<]*</span>`)

var tagRe = regexp.MustCompile(`<[^>]*>`)

// plainText 去掉标签与实体，只留看得见的字。
func plainText(s string) string {
	return strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(
		buSpanRe.ReplaceAllString(s, ""), "")))
}

// previewAnchors 预览页上的 锚点 → 段落文字，按文档顺序收。
//
// 只认带 data-anchor 的那几段：装饰与表格格子那两段本来就没号，
// 它们的号在不在由下面的用例单独判。
func previewAnchors(t *testing.T, h string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for rest := h; ; {
		i := strings.Index(rest, `data-anchor="`)
		if i < 0 {
			return out
		}
		rest = rest[i+len(`data-anchor="`):]
		e := strings.Index(rest, `"`)
		if e < 0 {
			t.Fatalf("data-anchor 的引号没收尾：%s", h)
		}
		anchor := rest[:e]
		rest = rest[e+1:]
		// 锚点后面还写着这一枚 <p> 的其余属性（style 就在其后），必须先把这个开标签收尾：
		// 直接从属性串里取文字，plainText 只删得掉带 < 的标签，留下的就是
		// `style="font-size:44pt">第一张标题` ——每条锚点都「分叉」，而页面上一个字都没错。
		gt := strings.Index(rest, ">")
		if gt < 0 {
			t.Fatalf("锚点 %s 所在的开标签没有收尾：%s", anchor, h)
		}
		rest = rest[gt+1:]
		end := strings.Index(rest, `</p>`)
		if end < 0 {
			t.Fatalf("锚点 %s 之后找不到 </p>：%s", anchor, h)
		}
		if _, has := out[anchor]; has {
			t.Errorf("锚点 %s 在页面上出现了第二遍：一张幻灯片的段号必须唯一", anchor)
		}
		out[anchor] = plainText(rest[:end])
		rest = rest[end:]
	}
}

// markdownAnchors docproc 那份 Markdown 上的 锚点 → 段落文字。
//
// 锚点是块前缀的 HTML 注释（<!--s:1.p:2-->），后面跟着那一块的正文：标题那一节写 "### …"，
// 正文列表项写 "- …"，缩进层级前置空格。那三样都是 Markdown 的记号而不是文件里的字，
// 所以逐条削掉再比。
func markdownAnchors(md string) map[string]string {
	out := map[string]string{}
	for _, ln := range strings.Split(md, "\n") {
		if !strings.HasPrefix(ln, `<!--s:`) {
			continue
		}
		e := strings.Index(ln, `-->`)
		if e < 0 {
			continue
		}
		body := strings.TrimSpace(ln[e+len(`-->`):])
		body = strings.TrimSpace(strings.TrimPrefix(body, "###"))
		if m := strings.TrimSpace(body); strings.HasPrefix(m, "-") || strings.HasPrefix(m, "*") {
			body = strings.TrimSpace(m[1:])
		}
		out[ln[len(`<!--`):e]] = plainText(body)
	}
	return out
}

// anchorFx 一份「两边的数都齐」的稿子：两张幻灯片、标题与正文占位符、一枚多 run 段落、
// 一张带段落文字的表格、一段住在 a:extLst 里的段落，外加版式与母版上各一枚带字的装饰。
//
// 后面三样是承重的：它们**只在 docproc 那一侧的排除清单里**存在过，
// 预览这边只要跟着数了号，前面每一段的锚点就全体错位一格——而两边都不会报错。
func anchorFx() fx {
	cell := func(text string) string {
		return fxTc("", "", "", fxP("", "", fxRun(text, "")))
	}
	tbl := fxFrame("表格 1", "", fxURITable,
		fxTbl("", []int64{1270000, 1270000},
			fxRow(20, cell("表格甲"), cell("表格乙"))),
		fxFrameBox(60, 300, 300, 60))
	// 住在 extLst 里的一段：真文件有这一型（presetText 的清理与兼容那几族都往那儿塞）。
	withExt := fxShapeNv("9", "带扩展的框", "", fxBox(60, 380, 300, 40), "",
		`<p:txBody><a:bodyPr/><a:lstStyle/>`+fxP("", "", fxRun("第四段", ""))+
			`<a:extLst><a:ext uri="{9D8B030D-6E8A-4147-A177-3AD203B41FA5}">`+
			fxP("", "", fxRun("扩展里的一段", ""))+`</a:ext></a:extLst></p:txBody>`)

	f := fx{
		masterClrMap: realClrMap,
		masterTx:     fxTxStyles(4400, 1800, 1200),
		// 装饰（非占位符）来自版式与母版：预览每页都画它们，docproc 根本不读那两层。
		masterSpTree: fxShape("", fxBox(60, 20, 300, 20), "", fxP("", "", fxRun("母版装饰的字", ""))),
		layoutSpTree: fxShape("", fxBox(60, 460, 300, 20), "", fxP("", "", fxRun("版式装饰的字", ""))),
		slides: []fxSlide{
			{spTree: fxShape("title", fxBox(60, 40, 800, 90), "", fxP("", "", fxRun("第一张标题", ""))) +
				fxShape("body", fxBox(60, 140, 800, 120), "",
					fxP("", "", fxRun("前半", "")+fxRun("后半", ""))+
						fxP("", "", fxRun("第二段", "")))+
				tbl + withExt},
			{spTree: fxShape("body", fxBox(60, 140, 800, 120), "", fxP("", "", fxRun("第二张的一段", "")))},
		},
	}
	return f
}

// TestRenderedRefsMatchDocprocAnchors 两边的锚点必须是同一套：号相同、那段文字也相同。
//
// 这一条抓的是本族最静默的一种错：预览跟着数了表格或 extLst 里的段落，
// 于是页面上的 s:1.p:4 其实是文件里的第五段。用户在预览里看到的文字没错，
// 抄下锚点交给 docproc 改写时打中的却是另一段，而两边都报告成功。
func TestRenderedRefsMatchDocprocAnchors(t *testing.T) {
	f := anchorFx()
	path := f.build(t)

	viewed, err := Render(path, Options{})
	if err != nil {
		t.Fatalf("渲染失败：%v", err)
	}
	res, err := docproc.Default().Read(path, docspi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatalf("docproc 读取失败：%v", err)
	}
	got := previewAnchors(t, viewed.HTML)
	want := markdownAnchors(res.Markdown)

	if len(want) == 0 {
		t.Fatalf("docproc 那份 Markdown 里一枚锚点都没有：Anchors 没生效，两条集合的比较就成了恒真")
	}
	for anchor, text := range want {
		g, has := got[anchor]
		if !has {
			t.Errorf("docproc 的 %s（%q）在预览上没有对应锚点", anchor, text)
			continue
		}
		if g != text {
			t.Errorf("%s 的文字分叉：预览 %q，docproc %q", anchor, g, text)
		}
	}
	for anchor, text := range got {
		if w, has := want[anchor]; !has {
			t.Errorf("预览的 %s（%q）在 docproc 那边根本没有：号发多了或发错了地方", anchor, text)
		} else if w != text {
			t.Errorf("%s 的文字分叉：预览 %q，docproc %q", anchor, text, w)
		}
	}

	// 号必须是每段连续的前缀：缺号意味着某一段整段没进锚点体系，
	// 而那正是「后面每一段都错位一格」的形状。
	for _, no := range []int{1, 2} {
		var nums []int
		for anchor := range got {
			if !strings.HasPrefix(anchor, "s:"+strconv.Itoa(no)+".p:") {
				continue
			}
			n, err := strconv.Atoi(strings.TrimPrefix(anchor, "s:"+strconv.Itoa(no)+".p:"))
			if err != nil {
				t.Fatalf("锚点 %q 的段号读不成数", anchor)
			}
			nums = append(nums, n)
		}
		for _, n := range nums {
			if _, has := got["s:"+strconv.Itoa(no)+".p:"+strconv.Itoa(n-1)]; n > 1 && !has {
				t.Errorf("第 %d 张缺 s:%d.p:%d：号断了，其后的锚点全体与 docproc 错位", no, no, n-1)
			}
		}
	}
	// 这一份夹具该有几段：第一张 4 段（标题 + 两 run 那段 + 第二段 + 带扩展框里那段），第二张 1 段。
	// 表格那两格与 extLst 里那段都不在其中——数错了就是上面那两条分叉之一，这里再钉一次总数。
	if len(got) != 5 {
		t.Errorf("预览上有 %d 枚锚点，期望 5：%v", len(got), got)
	}
}

// TestTableAndDecorationParasCarryNoAnchors 表格格子与装饰段落整族不进锚点体系，
// 而 a:extLst 里那一段连画都不画。
//
// 上面那条判据比的是「两边一致」，这一条比的是「预览这边没有」——
// 万一 docproc 哪天也开始给格子发号，那一条会跟着一起错、照样全绿，而这一条会红。
//
// 那两样分两批写，因为它们在页面上的形状不同：格子与装饰**画得出字**、只是不领号；
// extLst 那一段是附加数据，PowerPoint 不当正文渲染，所以我们连字都不发。
// 把后者混进前者的清单，判据会在「找不到那几枚字」上先 Fatal——那是空转，不是通过。
func TestTableAndDecorationParasCarryNoAnchors(t *testing.T) {
	h := fxRender(t, anchorFx()).HTML
	for _, needle := range []string{"表格甲", "表格乙", "母版装饰的字", "版式装饰的字"} {
		i := strings.Index(h, needle)
		if i < 0 {
			t.Fatalf("页面上找不到 %q：夹具那一型的形状变了，这条判据就空转了", needle)
		}
		// 往前看到它所属的 <p，往后看到 </p>：这一段自己不带 data-anchor 才算数。
		a := strings.LastIndex(h[:i], `<p class="ws-p"`)
		if a < 0 {
			t.Fatalf("%q 之前找不到段落元素", needle)
		}
		e := strings.Index(h[i:], `</p>`)
		if e < 0 {
			t.Fatalf("%q 之后找不到 </p>", needle)
		}
		seg := h[a : i+e]
		if strings.Contains(seg, "data-anchor=") {
			t.Errorf("%q 那一段领了锚点：%s", needle, seg)
		}
	}
	if strings.Contains(h, "扩展里的一段") {
		t.Error("a:extLst 里那段被当成正文画了出来：它不领号，也不该出现在画布上")
	}
	// 反向对照：同页上写着 s:1.p:1 的那一段确实带号——少了这一条，上面就成了「整页都没号」。
	if !strings.Contains(h, `data-anchor="s:1.p:1"`) {
		t.Error("这一页一枚锚点都没有，那上一条判据是恒真的")
	}
}

// ── mc:Fallback：同一句话的第二份，既不画也不占号 ────────────────────

// fxAlternate 一份 Choice/Fallback 对。与 docproc 那侧的 pptxAlternate 同形：
// 那边判「读取侧不重复计数」，这一边判「画出来的只有 Choice 那一份」。
// 两条各判一侧，是因为这一族的错法不同——那边数错会让锚点整体错位，这边画错会让一句话出现两遍。
func fxAlternate(choice, fallback string) string {
	return `<mc:AlternateContent xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006">` +
		`<mc:Choice Requires="p14">` + choice + `</mc:Choice>` +
		`<mc:Fallback>` + fallback + `</mc:Fallback></mc:AlternateContent>`
}

// TestFallbackCopyIsNeitherDrawnNorNumbered 回退那一份是「读不懂新特性的旧程序」看的副本，
// 放映时 PowerPoint 画的是 Choice，所以我们既不能把它画第二遍，也不能让它占一个号。
//
// 两样分开判：只画一遍而号给了它，用户在预览上抄到的 s:1.p:2 会指向放映时根本不存在的那一段；
// 只把号让开而两份都画，画面上就是一句话重影。
func TestFallbackCopyIsNeitherDrawnNorNumbered(t *testing.T) {
	f := fx{
		masterClrMap: realClrMap,
		masterTx:     fxTxStyles(4400, 1800, 1200),
		slides: []fxSlide{{spTree: fxShape("body", fxBox(60, 140, 800, 200), "",
			fxAlternate(fxP("", "", fxRun("放映时画的那一份", "")),
				fxP("", "", fxRun("旧程序里的那一份", "")))+
				fxP("", "", fxRun("后面那段", "")))}},
	}
	v := fxRender(t, f)
	if !strings.Contains(v.HTML, "放映时画的那一份") {
		t.Fatalf("Choice 那一份根本没被画出来：后面两条判据都在空转\n%s", v.HTML)
	}
	if strings.Contains(v.HTML, "旧程序里的那一份") {
		t.Errorf("Fallback 的副本被画成了第二遍：%s", v.HTML)
	}
	got := previewAnchors(t, v.HTML)
	if len(got) != 2 {
		t.Fatalf("页面上有 %d 枚锚点，期望 2（副本不领号）：%v", len(got), got)
	}
	if got["s:1.p:2"] != "后面那段" {
		t.Errorf("副本把号占掉了：s:1.p:2 是 %q，期望 后面那段（%v）", got["s:1.p:2"], got)
	}
}

// ── 图片字节闸：两端同值 ─────────────────────────────────────────────

// wordprocGatePath 那两条闸的源码位置。本包读不到它的包私有常量，所以围栏读的是**那一段源码**：
// 值改一边、另一边没跟着改时，这里红，而不是等两份预览各自悄悄换成一套口径。
const wordprocGatePath = "../wordproc/impl/docx_html.go"

// wordprocGateRe 读的是那两条常量**声明**那一行，而不是使用点：使用点没有值。
// 系数与位移都从串里解出来，因为总量那条写的是 3<<20 而不是 1 的某次幂——
// 只认 1<<N 的取法读不到它，症状是围栏报「那边没写闸」，而那边一直写着。
var wordprocGateRe = regexp.MustCompile(`maxImageBytes(One|Total)\s*=\s*(\d+)\s*<<\s*(\d+)`)

// TestPicByteGatesMatchWordproc 同一条边界必须只有一个数：图在内联进 HTML 这件事上，
// docx 与 pptx 是同一个产品约束（一次同步响应里塞得下多少字节），不是两种格式各自的写法。
//
// 分叉不报错：一份六十页的稿子在 pptx 侧全放行、docx 侧拦一半，用户看到的是
// 「同一个文档在不同入口里图不一样」，而那正是这两条闸当初要防的事。
func TestPicByteGatesMatchWordproc(t *testing.T) {
	raw, err := os.ReadFile(wordprocGatePath)
	if err != nil {
		t.Fatalf("读不到 %s（那边搬家了就把这条路径一起搬）：%v", wordprocGatePath, err)
	}
	one, total := -1, -1
	for _, m := range wordprocGateRe.FindAllStringSubmatch(string(raw), -1) {
		coef, err := strconv.Atoi(m[2])
		if err != nil {
			t.Fatalf("那边的系数 %q 读不成数：%v", m[2], err)
		}
		shift, err := strconv.Atoi(m[3])
		if err != nil {
			t.Fatalf("那边的位移 %q 读不成数：%v", m[3], err)
		}
		v := coef << shift
		switch m[1] {
		case "One":
			one = v
		case "Total":
			total = v
		}
	}
	if one < 0 || total < 0 {
		t.Fatalf("在那份源码里没读到那两条闸（既不是 x<<N 的写法，或常量改了名）："+
			"确认两边仍是同一件事之后，再回来改这条围栏的取法")
	}
	if maxPicBytesOne != one {
		t.Errorf("单图闸分叉：pptx 侧 %d，docx 侧 %d", maxPicBytesOne, one)
	}
	if maxPicBytesTotal != total {
		t.Errorf("总量闸分叉：pptx 侧 %d，docx 侧 %d", maxPicBytesTotal, total)
	}
	// 再钉一次绝对值：上面那两条只保证「两边一样」，一起改成 8MB 它也照样绿。
	if maxPicBytesOne != 1<<20 || maxPicBytesTotal != 3<<20 {
		t.Errorf("闸的值挪了（%d / %d）：那要连着改 objects.go 顶部那句注释与这一条",
			maxPicBytesOne, maxPicBytesTotal)
	}
}
