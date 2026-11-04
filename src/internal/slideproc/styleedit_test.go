// 段落样式写侧的契约：落点的字节形状，外加「写完还能被同一个锚点读回来」。
//
// 盯的错法分三层，一层比一层难在页面上发现：
//   - 币种错：开关写成 true/false、字号用了半磅、色号落了小写——我们的预览照旧画得出来，
//     PowerPoint 那一侧把这枚属性整段忽略（症状是「页面上改了、放映时没改」）。
//   - 排位错：往 a:pPr 里把 buChar 排到 buFont 之前、把新建的 a:rPr 排到 <a:t> 之后——
//     解析得过、预览对，而 PowerPoint 判定文件损坏（最难归因的一种坏）。
//   - 落点错：字符级样式落到 <a:r> 自己身上而不是它的 a:rPr；改写的段落与预览里
//     data-anchor 指的那一段不是同一段。页面显示改好了，实际改了隔壁那段。
//
// 所以每个用例都两边看：字节上的那串属性与它住在谁的标签里，再加 Render 之后的那条内联样式。
package slideproc

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// ── 取字节与取读数 ───────────────────────────────────────────────────

// fxParts 包里每个 part 的原始字节，按 part 名。
// 「其余字节一个没动」那条差分只能对着 zip 里的字节量：读侧的模型会把两处折叠成同一个读数，
// 于是「顺手重排了命名空间」这种损失在 HTML 上完全看不出来。
func fxParts(t *testing.T, path string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开包失败：%v", err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("读 part %s 失败：%v", zf.Name, err)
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

// fxSlideXML 第 n 张幻灯片那个 part 的字节串（n 是**part 名里的号**，放映序第几张由夹具决定；
// 本族夹具不分序，所以两者相同）。
func fxSlideXML(t *testing.T, path string, n int) string {
	t.Helper()
	key := fmt.Sprintf("ppt/slides/slide%d.xml", n)
	b, ok := fxParts(t, path)[key]
	if !ok {
		t.Fatalf("包里没有 %s", key)
	}
	return string(b)
}

// mustApply 落一批样式并交出那本账；失败直接 Fatal（用例要判的是字节，不是「改没改成」）。
func mustApply(t *testing.T, path string, edits ...ParaStyleEdit) *StyleReport {
	t.Helper()
	rep, err := ApplyParagraphStyles(path, edits)
	if err != nil {
		t.Fatalf("写样式失败：%v", err)
	}
	return rep
}

// paraBytes 从第 n 张的字节里切出第 m 段（1 基）整段。
// 判「属性落在哪一枚标签里」必须按段切，整张 Contains 会把隔壁那段的功劳算过来。
func paraBytes(t *testing.T, path string, slideNo, paraNo int) string {
	t.Helper()
	raw := []byte(fxSlideXML(t, path, slideNo))
	paras, _, err := ooxml.PptxAddressableParaSpans(raw)
	if err != nil {
		t.Fatalf("枚举段落失败：%v\n整张 part：%s", err, raw)
	}
	if paraNo > len(paras) {
		t.Fatalf("第 %d 张只有 %d 段，没有第 %d 段", slideNo, len(paras), paraNo)
	}
	p := paras[paraNo-1]
	seg := string(raw[p.Start:p.End])
	// 全局那道形状闸：`>/>` 是「先收尾尖括号、再接自闭合斜杠」的拼法留下的疤
	// （renderOpenTag 曾经就是这么写的），它会让整张 part 变成另一棵树。
	if strings.Contains(seg, ">/>") {
		t.Errorf("第 %d 张第 %d 段里有孤立的 /（标签拼坏了）：%s", slideNo, paraNo, seg)
	}
	return seg
}

// paraHas 判这一段字节里有某串（可多串），并把整段打出来（红起来才知道是排位还是币种）。
func paraHas(t *testing.T, path string, slideNo, paraNo int, wants ...string) {
	t.Helper()
	seg := paraBytes(t, path, slideNo, paraNo)
	for _, want := range wants {
		if !strings.Contains(seg, want) {
			t.Errorf("第 %d 张第 %d 段里没有 %q\n实际：%s", slideNo, paraNo, want, seg)
		}
	}
}

// paraNotHas 反过来的那一面：不该出现的（旧币种、被盖掉的另一档、多余的元素）一律点名。
func paraNotHas(t *testing.T, path string, slideNo, paraNo int, notWants ...string) {
	t.Helper()
	seg := paraBytes(t, path, slideNo, paraNo)
	for _, notWant := range notWants {
		if strings.Contains(seg, notWant) {
			t.Errorf("第 %d 张第 %d 段里不该有 %q\n实际：%s", slideNo, paraNo, notWant, seg)
		}
	}
}

// paraCSS 渲染后取该锚点那段 HTML（paraSeg 是夹具那边按 data-anchor 切的）。
// 这一枚是「写完读得回来」那条尺：写侧的落点必须与预览发号的落点是同一段。
func paraCSS(t *testing.T, path, anchor string) string {
	t.Helper()
	v, err := Render(path, Options{})
	if err != nil {
		t.Fatalf("重渲染失败：%v", err)
	}
	seg := paraSeg(v.HTML, anchor)
	if seg == "" {
		t.Fatalf("预览里没有锚点 %s\n实际 HTML：%s", anchor, v.HTML)
	}
	return seg
}

func cssHas(t *testing.T, path, anchor string, wants ...string) {
	t.Helper()
	seg := paraCSS(t, path, anchor)
	for _, w := range wants {
		if !strings.Contains(seg, w) {
			t.Errorf("锚点 %s 那一段没有 %q\n实际：%s", anchor, w, seg)
		}
	}
}

func cssNotHas(t *testing.T, path, anchor string, notWants ...string) {
	t.Helper()
	seg := paraCSS(t, path, anchor)
	for _, w := range notWants {
		if strings.Contains(seg, w) {
			t.Errorf("锚点 %s 那一段不该有 %q\n实际：%s", anchor, w, seg)
		}
	}
}

// body 一枚只放段落的正文形状夹具（段落由用例自己拼，外壳只有一处）。
func deckOf(paras ...string) fx {
	return fx{slides: []fxSlide{{spTree: fxShape("", fxBox(60, 40, 600, 200), "", strings.Join(paras, ""))}}}
}

// ── 能写的判据只有一处 ───────────────────────────────────────────────

// TestCanStyleOnlyPptx 页面按这一枚决定「开始」那一页长真控件还是长那句说明。
// .ppt 那句必须自己成一条：把它折进「只认 .pptx」那一行，用户就分不清是格式老还是文件不对。
func TestCanStyleOnlyPptx(t *testing.T) {
	if err := CanStyle("D:/x/Deck.PPTX"); err != nil {
		t.Errorf("大写扩展名被拒：%v", err)
	}
	err := CanStyle("D:/x/old.ppt")
	if err == nil || !strings.Contains(err.Error(), "旧版 .ppt") {
		t.Errorf(".ppt 的拒绝语不对：%v", err)
	}
	if errors.Is(err, ErrStyleRejected) {
		t.Error(".ppt 不该被算成「样式改动被拒」——那是给 400 用的记号，而这一条是能力没有")
	}
	for _, p := range []string{"D:/x/a.docx", "D:/x/b.xlsx", "D:/x/c.txt"} {
		if err := CanStyle(p); err == nil || !strings.Contains(err.Error(), "只认 .pptx") {
			t.Errorf("%s 的拒绝缺失或不对：%v", p, err)
		}
	}
}

// ── 字符级：币种、落点、以及没点名的一律不动 ─────────────────────────

// TestBoldWritesOneAndKeepsTheRest 一次加粗换不掉一整件衣服：同一段里没点名的字号、
// 字间距、字族必须逐字节照旧。写成一整套新 rPr 盖上去的症状是「加粗把字体和字距弄没了」。
func TestBoldWritesOneAndKeepsTheRest(t *testing.T) {
	// 一枚写全的 run：rPr 带三枚属性与两副字族。夹具自己拼 XML 而不走 fxRun，
	// 因为 fxRun 只会发自闭合的 rPr——那种形状量不到「带子元素的 rPr 被就地合并」这一族。
	path := stylePath(t, deckOf(`<a:p><a:r><a:rPr lang="zh-CN" sz="2400" spc="30" i="0">`+
		`<a:latin typeface="宋体"/><a:cs typeface="Times"/></a:rPr><a:t>甲</a:t></a:r></a:p>`))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}})

	seg := paraBytes(t, path, 1, 1)
	for _, want := range []string{`b="1"`, `sz="2400"`, `spc="30"`, `i="0"`,
		`<a:latin typeface="宋体"/>`, `<a:cs typeface="Times"/>`} {
		if !strings.Contains(seg, want) {
			t.Errorf("改完少了 %q\n实际：%s", want, seg)
		}
	}
	if strings.Contains(seg, `<a:r b="1"`) {
		t.Errorf("粗体落到了 <a:r> 自己身上（DrawingML 没有这一枚属性）：%s", seg)
	}
	cssHas(t, path, "s:1.p:1", "font-weight:700")
}

