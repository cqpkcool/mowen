package spi

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// 模板样式清单：把一份 .docx 的 styles.xml 读回成「写侧发得出的那一份形状」。
//
// 为什么单独开这一族而不是复用 StyleBrief：那一枚是给预览页的样式下拉用的，
// 它刻意只到「认得出、选得中」（ID/Name/Default/Outline），拿它当样式表的本体去算事
// 就会得出「模板里有条标题样式」而不知道标题长什么样。这一族要回答的是第二个问题：
// **这条样式自己写了哪些属性**，所以它交的是 StyleDef——与 word_typeset 收的那份同一个类型，
// 读出来就能原样发回去，中间不需要任何转换层（转换层就是第二把尺子）。
//
// 两条口径写在前面：
//  1. 交的是「样式自己那一份补丁」（w:style/w:pPr 与 w:style/w:rPr），**不做 basedOn 链折叠**。
//     折叠成绝对值也能读，但那样一来模板的继承结构就没了：交付文件里每条样式都得自带全部属性，
//     用户在 Word 里改「标题」的字号，副标题跟着变那层关系就不复存在了。要叠链走 paraBase。
//  2. 搬不走的字段绝不静默：段落边框四边（pBdr 那族）与样式自带的制表位在写侧没有对应旋钮
//     （前者见 ParaPatch 那四条 Border 字段的「只读」说明，后者因为 tabs 压根不进 ParaPatch），
//     所以它们只进 Dropped 点名，绝不出现「读到了却没发出去」这种静默失效。
// 文档默认值那一层复用 spi.DefaultsPatch（word_typeset 收的就是它，读侧再造一份就是第二把尺子）。
//
// 与 DefaultsRead 的分工同读/写那一条：Read 是「Word 现在按什么显示」（稠密、缺省由实现补），
// DefaultsPatch 是「样式表里真写了什么」（稀疏、没写就是 nil）。复刻模板必须用稀疏那一份，
// 否则会把「模板没写」发成「明写关掉」，在交付文件里凭空写进一批没人要求的格式。

// StyleTemplate 一份模板文件读出来的样式表。
type StyleTemplate struct {
	// Engine 由哪一档实现读出来的（进回执，理由同 Layout.Engine：回退必须可解释）。
	Engine string
	// Source 文件名（只有名字，没有绝对路径）：只进文案，让用户知道这张表来自哪一份文件。
	Source string
	// Defaults 文档默认值那一层。
	Defaults DefaultsPatch
	// Styles 全部命名样式，按 styles.xml 里的出现先后排。
	//
	// 不按名字排：按名字排会把「标题 10」排在「标题 2」前面，而样式窗格与复刻顺序都会跟着乱。
	// 段落样式与字符样式都在里面，靠 StyleDef.IsPara 分族——字符样式不能填进 w:pStyle，
	// 但 word_typeset 建它是有用的（超链接、强调这类 run 级样式）。
	Styles []StyleDef
	// Pages 这份模板由哪几类页面拼起来（封面 / 目录 / 正文 / 空白页），按文档里的先后排。
	//
	// 与 Styles 同属「照模板排版」要用的事实：同一份模板的封面、目录、正文常常各占一节，
	// 纸张/边距/页眉页脚距离/页码起始各不相同——只交样式表，模型只能把三类页面按同一套页面设置排。
	//
	// 它是**判**出来的（见 style_template_pages.go 顶部那两条口径），所以每一条都带 Evidence 与
	// Certainty；判错时读者看得见依据，而不是只能接受一个结论。
	Pages []PageKind
	// HfStyles 页眉页脚部件里读到的东西，按（节, 页眉/页脚, w:type）首次出现的先后排。
	//
	// 必须与 Styles 分开：命名样式是「word_typeset 能原样发回去的原料」，而页眉页脚内容
	// 写侧一个旋钮都没有——混进 Styles 会让调用方以为那几条也发得出去。
	HfStyles []HfStyle
	// Direct 正文/标题段落实测出来的直接观感众数，正文那组排第一。
	//
	// 为什么要有这一族：中文老模板的观感大量写在 document.xml 每个段落的直接格式上，
	// styles.xml 里的命名样式反而是空壳（Normal 只有对齐与字号、heading 1 连加粗都没有）。
	// 只交命名样式的话，这类模板复刻出来是「快照里有什么就长什么」——样式对上了，
	// 纸面与模板截然不同。这一族是「段落实际长什么样」的实测（含继承与直接格式的合成结果），
	// 按样式分组的众数；调用方把它并进对应样式再发，交付件才能对上模板的纸面。
	//
	// 它是**统计**出来的，每条属性带「n/m 段」的命中数（见 ParaNotes/CharNotes）；
	// 过半才算数——没有过半众数的属性根本不进补丁。
	Direct []DirectSample
	// Warnings 读这一张表时的结构性说明（没有 styles.xml、样式表读不出结构等）。
	Warnings []string
	// Dropped 模板里写了、但这一层发不出去的那些属性，按样式点名。
	//
	// 取值形如「标题 1：段落边框四边（写侧没有旋钮）」。它必须与 Warnings 分开：
	// 前者是「这份文件有问题」，后者是「我的能力有边界」，混在一起就没人去修该修的那一头。
	Dropped []string
}

