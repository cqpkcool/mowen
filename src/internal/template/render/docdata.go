// docdata.go：通用配套数据的**结构级**校验（2026-10-24 模板库从「只管简历」通用化而来）。
//
// 为什么这一把尺住在 contract.go 之外、而不是接着扩那一把：
//  1. 两把尺要回答的不是同一个问题。contract.go 那把简历尺当年答的是「这是不是一份合规的简历」——
//     它认得 basic.name / experience[].company、会为「缺姓名」「经历缺公司名」判死，
//     而那些判据恰恰是简历业务，对一份上传的 PPT 整理出来的模板全是噪音（它没有工作经历）；
//     本文件答的是「这份数据能不能喂给任意一份模板渲出东西」——只管结构，不管业务含义。
//  2. 画布上那两枚节点（模型调用约束 / 模板渲染）与 export 那条链路现在**都**吃这一把尺：
//     2026-10-25 批次 4 把最后一枚还绑在简历尺上的换了过来（简历业务必填整批退役，
//     「必须有内容」的栏目改由节点上的 requireSections 旋钮说），那一把随之整族退场。
//     把两者合成一把尺，等于让上传一份 PPT 的人先去补一份工作经历。
//
// 于是本文件的判据刻意**薄**：合法 JSON、是对象、键名可被模板引用、值是可渲染的形状、
// 并且至少有一个非空值。具体有哪些键、键叫什么，一律由模板引用到什么决定（见 DocRoots）。

package render

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// DocReport 一次通用数据校验的产出（形状与 Report 对齐，调用方换一把尺不用改写法）。
type DocReport struct {
	// JSON 扶正之后的字节，可直接交给 RenderBytes。
	JSON []byte
	// Keys 这份数据的顶层键（字典序），回执与提示词用它点名「这份模板现在有哪些栏目」。
	Keys []string
	// Notes 形状歪但已自动扶正的位置（不拦路，只告知）
	Notes []Issue
	// Fatals 必须回炉重问的位置（渲出来会是空页面或取不到值）
	Fatals []Issue
}

// OK 这份数据能不能直接送去渲染。
func (r DocReport) OK() bool { return len(r.Fatals) == 0 }

// FatalsText 致命项拼成人话（进回炉那一轮的提示词）。
func (r DocReport) FatalsText() string { return issuesText(r.Fatals) }

// NotesText 扶正项拼成人话。
func (r DocReport) NotesText() string { return issuesText(r.Notes) }

// ─────────────────────────────────────────────────────────── 按栏目/路径问这份数据
//
// 为什么住在这里而不是画布节点里：与 contract.go 那三条 SectionEmpty/FilledSections 同一条动机——
// 「某一栏到底有没有内容」的判据要吃这份数据的形状，而这份形状只有一个真源（本文件扶正出来的那棵树）。
// 节点自己按 map 的键去 switch 一遍，就是第二把尺：模板换一栏、那一处不会跟着长。
// contract.go 那三条同名判据是这一族的先例（按反射出的结构体逐栏问）；换尺之后
// 画布上的调用方只吃下面这三条。

// topObject 扶正后的那份对象。
//
// 每次都从 rep.JSON 现解：JSON 已是 docNormalize 的产物（数字/布尔都收成文本了），
// 再存一份可变结构体等于给 DocReport 添一条「两份说法」的路。解不出来一律答 nil
// ——那是闸门的事（顶层不是对象时 Fatals 里已经写着），这里不编第二条结论。
func (r DocReport) topObject() map[string]any {
	if len(r.JSON) == 0 {
		return nil
	}
	var generic any
	dec := json.NewDecoder(strings.NewReader(string(r.JSON)))
	dec.UseNumber() // 与 ValidateDocData 同一条口径：长数字不许被 float64 截尾
	if err := dec.Decode(&generic); err != nil {
		return nil
	}
	m, _ := generic.(map[string]any)
	return m
}

// SectionEmpty 顶层某一栏在这份数据里是不是**没有内容**。
// 整栏没写、写成 null、空串、空数组、只有 {} 的条目都算没有——与 docHasContent 同源，
// 那一手答的正是「模板渲出来是不是白纸」，这里只是按栏目各问一遍。
func (r DocReport) SectionEmpty(key string) bool {
	obj := r.topObject()
	if obj == nil {
		return true
	}
	v, has := obj[key]
	return !has || !docHasContent(v)
}

// FilledSections 这份数据里真正有内容的顶层栏目（字典序，取自 Keys）。
// 回执与账面用它，读者一眼就能看到「这轮实际收下了哪几栏」。
func (r DocReport) FilledSections() []string {
	var out []string
	for _, k := range r.Keys {
		if !r.SectionEmpty(k) {
			out = append(out, k)
		}
	}
	return out
}

