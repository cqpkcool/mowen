// 夹具：在内存里造一份**结构真实**的 .pptx。
//
// 为什么不直接拿真稿子当夹具：契约测试钉的是「文件里写了 X，预览就得是 Y」这一条单因，
// 而一份真稿子一次带着几百个自由度——任何一处改动都可能把无关的断言碰红，
// 红了还得分清是判据错了还是稿子又变了。
//
// 但真稿子在这一族里同样有位置，而且位置是承重的：本轮跑 .mowen 那份《服务介绍》炸出来的
// 五个错（通道值写成十进制、灰阶只回两位 hex、fontRef 写的是 "minor" 这个 token 而不是数字、
// idx="0" 的「这一档什么都不取」被当成「取第一条」、bgRef 的 1001 基编号）没有一个能从规范复述里
// 想到——它们全是「文件实际怎么写」的形状。所以 style_test.go 里那几条回归用例照抄的
// 就是那一份稿子里的真 XML 片段（含真主题的那三组样式表），出处写在用例的注释里。
package slideproc

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

const slideNS = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
	`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
	`xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`

// 关系编号的分配（夹具与用例都照这一份，别在测试里现编再撞号）：
//   - presentation.xml.rels：rId1..rIdN 给幻灯片（sldIdLst 吃它），rId100 给母版。
//     版式**不**挂在这里——它的关系在母版那侧。
//   - slideN.xml.rels：rId1 给版式，rId2 起按 part 名排序给 media（第一枚是 rId2），
//     rId50 起留给用例自己写。
//   - slideLayout1.xml.rels：rId1 给母版。
//   - slideMaster1.xml.rels：rId1 给 theme，rId2 给版式（母版的 sldLayoutIdLst 吃的就是这条）。
const (
	fxRelMaster       = "rId100"
	fxRelMasterLayout = "rId2"
	fxRelSlideLay     = "rId1"
)

// fxMedia 是夹具里的包内媒体：键＝part 名，值＝字节。
// 按 part 名排序发号，两份不同的 map 也能拿到同一串 rId（测试里要钉的就是 rId 本身）。
type fx struct {
	// 画布。sldSz 为空且 omitSldSz 为假时写 16:9（12192000×6858000 EMU＝960×540 磅）。
	omitSldSz bool
	sldSz     string // 整段 <p:sldSz .../>，给特殊形状用（非法尺寸、非 16:9）
	presExtra string // 叠进 presentation.xml 的其余元素（defaultTextStyle、custShowLst…）

	theme string // a:theme 里的内容；空＝fxThemeOffice

	// 母版。占位符与装饰都写进 spTree，splitTree 自己分两拨。
	masterBg     string // <p:bg>…</p:bg>
	masterSpTree string
	masterClrMap string // <p:clrMap .../>；空＝不写这条元素（吃规范缺省那一份映射）
	masterTx     string // <p:txStyles>…</p:txStyles>

	// 版式。
	layoutBg     string
	layoutSpTree string
	// showMasterSp 是**版式根元素**（p:sldLayout）上的属性，与 type 并排。
	// nil＝不写这个属性（规范定为真）；写 "0" 就是不画母版装饰。
	showMasterSp *string

	slides []fxSlide
	media  map[string][]byte
	// show 写进**每一条** sldId 的 show 属性（"0"＝放映里整批跳过）。
	// 与 fxSlide.state 是两条独立开关，一个在放映序上、一个在幻灯片自己那侧。
	show string
}

// fxSlide 一张幻灯片。
type fxSlide struct {
	name     string // 相对 ppt/ 的 part 名；空＝按出现次序补 slides/slideN.xml
	state    string // p:sld@state（"hidden" 那一族）；空＝不写
	bg       string // <p:bg>…</p:bg>，整段原样进 p:cSld
	spTree   string
	extraRel string // 追加的关系条目（外链图、指到包外的 target）；rId 自己从 rId50 起写
}

// fxBuild 落一份 pptx 到临时目录，返回绝对路径。
func (f fx) build(t *testing.T) string {
	t.Helper()
	files := map[string]string{}
	order := []string{"[Content_Types].xml", "_rels/.rels", "docProps/core.xml",
		"ppt/presentation.xml", "ppt/_rels/presentation.xml.rels",
		"ppt/theme/theme1.xml",
		"ppt/slideMasters/slideMaster1.xml", "ppt/slideMasters/_rels/slideMaster1.xml.rels",
		"ppt/slideLayouts/slideLayout1.xml", "ppt/slideLayouts/_rels/slideLayout1.xml.rels"}

	mediaNames := make([]string, 0, len(f.media))
	for name := range f.media {
		mediaNames = append(mediaNames, name)
	}
	sort.Strings(mediaNames)

	slides := f.slides
	if len(slides) == 0 {
		// 缺省那一张**自带版面框**：不带框的占位符要吃版式/母版的继承，而缺省夹具没有那两层，
		// 于是它会被判成「整条链上都没有框」而不画 —— 冒烟用例就没东西可验了。
		slides = []fxSlide{{spTree: fxShape("title", fxBox(80, 50, 800, 90), "",
			fxP("", "", fxRun("标题", "")))}}
	}
	for i := range slides {
		if slides[i].name == "" {
			slides[i].name = fmt.Sprintf("slides/slide%d.xml", i+1)
		}
	}

	var sldIds, presRels strings.Builder
	for i, s := range slides {
		fmt.Fprintf(&sldIds, `<p:sldId id="%d" r:id="rId%d"%s/>`, 256+i, i+1, f.showAttr())
		fmt.Fprintf(&presRels, `<Relationship Id="rId%d" Type="%s/slide" Target="%s"/>`,
			i+1, relNS, s.name)
	}
	fmt.Fprintf(&presRels, `<Relationship Id="%s" Type="%s/slideMaster" Target="slideMasters/slideMaster1.xml"/>`,
		fxRelMaster, relNS)

	sz := `<p:sldSz cx="12192000" cy="6858000"/>`
	switch {
	case f.sldSz != "":
		sz = f.sldSz
	case f.omitSldSz:
		sz = ""
	}
	// 顶层元素的次序照 CT_Presentation（sldMasterIdLst → sldIdLst → sldSz → 其余）。
	// **版式清单不在这里**：p:sldLayoutIdLst 是母版的子元素，presentation.xml 里没有它，
	// 本机的真稿子与 ECMA-376 在这上一条一致。
	files["ppt/presentation.xml"] = xmlHead + fmt.Sprintf(
		`<p:presentation %s><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="%s"/></p:sldMasterIdLst>`+
			`<p:sldIdLst>%s</p:sldIdLst>%s%s</p:presentation>`,
		slideNS, fxRelMaster, sldIds.String(), sz, f.presExtra)
	files["ppt/_rels/presentation.xml.rels"] = relsHead + presRels.String() + relsTail

	files["ppt/theme/theme1.xml"] = xmlHead + `<a:theme ` + slideNS + ` name="夹具"><a:themeElements>` +
		f.themeOrDefault() + `</a:themeElements></a:theme>`

	cm := ""
	if f.masterClrMap != "" {
		cm = f.masterClrMap
	}
	files["ppt/slideMasters/slideMaster1.xml"] = xmlHead + fmt.Sprintf(
		`<p:sldMaster %s><p:cSld>%s<p:spTree>`+nvGrp+f.masterSpTree+`</p:spTree></p:cSld>%s`+
			`<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="%s"/></p:sldLayoutIdLst>`+
			`<p:txStyles>%s</p:txStyles></p:sldMaster>`,
		slideNS, f.masterBg, cm, fxRelMasterLayout, f.masterTx)
	files["ppt/slideMasters/_rels/slideMaster1.xml.rels"] = relsHead +
		fmt.Sprintf(`<Relationship Id="rId1" Type="%s/theme" Target="../theme/theme1.xml"/>`, relNS) +
		fmt.Sprintf(`<Relationship Id="%s" Type="%s/slideLayout" Target="../slideLayouts/slideLayout1.xml"/>`,
			fxRelMasterLayout, relNS) + relsTail

	// showMasterSp 是**版式根元素**的属性（CT_SlideLayout@showMasterSp，缺省为真），
	// 不是母版那条 sldLayoutId 上的：读错地方时这条开关静默失效，母版装饰照画。
	layoutAttrs := ""
	if f.showMasterSp != nil {
		layoutAttrs = fmt.Sprintf(` showMasterSp="%s"`, *f.showMasterSp)
	}
	files["ppt/slideLayouts/slideLayout1.xml"] = xmlHead + fmt.Sprintf(
		`<p:sldLayout %s type="title"%s><p:cSld>%s<p:spTree>`+nvGrp+f.layoutSpTree+`</p:spTree></p:cSld></p:sldLayout>`,
		slideNS, layoutAttrs, f.layoutBg)
	files["ppt/slideLayouts/_rels/slideLayout1.xml.rels"] = relsHead +
		fmt.Sprintf(`<Relationship Id="rId1" Type="%s/slideMaster" Target="../slideMasters/slideMaster1.xml"/>`, relNS) + relsTail

	var slideRels strings.Builder
	for i, name := range mediaNames {
		fmt.Fprintf(&slideRels, `<Relationship Id="rId%d" Type="%s/image" Target="../%s"/>`,
			i+2, relNS, strings.TrimPrefix(name, "ppt/"))
	}
	for _, s := range slides {
		sPart := "ppt/" + s.name
		files[sPart] = xmlHead + fmt.Sprintf(
			`<p:sld %s%s><p:cSld>%s<p:spTree>`+nvGrp+s.spTree+`</p:spTree></p:cSld></p:sld>`,
			slideNS, f.stateAttr(s.state), s.bg)
		// 关系表住在**那一页自己所在的目录**旁边（ppt/slides/_rels/slideN.xml.rels），
		// 不是 ppt/_rels/ 下：写错那儿时读侧查不到 slide→layout 那条关系，
		// 于是版式与母版整条继承链静默消失（症状是「占位符全没了」，而不是任何一条报错）。
		files[ooxml.RelPartPath(sPart)] = relsHead +
			fmt.Sprintf(`<Relationship Id="%s" Type="%s/slideLayout" Target="../slideLayouts/slideLayout1.xml"/>`,
				fxRelSlideLay, relNS) +
			slideRels.String() + s.extraRel + relsTail
	}

	// [Content_Types]：Default 跟着真包写（media 的扩展名有一个就要有一条，否则真 Office 打不开）。
	var ct strings.Builder
	ct.WriteString(xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>`)
	exts := map[string]bool{}
	for _, name := range mediaNames {
		i := strings.LastIndexByte(name, '.')
		if i < 0 {
			continue
		}
		e := name[i+1:]
		if exts[e] {
			continue
		}
		exts[e] = true
		fmt.Fprintf(&ct, `<Default Extension="%s" ContentType="%s"/>`, e, fxContentType(e))
	}
	ct.WriteString(`<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>`)
	for _, s := range slides {
		fmt.Fprintf(&ct, `<Override PartName="/ppt/%s" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, s.name)
	}
	ct.WriteString(`<Override PartName="/ppt/slideMasters/slideMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"/>`)
	ct.WriteString(`<Override PartName="/ppt/slideLayouts/slideLayout1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"/>`)
	ct.WriteString(`<Override PartName="/ppt/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>`)
	ct.WriteString(`</Types>`)
	files["[Content_Types].xml"] = ct.String()
	files["_rels/.rels"] = relsHead +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>` + relsTail
	files["docProps/core.xml"] = `<coreProperties/>`

	bin := make(map[string][]byte, len(files))
	for k, v := range files {
		bin[k] = []byte(v)
	}
	for k, v := range f.media {
		bin[k] = v
	}
	all := append([]string{}, order...)
	for _, s := range slides {
		all = append(all, "ppt/"+s.name, ooxml.RelPartPath("ppt/"+s.name))
	}
	all = append(all, mediaNames...)

	path := filepath.Join(t.TempDir(), "deck.pptx")
	if err := ooxml.Build(path, all, bin); err != nil {
		t.Fatalf("造夹具 pptx 失败：%v", err)
	}
	return path
}

func (f fx) stateAttr(state string) string {
	if state == "" {
		return ""
	}
	return ` state="` + state + `"`
}

func (f fx) showAttr() string {
	if f.show == "" {
		return ""
	}
	return ` show="` + f.show + `"`
}

// themeOrDefault 夹具的缺省主题。空串的语义是「用那一份抄自真稿子的 Office 主题」，
// 不是「没有主题」——后者要用 theme="<a:clrScheme/>" 这类显式残缺形状来造，
// 因为「缺 theme」这条判据（母版查不到主题 ⇒ 色板全空 ⇒ 颜色记进 tally）本身就得有两份对照。
func (f fx) themeOrDefault() string {
	if f.theme != "" {
		return f.theme
	}
	return fxThemeOffice
}

// ── 内容片段 ─────────────────────────────────────────────────────────

const (
	relNS    = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	xmlHead  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	relsHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`
	relsTail = `</Relationships>`
	nvGrp    = `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>`
)

// fxEmu 磅 → EMU（夹具在 Go 侧按磅写数字，落进 XML 才是文件的单位；
// 让用例直接写 EMU 会把「读侧的换算」和「写夹具的换算」混成同一个错）。
func fxEmu(pt float64) int64 { return int64(pt * 12700) }

// itoa 把 fxEmu 的积落成属性串：EMU 在文件里就是整数，用例侧不该自己拼浮点格式。
func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// fxBox 一枚 <a:xfrm>（绝对磅数换算成 EMU）。rot/flip 留给 fxBoxR。
func fxBox(x, y, w, h float64) string {
	return fxBoxR(x, y, w, h, 0, false, false)
}

// fxBoxR 带旋转与翻转的版面框。rot 是**度**（文件里写的是度的 60000 分之一）。
func fxBoxR(x, y, w, h float64, rot float64, flipH, flipV bool) string {
	a := ""
	if rot != 0 {
		a += fmt.Sprintf(` rot="%d"`, int(rot*60000))
	}
	if flipH {
		a += ` flipH="1"`
	}
	if flipV {
		a += ` flipV="1"`
	}
	return fmt.Sprintf(`<a:xfrm%s><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm>`,
		a, fxEmu(x), fxEmu(y), fxEmu(w), fxEmu(h))
}

// fxBoxEMU 一枚**照文件原样写 EMU** 的 <a:xfrm>。
//
// 真文件回归用例不能走 fxBox：那份稿子的 415636 磅算是 32.727244094488194，
// fxEmu 拿它乘回 12700 会截成 415635——夹具就和文件对不上了，
// 而这一族要钉的正是「文件里那串整数原样落进 HTML」。
func fxBoxEMU(x, y, cx, cy int64) string {
	return fmt.Sprintf(`<a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm>`, x, y, cx, cy)
}

// fxGeom 一枚预设轮廓；空串＝不写 prstGeom（普通形状，缺省按矩形画）。
func fxGeom(prst string, adj string) string {
	if prst == "" {
		return ""
	}
	lst := `<a:avLst/>`
	if adj != "" {
		lst = `<a:avLst><a:gd name="adj" fmla="val ` + adj + `"/></a:avLst>`
	}
	return `<a:prstGeom prst="` + prst + `">` + lst + `</a:prstGeom>`
}

// fxShape 一枚 p:sp。phType 为空＝普通文本框；spPr/style/paras 各自可空。
// 最后一枚入参是**段落**（零或多枚 <a:p>），外面那层 a:txBody 由 fxTx 补。
func fxShape(phType, spPr, style, paras string) string {
	return fxShapeID("2", "形状", phType, "", spPr, style, paras)
}

// fxShapeID 把 cNvPr 的 id/name 与 p:ph@idx 也交出去：一份版式上有三枚并排 obj 占位符，
// 只靠 type 分不开，那种形状只能由 idx 认。
// phType 与 phIdx 都为空＝**不写 p:ph**，那是「普通文本框」而不是「type 为空的占位符」——
// 后者要写一枚空的 `<p:ph/>`，见 fxShapeBarePh。
func fxShapeID(id, name, phType, phIdx, spPr, style, paras string) string {
	ph := ""
	if phType != "" || phIdx != "" {
		attrs := ""
		if phType != "" {
			attrs += ` type="` + phType + `"`
		}
		if phIdx != "" {
			attrs += ` idx="` + phIdx + `"`
		}
		ph = `<p:ph` + attrs + `/>`
	}
	return fxShapeNv(id, name, ph, spPr, style, fxTx(paras))
}

// fxShapeBarePh 一枚写着 `<p:ph/>` 的形状：老文件常只挂一个空 ph 而不带 type/idx，
// 规范把 type 的缺省定为 body。fxShapeID 那两个入参都空时整条 ph 不写，两者不能混，
// 所以这一档单开一个函数。
func fxShapeBarePh(id, name, spPr, style, paras string) string {
	return fxShapeNv(id, name, `<p:ph/>`, spPr, style, fxTx(paras))
}

// fxShapeNv 是 p:sp 的骨架：phRaw 是 nvPr 里那枚占位符（空＝普通形状），
// txBody 是**整枚 a:txBody**（要自己写 bodyPr 的属性时用它，只写段落用 fxShapeID）。
func fxShapeNv(id, name, phRaw, spPr, style, txBody string) string {
	ph := ""
	if phRaw != "" {
		ph = `<p:nvPr>` + phRaw + `</p:nvPr>`
	}
	if spPr == "" {
		spPr = `<p:spPr/>`
	} else {
		spPr = `<p:spPr>` + spPr + `</p:spPr>`
	}
	if txBody == "" {
		txBody = fxTx("")
	}
	return fmt.Sprintf(`<p:sp><p:nvSpPr><p:cNvPr id="%s" name="%s"/><p:cNvSpPr/>%s</p:nvSpPr>%s%s%s</p:sp>`,
		id, name, ph, spPr, style, txBody)
}

// fxStyle 一枚 p:style：四条引用原样给（写什么就是什么，包括 idx="0" 那一档「什么都不取」）。
func fxStyle(fillRef, lnRef, effectRef, fontRef string) string {
	return `<p:style>` + fillRef + lnRef + effectRef + fontRef + `</p:style>`
}

// fxRef 一条样式引用。两条形状都照真稿子写：元素前缀是 **a:**（真文件里
// p:style 下面挂的是 a:fillRef / a:lnRef / a:effectRef / a:fontRef，不是 p:），
// 第三枚入参是**整枚颜色元素**而不是色槽名——样式引用后面常带一串算子
// （`<a:schemeClr val="accent1"><a:shade val="15000"/></a:schemeClr>` 就是那份稿子的写法）。
//
// idx 是原样字符串：fillRef/lnRef/effectRef 是 1 基数字，fontRef 写的是 "major"/"minor"
// 这两个字面 token，bgRef 又是 1001 起——这几族编号本来就不是一套，这里不做任何加工。
func fxRef(name, idx, clr string) string {
	if clr == "" {
		return `<a:` + name + ` idx="` + idx + `"/>`
	}
	return `<a:` + name + ` idx="` + idx + `">` + clr + `</a:` + name + `>`
}

// fxSchemeOps 一枚带算子的色槽引用：fxSchemeOps("accent1", `<a:shade val="15000"/>`)。
func fxSchemeOps(val, ops string) string {
	return `<a:schemeClr val="` + val + `">` + ops + `</a:schemeClr>`
}

// fxBgRef 母版/版式那枚 p:bg。前缀与样式引用不同（这一处真是 p:bgRef），
// 编号也不同族：这里的 idx 是 1001 起，单开一个函数就是为了把这条写在用例脸上。
func fxBgRef(idx, clr string) string {
	if clr == "" {
		return `<p:bg><p:bgRef idx="` + idx + `"/></p:bg>`
	}
	return `<p:bg><p:bgRef idx="` + idx + `"><a:schemeClr val="` + clr + `"/></p:bgRef></p:bg>`
}

// fxFill 一枚 solidFill（颜色元素整段自己给，方便写 tint/alpha 那一串算子）。
func fxFill(clr string) string { return `<a:solidFill>` + clr + `</a:solidFill>` }
func fxRGB(hex string) string  { return `<a:srgbClr val="` + hex + `"/>` }
func fxScheme(val string) string {
	return `<a:schemeClr val="` + val + `"/>`
}

// fxLn 一枚描边；w 是**磅**（文件里是 EMU）。
func fxLn(w float64, clr string) string {
	return fmt.Sprintf(`<a:ln w="%d"><a:solidFill>%s</a:solidFill></a:ln>`, fxEmu(w), clr)
}

// fxRun 一个文本 run。rPr 里的内容原样进 <a:rPr>（sz/b/latin 这些由用例自己拼）。
func fxRun(text, rPr string) string {
	open := `<a:rPr lang="zh-CN"`
	if rPr != "" {
		open += ` ` + rPr
	}
	return `<a:r>` + open + `/>` + `<a:t>` + text + `</a:t></a:r>`
}

// fxP 一个段落。attrs 是 <a:pPr> 自己的属性（lvl/algn），inner 是它里的元素（buChar/lnSpc 那些）。
// 两者分开是有意的：拼成 <a:pPr lvl="1"></a:pPr> 也解析得过，但读侧取 Attr("lvl") 会取到空串，
// 于是「层级缩进」这一整族判据全都量不到。
func fxP(attrs, inner, runs string) string {
	if attrs != "" {
		attrs = " " + attrs
	}
	ppr := ""
	if attrs != "" || inner != "" {
		ppr = fmt.Sprintf("<a:pPr%s>%s</a:pPr>", attrs, inner)
	}
	return "<a:p>" + ppr + runs + "</a:p>"
}

// fxText 一枚只有文字的文本框（不带版面框；带版面框的用 fxShape 自己拼）。
func fxText(phType, text string) string {
	return fxShape(phType, "", "", fxP("", "", fxRun(text, "")))
}

// fxTx 段落串外面那一层 a:txBody（缺省 bodyPr/lstStyle 只在这里补一处）。
// 用例只写段落、不写这层壳是刻意的：真文件的形状确实是 `<p:sp><p:txBody><a:p>`，
// 让每处用例自己拼壳，就会有一处漏掉外壳而读侧静默读不到文字。
func fxTx(paras string) string {
	return `<p:txBody><a:bodyPr/><a:lstStyle/>` + paras + `</p:txBody>`
}

// fxBody 一枚整份写出来的 a:txBody：bodyPr 的属性（内边距、锚定、wrap）+ 段落。
// 与 fxTx 的分别是「要不要自己写 bodyPr」——两枚占位符要靠 lIns 区分谁被匹配上时就得用它。
func fxBody(bodyPr string, paras ...string) string {
	return `<p:txBody><a:bodyPr ` + bodyPr + `/><a:lstStyle/>` + strings.Join(paras, "") + `</p:txBody>`
}

// fxLst 一枚带**本形状自己那份 a:lstStyle** 的 a:txBody（六层文字链的第二层）。
// 元素次序照 CT_TextBody：bodyPr → lstStyle → 段落。写成段落之后的 lstStyle 解析得过，
// 但读侧的 FirstChild("lstStyle") 找的是直接子节点，次序错了用例只会红在「链上少一层」。
func fxLst(lstStyle string, paras ...string) string {
	return `<p:txBody><a:bodyPr/><a:lstStyle>` + lstStyle + `</a:lstStyle>` +
		strings.Join(paras, "") + `</p:txBody>`
}

// ── 图片与图框：形状外壳的另两型 ──────────────────────────────────────

// fxPic 一枚 p:pic。元素次序照 CT_Picture：nvPicPr → blipFill → spPr →（style）。
//
// 三处形状抄自那份真稿子（ppt/slides/slide3.xml）：引用挂在 <a:blip r:embed>，
// 版式框住在 <p:spPr><a:xfrm> 里（与 p:sp 同一条），而 cNvPr 的 id 是 328 那种大数。
// id 读侧用不上（只吃 name），所以这里固定写 7；name 传空串是**故意**留一档
// 「文件没给名字」，picHTML 那三行 label 分支要靠它才走得到。
func fxPic(name, spPr, blipFill string) string {
	if spPr == "" {
		spPr = `<p:spPr/>`
	} else {
		spPr = `<p:spPr bwMode="auto">` + spPr + `</p:spPr>`
	}
	return `<p:pic><p:nvPicPr><p:cNvPr id="7" name="` + name + `"/>` +
		`<p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr>` +
		`<p:blipFill>` + blipFill + `</p:blipFill>` + spPr + `</p:pic>`
}

// fxBlip 一条媒体引用。attr 是引用属性名（embed / link，落到 XML 带 r: 前缀）。
// 传空串＝写一枚**不带任何引用**的 <a:blip/>——那是「这张图没有引用」那一档，
// 与「属性写着而值为空」（`fxBlipRaw`）不是一回事，两档在 objects.go 里走的是两条账。
func fxBlip(attr, rid string) string {
	if attr == "" {
		return `<a:blip/>`
	}
	return `<a:blip r:` + attr + `="` + rid + `"/>`
}

// fxBlipRaw 原样拼一枚 a:blip：属性串与里面的元素都自己给。
// 真稿子里那一枚写的是 `<a:blip r:embed="rId1" cstate="print"><a:clrChange>…</a:clrChange></a:blip>`，
// 引用只是它属性里的一个，夹具不能只支持最干净的那种写法。
func fxBlipRaw(attrs, inner string) string {
	if inner == "" {
		return `<a:blip` + fxSp(attrs) + `/>`
	}
	return `<a:blip` + fxSp(attrs) + `>` + inner + `</a:blip>`
}

// fxSrcRect 裁切四边（千分比×100），**只写非零的那几条**。
// 真稿子里三种形状都有：<a:srcRect/>（一处没裁）、<a:srcRect t="14103"/>（只切上边）、
// 以及四条全写。四条都写死会让「属性没写时补 0」这一支永远走不到。
func fxSrcRect(l, t, r, b int) string {
	a := ""
	for _, kv := range []struct {
		k string
		v int
	}{{"l", l}, {"t", t}, {"r", r}, {"b", b}} {
		if kv.v != 0 {
			a += fmt.Sprintf(` %s="%d"`, kv.k, kv.v)
		}
	}
	return `<a:srcRect` + a + `/>`
}

// fxStretch 裁切之外那一条：<a:stretch><a:fillRect/></a:stretch>，
// 意思是「剩下的那块铺满版面框」。真稿子每枚图都带着它，夹具照一份真的写。
func fxStretch() string { return `<a:stretch><a:fillRect/></a:stretch>` }

// fxFrame 一枚 p:graphicFrame。
//
// 版面框挂在它**自己下面**（<p:xfrm>，slide19.xml 原样），不在 <p:spPr> 里——那是 p:sp 的写法。
// 照 p:sp 造这一枚的话读侧 FirstChild("xfrm") 取不到，症状不是报错而是整张表格被判成
// 「链上没有版面框」从而凭空消失。xfrm 传空串＝整条不写（那是 noGeom 那一档的夹具）。
func fxFrame(name, phType, uri, inner, xfrm string) string {
	ph := ""
	if phType != "" {
		ph = `<p:ph type="` + phType + `"/>`
	}
	return `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="210" name="` + name + `"/>` +
		`<p:cNvGraphicFramePr><a:graphicFrameLocks noGrp="1"/></p:cNvGraphicFramePr>` +
		`<p:nvPr>` + ph + `</p:nvPr></p:nvGraphicFramePr>` +
		xfrm + `<a:graphic><a:graphicData uri="` + uri + `">` + inner + `</a:graphicData></a:graphic></p:graphicFrame>`
}

// fxFrameBox 图框那一枚版面框：它与 p:graphicFrame **同级**（真文件写的是 <p:xfrm>，见 slide19.xml）。
// 读侧按 local 取名，所以 <a:xfrm> 也解析得过——写全 p: 只为了这份夹具仍是一份真 Office 打得开的文件，
// 而 fxBox 那一支照 p:sp/p:pic 的写法住在 spPr 里面。
func fxFrameBox(x, y, w, h float64) string {
	return fmt.Sprintf(`<p:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></p:xfrm>`,
		fxEmu(x), fxEmu(y), fxEmu(w), fxEmu(h))
}

// graphicData 那一族的名字就是 uri 的最后一段（objects.go 的 uriOf，先 ToLower 再取尾）。
//
// 出处分两拨，别混着当同一件事：**table 与 diagram 是那份真稿子里真出现过的**
// （slide19.xml 等共 12 处表格、6 处 SmartArt）；chart/video/media/ole/math 五条这份稿子里没有，
// 只是照 objects.go 那六个 switch 分支造的对照——它们能证的只有「尾巴命中分支 ⇒ 留占位并点名」，
// 不能当成「真文件就是这么写」的证据。最后一条是「谁都认不出」那一档，名字本来就该是全小写，
// 免得读起来像在要求原样大小写（页面上写的永远是小写尾巴）。
const (
	fxURITable   = "http://schemas.openxmlformats.org/drawingml/2006/table"
	fxURIChart   = "http://schemas.openxmlformats.org/drawingml/2006/chart"
	fxURIDiagram = "http://schemas.openxmlformats.org/drawingml/2006/diagram"
	fxURIVideo   = "http://schemas.openxmlformats.org/drawingml/2006/video"
	fxURIMedia   = "http://schemas.openxmlformats.org/drawingml/2006/media"
	fxURIOle     = "http://schemas.openxmlformats.org/presentationml/2006/ole"
	fxURIMath    = "http://schemas.openxmlformats.org/officeDocument/2006/math"
	fxURIUnknown = "http://example.org/schemas/mysteryshape"
)

// fxCxn 一枚 p:cxnSp（连接线），外壳照抄 slide10.xml：nv 元素是 p:nvCxnSpPr，
// 版面框与描边仍住在 <p:spPr> 里（与 p:sp 同一条），而且它**没有 txBody**。
// 少了 txBody 这一枚才是连接线：有了它 kind 会被 contentKind 改判成 text，画法就不是那一根线了。
func fxCxn(name, spPr string) string {
	if spPr == "" {
		spPr = `<p:spPr/>`
	} else {
		spPr = `<p:spPr>` + spPr + `</p:spPr>`
	}
	return `<p:cxnSp><p:nvCxnSpPr><p:cNvPr id="13" name="` + name + `"/><p:cNvCxnSpPr/>` +
		`<p:nvPr/></p:nvCxnSpPr>` + spPr + `</p:cxnSp>`
}

// fxTbl 一张 a:tbl。元素次序照 CT_Table：tblPr → tblGrid → 行（写反了读侧按 local 取，
// 照样解析得过，但真 Office 会判这份包损坏，红了就分不清是判据错还是夹具错）。
// styleID 非空＝写一条 tableStyleId（slide19 那份写的是 {5C22544A-…1C3A}）：
// 这一层只数「文件里有没有」，那一套表样式不套用。
func fxTbl(styleID string, cols []int64, rows ...string) string {
	pr := `<a:tblPr firstRow="1" bandRow="1">`
	if styleID == "" {
		pr = `<a:tblPr firstRow="1" bandRow="1"/>`
	} else {
		pr += `<a:tableStyleId>` + styleID + `</a:tableStyleId></a:tblPr>`
	}
	var grid strings.Builder
	for _, w := range cols {
		grid.WriteString(`<a:gridCol w="` + itoa(w) + `"/>`)
	}
	return `<a:tbl>` + pr + `<a:tblGrid>` + grid.String() + `</a:tblGrid>` +
		strings.Join(rows, "") + `</a:tbl>`
}

// fxRow 一行。h 是**磅**（落文件换 EMU），传 0＝不写 h 属性。
func fxRow(h float64, cells ...string) string {
	a := ""
	if h != 0 {
		a = fmt.Sprintf(` h="%d"`, fxEmu(h))
	}
	return `<a:tr` + a + `>` + strings.Join(cells, "") + `</a:tr>`
}

// fxTc 一格。三段属性各有各的住处，分开给是因为它们在文件里就住在三个地方，
// 而读侧取错任何一处都不报错、只静默少画一格：
//   - attrs 落在 **<a:tc> 上**（gridSpan/rowSpan/hMerge/vMerge，CT_TableCell 的属性）；
//   - tcPr 落在 <a:tcPr> 上（anchor/marL…，CT_TableCellProperties 的属性）；
//   - fill 落在 <a:tcPr> **里面**（solidFill 那一族）。
func fxTc(attrs, tcPr, fill, paras string) string {
	pr := `<a:tcPr/>`
	if tcPr != "" || fill != "" {
		pr = `<a:tcPr` + fxSp(tcPr) + `>` + fill + `</a:tcPr>`
	}
	return `<a:tc` + fxSp(attrs) + `><a:txBody><a:bodyPr/><a:lstStyle/>` + paras +
		`</a:txBody>` + pr + `</a:tc>`
}

// fxSp 属性串往前缀一个空格（空串就什么都不加）：拼 XML 片段时最容易错的就是这个分隔符，
// 少了它写出来是 `<a:tcgridSpan="2">`，解析得过却读不到任何属性。
func fxSp(attrs string) string {
	if attrs == "" {
		return ""
	}
	return " " + attrs
}

// ── 取读数 ───────────────────────────────────────────────────────────

// fxDeck 拿夹具建好的 deck（读侧状态，不含任何一张幻灯片的解析结果）。
func fxDeck(t *testing.T, f fx) *deck {
	t.Helper()
	a, err := ooxml.Open(f.build(t))
	if err != nil {
		t.Fatalf("打开夹具失败：%v", err)
	}
	d, err := openDeck(a, DefaultMaxShapes)
	if err != nil {
		t.Fatalf("读放映序失败：%v", err)
	}
	return d
}

// fxModel 第 1 张幻灯片的读数（结构层，直接读 shape 的字段，不靠 HTML 字符串猜）。
func fxModel(t *testing.T, f fx) *slideModel {
	t.Helper()
	d := fxDeck(t, f)
	m, err := loadSlide(d, d.slides[0], 1)
	if err != nil {
		t.Fatalf("读第 1 张失败：%v", err)
	}
	return m
}

// fxRender 整份渲染。缺省闸（DefaultMaxSlides/DefaultMaxShapes）走的就是 Render 那条真路。
func fxRender(t *testing.T, f fx) *Viewed {
	t.Helper()
	return fxRenderOpts(t, f, Options{})
}

func fxRenderOpts(t *testing.T, f fx, o Options) *Viewed {
	t.Helper()
	v, err := Render(f.build(t), o)
	if err != nil {
		t.Fatalf("渲染失败：%v", err)
	}
	return v
}

// shape0 第 1 枚形状，并在读不到时把已有形状的名字点名（红起来才知道差在哪一枚）。
func shape0(t *testing.T, m *slideModel) shape {
	t.Helper()
	if len(m.shapes) == 0 {
		t.Fatal("这张幻灯片一枚形状都没有")
	}
	return m.shapes[0]
}

func onlyShape(t *testing.T, m *slideModel) shape {
	t.Helper()
	if len(m.shapes) != 1 {
		t.Fatalf("期望一枚形状，读到 %d 枚（名字：%s）", len(m.shapes), shapeNames(m))
	}
	return m.shapes[0]
}

func shapeNames(m *slideModel) string {
	var out []string
	for _, s := range m.shapes {
		out = append(out, fmt.Sprintf("%s/%s", s.name, s.kind))
	}
	return strings.Join(out, ", ")
}

// byName 按文件里写着的形状名找那一枚（夹具给每枚形状各自的名字，红起来时报得出是哪一枚）。
func byName(t *testing.T, m *slideModel, name string) shape {
	t.Helper()
	for _, s := range m.shapes {
		if s.name == name {
			return s
		}
	}
	t.Fatalf("没有名叫 %q 的形状，读到：%s", name, shapeNames(m))
	return shape{}
}

// hasName 上面那一条的布尔版：断言「这一枚整枚没画」时用得上。
func hasName(m *slideModel, name string) bool {
	for _, s := range m.shapes {
		if s.name == name {
			return true
		}
	}
	return false
}

// paraSeg HTML 里挂着某个锚点的那一段（从锚点属性起到它的 </p> 止；找不到回空串）。
//
// 页序与发号那一族的判据光看「锚点在不在」抓不到错：两页对调之后 s:1.p:1 照样存在，
// 里头的文字却换了张页。要判的是「这个锚点指的就是这段文字」。
func paraSeg(html, anchor string) string {
	i := strings.Index(html, `data-anchor="`+anchor+`"`)
	if i < 0 {
		return ""
	}
	rest := html[i:]
	if e := strings.Index(rest, "</p>"); e >= 0 {
		rest = rest[:e]
	}
	return rest
}

// hasWarn / noWarn 判「页面上说没说这句话」。警告是这一族的一半产出：
// 画不出来的东西不点名，「预览里没有」和「文件里本来就没有」在界面上就长得一样。
func hasWarn(v *Viewed, frag string) bool {
	for _, w := range v.Warnings {
		if strings.Contains(w, frag) {
			return true
		}
	}
	return false
}

func mustWarn(t *testing.T, v *Viewed, frag string) {
	t.Helper()
	if !hasWarn(v, frag) {
		t.Fatalf("警告里没有 %q\n实际：%s", frag, strings.Join(v.Warnings, " | "))
	}
}

func mustNotWarn(t *testing.T, v *Viewed, frag string) {
	t.Helper()
	if hasWarn(v, frag) {
		t.Fatalf("不该出现 %q，实际：%s", frag, strings.Join(v.Warnings, " | "))
	}
}

// fxContentType 媒体扩展名 → [Content_Types] 里那条 Default 的写法。
//
// 读侧**不吃这张表**（内联与否只看 ooxml.MediaMIME 按扩展名给的那一份名单，那是安全边界），
// 这里照样写全只为了夹具是一份「真 Office 打得开」的文件：少了 Default 的包在 PowerPoint 里
// 会直接判损坏，那时红了就分不清是判据错还是夹具错。
func fxContentType(ext string) string {
	if mime := ooxml.MediaMIME("x." + ext); mime != "" {
		return mime
	}
	switch strings.ToLower(ext) {
	case "emf":
		return "image/x-emf"
	case "wmf":
		return "image/x-wmf"
	}
	return "application/octet-stream"
}

// ── 主题：照《服务介绍.pptx》的 theme1.xml 抄的那一份 ──────────────────
//
// 只保留判据吃的那几条：clrScheme 的十二枚色槽、fontScheme 的两套西文与中文面孔、
// fmtScheme 的三组样式表。脚本字体（a:font script="Hans" 那十几条）不进判据，删掉；
// effectStyleLst 保留但压成空效果三条——真主题里那三条也确实有一条带 outerShdw，
// 而预览不画效果样式，只数「文件里有几处」，所以夹具留哪一型都不影响这一族的账。
//
// 这一份是**从真文件里抄的**，不是照规范复述的：复述会和自己实现的误解共享同一个错，
// 于是 fontRef idx="minor" 那种「文件实际怎么写」的形状就永远测不到。
var fxThemeOffice = `<a:clrScheme name="Office">` +
	`<a:dk1><a:sysClr val="windowText" lastClr="000000"/></a:dk1>` +
	`<a:lt1><a:sysClr val="window" lastClr="FFFFFF"/></a:lt1>` +
	`<a:dk2><a:srgbClr val="44546A"/></a:dk2>` +
	`<a:lt2><a:srgbClr val="E7E6E6"/></a:lt2>` +
	`<a:accent1><a:srgbClr val="4472C4"/></a:accent1>` +
	`<a:accent2><a:srgbClr val="ED7D31"/></a:accent2>` +
	`<a:accent3><a:srgbClr val="A5A5A5"/></a:accent3>` +
	`<a:accent4><a:srgbClr val="FFC000"/></a:accent4>` +
	`<a:accent5><a:srgbClr val="5B9BD5"/></a:accent5>` +
	`<a:accent6><a:srgbClr val="70AD47"/></a:accent6>` +
	`<a:hlink><a:srgbClr val="0563C1"/></a:hlink>` +
	`<a:folHlink><a:srgbClr val="954F72"/></a:folHlink>` +
	`</a:clrScheme>` +
	`<a:fontScheme name="Office">` +
	`<a:majorFont><a:latin typeface="Calibri Light"/><a:ea typeface="等线 Light"/><a:cs typeface=""/></a:majorFont>` +
	`<a:minorFont><a:latin typeface="Calibri"/><a:ea typeface="等线"/><a:cs typeface=""/></a:minorFont>` +
	`</a:fontScheme>` +
	`<a:fmtScheme name="Office">` +
	`<a:fillStyleLst>` +
	`<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>` +
	gradStyle(`<a:lumMod val="110000"/><a:tint val="67000"/>`,
		`<a:lumMod val="105000"/><a:tint val="73000"/>`,
		`<a:lumMod val="105000"/><a:tint val="81000"/>`) +
	gradStyle(`<a:satMod val="103000"/><a:lumMod val="102000"/><a:tint val="94000"/>`,
		`<a:satMod val="110000"/><a:lumMod val="100000"/><a:shade val="100000"/>`,
		`<a:lumMod val="99000"/><a:satMod val="120000"/><a:shade val="78000"/>`) +
	`</a:fillStyleLst>` +
	`<a:lnStyleLst>` + lnStyle(6350) + lnStyle(12700) + lnStyle(19050) + `</a:lnStyleLst>` +
	`<a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle>` +
	`<a:effectStyle><a:effectLst/></a:effectStyle>` +
	`<a:effectStyle><a:effectLst><a:outerShdw blurRad="57150" dist="19050" dir="5400000"/>` +
	`</a:effectLst></a:effectStyle></a:effectStyleLst>` +
	// 背景专用那一批：第一条是 solidFill（现行 Office 的形状），第三条才是渐变。
	// 编号折错时命中的是第三条 ⇒ 白底画成灰底 + 一条凭空的「渐变画成了纯色」。
	`<a:bgFillStyleLst>` +
	`<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>` +
	`<a:solidFill><a:schemeClr val="phClr"><a:tint val="95000"/><a:satMod val="170000"/></a:schemeClr></a:solidFill>` +
	gradStyle(`<a:tint val="93000"/><a:satMod val="150000"/><a:shade val="98000"/><a:lumMod val="102000"/>`,
		`<a:tint val="98000"/><a:satMod val="130000"/><a:shade val="90000"/><a:lumMod val="103000"/>`,
		`<a:shade val="63000"/><a:satMod val="120000"/>`) +
	`</a:bgFillStyleLst>` +
	`</a:fmtScheme>`

// fxPal 把上面那份主题单独解成一枚色板，交给只吃 palette 的那几处换算做单测
// （typeface / fontRefFamily / bgFillRef）——一条字体名不该逼着用例拆一整份包。
//
// 这枚色板的 clrMap 是空的：语义名（bg1/tx1）的映射表住在**母版**上而不是主题里，
// 所以要验 bg1→lt1 那一条得走 fxModel/fxRender，不能在这里递一个 bg1。
func fxPal(t *testing.T) *palette {
	t.Helper()
	raw := xmlHead + `<a:theme ` + slideNS + ` name="夹具"><a:themeElements>` +
		fxThemeOffice + `</a:themeElements></a:theme>`
	p := themePalette([]byte(raw))
	if len(p.slots) == 0 {
		t.Fatal("主题里一枚色槽都没解出来：夹具的 themeElements 形状变了")
	}
	return p
}

// gradStyle 一条三段渐变（Office 的 fillStyleLst 第 2、3 条与 bgFillStyleLst 第 3 条都是这个形状）。
func gradStyle(g1, g2, g3 string) string {
	return `<a:gradFill rotWithShape="1"><a:gsLst>` +
		`<a:gs pos="0"><a:schemeClr val="phClr">` + g1 + `</a:schemeClr></a:gs>` +
		`<a:gs pos="50000"><a:schemeClr val="phClr">` + g2 + `</a:schemeClr></a:gs>` +
		`<a:gs pos="100000"><a:schemeClr val="phClr">` + g3 + `</a:schemeClr></a:gs>` +
		`</a:gsLst><a:lin ang="5400000" scaled="0"/></a:gradFill>`
}

// lnStyle 一条描边样式；w 是 EMU（6350＝0.5 磅，12700＝1 磅，19050＝1.5 磅）。
func lnStyle(w int64) string {
	return fmt.Sprintf(`<a:ln w="%d" cap="flat" cmpd="sng" algn="ctr">`+
		`<a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/></a:ln>`, w)
}

// fxTxStyles 母版的三节文字默认。字号用 DrawingML 的**百分之一磅**（4400＝44 磅），
// 与 docx 的半磅写法差一倍——这条换算只在 hundredthsPt 那一处，夹具照文件写。
func fxTxStyles(titleSz, bodySz, otherSz int) string {
	lvl := func(sz int, extra string) string {
		return fmt.Sprintf(`<a:lvl1pPr%s><a:defRPr sz="%d"/></a:lvl1pPr>`, extra, sz)
	}
	return `<p:titleStyle>` + lvl(titleSz, ` algn="l"`) + `</p:titleStyle>` +
		`<p:bodyStyle>` + lvl(bodySz, ` algn="l"`) + `</p:bodyStyle>` +
		`<p:otherStyle>` + lvl(otherSz, "") + `</p:otherStyle>`
}

// ptWant 期望值落文本时的写法：与 ptCSS 同一条换算，但**独立算**（不叫 ptCSS），
// 这样「实现里把磅当半磅」这种错不会同时改掉期望值。
func ptWant(pt float64) string {
	return strings.TrimRight(strings.TrimRight(
		fmt.Sprintf("%.4f", pt), "0"), ".") + "pt"
}
