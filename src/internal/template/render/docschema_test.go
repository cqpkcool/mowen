// docschema_test.go：模板→形状推导层的判据。
//
// 夹具分两类，各有用途：内置 9 套是**真实输入**（这一层上线后天天吃的就是它们，
// 手造的漂亮夹具证不了变量绑定与 range 嵌套真推得对）；小段模板用来钉边界
// （形状冲突、绝对引用、自环 define、上下文没建立那一拍）。
//
// 期望值不是照抄本文件的实现算出来的：每一套的栏目清单都对着 templates/*.html 里的
// `{{…}}` 引用手核过一遍，left-right 多出来的那一条（githubUseName）就是手核时发现的
// ——它只有那一套印 GitHub 用户名。
package render

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
)

// docSchemaPaths 把推出来的形状摊成「路径=形状」清单。
//
// 账面比骨架 JSON 文本好读，也好点名「哪一栏被挂错了层」——那一类错（把循环条目的字段
// 长成顶层键）在骨架文本里要看缩进才看得出来，在这份清单里是一行的前缀不对。
// 记法：对象 `a.b`、数组元素 `a[]`、字典值 `a.*`。
func docSchemaPaths(s *shape, prefix string) []string {
	if s == nil {
		return nil
	}
	switch s.kind {
	case shapeObject:
		if len(s.fields) == 0 {
			return []string{prefix + "=空对象"}
		}
		var out []string
		for _, f := range s.fields {
			p := f.name
			if prefix != "" {
				p = prefix + "." + f.name
			}
			out = append(out, docSchemaPaths(f.shape, p)...)
		}
		return out
	case shapeSlice:
		return append(docSchemaPaths(s.elem, prefix+"[]"), prefix+"=slice")
	case shapeMap:
		return append(docSchemaPaths(s.elem, prefix+".*"), prefix+"=map")
	case shapeString:
		return []string{prefix + "=str"}
	default:
		return []string{prefix + "=free"}
	}
}

// sortedClone 排序副本（清单次序定死，免得 map 遍历次序把账面抖成假红）。
func sortedClone(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// resumeTemplatePaths 内置那 8 套共用的路径表（它们引用的是同一批栏目）。
func resumeTemplatePaths() []string {
	return []string{
		"basic.email=str", "basic.location=str", "basic.name=str",
		"basic.phone=str", "basic.title=str",
		"customData=map", "customData.*=slice",
		"customData.*[].dateRange=str", "customData.*[].description=str",
		"customData.*[].subtitle=str", "customData.*[].title=str",
		"experience=slice", "experience[].company=str", "experience[].date=str",
		"experience[].details=str", "experience[].position=str",
		"projects=slice", "projects[].date=str", "projects[].description=str",
		"projects[].link=str", "projects[].name=str", "projects[].role=str",
		"selfEvaluationContent=str", "skillContent=str",
	}
}

const resumeTemplateRoots = "basic,customData,experience,projects,selfEvaluationContent,skillContent"

// TestDocSchemaBuiltinNineTemplates 内置 9 套逐套钉死：顶层栏目 + 每一栏的路径表。
//
// 这一条是通用化之后最容易坏的地方——形状不再由结构体兜着，模板里每一枚引用都得自己推对。
// 尤其看 customData：内置写的是 `{{range $title,$items := .CustomData}}…{{range $items}}`，
// 推错的那两种表现是「customData 变成数组」和「title 变成顶层栏目」，两边都会被这张表抓到。
func TestDocSchemaBuiltinNineTemplates(t *testing.T) {
	cases := []struct {
		id    string
		roots string
		paths []string
	}{
		{"classic", resumeTemplateRoots, resumeTemplatePaths()},
		{"modern", resumeTemplateRoots, resumeTemplatePaths()},
		{"minimalist", resumeTemplateRoots, resumeTemplatePaths()},
		{"elegant", resumeTemplateRoots, resumeTemplatePaths()},
		{"creative", resumeTemplateRoots, resumeTemplatePaths()},
		{"editorial", resumeTemplateRoots, resumeTemplatePaths()},
		{"swiss", resumeTemplateRoots, resumeTemplatePaths()},
		{"timeline", resumeTemplateRoots, resumeTemplatePaths()},
		// left-right 是唯一印 GitHub 用户名那一枚的那套。
		{"left-right", resumeTemplateRoots,
			append(resumeTemplatePaths(), "basic.githubUseName=str")},
	}
	for _, c := range cases {
		b := builtinHTML(t, c.id)
		s := DocSchemaOf(b)
		if got := strings.Join(s.Roots(), ","); got != c.roots {
			t.Errorf("%s 顶层栏目 = %s，想要 %s", c.id, got, c.roots)
		}
		if s.loose {
			t.Errorf("%s 被记成 loose（推导期有没建立起来的上下文），Unfilled 会整条闭嘴", c.id)
		}
		want := sortedClone(c.paths)
		got := sortedClone(docSchemaPaths(s.root, ""))
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s 路径表不符：\n  实际 %v\n  想要 %v", c.id, got, want)
		}
	}
}

