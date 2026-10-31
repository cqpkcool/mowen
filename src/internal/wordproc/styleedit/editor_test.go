package styleedit

// 样式编辑这一族自己的用例：全部走 Editor 那道口（字节进、字节出），不碰归档也不碰存盘。
//
// 为什么 impl 那套 Type 用例之外还要这一套：impl 从「文件」进门，看得见落盘的字节，
// 却看不见本包对调用方许下的三条承诺——
//   - changed=false 时必须原样吐回字节（调用方据此不存盘，否则多一份「时间戳变了、内容没变」的文件）；
//   - 一次调用可能改两个家族，但只出一批替换项、一次 Splice；
//   - 实现类无状态，所以工厂那枚进程级单例可以被并发调用。
//
// 这三条都长在本包的边界上，只能在边界上量。

import (
	"bytes"
	"strings"
	"sync"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

const (
	// wNS 样式表根元素上的命名空间声明。前缀必须由它推出来（wml.PrefixOf）：
	// 夹具里把内层写死成 "w:" 之外再换一枚前缀跑一次，才算真验过「不写死前缀」那句话。
	wNS     = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`
	xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
)

// stylesDoc 把样式表内层包成一份完整的 word/styles.xml 字节。
func stylesDoc(inner string) []byte {
	return []byte(xmlHead + "<w:styles " + wNS + ">" + inner + "</w:styles>")
}

// withDefaults 一份带默认字符属性的样式表：默认 10.5 磅（21 半磅）Times New Roman + 宋体，外加一条 Normal。
const withDefaults = `<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Times New Roman" w:eastAsia="SimSun"/>` +
	`<w:sz w:val="21"/><w:szCs w:val="21"/>` +
	`</w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>`

// containsStr 判决清单里有没有这一条。
func containsStr(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// skipped 按锚点取回那一条跳过；没有就返回 nil。
func skipped(rep *spi.Report, anchor string) *spi.SkippedOp {
	for i := range rep.Skipped {
		if rep.Skipped[i].Anchor == anchor {
			return &rep.Skipped[i]
		}
	}
	return nil
}

// TestApplyDefaultsAndStyleInOnePass 默认值与新建样式同批落地：一次调用、一批替换项、一份字节。
//
// 这里盯的是两族合批最坏的那条后果：w:docDefaults 与 w:style 的宿主是同一条链，
// 分两次插就得到两枚 <w:docDefaults>，而 CT_Styles 那一段是 maxOccurs=1——Word 判文件损坏。
func TestApplyDefaultsAndStyleInOnePass(t *testing.T) {
	const id = "公文标题"
	in := stylesDoc(withDefaults)
	rep := &spi.Report{}
	out, changed, err := New().Apply(in, Request{
		Defaults: &spi.DefaultsPatch{Char: spi.CharPatch{SizePt: wml.PFloat(14)}},
		Styles: []spi.StyleDef{{ID: id, IsPara: true,
			Para: spi.ParaPatch{Align: wml.PStr(string(spi.AlignCenter))},
			Char: spi.CharPatch{FontEastAsia: wml.PStr("SimHei"), SizePt: wml.PFloat(22)}}},
	}, rep)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if !changed {
		t.Fatalf("两族都给了补丁，却回报 changed=false")
	}
	for _, want := range []string{"docDefaults", "style:" + id} {
		if !containsStr(rep.Applied, want) {
			t.Errorf("判决里缺一条已应用 %q，实际 Applied=%v", want, rep.Applied)
		}
	}
	if len(rep.Skipped) > 0 {
		t.Errorf("不该有跳过：%+v", rep.Skipped)
	}
	s := string(out)
	// 默认字号按半磅记：14 磅＝28，成对的 szCs 同值（本模块只有一个字号字段，发射时补齐另一半）。
	if !strings.Contains(s, `<w:sz w:val="28"/>`) || !strings.Contains(s, `<w:szCs w:val="28"/>`) {
		t.Errorf("默认字号没按半磅记法成对写出：\n%s", s)
	}
	if strings.Contains(s, `w:val="21"`) {
		t.Errorf("旧的 21 半磅没被顶掉：\n%s", s)
	}
	// 下钻合并的底线：补丁没点名的默认字体一枚都不许掉。
	for _, keep := range []string{`w:ascii="Times New Roman"`, `w:eastAsia="SimSun"`} {
		if !strings.Contains(s, keep) {
			t.Errorf("默认值里这一项被抹掉了：%s", keep)
		}
	}
	// 新建的样式必须带 w:type 与 w:styleId：缺了这两枚，Word 把它当匿名样式丢弃，
	// 而文件照旧能打开——那是最难发现的一种失效。
	if !strings.Contains(s, `<w:style w:type="paragraph" w:styleId="`+id+`">`) {
		t.Errorf("新样式没有以带属性的成对元素写出：\n%s", s)
	}
	// 补丁没给名字时按 id 顶上：样式窗格里显示的就是 w:name。
	if !strings.Contains(s, `<w:name w:val="`+id+`"/>`) {
		t.Errorf("新样式缺 w:name（或没按 id 顶上）：\n%s", s)
	}
	if !strings.Contains(s, `<w:jc w:val="center"/>`) || !strings.Contains(s, `<w:sz w:val="44"/>`) {
		t.Errorf("新样式的段落/字符格式没落地：\n%s", s)
	}
	if n := strings.Count(s, "<w:docDefaults"); n != 1 {
		t.Errorf("w:docDefaults 应该有 1 枚，实际 %d 枚（两族分两次插就是这个形状）：\n%s", n, s)
	}

	// 拼完的字节仍是能被重新装载的结构，且新样式内部按 CT_Style 的顺序排（pPr 在 rPr 之前）。
	sh, err := wml.LoadSheet(out)
	if err != nil {
		t.Fatalf("落成的字节读不回：%v", err)
	}
	if !sh.DefinedStyleIDs()[id] {
		t.Fatalf("样式表里没有这条新定义的样式 %q：\n%s", id, s)
	}
	root, err := stylesRoot(sh)
	if err != nil {
		t.Fatalf("重装载后样式表根读不出：%v", err)
	}
	n := findStyle(out, root, id)
	if n == nil {
		t.Fatalf("findStyle 找不到新建的 %q", id)
	}
	var got []string
	for _, c := range n.Children {
		got = append(got, c.Local)
	}
	if want := []string{"name", "pPr", "rPr"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("新样式的子元素顺序应为 %v，实际 %v", want, got)
	}
	// 入参那份字节不许被就地改写：调用方拿它对比新旧，脏了就再也量不出改了什么。
	if bytes.Equal(in, out) {
		t.Fatalf("输出与输入逐字相同，说明这一次什么都没写")
	}
	if !bytes.Equal(in, stylesDoc(withDefaults)) {
		t.Errorf("Apply 改写了调用方传进来的字节：%q", string(in))
	}
}

// TestApplyNothingToApplyIsByteIdentical 一条都没落地时：changed=false，且吐回的是同一份字节。
//
// 这条判据承重的是调用方那一句「不存盘」。存一次盘就换一个 zip 时间戳，
// 而「时间戳变了、内容一个字节没变」的文件没法解释给用户。
func TestApplyNothingToApplyIsByteIdentical(t *testing.T) {
	in := stylesDoc(withDefaults)
	rep := &spi.Report{}
	out, changed, err := Default().Apply(in, Request{Defaults: &spi.DefaultsPatch{}}, rep)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if changed {
		t.Errorf("空补丁不该报 changed=true")
	}
	if !bytes.Equal(in, out) {
		t.Errorf("空补丁吐回了不同的字节：\n%s", string(out))
	}
	sk := skipped(rep, "docDefaults")
	if sk == nil {
		t.Fatalf("空默认值补丁必须留下一条跳过判决，实际 Skipped=%+v", rep.Skipped)
	}
	if !strings.Contains(sk.Reason, spi.ErrNothingToApply.Error()) {
		t.Errorf("跳过原因没点名「没有给出任何要改的字段」：%q", sk.Reason)
	}
}

// TestApplyEmptyStyleIDSkips 样式 id 是空串时当场拒，而不是建一条没有 id 的匿名样式。
//
// 匿名样式在 Word 里被丢弃，文件却照样能打开——回执「已应用」而用户看不见，正是本族禁令。
func TestApplyEmptyStyleIDSkips(t *testing.T) {
	in := stylesDoc(withDefaults)
	rep := &spi.Report{}
	out, changed, err := New().Apply(in, Request{
		Styles: []spi.StyleDef{{ID: "", IsPara: true,
			Char: spi.CharPatch{Bold: wml.PBool(true)}}}}, rep)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if changed || !bytes.Equal(in, out) {
		t.Errorf("空 id 的样式照样落了地：changed=%v\n%s", changed, string(out))
	}
	sk := skipped(rep, "style")
	if sk == nil || !strings.Contains(sk.Reason, "样式 id 是空串") {
		t.Errorf("缺一条点名「样式 id 是空串」的跳过判决，实际 %+v", rep.Skipped)
	}
}

// TestApplyUnknownBasedOnSkips basedOn 指向样式表里没有的 id 时拒，且把现有 id 列出来。
//
// 指空了等于「没有继承」，而用户要的是「跟着标题走」——静默建一条无继承的样式，
// 版式会差一整档，回执上却写着成功。
func TestApplyUnknownBasedOnSkips(t *testing.T) {
	in := stylesDoc(withDefaults)
	rep := &spi.Report{}
	out, changed, err := New().Apply(in, Request{
		Styles: []spi.StyleDef{{ID: "报告标题", BasedOn: "不存在的那条", IsPara: true}}}, rep)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if changed || !bytes.Equal(in, out) {
		t.Errorf("basedOn 指向不存在的样式却落了地：changed=%v", changed)
	}
	sk := skipped(rep, "style:报告标题")
	if sk == nil {
		t.Fatalf("缺一条 basedOn 的跳过判决，实际 %+v", rep.Skipped)
	}
	for _, want := range []string{"basedOn", "不存在的那条", "Normal"} {
		if !strings.Contains(sk.Reason, want) {
			t.Errorf("跳过原因缺这一截点名：%q（全文 %q）", want, sk.Reason)
		}
	}
}

// TestApplyStyleTypeFlipRejected 把已有段落样式原地改成字符样式必须拒。
//
// 段落样式与字符样式是两套引用点：原地换族后全篇引用它的段落集体失效，
// 而文件照旧合法——那不是「改样式」的字面意思，只能拒。
func TestApplyStyleTypeFlipRejected(t *testing.T) {
	in := stylesDoc(withDefaults)
	rep := &spi.Report{}
	out, changed, err := New().Apply(in, Request{
		Styles: []spi.StyleDef{{ID: "Normal", IsPara: false,
			Char: spi.CharPatch{Bold: wml.PBool(true)}}}}, rep)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if changed || !bytes.Equal(in, out) {
		t.Errorf("换族请求照样落了地：changed=%v\n%s", changed, string(out))
	}
	sk := skipped(rep, "style:Normal")
	if sk == nil || !strings.Contains(sk.Reason, `已经是 "paragraph"`) {
		t.Errorf("缺一条点名族名冲突的跳过判决，实际 %+v", rep.Skipped)
	}
	if strings.Contains(string(out), `<w:style w:type="character" w:styleId="Normal"`) {
		t.Errorf("Normal 的 w:type 被改掉了")
	}
}

// TestApplyMergeKeepsUnnamed 改已有样式的一条格式时，那条样式里没点名的属性一枚都不动。
//
// 判据分三面：同族内没点名的属性（段前距、居中、粗体）、样式自己的名字与继承，
// 以及新值真的按半磅写出。整枚顶掉的话三面一起丢，而 Word 里只表现为「样式被重置了」。
func TestApplyMergeKeepsUnnamed(t *testing.T) {
	const heading = `<w:style w:type="paragraph" w:styleId="Heading1">` +
		`<w:name w:val="标题 1"/><w:basedOn w:val="Normal"/>` +
		`<w:pPr><w:spacing w:before="240" w:after="120"/><w:jc w:val="center"/></w:pPr>` +
		`<w:rPr><w:b/><w:sz w:val="32"/><w:szCs w:val="32"/></w:rPr></w:style>`
	in := stylesDoc(withDefaults + heading)
	rep := &spi.Report{}
	out, changed, err := New().Apply(in, Request{
		Styles: []spi.StyleDef{{ID: "Heading1", IsPara: true,
			Char: spi.CharPatch{SizePt: wml.PFloat(18)}}}}, rep)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if !changed {
		t.Fatalf("给了字号却回报 changed=false")
	}
	s := string(out)
	if !strings.Contains(s, `<w:sz w:val="36"/>`) {
		t.Errorf("字号没按半磅改写（18 磅＝36）：\n%s", s)
	}
	for _, keep := range []string{
		`<w:name w:val="标题 1"/>`, `<w:basedOn w:val="Normal"/>`,
		`<w:spacing w:before="240" w:after="120"/>`, `<w:jc w:val="center"/>`, `<w:b/>`,
	} {
		if !strings.Contains(s, keep) {
			t.Errorf("这条样式里没点名的东西被抹掉了：%s", keep)
		}
	}
	// 补丁没给名字时不许拿 id 顶上去：那是一次没人要求的改动（样式名从「标题 1」变成 "Heading1"）。
	if strings.Contains(s, `<w:name w:val="Heading1"/>`) {
		t.Errorf("已有样式的名字被硬写成 id：\n%s", s)
	}
}

// TestApplySelfClosingStyleBecomesPair 已有样式是自闭合空壳时，必须整枚改写成配对元素。
//
// <w:style w:type="paragraph" w:styleId="X"/> 没有「内部」可插：直接往起始标签后面写字节
// 就得到 <w:style .../>新内容 这种配对不上的形状，Word 当场判损坏。
// 判据不看字符串，看重新装载后的树——字节配不上时那枚元素要么还是自闭合、要么子元素挂错地方。
func TestApplySelfClosingStyleBecomesPair(t *testing.T) {
	in := stylesDoc(
		`<w:style w:type="paragraph" w:styleId="Normal"><w:name w:val="Normal"/></w:style>` +
			`<w:style w:type="paragraph" w:styleId="Cover"/>`)
	rep := &spi.Report{}
	out, changed, err := New().Apply(in, Request{
		Styles: []spi.StyleDef{{ID: "Cover", Name: "封面标题", IsPara: true,
			Para: spi.ParaPatch{Align: wml.PStr(string(spi.AlignCenter))},
			Char: spi.CharPatch{Bold: wml.PBool(true)}}}}, rep)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if !changed {
		t.Fatalf("给了格式却回报 changed=false")
	}
	s := string(out)
	if strings.Contains(s, `w:styleId="Cover"/>`) {
		t.Errorf("那枚空壳样式仍是自闭合，插进去的字节配不上对：\n%s", s)
	}
	sh, err := wml.LoadSheet(out)
	if err != nil {
		t.Fatalf("改完的字节读不回（多半是元素没配上对）：%v", err)
	}
	root, err := stylesRoot(sh)
	if err != nil {
		t.Fatalf("重装载后样式表根读不出：%v", err)
	}
	n := findStyle(out, root, "Cover")
	if n == nil {
		t.Fatalf("找不到 Cover 这条样式：\n%s", s)
	}
	if wml.IsSelfClosing(out, n.Element) {
		t.Errorf("树上 Cover 仍是自闭合元素")
	}
	var got []string
	for _, c := range n.Children {
		got = append(got, c.Local)
	}
	if want := []string{"name", "pPr", "rPr"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("Cover 的子元素应为 %v，实际 %v：\n%s", want, got, s)
	}
	if !strings.Contains(s, `<w:rPr><w:b/><w:bCs/></w:rPr>`) {
		t.Errorf("字符格式没包在 w:rPr 里落进这条样式：\n%s", s)
	}
}

// TestApplyOnOtherNamespacePrefix 前缀不写死：样式表根用 p: 声明 WordprocessingML 时，
// 新写的每一枚元素与属性都跟着用 p:。
//
// 这条专门盯「夹具恰好是 w:」那半边：所有发射都从 PrefixOf 拿前缀，
// 写死 "w:" 在这一份输入上会立刻产出未声明的前缀，文件当场无效。
func TestApplyOnOtherNamespacePrefix(t *testing.T) {
	const pNS = `xmlns:p="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`
	in := []byte(xmlHead + "<p:styles " + pNS + ">" +
		`<p:style p:type="paragraph" p:styleId="Normal"><p:name p:val="Normal"/></p:style>` +
		"</p:styles>")
	rep := &spi.Report{}
	out, changed, err := New().Apply(in, Request{
		Defaults: &spi.DefaultsPatch{Char: spi.CharPatch{SizePt: wml.PFloat(12)}},
		Styles: []spi.StyleDef{{ID: "落款", IsPara: true,
			Para: spi.ParaPatch{Align: wml.PStr(string(spi.AlignRight))}}}}, rep)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if !changed {
		t.Fatalf("给了补丁却回报 changed=false")
	}
	s := string(out)
	if strings.Contains(s, "w:") {
		t.Errorf("前缀写死成 w: 了（这份样式表声明的是 p:）：\n%s", s)
	}
	if !strings.Contains(s, `<p:sz p:val="24"/>`) ||
		!strings.Contains(s, `<p:style p:type="paragraph" p:styleId="落款">`) ||
		!strings.Contains(s, `<p:jc p:val="right"/>`) {
		t.Errorf("新写的元素没跟着宿主前缀：\n%s", s)
	}
}

// TestApplyRejectsShellStylesRoot 空壳样式表（<w:styles/>）当场报错，不静默整枚重写根元素。
//
// 往空壳里写要重写整枚根元素，而同一次排版里默认值那族也要重写它——
// 两个替换项叠在同一个区间上，拼出来就是坏文件。
func TestApplyRejectsShellStylesRoot(t *testing.T) {
	in := []byte(xmlHead + "<w:styles " + wNS + "/>")
	_, changed, err := New().Apply(in, Request{
		Styles: []spi.StyleDef{{ID: "Any", IsPara: true,
			Char: spi.CharPatch{Bold: wml.PBool(true)}}}}, &spi.Report{})
	if err == nil {
		t.Fatalf("空壳样式表没有报错")
	}
	if changed {
		t.Errorf("报错的同时还报了 changed=true")
	}
	if !strings.Contains(err.Error(), "空壳") {
		t.Errorf("错误信息没点名「空壳」：%v", err)
	}
}

// TestApplyRejectsPartWithoutStylesRoot 拿到的根本不是样式表时报错，而不是当「没有样式」新建一份。
//
// 静默新建会把正文或关系表整枚改写成样式表——文件仍然能压缩进包，Word 打开时才发现全坏了。
func TestApplyRejectsPartWithoutStylesRoot(t *testing.T) {
	in := []byte(xmlHead + "<w:document " + wNS + `><w:body><w:p><w:r><w:t>甲</w:t></w:r></w:p>` +
		"</w:body></w:document>")
	_, changed, err := New().Apply(in, Request{
		Defaults: &spi.DefaultsPatch{Char: spi.CharPatch{SizePt: wml.PFloat(12)}}}, &spi.Report{})
	if err == nil {
		t.Fatalf("非样式表的字节没有报错")
	}
	if changed {
		t.Errorf("报错的同时还报了 changed=true")
	}
	if !strings.Contains(err.Error(), "没有 w:styles 根元素") {
		t.Errorf("错误信息没点名缺根元素：%v", err)
	}
}

// TestDefaultIsStateless 工厂那枚单例必须无状态：同一份输入并发跑，每一次结果逐字相同，
// 且都不改写调用方那份字节。
//
// 这里不判「两次 Default() 指针相等」——docxStyles 是零字节类型，
// &docxStyles{} 恒等于运行期那一个共享指针，那种断言永远为真、什么也没钉住。
// 钉得住的是「状态全在参数与返回值里」这句承诺本身。
func TestDefaultIsStateless(t *testing.T) {
	in := stylesDoc(withDefaults)
	req := Request{Defaults: &spi.DefaultsPatch{Char: spi.CharPatch{SizePt: wml.PFloat(14)}}}
	ed := Default()
	var first []byte
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, changed, err := ed.Apply(in, req, &spi.Report{})
			if err != nil {
				t.Errorf("并发调用报错：%v", err)
				return
			}
			if !changed {
				t.Error("并发调用回报 changed=false")
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if first == nil {
				first = out
			} else if !bytes.Equal(first, out) {
				t.Error("并发调用之间串了字节：实现类有状态")
			}
		}()
	}
	wg.Wait()
	if first == nil {
		t.Fatalf("一次都没成功")
	}
	if !bytes.Equal(in, stylesDoc(withDefaults)) {
		t.Errorf("Apply 就地改写了入参字节")
	}
}
