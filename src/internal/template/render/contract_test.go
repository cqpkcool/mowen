package render

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestBuiltinSectionsIsTheCensus 顶层栏目清单的硬数字。
//
// 抄错一处就会有一栏合法数据被判「模板里没有这个键」，所以这张表要么整条红，
// 要么逐枚点名——本用例走逐枚点名，不靠总数。
func TestBuiltinSectionsIsTheCensus(t *testing.T) {
	got := strings.Join(BuiltinSections(), ",")
	for _, want := range []string{
		"basic", "experience", "projects",
		"certificates", "publications", "customData",
		"skillContent", "selfEvaluationContent", "menuSections", "globalSettings",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("顶层清单缺 %s：%s", want, got)
		}
	}
	if len(BuiltinSections()) != 10 {
		t.Fatalf("顶层栏目数 = %d，想要 10：%s", len(BuiltinSections()), got)
	}
}

// TestSchemaHelpParsesAndCarriesEveryKey 提示词用的骨架必须自己过得了判据的键白名单。
//
// 这条是「描述与实现同源」的钉子：骨架与判据都由反射出来，谁先改都会被这条拦住。
func TestSchemaHelpParsesAndCarriesEveryKey(t *testing.T) {
	help := SchemaHelp()
	var generic map[string]any
	if err := json.Unmarshal([]byte(help), &generic); err != nil {
		t.Fatalf("SchemaHelp 不是合法 JSON：%v\n%s", err, help)
	}
	if len(generic) != len(BuiltinSections()) {
		t.Fatalf("骨架顶层键数 = %d，清单里是 %d：%s", len(generic), len(BuiltinSections()), help)
	}
	for _, k := range BuiltinSections() {
		if _, ok := generic[k]; !ok {
			t.Fatalf("骨架缺顶层键 %s：%s", k, help)
		}
	}
}

// ─────────────────────────────────────────────────────────── 栏目级有无

// TestSectionFilledCoversEveryContractKey 契约里每一枚顶层键都必须被 sectionFilled 认得。
//
// 这条抓的是「加了字段忘了登记有无判据」：ResumeRenderData 多一枚顶层键时，
// BuiltinSections()（反射现算）立刻长出那一项，而 sectionFilled 的 switch 没跟着加就会
// 把它算成「没有内容」——画布上那颗「必须写出内容的栏目」勾选框因此永远判负，
// 模型被反复重问、每次都写不对那一栏。反向也钉：不在清单里的名字必须按「不认识」返回，
// SectionEmpty 保守地报「空」而不是假装那一栏有东西。
func TestSectionFilledCoversEveryContractKey(t *testing.T) {
	d := &ResumeRenderData{}
	for _, k := range BuiltinSections() {
		if _, known := d.sectionFilled(k); !known {
			t.Errorf("栏目 %s 在 BuiltinSections() 里，却没有有无判据：requireSections 勾它必恒判空", k)
		}
	}
	if _, known := d.sectionFilled("schools"); known {
		t.Error("sectionFilled 认得 schools：契约里没有这个键，多认一个就是拼错的键也能有内容")
	}
	if !d.SectionEmpty("schools") {
		t.Error("问了一个不存在的栏目却报「有内容」：保守失败的口径没了")
	}
}

// TestSectionEmptyOnBlankData 一份空数据的每一栏都算「没有内容」。
func TestSectionEmptyOnBlankData(t *testing.T) {
	d := &ResumeRenderData{}
	for _, k := range BuiltinSections() {
		if !d.SectionEmpty(k) {
			t.Errorf("空数据的栏目 %s 被算成有内容", k)
		}
	}
	if got := d.FilledSections(); len(got) != 0 {
		t.Errorf("空数据的 FilledSections 应为空，实际 %v", got)
	}
	// nil 接收者：节点在判死那一档拿到的是零值，不能 panic（画布上表现为整轮崩）。
	var nilData *ResumeRenderData
	if !nilData.SectionEmpty("basic") {
		t.Error("nil 数据的 basic 不该算有内容")
	}
	if nilData.FilledSections() != nil {
		t.Error("nil 数据的 FilledSections 应为 nil")
	}
}