// TestBoldOffWritesZeroNotDelete 取消是**明写 0**：删属性会把决定权交回继承链，
// 而母版常把标题定成粗体——症状是「点了取消加粗，它反而更粗了」。
func TestBoldOffWritesZeroNotDelete(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", `b="1"`))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(false)}})
	paraHas(t, path, 1, 1, `b="0"`)
	paraNotHas(t, path, 1, 1, `b="1"`)
	cssNotHas(t, path, "s:1.p:1", "font-weight:700")
}

// TestRunWithoutRPrGetsOneCreated 文件里不写 a:rPr 的 run 是合法的（真稿子里常见）。
// 新建的那一枚必须排在 <a:t> **之前**：排后面违反 CT_TextRegularTextRun 的序列，
// PowerPoint 判文件损坏，而我们的解析器照样读得出粗体。
func TestRunWithoutRPrGetsOneCreated(t *testing.T) {
	path := stylePath(t, deckOf("<a:p><a:r><a:t>甲</a:t></a:r></a:p>"))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Italic: boolp(true)}})
	seg := paraBytes(t, path, 1, 1)
	if !strings.Contains(seg, `<a:rPr i="1"/><a:t>甲</a:t>`) &&
		!strings.Contains(seg, `<a:rPr i="1"></a:rPr><a:t>甲</a:t>`) {
		t.Errorf("新建的 a:rPr 没排在 <a:t> 之前\n实际：%s", seg)
	}
	cssHas(t, path, "s:1.p:1", "font-style:italic")
}

// TestEveryRunAndFieldGetsIt 段落级改动要落到**每一个** run，域代码（a:fld）也是文字的一种。
// 只改第一枚的症状是「半句话粗了」，而页面上的这一段看着确实是齐的——只有字节能证伪。
func TestEveryRunAndFieldGetsIt(t *testing.T) {
	paras := fxP("", "", fxRun("甲", "")+fxRun("乙", `sz="1800"`)+
		`<a:fld id="{x}" type="slidenum"><a:rPr lang="zh-CN"/><a:t>3</a:t></a:fld>`)
	path := stylePath(t, deckOf(paras))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}})
	seg := paraBytes(t, path, 1, 1)
	if got := strings.Count(seg, `b="1"`); got != 3 {
		t.Errorf("三枚文字里只有 %d 枚吃到 b=\"1\"\n实际：%s", got, seg)
	}
	if strings.Contains(seg, `<a:r b="1"`) || strings.Contains(seg, `<a:fld b="1"`) {
		t.Errorf("粗体落到了 run／fld 自己身上：%s", seg)
	}
	if !strings.Contains(seg, `sz="1800"`) {
		t.Errorf("第二枚 run 的字号被顺手洗掉了：%s", seg)
	}
}

// TestBrIsNotARun 换行枚不算 run：它没有文字可加粗。
// 把 br 当 run 的写法会去改 <a:br> 的 rPr，而页面上那一段确实「有格式了」——一条假改动。
func TestBrIsNotARun(t *testing.T) {
	path := stylePath(t, deckOf("<a:p><a:r><a:rPr/><a:t>甲</a:t></a:r><a:br><a:rPr b=\"0\"/></a:br></a:p>"))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}})
	seg := paraBytes(t, path, 1, 1)
	if !strings.Contains(seg, `<a:br><a:rPr b="0"/></a:br>`) {
		t.Errorf("a:br 的那枚 rPr 被动了\n实际：%s", seg)
	}
	if strings.Count(seg, `b="1"`) != 1 {
		t.Errorf("吃到 b=\"1\" 的不止那枚真 run：%s", seg)
	}
}

