package impl

// 链接、图片、表格三类的读侧与出口判据。
//
// 与 docx_layout_test.go 同一条推数规矩：每个期望值都从夹具里那串原始属性手推，
// 算式写在断言旁边。图片字节不手抄——那部分是 encode 出来再解回来对的，
// 抄一份 base64 只会把我的抄写错误一起钉成「期望值」。

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

const relsNS = `http://schemas.openxmlformats.org/package/2006/relationships`

// docxWithRels 装配一份带关系表（必要时带媒体 part）的 docx。
func docxWithRels(t *testing.T, body, relsXML string, media map[string][]byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "in.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"}
	types := `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>`
	for name := range media {
		ext := strings.TrimPrefix(filepath.Ext(name), ".")
		types += `<Default Extension="` + ext + `" ContentType="image/` + ext + `"/>`
	}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			types +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead + `<Relationships xmlns="` + relsNS + `">` +
			`<Relationship Id="rId1" Type="` + relsNS + `/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + "<w:document " + wNS + ` xmlns:wp="urn:wp"` +
			` xmlns:a="urn:a" xmlns:pic="urn:pic" xmlns:mc="urn:mc" xmlns:v="urn:v">` +
			`<w:body>` + body + `</w:body></w:document>`),
	}
	if relsXML != "" {
		parts["word/_rels/document.xml.rels"] = []byte(xmlHead +
			`<Relationships xmlns="` + relsNS + `">` + relsXML + `</Relationships>`)
		order = append(order, "word/_rels/document.xml.rels")
	}
	for name, data := range media {
		parts[name] = data
		order = append(order, name)
	}
	if err := ooxml.Build(file, order, parts); err != nil {
		t.Fatalf("装配夹具失败：%v", err)
	}
	return file
}

// onePixelPNG 一枚真实的 1×1 PNG：字节由编码器现产，不手抄。
func onePixelPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("造夹具图片失败：%v", err)
	}
	return buf.Bytes()
}

// ──── 链接 ────

// TestMeasureHyperlinkTarget 包外目标进 Href，段内书签与坏协议都不进。
func TestMeasureHyperlinkTarget(t *testing.T) {
	body := `<w:p>` +
		`<w:hyperlink r:id="rId5"><w:r><w:t>官网</w:t></w:r></w:hyperlink>` +
		`<w:hyperlink w:anchor="bm1"><w:r><w:t>目录</w:t></w:r></w:hyperlink>` +
		`<w:hyperlink r:id="rId6"><w:r><w:t>坏</w:t></w:r></w:hyperlink>` +
		`<w:hyperlink r:id="rId404"><w:r><w:t>查无</w:t></w:r></w:hyperlink>` +
		`<w:r><w:t>普通</w:t></w:r></w:p>`
	file := docxWithRels(t, body,
		`<Relationship Id="rId5" Type="`+relsNS+`/hyperlink" Target="https://example.com/a?x=1&amp;y=2" TargetMode="External"/>`+
			`<Relationship Id="rId6" Type="`+relsNS+`/hyperlink" Target="javascript:alert(1)" TargetMode="External"/>`, nil)
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	runs := lay.Paras[0].Runs
	if len(runs) != 5 {
		t.Fatalf("run 数应该是 5，实得 %d", len(runs))
	}
	// 关系表里的 &amp; 解出来是 &，Href 要的是解出来的那个。
	if runs[0].Href != "https://example.com/a?x=1&y=2" {
		t.Errorf("包外链接目标读错：%q", runs[0].Href)
	}
	for i, want := range []string{"", "", ""} {
		if runs[i+1].Href != want {
			t.Errorf("第 %d 枚 run 不该有 href，实得 %q", i+1, runs[i+1].Href)
		}
	}
	if !hasNeedle(lay.Warnings, "只写了段内书签") {
		t.Errorf("段内书签那条聚合警告缺席：%+v", lay.Warnings)
	}
	if !hasNeedle(lay.Warnings, "协议不在允许名单") {
		t.Errorf("协议白名单那条聚合警告缺席：%+v", lay.Warnings)
	}
	if !hasNeedle(lay.Warnings, "查不到目标") {
		t.Errorf("关系查无那条聚合警告缺席：%+v", lay.Warnings)
	}
}

// TestRenderHTMLHyperlinkIsAnchor 链接画成 <a>，而 javascript: 那条绝不进 href。
func TestRenderHTMLHyperlinkIsAnchor(t *testing.T) {
	body := `<w:p><w:hyperlink r:id="rId5"><w:r><w:rPr><w:b/></w:rPr><w:t>点我</w:t></w:r></w:hyperlink>` +
		`<w:hyperlink r:id="rId6"><w:r><w:t>注入</w:t></w:r></w:hyperlink></w:p>`
	file := docxWithRels(t, body,
		`<Relationship Id="rId5" Type="`+relsNS+`/hyperlink" Target="mailto:a@b.c" TargetMode="External"/>`+
			`<Relationship Id="rId6" Type="`+relsNS+`/hyperlink" Target="javascript:alert(1)" TargetMode="External"/>`, nil)
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if !strings.Contains(r.HTML,
		`<a href="mailto:a@b.c" target="_blank" rel="noopener noreferrer">`+
			`<span style="font-size:11pt;font-weight:bold">点我</span></a>`) {
		t.Errorf("链接没画成 <a>（或把 run 自己的样式挤掉了）：%s", r.HTML)
	}
	if strings.Contains(r.HTML, "javascript") {
		t.Errorf("文档里的协议名漏进了产出的 HTML：%s", r.HTML)
	}
}

// TestMeasureHyperlinkWithoutExternalMode 目标看着是绝对地址、却没写 TargetMode="External" 的关系不算外链。
//
// 为什么单独立一条：协议白名单本身就能挡掉相对路径，所以「漏判 External」在其余夹具上
// 一条都杀不死——只有这份「地址是 http、模式却说它是包内」的撒谎文件能把它钉住。
// Word 从不这么写，但读侧不能假设输入来自 Word。
func TestMeasureHyperlinkWithoutExternalMode(t *testing.T) {
	body := `<w:p><w:hyperlink r:id="rId7"><w:r><w:t>自称外链</w:t></w:r></w:hyperlink></w:p>`
	file := docxWithRels(t, body,
		`<Relationship Id="rId7" Type="`+relsNS+`/hyperlink" Target="https://example.com/part"/>`, nil)
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if h := lay.Paras[0].Runs[0].Href; h != "" {
		t.Errorf("没写 External 的关系不该进 href，实得 %q", h)
	}
	if !hasNeedle(lay.Warnings, "查不到目标") {
		t.Errorf("这一条归到「关系查不到目标或不是包外」那句警告里，它缺席：%+v", lay.Warnings)
	}
}

// TestRenderHTMLHrefIsEscaped 文档作者写的地址不能提前结束 href 属性。
//
// 这条钉的是白名单之后的第二道边界：白名单判「协议能不能点」，转义判「这段字能不能变成标签」。
// 少一次转义，目标写成 https://x/"><b> 就把 HTML 剪开一道口子——前面那条测试全绿也照样漏。
func TestRenderHTMLHrefIsEscaped(t *testing.T) {
	body := `<w:p><w:hyperlink r:id="rId5"><w:r><w:t>点</w:t></w:r></w:hyperlink></w:p>`
	// 关系表里的 &quot;&gt;&lt; 解出来是 ">< ，正好是能闭合属性、开一枚标签的那三个字符。
	file := docxWithRels(t, body,
		`<Relationship Id="rId5" Type="`+relsNS+`/hyperlink" Target="https://example.com/&quot;&gt;&lt;b&gt;" TargetMode="External"/>`, nil)
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if !strings.Contains(r.HTML, `href="https://example.com/&quot;&gt;&lt;b&gt;"`) {
		t.Errorf("href 里的引号与尖括号没转义：%s", r.HTML)
	}
	if strings.Contains(r.HTML, `example.com/"><`) {
		// 只问「那三个字符是否连着把属性闭合」：`"><` 这三个字符在正常产出里本来就有
		// （rel="noopener noreferrer"><span），拿它当needle 会红在自家写法上。
		t.Errorf("href 里的引号被原样写出，属性已被剪开：%s", r.HTML)
	}
}

