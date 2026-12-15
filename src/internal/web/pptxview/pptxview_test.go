package pptxview

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pptxFixture 现造一份最小 OPC 包：张名单 / 画布 / 两张幻灯片 / 关系表 / 一枚 PNG 全在内存里。
// 不用 e2e 那份大夹具——这一族判据只问「文件里写了什么，纸面就画了什么」，
// 拷真文件会把别人的主题、缩略图一起钉进断言里。
func pptxFixture(t *testing.T, extra map[string][]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.pptx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	put := func(name string, body []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	put("[Content_Types].xml", []byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`))
	put("_rels/.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId0" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`))
	put("ppt/presentation.xml", []byte(`<?xml version="1.0"?><p:presentation xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldIdLst><p:sldId id="256" r:id="rId1"/><p:sldId id="257" r:id="rId2" show="0"/></p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`))
	put("ppt/_rels/presentation.xml.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide2.xml"/></Relationships>`))
	put("ppt/slides/slide1.xml", []byte(slide1XML))
	put("ppt/slides/slide2.xml", []byte(`<?xml version="1.0"?><p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:nvGrpSpPr/><p:grpSpPr/></p:spTree></p:cSld></p:sld>`))
	for name, body := range extra {
		put(name, body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// slide1XML 与 e2e/lib/make_pptx.js 的 DECK_FIXTURE 同形：标题（带 ph）、两段各自不同的正文、
// 圆、转过 90° 的方块、没有版面框的一枚、一枚图、一张表、认不出的图框、一根转过 20° 的线。
const slide1XML = `<?xml version="1.0"?><p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<p:cSld><p:spTree><p:nvGrpSpPr/><p:grpSpPr/>
  <p:sp><p:nvSpPr><p:cNvPr id="2" name="标题"/><p:cNvSpPr/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
    <p:spPr><a:xfrm><a:off x="762000" y="508000"/><a:ext cx="7620000" cy="1016000"/></a:xfrm>
      <a:prstGeom prst="rect"><a:avLst/></a:prstGeom>
      <a:solidFill><a:srgbClr val="FFCC00"/></a:solidFill>
      <a:ln w="25400"><a:solidFill><a:srgbClr val="1F4E79"/></a:solidFill></a:ln></p:spPr>
    <p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:pPr algn="ctr"/><a:r><a:rPr sz="2800" b="1"><a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill></a:rPr><a:t>这一枚的位置与尺寸由文件说了算</a:t></a:r></a:p></p:txBody></p:sp>
  <p:sp><p:nvSpPr><p:cNvPr id="3" name="两段正文"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>
    <p:spPr><a:xfrm><a:off x="762000" y="3302000"/><a:ext cx="6604000" cy="2032000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>
    <p:txBody><a:bodyPr/><a:lstStyle/>
      <a:p><a:pPr algn="l"><a:lnSpc><a:spcPct val="120000"/></a:lnSpc></a:pPr><a:r><a:rPr sz="1400"><a:solidFill><a:srgbClr val="1F4E79"/></a:solidFill></a:rPr><a:t>第一段：14 磅深蓝</a:t></a:r></a:p>
      <a:p><a:pPr algn="ctr"/><a:r><a:rPr sz="2000" b="1"/><a:t>第二段：20 磅加粗居中</a:t></a:r></a:p>
    </p:txBody></p:sp>
  <p:sp><p:nvSpPr><p:cNvPr id="4" name="圆"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>
    <p:spPr><a:xfrm><a:off x="5334000" y="2032000"/><a:ext cx="1524000" cy="1524000"/></a:xfrm><a:prstGeom prst="ellipse"><a:avLst/></a:prstGeom><a:solidFill><a:srgbClr val="1F4E79"/></a:solidFill></p:spPr></p:sp>
  <p:sp><p:nvSpPr><p:cNvPr id="5" name="转过 90 度的那条"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>
    <p:spPr><a:xfrm rot="5400000"><a:off x="7620000" y="3810000"/><a:ext cx="2032000" cy="762000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:solidFill><a:srgbClr val="C00000"/></a:solidFill></p:spPr></p:sp>
  <p:sp><p:nvSpPr><p:cNvPr id="6" name="没有版面框的那枚"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>
    <p:spPr><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>
    <p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:t>继承链上没写版面框，预览里不该有我</a:t></a:r></a:p></p:txBody></p:sp>
  <p:pic><p:nvPicPr><p:cNvPr id="7" name="图"/><p:cNvPicPr/><p:nvPr/></p:nvPicPr>
    <p:blipFill><a:blip r:embed="rIdImg"/><a:stretch><a:fillRect/></a:stretch></p:blipFill>
    <p:spPr><a:xfrm><a:off x="762000" y="5080000"/><a:ext cx="2540000" cy="1524000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr></p:pic>
  <p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="8" name="表"/><p:cNvGraphicFramePr/><p:nvPr/></p:nvGraphicFramePr>
    <p:xfrm><a:off x="3302000" y="5080000"/><a:ext cx="3302000" cy="762000"/></p:xfrm>
    <a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr/><a:tblGrid><a:gridCol w="1651000"/><a:gridCol w="1651000"/></a:tblGrid>
      <a:tr h="381000"><a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:t>甲</a:t></a:r></a:p></a:txBody><a:tcPr/></a:tc><a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:t>乙</a:t></a:r></a:p></a:txBody><a:tcPr/></a:tc></a:tr>
    </a:tbl></a:graphicData></a:graphic></p:graphicFrame>
  <p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="9" name="图表"/><p:cNvGraphicFramePr/><p:nvPr/></p:nvGraphicFramePr>
    <p:xfrm rot="3600000"><a:off x="6604000" y="5080000"/><a:ext cx="2540000" cy="1524000"/></p:xfrm>
    <a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/chart"/></a:graphic></p:graphicFrame>
  <p:cxnSp><p:nvCxnSpPr><p:cNvPr id="10" name="线"/><p:cNvCxnSpPr/><p:nvPr/></p:nvCxnSpPr>
    <p:spPr><a:xfrm rot="1200000"><a:off x="762000" y="6604000"/><a:ext cx="3810000" cy="1016000"/></a:xfrm><a:prstGeom prst="line"><a:avLst/></a:prstGeom>
      <a:ln w="25400"><a:solidFill><a:srgbClr val="C00000"/></a:solidFill></a:ln></p:spPr></p:cxnSp>
</p:spTree></p:cSld></p:sld>`

// diagramSlideXML 造一枚 SmartArt 图框：关系表里故意放两份 drawing 缓存，
// 只有 data1.xml ↔ drawing1.xml 这一对编号相符，用来钉住「多枚图框不许随手挑一份」。
const diagramSlideXML = `<?xml version="1.0"?><p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:dgm="http://schemas.openxmlformats.org/drawingml/2006/diagram" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<p:cSld><p:spTree><p:nvGrpSpPr/><p:grpSpPr/>
  <p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="2" name="图示 4"/><p:cNvGraphicFramePr/><p:nvPr/></p:nvGraphicFramePr>
    <p:xfrm><a:off x="100000" y="200000"/><a:ext cx="1000000" cy="500000"/></p:xfrm>
    <a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/diagram"><dgm:relIds r:dm="rIdData" r:lo="rIdQuick" r:qs="rIdQuick" r:cs="rIdQuick"/></a:graphicData></a:graphic>
  </p:graphicFrame>
</p:spTree></p:cSld></p:sld>`

const diagramRels = `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rIdData" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/diagramData" Target="../diagrams/data1.xml"/>
<Relationship Id="rIdDraw1" Type="http://schemas.microsoft.com/office/2007/relationships/diagramDrawing" Target="../diagrams/drawing1.xml"/>
<Relationship Id="rIdDraw2" Type="http://schemas.microsoft.com/office/2007/relationships/diagramDrawing" Target="../diagrams/drawing2.xml"/>
<Relationship Id="rIdQuick" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/diagramQuickStyle" Target="../diagrams/quickStyle1.xml"/>
<Relationship Id="rIdSlideLayout" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/>
</Relationships>`

const diagramDrawingRels = `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rIdImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/></Relationships>`

const diagramThemeXML = `<?xml version="1.0"?><a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:themeElements><a:clrScheme name="Diagram"><a:lt1><a:srgbClr val="FFFFFF"/></a:lt1><a:accent5><a:srgbClr val="C00000"/></a:accent5></a:clrScheme></a:themeElements></a:theme>`

const diagramLayoutXML = `<?xml version="1.0"?><p:sldLayout xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:bg><p:bgPr><a:solidFill><a:srgbClr val="FFFFFF"/></a:solidFill></p:bgPr></p:bg><p:spTree/></p:cSld></p:sldLayout>`

const diagramDrawing1XML = `<?xml version="1.0"?><dsp:drawing xmlns:dsp="http://schemas.microsoft.com/office/drawing/2008/diagram" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<dsp:spTree><dsp:nvGrpSpPr/><dsp:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="1000000" cy="500000"/><a:chOff x="0" y="0"/><a:chExt cx="1000000" cy="500000"/></a:xfrm></dsp:grpSpPr>
  <dsp:sp><dsp:nvSpPr><dsp:cNvPr id="1" name="折线"/></dsp:nvSpPr>
    <dsp:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="400000" cy="100000"/></a:xfrm><a:custGeom><a:pathLst><a:path w="100" h="50"><a:moveTo><a:pt x="0" y="0"/></a:moveTo><a:lnTo><a:pt x="100" y="0"/></a:lnTo><a:lnTo><a:pt x="100" y="50"/></a:lnTo></a:path></a:pathLst></a:custGeom></dsp:spPr>
    <dsp:style><a:fillRef idx="0"><a:schemeClr val="accent5"/></a:fillRef></dsp:style>
  </dsp:sp>
  <dsp:sp><dsp:nvSpPr><dsp:cNvPr id="2" name="文字块"/></dsp:nvSpPr>
    <dsp:spPr><a:xfrm><a:off x="100000" y="200000"/><a:ext cx="800000" cy="200000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></dsp:spPr>
    <dsp:style><a:fillRef idx="3"><a:schemeClr val="accent5"/></a:fillRef><a:fontRef idx="minor"><a:schemeClr val="lt1"/></a:fontRef></dsp:style>
    <dsp:txBody><a:bodyPr anchor="ctr"/><a:lstStyle><a:lvl1pPr algn="ctr"><a:defRPr sz="6500"/></a:lvl1pPr></a:lstStyle><a:p><a:pPr lvl="0"/><a:r><a:rPr sz="2000" b="1"/><a:t xml:space="preserve">   EOL产品</a:t></a:r></a:p></dsp:txBody>
  </dsp:sp>
  <dsp:sp><dsp:nvSpPr><dsp:cNvPr id="3" name="缓存图"/></dsp:nvSpPr>
    <dsp:spPr><a:xfrm><a:off x="0" y="400000"/><a:ext cx="200000" cy="100000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:blipFill><a:blip r:embed="rIdImg"/></a:blipFill></dsp:spPr>
    <dsp:style><a:fillRef idx="1"><a:schemeClr val="accent5"/></a:fillRef></dsp:style>
  </dsp:sp>
  <dsp:sp><dsp:nvSpPr><dsp:cNvPr id="4" name="隐藏形状" hidden="1"/></dsp:nvSpPr>
    <dsp:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="200000" cy="100000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></dsp:spPr>
    <dsp:txBody><a:bodyPr/><a:p><a:r><a:t>不该出现</a:t></a:r></a:p></dsp:txBody>
  </dsp:sp>
  <dsp:sp><dsp:nvSpPr><dsp:cNvPr id="6" name="自带底色"/></dsp:nvSpPr>
    <dsp:spPr><a:xfrm><a:off x="700000" y="0"/><a:ext cx="200000" cy="100000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:solidFill><a:srgbClr val="00FF00"/></a:solidFill></dsp:spPr>
    <dsp:style><a:fillRef idx="1"><a:schemeClr val="accent5"/></a:fillRef></dsp:style>
  </dsp:sp>
  <dsp:sp><dsp:nvSpPr><dsp:cNvPr id="7" name="读不到的图标带描边"/></dsp:nvSpPr>
    <dsp:spPr><a:xfrm><a:off x="700000" y="150000"/><a:ext cx="200000" cy="100000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:blipFill><a:blip r:embed="rIdGone"/></a:blipFill></dsp:spPr>
    <dsp:style><a:lnRef idx="2"><a:schemeClr val="lt1"/></a:lnRef><a:fillRef idx="1"><a:schemeClr val="accent5"/></a:fillRef></dsp:style>
  </dsp:sp>
  <dsp:sp><dsp:nvSpPr><dsp:cNvPr id="8" name="什么都没有"/></dsp:nvSpPr>
    <dsp:spPr><a:xfrm><a:off x="700000" y="300000"/><a:ext cx="200000" cy="100000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></dsp:spPr>
    <dsp:txBody><a:bodyPr/><a:p><a:r><a:rPr/><a:t>  </a:t></a:r></a:p></dsp:txBody>
  </dsp:sp>
  <dsp:sp><dsp:nvSpPr><dsp:cNvPr id="5" name="读不到的图标"/></dsp:nvSpPr>
    <dsp:spPr><a:xfrm><a:off x="600000" y="400000"/><a:ext cx="200000" cy="100000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/><a:ln><a:noFill/></a:ln><a:blipFill><a:blip r:embed="rIdGone"/></a:blipFill></dsp:spPr>
    <dsp:txBody><a:bodyPr/><a:p><a:r><a:rPr/><a:t> </a:t></a:r></a:p></dsp:txBody>
  </dsp:sp>
</dsp:spTree></dsp:drawing>`

const diagramDrawing2XML = `<?xml version="1.0"?><dsp:drawing xmlns:dsp="http://schemas.microsoft.com/office/drawing/2008/diagram" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><dsp:spTree><dsp:nvGrpSpPr/><dsp:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="1000000" cy="500000"/><a:chOff x="0" y="0"/><a:chExt cx="1000000" cy="500000"/></a:xfrm></dsp:grpSpPr><dsp:sp><dsp:nvSpPr><dsp:cNvPr id="1" name="另一份"/></dsp:nvSpPr><dsp:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="1000000" cy="500000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></dsp:spPr><dsp:txBody><a:bodyPr/><a:p><a:r><a:t>另一份缓存</a:t></a:r></a:p></dsp:txBody></dsp:sp></dsp:spTree></dsp:drawing>`

// pptxDiagramFixture 造 SmartArt 预览夹具；withDrawing=false 故意撤掉配对的缓存，逼出旧占位框。
func pptxDiagramFixture(t *testing.T, withDrawing bool) string {
	t.Helper()
	extra := map[string][]byte{
		"ppt/slides/slide1.xml":                        []byte(diagramSlideXML),
		"ppt/slides/_rels/slide1.xml.rels":             []byte(diagramRels),
		"ppt/diagrams/data1.xml":                       []byte(`<dgm:dataModel xmlns:dgm="http://schemas.openxmlformats.org/drawingml/2006/diagram"/>`),
		"ppt/diagrams/quickStyle1.xml":                 []byte(`<dgm:styleDef xmlns:dgm="http://schemas.openxmlformats.org/drawingml/2006/diagram"/>`),
		"ppt/diagrams/drawing2.xml":                    []byte(diagramDrawing2XML),
		"ppt/diagrams/_rels/drawing1.xml.rels":         []byte(diagramDrawingRels),
		"ppt/diagrams/media/image1.png":                []byte{0x89, 0x50, 0x4e, 0x47},
		"ppt/theme/theme1.xml":                         []byte(diagramThemeXML),
		"ppt/slideLayouts/slideLayout1.xml":            []byte(diagramLayoutXML),
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`),
	}
	if withDrawing {
		extra["ppt/diagrams/drawing1.xml"] = []byte(diagramDrawing1XML)
	}
	return pptxFixture(t, extra)
}

func TestReadRendersSlidesAndCanvas(t *testing.T) {
	got, err := Read(pptxFixture(t, nil))
	if err != nil {
		t.Fatalf("读一份最小 pptx 失败：%v", err)
	}
	if got.Slides != 2 {
		t.Errorf("张数应是 2，实际 %d", got.Slides)
	}
	if got.Canvas.W != 1280 || got.Canvas.H != 720 {
		t.Errorf("960×540 磅的画布应落 1280×720px：%+v", got.Canvas)
	}
	if got.Words == 0 {
		t.Error("字数一个都没数出来")
	}
	for _, need := range []string{
		`<div class="pv-deck">`, `class="pv-slide" data-pv-n="1"`, `class="pv-slide" data-pv-n="2"`,
		`data-pv-hidden="1"`, `background:#FFCC00`, `border:2.7px solid #1F4E79`,
		`border-radius:50%`, `transform:rotate(90.00deg)`, `font-size:37.3px`,
		`text-align:center`, `line-height:1.200`, `color:#FFFFFF`,
		`第一段：14 磅深蓝`, `第二段：20 磅加粗居中`,
	} {
		if !strings.Contains(got.HTML, need) {
			t.Errorf("画布 HTML 缺 %q", need)
		}
	}
	if strings.Count(got.HTML, `class="pv-slide"`) != 2 {
		t.Errorf("纸面里不是恰好两张幻灯片：%s", got.HTML[:min(200, len(got.HTML))])
	}
}

func TestReadNeverDrawsShapeWithoutXfrm(t *testing.T) {
	got, err := Read(pptxFixture(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.HTML, "继承链上没写版面框") {
		t.Error("没有版面框的那枚被画到了原点：预览里凭空多出一枚形状")
	}
	found := false
	for _, w := range got.Warnings {
		if strings.Contains(w, "没有版面框的那枚") {
			found = true
		}
	}
	if !found {
		t.Errorf("画不出来却没在提示条里点名：%v", got.Warnings)
	}
}

func TestReadEscapesParagraphText(t *testing.T) {
	// a:t 里的尖括号必须转义；替换只落在正文那一处，其余结构不动。
	evil := strings.Replace(slide1XML, "第一段：14 磅深蓝", "&lt;script&gt;alert(1)&lt;/script&gt;", 1)
	path := pptxFixture(t, map[string][]byte{"ppt/slides/slide1.xml": []byte(evil)})
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.HTML, "<script>") {
		t.Error("正文没转义：画布 HTML 里出现一枚真 <script>")
	}
	if !strings.Contains(got.HTML, "&lt;script&gt;") {
		t.Error("转义后的正文不在画布上")
	}
}

func TestReadInlinesPictureAndNamesHole(t *testing.T) {
	rels := []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rIdImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image1.png"/><Relationship Id="rIdLayout" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`)
	layout := []byte(`<?xml version="1.0"?><p:sldLayout xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:bg><p:bgPr><a:solidFill><a:srgbClr val="EFEFEF"/></a:solidFill></p:bgPr></p:bg><p:spTree/></p:cSld></p:sldLayout>`)
	got, err := Read(pptxFixture(t, map[string][]byte{
		"ppt/slides/_rels/slide1.xml.rels":  rels,
		"ppt/media/image1.png":              []byte{0x89, 0x50, 0x4e, 0x47},
		"ppt/slideLayouts/slideLayout1.xml": layout,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.HTML, `src="data:image/png;base64,`) {
		t.Error("图没有按 slide1.xml.rels 的 rId 内联成 data URI")
	}
	if !strings.Contains(got.HTML, `class="pv-tbl"`) || !strings.Contains(got.HTML, ">甲</td>") {
		t.Error("a:tbl 没画成表格，或格里的字丢了")
	}
	if !strings.Contains(got.HTML, "chart（预览不还原）") {
		t.Error("认不出的图框没画占位框")
	}
	if !strings.Contains(got.HTML, `background:#EFEFEF`) {
		t.Error("版式里的背景色没顺着继承链读出来")
	}
	holeNamed := false
	for _, w := range got.Warnings {
		if strings.Contains(w, "chart") {
			holeNamed = true
		}
	}
	if !holeNamed {
		t.Errorf("占位框那一族没在提示条里点名：%v", got.Warnings)
	}
}

// TestReadRendersSmartArtFromCachedDrawing 钉住真 PowerPoint 的 SmartArt 缓存链：
// dataN.xml 配对 drawingN.xml、形状/文字/配色/图片/隐藏形状各自按文件里的写法落地。
func TestReadRendersSmartArtFromCachedDrawing(t *testing.T) {
	got, err := Read(pptxDiagramFixture(t, true))
	if err != nil {
		t.Fatal(err)
	}
	for _, need := range []string{
		`class="pv-diagram"`, `class="pv-diagram-shape"`, `class="pv-diagram-img"`,
		`src="data:image/png;base64,`, `EOL产品`, `background:#C00000`, `color:#FFFFFF`,
		`text-align:center`, `font-weight:700`, `clip-path:polygon(`, `pv-vcenter`,
	} {
		if !strings.Contains(got.HTML, need) {
			t.Errorf("SmartArt 缓存绘制的 HTML 缺 %q", need)
		}
	}
	for _, forbidden := range []string{
		`diagram（预览不还原）`, `另一份缓存`, `不该出现`,
	} {
		if strings.Contains(got.HTML, forbidden) {
			t.Errorf("SmartArt 缓存里混进了 %q", forbidden)
		}
	}
	for _, w := range got.Warnings {
		if strings.Contains(w, "diagram") {
			t.Errorf("缓存能画却还在提示条里把 diagram 判成不还原：%s", w)
		}
	}
	// 空形状那一族：只挂着一枚读不到的图标、本身无填充无线条无文字的形状整枚不画。
	// 落了空 div 会压在文字上方把命中测试让给自己（真件「服务介绍.pptx」第 2 页实测）。
	// 图片填充那一族：spPr 自己声明了 blipFill 之后，dsp:style 的 fillRef 必须让位，
	// 否则一枚不透明的底色会盖在缓存图上（真件第 6/7 页的图标就是靠这条不遮文字）。
	// 缓存把行首缩进写成 a:t 里的空格，HTML 默认吃掉：文字要带 pre-wrap 落出去，空格一个不许少。
	if !strings.Contains(got.HTML, `style="white-space:pre-wrap"`) {
		t.Error("SmartArt 文字没保住前导空格（缺 white-space:pre-wrap）")
	}
	if !strings.Contains(got.HTML, "   EOL产品") {
		t.Error("SmartArt 文字里那三枚前导空格被吃掉了")
	}
	if n := strings.Count(got.HTML, "background:#C00000"); n != 2 {
		t.Errorf("fillRef 底色画了 %d 次，期望 2 次（折线与文字块；带 blipFill 的那枚不该吃 style 底色）", n)
	}
	if !strings.Contains(got.HTML, "background:#00FF00") {
		t.Error("spPr 自带的 solidFill 没画出来：style 的 fillRef 把显式底色顶掉了")
	}
	// 只剩一枚读不到的图标时连描边都不画：那圈线会横切底下的文字（真件第 6/7 页）。
	if strings.Contains(got.HTML, "读不到的图标带描边") {
		t.Error("缓存图名的形状落了 HTML")
	}
	if n := strings.Count(got.HTML, `border:1px solid #FFFFFF`); n != 0 {
		t.Errorf("画了 %d 次 #FFFFFF 描边，期望 0 次（带描边那枚图标读不到，整枚不该出现）", n)
	}
	if n := strings.Count(got.HTML, `class="pv-diagram-shape"`); n != 4 {
		t.Errorf("SmartArt 画了 %d 枚形状，期望 4 枚（隐藏那枚、两枚读不到图标的图标、那枚什么都没有的都该跳过）", n)
	}
	var imgWarn bool
	for _, w := range got.Warnings {
		if strings.Contains(w, "SmartArt 缓存图有 2 枚图片部件读不到") {
			imgWarn = true
		}
	}
	if !imgWarn {
		t.Errorf("读不到的缓存图标没在提示条里点名：%v", got.Warnings)
	}
	if got.Words < 5 {
		t.Errorf("SmartArt 形状里的文字没数进 Words：%d", got.Words)
	}
}

// TestReadFallsBackWhenSmartArtDrawingMissing 负向对照：撤掉配对的 drawing1.xml 后必须回到占位框，
// 证明上一条不是「不管有没有缓存都写死一坨 HTML」。
func TestReadFallsBackWhenSmartArtDrawingMissing(t *testing.T) {
	got, err := Read(pptxDiagramFixture(t, false))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.HTML, "diagram（预览不还原）") || !strings.Contains(got.HTML, `class="pv-hole"`) {
		t.Error("SmartArt 缓存撤掉后没回到占位框")
	}
	if strings.Contains(got.HTML, `class="pv-diagram"`) {
		t.Error("没有缓存绘制部件却仍画出 SmartArt 容器")
	}
	found := false
	for _, w := range got.Warnings {
		if strings.Contains(w, "缓存绘制部件读不到或解析失败") {
			found = true
		}
	}
	if !found {
		t.Errorf("缺缓存没在提示条里点名：%v", got.Warnings)
	}
}

func TestReadNamesMissingPictureBytes(t *testing.T) {
	rels := []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rIdImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/gone.png"/></Relationships>`)
	got, err := Read(pptxFixture(t, map[string][]byte{"ppt/slides/_rels/slide1.xml.rels": rels}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.HTML, "图片（读不到）") {
		t.Error("图字节取不到却画了一枚破图")
	}
}

func TestReadConnectorRotationIsSingle(t *testing.T) {
	got, err := Read(pptxFixture(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	lineAt := strings.Index(got.HTML, `class="pv-shape pv-shape-cxnSp pv-line"`)
	if lineAt < 0 {
		t.Fatal("线没走端点旋转那一支")
	}
	tagEnd := strings.Index(got.HTML[lineAt:], `>`)
	if tagEnd < 0 {
		t.Fatal("线的开始标签没收尾")
	}
	lineTag := got.HTML[lineAt : lineAt+tagEnd]
	if strings.Contains(lineTag, "transform:rotate") {
		t.Error("线既在端点里转过又套了 CSS rotate：转了两遍")
	}
	if strings.Contains(lineTag, "border:") {
		t.Error("连接线被套了一圈矩形描边")
	}
	if !strings.Contains(got.HTML, "<line ") {
		t.Error("连接线没有画成 SVG line")
	}
}

func TestReadInlinesPictureFromSlideLocalMedia(t *testing.T) {
	for _, tc := range []struct {
		name, target, part string
	}{
		{"slides", "media/image1.png", "ppt/slides/media/image1.png"},
		{"layouts", "../slideLayouts/media/image1.png", "ppt/slideLayouts/media/image1.png"},
	} {
		rels := []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rIdImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="` + tc.target + `"/></Relationships>`)
		got, err := Read(pptxFixture(t, map[string][]byte{
			"ppt/slides/_rels/slide1.xml.rels": rels,
			tc.part:                            []byte{0x89, 0x50, 0x4e, 0x47},
		}))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !strings.Contains(got.HTML, `src="data:image/png;base64,`) {
			t.Errorf("%s: 关系表指向 %s，图却没内联", tc.name, tc.part)
		}
		if strings.Contains(got.HTML, "图片（读不到）") {
			t.Errorf("%s: 包里明明有图，纸面仍画了缺图占位框", tc.name)
		}
		for _, w := range got.Warnings {
			if strings.Contains(w, "图片「图」") && strings.Contains(w, "读不到") {
				t.Errorf("%s: 缺图警告没消掉：%s", tc.name, w)
			}
		}
	}
}

func TestReadDrawsZeroHeightConnectorAndResolvesThemeColors(t *testing.T) {
	theme := `<?xml version="1.0"?><a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:themeElements><a:clrScheme name="Office"><a:dk1><a:sysClr val="windowText" lastClr="000000"/></a:dk1><a:lt1><a:sysClr val="window" lastClr="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="44546A"/></a:dk2><a:lt2><a:srgbClr val="E7E6E6"/></a:lt2><a:accent1><a:srgbClr val="4472C4"/></a:accent1></a:clrScheme></a:themeElements></a:theme>`
	master := `<?xml version="1.0"?><p:sldMaster xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1"/></p:sldMaster>`
	slide := strings.Replace(slide1XML, `<a:ext cx="3810000" cy="1016000"/>`, `<a:ext cx="3810000" cy="0"/>`, 1)
	slide = strings.Replace(slide, `<a:srgbClr val="FFCC00"/>`, `<a:schemeClr val="accent1"><a:shade val="50000"/></a:schemeClr>`, 1)
	slide = strings.Replace(slide, `<a:srgbClr val="C00000"/>`, `<a:schemeClr val="tx1"/>`, -1)
	got, err := Read(pptxFixture(t, map[string][]byte{
		"ppt/slides/slide1.xml":             []byte(slide),
		"ppt/theme/theme1.xml":              []byte(theme),
		"ppt/slideMasters/slideMaster1.xml": []byte(master),
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range got.Warnings {
		if strings.Contains(w, "宽或高为 0") {
			t.Errorf("零高直线被当成坏形状丢掉：%s", w)
		}
	}
	for _, need := range []string{
		`width:400.0px;height:1.0px`, `<line `, `stroke="#000000"`, `background:#223962`,
	} {
		if !strings.Contains(got.HTML, need) {
			t.Errorf("画布 HTML 缺 %q", need)
		}
	}
}

func TestReadStillSkipsZeroWidthOrdinaryShape(t *testing.T) {
	slide := strings.Replace(slide1XML, `<a:ext cx="1524000" cy="1524000"/>`, `<a:ext cx="0" cy="1524000"/>`, 1)
	got, err := Read(pptxFixture(t, map[string][]byte{"ppt/slides/slide1.xml": []byte(slide)}))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range got.Warnings {
		if strings.Contains(w, "形状「圆」的宽或高为 0") {
			found = true
		}
	}
	if !found {
		t.Errorf("零宽的圆没被点名跳过：%v", got.Warnings)
	}
	if strings.Contains(got.HTML, "border-radius:50%") {
		t.Error("零宽的圆仍被画到画布上")
	}
}

func TestReadRejectsMissingPresentation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.pptx")
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("hello.txt")
	_, _ = w.Write([]byte("hello"))
	_ = zw.Close()
	_ = f.Close()
	if _, err := Read(path); err == nil {
		t.Error("包里没有 ppt/presentation.xml 却读成功了")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
