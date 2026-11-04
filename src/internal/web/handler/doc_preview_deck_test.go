package handler

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/xuri/excelize/v2"
)

// pptx 段落**样式**写侧接到 files/doc-format（deck 那一路）之后这一族的判据。
//
// 分工照 xlsx 那一本（doc_preview_style_test.go）切：引擎自己那一族验的是字节形状（币种、
// 元素归属、schema 次序），这一族验**这条 HTTP 链**——请求体里那十二枚键名能不能走到盘上、
// 每一枚「在场／缺席」在链上是否仍分得开、三族通道的互斥与按形拒绝、被拒时回 400 还是 500。
// 引擎绿而这条链红，症状是页面上那排钮按下去没反应。
//
// 判据一律两边看：盘上的 PresentationML（zip 里的字节）+ 版式 HTML 里那一段的内联样式。
// 只看前者证明不了「用户在预览里看得见」，只看后者会把「写进了 XML 但 PowerPoint 不认」
// 当成通过——两把尺子各查各的错法。
//
// 夹具沿用本层规矩：pptx 由 pptxIn（pptxgen.Build）现造，不手抄 PresentationML。

// deckParts 包里每个 part 的原始字节，按 part 名。
// 「其余段落一字不动」那条差分只能对着 zip 里的字节量：读侧会把两处折叠成同一个读数。
func deckParts(t *testing.T, path string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开包失败：%v", err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, zf := range zr.File {
		rc, oerr := zf.Open()
		if oerr != nil {
			t.Fatalf("读 part %s 失败：%v", zf.Name, oerr)
		}
		b, rerr := io.ReadAll(rc)
		_ = rc.Close()
		if rerr != nil {
			t.Fatalf("读 part %s 内容失败：%v", zf.Name, rerr)
		}
		out[zf.Name] = b
	}
	return out
}

// deckParaXML 第一张幻灯片里「含 needle 那枚字」的那一整段 <a:p>…</a:p>。
//
// 按文字找而不是抄段号：段号把测试和 pptxgen 的画法绑死（它多写一段空标题，这里就红得不明所以）。
// 回问 "<a:p>"（带右尖括号）而不是 "<a:p"——后者会命中 <a:pPr>，于是取到的是上一段的尾巴。
func deckParaXML(t *testing.T, path, needle string) string {
	t.Helper()
	raw := deckParts(t, path)["ppt/slides/slide1.xml"]
	if raw == nil {
		t.Fatalf("夹具里没有 ppt/slides/slide1.xml")
	}
	x := string(raw)
	i := strings.Index(x, needle)
	if i < 0 {
		t.Fatalf("slide1.xml 里找不到 %q：\n%s", needle, x)
	}
	s := strings.LastIndex(x[:i], "<a:p>")
	if s < 0 {
		t.Fatalf("%q 前面找不到 <a:p> 开标签：\n%s", needle, x)
	}
	e := strings.Index(x[i:], "</a:p>")
	if e < 0 {
		t.Fatalf("%q 后面找不到 </a:p>：\n%s", needle, x)
	}
	return x[s : i+e+len("</a:p>")]
}

// mustParaHas 那一段的字节里必须出现的写法（一枚都不许少：少一处就是页面点了没落盘）。
func mustParaHas(t *testing.T, para string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(para, w) {
			t.Errorf("那一段里没有 %s\n实际：%s", w, para)
		}
	}
}

// mustParaNot 那一段的字节里不许出现的写法（出现＝把没点名的属性顺手写了，或把取消读成了没给）。
func mustParaNot(t *testing.T, para string, notWants ...string) {
	t.Helper()
	for _, w := range notWants {
		if strings.Contains(para, w) {
			t.Errorf("那一段里不该有 %s\n实际：%s", w, para)
		}
	}
}