// TestEmptyParagraphFallsBackToDefRPr 空段落上字符级改动落 a:pPr/a:defRPr——那是 PowerPoint
// 自己的做法（光标处的格式），而**不能**凭空造一枚空 run：那是往文档里塞一个没文字的形状。
// 这条必须有可见的说明：落点换了而页面上什么都看不见，用户会以为按钮没反应。
func TestEmptyParagraphFallsBackToDefRPr(t *testing.T) {
	path := stylePath(t, deckOf("<a:p/>"))
	rep := mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true), Size: floatp(20)}})
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "段落默认值") {
		t.Fatalf("没记下那一句说明：%#v", rep.Warnings)
	}
	seg := paraBytes(t, path, 1, 1)
	if !strings.Contains(seg, `<a:defRPr b="1" sz="2000"`) {
		t.Errorf("字符样式没落进 defRPr\n实际：%s", seg)
	}
	if strings.Contains(seg, "<a:r>") {
		t.Errorf("凭空造了一枚空 run：%s", seg)
	}
	if len(rep.Applied) != 1 || rep.Applied[0] != "s:1.p:1" {
		t.Errorf("账没记：%#v", rep.Applied)
	}
}

// TestSizeUsesHundredthsOfPoint 字号是**百分之一磅**（与 docx 的半磅差一倍）。
// 递进去 18.5 落成 sz="18" 的话，页面上的字会缩成指甲盖，而读侧把 18 当 0.18 磅照样画得出小字。
func TestSizeUsesHundredthsOfPoint(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Size: floatp(18.5)}})
	paraHas(t, path, 1, 1, `sz="1850"`)
	cssHas(t, path, "s:1.p:1", "font-size:18.5pt")

	// 409 磅是这一族的上限（超了落不进 ST_Coordinate32 的常规档，也是用户打错字的形状）。
	if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Size: floatp(900)}}}); err == nil ||
		!errors.Is(err, ErrStyleRejected) {
		t.Errorf("900 磅没被拒：%v", err)
	}
}

// TestUnderlineAndStrikeCurrencies 下划线走三档币种（取消＝u="none"），删除线走 sngStrike／noStrike。
// 收下 wavy 那一族就是画一枚页面上点不到的假旋钮，所以那一档必须被拒。
func TestUnderlineAndStrikeCurrencies(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", `u="sng" strike="sngStrike"`))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1",
		Style: ParaStyle{Underline: strp("double"), Strike: boolp(false)}})
	paraHas(t, path, 1, 1, `u="dbl"`, `strike="noStrike"`)
	// 预览只认「有没有下划线」这一档（dbl 与 sng 在 CSS 里都是 underline），
	// 但删除线关掉后必须看不见——那是这一族唯一能证的反向读数。
	cssHas(t, path, "s:1.p:1", "text-decoration:underline")
	cssNotHas(t, path, "s:1.p:1", "line-through")

	path2 := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	mustApply(t, path2, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Underline: strp("")}})
	paraHas(t, path2, 1, 1, `u="none"`)
	cssNotHas(t, path2, "s:1.p:1", "underline")

	if _, err := ApplyParagraphStyles(path2, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Underline: strp("wavy")}}}); err == nil {
		t.Error("wavy 被收了：页面上没有这一档，收下就是假旋钮")
	}
}

// TestFamilyWritesLatinAndEA 中日韩字形看的是 ea，预览读的是 latin 优先：只写一枚的话
// 症状是「页面上换了字体、放映时还是旧的」。字体名里的 & 必须转义，否则整张 part 解析不过。
func TestFamilyWritesLatinAndEA(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Family: strp("Noto Sans & 黑体")}})
	seg := paraBytes(t, path, 1, 1)
	for _, want := range []string{`<a:latin typeface="Noto Sans &amp; 黑体"/>`, `<a:ea typeface="Noto Sans &amp; 黑体"/>`} {
		if !strings.Contains(seg, want) {
			t.Errorf("少了 %q\n实际：%s", want, seg)
		}
	}
	cssHas(t, path, "s:1.p:1", "Noto Sans")

	// 空串是「这一项没定」而不是「换成缺省字体」——没有可落的地方，必须明着拒。
	if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Family: strp("  ")}}}); err == nil {
		t.Error("空字体名被收了")
	}
}

// TestColorLandsAsWritten 色号落成**大写** 6 位 srgbClr，且读侧能原样读回来。
// 小写也能解析，但那会让「写出去的颜色」与「读回来的颜色」差一层归一化，
// 变异台账就分不清是色号错还是大小写错。
func TestColorLandsAsWritten(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Color: strp("#0a1b2c")}})
	paraHas(t, path, 1, 1, `<a:solidFill><a:srgbClr val="0A1B2C"/></a:solidFill>`)
	cssHas(t, path, "s:1.p:1", "color:#0a1b2c")

	// solidFill 里同时写 schemeClr 与 srgbClr 时 PowerPoint 只认头一枚。
	// 不删旧的那一枚，症状就是「点了蓝、放映时还是主题黑」。
	path2 := stylePath(t, deckOf("<a:p><a:r><a:rPr><a:solidFill><a:schemeClr val=\"tx1\"/></a:solidFill></a:rPr>"+
		"<a:t>甲</a:t></a:r></a:p>"))
	mustApply(t, path2, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Color: strp("FF8800")}})
	seg := paraBytes(t, path2, 1, 1)
	if strings.Contains(seg, "schemeClr") {
		t.Errorf("旧的主题色没删干净：%s", seg)
	}
	paraHas(t, path2, 1, 1, `<a:srgbClr val="FF8800"/>`)

	// 认不出的写法必须拒，而不是落一个猜出来的色。
	for _, bad := range []string{"", "zzzzzz", "#12", "red", "#12345"} {
		if bad == "" {
			continue // 空串是「取消」，另测
		}
		if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
			{Anchor: "s:1.p:1", Style: ParaStyle{Color: strp(bad)}}}); err == nil {
			t.Errorf("色号 %q 被收了", bad)
		}
	}
}

