// contract.go：简历契约的**形状层**——由 ResumeRenderData 反射出来的键清单与空骨架，
// 加上「这份 HTML 到底算不算模板」那两把尺。
//
// 这里曾经住着简历 JSON 的严格校验（Validate：按形状扶正、未知键与缺姓名判死）。
// 2026-10-25 模板库泛化之后，画布上那两枚节点换吃 docdata.go 的 ValidateDocData
// ——形状来自**当前正在用的那一份模板**，而不是简历结构体；那一族随产品侧读者一起退场。
//
// 两条仍然承重的口径：
//  1. 键的白名单不许手抄：BuiltinSections / SchemaHelp / TemplateRoots 全由 json tag 现算。
//     抄一份清单，就会有一处加了字段、另一处判它「多余的键」。
//  2. 两把分档尺的取值域不同，别搬错：简历链路用 LooksLikeTemplate（只认契约根名），
//     通用模板库用 HasTemplateRefs（任何 `.字段` 引用都认，包括中文栏目名）。
package render

import (
	"encoding/json"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Issue 一条校验结论。
type Issue struct {
	// Path JSON 路径，记法与模板引用同形：basic.name / experience[0].details / customData.语言
	Path string `json:"path"`
	// Msg 人话说明，直接进回炉那一轮的提示词（模型读得懂才算约束生效）
	Msg string `json:"msg"`
}

func issuesText(list []Issue) string {
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	for _, it := range list {
		b.WriteString("- ")
		if it.Path != "" {
			b.WriteString(it.Path)
			b.WriteString("：")
		}
		b.WriteString(it.Msg)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// ─────────────────────────────────────────────────────────── 形状（反射而来）

// shapeKind 一个 JSON 位置的期望形状类别。取值域只有下面五枚。
type shapeKind int

const (
	shapeObject shapeKind = iota // 对象：键由 fields 限定
	shapeString                  // 字符串：数组与数字/布尔都属「歪但扶得正」
	shapeSlice                   // 数组：逐元素按 elem 判
	shapeMap                     // 字符串键的对象字典（如 customData）：键自由、值按 elem 判
	shapeFree                    // 不收约束（map[string]any 里的 any）：原样留着
)

// shape 简历 JSON 某一层的期望形状。
type shape struct {
	kind   shapeKind
	fields []shapeField // kindObject：模板认得的键
	elem   *shape       // kindSlice/kindMap：元素（或字典值）的形状
}

// shapeField 对象里的一个键。
type shapeField struct {
	name  string // JSON 侧键名（json tag），模板与 resume.json 都用它
	shape *shape
}

var (
	dataShapeOnce sync.Once
	dataShape     *shape
)

// resumeShape 由 ResumeRenderData 反射出整份简历的形状，进程内构造一次。
func resumeShape() *shape {
	dataShapeOnce.Do(func() { dataShape = shapeOf(reflect.TypeOf(ResumeRenderData{})) })
	return dataShape
}

// shapeOf 把一个 Go 类型翻成形状。翻不过去的一律落 shapeFree：
// 这一层只负责「模板吃不吃得下」，不负责描述任何它吃不到的结构。
func shapeOf(t reflect.Type) *shape {
	switch t.Kind() {
	case reflect.String:
		return &shape{kind: shapeString}
	case reflect.Struct:
		s := &shape{kind: shapeObject}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.PkgPath != "" { // 非导出字段进不了 JSON，不必收
				continue
			}
			key := jsonKey(f)
			if key == "" || key == "-" {
				continue
			}
			s.fields = append(s.fields, shapeField{name: key, shape: shapeOf(f.Type)})
		}
		return s
	case reflect.Slice, reflect.Array:
		return &shape{kind: shapeSlice, elem: shapeOf(t.Elem())}
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return &shape{kind: shapeFree}
		}
		return &shape{kind: shapeMap, elem: shapeOf(t.Elem())}
	default:
		return &shape{kind: shapeFree}
	}
}

// jsonKey 字段在 JSON 里的键名：优先取 tag，没写 tag 时回落字段名（与 encoding/json 一致）。
func jsonKey(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if i := strings.Index(tag, ","); i >= 0 {
		tag = tag[:i]
	}
	if tag == "" {
		return f.Name
	}
	return tag
}

// BuiltinSections 模板认得的顶层栏目键（字典序）。
// 描述与实现必须同源：提示词里那份键清单由它生成，判据也走同一份反射结果。
func BuiltinSections() []string {
	s := resumeShape()
	keys := make([]string, 0, len(s.fields))
	for _, f := range s.fields {
		keys = append(keys, f.name)
	}
	sort.Strings(keys)
	return keys
}

// SchemaHelp 一份可直接抄的空骨架 JSON（由反射出的形状现搭，含嵌套条目）。
//
// 它是提示词里那份「模板格式」的唯一出处：模型照这份写，判据照这份收，
// 两边不会一处加了字段、另一处判它多余的键。
func SchemaHelp() string {
	return string(skeleton(resumeShape()))
}

// ─────────────────────────────────────────────────────────── 模板侧引用（反射而来）
//
// 为什么住在这里：判断「一份 HTML 到底是不是一份写好的模板」要吃的是**模板侧的字段名**
// （{{.Basic.Name}} 里那个大写 Basic），而这套名字与 json tag 一样只有一个真源＝ResumeRenderData。
// 上传那一侧自己手抄一份 `.Basic`/`.Experience` 清单，契约加一栏它就漏一栏：
// 一份引用了新栏目的模板会被判成「不是模板」，交回模型去重整理，用户看到的是一份被改写了的模板。

// TemplateRoots 模板侧认得的根引用名（Go 字段名，字典序），由 ResumeRenderData 反射而来。
func TemplateRoots() []string {
	t := reflect.TypeOf(ResumeRenderData{})
	out := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" { // 非导出字段进不了 JSON，模板也引用不到
			continue
		}
		if k := jsonKey(f); k == "" || k == "-" {
			continue
		}
		out = append(out, f.Name)
	}
	sort.Strings(out)
	return out
}