// ──── 图片 ────
const drawingBody = `<w:p>` +
	`<w:r><w:t>前</w:t></w:r>` +
	`<w:r><w:drawing><wp:inline><wp:extent cx="914400" cy="457200"/>` +
	`<wp:docPr id="7" name="配图 一"/><a:graphic><a:graphicData>` +
	`<pic:pic><pic:blipFill><a:blip r:embed="rId9"/></pic:blipFill></pic:pic>` +
	`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r>` +
	`<w:r><w:t>后</w:t></w:r></w:p>` +
	`<w:p><w:r><w:drawing><wp:inline><wp:extent cx="1828800" cy="0"/>` +
	`<wp:docPr id="8" name="缺件"/><a:graphic><a:graphicData>` +
	`<pic:pic><pic:blipFill><a:blip r:embed="rId10"/></pic:blipFill></pic:pic>` +
	`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`

// TestMeasureInlineImage 图挂在第几段、插在第几个 run 之前、版面框多大。
func TestMeasureInlineImage(t *testing.T) {
	pngBytes := onePixelPNG(t)
	file := docxWithRels(t, drawingBody,
		`<Relationship Id="rId9" Type="`+relsNS+`/image" Target="media/image1.png"/>`+
			`<Relationship Id="rId10" Type="`+relsNS+`/image" Target="media/gone.png"/>`,
		map[string][]byte{"word/media/image1.png": pngBytes})
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras[0].Images) != 1 {
		t.Fatalf("首段应该挂到一张图，实得 %d", len(lay.Paras[0].Images))
	}
	im := lay.Paras[0].Images[0]
	// 914400 EMU = 1 英寸 = 72pt；457200 = 36pt。目标按 part 所在目录折：media/… 落在 word/media/。
	if im.Part != "word/media/image1.png" || im.WidthPt != 72 || im.HeightPt != 36 {
		t.Errorf("图的位置/尺寸读错：%+v", im)
	}
	if im.Name != "配图 一" {
		t.Errorf("docPr 的名字没读到：%+v", im)
	}
	// 段里有两枚 run（前、后），图的字节偏移落在它们中间 ⇒ 插在第 1 枚之前。
	if im.BeforeRun != 1 {
		t.Errorf("BeforeRun 应该是 1（前之后、后之前），实得 %d", im.BeforeRun)
	}
	if len(lay.Paras[1].Images) != 1 || lay.Paras[1].Images[0].Part != "" {
		t.Errorf("第二段的图应标记为取不到 part：%+v", lay.Paras[1].Images)
	}
	if !hasNeedle(lay.Warnings, "包内没有那个 part") {
		t.Errorf("缺件那条聚合警告缺席：%+v", lay.Warnings)
	}
}

