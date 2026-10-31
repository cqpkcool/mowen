package tplimport

// prompt.go：这条导入循环的提示词与那颗强制工具的 schema。
//
// 2026-10-25 按用户裁定泛化（「基本信息 / 教育经历 / 工作经历 / 项目 / 证书 这种信息默认从
// 文档结构中抽取，不要写死，现在是泛化成模板 schema，不是死的」）。这一层的两条口径跟着换：
//  1. **提示词里不再有任何固定栏目清单**。旧形状是从 render 反射三样（SchemaHelp 那份 JSON 骨架、
//     BuiltinSections 那 10 枚顶层键、TemplateRoots 那批 Go 字段名）写进系统提示词。它们答的是
//     「一份合规的简历长什么样」，而上传一份接口文档抽出来的栏目叫「床带数据推入」——把那份清单
//     留在提示词里，模型就照着它编内容（文档里没有「工作经历」也要凑一段）。
//     换成一份**不点名任何栏目**的说明（DefaultSpec）：栏目名从文档自己的结构里抽。
//     ⚠ 「泛化之后仍然把骨架现推一份塞进去」是另一条路，本批没走：那一把尺的真源
//     render.DocSchemaOf 吃的是**模板字节**，而整理那趟的模板正是模型要交的东西（先有鸡的问题），
//     推不出「该有哪些栏」，只能推出「交回来的那份有哪些栏」——后者是落盘之后 schema 读口的事。
//  2. **不再发出厂范例，发上传那份自己的前部**（用户裁定）。旧形状是把库根那一份 classic.html
//     原文贴进系统提示词当「房型」，代价是每个上传的文档都被往那份版式上抄（范例越具体，
//     模型越会抄范例而不是抄用户那份）。现在版式参照就是用户上传文档自己的开头。
//
// 说明书这一节同时是**页面上默认显示、用户可整份改写**的那一段（见 DefaultSpec 的注释）：
// 所以下面 SystemPrompt 只负责在它外面包上「产出方式」那几句机器话，不往里追加栏目名。

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 那颗强制工具的名字与两个参数名（accept 与提示词共用，改一处两处一起变）。
//
// 名字里带 resume 是这条链路的历史（它从「只管简历」那一版长出来），2026-10-25 泛化后**没跟着改**：
// 它是协议字段（模型交回来的调用要按这个名字认，回灌工具结果也按它配对），改名的收益是账面好看，
// 代价是提示词、工具清单、accept、两本 e2e 一起动，而没有任何一条判据会因此更准。
const (
	// toolSaveTemplate 成品文档档/修语法档的工具：交模板 + 数据两样。
	toolSaveTemplate = "save_resume_template"
	// toolSaveData 模板档的工具：模板原样保留，只交数据一样（口径 2）。
	toolSaveData = "save_resume_data"
	// toolReviseTemplate 「按提示词改模板」那一趟的工具：只交改完的模板，不交数据
	// （那一趟不动配套数据，见 revise.go 文件头）。
	toolReviseTemplate = "revise_resume_template"
	// templateField 参数名：整理后的模板（HTML + Go 模板语法）。
	templateField = "template"
	// dataField 参数名：配套数据（模板引用到的那些栏目名做顶层键）。
	dataField = "data"
)

// specExcerptBytes 进系统提示词当「版式参照」的那一截上传原文的长度上限。
//
// 只截开头是因为整份原文本来就在用户消息的最后（UserPrompt 那一手），这一节的作用只有一个：
// 让模型在**读规矩的那一刻**眼前有一份具体的版式可照，而不是等它翻到消息末尾才想起来。
// 6KB 够装一份文档的 <style> 块与头两屏结构，再长就是在为同一份字节付第二遍 token。
const specExcerptBytes = 6000

// ToolName 这一档要模型调的那颗工具名。
func ToolName(mode Mode) string {
	if mode == ModeTemplate {
		return toolSaveData
	}
	return toolSaveTemplate
}

