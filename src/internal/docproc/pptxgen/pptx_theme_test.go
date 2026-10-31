// pptx_theme_test.go：幻灯片主题的判据。
//
// 两条硬判据各管一头：
//   - **零值主题必须逐字节维持出厂形状**——ppt_write 那枚 LLM 工具每次传的就是零值主题，
//     它产出的文件变了就等于这次升级顺手改了所有跟简历无关的演示文稿。
//   - **读数必须真落到盘上那几枚零件里**——组装对了但没接线，PowerPoint 打开还是黑字白底。
package pptxgen

import (
	"archive/zip"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// modernTheme 一份有代表性的读数：modern 模板的蓝、思源黑体、正文深灰。
func modernTheme() Theme {
	return Theme{Accent: "2563EB", BodyColor: "1F2937", FontLatin: "Noto Sans SC", FontEastAsia: "Noto Sans SC"}
}

// buildTo 落一份 pptx 到临时目录并返回路径。
func buildTo(t *testing.T, slides []Slide, th Theme) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "out.pptx")
	if err := Build(path, slides, "测试", th); err != nil {
		t.Fatalf("Build 失败：%v", err)
	}
	return path
}

// partOf 读出包内一枚零件的字节。
func partOf(t *testing.T, path, name string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("产物不是合法 zip：%v", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	t.Fatalf("包里没有 %s", name)
	return ""
}

var themeFixtures = []Slide{{Title: "工作经历", Blocks: []Block{
	{Kind: KindHeading, Text: "某公司"},
	{Kind: KindBullet, Text: "带一条项目符号"},
	{Kind: KindText, Text: "普通正文"},
}}}

// TestPptxZeroThemeKeepsFactoryBytes 零值主题必须吐出改动前那三处字面量。
//
// 判据不看「函数返回非空」，看的是出厂那三个具体值还在原位：
// 主题这一族最坏的手滑是把缺省写成了某个真实读数（比如把 accent 缺省写成 2563EB），
// 那样 ppt_write 产出的每一份演示文稿都会跟着变蓝，而两条判据都还是绿的。
func TestPptxZeroThemeKeepsFactoryBytes(t *testing.T) {
	slides := []Slide{{Title: "标题", Blocks: []Block{{Kind: KindText, Text: "正文"}}}}
	path := buildTo(t, slides, Theme{})
	theme := partOf(t, path, "ppt/theme/theme1.xml")
	slide := partOf(t, path, "ppt/slides/slide1.xml")
	for _, want := range []string{
		`<a:accent1><a:srgbClr val="4472C4"/></a:accent1>`,
		`<a:majorFont><a:latin typeface="Calibri Light"/><a:ea typeface=""/>`,
		`<a:minorFont><a:latin typeface="Calibri"/><a:ea typeface=""/>`,
	} {
		if !strings.Contains(theme, want) {
			t.Errorf("主题零件里的出厂值被改动了，应有：%s", want)
		}
	}
	for _, want := range []string{
		`<a:latin typeface="Microsoft YaHei"/><a:ea typeface="Microsoft YaHei"/><a:cs typeface="Microsoft YaHei"/>`,
		`<a:solidFill><a:schemeClr val="tx1"/></a:solidFill>`,
	} {
		if !strings.Contains(slide, want) {
			t.Errorf("幻灯片零件里的出厂值被改动了，应有：%s", want)
		}
	}
	if strings.Contains(slide, `name="TitleRule"`) || strings.Contains(slide, "<a:lnB") {
		t.Error("零值主题（没强调色）却画出了标题底线")
	}
}

// TestPptxRunPropertyChildOrder 每一枚 a:rPr 里，填充必须排在字族之前。
//
// 这一条是拿真 PowerPoint 量出来的，不是照抄规范：上一版把 solidFill 写在 latin/ea/cs 后面，
// PowerPoint 既不报「文件需修复」也不出声，只是不认那枚填充——七页幻灯片渲出来整页零枚非灰像素，
// 而当时那批「字符串在不在里面」的判据全绿（子元素都在，只是次序不对）。
// 所以这里按**位置**判：只数出现次数抓不到这一手。
func TestPptxRunPropertyChildOrder(t *testing.T) {
	for _, th := range []Theme{{}, modernTheme()} {
		slide := partOf(t, buildTo(t, themeFixtures, th), "ppt/slides/slide1.xml")
		all := rPrRe.FindAllString(slide, -1)
		if len(all) == 0 {
			t.Fatalf("主题 %+v：一份 rPr 都没找到，判据无从下口", th)
		}
		for i, rPr := range all {
			fi, li := strings.Index(rPr, "<a:solidFill"), strings.Index(rPr, "<a:latin")
			if fi >= 0 && li >= 0 && fi > li {
				t.Errorf("主题 %+v：第 %d 枚 rPr 的填充排在了字族后面，PowerPoint 会静默丢掉颜色：%s", th, i+1, rPr)
			}
		}
	}
}

// TestPptxTitleRuleIsAShape 标题底线是一枚实心矩形，且形状编号互不撞号。
//
// 判据为什么长成这样：上一版用段落底线 a:lnB，次序合规、PowerPoint 也照常打开，
// 但就是**不画**（真机量：整页零枚非灰像素）。换成形状之后，能判的两件事是
// 「这枚形状在不在、色号对不对」与「它有没有压在别的形状上（撞号会让 PowerPoint 报修复）」。
func TestPptxTitleRuleIsAShape(t *testing.T) {
	slide := partOf(t, buildTo(t, themeFixtures, modernTheme()), "ppt/slides/slide1.xml")
	i := strings.Index(slide, `name="TitleRule"`)
	if i < 0 {
		t.Fatal("有强调色却没画标题底线形状")
	}
	tail := slide[i:]
	if !strings.Contains(tail, `<a:solidFill><a:srgbClr val="2563EB"/></a:solidFill>`) {
		t.Errorf("标题底线的色号不是强调色：%s", tail[:min(len(tail), 400)])
	}
	// 底线必须落在标题框下沿与正文框上沿之间，否则要么贴着字要么压住正文。
	off := ruleOffYRe.FindStringSubmatch(tail)
	if off == nil {
		t.Fatalf("读不出底线形状的 y：%s", tail[:min(len(tail), 400)])
	}
	if y, _ := strconv.Atoi(off[1]); y < 1550000 || y > 1749000 {
		t.Errorf("底线画在 y=%d EMU，应在标题框下沿(1550000)与正文框上沿(1750000)之间", y)
	}
	// 撞号：同页两枚形状共用一个 id 时 PowerPoint 报「需要修复」，比不画线更糟。
	ids := cNvPrIDRe.FindAllStringSubmatch(slide, -1)
	seen := map[string]bool{}
	for _, m := range ids {
		if seen[m[1]] {
			t.Errorf("形状编号 %s 在同一页出现了两次", m[1])
		}
		seen[m[1]] = true
	}
	if len(ids) < 4 {
		t.Errorf("这页只有 %d 枚形状（组图形+标题+底线+正文应为 4 枚）", len(ids))
	}
}

// TestPptxZeroThemeHasNoRule 零值主题不画底线形状（ppt_write 那枚工具吃的就是它）。
func TestPptxZeroThemeHasNoRule(t *testing.T) {
	slide := partOf(t, buildTo(t, themeFixtures, Theme{}), "ppt/slides/slide1.xml")
	if strings.Contains(slide, `name="TitleRule"`) {
		t.Error("零值主题（没强调色）却画出了标题底线")
	}
}

var (
	ruleOffYRe = regexp.MustCompile(`name="TitleRule"[\s\S]{0,200}?<a:off x="\d+" y="(\d+)"/>`)
	cNvPrIDRe  = regexp.MustCompile(`<p:cNvPr id="(\d+)"`)
)

// rPrRe 抓一段完整的 a:rPr（含两头标签）。
var rPrRe = regexp.MustCompile(`(?s)<a:rPr .*?</a:rPr>`)

// textRunRe 抓一整枚文本 run（rPr + t），按 <a:t> 的内容定位「这一句是什么颜色」。
var textRunRe = regexp.MustCompile(`(?s)<a:r>(<a:rPr .*?</a:rPr>)<a:t>(.*?)</a:t></a:r>`)

// runColorOf 那一句正文用的字色：srgbClr 的六位号，没给色号时回 "scheme:名字"（缺省那一路）。
func runColorOf(t *testing.T, slide, text string) string {
	t.Helper()
	for _, m := range textRunRe.FindAllStringSubmatch(slide, -1) {
		if xmlUnescape(m[2]) != text {
			continue
		}
		if v := srgbClrRe.FindStringSubmatch(m[1]); v != nil {
			return v[1]
		}
		if v := schemeClrRe.FindStringSubmatch(m[1]); v != nil {
			return "scheme:" + v[1]
		}
		t.Fatalf("%q 这一句的 rPr 里既没有 srgbClr 也没有 schemeClr：%s", text, m[1])
	}
	t.Fatalf("幻灯片里找不到 %q 这一句，夹具与判据对不上", text)
	return ""
}

// xmlUnescape 只解本包写出去的那五枚实体（够对上夹具里那三句中文了）。
func xmlUnescape(s string) string {
	r := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'")
	return r.Replace(s)
}

var (
	srgbClrRe   = regexp.MustCompile(`<a:srgbClr val="([0-9A-Fa-f]{6})"/>`)
	schemeClrRe = regexp.MustCompile(`<a:schemeClr val="([a-z0-9]+)"/>`)
)

// TestPptxThemeLandsInParts 主题的每格读数各应落到它那一枚零件上。
func TestPptxThemeLandsInParts(t *testing.T) {
	th := modernTheme()
	path := buildTo(t, themeFixtures, th)
	theme := partOf(t, path, "ppt/theme/theme1.xml")
	slide := partOf(t, path, "ppt/slides/slide1.xml")

	if !strings.Contains(theme, `<a:accent1><a:srgbClr val="2563EB"/></a:accent1>`) {
		t.Error("强调色没进 clrScheme 的 accent1")
	}
	if !strings.Contains(theme, `<a:majorFont><a:latin typeface="Noto Sans SC"/><a:ea typeface="Noto Sans SC"/>`) {
		t.Error("字族没进 fontScheme 的 majorFont")
	}
	// 次序即判据的一部分：填充在字族之前（见 TestPptxRunPropertyChildOrder 为什么）。
	if !strings.Contains(slide, `<a:rPr lang="zh-CN" altLang="en-US" sz="4000" b="true">`+
		`<a:solidFill><a:srgbClr val="2563EB"/></a:solidFill><a:latin typeface="Noto Sans SC"/>`) {
		t.Error("标题那一段没吃主题字族与强调色（或次序不对）")
	}
	if !strings.Contains(slide, `name="TitleRule"`) {
		t.Error("标题底线没画")
	}
	// 正文吃正文色，不吃强调色——两格走偏一处就是整页同色，那是「保真」的反面。
	// 按「这一段是哪句正文」取段再问颜色，不按整篇的字符串次序取：次序本身刚改过，
	// 拿次序当判据的话这一条会在重构里悄悄变成恒真。
	if got := runColorOf(t, slide, "普通正文"); got != "1F2937" {
		t.Errorf("正文段落的字色读到 %q，期望 1F2937", got)
	}
	if got := runColorOf(t, slide, "带一条项目符号"); got != "1F2937" {
		t.Errorf("项目符号段落的字色读到 %q，期望 1F2937", got)
	}
	if got := runColorOf(t, slide, "某公司"); got != "2563EB" {
		t.Errorf("片内小节标题的字色读到 %q，期望强调色 2563EB", got)
	}
}

// TestPptxHeadingColorFallsBackToBody 片内小节标题：有强调色用强调色，只有正文色时用正文色。
//
// 这一条钉的是「回落方向」：写手在这里很容易写成「永远用 accent」，
// 于是模板只给了正文色时小节标题就成了空色（DrawingML 里空 srgbClr 等于不填）。
//
// 判据按 run 取色，不按整篇找子串：正文两档本来就吃 333333，于是「整篇里找得到这枚色号」
// 恒真——变异扫描里「永远用 accent」那一格就是这样存活的（小节标题空色、正文照旧有色，
// 而幻灯片打开既不报修复也不出声）。
func TestPptxHeadingColorFallsBackToBody(t *testing.T) {
	only := partOf(t, buildTo(t, themeFixtures, Theme{BodyColor: "333333"}), "ppt/slides/slide1.xml")
	if !strings.Contains(only, `sz="2400" b="true"`) {
		t.Fatal("夹具里那一档小节标题（24pt 加粗）没画出来，判据无从下口")
	}
	if got := runColorOf(t, only, "某公司"); got != "333333" {
		t.Errorf("只有正文色时小节标题的字色读到 %q，期望回落到 333333", got)
	}
	if strings.Contains(only, "<a:lnB") || strings.Contains(only, `name="TitleRule"`) {
		t.Error("只有正文色、没有强调色时不该画标题底线")
	}
}

// TestPptxThemedPackageIsReadable 上了主题的产物仍是一个能被读回来的包。
//
// 引用链与三件套是这份文件的合法性地基（包注释那条承重口径 1/2）；
// 主题只动 theme1.xml 与 slide 的字符属性，读侧的核对路径必须照常走得通。
func TestPptxThemedPackageIsReadable(t *testing.T) {
	path := buildTo(t, themeFixtures, modernTheme())
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "ppt/presentation.xml",
		"ppt/slideMasters/slideMaster1.xml", "ppt/slideLayouts/slideLayout1.xml",
		"ppt/theme/theme1.xml", "ppt/slides/slide1.xml"} {
		if !strings.Contains(partOf(t, path, name), "xmlns") {
			t.Errorf("%s 读不出命名空间", name)
		}
	}
	if s := partOf(t, path, "ppt/theme/theme1.xml"); !strings.Contains(s, "<a:fmtScheme") {
		t.Error("fmtScheme 整块没了——PowerPoint 打开会弹「修复」")
	}
}
