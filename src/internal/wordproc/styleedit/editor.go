package styleedit

// 样式编辑：文档默认值（w:docDefaults）与命名样式（w:style）两族的落地。
//
// 为什么单独成一个包：这一族有自己的对象（一份 word/styles.xml 的字节）和自己的判据
// （样式 id 存不存在、w:type 对不对、basedOn/next 指得指不得）。判据住在 impl 里的话，
// 第二个使用者要么反向 import impl（成环），要么抄一份（必然漂移）。
//
// 边界按数据划：调用方负责装载与存盘，本包只吃样式表的字节、吐改完的字节。
// 一次调用可能同时改默认值与多条样式，全部攒在同一批替换项里、一次 Splice 拼完——
// 中间存盘会留下一份「默认值改了、样式没改」的文件，而那种半状态在 Word 里看着完全正常。
//
// 底座（元素树、ECMA-376 顺序表、按偏移合并）一律取自 wordproc/wml，本包不自带第二套。

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// docxStyles 实现类：WordprocessingML 样式表（word/styles.xml）的编辑器。
//
// 无状态——每次 Apply 自己装载一份 Sheet，改完吐字节，不落任何东西在自己身上。
// 因此进程级那一个单例（见 factory.go 的 Default）可以被并发调用：状态全在参数与返回值里。
type docxStyles struct{}

// 编译期闸门：实现类必须满足接口。签名漂了就在这一行红，而不是等调用方拿到一句「不支持」。
var _ Editor = (*docxStyles)(nil)

// Apply 在一份 word/styles.xml 的字节上落一次样式编辑。
//
// changed=false 表示这一趟一条都没落地（补丁全空、或全被跳过），调用方据此决定要不要存盘——
// 存一次盘就换一个 zip 时间戳，而「时间戳变了、内容一个字节没变」的文件没法解释给用户。
func (e *docxStyles) Apply(stylesXML []byte, req Request, rep *spi.Report) ([]byte, bool, error) {
	sh, err := wml.LoadSheet(stylesXML)
	if err != nil {
		return nil, false, err
	}
	var out []ooxml.Replacement
	if req.Defaults != nil {
		if out, err = planDefaults(sh, req.Defaults, out, rep); err != nil {
			return nil, false, err
		}
	}
	defined := sh.DefinedStyleIDs()
	// 同一次请求里已排过的样式 id：两条同 id 的补丁会在同一个元素区间上叠替换项，
	// 而 Splice 只管按偏移从后往前落地，不判重叠，两份拼出来是一棵嵌套错乱的树。
	planned := map[string]bool{}
	for _, st := range req.Styles {
		if planned[st.ID] {
			rep.Skip("style:"+st.ID, "同一次请求里给了两条 id 相同的样式，这一条未落地（请合并成一条再发）")
			continue
		}
		planned[st.ID] = true
		added, err := planStyle(sh, st, defined, planned, rep)
		if err != nil {
			return nil, false, err
		}
		out = append(out, added...)
	}
	if len(out) == 0 {
		return stylesXML, false, nil
	}
	return ooxml.Splice(stylesXML, out), true, nil
}

// ──── 下钻与落地：容器清单与下钻路径都在 wml/sheet.go ────

// stylesRoot 样式表的根元素节点。
func stylesRoot(sh *wml.Sheet) (*wml.Node, error) {
	n := sh.Root("styles")
	if n != nil {
		// 空壳样式表（<w:styles/>）不接：往它里面写样式要整枚重写根元素，
		// 而同一次排版里默认值那条也要重写根元素——两个替换项叠在同一个区间上，
		// 拼出来的就是坏文件。这种 part 只可能来自手造的 docx，让 Word 存一次盘即可。
		if wml.IsSelfClosing(sh.Raw, n.Element) {
			return nil, fmt.Errorf("wordproc: %s 是一枚空壳 <w:styles/>，没有默认值也没有样式，"+
				"本模块不在这种样式表里写内容", ooxml.PartStyles)
		}
		return n, nil
	}
	return nil, fmt.Errorf("wordproc: %s 里没有 w:styles 根元素，样式表读不成", ooxml.PartStyles)
}