// deckParaCSS 版式 HTML 里那一段 p 的整串（开标签的 style 加上它里面每一枚 run 的 span）。
//
// 取到 `</p>` 为止而不是只取开标签：字符级那七枚住在 run 的 span 上，段落级那五枚住在 p 的
// style 上，两半都在这一串里，一条判据就够。锚点前后还写着别的属性，所以先把开标签收尾找出来。
func deckParaCSS(t *testing.T, h *WorkerHandler, name, anchor string) string {
	t.Helper()
	st, code, msg, data := docLayoutGET(t, h, "?path="+name)
	mustOK(t, st, code, msg, data)
	htmlStr := data.Str("html")
	i := strings.Index(htmlStr, `data-anchor="`+anchor+`"`)
	if i < 0 {
		t.Fatalf("版式 HTML 里找不到锚点 %s：%s", anchor, htmlStr)
	}
	e := strings.Index(htmlStr[i:], "</p>")
	if e < 0 {
		t.Fatalf("锚点 %s 那一段没有收尾：%s", anchor, htmlStr[i:])
	}
	return htmlStr[i : i+e]
}

func cssHas(t *testing.T, css string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(css, w) {
			t.Errorf("预览那一段的样式里没有 %s\n实际：%s", w, css)
		}
	}
}

func cssNotHas(t *testing.T, css string, notWants ...string) {
	t.Helper()
	for _, w := range notWants {
		if strings.Contains(css, w) {
			t.Errorf("预览那一段不该有 %s（点了取消却还画着）\n实际：%s", w, css)
		}
	}
}

// deckApplied 响应里 applied 的清单；空的时候响应里是 null，与改字那一路同形，所以把 null 当空。
func deckApplied(t *testing.T, data jsonx.Object) []string {
	t.Helper()
	arr, ok := data["applied"].([]any)
	if !ok {
		if data["applied"] == nil {
			return nil
		}
		t.Fatalf("applied 不是数组：%#v", data["applied"])
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		out = append(out, toStringOf(v))
	}
	return out
}

// mustEnvelope 三条写侧通道共用的那八个键——少一枚就是前端那份回执渲染不出或按不成形状。
func mustEnvelope(t *testing.T, data jsonx.Object) {
	t.Helper()
	for _, k := range []string{"path", "canUndo", "canRedo", "applied", "skipped", "warnings", "notes", "mtime"} {
		if !data.Has(k) {
			t.Errorf("响应信封缺键 %s（必须与 patch／cell 两路逐键相同）：%#v", k, data)
		}
	}
}

// TestDeckStyleWritesBothBanks 十二枚旋钮一次点齐：盘上是 DrawingML 的写法，画布上看得见。
//
// 盘上那串判的是「币种与归属」（sz 用百分之一磅、algn 用 ctr、符号落 buFont+buChar），
// 画布那串判的是「读侧认不认这一改动」。两串各查一类错：只量画布会把「写成了我们自家读得懂的
// 假币种」放过——PowerPoint 那边整枚属性不认，症状是页面上改了、放映时没改。
func TestDeckStyleWritesBothBanks(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d1.pptx")
	anchor := pptxAnchorFor(t, path, "收尾一句话")

	data := patchPOST(t, h, `{"path":"d1.pptx","deck":[{"anchor":"`+anchor+`","style":{`+
		`"bold":true,"italic":false,"underline":"double","strike":true,"size_pt":11,`+
		`"family":"思源黑体","color":"FF8800","align":"center","line_pct":150,`+
		`"space_before":6,"space_after":0,"bullet":true}}]}`)
	mustEnvelope(t, data)
	got := deckApplied(t, data)
	if len(got) != 1 || got[0] != anchor {
		t.Fatalf("applied 应为 [%s]（引擎把落点锚点原样报回），实际 %#v", anchor, got)
	}

	para := deckParaXML(t, path, "收尾一句话")
	mustParaHas(t, para,
		`b="1"`, `i="0"`, `u="dbl"`, `strike="sngStrike"`, `sz="1100"`,
		`<a:latin typeface="思源黑体"/>`, `srgbClr val="FF8800"`, `algn="ctr"`,
		`spcPct val="150000"`, `<a:spcBef><a:spcPts val="600"/></a:spcBef>`,
		`<a:spcAft><a:spcPts val="0"/></a:spcAft>`, `<a:buChar`)
	// 字号只许有一处：夹具那段本来就带一枚 sz，改动是**覆盖**不是再挂一枚。
	// 长第二枚的形状是 PowerPoint 取第一枚、我们取最后一枚，两边读数从此分叉。
	if n := strings.Count(para, `sz="`); n != 1 {
		t.Errorf("那一段里有 %d 枚 sz，应为 1（覆盖旧的，不是再挂一枚）：%s", n, para)
	}

	css := deckParaCSS(t, h, "d1.pptx", anchor)
	cssHas(t, css, "font-weight:700", "font-size:11pt", "text-decoration:underline",
		"line-through", "color:#ff8800", "text-align:center", "思源黑体",
		"line-height:150%", "margin-top:6pt", "ws-bu")
	// italic:false 是「明写不要斜体」，不是「没点名」：画布上不许出现斜体。
	cssNotHas(t, css, "font-style:italic")
	// space_after 落 0 是**明写没有空隙**，读侧那一条判据是「非 0 才发 margin」，所以这里应当没有。
	cssNotHas(t, css, "margin-bottom")

	// 快照：改之前那一份字节留在旁边，撤得回去这一步与 docx／xlsx 同价。
	if _, err := os.Stat(path + ".mowen-undo"); err != nil {
		t.Errorf("改动前没留快照（撤不回去）：%v", err)
	}
}