// StringAt 按点分路径取一段文本（"basic.name"）。
//
// 取不到一律返回空串而不报错：调用方拿它去定文件名那一段，「没有」与「有但为空」
// 在这一点上要走同一条路（都是拿不到姓名）。路径上任何一环不是对象、或叶子不是文本，都算取不到。
func (r DocReport) StringAt(path string) string {
	var cur any = r.topObject()
	for _, seg := range strings.Split(path, ".") {
		if seg == "" {
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		v, has := m[seg]
		if !has {
			return ""
		}
		cur = v
	}
	s, _ := cur.(string)
	return s
}

// FirstStringLeaf 这份数据里**第一个有内容的文本叶子**（按顶层键字典序深度优先）。
//
// 命名回落链的最后一级用它：占位路径取不到、模型也没起名、输入里连文件名都没有时，
// 拿正文里第一句真实文本当文件名主干，至少是「这一份交付自己的字」，而不是一个通用名。
// 找不到任何文本（整份都是空对象/空数组）时答空串，让调用方继续往时间戳那一级回落。
func (r DocReport) FirstStringLeaf() string {
	return firstStringLeaf(r.topObject())
}

func firstStringLeaf(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range docSortedKeys(t) {
			if s := firstStringLeaf(t[k]); s != "" {
				return s
			}
		}
	case []any:
		for _, e := range t {
			if s := firstStringLeaf(e); s != "" {
				return s
			}
		}
	case string:
		return strings.TrimSpace(t)
	}
	return ""
}

// maxDocDepth 数据嵌套层数上限。
//
// 为什么要有上限：这份字节要原样落盘、原样进提示词、原样喂给模板，一份刻意套了
// 几千层的 JSON 能把这三处一起拖住。真实文档数据没有超过三四层的，12 层是给足余量之后的天花板。
const maxDocDepth = 12

// docKeyOK 顶层键名能不能被模板引用。
//
// 取值域是**量出来的**（2026-10-25，Go text/template 的词法器实测）：中文、字母、数字（非首位）、
// 下划线都收；首字符是数字直接解析不过；带空格或点**不会报错**——`.床带.推入` 会被读成两层嵌套、
// `{{.x }}` 会把空格当成动作里的空白，于是落盘一份永远渲成 <no value> 的键，比报错坏得多。
//
// 旧注释说「键写成 `我的栏目`，模板里 {{.我的栏目}} 根本写不进来」——这一句不成立，实测收。
// 泛化之后栏目名要从文档自己的章节里抽（一份中文接口文档抽出来的就是「床带数据推入」这种名字），
// 所以那一族键从此是合法键；仍然不许大写 ASCII 开头：模板侧会给小写键补一枚首字母大写的别名
// （docValue/upperFirstKey），用户自己再写一枚 `Title` 就会与 `title` 的别名撞在同一张 map 上，
// 谁盖住谁只看遍历次序——那是随机数，不是判据。
func docKeyOK(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		if !docKeyRune(r, i == 0) {
			return false
		}
	}
	return true
}

// docKeyRune 键名的一个字符合不合规（first＝它是首字符）。
// 与 docKeyHint 共用这一枚判据：提示「该写成什么样」和「判它合不合规」必须是同一套取值域，
// 否则会出现「按提示改完仍然不合规」那种把模型绕进死循环的回炉。
func docKeyRune(r rune, first bool) bool {
	switch {
	case r == '_':
		return true
	case first && r >= 'A' && r <= 'Z':
		return false
	case unicode.IsLetter(r):
		return true
	case first:
		return false // 数字与标点都不许打头（首字符是数字：词法器当场解析不过）
	default:
		return unicode.IsDigit(r)
	}
}

// ValidateDocData 校验一份通用配套数据，产出扶正后的字节与逐条结论。
//
// 契约：不返回 error——「不是合法 JSON」也是一条 fatal 结论而不是异常，
// 因为调用方要把结论原样附在回炉提示词里。
func ValidateDocData(raw []byte) DocReport {
	var rep DocReport
	var generic any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber() // 长数字（身份证那一类）必须留原文，float64 只有 15~16 位有效位
	if err := dec.Decode(&generic); err != nil {
		rep.Fatals = append(rep.Fatals, Issue{Msg: fmt.Sprintf("不是合法的 JSON：%s。"+
			"请只输出一份 JSON 对象，不要包裹代码围栏、不要前后加说明文字", err)})
		return rep
	}
	if generic == nil {
		rep.Fatals = append(rep.Fatals, Issue{Msg: "内容是空的（null）：配套数据至少要写出一个栏目"})
		return rep
	}
	obj, ok := generic.(map[string]any)
	if !ok {
		rep.Fatals = append(rep.Fatals, Issue{Msg: fmt.Sprintf("配套数据必须是一份对象 {…}（实际是%s）",
			jsonShapeOf(generic))})
		return rep
	}
	fixed := docNormalize(obj, "", 1, &rep)
	if fixed == nil {
		return rep
	}
	b, err := json.Marshal(fixed)
	if err != nil {
		rep.Fatals = append(rep.Fatals, Issue{Msg: fmt.Sprintf("扶正后的结构无法重新序列化：%s", err)})
		return rep
	}
	rep.JSON = b
	rep.Keys = docTopKeys(fixed)
	if !docHasContent(fixed) {
		rep.Fatals = append(rep.Fatals, Issue{Msg: "这份数据里一个非空的值都没有：" +
			"模板渲出来会是一张空页面。请按模板引用到的字段填上真实内容"})
	}
	return rep
}