// TestColorEmptyDeletesHardcodedFill 空串＝明确撤掉写死的颜色，交回主题与母版；nil＝不动。
// 把两者读成同一件事的症状是「点了取消颜色，字还是蓝的」。
func TestColorEmptyDeletesHardcodedFill(t *testing.T) {
	src := "<a:p><a:r><a:rPr b=\"1\"><a:solidFill><a:srgbClr val=\"112233\"/></a:solidFill></a:rPr>" +
		"<a:t>甲</a:t></a:r></a:p>"
	path := stylePath(t, deckOf(src))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Color: strp("")}})
	seg := paraBytes(t, path, 1, 1)
	if strings.Contains(seg, "solidFill") || strings.Contains(seg, "112233") {
		t.Errorf("写死的颜色没删掉：%s", seg)
	}
	if !strings.Contains(seg, `b="1"`) {
		t.Errorf("取消颜色顺手把粗体也洗了：%s", seg)
	}
	cssNotHas(t, path, "s:1.p:1", "#112233")

	// nil＝这一项没点名，原样留着。
	path2 := stylePath(t, deckOf(src))
	mustApply(t, path2, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Size: floatp(20)}})
	paraHas(t, path2, 1, 1, `<a:srgbClr val="112233"/>`)
}

// ── 段落级：algn／行距／段前后／符号，以及 a:pPr 的排位 ──────────────

// TestAlignCenterCreatesPPrFirst 没有 a:pPr 的段落要新建一枚，而且它必须是 <a:p> 的第一枚子元素
// （CT_TextParagraph 的序列）。排在 run 之后时 PowerPoint 判损坏，预览却照样居中。
func TestAlignCenterCreatesPPrFirst(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Align: strp("center")}})
	seg := paraBytes(t, path, 1, 1)
	if !strings.HasPrefix(seg, `<a:p><a:pPr algn="ctr">`) &&
		!strings.HasPrefix(seg, `<a:p><a:pPr algn="ctr"/>`) {
		t.Errorf("a:pPr 没建在段首或属性不对\n实际：%s", seg)
	}
	cssHas(t, path, "s:1.p:1", "text-align:center")

	// 页面币种是 alignOf 发出去的那五个词，原样发回来必须落回同一档（严格互逆）。
	for page, file := range map[string]string{"left": "l", "right": "r", "justify": "just",
		"space-between": "dist", "center": "ctr"} {
		p := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
		mustApply(t, p, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Align: strp(page)}})
		paraHas(t, p, 1, 1, `algn="`+file+`"`)
	}
	if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Align: strp("middle")}}}); err == nil {
		t.Error("对齐的第第六档被收了")
	}
}

// TestAlignEmptyDeletesAttr 空串＝删掉 algn，交回版式与母版；这与「明写 l」是两件事：
// 母版常把标题定成居中，删掉那一行与写左对齐在文件里是两个形状。
func TestAlignEmptyDeletesAttr(t *testing.T) {
	path := stylePath(t, deckOf(fxP(`algn="ctr"`, "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Align: strp("")}})
	paraNotHas(t, path, 1, 1, "algn")
	cssNotHas(t, path, "s:1.p:1", "text-align:center")

	// nil 则照旧留着。
	path2 := stylePath(t, deckOf(fxP(`algn="ctr"`, "", fxRun("甲", ""))))
	mustApply(t, path2, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bullet: boolp(false)}})
	paraHas(t, path2, 1, 1, `algn="ctr"`)
}

// TestSpacingCurrencies 行距是千分比×100、段前后是百分之一磅：两档币制别混。
// 混了的症状是「行距 1.5 倍变成 150 磅」，而读侧把它当绝对磅值画，页面看着是个合理的大行距。
func TestSpacingCurrencies(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", `<a:lnSpc><a:spcPts val="1500"/></a:lnSpc>`, fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{
		LinePct: floatp(150), SpaceBefore: floatp(6), SpaceAfter: floatp(0)}})
	seg := paraBytes(t, path, 1, 1)
	if !strings.Contains(seg, `<a:spcPct val="150000"/>`) {
		t.Errorf("行距没落成 spcPct=150000\n实际：%s", seg)
	}
	// lnSpc 里两枚同写时 PowerPoint 认头一枚：新的 spcPct 排在后面的话，页面上改了而放映按旧磅值走。
	// 判据只切 lnSpc 那一节——spcBef／spcAft 里合法地住着 spcPts，整段 Contains 会把它们算成残留。
	if ln := seg[strings.Index(seg, "<a:lnSpc"):]; strings.Contains(ln[:strings.Index(ln, "</a:lnSpc>")], "spcPts") {
		t.Errorf("lnSpc 里旧的绝对磅值没删：%s", seg)
	}
	if !strings.Contains(seg, `<a:spcBef><a:spcPts val="600"/></a:spcBef>`) {
		t.Errorf("段前距没落成 600\n实际：%s", seg)
	}
	// 0 是**明写没有空隙**：写成空元素会交回继承链，而用户要的是「不要段后距」。
	if !strings.Contains(seg, `<a:spcAft><a:spcPts val="0"/></a:spcAft>`) {
		t.Errorf("段后距 0 没明写\n实际：%s", seg)
	}
	iLn := strings.Index(seg, "<a:lnSpc")
	iBef := strings.Index(seg, "<a:spcBef")
	iAft := strings.Index(seg, "<a:spcAft")
	if !(iLn >= 0 && iLn < iBef && iBef < iAft) {
		t.Errorf("a:pPr 里三枚间距排位错：lnSpc=%d spcBef=%d spcAft=%d\n实际：%s", iLn, iBef, iAft, seg)
	}
	cssHas(t, path, "s:1.p:1", "line-height:150%", "margin-top:6pt")

	for _, bad := range []float64{5, 1200} {
		if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
			{Anchor: "s:1.p:1", Style: ParaStyle{LinePct: floatp(bad)}}}); err == nil {
			t.Errorf("行距 %v 出了取值域还被收下", bad)
		}
	}
	if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{SpaceBefore: floatp(-1)}}}); err == nil {
		t.Error("负的段前距被收下")
	}
}