// TestDocSchemaSkeletonPassesStructuralGate 每套内置的骨架必须喂得进通用闸门（docdata.go 那把尺）。
//
// 这是通用化那条链路的**接缝**：提示词里的骨架由模板推、数据合规由 ValidateDocData 判，
// 两边各说一半的话表现是「模型照骨架写了却收不下」。
// 唯一允许的致命项是「一个非空的值都没有」——骨架本来就全是空值，那是它的用途不是缺陷。
func TestDocSchemaSkeletonPassesStructuralGate(t *testing.T) {
	for _, id := range BuiltinIDs() {
		s := DocSchemaOf(builtinHTML(t, id))
		rep := ValidateDocData([]byte(s.Skeleton()))
		if len(rep.Notes) != 0 {
			t.Errorf("%s 骨架不该产生容错记录：%s", id, rep.NotesText())
		}
		if len(rep.Fatals) != 1 || !strings.Contains(rep.Fatals[0].Msg, "一个非空的值都没有") {
			t.Errorf("%s 骨架的致命项应当只有空值那一条，实际：%s", id, rep.FatalsText())
		}
		if strings.Join(rep.Keys, ",") != strings.Join(s.Roots(), ",") {
			t.Errorf("%s 闸门收下的顶层键与推导不一致：%v vs %v", id, rep.Keys, s.Roots())
		}
	}
}

// TestDocSchemaSkeletonIsSingleLineCompactJSON 骨架必须是一行的合法 JSON：提示词吃它，
// 十几屏缩进会把「照这个格式写」那一段挤到看不见。
//
// 这一条同时钉住「没有第二个出口」：曾经有的压行出口是对着一份多行骨架写的，
// 而 skeleton 那台序列化机器（contract.go）走 json.Marshal，从来就只出一行。
func TestDocSchemaSkeletonIsSingleLineCompactJSON(t *testing.T) {
	s := DocSchemaOf(builtinHTML(t, "classic"))
	sk := s.Skeleton()
	if !json.Valid([]byte(sk)) {
		t.Fatalf("骨架不是合法 JSON：%s", sk)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(sk), &obj); err != nil {
		t.Fatalf("骨架解不成对象：%v", err)
	}
	if strings.ContainsAny(sk, "\n\t") {
		t.Errorf("骨架里留着换行或制表符：%s", sk)
	}
	if !strings.HasPrefix(sk, "{") || !strings.HasSuffix(sk, "}") {
		t.Errorf("骨架必须是对象形状（闸门只收顶层对象）：%s", sk)
	}
}

// TestDocSchemaTracksVariableBindings 三种变量写法都必须把引用挂回它指向的那一栏，
// 而不是把体内的字段当成顶层栏目（后者会让骨架教模型把一个栏目名写成顶层键）。
func TestDocSchemaTracksVariableBindings(t *testing.T) {
	cases := []struct {
		name, src, wantRoots, wantPaths string
	}{
		{
			name:      "双变量 range（字典）+ 内层单变量 range",
			src:       `{{range $title,$items := .CustomData}}<h2>{{$title}}</h2>{{range $items}}{{.Title}}{{.DateRange}}{{end}}{{end}}`,
			wantRoots: "customData",
			wantPaths: "customData.*=slice customData.*[].dateRange=str customData.*[].title=str customData=map",
		},
		{
			name:      "普通动作里的赋值",
			src:       `{{$u := .User}}{{$u.Name}}{{$u.City}}`,
			wantRoots: "user",
			wantPaths: "user.city=str user.name=str",
		},
		{
			name:      "with 带变量",
			src:       `{{with $p := .Project}}{{$p.Title}}{{end}}`,
			wantRoots: "project",
			wantPaths: "project.title=str",
		},
	}
	for _, c := range cases {
		s := walkTemplate(c.src)
		if got := strings.Join(s.Roots(), ","); got != c.wantRoots {
			t.Errorf("%s 顶层栏目 = %s，想要 %s", c.name, got, c.wantRoots)
		}
		if got := strings.Join(sortedClone(docSchemaPaths(s.root, "")), " "); got != c.wantPaths {
			t.Errorf("%s 路径表：\n  实际 %s\n  想要 %s", c.name, got, c.wantPaths)
		}
	}
}