// TestDeckAbsentKeysLeaveWhatWasSet 第二笔只点名 bold，此前写过的字号与字色必须原样还在。
//
// 这一格钉的是 handler 那一条「键在场才给指针」的闸口在 HTTP 链上真的分得开：
// 把缺席的键摊成零值（""／0／false）发下去，症状是「点了加粗，字号回默认、颜色被抹平」，
// 而响应回 200、applied 里那条锚点亮堂堂写着。
func TestDeckAbsentKeysLeaveWhatWasSet(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d2.pptx")
	anchor := pptxAnchorFor(t, path, "要点甲")

	patchPOST(t, h, `{"path":"d2.pptx","deck":[{"anchor":"`+anchor+`","style":`+
		`{"size_pt":20,"color":"00FF00"}}]}`)
	before := deckParaXML(t, path, "要点甲")
	mustParaHas(t, before, `sz="2000"`, `srgbClr val="00FF00"`)
	// 隔壁那一段的字节先抄一份：这一条通道的落点只有被点名的那一段，别的一段都不该被重排。
	neighbour := deckParaXML(t, path, "收尾一句话")

	patchPOST(t, h, `{"path":"d2.pptx","deck":[{"anchor":"`+anchor+`","style":{"bold":true}}]}`)
	after := deckParaXML(t, path, "要点甲")
	mustParaHas(t, after, `b="1"`, `sz="2000"`, `srgbClr val="00FF00"`)
	// 没点名的斜体／删除线／下划线一律不许出现（缺席＝不动，而这一族里它们本来就没写过）。
	mustParaNot(t, after, `i="`, `u="`, `strike="`)

	if got := deckParaXML(t, path, "收尾一句话"); got != neighbour {
		t.Errorf("改这一段时把隔壁那一段也重写了\n改前：%s\n改后：%s", neighbour, got)
	}
}

// TestDeckCancelIsWrittenNotDeleted 取消（空串／false）是**明写没有**，不是把属性删掉。
//
// 删属性会把决定权交回母版与主题，而母版常把标题定成粗体——症状是「点了取消加粗，它反而更粗了」。
// 所以这一格两头判：盘上是 b="0"／u="none" 而不是没有这枚属性；画布上那条读数真的消失了。
// algn 是唯一反向的一档（DrawingML 没有 algn="l 以外的取消写法），空串就是删属性。
func TestDeckCancelIsWrittenNotDeleted(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d3.pptx")
	anchor := pptxAnchorFor(t, path, "收尾一句话")

	patchPOST(t, h, `{"path":"d3.pptx","deck":[{"anchor":"`+anchor+`","style":{`+
		`"bold":true,"underline":"single","color":"FF0000","align":"center"}}]}`)
	mustParaHas(t, deckParaXML(t, path, "收尾一句话"),
		`b="1"`, `u="sng"`, `srgbClr val="FF0000"`, `algn="ctr"`)

	patchPOST(t, h, `{"path":"d3.pptx","deck":[{"anchor":"`+anchor+`","style":{`+
		`"bold":false,"underline":"","color":"","align":""}}]}`)
	para := deckParaXML(t, path, "收尾一句话")
	mustParaHas(t, para, `b="0"`, `u="none"`)
	mustParaNot(t, para, `algn=`, `srgbClr val="FF0000"`)

	css := deckParaCSS(t, h, "d3.pptx", anchor)
	cssNotHas(t, css, "font-weight:700", "text-decoration", "color:#ff0000", "text-align")
}