// Warn 记一条读表层面的说明。与 Layout.Warn 同一理由：出口只拿得到这一份，没地方去就等于没说。
func (t *StyleTemplate) Warn(f string, args ...any) {
	t.Warnings = append(t.Warnings, fmt.Sprintf(f, args...))
}

// DirectKindBody 正文那一组实测样本的 Kind 值（没有 pStyle 的段落全落在这里）。
const DirectKindBody = "正文"

// DirectSample 一族段落「实际长什么样」的实测众数。
//
// 与 Styles 的分工：Styles 是 styles.xml 里**写了什么**（稀疏、不折链），
// 这一份是 document.xml 里的段落**显示成什么**（docDefaults → 样式链 → 直接格式叠完的结果）。
// 两份都必须交：前者是复刻的原样原料，后者是「这份模板的纸面到底长什么样」的实测——
// 命名样式空壳的模板全靠后者才能对上。
type DirectSample struct {
	// Kind 「正文」或样式给人看的名字（「标题 1」这种，取 w:name）。
	Kind string
	// StyleID 这一组的出处样式 id：正文组是默认段落样式的 id，其余组是段上 pStyle 写的那个。
	// 并入目标是它：交付文件里段落引用的就是这条样式，众数并进它才真的生效。
	StyleID string
	// Paras 参与统计的段数（有文字、不在目录域里、不在表格里的正文段）。
	Paras int
	// Para / Char 众数折出来的稀疏补丁：只有「过半段落同值」的属性才出现，
	// 没有过半众数的属性一律不出现（不替模板发明多数它没有的格式）。
	Para ParaPatch
	Char CharPatch
	// ParaNotes / CharNotes 逐属性的人话注记，一条一个属性，形如
	// 「字号 12pt（28/30 段）」——m 是这一组的段数，n 是命中职数的段数。
	// 补丁只记值不记命中数，命中数住在这里：并入是不是可靠，读者靠它判。
	ParaNotes []string
	CharNotes []string
}

// Drop 点名一条「模板里写了但搬不走」的属性，nm 是给人看的那一行的名字。
func (t *StyleTemplate) Drop(nm, what string) {
	t.Dropped = append(t.Dropped, nm+"："+what)
}