// ToolSpecs 下发的工具清单：**只有这一颗**，配合 ToolChoice="required" 等价于「必须调它」
// （与「AI 新建角色预设」里 forcedCreatePresetSpec 同一手法：清单里只有一颗可选）。
func ToolSpecs(mode Mode) jsonx.Array {
	name := ToolName(mode)
	props := jsonx.NewObject()
	required := []string{dataField}
	desc := "整理后的模板：完整的 HTML 文档，样式内联在 <style> 里，" +
		"内容位置换成 Go 模板引用（{{.文档标题}} 这种照数据键名写的路径）。" +
		"版式照上传那份文档，不要重新设计。"
	if mode == ModeRepair {
		desc = "修好语法之后的模板：在上传那份的基础上**尽量少改**，只改让它解析不过的地方，" +
			"版式、配色、栏目顺序一律保留。"
	}
	if name == toolSaveTemplate {
		props.Put(templateField, jsonx.NewObject().
			Put("type", "string").
			Put("description", desc))
		// 写模板的那两档 template 与 data 都是必交：schema 里少一枚 required，
		// 模型就会只交 data 然后拿「没有交 template」这句回灌重问，白烧一轮。
		required = []string{templateField, dataField}
	}
	props.Put(dataField, jsonx.NewObject().
		Put("type", "object").
		Put("description", dataFieldDesc(mode)+
			"键名与层级必须照系统提示词里那份说明，一个字母都不要改："+
			"写错一个键名，模板里那个位置就什么也印不出来。"))
	arr := jsonx.NewArray()
	arr.Add(jsonx.NewObject().Put("type", "function").Put("function", jsonx.NewObject().
		Put("name", name).
		Put("description", toolDesc(mode, name)).
		Put("parameters", jsonx.NewObject().
			Put("type", "object").
			Put("properties", props).
			Put("required", jsonx.StrArray(required)).
			Put("additionalProperties", false))))
	return arr
}

// toolDesc 那颗工具的一句话职责（模型在清单里读到的就是这一句）。
func toolDesc(mode Mode, name string) string {
	if name == toolSaveData {
		return "交出这份模板的配套数据（模板本体原样保留，不接受改写）"
	}
	if mode == ModeRepair {
		return "交出修好语法的模板与它的配套数据"
	}
	return "交出整理成模板语法的 HTML 与它的配套数据"
}

// dataFieldDesc data 这一格在各档下的来历（三档要的东西不一样，说清楚模型才不会交反）。
func dataFieldDesc(mode Mode) string {
	switch mode {
	case ModeTemplate:
		return "这份模板的配套数据：按模板引用到的字段，给一份**能看出排版效果**的示例内容" +
			"（中文、像真内容、列表型栏目每栏至少一条）；用户提示词里给了真实内容就用真实的。"
	case ModeRepair:
		return "这份模板的配套数据：用户提示词里给了真实内容就照它写，没有就给一份示例内容。"
	default:
		return "从上传那份文档里搬出来的真实内容（不要编造，文档里没有的栏目整栏省略）。"
	}
}

