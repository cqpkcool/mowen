package impl

// Word 三枚工具的参数字典：一张表同时产出「工具页/function calling 上的参数说明」与
// 「把模型交来的 JSON 读成补丁」。
//
// 为什么不让说明与解析各写一遍：这两份一旦分叉，症状是模型照着页面上的键名写了，
// 我们这边读不到那个字段，于是补丁是空的、那条操作照样被报成「已应用」——
// 文件一个字节没变，回执却是成功。同源之后这类错在结构上就没了出口。
// 同一张表还负责认出**没写过的键**：键名写错与字段没给在文件层是同一个形状（都不落地），
// 只能在这里当场点名，否则模型只会看见「成功」。

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

type wordField[T any] struct {
	key  string
	kind string // str / num（可小数）/ int / bool
	desc string
	opts []string // 非空＝枚举，原样进参数表的 enum——合法域只有一处写法
	set  func(v any, p *T)
}

const (
	wkStr  = "str"
	wkNum  = "num"
	wkInt  = "int"
	wkBool = "bool"
)

// wordProps 表 → 参数说明（工具页与 function calling 都读这一份）。
func wordProps[T any](fs []wordField[T]) jsonx.Object {
	out := jsonx.NewObject()
	for _, f := range fs {
		var p jsonx.Object
		switch f.kind {
		case wkNum:
			p = services.Float(f.desc)
		case wkInt:
			p = services.Num(f.desc)
		case wkBool:
			p = services.Bool(f.desc)
		default:
			p = services.Str(f.desc)
		}
		if len(f.opts) > 0 {
			p.Put("enum", jsonx.StrArray(f.opts))
		}
		out.Put(f.key, p)
	}
	return out
}

// wordApply 按表消费 JSON 里的键，回没认出来的键名（顺序就是 Keys() 给的顺序）。
func wordApply[T any](o jsonx.Object, fs []wordField[T], p *T) []string {
	var left []string
	for _, k := range o.Keys() {
		matched := false
		for i := range fs {
			if fs[i].key == k {
				fs[i].set(o.Get(k), p)
				matched = true
				break
			}
		}
		if !matched {
			left = append(left, k)
		}
	}
	return left
}

// wordPatch 把一枚补丁对象读成 *T。
//
// required＝这一条操作离了它就没意义（比如 word_format 的 char），空对象要当场拒；
// required=false 是「这一族没意见」，指针留 nil 交给实现按零补丁处理（插一段不指定格式）。
// 键名写错一律拒而不是默默丢掉：丢掉的字段在实现那一层长得和「用户没要」一模一样，
// 而实现照样会把这条记成 applied。
func wordPatch[T any](o jsonx.Object, fs []wordField[T], who string, required bool) (*T, string) {
	if o.IsEmpty() {
		if required {
			return nil, fmt.Sprintf("%s 没给任何字段（这一条不会落地）", who)
		}
		return nil, ""
	}
	p := new(T)
	if left := wordApply(o, fs, p); len(left) > 0 {
		return nil, fmt.Sprintf("%s 里没有这些字段：%s。可写的字段：%s",
			who, strings.Join(left, "、"), wordFieldKeys(fs))
	}
	return p, ""
}

// ──── 预览页编辑工具栏的复用出口 ────
//
// 预览页那条 HTTP 链（files/doc-format）改的是同一份文件、同一套记法，所以它必须
// 与 word_format/word_typeset 共用这两张表与这套校验——各抄一份就会分叉成
// 「模型能改的记法，工具栏写了却被拒」或反过来（更糟：写出一份 Word 判损坏的文件）。
// 只导出这一个入口，不导出表本身：表是可写字段的唯一定义处，外部只该消费它的结论。

// ParseFormatRequest 把预览页交来的 JSON 读成一次 wordproc 格式改动。
//
// 与 word_format 工具的 wordFormatRequest 同形（同样的键名、同样的枚举、同样的拒法），
// 差别只在：这个入口不做工具层的 resolveOutput（路径由调用方解析好后传入）。
// 回的第二项是「当场拒掉的原因」，非空即整条不落地——不静默丢掉写错的字段。
func ParseFormatRequest(args jsonx.Object) (*spi.FormatRequest, []string) {
	return wordFormatRequest(args)
}

// ParseTypesetRequest 把预览页交来的 JSON 读成一次 wordproc 排版改动（页面设置那一路）。
func ParseTypesetRequest(args jsonx.Object) (*spi.TypesetRequest, []string) {
	return wordTypesetRequest(args)
}