// TestDocSchemaAbsoluteAndRelativeRefs `$.Foo.Bar` 与相对引用各走各的上下文。
//
// ⚠ 实测硬事实：标准库把 `$.Basic.Name` 解成 **VariableNode**（Ident 首段是字面 "$"），
// 不是带空前缀的 FieldNode。按 FieldNode 那一型去认的话，循环体里的绝对引用会整条丢失——
// `{{range .Tags}}{{$.Basic.Name}}{{end}}` 推不出 basic 那一栏，而这一型在版式里很常见
// （循环体内回头取抬头）。
func TestDocSchemaAbsoluteAndRelativeRefs(t *testing.T) {
	s := walkTemplate(`{{range .Tags}}{{$.Basic.Name}}{{end}}`)
	if got := strings.Join(s.Roots(), ","); got != "basic,tags" {
		t.Fatalf("绝对引用丢了栏目：roots = %s", got)
	}
	if s.Skeleton() != `{"basic":{"name":""},"tags":[""]}` {
		t.Fatalf("骨架 = %s，想要 {\"basic\":{\"name\":\"\"},\"tags\":[\"\"]}", s.Skeleton())
	}
	// 循环体里的相对引用落在元素上，不是顶层。
	s2 := walkTemplate(`{{range .Experience}}{{.Company}}{{end}}`)
	if got := strings.Join(sortedClone(docSchemaPaths(s2.root, "")), " "); got !=
		"experience=slice experience[].company=str" {
		t.Fatalf("相对引用落点 = %s", got)
	}
	// 裸 `{{.}}` 与 `{{.Foo}}` 不产出任何东西（根上的 DotNode 没有键名可挂）。
	if walkTemplate(`{{.}}`).HasShape() {
		t.Errorf("裸 {{.}} 不该推出栏目")
	}
}

// TestDocSchemaKindConflictResolvesToWidest 同一枚路径被不同动作看过时取最宽的那一枚，
// 不是「最后一条赢」——否则模板里动作的先后会决定骨架形状，两份版式相同、次序不同的模板
// 会推出两份骨架（那是第二把尺的起手式）。
func TestDocSchemaKindConflictResolvesToWidest(t *testing.T) {
	// if 的 truthy 判定把它记成 object，range 记成 slice ⇒ slice 胜。
	s := walkTemplate(`{{if .Experience}}{{.Experience.Company}}{{end}}{{range .Experience}}{{.Date}}{{end}}`)
	if got := strings.Join(sortedClone(docSchemaPaths(s.root, "")), " "); got !=
		"experience=slice experience[].date=str" {
		t.Fatalf("object 与 slice 冲突应按宽收：\n  实际 %s", got)
	}
	// 双变量 range 记 map、单变量 range 记 slice ⇒ map 胜（rank 3 > 2）。
	s2 := walkTemplate(`{{range $k,$v := .Items}}{{.Name}}{{end}}{{range .Items}}{{.Title}}{{end}}`)
	if got := strings.Join(sortedClone(docSchemaPaths(s2.root, "")), " "); got !=
		"items.*.name=str items.*.title=str items=map" {
		t.Fatalf("slice 与 map 冲突应按宽收：\n  实际 %s", got)
	}
	// 引用次序反过来也必须得到同一份结果（这一条就是「不按出现次序」的直接判据）。
	s3 := walkTemplate(`{{range .Items}}{{.Title}}{{end}}{{range $k,$v := .Items}}{{.Name}}{{end}}`)
	if s3.Skeleton() != s2.Skeleton() {
		t.Fatalf("同一批引用换了次序就推出不同骨架：\n  %s\n  %s", s3.Skeleton(), s2.Skeleton())
	}
}