// nest 把 leaf 那组属性元素落进 host 名下沿 chain 的最内层容器，路径上缺的层整块造出来。
//
// 为什么要这一趟下钻而不是「把整条链重写一遍」：真实文件里 w:docDefaults 通常已经存在，
// 里面已经写着一组 rPr（字体、字号、语言、rsid…）。整块重写会把那些没点名的属性一起抹掉，
// 而它们的缺席在 Word 里表现为「默认字体变回宋体」这种没人会归因到本次操作的变化。
func nest(raw []byte, host *wml.Node, hostTable []string, chain []wml.Level,
	leaf []wml.Slot, prefix string) []ooxml.Replacement {
	inner := host.Child(chain[0].Local)
	if inner == nil {
		// 这一层都不存在，更深处必然也不存在：整块造到叶子，一次落地。
		return wml.MergeSlots(raw, host.Element, host.Children, hostTable,
			[]wml.Slot{{Local: chain[0].Local, XML: nestText(prefix, chain, leaf)}})
	}
	if len(chain) == 1 {
		return wml.MergeSlots(raw, inner.Element, inner.Children, chain[0].Table, leaf)
	}
	return nest(raw, inner, chain[0].Table, chain[1:], leaf, prefix)
}

// nestText 把 chain 一路包到叶子，产出一整块新元素的文本。
func nestText(prefix string, chain []wml.Level, leaf []wml.Slot) string {
	inner := wml.SlotsXML(leaf, chain[len(chain)-1].Table)
	for i := len(chain) - 1; i >= 0; i-- {
		inner = wml.ElWrap(prefix, chain[i].Local, inner)
	}
	return inner
}

// ──── 文档默认值（w:docDefaults）────

// planDefaults 改文档默认值：没有直接格式的段落与 run 全部跟着动。
// 这是「一次改整篇」最便宜的一条路，也是唯一不会被某段的直接格式盖住的那条。
//
// 两族必须在这一个函数里算完、各自最多落一次地：字符族与段落族的宿主是同一条
// w:docDefaults 链，分两次插会往同一个偏移写两次替换项，而 Splice 不判重叠——
// 得到的文件里就有两枚 <w:docDefaults>。CT_Styles 那一段是 maxOccurs=1，Word 判损坏。
func planDefaults(sh *wml.Sheet, p *spi.DefaultsPatch, out []ooxml.Replacement,
	rep *spi.Report) ([]ooxml.Replacement, error) {
	const label = "docDefaults"
	if p.Char.Empty() && p.Para.Empty() {
		rep.Skip(label, spi.ErrNothingToApply.Error()+"（默认值补丁里字符与段落两族都是空的）")
		return out, nil
	}
	if bad := append(spi.CharPatchProblems(p.Char), spi.ParaPatchProblems(p.Para)...); len(bad) > 0 {
		rep.Skip(label, strings.Join(bad, "；"))
		return out, nil
	}
	root, err := stylesRoot(sh)
	if err != nil {
		return out, err
	}
	prefix := wml.PrefixOf(sh.Raw, root.Element)
	dd := root.Child("docDefaults")

	// 每一族先看清三档形状：整条链都在（并进叶子）、容器在而叶子不在（补叶子）、
	// 容器都不在（整块造，攒进本族那一次落地）。
	var create []wml.Slot
	if !p.Char.Empty() {
		leaf := wml.CharSlots(prefix, p.Char,
			spi.OverlayChar(wml.ReadCharPr(sh.Raw, wml.Descend(root, wml.DefaultsCharChain)), p.Char))
		out, create = placeDefaultFamily(sh.Raw, dd, wml.DefaultsCharChain[1:], prefix,
			leaf, out, create)
	}
	if !p.Para.Empty() {
		leaf := wml.ParaSlots(prefix, p.Para,
			spi.OverlayPara(wml.ReadParaPr(sh.Raw, wml.Descend(root, wml.DefaultsParaChain)), p.Para))
		out, create = placeDefaultFamily(sh.Raw, dd, wml.DefaultsParaChain[1:], prefix,
			leaf, out, create)
	}
	if len(create) > 0 {
		// 这一批是本族整块新建的那些：一次 mergeSlots 全落进同一个宿主。
		xml := wml.SlotsXML(create, wml.DocDefaultsOrder)
		if dd == nil {
			out = append(out, wml.MergeSlots(sh.Raw, root.Element, root.Children, wml.StylesRootOrder,
				[]wml.Slot{{Local: "docDefaults",
					XML: wml.ElWrap(prefix, "docDefaults", xml)}})...)
		} else {
			out = append(out, wml.MergeSlots(sh.Raw, dd.Element, dd.Children, wml.DocDefaultsOrder, create)...)
		}
	}
	rep.Apply(label)
	return out, nil
}