// ParseEditRequest 把预览页交来的 JSON 读成一次 wordproc 结构编辑（插段 / 删段 / 换文字）。
//
// 与 word_edit 工具共用同一份 wordEditRequest：预览页那排「插入分页符」和模型那句编辑
// 说的是同一种话（texts / inserts / deletes 三族，键名逐字）。各写一份的话，分叉的症状是
// 「工具能改、工具栏写了被拒」——而那正是这一族一直刻意避免的错。
func ParseEditRequest(args jsonx.Object) (*spi.EditRequest, []string) {
	return wordEditRequest(args)
}

// ParseCharPatch 把一枚字符补丁对象读成 *spi.CharPatch（预览工具栏的「当前选中态」用）。
func ParseCharPatch(o jsonx.Object) (*spi.CharPatch, string) {
	return wordPatch(o, wordCharFields, "char", true)
}

// ParseParaPatch 把一枚段落补丁对象读成 *spi.ParaPatch。
func ParseParaPatch(o jsonx.Object) (*spi.ParaPatch, string) {
	return wordPatch(o, wordParaFields, "para", true)
}

// wordFieldKeyNames 一张表的全部可写字段名（顺序＝表内顺序）。
func wordFieldKeyNames[T any](fs []wordField[T]) []string {
	names := make([]string, 0, len(fs))
	for _, f := range fs {
		names = append(names, f.key)
	}
	return names
}

// wordFieldKeys 可写字段清单，只进报错文案。
func wordFieldKeys[T any](fs []wordField[T]) string {
	return strings.Join(wordFieldKeyNames(fs), ", ")
}

// ──── 字段名清单的对外出口 ────
//
// 为什么导出清单而不是让调用方抄一份：预览页「布局」那一页要把 doc-layout 递来的每一枚键
// 原样发回这条写侧，「两边是不是同一套名字」只能由**表本身**回答。外部一抄清单，
// 症状是有人新增一列而忘记同步那份抄件时测试照旧报绿——测试比代码更陈旧是最难查的一类假绿。
func CharFieldKeys() []string { return wordFieldKeyNames(wordCharFields) }

// ParaFieldKeys 段落族可写字段名。
func ParaFieldKeys() []string { return wordFieldKeyNames(wordParaFields) }

// PageFieldKeys 页面族可写字段名（doc-layout 的 pages 每一枚就该是这一串，不多不少）。
func PageFieldKeys() []string { return wordFieldKeyNames(wordPageFields) }

// ──── 取值 ────

func wpStr(v any) *string  { s := jsonx.ToString(v); return &s }
func wpNum(v any) *float64 { f := jsonx.ToFloat(v); return &f }
func wpInt(v any) *int     { i := jsonx.ToInt(v); return &i }
func wpBool(v any) *bool   { b := jsonx.ToBool(v); return &b }

// ──── 字符补丁 ────

var wordCharFields = []wordField[spi.CharPatch]{
	{"font", wkStr, "西文字体名。同时写进 ascii 与 hAnsi 两枚", nil, func(v any, p *spi.CharPatch) { p.Font = wpStr(v) }},
	{"font_east_asia", wkStr, "中日韩字形名（rFonts/eastAsia）。混排文档里西文与中文是两枚字体，只设 font 时中文不会变", nil, func(v any, p *spi.CharPatch) { p.FontEastAsia = wpStr(v) }},
	{"size_pt", wkNum, "字号（磅，可小数如 10.5；文件里存半磅）", nil, func(v any, p *spi.CharPatch) { p.SizePt = wpNum(v) }},
	{"bold", wkBool, "加粗。false＝明写关掉", nil, func(v any, p *spi.CharPatch) { p.Bold = wpBool(v) }},
	{"italic", wkBool, "斜体", nil, func(v any, p *spi.CharPatch) { p.Italic = wpBool(v) }},
	{"strike", wkBool, "删除线", nil, func(v any, p *spi.CharPatch) { p.Strike = wpBool(v) }},
	{"underline", wkStr, "下划线线型", []string{"none", "single", "words", "double", "thick", "dotted", "dash", "dotDash", "dotDotDash", "wave", "wavyDouble"}, func(v any, p *spi.CharPatch) { p.Underline = wpStr(v) }},
	{"color", wkStr, "字体颜色：auto 或 6 位十六进制（不带 #）。底色不是颜色，用 highlight", nil, func(v any, p *spi.CharPatch) { p.Color = wpStr(v) }},
	{"highlight", wkStr, "突出底色。这一族只有查表色，任意十六进制会让整份文档被 Word 判损坏", []string{"none", "yellow", "green", "cyan", "magenta", "blue", "red", "darkBlue", "darkCyan", "darkGreen", "darkMagenta", "darkRed", "darkYellow", "darkGray", "lightGray", "black", "white"}, func(v any, p *spi.CharPatch) { p.Highlight = wpStr(v) }},
	{"vert_align", wkStr, "上/下标", []string{"baseline", "superscript", "subscript"}, func(v any, p *spi.CharPatch) { p.VertAlign = wpStr(v) }},
	{"caps", wkBool, "全部显示为大写", nil, func(v any, p *spi.CharPatch) { p.Caps = wpBool(v) }},
	{"small_caps", wkBool, "小型大写", nil, func(v any, p *spi.CharPatch) { p.SmallCaps = wpBool(v) }},
	{"hidden", wkBool, "隐藏文字（Word 里要打开「显示隐藏文字」才看得见）", nil, func(v any, p *spi.CharPatch) { p.Hidden = wpBool(v) }},
	{"spacing_pt", wkNum, "字符间距（磅，可负表示收紧，±1584）", nil, func(v any, p *spi.CharPatch) { p.SpacingPt = wpNum(v) }},
	{"scale_pct", wkNum, "字符横向缩放百分比（1…600）", nil, func(v any, p *spi.CharPatch) { p.ScalePct = wpNum(v) }},
	{"kern_pt", wkNum, "自动字号缩放起算磅值（0…1638，0＝关）", nil, func(v any, p *spi.CharPatch) { p.KernPt = wpNum(v) }},
}