// TestDocSchemaTemplateInvoke 子模板按**递进去的那一枚引用**展开；没递参数时沿用当前 dot。
//
// 后一条是 Go 模板的语义（`{{template "x"}}` 就是把当前 dot 传进去），拿根当上下文的话
// 子模板的字段会整棵挂到顶层去，那是假骨架。
func TestDocSchemaTemplateInvoke(t *testing.T) {
	s := walkTemplate(`{{define "x"}}{{.Name}}{{end}}{{template "x" .Foo}}`)
	if s.Skeleton() != `{"foo":{"name":""}}` {
		t.Fatalf("递引用那一型 = %s", s.Skeleton())
	}
	s2 := walkTemplate(`{{define "x"}}{{.Name}}{{end}}{{range .Items}}{{template "x"}}{{end}}`)
	if s2.Skeleton() != `{"items":[{"name":""}]}` {
		t.Fatalf("沿用 dot 那一型 = %s（name 必须落在 items 的元素上，不是顶层）", s2.Skeleton())
	}
}

// TestDocSchemaRecursiveDefineIsCut 自环 define 只展开一层。
//
// `{{define "a"}}{{template "a" .Nested}}{{.A}}{{end}}{{template "a" .Root}}` 在渲染期就是无限递归，
// 推导期跟着套会一路套到节点上限，产出一棵两层以上几百层的 nested 假骨架喂给模型。
func TestDocSchemaRecursiveDefineIsCut(t *testing.T) {
	s := walkTemplate(`{{define "a"}}{{template "a" .Nested}}{{.A}}{{end}}{{template "a" .Root}}`)
	if got := strings.Join(sortedClone(docSchemaPaths(s.root, "")), " "); got != "root.a=str root.nested=str" {
		t.Fatalf("自环没被切断：\n  实际 %s", got)
	}
	// 顺序调用同一枚 define 不受这条影响（走完就出栈），两处引用都要收进来。
	s2 := walkTemplate(`{{define "x"}}{{.Name}}{{end}}{{template "x" .A}}{{template "x" .B}}`)
	if s2.Skeleton() != `{"a":{"name":""},"b":{"name":""}}` {
		t.Fatalf("顺序调用被误伤：%s", s2.Skeleton())
	}
}

// TestDocSchemaLooseSilencesUnfilled 上下文没建立起来的那些模板，Unfilled 必须闭嘴。
//
// 三种触发各有实测形状：认不出被遍历的东西（`{{range $s}}` 里那个 $s 没绑定过、
// `{{with call}}` 走的是函数）、range 直接遍历根（`{{range .}}`：根必须是对象，
// 那一型压根没法表示，硬套会把骨架撑成顶层数组而闸门只收对象）。
// 反过来，循环体里**带跟踪的相对引用不算 loose**——内置 9 套全靠它，误判成 loose 等于
// 这条提醒在出厂模板上整条形同虚设。
func TestDocSchemaLooseSilencesUnfilled(t *testing.T) {
	looseCases := map[string]string{
		"with 走函数":         `{{with call}}{{.Name}}{{end}}`,
		"range 遍历根":        `{{range .}}<i>{{.Title}}</i>{{end}}{{.Foo}}`,
		"range 遍历根（$ 那一型）": `{{range $}}{{.Title}}{{end}}{{.Foo}}`,
	}
	for name, src := range looseCases {
		s := walkTemplate(src)
		if !s.loose {
			t.Errorf("%s 该被记成 loose", name)
		}
		if got := s.Unfilled([]byte(`{"nothing":1}`)); got != nil {
			t.Errorf("%s 的 Unfilled 该返回 nil，实际 %v", name, got)
		}
	}
	// range 遍历根那一型还必须**不**把体内的 Title 编成顶层栏目（错推一栏是假契约）。
	s := walkTemplate(looseCases["range 遍历根"])
	if strings.Contains(s.Skeleton(), "title") {
		t.Errorf("循环体里的字段被编成了顶层栏目：%s", s.Skeleton())
	}
	// 内置 9 套一律不是 loose（否则这条提醒在出厂模板上永远不响）。
	for _, id := range BuiltinIDs() {
		if DocSchemaOf(builtinHTML(t, id)).loose {
			t.Errorf("%s 被误判成 loose", id)
		}
	}
}