// placeDefaultFamily 放一族默认值。tail 是 w:docDefaults 以下那两层
// （rPrDefault→rPr，或 pPrDefault→pPr），形状固定就三种写法，各自对应一种落地：
//
//	整族不在      → 攒进 create，由调用方连同另一族一次落地（它们的宿主是同一枚元素）
//	只有叶子不在  → 往这一族自己的容器里补一层（宿主独属本族，另一族碰不到）
//	一路都在      → 只并进最内层那枚容器，它的兄弟属性一枚都不动
func placeDefaultFamily(raw []byte, dd *wml.Node, tail []wml.Level, prefix string,
	leaf []wml.Slot, out []ooxml.Replacement, create []wml.Slot) ([]ooxml.Replacement, []wml.Slot) {
	var fam *wml.Node
	if dd != nil {
		fam = dd.Child(tail[0].Local)
	}
	if fam == nil {
		inner := wml.ElWrap(prefix, tail[1].Local, wml.SlotsXML(leaf, tail[1].Table))
		return out, append(create, wml.Slot{Local: tail[0].Local,
			XML: wml.ElWrap(prefix, tail[0].Local, inner)})
	}
	if leafHost := fam.Child(tail[1].Local); leafHost != nil {
		return append(out, wml.MergeSlots(raw, leafHost.Element, leafHost.Children,
			tail[1].Table, leaf)...), create
	}
	return append(out, wml.MergeSlots(raw, fam.Element, fam.Children, tail[0].Table,
		[]wml.Slot{{Local: tail[1].Local,
			XML: wml.ElWrap(prefix, tail[1].Local, wml.SlotsXML(leaf, tail[1].Table))}})...), create
}

// ──── 命名样式（w:style）────

// findStyle 按 w:styleId 找那条已有样式。id 比较按字面，不折大小写：
// Word 的样式 id 是区分大小写的，把 "heading1" 认成 "Heading1" 会改错一条。
func findStyle(raw []byte, root *wml.Node, id string) *wml.Node {
	for _, c := range root.Children {
		if c.Local != "style" {
			continue
		}
		if wml.AttrsOf(raw, c.Element).Get("styleId") == id {
			return c
		}
	}
	return nil
}

// styleGroupEnd 新样式的落点：样式组（w:style 一族）的右边界。
//
// 不能一律贴到 w:styles 的结束标签前：CT_Styles 的形状是 docDefaults?、latentStyles?、style*，
// 而真实文件在样式组之后还排着 Word 早年留下的关联与排序那一族元素（w:linked、w:sortOrder 等）。
// 表外的名字在 orderOf 里排到最后，所以这里只认表内那三枚，新样式一定落在样式组末尾、
// 落在那些尾部元素之前。
func styleGroupEnd(root *wml.Node) int64 {
	at := root.Open
	last := wml.OrderOf(wml.StylesRootOrder, "style")
	for _, c := range root.Children {
		if wml.OrderOf(wml.StylesRootOrder, c.Local) <= last {
			at = c.End
		}
	}
	return at
}