// TestRenderHTMLImageInlined 取到字节的画成 <img data:>，取不到的留名字占位并警告。
func TestRenderHTMLImageInlined(t *testing.T) {
	pngBytes := onePixelPNG(t)
	file := docxWithRels(t, drawingBody,
		`<Relationship Id="rId9" Type="`+relsNS+`/image" Target="media/image1.png"/>`+
			`<Relationship Id="rId10" Type="`+relsNS+`/image" Target="media/gone.png"/>`,
		map[string][]byte{"word/media/image1.png": pngBytes})
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	mark := `src="data:image/png;base64,`
	i := strings.Index(r.HTML, mark)
	if i < 0 {
		t.Fatalf("图没内联成 data URI：%s", r.HTML)
	}
	// 内联的字节必须与包里那份逐字相同：拿编码器的产出反解回来比，而不是比抄来的串。
	rest := r.HTML[i+len(mark):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		t.Fatalf("data URI 没有收在引号里：%s", r.HTML)
	}
	b64 := rest[:end]
	back, derr := base64.StdEncoding.DecodeString(b64)
	if derr != nil || !bytes.Equal(back, pngBytes) {
		t.Errorf("data URI 里的字节与包内那份不一致：decode err=%v equal=%v", derr, bytes.Equal(back, pngBytes))
	}
	if !strings.HasPrefix(r.HTML[:i], `<w:p`) && !strings.Contains(r.HTML[:i], "<p") {
		t.Errorf("图应该画在段落里：%s", r.HTML[:i])
	}
	if !strings.Contains(r.HTML, `<span class="wp-img-skip">缺件</span>`) {
		t.Errorf("取不到的图没留名字占位：%s", r.HTML)
	}
	if !hasNeedle(r.Warnings, "没画出来") {
		t.Errorf("占位那条渲染警告缺席：%+v", r.Warnings)
	}
	// 版面框按读数落进 style，不能由浏览器按图片原始像素撑（那是 1×1）。
	if !strings.Contains(r.HTML, `width:72pt`) {
		t.Errorf("wp:extent 的宽度没进 CSS：%s", r.HTML)
	}
}