// TestDocSchemaUnfilledIsNoteOnly Unfilled 只点名、不判死：它产出的是一条字符串清单，
// 是不是致命项由调用方（闸门在 docdata.go）决定，这一层不表。
func TestDocSchemaUnfilledIsNoteOnly(t *testing.T) {
	s := DocSchemaOf(builtinHTML(t, "classic"))
	got := s.Unfilled([]byte(`{"skillContent":"Go"}`))
	if strings.Join(got, ",") != "basic,customData,experience,projects,selfEvaluationContent" {
		t.Fatalf("缺的栏目没逐一点名：%v", got)
	}
	// 全写了 ⇒ 一条不报；整栏写 null ⇒ 按没写这一栏算。
	full := `{"basic":{"name":"张三"},"experience":[],"projects":[],"customData":{},` +
		`"skillContent":"Go","selfEvaluationContent":"八年"}`
	if got := s.Unfilled([]byte(full)); got != nil {
		t.Fatalf("栏目齐全却仍报缺：%v", got)
	}
	if got := s.Unfilled([]byte(`{"basic":null,"experience":[],"projects":[],"customData":{},` +
		`"skillContent":"Go","selfEvaluationContent":"x"}`)); strings.Join(got, ",") != "basic" {
		t.Fatalf("整栏 null 该按没写算：%v", got)
	}
	// 解不出对象是闸门的事，这一层不在这儿编结论。
	for _, bad := range []string{``, `not json`, `[1,2]`, `"一段文本"`} {
		if got := s.Unfilled([]byte(bad)); got != nil {
			t.Errorf("非对象数据 %q 却报出缺栏目：%v", bad, got)
		}
	}
}

// TestDocSchemaGenericTemplateHasNoResumeCoupling 一份与简历毫无关系的模板，
// 推出来的骨架就只有它自己引用的那几栏——这一层不吃 ResumeRenderData。
func TestDocSchemaGenericTemplateHasNoResumeCoupling(t *testing.T) {
	s := walkTemplate(`<h1>{{.Title}}</h1>{{range .Slides}}{{.Bullet}}{{end}}`)
	if strings.Join(s.Roots(), ",") != "slides,title" {
		t.Fatalf("栏目 = %v，想要 slides/title（推导只认模板写了什么）", s.Roots())
	}
	if s.Skeleton() != `{"slides":[{"bullet":""}],"title":""}` {
		t.Fatalf("骨架 = %s", s.Skeleton())
	}
	// 大写引用回落成小写键（upperFirstKey 的反向），否则骨架与闸门对不上。
	if !strings.Contains(s.Skeleton(), `"title"`) || strings.Contains(s.Skeleton(), `"Title"`) {
		t.Errorf("骨架里的键没回落成数据侧的小写起步：%s", s.Skeleton())
	}
}

// TestDocSchemaNonTemplateAndUnparsable 纯成品文档与语法不过的模板都落一枚空形状。
//
// 不返回 error 是这一层的契约：模板语法能不能解析早在进库那一刻由 ParseTemplate 判过，
// 这里再判一遍只是把整条链路重跑一遍；调用方拿 HasShape 决定回落到哪份骨架。
func TestDocSchemaNonTemplateAndUnparsable(t *testing.T) {
	for name, src := range map[string]string{
		"纯成品文档": `<h1>王五</h1><p>八年经验</p>`,
		"语法不过":  `{{if .A}}{{ end`,
		"空内容":   ``,
	} {
		s := walkTemplate(src)
		if s.HasShape() {
			t.Errorf("%s 却推出了栏目：%v", name, s.Roots())
		}
		if s.Skeleton() != "{}" {
			t.Errorf("%s 的骨架该是 {}，实际 %s", name, s.Skeleton())
		}
		if s.Unfilled([]byte(`{"anything":1}`)) != nil {
			t.Errorf("%s 没有栏目可缺，Unfilled 该返回 nil", name)
		}
	}
	// nil 接收者与空形状都要拿得到 {}，调用方不必先判 nil。
	var nilSchema *DocSchema
	if nilSchema.Skeleton() != "{}" || nilSchema.HasShape() || nilSchema.Roots() != nil ||
		nilSchema.Unfilled([]byte(`{"a":1}`)) != nil {
		t.Errorf("nil DocSchema 的出口不符")
	}
}