// insertInto 把 inner 这串子元素落进宿主：宿主自闭合就整枚改写成对元素，否则插在 at 处。
//
// 两种形状必须都判：<w:style w:type="paragraph" w:styleId="X"/> 没有「内部」可插，
// 直接往起始标签后面写就得到 <w:style .../>新内容 这种配对不上的字节，Word 当场判损坏。
func insertInto(raw []byte, host ooxml.Element, at int64, inner string) ooxml.Replacement {
	if wml.IsSelfClosing(raw, host) {
		return ooxml.Replacement{Start: host.Start, End: host.End,
			Text: []byte(wml.SelfClosingToPair(raw, host, inner))}
	}
	return ooxml.Replacement{Start: at, End: at, Text: []byte(inner)}
}

// styleType 样式的族名（w:type 的字面值）。段落样式与字符样式是两套引用点：
// 一段的 w:pStyle 指到一条 character 样式上，Word 不报错但一个字都不会变。
func styleType(st spi.StyleDef) string {
	if st.IsPara {
		return "paragraph"
	}
	return "character"
}

// styleRefSlots 一条样式的名字与继承引用：w:name / w:basedOn / w:next。
//
// withName 决定名字缺席时是否拿 id 顶上去（出处：wordcraft
// crates/docx/src/write/mod.rs:693，`if st.name.is_empty() { &st.id }`）：
// 新建和「还没有子元素」的旧样式一定要有一枚 w:name，样式窗格里显示的就是它；
// 改已有样式时不硬写——补丁没给名字就把用户起的样式名换回 id，那是一次没人要求的改动。
func styleRefSlots(prefix string, st spi.StyleDef, withName bool) []wml.Slot {
	var out []wml.Slot
	nm := strings.TrimSpace(st.Name)
	if nm == "" && withName {
		nm = st.ID
	}
	if nm != "" {
		out = append(out, wml.Slot{Local: "name", XML: wml.El(prefix, "name", [2]string{"val", nm})})
	}
	if st.BasedOn != "" {
		out = append(out, wml.Slot{Local: "basedOn",
			XML: wml.El(prefix, "basedOn", [2]string{"val", st.BasedOn})})
	}
	if st.Next != "" {
		out = append(out, wml.Slot{Local: "next",
			XML: wml.El(prefix, "next", [2]string{"val", st.Next})})
	}
	return out
}

// styleFormatSlots 一条样式的格式两族，各自包成一枚容器元素。
//
// 走这里的是「没有旧值可叠」的两种场合：新建，以及已有但内部还空着的样式。
// 一条字符样式带 pPr 是合法的（Word 自己就这么存链接样式），所以哪一族有补丁就写哪一族，
// 不按族名硬拦。
func styleFormatSlots(prefix string, st spi.StyleDef) []wml.Slot {
	var out []wml.Slot
	if !st.Para.Empty() {
		out = append(out, wml.Slot{Local: "pPr", XML: wml.ElWrap(prefix, "pPr",
			wml.SlotsXML(wml.ParaSlots(prefix, st.Para, st.Para), wml.PPrOrder))})
	}
	if !st.Char.Empty() {
		out = append(out, wml.Slot{Local: "rPr", XML: wml.ElWrap(prefix, "rPr",
			wml.SlotsXML(wml.CharSlots(prefix, st.Char, st.Char), wml.RPrOrder))})
	}
	return out
}