// ──── 段落补丁 ────

// wordParaFields 里 style_id 只改段落指哪条样式，不改样式本身；改样式走 word_typeset 的 styles。
var wordParaFields = []wordField[spi.ParaPatch]{
	{"style_id", wkStr, "套用（或改指）某条已存在的段落样式 id。样式不在该文档里则整条被跳过并列出可用 id", nil, func(v any, p *spi.ParaPatch) { p.StyleID = wpStr(v) }},
	{"align", wkStr, "对齐。两端对齐在文件里叫 both", []string{"left", "center", "right", "both", "distribute"}, func(v any, p *spi.ParaPatch) { p.Align = wpStr(v) }},
	{"line_rule", wkStr, "行距类型：auto 时 line_value 是倍数，atLeast/exact 时是磅。与 line_value 必须一起给", []string{"auto", "atLeast", "exact"}, func(v any, p *spi.ParaPatch) {
		if p.Line == nil {
			p.Line = &spi.LineSpacing{}
		}
		p.Line.Rule = jsonx.ToString(v)
	}},
	{"line_value", wkNum, "行距数值（倍数如 1.5，或磅如 18），必须为正", nil, func(v any, p *spi.ParaPatch) {
		if p.Line == nil {
			p.Line = &spi.LineSpacing{}
		}
		p.Line.Value = jsonx.ToFloat(v)
	}},
	{"space_before_pt", wkNum, "段前距（磅）", nil, func(v any, p *spi.ParaPatch) { p.SpaceBeforePt = wpNum(v) }},
	{"space_after_pt", wkNum, "段后距（磅）", nil, func(v any, p *spi.ParaPatch) { p.SpaceAfterPt = wpNum(v) }},
	{"indent_left_pt", wkNum, "左缩进（磅）。与 indent_left_chars 同时给时以字符那枚为准", nil, func(v any, p *spi.ParaPatch) { p.IndentLeftPt = wpNum(v) }},
	{"indent_right_pt", wkNum, "右缩进（磅）", nil, func(v any, p *spi.ParaPatch) { p.IndentRightPt = wpNum(v) }},
	{"indent_first_pt", wkNum, "首行缩进（磅）；负数＝悬挂缩进", nil, func(v any, p *spi.ParaPatch) { p.IndentFirstPt = wpNum(v) }},
	{"indent_left_chars", wkNum, "左缩进（字符数，中文公文的首行缩进多用这枚：2＝缩进两字）", nil, func(v any, p *spi.ParaPatch) { p.IndentLeftChars = wpNum(v) }},
	{"indent_right_chars", wkNum, "右缩进（字符数）", nil, func(v any, p *spi.ParaPatch) { p.IndentRightChars = wpNum(v) }},
	{"indent_first_chars", wkNum, "首行缩进（字符数）；负数＝悬挂", nil, func(v any, p *spi.ParaPatch) { p.IndentFirstChars = wpNum(v) }},
	{"keep_next", wkBool, "与下一段同页（标题段常用）", nil, func(v any, p *spi.ParaPatch) { p.KeepNext = wpBool(v) }},
	{"keep_lines", wkBool, "保持段内行不跨页", nil, func(v any, p *spi.ParaPatch) { p.KeepLines = wpBool(v) }},
	{"widow_control", wkBool, "孤行控制", nil, func(v any, p *spi.ParaPatch) { p.WidowControl = wpBool(v) }},
	{"page_break_before", wkBool, "该段之前分页", nil, func(v any, p *spi.ParaPatch) { p.PageBreakBefore = wpBool(v) }},
	{"outline_level", wkInt, "大纲级别 0…8（0＝1 级标题）；9＝升为正文文本", nil, func(v any, p *spi.ParaPatch) { p.OutlineLevel = wpInt(v) }},
	{"kinsoku", wkBool, "中文禁则标点（按行首/行尾禁则断行）", nil, func(v any, p *spi.ParaPatch) { p.Kinsoku = wpBool(v) }},
	{"word_wrap", wkBool, "中西混排时允许在中文字符间断行", nil, func(v any, p *spi.ParaPatch) { p.WordWrap = wpBool(v) }},
	{"snap_to_grid", wkBool, "对齐文档网格", nil, func(v any, p *spi.ParaPatch) { p.SnapToGrid = wpBool(v) }},
	{"contextual_spacing", wkBool, "同样式相邻段之间不叠加段后距", nil, func(v any, p *spi.ParaPatch) { p.ContextualSpacing = wpBool(v) }},
}