// ───────────────────── 递给模型的那一份 JSON ─────────────────────
//
// 为什么不交稠密读数（StyleBrief/charDense 那一套）而交稀疏补丁：模型拿到的是「照着发一次
// word_typeset」的原料，它必须能区分「模板没写」与「模板明写关掉」——把没写的属性补成缺省值
// 发回去，就等于在交付文件里凭空写进一批格式（这正是 docx_props.go 那条稀疏读侧存在的理由）。
//
// 键名的唯一定义处是下面的 json 标签：ParaPatchWireKeys/CharPatchWireKeys 从同一批标签反射出来，
// 工具表 wordParaFields/wordCharFields 再与这两份清单逐条对账（围栏在 tool/impl 那侧）。
// 手抄一份键名清单的话，工具改名而这里没改，模型发出的样式就会被整条跳过——那是静默失效。

// styleCharWire 一条样式的字符补丁（键名＝wordCharFields）。
type styleCharWire struct {
	Font         *string  `json:"font,omitempty"`
	FontEastAsia *string  `json:"font_east_asia,omitempty"`
	SizePt       *float64 `json:"size_pt,omitempty"`
	Bold         *bool    `json:"bold,omitempty"`
	Italic       *bool    `json:"italic,omitempty"`
	Strike       *bool    `json:"strike,omitempty"`
	Underline    *string  `json:"underline,omitempty"`
	Color        *string  `json:"color,omitempty"`
	Highlight    *string  `json:"highlight,omitempty"`
	VertAlign    *string  `json:"vert_align,omitempty"`
	Caps         *bool    `json:"caps,omitempty"`
	SmallCaps    *bool    `json:"small_caps,omitempty"`
	Hidden       *bool    `json:"hidden,omitempty"`
	SpacingPt    *float64 `json:"spacing_pt,omitempty"`
	ScalePct     *float64 `json:"scale_pct,omitempty"`
	KernPt       *float64 `json:"kern_pt,omitempty"`
}

// styleParaWire 一条样式的段落补丁（键名＝wordParaFields，但不含 style_id）。
//
// style_id 故意不在这里：那一枚是「这一段套哪条样式」，属于段落而不是样式定义；
// 样式自己的 w:pPr 里出现 pStyle 是坏文件，模板读侧也从不填它。
// line_rule 与 line_value 成对出现——工具那侧写明「必须一起给」，只发一枚会被当场拒。
type styleParaWire struct {
	Align             *string  `json:"align,omitempty"`
	LineRule          *string  `json:"line_rule,omitempty"`
	LineValue         *float64 `json:"line_value,omitempty"`
	SpaceBeforePt     *float64 `json:"space_before_pt,omitempty"`
	SpaceAfterPt      *float64 `json:"space_after_pt,omitempty"`
	IndentLeftPt      *float64 `json:"indent_left_pt,omitempty"`
	IndentRightPt     *float64 `json:"indent_right_pt,omitempty"`
	IndentFirstPt     *float64 `json:"indent_first_pt,omitempty"`
	IndentLeftChars   *float64 `json:"indent_left_chars,omitempty"`
	IndentRightChars  *float64 `json:"indent_right_chars,omitempty"`
	IndentFirstChars  *float64 `json:"indent_first_chars,omitempty"`
	KeepNext          *bool    `json:"keep_next,omitempty"`
	KeepLines         *bool    `json:"keep_lines,omitempty"`
	WidowControl      *bool    `json:"widow_control,omitempty"`
	PageBreakBefore   *bool    `json:"page_break_before,omitempty"`
	OutlineLevel      *int     `json:"outline_level,omitempty"`
	Kinsoku           *bool    `json:"kinsoku,omitempty"`
	WordWrap          *bool    `json:"word_wrap,omitempty"`
	SnapToGrid        *bool    `json:"snap_to_grid,omitempty"`
	ContextualSpacing *bool    `json:"contextual_spacing,omitempty"`
}

// styleWire 一条命名样式（键名＝word_typeset 的 styles 项）。
type styleWire struct {
	ID      string         `json:"id"`
	Name    *string        `json:"name,omitempty"`
	Type    *string        `json:"type,omitempty"`
	BasedOn *string        `json:"based_on,omitempty"`
	Next    *string        `json:"next,omitempty"`
	Para    *styleParaWire `json:"para,omitempty"`
	Char    *styleCharWire `json:"char,omitempty"`
}