// DefaultSpec 那份「说明书」的缺省正文：进系统提示词的正文，也是上传弹窗里**默认显示、
// 用户可整份改写**的那一段（2026-10-25 用户裁定）。
//
// 三条与旧形状的分别，改这一份前先记住：
//  1. **一个栏目名都不点名**。旧的三样反射（SchemaHelp / BuiltinSections / TemplateRoots）
//     整批退役——留一份清单在这儿，模型就照清单编内容而不是照文档抽栏目（详见本文件头口径 1）。
//  2. **它是纯文本，不是模板拼出来的**。页面上显示的那一份与发出去的那一份必须逐字相同，
//     否则用户改的那一处落进的是他看不见的另一版（这也是它不再反射契约的原因：反射结果会随
//     简历结构体长，而弹窗里那张文本框里的内容必须是他正在改的东西）。
//  3. **里面没有一条判据**。什么是合规数据、什么算一份模板，由 render 那把尺说了算
//     （ValidateDocData / HasTemplateRefs / ParseTemplate，见 import.go 的 accept）；
//     这里的规矩只是把「照什么写」讲给模型听。所以用户改这一格改坏时，后果是被回灌重问，
//     而不是产品收下坏模板。
func DefaultSpec() string {
	return `【这份模板该有哪些栏目】
栏目名不从任何固定清单来，照上传那份文档自己的结构抽：
- 文档里的章节标题、表格的列名、反复出现的那几块，各自成一栏；
- 栏目名照文档里的写法写，中文也行（例如「文档标题」「床带数据推入」）；
- 文档里没有的栏目不要发明；同一栏里反复出现的那几块（每条经历、每个接口、每行表格）收成同一个列表，不要写死成三块。

【配套数据怎么写】
- 交回一份 JSON 对象，最外层每个键对应模板引用到的一个栏目，键名照模板里的写法抄，一个字都不要改；
- 模板写 {{.文档标题}} ，数据里就是 "文档标题": "一段文本"；
  模板写 {{range .接口列表}} … {{.接口名称}} … {{end}} ，数据里就是 "接口列表": [{"接口名称": "一段文本"}]；
- 键名可以用汉字、字母、数字和下划线，不能以数字开头，也不要带点、空格和括号
  （带点会被读成两层内容、带空格会被当成语法里的空白，这种键落盘后永远印不出内容）；
- 值一律写成文本，数字也加引号；列表里的每一项都是对象，一项里面不要再套一层列表，
  多条要点写成该项里的一段文本（用换行分开）；
- 至少要有一个非空的内容，整份都是空字符串会被退回。

【模板覆盖整篇文档，重复结构用循环】
- 整篇文档都是模板：封面、章节标题、表格、代码示例、示例输出，凡是文档里出现的版式都进模板，
  不要整段删掉任何内容（那是把信息丢掉，不是在做模板）。
- 结构**重复出现**的位置收成一个 {{range .列表名}} 循环，不要写成死内容：
  例如「请求参数」「返回数据」这种表格，整张表用 {{range .请求参数}} 包起来，每一行是一条记录；
  一份文档里每段经历、每个接口、每个列表项，也都各自成一个循环，而不是把三四条内容写死成三块。
- 循环里每个字段写成「列表名.字段名」两段（字段名照该列在文档里的叫法，例如 {{.请求参数.名称}}）；
  **表头那一行**（列名 / 名称 / 数据类型 / 长度 / 必填 这种）是固定栏目标题，保持原文字，不要变成 {{.字段}}。
- 表格哪怕只示范了一行数据（文档里就给了一个参数、一条返回字段），那一页也是循环的一个样板：
  把这一行收成 {{range .列表名}}，单元格用「列表名.字段名」两段；不要因为它只有一行就写成死内容。
- 只有「单条具体内容」才放进配套数据：例如一份简历里某人具体的经历文字、某个接口的某条参数值，
  这些每份文档都不同的东西由数据填，版式与结构永远留在模板里。

【模板怎么写】
- 模板语法是 Go 的 html/template；引用就照数据的键名写 {{.文档标题}}
  （英文小写开头的键也认首字母大写的写法，{{.title}} 与 {{.Title}} 印同一份内容，别在一处混用）；
- 列表栏目用 {{range .栏目名}} … {{end}}；可能没有内容的栏目用 {{if .栏目名}} … {{end}} 守住，别渲染出一排空行；
- 会有换行的那段文字，所在的格子要带 white-space:pre-wrap，否则数据里的换行会被压成一行；
- 样式全部写进 <head> 里的一个 <style> 块：不要外链 CSS、不要 JavaScript、不要外部字体、不要图片
  （模板要能离线打开、能直接打印成 PDF）；
- 页面尺寸照上传那份：竖版文档用 @page{size:A4;margin:0} 并把正文那一层写成 width:210mm;min-height:297mm，
  横版幻灯片按它自己的宽高比排；
- 交回来的必须是**完整**的一份 HTML（从 <!doctype html> 到 </html>），不要用省略号或注释代替中间那段。
`
}

// SystemPrompt 系统提示词：身份 + 产出通道 + 说明书（用户可改的那一份）+ 档-specific + 版式参照。
//
// spec 是页面上那一格的正文；空白时回落 DefaultSpec()（见 specText 那条注释的理由）。
// source 是上传那份的字节，只用来截「版式参照」那一节（模板档不发它——那一档的模板原样保留，
// 没有版式要照抄的东西，再贴一遍只是白烧 token）。
func SystemPrompt(mode Mode, spec, source string) string {
	name := ToolName(mode)
	var sb strings.Builder
	sb.WriteString("你是这套模板助手的模板工程师。用户上传一份文档，你要把它变成" +
		"「一份可复用的模板 + 一份配套数据」，交回来由系统落盘并当场渲染给用户看。\n\n")
	sb.WriteString("## 产出方式（硬性）\n")
	sb.WriteString("你的回复**只能是一次 `" + name + "` 工具调用**：整理结果全部作为它的参数交出，" +
		"不允许输出自然语言、markdown 或 ``` 围栏。参数不合格时系统会把不合格的地方回贴给你，" +
		"那时只改被点名的地方、其余原样保留，重新交**完整**的一份。\n\n")
	sb.WriteString("## 怎么写（这一份说明由用户提供，按它执行）\n")
	sb.WriteString(specText(spec) + "\n")
	if name == toolSaveData {
		sb.WriteString("## 模板本体\n")
		sb.WriteString("上传那一份已经是模板，**它会原样保留**：你交什么模板都不被采用，所以不要交模板，" +
			"只交配套数据。数据要覆盖模板引用到的每一个字段，否则预览里那些位置是空的。\n")
		return sb.String()
	}
	sb.WriteString(formatSection(source))
	return sb.String()
}