// TestRenderHTMLImageBudget 超单张上限的图不静默丢：占位 + 点名原因。
//
// 夹具拿字面量 1MiB+1，不写 maxImageBytesOne+1：由被闸的那枚常量算出来的靶子会跟着它一起动，
// 「把单张闸抬到 1GB」这种改法在常量算出的夹具上照样过——台账 M12 实测存活过一次，就是这条。
func TestRenderHTMLImageBudget(t *testing.T) {
	big := bytes.Repeat([]byte("x"), (1<<20)+1)
	file := docxWithRels(t, `<w:p><w:r><w:drawing><wp:inline>`+
		`<wp:extent cx="914400" cy="914400"/><wp:docPr id="1" name="大图"/>`+
		`<a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="rId9"/></pic:blipFill>`+
		`</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`,
		`<Relationship Id="rId9" Type="`+relsNS+`/image" Target="media/big.png"/>`,
		map[string][]byte{"word/media/big.png": big})
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if strings.Contains(r.HTML, "data:image/png") {
		t.Errorf("超限的图仍然被内联：%d 字节", len(r.HTML))
	}
	if !strings.Contains(r.HTML, `wp-img-skip">大图`) {
		t.Errorf("超限的图没留占位：%s", r.HTML)
	}
	if !hasNeedle(r.Warnings, "单张超过") {
		t.Errorf("字节闸那条原因没写进警告：%+v", r.Warnings)
	}
}

// imgPara 一段一张图的夹具（媒体引用与 docPr 名字由参数给）。
func imgPara(rid, name string) string {
	return `<w:p><w:r><w:drawing><wp:inline><wp:extent cx="914400" cy="914400"/>` +
		`<wp:docPr id="1" name="` + name + `"/><a:graphic><a:graphicData>` +
		`<pic:pic><pic:blipFill><a:blip r:embed="` + rid + `"/></pic:blipFill>` +
		`</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`
}

// TestRenderHTMLImageTotalBudget 单张都合规、总量越过 3MB 那一张同样不许静默内联。
//
// 这条量的是累计那一步：只钉单张上限的话，一份塞满 900KB 图的文档就是每条都合规、
// 整体却把一次同步响应撑成十几 MB，而版式那格是点开就同步等的。
func TestRenderHTMLImageTotalBudget(t *testing.T) {
	one := bytes.Repeat([]byte("x"), 900*1024) // 900KB：在 1MB 单张闸之内
	media := map[string][]byte{}
	var rels, body strings.Builder
	for i := 1; i <= 4; i++ {
		n := strconv.Itoa(i)
		media["word/media/i"+n+".png"] = one
		rels.WriteString(`<Relationship Id="rId` + n + `" Type="` + relsNS +
			`/image" Target="media/i` + n + `.png"/>`)
		body.WriteString(imgPara("rId"+n, "第"+n+"张"))
	}
	file := docxWithRels(t, body.String(), rels.String(), media)
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	// 3 张 × 921600 = 2.7MB 过闸，第 4 张把总量推到 3.6MB ⇒ 越过 3MB 闸。
	// 这一条的产出是几 MB 的 base64，所以判据只报计数与占位名，不回贴 HTML。
	if got := strings.Count(r.HTML, `src="data:image/png;base64,`); got != 3 {
		t.Errorf("内联张数应是 3（总量闸之后那张不许内联），实得 %d", got)
	}
	if !strings.Contains(r.HTML, `<span class="wp-img-skip">第4张</span>`) {
		t.Errorf("被总量闸挡下的那张没留名字占位（只点名到第 3 张=%v）",
			strings.Contains(r.HTML, `<span class="wp-img-skip">`))
	}
	if !hasNeedle(r.Warnings, "总量已到") {
		t.Errorf("总量那条原因没写进警告：%+v", r.Warnings)
	}
}