// wireChar 把稀疏字符补丁折成 JSON 那一层；一条都没写时回 nil，让 omitempty 把整格省掉。
func wireChar(p CharPatch) *styleCharWire {
	w := &styleCharWire{
		Font: strOf(p.Font), FontEastAsia: strOf(p.FontEastAsia), SizePt: p.SizePt,
		Bold: p.Bold, Italic: p.Italic, Strike: p.Strike,
		Underline: strOf(p.Underline), Color: strOf(p.Color), Highlight: strOf(p.Highlight),
		VertAlign: strOf(p.VertAlign), Caps: p.Caps, SmallCaps: p.SmallCaps, Hidden: p.Hidden,
		SpacingPt: p.SpacingPt, ScalePct: p.ScalePct, KernPt: p.KernPt,
	}
	if *w == (styleCharWire{}) {
		return nil
	}
	return w
}

// wirePara 把稀疏段落补丁折成 JSON 那一层，同样「全空＝不出现这一格」。
//
// 行距两枚必须同进同出：工具那侧写明 line_rule 与 line_value 要一起给，只发一枚会被当场拒掉，
// 而「读出来的一半」比「读不出来」更难查。
func wirePara(p ParaPatch) *styleParaWire {
	var rule *string
	var val *float64
	if p.Line != nil && p.Line.Rule != "" {
		r, v := p.Line.Rule, p.Line.Value
		rule, val = &r, &v
	}
	w := &styleParaWire{
		Align: strOf(p.Align), LineRule: rule, LineValue: val,
		SpaceBeforePt: p.SpaceBeforePt, SpaceAfterPt: p.SpaceAfterPt,
		IndentLeftPt: p.IndentLeftPt, IndentRightPt: p.IndentRightPt,
		IndentFirstPt:   p.IndentFirstPt,
		IndentLeftChars: p.IndentLeftChars, IndentRightChars: p.IndentRightChars,
		IndentFirstChars: p.IndentFirstChars,
		KeepNext:         p.KeepNext, KeepLines: p.KeepLines, WidowControl: p.WidowControl,
		PageBreakBefore: p.PageBreakBefore, OutlineLevel: p.OutlineLevel,
		Kinsoku: p.Kinsoku, WordWrap: p.WordWrap, SnapToGrid: p.SnapToGrid,
		ContextualSpacing: p.ContextualSpacing,
	}
	// 边框四边与 style_id 在这里被有意丢掉：前者写侧发不出去（由读侧进 Dropped 点名），
	// 后者不属于样式定义。丢掉的东西不静默，靠的是那一份点名而不是这里的一句注释。
	if *w == (styleParaWire{}) {
		return nil
	}
	return w
}

// wireOf 一条样式 → JSON 那一层。
func wireOf(st StyleDef) styleWire {
	out := styleWire{ID: st.ID, Para: wirePara(st.Para), Char: wireChar(st.Char)}
	if nm := strings.TrimSpace(st.Name); nm != "" {
		out.Name = &nm
	}
	// type 只在字符族上写：工具的缺省就是 paragraph，每条都写一遍是噪音。
	if !st.IsPara {
		t := "character"
		out.Type = &t
	}
	if st.BasedOn != "" {
		v := st.BasedOn
		out.BasedOn = &v
	}
	if st.Next != "" {
		v := st.Next
		out.Next = &v
	}
	return out
}

// StylesJSON 把整张命名样式表排成 JSON 数组（按批的那个函数见 StylesJSONOf）。
func (t *StyleTemplate) StylesJSON() string { return StylesJSONOf(t.Styles) }