// TestDeckBadValueLeavesFileUntouched 取值不在册整批不落，而且报的是 400 不是 500。
//
// 两条各管一头：不落盘管的是「半批落地」（用户以为整批都改完了）；400 管的是归因——
// 回 500 会让人以为预览页坏了，而真因是他给的值不成形。
func TestDeckBadValueLeavesFileUntouched(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d4.pptx")
	anchor := pptxAnchorFor(t, path, "要点甲")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	for name, body := range map[string]string{
		"色号不成形":  `{"path":"d4.pptx","deck":[{"anchor":"` + anchor + `","style":{"color":"zzz"}}]}`,
		"字号越界":   `{"path":"d4.pptx","deck":[{"anchor":"` + anchor + `","style":{"size_pt":900}}]}`,
		"下划线不在册": `{"path":"d4.pptx","deck":[{"anchor":"` + anchor + `","style":{"underline":"wavy"}}]}`,
		"对齐不在册":  `{"path":"d4.pptx","deck":[{"anchor":"` + anchor + `","style":{"align":"middle"}}]}`,
		"锚点不存在":  `{"path":"d4.pptx","deck":[{"anchor":"s:9.p:9","style":{"bold":true}}]}`,
	} {
		st, code, msg, _ := docFormatPOST(t, h, body)
		if st == 200 {
			t.Errorf("%s：该 400 却成功了（%s）", name, body)
			continue
		}
		if !strings.Contains(msg, "文件未改动") {
			t.Errorf("%s：拒绝语该点名文件没动，实际 code=%s msg=%q", name, code, msg)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(before, after) {
			t.Errorf("%s：被拒的这一次碰了盘", name)
			return
		}
	}
}

// TestDeckBatchIsAllOrNone 同批里一条不成形就把**另一条本来合法的**也带停。
//
// 这条与上面那条分开放是因为它们钉的是两个不同的洞：上面钉「坏值不写」，这一条钉
// 「好值也不写」——只判前者的话，实现里留一句「跳过不成形的那条」照样全绿，
// 而页面上用户看到的是改了一半。
func TestDeckBatchIsAllOrNone(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d5.pptx")
	good := pptxAnchorFor(t, path, "要点甲")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, _, msg, _ := docFormatPOST(t, h, `{"path":"d5.pptx","deck":[`+
		`{"anchor":"`+good+`","style":{"bold":true}},`+
		`{"anchor":"`+good+`","style":{"color":"nope"}}]}`)
	if st == 200 {
		t.Fatal("整批里有一条坏值时该整批不落")
	}
	if !strings.Contains(msg, "nope") && !strings.Contains(msg, "色号") {
		t.Logf("拒绝语没带上那枚坏值（人话够不够由页面决定，先记一笔）：%q", msg)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("那条合法的 bold 被单独落了盘——同批必须同生同死")
	}
}

// TestDeckCannotMixChannels 三族通道两两不许同批：同批给排不出先后，失败时说不清哪一半动了。
//
// 判据写成「两两都试一遍」而不是只试 patch+deck：新增一族时这条会跟着需要第三条，
// 那种「得记得来补」的形状正是分叉的入口。
func TestDeckCannotMixChannels(t *testing.T) {
	h, work := newSnapTestHandler(t)
	pptxIn(t, work, "d6.pptx")
	anchor := pptxAnchorFor(t, work+"/d6.pptx", "要点甲")

	for name, body := range map[string]string{
		"deck+patch": `{"path":"d6.pptx","deck":[{"anchor":"` + anchor + `","style":{"bold":true}}],` +
			`"patch":[{"anchor":"` + anchor + `","new_text":"改了字"}]}`,
		"deck+cell": `{"path":"d6.pptx","deck":[{"anchor":"` + anchor + `","style":{"bold":true}}],` +
			`"cell":[{"anchor":"A1","style":{"bold":true}}]}`,
	} {
		st, _, msg, _ := docFormatPOST(t, h, body)
		if st != 400 {
			t.Errorf("%s：该 400，实际 %d %q", name, st, msg)
			continue
		}
		if !strings.Contains(msg, "不要同批发") {
			t.Errorf("%s：拒绝语要说清是同批的问题，实际 %q", name, msg)
		}
		if !strings.Contains(msg, "deck") {
			t.Errorf("%s：拒绝语没点名 deck 这一族（用户看不出是哪两族撞了）：%q", name, msg)
		}
	}
}

// TestDeckRejectedByOtherFormats deck 这一族按形拒绝，两形各说各的真因。
//
// docx 那句必须说「走 paras」——它的段落格式确有写侧，只是不住在这条通道；
// xlsx 那句必须说「只认 .pptx」——样式写侧问的是引擎此刻的答案，不是这里抄的扩展名清单。
// 混成一句的话，用户与后来改这段的人都读不出该往哪儿递。
func TestDeckRejectedByOtherFormats(t *testing.T) {
	h, work := newSnapTestHandler(t)
	docxIn(t, work, "d7.docx", "一段正文。\n")
	xlsxIn(t, work, "d7.xlsx", func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "值"); err != nil {
			t.Fatal(err)
		}
	})

	st, _, msg, _ := docFormatPOST(t, h, `{"path":"d7.docx","deck":[{"anchor":"s:1.p:1","style":{"bold":true}}]}`)
	if st != 400 || !strings.Contains(msg, "deck 那一路只有 .pptx 吃") {
		t.Errorf("docx 该吃一句点名 deck 的拒绝，实际 %d %q", st, msg)
	}

	st, _, msg, _ = docFormatPOST(t, h, `{"path":"d7.xlsx","deck":[{"anchor":"s:1.p:1","style":{"bold":true}}]}`)
	if st != 400 || !strings.Contains(msg, "样式写侧只认 .pptx") {
		t.Errorf("xlsx 该由引擎那把闸当场回话，实际 %d %q", st, msg)
	}
}