// TestBulletOnAndOff 项目符号的三个分支互斥（buNone / buAutoNum / buFont+buChar）。
// 开符号时不配 buFont，画出来的圆点用的是各家不一的缺省字体；关符号时不删旧符号，
// 症状是「点了取消，圆点还在」。
func TestBulletOnAndOff(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bullet: boolp(true)}})
	seg := paraBytes(t, path, 1, 1)
	if !strings.Contains(seg, `<a:buFont typeface="Arial"/>`) || !strings.Contains(seg, `<a:buChar char="•"`) {
		t.Errorf("符号那两枚没配对\n实际：%s", seg)
	}
	if strings.Index(seg, "<a:buFont") > strings.Index(seg, "<a:buChar") {
		t.Errorf("buChar 排到了 buFont 之前（CT_TextParagraphProperties 判损坏）：%s", seg)
	}
	cssHas(t, path, "s:1.p:1", "ws-bu")

	// 从「有符号」切到「没有」：buFont/buChar 都要删，再明写 buNone。
	path2 := stylePath(t, deckOf(fxP("", `<a:buFont typeface="Arial"/><a:buChar char="•"/>`, fxRun("甲", ""))))
	mustApply(t, path2, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bullet: boolp(false)}})
	seg2 := paraBytes(t, path2, 1, 1)
	if strings.Contains(seg2, "buChar") || strings.Contains(seg2, "buFont") {
		t.Errorf("关符号后旧符号还留在文件里：%s", seg2)
	}
	if !strings.Contains(seg2, "<a:buNone/>") {
		t.Errorf("没明写 buNone：%s", seg2)
	}
	cssNotHas(t, path2, "s:1.p:1", "ws-bu")

	// 反过来：从自动编号切圆点，buAutoNum 必须让位。
	path3 := stylePath(t, deckOf(fxP("", `<a:buAutoNum type="arabicPeriod"/>`, fxRun("甲", ""))))
	mustApply(t, path3, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bullet: boolp(true)}})
	paraNotHas(t, path3, 1, 1, "buAutoNum")
}

// TestParaLevelKeepsForeignChildren a:pPr 里那些我们不认的元素（marL／indent／tabLst／extLst）
// 必须逐字节照旧，且新建的符号仍按排位插进去。掉一枚缩进就是「加粗把这段的排版弄乱了」。
func TestParaLevelKeepsForeignChildren(t *testing.T) {
	inner := `<a:lnSpc><a:spcPct val="100000"/></a:lnSpc><a:buClr><a:srgbClr val="C00000"/></a:buClr>` +
		`<a:tabLst><a:tab pos="1000" algn="l"/></a:tabLst>`
	path := stylePath(t, deckOf(fxP(`marL="343000" indent="-343000" lvl="1"`, inner, fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bullet: boolp(true), Align: strp("right")}})
	seg := paraBytes(t, path, 1, 1)
	for _, want := range []string{`marL="343000"`, `indent="-343000"`, `lvl="1"`,
		`<a:spcPct val="100000"/>`, `<a:srgbClr val="C00000"/>`, `<a:tab pos="1000" algn="l"/>`} {
		if !strings.Contains(seg, want) {
			t.Errorf("少了 %q\n实际：%s", want, seg)
		}
	}
	if strings.Index(seg, `<a:buClr`) > strings.Index(seg, "<a:buFont") {
		t.Errorf("符号字体排到了符号颜色之前：%s", seg)
	}
	cssHas(t, path, "s:1.p:1", "text-align:right", "padding-left", "text-indent")
}

// ── 落点与账 ─────────────────────────────────────────────────────────

// TestSameAnchorMergesIntoOne 同一枚锚点出现多次是「这段的这两件事都要改」，不是两次改写。
// 分成两次改写会在同一段上挂两个替换区间，而 Splice 只认互不相交的区间——
// 第二条把第一条整段盖掉，账上却写着两枚都改了。
func TestSameAnchorMergesIntoOne(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	rep := mustApply(t, path,
		ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}},
		ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Align: strp("center")}})
	if len(rep.Applied) != 1 {
		t.Errorf("账上记了 %d 条，期望并成 1 条：%#v", len(rep.Applied), rep.Applied)
	}
	paraHas(t, path, 1, 1, `b="1"`, `algn="ctr"`)

	// 后点名的同名盖前面的（并批语义的另一半）。
	path2 := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	mustApply(t, path2,
		ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Align: strp("left")}},
		ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Align: strp("right")}})
	paraHas(t, path2, 1, 1, `algn="r"`)
	paraNotHas(t, path2, 1, 1, `algn="l"`)
}

// TestMultipleParasAndSlidesLandSeparately 一次批次里改多段、多张：每段各自落，互不串。
// 串了的症状是「改第一段，最后一段变粗了」——那是偏移对着改过的字节重算出来的。
func TestMultipleParasAndSlidesLandSeparately(t *testing.T) {
	f := fx{slides: []fxSlide{
		{spTree: fxShape("", fxBox(60, 40, 600, 200), "",
			fxP("", "", fxRun("一甲", ""))+fxP("", "", fxRun("一乙", "")))},
		{spTree: fxShape("", fxBox(60, 40, 600, 200), "", fxP("", "", fxRun("二甲", "")))},
	}}
	path := stylePath(t, f)
	rep := mustApply(t, path,
		ParaStyleEdit{Anchor: "s:1.p:2", Style: ParaStyle{Bold: boolp(true)}},
		ParaStyleEdit{Anchor: "s:2.p:1", Style: ParaStyle{Align: strp("center")}})
	if strings.Join(rep.Applied, ",") != "s:1.p:2,s:2.p:1" {
		t.Errorf("账的顺序不是用户给的次序：%#v", rep.Applied)
	}
	paraNotHas(t, path, 1, 1, `b="1"`)
	paraHas(t, path, 1, 2, `b="1"`)
	paraHas(t, path, 2, 1, `algn="ctr"`)
	paraNotHas(t, path, 2, 1, `b="1"`)
}

// TestOnlyTargetParaBytesChange 承重那条：命中的那一段整段重发，区间之外的字节逐字不动。
// 判据是量出来的，不是「看着差不多」：改前改后各切一次差分，第一个不同的字节必须落在
// 目标段内、最后一个不同的字节也必须落在目标段内。
func TestOnlyTargetParaBytesChange(t *testing.T) {
	f := deckOf(fxP("", "", fxRun("甲", `sz="1800"`)), fxP(`algn="l"`, "", fxRun("乙", "")))
	path := stylePath(t, f)
	before := fxSlideXML(t, path, 1)
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:2", Style: ParaStyle{Bold: boolp(true)}})
	after := fxSlideXML(t, path, 1)

	raw := []byte(before)
	paras, _, err := ooxml.PptxAddressableParaSpans(raw)
	if err != nil || len(paras) != 2 {
		t.Fatalf("夹具退化：期望两段可寻址段落，读到 %d 段（%v）", len(paras), err)
	}
	tgt := paras[1]
	first := -1
	for i := 0; i < len(before) && i < len(after); i++ {
		if before[i] != after[i] {
			first = i
			break
		}
	}
	last := -1
	for i := 0; i < len(before) && i < len(after); i++ {
		if before[len(before)-1-i] != after[len(after)-1-i] {
			last = len(before) - 1 - i
			break
		}
	}
	if first < 0 {
		t.Fatal("一次加粗改完，字节完全没变")
	}
	if int64(first) < tgt.Start || last < 0 || int64(last) >= tgt.End {
		t.Errorf("改动溢出目标段 [%d,%d)：首个不同 %d、末个不同 %d",
			tgt.Start, tgt.End, first, last)
	}
}