// TestSectionFilledPerKey 逐栏目各给一份「真写了内容」的最小值：只填满那一栏时，
// FilledSections 必须恰好报它，其余照旧算空。
//
// 为什么逐枚点名而不是抽查两枚：sectionFilled 是一枚 switch，漏写或写错某一支时，
// 那一支的表现是「模型明明写了这一栏，画布仍说它是空的」——抽查救不了没被抽到的那一支。
func TestSectionFilledPerKey(t *testing.T) {
	cases := []struct {
		key  string
		fill func(d *ResumeRenderData)
	}{
		{"basic", func(d *ResumeRenderData) { d.Basic = ResumeBasic{Name: "张三"} }},
		{"experience", func(d *ResumeRenderData) { d.Experience = []ResumeExpItem{{Company: "某公司"}} }},
		{"projects", func(d *ResumeRenderData) { d.Projects = []ResumeProjItem{{Name: "某项目"}} }},
		{"certificates", func(d *ResumeRenderData) { d.Certificates = []map[string]any{{"name": "CET-6"}} }},
		{"publications", func(d *ResumeRenderData) { d.Publications = []map[string]any{{"title": "某论文"}} }},
		{"menuSections", func(d *ResumeRenderData) { d.MenuSections = []map[string]any{{"title": "技能"}} }},
		{"globalSettings", func(d *ResumeRenderData) { d.GlobalSettings = map[string]any{"themeColor": "#333"} }},
		{"customData", func(d *ResumeRenderData) { d.CustomData = map[string][]ResumeCustomItem{"获奖": {{Title: "某奖"}}} }},
		{"skillContent", func(d *ResumeRenderData) { d.SkillContent = "Go / Python" }},
		{"selfEvaluationContent", func(d *ResumeRenderData) { d.SelfEvaluationContent = "踏实" }},
	}
	// 分母自己数一遍：契约里多一栏而这张表没加，本用例要判红（否则新栏目的有无判据没人核过）。
	if len(cases) != len(BuiltinSections()) {
		t.Fatalf("逐栏目用例 %d 条，契约顶层键 %d 枚：有一栏没被点到", len(cases), len(BuiltinSections()))
	}
	for _, c := range cases {
		d := &ResumeRenderData{}
		c.fill(d)
		if d.SectionEmpty(c.key) {
			t.Errorf("填了内容之后栏目 %s 仍算空", c.key)
		}
		got := d.FilledSections()
		if len(got) != 1 || got[0] != c.key {
			t.Errorf("只填 %s 时 FilledSections=%v，期望 [%s]", c.key, got, c.key)
		}
	}
	// 多栏同时填：次序必须是 BuiltinSections 的字典序（账面与提示词都按它排）。
	multi := &ResumeRenderData{}
	multi.SkillContent = "Go"
	multi.Basic = ResumeBasic{Name: "张三"}
	multi.Projects = []ResumeProjItem{{Name: "某项目"}}
	want := []string{"basic", "projects", "skillContent"}
	if got := multi.FilledSections(); !sameSectionStrings(got, want) {
		t.Fatalf("多栏 FilledSections=%v，期望按字典序 %v", got, want)
	}
}

// TestSectionEmptyRejectsShapeOnlyEntries 「写了这一栏」必须是真的写了东西：
// 空数组、只含 {} 的条目、值为空数组的自定义栏目，渲染出来都是一行空白，因此都算没有内容。
// 这一条是 requireSections 的立足点——否则模型交一批空壳就能过闸。
func TestSectionEmptyRejectsShapeOnlyEntries(t *testing.T) {
	d := &ResumeRenderData{
		Certificates: []map[string]any{{}, {}},
		Publications: []map[string]any{{}},
		MenuSections: []map[string]any{{}},
		CustomData:   map[string][]ResumeCustomItem{"获奖": {}},
		Basic:        ResumeBasic{Name: "  ", Title: "\t"},
		SkillContent: "   \n ",
	}
	for _, k := range []string{"certificates", "publications", "menuSections", "customData", "basic", "skillContent"} {
		if !d.SectionEmpty(k) {
			t.Errorf("栏目 %s 只有空壳（空数组 / 空对象 / 全空白文本），却被算成有内容", k)
		}
	}
	// globalSettings 的判据是 len>0：一份显式写了键的 setting（哪怕值是空串）会真的渲染出东西，
	// 所以它不在「空壳」这一族里——这里钉住它现在的口径，别被顺手改成逐值判空。
	if (&ResumeRenderData{GlobalSettings: map[string]any{"themeColor": ""}}).SectionEmpty("globalSettings") {
		t.Error("globalSettings 有键却被算成空：这一栏的口径是「写没写过设置」")
	}
}

// sameSectionStrings 逐位比较（次序也要求一致）。
func sameSectionStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