// TestDeckUndoRestoresBytes 改完撤一步：字节逐字回原样，与 docx／xlsx 同一套退路。
//
// 判据打在字节上而不是「响应里 canUndo 为 true」：快照写坏了同样回 true，
// 而用户按撤销时看到的是文件没动。
func TestDeckUndoRestoresBytes(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d8.pptx")
	anchor := pptxAnchorFor(t, path, "要点甲")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	patchPOST(t, h, `{"path":"d8.pptx","deck":[{"anchor":"`+anchor+`","style":{"bold":true,"align":"right"}}]}`)
	after, _ := os.ReadFile(path)
	if bytes.Equal(before, after) {
		t.Fatal("改这一步没动盘，撤销那一步自然也没有东西可回——先修写侧")
	}

	st, code, msg, data := docFormatPOST(t, h, `{"path":"d8.pptx","undo":true}`)
	mustOK(t, st, code, msg, data)
	restored, _ := os.ReadFile(path)
	if !bytes.Equal(before, restored) {
		t.Error("撤销后字节没回到改前那一份")
	}
}

// TestDeckEmptyStyleAndMissingAnchor 请求形状的两条 400，话术各管一处。
//
// style 空对象与缺 anchor 都是「页面上按下去什么都没有」的前置形状，
// 但真因不同：前者是没选任何旋钮，后者是锚点没递到（选区丢了）。两句话不许合成一句。
func TestDeckEmptyStyleAndMissingAnchor(t *testing.T) {
	h, work := newSnapTestHandler(t)
	path := pptxIn(t, work, "d9.pptx")
	anchor := pptxAnchorFor(t, path, "要点甲")
	before, _ := os.ReadFile(path)

	st, _, msg, _ := docFormatPOST(t, h, `{"path":"d9.pptx","deck":[{"anchor":"`+anchor+`","style":{}}]}`)
	if st != 400 || !strings.Contains(msg, "一个字段都没给") {
		t.Errorf("空 style 该说「一个字段都没给」，实际 %d %q", st, msg)
	}
	st, _, msg, _ = docFormatPOST(t, h, `{"path":"d9.pptx","deck":[{"style":{"bold":true}}]}`)
	if st != 400 || !strings.Contains(msg, "没有 anchor") {
		t.Errorf("缺锚点该说「没有 anchor」，实际 %d %q", st, msg)
	}
	st, _, msg, _ = docFormatPOST(t, h, `{"path":"d9.pptx","deck":[{"anchor":"  ","style":{"bold":true}}]}`)
	if st != 400 || !strings.Contains(msg, "没有 anchor") {
		t.Errorf("空白锚点也该算没给（不然会把整段空白递进引擎），实际 %d %q", st, msg)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("形状不对的三次请求一次都不许碰盘")
	}
}