// StylesJSONOf 把**这一批**样式排成「可直接塞进 word_typeset 的 styles」那一份 JSON 数组。
//
// 为什么除了方法还要这个按批的：画布上的 Word 模板节点会按白名单与条数上限收出一个子集，
// 并把子集里指向批外的 based_on/next 清掉。此时再交整张表的原文，等于让模型「整份原样发」
// 一份带着悬空引用的数组——写侧 planStyle 碰到批外引用会把那条样式整条跳过，
// 而跳过只出现在回执里。按批只改「发哪几条」，键名形状仍只有 wireOf 一处定义。
//
// 为什么交 JSON 而不是中文描述：模型要做的是原样发一次调用，散文会让它自己猜键名；
// 空字段一律不出现（而不是 `"bold": null`），发回去就是「只改模板写了的那些」。
func StylesJSONOf(defs []StyleDef) string {
	wires := make([]styleWire, 0, len(defs))
	for _, st := range defs {
		wires = append(wires, wireOf(st))
	}
	return marshalIndent(wires)
}

// DefaultsJSON 把文档默认值排成 word_typeset 那一趟的 default_char / default_para 两格。
//
// 只有一格为空时另一格照旧发：整篇默认字号是模板最承重的量，不能因为「段落族没写」就不发。
func (t *StyleTemplate) DefaultsJSON() string { return DefaultsJSONOf(t.Defaults) }

// DefaultsJSONOf 把**这一份**文档默认值排成 default_char / default_para 两格。
//
// 除了整张表还有一个按批的入口（与 StylesJSONOf 同一条理由）：画布上的模板节点会把
// 正文实测众数并进默认值（模板没有 Normal 那条样式时它就是唯一的落点），
// 此时再交整张表的原文就等于没并。键名形状仍只有 defaultsWire 一处定义。
func DefaultsJSONOf(d DefaultsPatch) string {
	return marshalIndent(defaultsWire{Char: wireChar(d.Char), Para: wirePara(d.Para)})
}

// defaultsWire 文档默认值那两格在 word_typeset 里的键名形状。
//
// 用带标签的结构而不是 map：map 会产出 "default_char": null，工具那侧读到 null 与读不到
// 这一格是两种行为，而「模板没写段落默认值」不该被发成「明写要清空它」。
type defaultsWire struct {
	Char *styleCharWire `json:"default_char,omitempty"`
	Para *styleParaWire `json:"default_para,omitempty"`
}

// strOf 空串按「没写」处理：样式表里 w:fonts 只写了半族时读数会是空串，
// 发回去会被工具当成一次字体改动。
func strOf(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}

// marshalIndent 序列化；失败只回一句说明而不是空串——这份文本是要进模型上下文的，
// 空串看起来像「模板里一条样式都没有」，而那与「排不出来」是两件事。
func marshalIndent(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "（样式表排不成 JSON：" + err.Error() + "）"
	}
	return string(b)
}

// wireKeys 反射一排 json 标签，取掉 ,omitempty 之后的键名（声明次序即返回次序）。
//
// 这里反射而不是手抄一份清单：标签是键名的唯一定义处，抄第二份就会有两处不同步的那一天，
// 而键名写错的后果是「模型照发的样式被整条跳过」——静默，且只在真跑模型时暴露。
func wireKeys(sample any) []string {
	tp := reflect.TypeOf(sample)
	out := make([]string, 0, tp.NumField())
	for i := 0; i < tp.NumField(); i++ {
		tag := tp.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		if k, _, _ := strings.Cut(tag, ","); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// CharPatchWireKeys 字符族递出去的键名清单（对账对象：tool/impl 的 wordCharFields）。
func CharPatchWireKeys() []string { return wireKeys(styleCharWire{}) }

// ParaPatchWireKeys 段落族递出去的键名清单（对账对象：tool/impl 的 wordParaFields）。
func ParaPatchWireKeys() []string { return wireKeys(styleParaWire{}) }

// StyleWireKeys 一条样式项顶层的键名清单（对账对象：word_typeset 的 styles 项）。
func StyleWireKeys() []string { return wireKeys(styleWire{}) }