// TestOtherPartsUntouched 同一条差分的另一半：没被点名的那张幻灯片与包内其余 part 逐字节相同。
// 需要两份文件对照，所以这里各建一次同内容夹具。
func TestOtherPartsUntouched(t *testing.T) {
	f := fx{slides: []fxSlide{
		{spTree: fxShape("", fxBox(60, 40, 600, 200), "", fxP("", "", fxRun("甲", "")))},
		{spTree: fxShape("", fxBox(60, 40, 600, 200), "", fxP("", "", fxRun("乙", "")))},
	}}
	target := stylePath(t, f)
	control := stylePath(t, f)
	mustApply(t, target, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}})

	got, want := fxParts(t, target), fxParts(t, control)
	if len(got) != len(want) {
		t.Fatalf("包里的 part 数变了：%d 对 %d", len(got), len(want))
	}
	for name, wb := range want {
		gb, ok := got[name]
		if !ok {
			t.Errorf("改完之后 part %s 没了", name)
			continue
		}
		if name == "ppt/slides/slide1.xml" {
			continue // 那一张本来就要变
		}
		if string(gb) != string(wb) {
			t.Errorf("part %s 被顺手改了（%d 字节对 %d 字节）", name, len(gb), len(wb))
		}
	}
	if string(got["ppt/slides/slide2.xml"]) != string(want["ppt/slides/slide2.xml"]) {
		t.Error("没被点名的第 2 张变了")
	}
}

// TestWriteAnchorsMatchPreviewAnchors 写侧的落点集合＝预览发号的集合。
// 这条是跨包那条同源判据在写侧的投影：判据本身住在 ooxml.PptxAddressableParaSpans，
// 表格里的段落与 mc:Fallback／a:extLst 里的都不发号，于是也不许被改。
func TestWriteAnchorsMatchPreviewAnchors(t *testing.T) {
	f := fx{slides: []fxSlide{
		{spTree: fxShape("", fxBox(60, 40, 600, 120), "", fxP("", "", fxRun("正文", "")))},
		// 表格里的两段：判据（pptxParaExcluded）整族排除，既不发号也不许被改。
		{spTree: fxFrame("表格", "", fxURITable,
			fxTbl("", []int64{1000, 1000},
				fxRow(20, fxTc("", "", "", fxP("", "", fxRun("格一", ""))),
					fxTc("", "", "", fxP("", "", fxRun("格二", ""))))),
			fxFrameBox(60, 180, 400, 120))},
	}}
	path := stylePath(t, f)

	// 发号集合复用 html_test.go 那把现成的尺子（锚点 → 段落文字）：这里只问键的集合，
	// 但用同一枚函数就保证了「预览说有几枚锚点」与「写侧认几枚」量的是同一样东西。
	v, rerr := Render(path, Options{})
	if rerr != nil {
		t.Fatalf("渲染失败：%v", rerr)
	}
	got := previewAnchors(t, v.HTML)
	if len(got) != 1 {
		t.Fatalf("预览发号集合不对：%#v（表格里那两段应当整族不发号）", keys(got))
	}
	if _, has := got["s:1.p:1"]; !has {
		t.Fatalf("正文那一段没号：%#v", keys(got))
	}

	// 表格里的段落按 s:1.p:2 递进来必须被拒——那一枚锚点根本不存在，收下就是打到别处。
	if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
		{Anchor: "s:1.p:2", Style: ParaStyle{Bold: boolp(true)}}}); err == nil ||
		!strings.Contains(err.Error(), "可寻址段落") {
		t.Errorf("表格段落被当成可改的落点：%v", err)
	}
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}})
	cssHas(t, path, "s:1.p:1", "font-weight:700")
}

// keys 把锚点表的键摊成升序切片，只为了让红起来读得清（map 直接打出来顺序是随机的）。
func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ── 拒绝：整批不落盘 ─────────────────────────────────────────────────

// TestRejectedBatchLeavesFileUntouched 任一条不成形就一个字都不写。
// 半途而废的样子是「前三段改了后两段没改」，而页面上只有一句错，没人看得出哪几段已经动了——
// 所以这一条把「一条合法 + 一条非法」混在一起递，并逐 part 比字节。
func TestRejectedBatchLeavesFileUntouched(t *testing.T) {
	good := ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}}
	bad := []struct {
		what  string
		edits []ParaStyleEdit
		want  string // 拒绝语里要点名是哪一件事
	}{
		{"空批次", nil, "都没给"},
		{"一个字段都没点", []ParaStyleEdit{{Anchor: "s:1.p:1"}}, "一个字段都没给"},
		{"缺 s: 前缀", []ParaStyleEdit{good, {Anchor: "p:1", Style: ParaStyle{Bold: boolp(true)}}}, "形状不对"},
		{"没指到段落", []ParaStyleEdit{good, {Anchor: "s:1", Style: ParaStyle{Bold: boolp(true)}}}, "没指到段落"},
		{"张号从 0 起", []ParaStyleEdit{good, {Anchor: "s:0.p:1", Style: ParaStyle{Bold: boolp(true)}}}, "从 1 开始"},
		{"段号不是数", []ParaStyleEdit{good, {Anchor: "s:1.p:x", Style: ParaStyle{Bold: boolp(true)}}}, "不是整数"},
		{"多余的 run 级", []ParaStyleEdit{good, {Anchor: "s:1.p:1.r:2", Style: ParaStyle{Bold: boolp(true)}}}, "只到段落"},
		{"没有那张", []ParaStyleEdit{good, {Anchor: "s:9.p:1", Style: ParaStyle{Bold: boolp(true)}}}, "没有 s:9.p:1"},
		{"那张没那段", []ParaStyleEdit{good, {Anchor: "s:1.p:9", Style: ParaStyle{Bold: boolp(true)}}}, "可寻址段落"},
		{"段号带全角冒号但非数", []ParaStyleEdit{good, {Anchor: "s:1.p：-2", Style: ParaStyle{Bold: boolp(true)}}}, "从 1 开始"},
	}
	for _, c := range bad {
		t.Run(c.what, func(t *testing.T) {
			f := deckOf(fxP("", "", fxRun("甲", "")), fxP("", "", fxRun("乙", "")))
			path := stylePath(t, f)
			before := fxParts(t, path)
			_, err := ApplyParagraphStyles(path, c.edits)
			if err == nil {
				t.Fatalf("这条本该被拒：%#v", c.edits)
			}
			if !errors.Is(err, ErrStyleRejected) {
				t.Errorf("不是「样式改动被拒」那一类（handler 会回 500 而不是 400）：%v", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("拒绝语没点名是哪一件事（期望含 %q）：%v", c.want, err)
			}
			after := fxParts(t, path)
			for name, wb := range before {
				if string(after[name]) != string(wb) {
					t.Errorf("被拒的一批里 part %s 还是被改了", name)
				}
			}
		})
	}
}