// TestMeasureImageFallbackBranchNotDrawnTwice mc:Fallback 里那份副本不重复画。
func TestMeasureImageFallbackBranchNotDrawnTwice(t *testing.T) {
	pngBytes := onePixelPNG(t)
	body := `<w:p><w:r><mc:AlternateContent><mc:Choice Requires="wps">` +
		`<w:drawing><wp:inline><wp:extent cx="914400" cy="914400"/><wp:docPr id="1" name="一张"/>` +
		`<a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="rId9"/></pic:blipFill>` +
		`</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing>` +
		`</mc:Choice><mc:Fallback><w:pict><v:shape><v:imagedata r:id="rId9"/>` +
		`</v:shape></w:pict></mc:Fallback></mc:AlternateContent></w:r></w:p>`
	file := docxWithRels(t, body,
		`<Relationship Id="rId9" Type="`+relsNS+`/image" Target="media/image1.png"/>`,
		map[string][]byte{"word/media/image1.png": pngBytes})
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras[0].Images) != 1 {
		t.Errorf("兼容副本被当成第二张图画了：实得 %d 张", len(lay.Paras[0].Images))
	}
}

// ──── 表格 ────

// tableBody 一张 2×2：跨列一格、纵向合并一列、带列轨与格边框、标题行在第二行。
const tableBody = `<w:tbl><w:tblPr><w:tblBorders><w:insideH w:val="dashed" w:sz="8" w:color="FF0000"/>` +
	`<w:insideV w:val="dashed" w:sz="8" w:color="FF0000"/></w:tblBorders></w:tblPr>` +
	`<w:tblGrid><w:gridCol w:w="2160"/><w:gridCol w:w="1440"/></w:tblGrid>` +
	`<w:tr><w:tc><w:tcPr><w:tcW w:w="3600" w:type="dxa"/><w:gridSpan w:val="2"/></w:tcPr>` +
	`<w:p><w:r><w:t>跨两列</w:t></w:r></w:p></w:tc></w:tr>` +
	`<w:tr><w:trPr><w:tblHeader/></w:trPr>` +
	`<w:tc><w:tcPr><w:vMerge w:val="restart"/><w:tcBorders>` +
	`<w:top w:val="single" w:sz="16" w:color="00FF00"/></w:tcBorders></w:tcPr>` +
	`<w:p><w:r><w:t>合并起</w:t></w:r></w:p></w:tc>` +
	`<w:tc><w:p><w:r><w:t>乙</w:t></w:r></w:p></w:tc></w:tr>` +
	`<w:tr><w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc>` +
	`<w:tc><w:p><w:r><w:t>丙</w:t></w:r></w:p></w:tc></w:tr></w:tbl><w:p><w:r><w:t>表外</w:t></w:r></w:p>`

// TestMeasureTableStructure 列轨、跨列、纵向合并与格边的补位都读对。
func TestMeasureTableStructure(t *testing.T) {
	file := docxWith(t, tableBody, "")
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Tables) != 1 {
		t.Fatalf("应该只有一张表，实得 %d", len(lay.Tables))
	}
	tl := lay.Tables[0]
	// 三段：跨两列 1 段、第二行 2 段、第三行 2 段 ⇒ 首段 p:0 到末段 p:4，表外那段不算。
	if tl.From != 0 || tl.To != 4 {
		t.Errorf("表覆盖的段落区间错：%d..%d", tl.From, tl.To)
	}
	if len(tl.ColWidthsPt) != 2 || tl.ColWidthsPt[0] != 108 || tl.ColWidthsPt[1] != 72 {
		t.Errorf("列轨宽度读错（2160/20=108pt、1440/20=72pt）：%v", tl.ColWidthsPt)
	}
	if len(tl.Rows) != 3 {
		t.Fatalf("行数应该是 3，实得 %d", len(tl.Rows))
	}
	c0 := tl.Rows[0].Cells[0]
	if c0.ColSpan != 2 || c0.WidthPt != 180 { // 3600 dxa / 20 = 180pt
		t.Errorf("首格的跨列或宽度错：%+v", c0)
	}
	if tl.Rows[1].Header != true || tl.Rows[0].Header || tl.Rows[2].Header {
		t.Errorf("标题行标记落错行：%v %v %v", tl.Rows[0].Header, tl.Rows[1].Header, tl.Rows[2].Header)
	}
	m := tl.Rows[1].Cells[0]
	if m.Merge != "restart" || m.RowSpan != 2 {
		t.Errorf("合并起点格应该跨 2 行：%+v", m)
	}
	// 16 个 1/8 磅 = 2pt；这条是格自己写的，不该被表格内线顶掉。
	if m.BorderTop.Val != "single" || m.BorderTop.SzEighthPt != 16 || m.BorderTop.Color != "00FF00" {
		t.Errorf("格自己的上边读错：%+v", m.BorderTop)
	}
	// 下边没写 ⇒ 由 w:tblBorders/w:insideH 补成 dashed 8。
	if m.BorderBottom.Val != "dashed" || m.BorderBottom.SzEighthPt != 8 {
		t.Errorf("内线没补到格边上：%+v", m.BorderBottom)
	}
	// <w:vMerge/> 不带 val 是「接续」，与开关元素那条「没写就是开」正相反。
	cont := tl.Rows[2].Cells[0]
	if cont.Merge != "continue" {
		t.Errorf("不带 val 的 w:vMerge 应该读成 continue，实得 %q", cont.Merge)
	}
	if lay.Paras[0].Kind != "tableCell" || !lay.Paras[0].IsTable {
		t.Errorf("格内段落该有的标记没落：%+v", lay.Paras[0])
	}
	if lay.Paras[5].Kind == "tableCell" {
		t.Errorf("表外那段被算进表里了：%+v", lay.Paras[5])
	}
}