// specText 用户那一格空白时回落缺省说明书。
//
// 为什么不照空白执行：说明书里那几条（键名不许带点、值都写成文本、交完整的 HTML）背后各有一条判据，
// 整格清空多半是误操作而不是「我要模型没有规矩地干活」。页面上那一格本来就带着缺省正文显示着，
// 用户看得见它被换成什么。
func specText(spec string) string {
	if s := strings.TrimSpace(spec); s != "" {
		return s
	}
	return DefaultSpec()
}

// formatSection 版式参照那一节：上传那份自己的开头一截。
//
// 这一节替代的是旧的「出厂范例（classic 原文）」——口径见本文件头那第 2 条。
// 原文一字节都不改：截断只截尾部，并在截断处说破「整份在最后」，免得模型以为文档就这么长、
// 把后面那些栏目当成「文档里没有」。
func formatSection(source string) string {
	excerpt := strings.TrimSpace(source)
	if excerpt == "" {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## 版式参照（上传那份自己的开头，整份原文在这条消息的最后）\n")
	if len(excerpt) > specExcerptBytes {
		cut := excerpt[:specExcerptBytes]
		// 退到最后一个标签开头处再截：按字节切会砍断一个汉字或一条标签，
		// 而模型会把那半截残字节当成文档本身坏了。
		if i := strings.LastIndexByte(cut, '<'); i > 0 {
			cut = cut[:i]
		} else {
			for len(cut) > 0 && !utf8.ValidString(cut) {
				cut = cut[:len(cut)-1]
			}
		}
		excerpt = cut + "\n（这一节只截到开头，后面的内容整份在这条消息的最后）"
	}
	sb.WriteString(excerpt + "\n")
	sb.WriteString("照这一份自己的版式、配色、字体与栏目顺序排，不要重新设计。\n\n")
	return sb.String()
}

// ReviseToolSpecs 「按提示词改模板」那一趟下发的工具清单：只有一颗，参数只有 template。
//
// 刻意**不收 data**：那一趟改的是模板，配套数据是另一笔账（改完仍按原来那份渲染），
// 让模型顺手交一份数据等于给它一条无声改内容的路——用户要求改配色，结果里面的经历也换了一批。
func ReviseToolSpecs() jsonx.Array {
	arr := jsonx.NewArray()
	arr.Add(jsonx.NewObject().Put("type", "function").Put("function", jsonx.NewObject().
		Put("name", toolReviseTemplate).
		Put("description", "交出按用户要求改好的完整模板（只交模板，不要交数据）").
		Put("parameters", jsonx.NewObject().
			Put("type", "object").
			Put("properties", jsonx.NewObject().Put(templateField, jsonx.NewObject().
				Put("type", "string").
				Put("description", "改好之后的完整模板：在原那份的基础上只改用户点名的地方，"+
					"其余（版式、配色、栏目顺序、字段引用）一律保留，交完整的 HTML 文档。"))).
			Put("required", jsonx.StrArray([]string{templateField})).
			Put("additionalProperties", false))))
	return arr
}

// ReviseSystemPrompt 改模板那一趟的系统提示词：与上传整理共用同一份缺省说明书，
// 差别只在身份与产出通道（工具名不同、不收数据）。
//
// ⚠ 这一趟**不吃用户改过的说明书**：页面上那格编辑属于「上传文档」那条弹窗（用户裁定只点名那一处），
// 改模板那一趟用的是 DefaultSpec()。真要让两处共用，得先想清楚改模板的用户根本没见过那一格。
func ReviseSystemPrompt(source string) string {
	var sb strings.Builder
	sb.WriteString("你是这套模板助手的模板工程师。用户给你**一份已经在用的模板**和一句改法，" +
		"你要按那一句改它，交回来由系统落盘并当场渲染给用户看。\n\n")
	sb.WriteString("## 产出方式（硬性）\n")
	sb.WriteString("你的回复**只能是一次 `" + toolReviseTemplate + "` 工具调用**：改好的模板作为它的参数交出，" +
		"不允许输出自然语言、markdown 或 ``` 围栏。参数不合格时系统会把不合格的地方回贴给你，" +
		"那时只改被点名的地方、其余原样保留，重新交**完整**的一份。\n\n")
	sb.WriteString("## 改动范围的硬要求\n")
	sb.WriteString("- **只改用户点名的地方**：没提到的版式、配色、字号、栏目顺序、字段引用一律原样保留；\n")
	sb.WriteString("- 用户那句话只说了一个方向（例如「更现代一点」）时，按最小改动理解——" +
		"改一处配色或一处间距，不要把整份模板重新设计一遍；\n")
	sb.WriteString("- 不许增删字段引用：原来用 {{.文档标题}} 的位置还是它，别换成别的字段、别删掉；\n")
	sb.WriteString("- 不许把模板退化成成品文档：里面的内容必须是字段引用，不能写成某个人的真实内容。\n\n")
	sb.WriteString("## 怎么写（这一份说明与上传整理那趟同源）\n")
	sb.WriteString(DefaultSpec() + "\n")
	sb.WriteString(formatSection(source))
	return sb.String()
}

// ReviseUserPrompt 改模板那一趟的用户消息：要求 + 原模板。
//
// 原模板放在**最后**，与 UserPrompt 同一个理由：模型对长 prompt 尾部注意力最低，
// 而这一份正是要它逐段照着改的东西。
// parseErr 只有「原模板本来解析不过」时非空——那一趟顺手把语法一起修好，并在提示词里点名。
func ReviseUserPrompt(userHint, html, parseErr string) string {
	var sb strings.Builder
	sb.WriteString("## 这一趟要改什么\n")
	sb.WriteString("下面那份模板按用户的要求改，只改被点名的地方。\n")
	if s := strings.TrimSpace(parseErr); s != "" {
		sb.WriteString("⚠ 这份模板**当前语法解析不过**（" + s + "）：在改动的同时把语法修好。\n")
	}
	sb.WriteString("\n## 用户的要求\n")
	if s := strings.TrimSpace(userHint); s == "" {
		sb.WriteString("（没写具体要求）\n")
	} else {
		sb.WriteString(s + "\n")
	}
	sb.WriteString("\n## 现在的模板（共 " + strconv.Itoa(len(html)) + " 字节）\n")
	sb.WriteString(html)
	sb.WriteString("\n")
	return sb.String()
}

// UserPrompt 用户消息：这一档要干什么 + 用户那句提示词 + 上传的原文。
//
// 上传原文放在**最后**：模型对长 prompt 尾部的注意力最低，而这一份文档正是要它逐段读的东西，
// 排在说明之前就会被说明挤到注意力最差的位置上。
// parseErr 只有修语法档非空（Classify 判它解析不过时的那条错误）。
func UserPrompt(mode Mode, userHint, html, parseErr string) string {
	var sb strings.Builder
	sb.WriteString("## 这一份要怎么处理\n")
	sb.WriteString(taskLine(mode, parseErr) + "\n\n")
	sb.WriteString("## 用户的要求\n")
	if s := strings.TrimSpace(userHint); s == "" {
		sb.WriteString("（没写，按上传那份文档自己的版式与内容处理）\n")
	} else {
		sb.WriteString(s + "\n")
	}
	sb.WriteString("\n## 上传的 HTML（共 " + strconv.Itoa(len(html)) + " 字节）\n")
	sb.WriteString(html)
	sb.WriteString("\n")
	return sb.String()
}

// taskLine 各档那一句任务说明。
func taskLine(mode Mode, parseErr string) string {
	switch mode {
	case ModeTemplate:
		return "上传的已经是一份能用的模板。请读懂它引用了哪些字段，为这些字段交一份配套数据" +
			"（模板本体原样保留，你交的模板不会被采用）。"
	case ModeRepair:
		return "上传的是一份**语法解析不过**的模板（" + parseErr +
			"）。请修好让它解析不过的那几处（尽量少改，版式与内容一律保留），并交一份配套数据。"
	default:
		return "上传的是一份**成品 HTML 文档**（里面是真实内容，没有任何模板引用）。" +
			"请把它整理成一份可复用的模板：版式、配色、字体、栏目顺序照原文保留，不要重新设计；" +
			"把文档里的真实内容搬进配套数据，原来那些位置换成对应的 {{.字段}} 引用；" +
			"同一栏里重复出现的那几块（每段经历、每个条目、每行参数）要收成一个 {{range}} 循环，" +
			"而不是把三条内容写死成三块。" +
			"模板覆盖整篇文档（封面、章节、表格、示例都进模板，重复结构收成循环——见说明书「模板覆盖整篇文档」）：" +
			"结构重复出现的位置（每张参数表、每个列表、每段同构内容）用 {{range}} 包成循环，不要写成死内容；表头行保持原文字。"
	}
}