// TestDocSchemaNodeLimitStops 刻意套满的模板当场停下，而不是把内存吃光。
//
// 3000 层字段链是真的模板语法（`{{.A.A.A…}}`），推出来的形状必然只有 a 那一栏；
// 上限的作用是让它的骨架停在几千字符，而不是几十万字节的嵌套对象。
func TestDocSchemaNodeLimitStops(t *testing.T) {
	var b strings.Builder
	b.WriteString("{{.A")
	for i := 0; i < 3000; i++ {
		b.WriteString(".A")
	}
	b.WriteString("}}")
	s := walkTemplate(b.String())
	if strings.Join(s.Roots(), ",") != "a" {
		t.Fatalf("顶层栏目 = %v", s.Roots())
	}
	if n := len(s.Skeleton()); n > maxDocSchemaNodes*8 {
		t.Fatalf("骨架长度 %d 超出节点上限能撑出来的量级", n)
	}
	if !json.Valid([]byte(s.Skeleton())) {
		t.Errorf("撞到上限后骨架必须仍是合法 JSON（提示词要吃它）")
	}
}

// TestDocSchemaDeterministicAndCached 同一份模板两次推导逐字相同；缓存按**内容**不按 id。
//
// 后者是承重的那一半：盘上那一份模板能被源编辑器改（2026-10-24 裁定），按 id 缓存会让改了版式
// 的模板继续吃旧骨架——模型照旧骨架写、模板按新版式渲，正是「静默缺栏目」换个方向再长出来。
func TestDocSchemaDeterministicAndCached(t *testing.T) {
	b := builtinHTML(t, "swiss")
	first := DocSchemaOf(b)
	if second := DocSchemaOf(b); second != first {
		t.Errorf("同一份字节没命中缓存（拿到两次各推出来的结果）")
	}
	again := walkTemplate(string(b))
	if again.Skeleton() != first.Skeleton() {
		t.Errorf("同一份模板两次推导不是逐字相同")
	}
	// 未排序的键次序也必须一致。骨架文本那一手有 encoding/json 兜着（它自己按键排序），
	// 而 shape.fields 的次序只有 freezeShape 那一道 sort 在管——任何直接按这棵树列键的出口
	// （面板上「这一份模板有哪些栏目」那一格）继承的就是这个次序，随机一次就抖一次屏。
	if strings.Join(docSchemaPaths(first.root, ""), " ") != strings.Join(docSchemaPaths(again.root, ""), " ") {
		t.Errorf("两次推导的键次序不同（freezeShape 那道排序失守）")
	}
	// 内容变了就必须重推：只改一枚栏目名，roots 就得跟着变。
	old := DocSchemaOf([]byte(`<p>{{.Alpha}}</p>`))
	neu := DocSchemaOf([]byte(`<p>{{.Beta}}</p>`))
	if strings.Join(old.Roots(), ",") != "alpha" || strings.Join(neu.Roots(), ",") != "beta" {
		t.Fatalf("按内容缓存失效：alpha=%v beta=%v", old.Roots(), neu.Roots())
	}
}

// TestDocSchemaRootsIsACopy Roots 交出去的是副本，调用方改它不会动到缓存里那份形状。
//
// 缓存里躺着的是全局共享的 *DocSchema，漏一份可变切片等于让一次排序把所有人的取值域改掉。
func TestDocSchemaRootsIsACopy(t *testing.T) {
	s := DocSchemaOf(builtinHTML(t, "classic"))
	got := s.Roots()
	for i := range got {
		got[i] = "被改写"
	}
	if strings.Join(s.Roots(), ",") != resumeTemplateRoots {
		t.Fatalf("Roots 交出去的不是副本，缓存里那份被改成了 %v", s.Roots())
	}
}