// TestRenderHTMLTableStructure 跨列跨行照实出，continue 那格一个 td 都不出。
func TestRenderHTMLTableStructure(t *testing.T) {
	file := docxWith(t, tableBody, "")
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	for _, want := range []string{
		`<table class="wp-tbl"`, `colspan="2"`, `rowspan="2"`,
		`table-layout:fixed`, `border-top:2pt solid #00FF00`, `border-bottom:1pt dashed #FF0000`,
		`<tr data-header="1">`,
	} {
		if !strings.Contains(r.HTML, want) {
			t.Errorf("产出的 HTML 里缺了 %s：%s", want, r.HTML)
		}
	}
	// 首行 1 枚（跨两列）＋次行 2 枚＋末行 2 枚里扣掉那枚接续格＝4。
	if got := strings.Count(r.HTML, "<td"); got != 4 {
		t.Errorf("td 数应该是 4，实得 %d：%s", got, r.HTML)
	}
	// 标题行标记只落在写着 w:tblHeader 的那一行：数「有没有」判不出「画反了没有」，
	// 反过来写（非表头那两行才挂标记）时 needle 照样命中。
	if got := strings.Count(r.HTML, "<tr data-header="); got != 1 {
		t.Errorf("data-header 应恰好 1 枚（夹具只在第二行写了 w:tblHeader），实得 %d：%s", got, r.HTML)
	}
	// 表外那段必须还在：合并与跨列不能吞掉任何文字。
	for _, word := range []string{"跨两列", "合并起", "乙", "丙", "表外"} {
		if !strings.Contains(r.HTML, word) {
			t.Errorf("文字丢了：%s", word)
		}
	}
}