// TestMissingFileIsNotAUserRejection 文件不存在／不是合法包是 5xx 那一族：
// 把它们套进 ErrStyleRejected 的话，页面会说「你说的这个我改不了」，而真实原因是读不到文件。
func TestMissingFileIsNotAUserRejection(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "nope.pptx")
	_, err := ApplyParagraphStyles(gone, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}}})
	if err == nil || errors.Is(err, ErrStyleRejected) {
		t.Errorf("缺文件的错归类错了：%v", err)
	}

	// 合法 zip 形状但没有放映序：那一条要说「排不出顺序」，而不是回一张空账。
	notADeck := filepath.Join(t.TempDir(), "empty.pptx")
	writeNotADeck(t, notADeck)
	if _, err := ApplyParagraphStyles(notADeck, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}}}); err == nil ||
		!errors.Is(err, ErrStyleRejected) || !strings.Contains(err.Error(), "排不出放映顺序") {
		t.Errorf("没有放映序的那份的拒绝语不对：%v", err)
	}
}

// writeNotADeck 落一份「是 zip、但不是演示文稿」的文件（只有一个 part，且没有 presentation.xml）。
func writeNotADeck(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("建临时包失败：%v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, err := zw.Create("[Content_Types].xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestNestedParaOverlapIsRejected 两个落点套在一起（段落嵌段落）时整批不落盘。
// 这种形状规范里不合法，但**文件里读得出来**：Splice 是倒序应用的，相交时后一条会把前一条
// 的结果整段盖掉——改了两段而只落了一段，账上却写着两枚。判据必须在那之前拦下。
func TestNestedParaOverlapIsRejected(t *testing.T) {
	nested := `<a:p><a:r><a:rPr/><a:t>外</a:t></a:r>` +
		`<a:p><a:r><a:rPr/><a:t>内</a:t></a:r></a:p></a:p>`
	path := stylePath(t, deckOf(nested))
	before := fxParts(t, path)
	_, err := ApplyParagraphStyles(path, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Bold: boolp(true)}},
		{Anchor: "s:1.p:2", Style: ParaStyle{Italic: boolp(true)}},
	})
	if err == nil || !errors.Is(err, ErrStyleRejected) ||
		!strings.Contains(err.Error(), "套在一起") {
		t.Errorf("嵌套段落这一批没被拦下：%v", err)
	}
	after := fxParts(t, path)
	for name, wb := range before {
		if string(after[name]) != string(wb) {
			t.Errorf("被拦下了 yet part %s 被改了", name)
		}
	}
}

// TestPreviewWrappedAnchorAccepted 前端从版式 HTML 里抄的是 <p> 上那枚 data-anchor；
// docproc 那条改字通道收的是 <!--s:1.p:1--> 那种注释写法。两种写法都得认，否则两族入口
// 各要一种格式，而用户在两处点到的却是同一段。
func TestPreviewWrappedAnchorAccepted(t *testing.T) {
	for _, a := range []string{"s:1.p:1", "<!--s:1.p:1-->", " s:1.p:1 "} {
		path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
		mustApply(t, path, ParaStyleEdit{Anchor: a, Style: ParaStyle{Bold: boolp(true)}})
		paraHas(t, path, 1, 1, `b="1"`)
	}
}

// TestWriteTwiceIsStable 同一段连着改两次：第二次的落点必须还是那一段（偏移对着**当次打开**的
// 字节算）。写歪了的症状是第二次把样式打到段与段之间的那截字节上，文件当场损坏。
func TestWriteTwiceIsStable(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", "")), fxP("", "", fxRun("乙", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{
		Bold: boolp(true), Align: strp("center"), Color: strp("FF0000")}})
	once := paraBytes(t, path, 1, 1)
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{
		Bold: boolp(false), Size: floatp(30)}})
	twice := paraBytes(t, path, 1, 1)
	if strings.Contains(twice, `b="1"`) || !strings.Contains(twice, `b="0"`) {
		t.Errorf("第二次没盖住第一次：%s", twice)
	}
	// 上一轮写进去的段落级与颜色仍在（并—而不是换一套衣服）。
	if !strings.Contains(twice, `algn="ctr"`) || !strings.Contains(twice, `val="FF0000"`) {
		t.Errorf("这一轮没点名的项被洗掉了：上一轮 %s／这一轮 %s", once, twice)
	}
	if strings.Count(twice, "<a:solidFill>") != 1 {
		t.Errorf("颜色元素长重复了：%s", twice)
	}
	cssHas(t, path, "s:1.p:1", "color:#ff0000", "text-align:center")
	cssNotHas(t, path, "s:1.p:1", "font-weight:700")
}