// TestDocSchemaRootsAreTheDocRootsMinusLoopFields 推导出的顶层栏目必须是模板真引用的那些根名，
// 而且必须**比 DocRoots 少**——少掉的那些正是循环体里的子字段。
//
// 这一条是「为什么要新长这一层」的账面：DocRoots 那一条腿只看每枚动作的第一个字段引用，
// {{range .Experience}}{{.Company}}{{end}} 里的 Company 在它眼里与 .Basic 平级，
// 于是内置那几套它会报出 17 枚（company/date/details/position 全在里面）。
// 拿那 17 枚当 requireSections 的取值域，等于让面板列出七八个压根不是栏目的名字；
// 拿它当「数据里缺了哪一栏」的依据，就会报一堆假缺。AST 这一层分得出谁是根、谁是元素字段。
func TestDocSchemaRootsAreTheDocRootsMinusLoopFields(t *testing.T) {
	for _, id := range BuiltinIDs() {
		b := builtinHTML(t, id)
		s := DocSchemaOf(b)
		upper := map[string]bool{}
		for _, r := range DocRoots(string(b)) {
			upper[lowerFirstKey(r)] = true
		}
		for _, r := range s.Roots() {
			if !upper[r] {
				t.Errorf("%s 推出了一枚模板没引用的栏目 %s（DocRoots 那边没有它）", id, r)
			}
		}
		if len(upper) <= len(s.Roots()) {
			t.Errorf("%s DocRoots 只报出 %d 枚、推导报 %d 枚——前者认不出循环体字段，枚数必须更多", id, len(upper), len(s.Roots()))
		}
		// company 只是 experience 的元素字段：DocRoots 把它当根，推导层不许。
		if !upper["company"] || containsString(s.Roots(), "company") {
			t.Errorf("%s 循环条目字段 company 与顶层栏目的分工判错了（DocRoots=%v 推导=%v）", id, len(upper), s.Roots())
		}
	}
}

// containsString 清单里有没有这一枚（测试里的可读性用具，产品码不用它——那一类判据各走各的表）。
func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// ─────────────────────────────────────────────────────────── JSON Schema 写法（2026-10-26 新增）
//
// 这一族判的是「那份 JSON Schema 与骨架/栏目清单是同一次推导」，不是「文本长得好不好看」：
// 面板「数据规则」那一页是它唯一的读者，而同一份形状在页面上还以骨架、栏目勾选框两种样子出现，
// 三处各推一遍就是三把尺（contract.go 顶部那条同源口径的第四处落点）。

// jsKeys 一层 properties 的键清单（字典序，与 map 遍历次序无关）。
func jsKeys(v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// jsList required 那一格（JSON 里是 []any）摊成字符串清单。
func jsList(v any) []string {
	a, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(a))
	for _, x := range a {
		out = append(out, fmt.Sprint(x))
	}
	sort.Strings(out)
	return out
}