// TestRenderHTMLNestedTable 嵌套表单独成一条，出口在格内递归画出来。
func TestRenderHTMLNestedTable(t *testing.T) {
	body := `<w:tbl><w:tblGrid><w:gridCol w:w="1000"/></w:tblGrid>` +
		`<w:tr><w:tc><w:p><w:r><w:t>外层</w:t></w:r></w:p>` +
		`<w:tbl><w:tblGrid><w:gridCol w:w="800"/></w:tblGrid>` +
		`<w:tr><w:tc><w:p><w:r><w:t>内层</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
		`<w:p/></w:tc></w:tr></w:tbl>`
	file := docxWith(t, body, "")
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Tables) != 2 {
		t.Fatalf("嵌套表应该单独成一条，实得 %d 条", len(lay.Tables))
	}
	outer, inner := lay.Tables[0], lay.Tables[1]
	if outer.From != 0 || inner.From != 1 || inner.To >= outer.To {
		t.Errorf("内外两层范围没套上：%+v / %+v", outer, inner)
	}
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if strings.Count(r.HTML, "<table") != 2 {
		t.Errorf("嵌套表没画两层：%s", r.HTML)
	}
	if i := strings.Index(r.HTML, "外层"); i > strings.Index(r.HTML, "内层") {
		t.Errorf("内层画到了外层之前：%s", r.HTML)
	}
}

// TestMeasureTableWrappedInSdtKeepsText 行数不出来时整张退回普通段落，一个字都不能少。
func TestMeasureTableWrappedInSdtKeepsText(t *testing.T) {
	body := `<w:tbl><w:tblGrid><w:gridCol w:w="1000"/></w:tblGrid>` +
		`<w:sdt><w:sdtContent><w:tr><w:tc><w:p><w:r><w:t>控件里的字</w:t></w:r></w:p></w:tc></w:tr>` +
		`</w:sdtContent></w:sdt></w:tbl>`
	file := docxWith(t, body, "")
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Tables) != 0 {
		t.Errorf("逐格枚举不完整时不该声称这是一张表：%+v", lay.Tables)
	}
	if !hasNeedle(lay.Warnings, "无法逐格枚举完整") {
		t.Errorf("退回普通段落那句警告缺席：%+v", lay.Warnings)
	}
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if strings.Contains(r.HTML, "<table") {
		t.Errorf("枚举不完整的表还是被画成了表：%s", r.HTML)
	}
	if !strings.Contains(r.HTML, "控件里的字") {
		t.Errorf("退回时把文字吞掉了：%s", r.HTML)
	}
}

// TestMeasureTableWithoutBordersGetsHairline 一条线都没读到的表，出口给预览自身的虚线框。
func TestMeasureTableWithoutBordersGetsHairline(t *testing.T) {
	file := docxWith(t, `<w:tbl><w:tr><w:tc><w:p><w:r><w:t>无框</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`, "")
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if !strings.Contains(r.HTML, `border:1px dashed `+previewHairlineColor) {
		t.Errorf("没有读数的表没拿到预览自身的框线：%s", r.HTML)
	}
}

// TestMeasureTableCellWidthOnlyDxaCounts 格宽只认 dxa：auto 与 pct 都不换算。
//
// 单独一条的原因与那两个分支一样直白：auto/pct 是「让 Word 现算」，属性级读数不为它造机制，
// 留 0 才是诚实的形状。而本仓写出侧发的就是 type="auto" w="0"——那条夹具里 v<=0 先把结果压成 0，
// 于是「忘了判 type」在这种夹具上照样得 0，只有 w>0 又写着 auto/pct 的文件才量得到这一条。
func TestMeasureTableCellWidthOnlyDxaCounts(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<w:tbl>`)
	for _, tcW := range []string{`w:w="1440" w:type="auto"`, `w:w="50" w:type="pct"`, `w:w="1440" w:type="dxa"`} {
		b.WriteString(`<w:tr><w:tc><w:tcPr><w:tcW ` + tcW +
			`/></w:tcPr><w:p><w:r><w:t>格</w:t></w:r></w:p></w:tc></w:tr>`)
	}
	b.WriteString(`</w:tbl>`)
	lay, err := NewDocxEngine().Measure(docxWith(t, b.String(), ""))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Tables) != 1 || len(lay.Tables[0].Rows) != 3 {
		t.Fatalf("夹具该读出一张三行表：%+v", lay.Tables)
	}
	for i, want := range []float64{0, 0, 72} { // 1440 dxa / 20 = 72pt
		if got := lay.Tables[0].Rows[i].Cells[0].WidthPt; got != want {
			t.Errorf("第 %d 行的 tcW 宽度应是 %v（type 不是 dxa 就不换算），实得 %v", i, want, got)
		}
	}
}