// TestOpenTagRoundTripKeepsEquals 起始标签拆—拼这一趟必须逐属性可逆：
// 少一枚等号时**没被点名的**属性也会被重发成 `lang"zh-CN"`，整张 part 当场不是合法 XML。
// 那条错在页面上的样子是「这份演示文稿预览不了」，而没人会想到是因为他点了一次加粗。
func TestOpenTagRoundTripKeepsEquals(t *testing.T) {
	name, attrs, selfClosing := splitOpenTag([]byte(`<a:rPr lang="zh-CN" sz="1800" b="1">`))
	if name != "a:rPr" || selfClosing {
		t.Fatalf("拆错起始标签：%q selfClosing=%v", name, selfClosing)
	}
	if got := string(renderOpenTag(name, attrs, false)); got != `<a:rPr lang="zh-CN" sz="1800" b="1">` {
		t.Errorf("一字没改也要原样拼回去，实际：%s", got)
	}
	// 单引号与自闭合两种写法都要认（真文件里两种都出现过）。
	n2, a2, sc2 := splitOpenTag([]byte(`<a:buNone/>`))
	if n2 != "a:buNone" || !sc2 || len(a2) != 0 {
		t.Fatalf("自闭合那枚拆错：%q %v %#v", n2, sc2, a2)
	}
	if got := string(renderOpenTag(n2, a2, true)); got != `<a:buNone/>` {
		t.Errorf("自闭合拼错：%s", got)
	}
	if got := string(renderOpenTag(n2, a2, false)); got != `<a:buNone>` {
		t.Errorf("开标签多了一枚斜杠：%s", got)
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────

// TestDeckAlignWordsRoundTrip 页面那五个词与读侧的折法必须互逆，且清单就是那五枚。
//
// 为什么单独钉这一条：deckAlignWords 那张表现在同时被三处读——落盘、页面上那五枚钮（15i），
// 以及前端围栏 ⑲ 现问的那份清单。表里少一枚（或某一枚的值写错）时，页面上那一枚钮发得出去、
// 引擎回一句「对齐只认…」，而读侧对同一档发的是另一个词——三处各说各话，没有一处编译失败。
// alignOf 是读侧那一支（它还认 min/max/justLow/both 那几个别名），所以正向只对五枚负责。
func TestDeckAlignWordsRoundTrip(t *testing.T) {
	got := DeckAlignWords()
	if len(got) != 5 {
		t.Fatalf("页面上对齐该有五枚，DeckAlignWords 报 %d 枚：%v", len(got), got)
	}
	want := []string{"center", "justify", "left", "right", "space-between"} // 升序，与那一张表同长
	for i, w := range want {
		if got[i] != w {
			t.Errorf("第 %d 枚=%q，期望 %q（清单变了就同时改 15i 那五枚钮与围栏 ⑲ 的期望）", i, got[i], w)
		}
	}
	for _, word := range got {
		algn, err := deckAlign(word)
		if err != nil {
			t.Errorf("deckAlign(%q) 被拒：%v——页面上这一枚钮按下去会发不出去", word, err)
			continue
		}
		if back := alignOf(algn); back != word {
			t.Errorf("%q → %q → %q：写进去的那一档读回来不是同一档", word, algn, back)
		}
	}
	// 空串走的是「删掉 algn」那一条，不在这张表里，也不该被当成一个词收进清单。
	if _, has := deckAlignWords[""]; has {
		t.Error("deckAlignWords 里混进了空串：空串是「取消这一档」，不是第陆枚对齐")
	}
	// 阳性对照：不在册的那个词必须被拒（页面打错一个字要在这里红，而不是在浏览器里）。
	if _, err := deckAlign("middle"); err == nil {
		t.Error("middle 被放行：xlsx 那一支的 vertical 词混进 pptx 的 algn，文件会写成非法枚举")
	}
}

// TestIndentWritesMarL 左缩进落 marL（EMU）并反映在预览的 padding-left 上。
// 18 磅 → 18*12700=228600 EMU。
func TestIndentWritesMarL(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Indent: floatp(18)}})
	paraHas(t, path, 1, 1, `marL="228600"`)
	cssHas(t, path, "s:1.p:1", "padding-left:18pt")
}

// TestIndentZeroWritesExplicitMarL 0 磅是"明写顶格"（marL="0"），不是删属性。
// 删属性会把决定权交回层级定义，而母版第二级常自带缩进。
func TestIndentZeroWritesExplicitMarL(t *testing.T) {
	path := stylePath(t, deckOf(fxP(`marL="343000"`, "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Indent: floatp(0)}})
	paraHas(t, path, 1, 1, `marL="0"`)
	paraNotHas(t, path, 1, 1, `marL="343000"`)
}

// TestIndentKeepsOtherParaAttrs 改缩进不顺手抹掉对齐、行距等。
func TestIndentKeepsOtherParaAttrs(t *testing.T) {
	path := stylePath(t, deckOf(fxP(`algn="ctr"`, `<a:lnSpc><a:spcPct val="150000"/></a:lnSpc>`, fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Indent: floatp(36)}})
	paraHas(t, path, 1, 1, `algn="ctr"`, `marL="457200"`)
	// 行距那条还在
	seg := paraBytes(t, path, 1, 1)
	if !strings.Contains(seg, `<a:spcPct val="150000"/>`) {
		t.Errorf("行距那条被抹掉了\n实际：%s", seg)
	}
}

// TestIndentRejectsOutOfRange 负数和超上限当场拒，文件不碰。
func TestIndentRejectsOutOfRange(t *testing.T) {
	path := stylePath(t, deckOf(fxP("", "", fxRun("甲", ""))))
	if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Indent: floatp(-1)}}}); err == nil {
		t.Error("负缩进被收了")
	}
	if _, err := ApplyParagraphStyles(path, []ParaStyleEdit{
		{Anchor: "s:1.p:1", Style: ParaStyle{Indent: floatp(501)}}}); err == nil {
		t.Error("501 磅缩进被收了")
	}
	// 原件没动
	paraNotHas(t, path, 1, 1, "marL")
}

// TestIndentNilMeansNoChange Indent 为 nil 时 marL 照旧留着（在场≠非空那一条）。
func TestIndentNilMeansNoChange(t *testing.T) {
	path := stylePath(t, deckOf(fxP(`marL="343000"`, "", fxRun("甲", ""))))
	mustApply(t, path, ParaStyleEdit{Anchor: "s:1.p:1", Style: ParaStyle{Bullet: boolp(false)}})
	paraHas(t, path, 1, 1, `marL="343000"`)
}

// boolp/floatp/strp 取字段地址。测试里全部样式字段都要走这三枚：值本身没有意义，
// 「在场」才是被测的那件事。
func boolp(v bool) *bool        { return &v }
func floatp(v float64) *float64 { return &v }
func strp(v string) *string     { return &v }

// stylePath 建夹具并回那份 .pptx 的绝对路径（写侧只认真文件）。
func stylePath(t *testing.T, f fx) string {
	t.Helper()
	return f.build(t)
}