// docNormalize 按可渲染的形状走一个值：能扶正的扶正并记 note，扶不了的记 fatal。
// 返回 nil 表示这个位置该从父对象里删掉（坏值留下的只会是空白栏或渲染报错）。
func docNormalize(v any, path string, depth int, rep *DocReport) any {
	if depth > maxDocDepth {
		rep.Fatals = append(rep.Fatals, Issue{Path: path,
			Msg: fmt.Sprintf("嵌套超过 %d 层，这一条不再往下收（真实文档数据没有这么深）", maxDocDepth)})
		return nil
	}
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		return t
	case json.Number:
		rep.Notes = append(rep.Notes, Issue{Path: path,
			Msg: "这里是数字，已按文本收下（长号码请以字符串书写，免得末几位被改掉）"})
		return t.String()
	case bool:
		rep.Notes = append(rep.Notes, Issue{Path: path,
			Msg: fmt.Sprintf("这里是布尔值 %v，已按文本收下", t)})
		return fmt.Sprintf("%v", t)
	case map[string]any:
		out := map[string]any{}
		for _, k := range docSortedKeys(t) {
			child := docNormalize(t[k], joinPath(path, k), depth+1, rep)
			if child == nil {
				continue
			}
			if path == "" && !docKeyOK(k) {
				// 顶层键要能被模板引用；嵌套层的键是数据自己的事，不卡（中文栏目名在那一层一直是合法的）。
				rep.Fatals = append(rep.Fatals, Issue{Path: k,
					Msg: fmt.Sprintf("顶层键名「%s」模板引用不到：请用字母（中文也行）、数字或下划线，"+
						"首字符不许是数字，也不要带点、空格和括号（模板里就写 {{.%s}}）", k, docKeyHint(k))})
				continue
			}
			out[k] = child
		}
		return out
	case []any:
		out := make([]any, 0, len(t))
		for i, e := range t {
			if nv := docNormalize(e, fmt.Sprintf("%s[%d]", path, i), depth+1, rep); nv != nil {
				out = append(out, nv)
			}
		}
		return out
	}
	rep.Fatals = append(rep.Fatals, Issue{Path: path,
		Msg: fmt.Sprintf("这里应该是文本、对象或数组（实际是%s）", jsonShapeOf(v))})
	return nil
}

// docKeyHint 给一个不合规键名提示它该写成什么样：能改就改，改不出来就给一个通用示例。
//
// 逐字过 docKeyRune（与判据同一套取值域），改完仍然不合规就退回通用示例——
// 「按提示改完还是不合格」会让模型在回炉里绕不出来，宁可给一个肯定合格的例子。
// 首字符是 ASCII 大写时折成小写（那正是 docKeyRune 不许打头的那一枚），首字符是数字则丢掉那一位。
func docKeyHint(k string) string {
	var out []rune
	for _, r := range k {
		if len(out) == 0 && r >= 'A' && r <= 'Z' {
			out = append(out, r-'A'+'a')
			continue
		}
		if docKeyRune(r, len(out) == 0) {
			out = append(out, r)
		}
	}
	s := string(out)
	if !docKeyOK(s) {
		return "title"
	}
	return s
}

// docSortedKeys 键按字典序，输出次序定死（同一份输入两次扶正必须逐字节相同）。
func docSortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// docTopKeys 顶层键清单（字典序）。
func docTopKeys(v any) []string {
	m, _ := v.(map[string]any)
	return docSortedKeys(m)
}

// docHasContent 这份数据里有没有至少一个非空值（渲出来不是一张白纸）。
//
// 判据刻意只看「有没有一个非空字符串」：通用化之后没有「姓名」这种必填字段可卡，
// 而「整份数据都是空串/空对象/空数组」正是模板渲成白页的唯一通用成因。
func docHasContent(v any) bool {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t) != ""
	case map[string]any:
		for _, k := range docSortedKeys(t) {
			if docHasContent(t[k]) {
				return true
			}
		}
	case []any:
		for _, e := range t {
			if docHasContent(e) {
				return true
			}
		}
	case json.Number:
		return true
	case bool:
		return true
	}
	return false
}