// TestDeckStyleFromReadsEveryNamedKey 字段表那十三枚键名各自并进哪一枚指针——当场点名判。
//
// 这一格是 DeckStyleFieldNames 那份清单的承重墙：围栏拿它比前端发的键名，
// 而表里某一枚 set 写错槽（把 italic 并进 Bold）时，键名清单照旧全对、
// 页面上那排钮照旧亮着——只有把每一枚的落点单独钉住才抓得住。
// 取值刻意两枚 true 两枚 false 交错：同一族里两枚若并错槽，后写的那枚会把前一枚洗掉，
// 于是「非 nil」判不出，值才判得出。
func TestDeckStyleFromReadsEveryNamedKey(t *testing.T) {
	o := jsonx.ParseObject(`{"bold":true,"italic":false,"underline":"double","strike":true,` +
		`"size_pt":11,"family":"黑体","color":"FF8800","align":"center",` +
		`"line_pct":150,"space_before":6,"space_after":0,"bullet":false,"indent":18}`)
	s := deckStyleFrom(o)

	if s.Bold == nil || !*s.Bold {
		t.Errorf("bold 没并进 Bold：%#v", s.Bold)
	}
	if s.Italic == nil || *s.Italic {
		t.Errorf("italic 没并进 Italic（或把 false 读丢了）：%#v", s.Italic)
	}
	if s.Strike == nil || !*s.Strike {
		t.Errorf("strike 没并进 Strike：%#v", s.Strike)
	}
	if s.Bullet == nil || *s.Bullet {
		t.Errorf("bullet 没并进 Bullet：%#v", s.Bullet)
	}
	if s.Underline == nil || *s.Underline != "double" {
		t.Errorf("underline 没并进 Underline：%#v", s.Underline)
	}
	if s.Family == nil || *s.Family != "黑体" {
		t.Errorf("family 没并进 Family：%#v", s.Family)
	}
	if s.Color == nil || *s.Color != "FF8800" {
		t.Errorf("color 没并进 Color：%#v", s.Color)
	}
	if s.Align == nil || *s.Align != "center" {
		t.Errorf("align 没并进 Align：%#v", s.Align)
	}
	if s.Size == nil || *s.Size != 11 {
		t.Errorf("size_pt 没并进 Size：%#v", s.Size)
	}
	if s.LinePct == nil || *s.LinePct != 150 {
		t.Errorf("line_pct 没并进 LinePct：%#v", s.LinePct)
	}
	if s.SpaceBefore == nil || *s.SpaceBefore != 6 {
		t.Errorf("space_before 没并进 SpaceBefore：%#v", s.SpaceBefore)
	}
	// 0 与缺席是两件事：这一枚必须是**指着一个 0 的指针**。
	if s.SpaceAfter == nil || *s.SpaceAfter != 0 {
		t.Errorf("space_after 的 0 被读成没给：%#v", s.SpaceAfter)
	}
	if s.Indent == nil || *s.Indent != 18 {
		t.Errorf("indent 没并进 Indent：%#v", s.Indent)
	}

	names := DeckStyleFieldNames()
	if len(names) != 13 {
		t.Fatalf("DeckStyleFieldNames 应报 13 枚，实际 %d：%#v", len(names), names)
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Errorf("字段表里 %s 出现两次（后者会把前者洗掉）", n)
		}
		seen[n] = true
	}
	// 清单必须**只**由 deckStyleFields 来：缺席的键一律读成 nil，多余的名字一张表里不该有。
	empty := deckStyleFrom(jsonx.NewObject())
	if !empty.Empty() {
		t.Error("空请求摊出来的样式不该有任何一枚被点名")
	}
}