// TestDocSchemaJSONSchemaIsTheSameDerivation 那份 JSON Schema 必须是同一次推导的另一种写法。
//
// 四条判据各钉一处最容易漂的地方：
//
//	① 顶层 properties 的键集合与 Roots() 逐字相同——少一枚就是「模板要的栏目在这一页上找不到」，
//	   多一枚就是这份 schema 在说一条模板没声明的规矩；
//	② required 与 Roots() 同批（必写清单＝模板引用到的那一串，不是另一把尺）；
//	③ 嵌套结构按形状长（数组有 items、字典层给 additionalProperties）——
//	   experience 若只写 "object"，读这一页的人会以为它是一段文本；
//	④ title 带上、$schema 非空：这一份是要能被拿去外部校验器直接用的，不是本系统内部的口头约定。
func TestDocSchemaJSONSchemaIsTheSameDerivation(t *testing.T) {
	s := walkTemplate(`{{.Basic.Name}}{{.Basic.Title}}` +
		`{{range .Experience}}{{.Company}}{{.Date}}{{end}}` +
		`{{range $t,$items := .CustomData}}{{range $items}}{{.Title}}{{end}}{{end}}`)
	var doc map[string]any
	if err := json.Unmarshal([]byte(s.JSONSchema("我的模板")), &doc); err != nil {
		t.Fatalf("交出去的 schema 不是合法 JSON：%v", err)
	}
	if doc["type"] != "object" {
		t.Errorf("顶层 type = %v，该是 object（闸门只收对象，schema 不该说别的）", doc["type"])
	}
	if doc["title"] != "我的模板" {
		t.Errorf("title = %v，该带上模板的显示名（这一页要认得出是哪一份模板的规则）", doc["title"])
	}
	if v, _ := doc["$schema"].(string); !strings.HasPrefix(v, "https://json-schema.org/") {
		t.Errorf("$schema = %q：不带方言的 schema 只能在本系统里用", v)
	}
	props, ok := doc["properties"].(map[string]any)
	if !ok {
		t.Fatalf("顶层没有 properties：%v", doc)
	}
	if got, want := jsKeys(props), sortedClone(s.Roots()); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("properties 的键 = %v，与 Roots() = %v 不是同一次推导", got, want)
	}
	if got, want := jsList(doc["required"]), sortedClone(s.Roots()); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("required = %v，与 Roots() = %v 不是同一次推导", got, want)
	}
	// 数组那一层：items 必须长在它下面，且循环体里的字段是**元素**的字段、不是顶层栏目的。
	exp, _ := props["experience"].(map[string]any)
	if exp["type"] != "array" {
		t.Fatalf("experience 的 type = %v，该是 array（它是被 range 遍历过的）", exp["type"])
	}
	items, _ := exp["items"].(map[string]any)
	if got := strings.Join(jsKeys(items["properties"]), ","); got != "company,date" {
		t.Errorf("experience 的元素字段 = %q，该是 company,date", got)
	}
	if containsString(s.Roots(), "company") {
		t.Errorf("循环条目字段被写进了顶层栏目：%v", s.Roots())
	}
	// 字典那一层（customData：栏目名由数据自己起）：给 additionalProperties，不编一列 properties。
	cd, _ := props["customData"].(map[string]any)
	if cd["type"] != "object" || cd["additionalProperties"] == nil {
		t.Errorf("字典层 %v 该给出值的形状（键自由，值按那一枚）", cd)
	}
	if cd["properties"] != nil {
		t.Errorf("字典层编出了一列 properties %v：栏目名模板读不到，写了就是假的", cd["properties"])
	}
}

// TestDocSchemaJSONSchemaLooseDropsRequired 上下文没建立起来的模板不写 required。
//
// 与 Unfilled 在同一情形下闭嘴同一个理由（见 TestDocSchemaLooseSilencesUnfilled）：
// 那种模板的顶层键清单本身可能就是错的，让它去说「这几栏必写」是一次假告，
// 而假告的代价是这一页从此没人信——宁可少说一句。
func TestDocSchemaJSONSchemaLooseDropsRequired(t *testing.T) {
	for name, src := range map[string]string{
		"with 走函数":  `{{with call}}{{.Name}}{{end}}`,
		"range 遍历根": `{{range .}}<i>{{.Title}}</i>{{end}}{{.Foo}}`,
	} {
		s := walkTemplate(src)
		if !s.loose {
			t.Fatalf("%s 该被记成 loose（夹具失效，这条断言就没在测它想测的那一型）", name)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(s.JSONSchema(name)), &doc); err != nil {
			t.Fatalf("%s 交出去的 schema 不是合法 JSON：%v", name, err)
		}
		if doc["required"] != nil {
			t.Errorf("%s 写了 required %v：loose 的顶层键清单不可信", name, doc["required"])
		}
	}
}

// TestDocSchemaJSONSchemaEmptyWhenNoShape 没有形状时交空文档，与 Skeleton 同一手。
//
// 空文档不许被读成「这份模板不要任何数据」——那一句由 hasShape 与界面上的空态话说，
// 这里只保证调用方拿到的仍是一份能被解析的字节（面板那一页不会因此炸在 JSON.parse 上）。
func TestDocSchemaJSONSchemaEmptyWhenNoShape(t *testing.T) {
	for name, s := range map[string]*DocSchema{
		"没有引用": walkTemplate(`<h1>王五</h1>`),
		"只有点":  walkTemplate(`{{.}}`),
	} {
		if got := s.JSONSchema(name); got != "{}" {
			t.Errorf("%s 的 schema = %q，该是空文档 {}", name, got)
		}
	}
	var nilSchema *DocSchema
	if got := nilSchema.JSONSchema("空"); got != "{}" {
		t.Errorf("nil 接收者的 schema = %q，该是空文档 {}", got)
	}
}