// ──── 页面补丁 ────

var wordPageFields = []wordField[spi.PagePatch]{
	{"page_w_pt", wkNum, "页宽（磅）。A4＝595.28×841.89，Letter＝612×792，Legal＝612×1008，B5＝498.9×708.7，16K＝744.09×1051.18", nil, func(v any, p *spi.PagePatch) { p.PageWPt = wpNum(v) }},
	{"page_h_pt", wkNum, "页高（磅）", nil, func(v any, p *spi.PagePatch) { p.PageHPt = wpNum(v) }},
	{"landscape", wkBool, "横向：置 true 时交换长宽并补 w:orient，与 Word 的产出一致", nil, func(v any, p *spi.PagePatch) { p.Landscape = wpBool(v) }},
	{"margin_top_pt", wkNum, "上边距（磅，1 厘米＝28.35 磅）", nil, func(v any, p *spi.PagePatch) { p.MarginTopPt = wpNum(v) }},
	{"margin_right_pt", wkNum, "右边距（磅）", nil, func(v any, p *spi.PagePatch) { p.MarginRightPt = wpNum(v) }},
	{"margin_bottom_pt", wkNum, "下边距（磅）", nil, func(v any, p *spi.PagePatch) { p.MarginBottomPt = wpNum(v) }},
	{"margin_left_pt", wkNum, "左边距（磅）", nil, func(v any, p *spi.PagePatch) { p.MarginLeftPt = wpNum(v) }},
	{"gutter_pt", wkNum, "装订线（磅）", nil, func(v any, p *spi.PagePatch) { p.GutterPt = wpNum(v) }},
	{"header_pt", wkNum, "页眉距页边（磅）", nil, func(v any, p *spi.PagePatch) { p.HeaderPt = wpNum(v) }},
	{"footer_pt", wkNum, "页脚距页边（磅）", nil, func(v any, p *spi.PagePatch) { p.FooterPt = wpNum(v) }},
	{"column_count", wkInt, "分栏数（1…45）", nil, func(v any, p *spi.PagePatch) { p.ColumnCount = wpInt(v) }},
	{"column_space_pt", wkNum, "栏间距（磅）", nil, func(v any, p *spi.PagePatch) { p.ColumnSpacePt = wpNum(v) }},
	{"column_sep", wkBool, "分栏之间画分隔线", nil, func(v any, p *spi.PagePatch) { p.ColumnSep = wpBool(v) }},
	{"doc_grid_type", wkStr, "文档网格类型", []string{"default", "lines", "linesAndChars", "snapToChars"}, func(v any, p *spi.PagePatch) { p.DocGridType = wpStr(v) }},
	{"doc_grid_line_pitch_pt", wkNum, "网格行距（磅）", nil, func(v any, p *spi.PagePatch) { p.DocGridLinePitchPt = wpNum(v) }},
	{"doc_grid_char_space", wkInt, "网格字符间距（文件记法，1/4096 磅的整数）", nil, func(v any, p *spi.PagePatch) { p.DocGridCharSpace = wpInt(v) }},
	{"page_num_start", wkInt, "本页起始页码", nil, func(v any, p *spi.PagePatch) { p.PageNumStart = wpInt(v) }},
	{"page_num_fmt", wkStr, "页码格式", []string{"decimal", "upperRoman", "lowerRoman", "upperLetter", "lowerLetter", "chineseCounting", "none"}, func(v any, p *spi.PagePatch) { p.PageNumFmt = wpStr(v) }},
	{"section_start", wkStr, "节的起始位置", []string{"nextPage", "continuous", "evenPage", "oddPage", "nextColumn"}, func(v any, p *spi.PagePatch) { p.SectionStart = wpStr(v) }},
	{"vertical_align", wkStr, "整页垂直对齐", []string{"top", "center", "bottom"}, func(v any, p *spi.PagePatch) { p.VerticalAlign = wpStr(v) }},
	{"title_page", wkBool, "首页不同（页眉页脚）", nil, func(v any, p *spi.PagePatch) { p.TitlePage = wpBool(v) }},
}