// templateActionRe 一枚 Go 模板动作 `{{ … }}`（不跨嵌套：模板语法里动作内不再出现花括号）。
var templateActionRe = regexp.MustCompile(`\{\{([^{}]*)\}\}`)

// TemplateRefs 这份 HTML 里真正引用到的契约根名（去重，按 TemplateRoots 的字典序）。
//
// 判据是「动作里出现 `.<根名>` 且后面不是标识符字符」，不是简单的子串搜索：
// 一份成品简历 HTML 里出现单词 Basic（比如 class="basic-info"）不该让它被当成模板，
// 而 `{{- range .Experience -}}` 这种带裁剪标记与 range 的写法必须认出来。
func TemplateRefs(html string) []string {
	bodies := templateActionRe.FindAllStringSubmatch(html, -1)
	if len(bodies) == 0 {
		return nil
	}
	var out []string
	for _, root := range TemplateRoots() {
		for _, m := range bodies {
			if hasFieldRef(m[1], root) {
				out = append(out, root)
				break
			}
		}
	}
	return out
}

// hasFieldRef 一段动作文本里有没有 `.root` 这一枚引用（后面不接标识符字符）。
func hasFieldRef(body, root string) bool {
	needle := "." + root
	for i := 0; ; {
		j := strings.Index(body[i:], needle)
		if j < 0 {
			return false
		}
		at := i + j + len(needle)
		if at >= len(body) || !isIdentChar(body[at]) {
			return true
		}
		i = i + j + len(needle)
	}
}

// isIdentChar 是不是标识符字符（字母/数字/下划线）。
func isIdentChar(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// LooksLikeTemplate 这份 HTML 是不是一份已经写好模板语法的模板（引用到至少一个契约根名）。
//
// 它只回答「像不像模板」，不回答「是不是好模板」：解析得过不过由 ParseTemplate 判。
// 上传那一刻按这两条分档——像模板且解析得过 ⇒ 模板原样留着、只补配套数据；
// 像模板但解析不过 ⇒ 交回模型修语法；不像模板 ⇒ 是一份成品文档，要整理成模板语法。
//
// ⚠ 这是简历契约专用的那把尺：只在「简历画布」那条链路（contract.go 的 TemplateRoots 就是简历字段）
// 用。模板库那条链路要通用，不能用它——一份引用 {{.Title}} 的 PPT 模板会被它判成「不像模板」
// 而走错档。模板库走 HasTemplateRefs。
func LooksLikeTemplate(html string) bool {
	return len(TemplateRefs(html)) > 0
}

// HasTemplateRefs 这份 HTML 是不是一份模板语法（引用到至少一个字段，不限契约根名）。
//
// 通用模板库用这一把尺：只要出现 `{{ … }}` 且动作里含 `.字段` 引用（如 .Basic.Name、.Title、
// .Foo 都算）就认它是模板。它不绑定简历字段，所以一份 PPT / 文档模板也能被正确分档。
// 纯成品文档（<h1>王五</h1> 里没有 `{{`）会被正确判成「不是模板」。
//
// 字符集与 docFieldRe 同一条（词法器实测：中文标识符收）：分档那一手与渲染那一手吃的是同一份字节，
// 这里少认一枚中文根名，一份纯中文栏目名的模板就会被判成「成品文档」送去整理，
// 而整理侧仍然认不出引用（import.go:349 用的就是这把尺），最后落一句「没有引用任何数据字段」。
var fieldRefRe = regexp.MustCompile(`\.[\p{L}_][\p{L}\p{Nd}_]*|\.$`)

func HasTemplateRefs(html string) bool {
	bodies := templateActionRe.FindAllStringSubmatch(html, -1)
	for _, m := range bodies {
		if fieldRefRe.MatchString(m[1]) {
			return true
		}
	}
	return false
}

// skeleton 按形状搭一份空值骨架。自由层（shapeFree）落一枚 {}，表示「这里写什么都收」。
func skeleton(s *shape) []byte {
	switch s.kind {
	case shapeObject:
		m := map[string]json.RawMessage{}
		for _, f := range s.fields {
			m[f.name] = skeleton(f.shape)
		}
		return marshalRaw(m)
	case shapeString:
		return []byte(`""`)
	case shapeSlice:
		return marshalRaw([]json.RawMessage{skeleton(s.elem)})
	case shapeMap:
		return marshalRaw(map[string]json.RawMessage{"栏目名": skeleton(s.elem)})
	default:
		return []byte(`{}`)
	}
}

func marshalRaw(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		// 骨架由自己构造的类型拼出，理论上编不坏；真坏了落一枚 {}，别让它炸了提示词构造点。
		return []byte(`{}`)
	}
	return b
}