// planStyle 建或改一条命名样式。
//
// 两处不静默：
//   - id 已经存在是「改这条」而不是「再建一条同名的」——Word 读到两条同 id 只认第一条，
//     第二条约等于没写，用户要的第二次改动就会凭空消失。
//   - w:type 与补丁不一致时拒绝：把一条段落样式原地改成字符样式，
//     全篇引用它的段落会集体失效，而那不是「改样式」的字面意思。
func planStyle(sh *wml.Sheet, st spi.StyleDef, defined, planned map[string]bool,
	rep *spi.Report) ([]ooxml.Replacement, error) {
	label := "style:" + st.ID
	if strings.TrimSpace(st.ID) == "" {
		rep.Skip("style", "样式 id 是空串")
		return nil, nil
	}
	if bad := append(spi.CharPatchProblems(st.Char), spi.ParaPatchProblems(st.Para)...); len(bad) > 0 {
		rep.Skip(label, strings.Join(bad, "；"))
		return nil, nil
	}
	// basedOn 与 next 指的是样式表里的另一条 id。指空了等于「没有继承」，
	// 而用户要的是「跟着标题走」，所以当场拒。同一次请求里前面已经排过的 id 算存在。
	for _, ref := range []struct{ kind, id string }{{"basedOn", st.BasedOn}, {"next", st.Next}} {
		if ref.id == "" || ref.id == st.ID {
			continue
		}
		if !defined[ref.id] && !planned[ref.id] {
			rep.Skip(label, fmt.Sprintf("%s 指向的样式 %q 不在该文档的样式表里%s",
				ref.kind, ref.id, wml.StyleListHint(defined)))
			return nil, nil
		}
	}
	root, err := stylesRoot(sh)
	if err != nil {
		return nil, err
	}
	prefix := wml.PrefixOf(sh.Raw, root.Element)
	existing := findStyle(sh.Raw, root, st.ID)
	if existing == nil {
		all := append(styleRefSlots(prefix, st, true), styleFormatSlots(prefix, st)...)
		// 属性顺序 type 然后 styleId：出处 wordcraft crates/docx/src/write/mod.rs:688
		// 那一句 `let mut a = vec![("w:type", ty), ("w:styleId", st.id.as_str())]`。
		// 缺了这两枚，这条样式在 Word 的样式窗格里没有名字，段落也指不到它。
		rep.Apply(label)
		return []ooxml.Replacement{insertInto(sh.Raw, root.Element, styleGroupEnd(root),
			wml.ElWrapAttrs(prefix, "style",
				[][2]string{{"type", styleType(st)}, {"styleId", st.ID}},
				wml.SlotsXML(all, wml.StyleOrder)))}, nil
	}
	if got := wml.AttrsOf(sh.Raw, existing.Element).Get("type"); got != "" && got != styleType(st) {
		rep.Skip(label, fmt.Sprintf("这条样式已经是 %q（补丁要的是 %q）；原地换族会让全篇引用它的段落集体失效，"+
			"请换个 id 新建", got, styleType(st)))
		return nil, nil
	}
	ref := styleRefSlots(prefix, st, len(existing.Children) == 0)
	if len(existing.Children) == 0 {
		// 还没有任何子元素：名字、继承与格式一次落地。
		// 分两批就是往同一个元素区间叠两个替换项，而 Splice 不判重叠。
		all := append(ref, styleFormatSlots(prefix, st)...)
		if len(all) == 0 {
			rep.Skip(label, spi.ErrNothingToApply.Error()+"（这条样式一个字段都没给）")
			return nil, nil
		}
		rep.Apply(label)
		return []ooxml.Replacement{insertInto(sh.Raw, existing.Element, existing.Open,
			wml.SlotsXML(all, wml.StyleOrder))}, nil
	}
	out := wml.MergeSlots(sh.Raw, existing.Element, existing.Children, wml.StyleOrder, ref)
	if len(out) == 0 && st.Para.Empty() && st.Char.Empty() {
		rep.Skip(label, spi.ErrNothingToApply.Error()+"（这条样式一个字段都没给）")
		return nil, nil
	}
	// 格式两族下钻合并：整枚顶掉会顺手抹掉这条样式里没点名的那些属性。
	if !st.Para.Empty() {
		base := wml.ReadParaPr(sh.Raw, existing.Child("pPr"))
		out = append(out, nest(sh.Raw, existing, wml.StyleOrder,
			[]wml.Level{{Local: "pPr", Table: wml.PPrOrder}},
			wml.ParaSlots(prefix, st.Para, spi.OverlayPara(base, st.Para)), prefix)...)
	}
	if !st.Char.Empty() {
		base := wml.ReadCharPr(sh.Raw, existing.Child("rPr"))
		out = append(out, nest(sh.Raw, existing, wml.StyleOrder,
			[]wml.Level{{Local: "rPr", Table: wml.RPrOrder}},
			wml.CharSlots(prefix, st.Char, spi.OverlayChar(base, st.Char)), prefix)...)
	}
	rep.Apply(label)
	return out, nil
}