// TestMeasureTableSingleInsideBorderFillsBoth 只写了一条内线时它补两边的格边。
//
// 夹具刻意两张表各只写一条（先 insideV 再 insideH）：Word 里那两条内线通常成对写出，
// 只写一条的文件靠的是「四边一体的框」这个语义。而补位是两行代码、方向相反——
// 只测成对写出的话，把任一行删掉都一条都不红。
func TestMeasureTableSingleInsideBorderFillsBoth(t *testing.T) {
	// 只给一条内线时，这一张表里四边都该由它补上。
	cases := []struct {
		name, tag string
	}{
		{"纵向", "insideV"}, {"横向", "insideH"},
	}
	for _, tc := range cases {
		body := `<w:tbl><w:tblPr><w:tblBorders><w:` + tc.tag + ` w:val="dotted" w:sz="12"/></w:tblBorders></w:tblPr>` +
			`<w:tr><w:tc><w:p><w:r><w:t>甲</w:t></w:r></w:p></w:tc>` +
			`<w:tc><w:p><w:r><w:t>乙</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`
		lay, err := NewDocxEngine().Measure(docxWith(t, body, ""))
		if err != nil {
			t.Fatalf("%s 线 Measure 失败：%v", tc.name, err)
		}
		if len(lay.Tables) != 1 {
			t.Fatalf("%s 线：应读出一张表：%+v", tc.name, lay.Tables)
		}
		c := lay.Tables[0].Rows[0].Cells[0]
		for _, e := range []struct {
			side string
			got  spi.Border
		}{
			{"上", c.BorderTop}, {"下", c.BorderBottom}, {"左", c.BorderLeft}, {"右", c.BorderRight},
		} {
			if e.got.Val != "dotted" || e.got.SzEighthPt != 12 {
				t.Errorf("%s 线缺席时，%s边没由那唯一一条内线补上：%+v", tc.tag, e.side, e.got)
			}
		}
	}
}

// TestMeasureBorderDefaultsFromBareElement 只写了元素名、一枚属性都没有的边框 = single / 0.5pt。
//
// 缺省值不能由我复述规范：这一对（val 缺 single、sz 缺 4 个 1/8 磅）抄的是 wordcraft
// crates/docx/src/read/props.rs:392-399，而它只在「属性全缺」这一条路径上生效。
// 其余夹具的边框属性都写全了，所以这一条是那两个缺省唯一的落点。
func TestMeasureBorderDefaultsFromBareElement(t *testing.T) {
	body := `<w:tbl><w:tr><w:tc><w:tcPr><w:tcBorders><w:top/></w:tcBorders></w:tcPr>` +
		`<w:p><w:r><w:t>格</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`
	lay, err := NewDocxEngine().Measure(docxWith(t, body, ""))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	got := lay.Tables[0].Rows[0].Cells[0].BorderTop
	if got.Val != "single" || got.SzEighthPt != 4 || got.Color != "" {
		t.Errorf("裸边框元素的缺省读错（应 single / 4 个 1/8 磅 / 无颜色）：%+v", got)
	}
	r, err := NewDocxEngine().RenderHTML(docxWith(t, body, ""), spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	// 0.5pt 在屏幕上按 hairline 画（1px），线型走 single→solid 那一档。
	if !strings.Contains(r.HTML, "border-top:1px solid") {
		t.Errorf("缺省线宽没落成可画的线：%s", r.HTML)
	}
}

// TestRenderHTMLImageMIMEByExtension 内联只按扩展名给 MIME，认不出的类型一个字节都不进 HTML。
//
// 这一条钉的是 imageMIME 的两端：svg 走 <img> 的静态安全模式所以放行，
// 而名单外的媒体（这里是 emf）不能凭「它躺在 media/ 里」就当成可内联的图片。
func TestRenderHTMLImageMIMEByExtension(t *testing.T) {
	var body, rels strings.Builder
	media := map[string][]byte{}
	for i, ext := range []string{"svg", "emf"} {
		n := strconv.Itoa(i + 1)
		body.WriteString(imgPara("rId"+n, "图"+n))
		rels.WriteString(`<Relationship Id="rId` + n + `" Type="` + relsNS +
			`/image" Target="media/i` + n + `.` + ext + `"/>`)
		media["word/media/i"+n+"."+ext] = []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")
	}
	file := docxWithRels(t, body.String(), rels.String(), media)
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	if !strings.Contains(r.HTML, `src="data:image/svg+xml;base64,`) {
		t.Errorf("svg 没按 image/svg+xml 内联：%s", r.HTML)
	}
	if strings.Contains(r.HTML, "data:image/emf") {
		t.Errorf("名单外的媒体被当成了图片内联：%s", r.HTML)
	}
	if !strings.Contains(r.HTML, `<span class="wp-img-skip">图2</span>`) {
		t.Errorf("认不出的媒体类型没留占位：%s", r.HTML)
	}
	if !hasNeedle(r.Warnings, "该媒体类型不内联") {
		t.Errorf("名单外那条原因没写进警告：%+v", r.Warnings)
	}
}