// joinPath 拼 JSON 路径：顶层不带前导点，嵌套 basic.name，数组下标紧跟其后。
func joinPath(parent, key string) string {
	if parent == "" {
		return key
	}
	return parent + "." + key
}

// jsonShapeOf 值的形状人话（只报类型不报内容，内容可能很长且会原样出现在提示词里）。
func jsonShapeOf(v any) string {
	switch v.(type) {
	case map[string]any:
		return "一个对象"
	case []any:
		return "一个数组"
	case string:
		return "一段文本"
	case json.Number:
		return "一个数字"
	case bool:
		return "一个布尔值"
	}
	return "空值"
}

// ─────────────────────────────────────────────────────────── 栏目级有无
//
// 为什么住在这里而不是画布节点里：「某一栏到底有没有内容」的判据要吃 ResumeRenderData 的字段形状，
// 而这张形状只有一个真源（本文件的反射 + struct）。节点自己 switch 一遍字段，就是第二把尺——
// 加一个字段、那一处不会跟着长，被要求「必须有」的新栏目会永远判成空。

// SectionEmpty 某一顶层栏目在这份数据里是不是**没有内容**。
//
// 取值域＝BuiltinSections() 那 10 枚键；不在清单里的键名一律按「没有」返回 true
// （调用方应先用 BuiltinSections 过滤，这里返回 true 是让「问错了栏目」保守地失败，
// 而不是假装那一栏有东西）。
// 「有内容」的口径逐栏目写在 sectionFilled 里，与模板渲染时那一栏会不会印出东西对齐：
// 空数组、只有 {} 的条目、全是空自定义栏目，渲染出来都是空白栏，因此都算没有。
func (d *ResumeRenderData) SectionEmpty(key string) bool {
	if d == nil {
		return true
	}
	filled, known := d.sectionFilled(key)
	return !filled || !known
}

// FilledSections 这份数据里真正有内容的顶层栏目（字典序，与 BuiltinSections 同域）。
// 节点输出与账面用它，读者一眼就能看到「这轮实际收下了哪几栏」。
func (d *ResumeRenderData) FilledSections() []string {
	if d == nil {
		return nil
	}
	var out []string
	for _, k := range BuiltinSections() {
		if filled, _ := d.sectionFilled(k); filled {
			out = append(out, k)
		}
	}
	return out
}

// sectionFilled 一个栏目的（是否有内容, 键名是否在契约里）。
func (d *ResumeRenderData) sectionFilled(key string) (bool, bool) {
	switch key {
	case "basic":
		return !basicBlank(d.Basic), true
	case "experience":
		return len(d.Experience) > 0, true
	case "projects":
		return len(d.Projects) > 0, true
	case "certificates":
		return mapItemsFilled(d.Certificates), true
	case "publications":
		return mapItemsFilled(d.Publications), true
	case "menuSections":
		return mapItemsFilled(d.MenuSections), true
	case "globalSettings":
		return len(d.GlobalSettings) > 0, true
	case "customData":
		for _, list := range d.CustomData {
			if len(list) > 0 {
				return true, true
			}
		}
		return false, true
	case "skillContent":
		return strings.TrimSpace(d.SkillContent) != "", true
	case "selfEvaluationContent":
		return strings.TrimSpace(d.SelfEvaluationContent) != "", true
	}
	return false, false
}

// basicBlank 抬头整段没写（所有字段都是空白）＝这一栏没有内容。
// 只写了一个空 {} 的 basic 渲染出来就是一行空白抬头，那正是「必须有 basic」这一格要避免的东西。
func basicBlank(b ResumeBasic) bool {
	for _, s := range []string{b.Name, b.Title, b.Email, b.Phone, b.Location, b.BirthDate,
		b.EmployementStatus, b.GithubKey, b.GithubUseName, b.Photo} {
		if strings.TrimSpace(s) != "" {
			return false
		}
	}
	return true
}

// mapItemsFilled 自由层条目里有没有至少一条写了东西（空对象条目不算）。
// 三个自由层栏目（certificates / publications / menuSections）共用这一手，
// 别在调用方各写一遍「len>0」——条目是 {} 的简历会被算成有内容，渲染出来仍是空白栏。
func mapItemsFilled(list []map[string]any) bool {
	for _, m := range list {
		if len(m) > 0 {
			return true
		}
	}
	return false
}
