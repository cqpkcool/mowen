package nodes

// 简历成稿两枚节点（模型调用约束 / 渲染并导出）的夹具与用例。
//
// 这一族的用例只覆盖**不需要真模型**的那些判定：配置回落、取值域、数据/文件的来路、
// 按姓名分目录、逐格式独立成单、以及「拿不到东西时报死并且说清缺什么」。真正调模型那一条路
// （受约束生成 → 校验 → 重问）由 e2e 套件带假模型跑（e2e/run_resume_tpl.sh），
// 因为它的产出是一整份 JSON，桩在这里只会证「函数被叫过」。
//
// 四条被反复钉住的口径（与两份实现文件顶部的承重口径一一对应）：
//   1. 渲染并导出那一格**改写**内容通道：递下去的是逐格式收据，不是上游那份 JSON
//      （出口节点读它，留着 JSON 就是把一整份数据当答案发给用户）；
//   2. 逐格式独立成单：勾三种而本机缺 Chrome 时，docx/pptx 必须照常产出；
//   3. 留空与填了不认的值分得开：格式那一格填了「xls」这种不存在的名字必须当场报死，
//      而不是让 export 把它当「没勾」把三种全出（最坏的一种静默）；
//   4. 挑上游模板时排掉本节点自己的输出：自环重跑不套娃。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// resumeSampleJSON 一份合模板契约的最小简历数据（姓名 + 一段经历 + 技能）。
// 刻意用**真契约**而不是随便一个对象：渲染与导出两条路都先过 render.ValidateDocData，
// 夹具不合形状的话用例会在判据那一层红，而不是测到本该测的那一手。
const resumeSampleJSON = `{"basic":{"name":"张三","title":"后端工程师","email":"z@例.com","phone":"13800000000"},` +
	`"experience":[{"company":"某公司","position":"后端工程师","date":"2020/01-2023/06","details":"做过导入导出"}],` +
	`"skillContent":"Go / SQLite"}`

// newResumeCtx 造一枚跑在临时工作目录里的节点上下文；cfgJSON 是本节点 workConfig。
//
// 每个指针字段都按引擎装配点的形状给（LastOutput/PendingInject/Artifacts/... 都是共享指针），
// 用例靠读它们断言「哪一格被写了、哪一格必须没被写」——只看返回值证不了通道归属。
func newResumeCtx(t *testing.T, typ, cfgJSON string) (*NodeContext, string) {
	t.Helper()
	dir := t.TempDir()
	last := ""
	var judge *Judgment
	arts := []string{}
	produced := false
	inject := ""
	calls := 0
	ctx := &NodeContext{
		Node:              &loopdao.LoopNode{ID: "n_" + typ, Type: typ, WorkConfigJSON: cfgJSON},
		NodeRun:           &loopdao.LoopNodeRun{RunID: "run", NodeID: "n_" + typ},
		Run:               &loopdao.LoopRun{ID: "run"},
		Host:              &daosvc.Worker{Name: "简历工", WorkingDir: dir},
		Req:               &agentsvc.AgentRequest{},
		LastOutput:        &last,
		LastJudge:         &judge,
		Artifacts:         &arts,
		ArtifactsProduced: &produced,
		PendingInject:     &inject,
		Calls:             &calls,
		WorkspaceRoot:     dir,
		// DataRoot 与 WorkspaceRoot 在这一套夹具里是同一个临时目录：模板库在**数据根**下
		// （render.ResumeLibraryBase），员工工作目录在工作区下——两者分开是产品里的真实形状，
		// 而这里合一是为了让 writeUserTpl 落的那一份正好落在节点要去读的那一处。
		DataRoot: dir,
	}
	return ctx, dir
}

// ─────────────────────────────────────────────────────────── 配置层回落

func TestModelConstraintCfgFallbacks(t *testing.T) {
	blank := modelConstraintCfgOf(&loopdao.LoopNode{Type: loopdao.LoopNodeModelConstraint})
	if blank.Theme != "classic" || blank.JSONName != "resume.json" || blank.TemplateName != "resume-template.html" {
		t.Fatalf("留空的缺省不对：%+v", blank)
	}
	if blank.MaxRepair != mcDefaultMaxRepair || blank.MaxRepairRaw != "" {
		t.Fatalf("留空的重问次数=%d raw=%q，应为 %d 与空串（留空与填了缺省值要在账上分得开）",
			blank.MaxRepair, blank.MaxRepairRaw, mcDefaultMaxRepair)
	}
	// 填 0 是合法取值（完全不重问），不能被当成「没填」。
	zero := modelConstraintCfgOf(nodeWithCfg(loopdao.LoopNodeModelConstraint, `{"maxRepair":0}`))
	if zero.MaxRepair != 0 || zero.MaxRepairRaw == "" {
		t.Errorf("填 0 被当成没填：MaxRepair=%d raw=%q", zero.MaxRepair, zero.MaxRepairRaw)
	}
	// workConfig 是**空对象**（键缺席）时也必须留在缺省 1 上：这一档才是画布上刚拖出来的形状，
	// 把「键缺席」读成 0 等于悄悄取消重问——唯一能把失败救回来的那一次没了。
	// （只测 nil WorkConfig 那一档量不到这一步：它在函数开头就 return 了。）
	empty := modelConstraintCfgOf(nodeWithCfg(loopdao.LoopNodeModelConstraint, `{}`))
	if empty.MaxRepair != mcDefaultMaxRepair || empty.MaxRepairRaw != "" {
		t.Errorf("maxRepair 键缺席时应留缺省 %d，实际 %d（raw=%q）", mcDefaultMaxRepair, empty.MaxRepair, empty.MaxRepairRaw)
	}
	if empty.Theme != mcDefaultTheme || empty.JSONName != mcDefaultJSONName {
		t.Errorf("空 workConfig 的其他缺省也漂了：%+v", empty)
	}
	for _, cfg := range []struct {
		raw  string
		want int
	}{{"9", mcMaxRepairCeil}, {"-2", 0}, {"3", 3}} {
		c := modelConstraintCfgOf(nodeWithCfg(loopdao.LoopNodeModelConstraint, `{"maxRepair":`+cfg.raw+`}`))
		if c.MaxRepair != cfg.want {
			t.Errorf("maxRepair=%s 生效值 %d，期望 %d（与前端读回的夹取必须同一条）", cfg.raw, c.MaxRepair, cfg.want)
		}
	}
	// 主题那一格在这一层**只收原文**（2026-10-21 起值域含该员工上传的模板，而配置层看不见工作目录）：
	// 在这里按内置清单判非法会把刚上传的那一份提前回落成 classic，面板上选了、节点却读不到那一份。
	// 「字段整个没了」本身就是编译期判据——旧的 InvalidTheme 一删，任何还在读它的代码都编不过。
	bad := modelConstraintCfgOf(nodeWithCfg(loopdao.LoopNodeModelConstraint, `{"theme":"Swiss "}`))
	if bad.Theme != "Swiss" || bad.RawTheme != "Swiss" {
		t.Errorf("主题应原文照收、只剥首尾空白（非法判定归 resolveResumeTemplate）：%+v", bad)
	}
	// 只填空白＝留空：不能把「   」当成一枚读不到的 id，那样账面会写着一套没人选过的主题。
	blankTheme := modelConstraintCfgOf(nodeWithCfg(loopdao.LoopNodeModelConstraint, `{"theme":"   "}`))
	if blankTheme.Theme != mcDefaultTheme || blankTheme.RawTheme != "" {
		t.Errorf("空白主题该按留空处理：%+v", blankTheme)
	}
	// 文件名：目录逃逸与保留字符都收掉，裸名字补扩展名。
	// 判据按「结果里不许出现 ..、也不许有任何段是空的」来写，而不是拿 filepath.Base 比
	// （按姓名分目录之后允许一层子目录，拿 basename 比会把那一段一起判成逃逸）：
	// 拿被剥的对象去比剥的结果，剥的那一步被删掉时用例照绿（第一轮台账就是这么漏掉 M4 那格的）。
	esc := modelConstraintCfgOf(nodeWithCfg(loopdao.LoopNodeModelConstraint,
		`{"jsonName":"../../x.json","templateName":"a\\..\\b.txt"}`))
	for name, got := range map[string]string{"jsonName": esc.JSONName, "templateName": esc.TemplateName} {
		if strings.Contains(got, "..") || strings.Contains(got, "\\") || strings.HasPrefix(got, "/") {
			t.Errorf("%s 收成 %q：还能逃逸到工作目录之外", name, got)
		}
		for _, seg := range strings.Split(got, "/") {
			if strings.TrimSpace(seg) == "" {
				t.Errorf("%s 收成 %q：有一段是空的", name, got)
			}
		}
	}
	if esc.JSONName != "x.json" || esc.TemplateName != "a/b.txt" {
		t.Errorf("收成 basename 的结果不对：%+v", esc)
	}
	// 「一层子目录」是被允许的：按姓名分目录那一族（{basic.name}/{basic.name}.json）就靠它。
	// 判据因此从「必须等于 basename」换成「不许出现 ..、不许逃逸到工作目录之外」。
	nested := modelConstraintCfgOf(nodeWithCfg(loopdao.LoopNodeModelConstraint,
		`{"jsonName":"{basic.name}/{basic.name}.json","templateName":"{basic.name}/{basic.name}-template.html"}`))
	if nested.JSONName != "{basic.name}/{basic.name}.json" || nested.TemplateName != "{basic.name}/{basic.name}-template.html" {
		t.Errorf("一层子目录被削掉了：%+v（按姓名分目录会整条失效）", nested)
	}
	// requireSections 这一层只去空白、去重、统一小写，**不判认不认得**（2026-10-25 批次 3）：
	// 认不认得取决于这一刻用的是哪一份模板，分流住在节点执行的那一刻（见 gateSections 那组用例）。
	req := modelConstraintCfgOf(nodeWithCfg(loopdao.LoopNodeModelConstraint,
		`{"requireSections":"basic, 教育,education、basic"}`))
	if strings.Join(req.RequireSectionsRaw, ",") != "basic,教育,education" {
		t.Errorf("要求栏目收成 %v，期望去重去空白后的三段原样留着", req.RequireSectionsRaw)
	}
}

func TestTemplateRenderCfgFallbacks(t *testing.T) {
	c := templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender,
		`{"templateMode":"上游","theme":"nope","htmlName":"page"}`))
	if c.Mode != trModeUpstream || c.InvalidMode != "上游" {
		t.Errorf("认不出的模板来源该回落 upstream 并报死，实际 %+v", c)
	}
	// theme 与约束节点同一口径：这一层只收原文，读不读得到由执行那一刻的 resolveResumeTemplate 判
	//（用户上传的那半住在员工工作目录里，配置层看不见；旧形状在这里就回落 classic 并报 InvalidTheme）。
	if c.Theme != "nope" || c.ThemeRaw != "nope" {
		t.Errorf("认不出的模板 id 该原文照收（回落与点名归解析层）：%+v", c)
	}
	if c.HTMLName != "page.html" {
		t.Errorf("裸文件名没补 .html：%q", c.HTMLName)
	}
	// 合并后这一格还吃转换那三枚旋钮（formats / paper / pdfBackground / docTitle）。
	c2 := templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender,
		`{"formats":".PDF, docx；xls","paper":"A4","pdfBackground":false,"docTitle":"张三"}`))
	if strings.Join(c2.Formats, ",") != "pdf,docx" || strings.Join(c2.BadFormats, ",") != "xls" {
		t.Errorf("格式拆分不对：ok=%v bad=%v", c2.Formats, c2.BadFormats)
	}
	if c2.Paper != "a4" || c2.Background || c2.Title != "张三" {
		t.Errorf("纸张/背景/标题解析不对：%+v", c2)
	}
	// 留空的三条缺省：三种全出、a4、打印背景。
	b := templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender, `{}`))
	if b.FormatsRaw != "" || b.Paper != "a4" || !b.Background {
		t.Errorf("留空的缺省不对：%+v", b)
	}
	// 非法纸张**不在这里回落**：原样下传，由 pdf 那一条回执点名（悄悄换 A4 是骗人）。
	p := templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender, `{"paper":"legal"}`))
	if p.Paper != "legal" {
		t.Errorf("非法纸张被悄悄回落了：%q", p.Paper)
	}
	// htmlName 可带一层子目录（按姓名分目录那一族）：收的时候不能把目录段削掉。
	rel := templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender, `{"htmlName":"{basic.name}/{basic.name}"}`))
	if rel.HTMLName != "{basic.name}/{basic.name}.html" {
		t.Errorf("{basic.name}/{basic.name} 应补成 {basic.name}/{basic.name}.html，实际 %q（目录段被削掉的话四种交付就分不成一层）", rel.HTMLName)
	}
	esc := templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender, `{"htmlName":"../../a/坏:名.html"}`))
	if strings.Contains(esc.HTMLName, "..") || strings.Contains(esc.HTMLName, ":") {
		t.Errorf("目录逃逸没被收掉：%q", esc.HTMLName)
	}
	// trSelection 的三种形状：留空＝三种全出（nil）；填了坏名＝**一并交下去**由 export 还一条失败回执；
	// 填了却一个名字都没切出来（整串都是分隔符）＝当场报死，不能传 nil 让 export 把三种全出。
	list, why := trSelection(c2)
	if why != "" || len(list) != 3 {
		t.Errorf("混合勾选应把坏名一并交下去（由 export 还失败回执），实际 %v / %q", list, why)
	}
	list, why = trSelection(b)
	if list != nil || why != "" {
		t.Errorf("留空应为 (nil, \"\")，实际 %v / %q", list, why)
	}
	one, why := trSelection(templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender, `{"formats":"xls"}`)))
	if why != "" || strings.Join(one, ",") != "xls" {
		t.Errorf("认不出的格式名必须原样交下去（还一条点名它的失败回执），实际 %v / %q", one, why)
	}
	all, why := trSelection(templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender, `{"formats":"，、 ;"}`)))
	if all != nil || why == "" {
		t.Fatalf("切不出任何一个名字时必须报死（传 nil 会被 export 读成「没勾」而三种全出），实际 %v / %q", all, why)
	}
	if !strings.Contains(why, "pdf / docx / pptx") {
		t.Errorf("报死那句没点名可选值：%q", why)
	}
	// 「这一格本轮没被读」只在 upstream 档且主题真填过时说话。
	if trNotUsedNote(c) == "" {
		t.Error("upstream 档填了主题却没说「本轮没被读」：那就是填了没人读的假旋钮")
	}
	if trNotUsedNote(templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender,
		`{"templateMode":"builtin","theme":"swiss"}`))) != "" {
		t.Error("builtin 档不该出现「没被读」那句")
	}
	if trNotUsedNote(templateRenderCfgOf(nodeWithCfg(loopdao.LoopNodeTemplateRender, `{"htmlName":"a.html"}`))) != "" {
		t.Error("主题留空时不该报「没被读」：留空就是没填")
	}
}

// TestArtifactNameSegmentAndExpansion 按数据里某一栏分目录的段名净化那一手（替换那一手在
// workspace_naming_test.go 的 TestExpandArtifactPaths 里钉，两手段别在这里各写一遍）。
//
// 判据钉在「取不到值必须报错」而不是「回落成一个通用名」（2026-10-21 用户裁定）：
// 回落的代价是两份不同人的交付叠在同一个文件名上、后一份静默覆盖前一份。
// path 这一枚参数是 2026-10-25 泛化时加的：报错要把人指回面板上他填的那一枚占位符。
func TestArtifactNameSegmentAndExpansion(t *testing.T) {
	got, err := artifactNameSegment("  张三 ", "basic.name")
	if err != nil || got != "张三" {
		t.Fatalf("普通姓名收成 %q err=%v", got, err)
	}
	if got, err := artifactNameSegment("A/B\\C:D", "basic.name"); err != nil ||
		strings.ContainsAny(got, `/\`) || strings.Contains(got, ":") {
		t.Errorf("带分隔符与保留字符的姓名没收干净：%q err=%v", got, err)
	}
	if _, err := artifactNameSegment("  ", "basic.name"); err == nil {
		t.Error("取不到姓名时必须报错（按姓名分目录无从下手），实际回落了")
	}
	if !strings.Contains(artifactNameErrOf(t), "basic.name") {
		t.Errorf("报错没点名缺的是 basic.name：%q", artifactNameErrOf(t))
	}
	// 占位姓名同样判死（2026-10-22 用户裁定：不许输出「待填写」这类占位文件夹）：
	// 它们非空，旧的「空姓名才拦」拦不住；真机曾连落 待填写/ 待填写姓名/ 两个目录。
	for _, ph := range []string{"待填写", "待填写姓名", "未填写", "姓名", "Name", "  TODO "} {
		if _, err := artifactNameSegment(ph, "basic.name"); err == nil {
			t.Errorf("占位姓名 %q 没被拦下", ph)
		} else if !strings.Contains(err.Error(), "占位") {
			t.Errorf("占位姓名 %q 的报错没说明是占位字：%q", ph, err.Error())
		}
	}
	// 真名不许被错杀：清单外的任何字形照旧放行。
	if got, err := artifactNameSegment("宋哈娜", "basic.name"); err != nil || got != "宋哈娜" {
		t.Errorf("真名被误拦：%q err=%v", got, err)
	}
}

func artifactNameErrOf(t *testing.T) string {
	t.Helper()
	_, err := artifactNameSegment(" ", "basic.name")
	if err == nil {
		t.Fatal("取不到姓名却没报错")
	}
	return err.Error()
}

// TestSafeArtifactRelKeepsOneSubdir 相对路径只留「一层子目录 + 文件名」，且剔掉目录逃逸。
func TestSafeArtifactRelKeepsOneSubdir(t *testing.T) {
	if got := safeArtifactRel("{basic.name}/{basic.name}.json", "resume.json"); got != "{basic.name}/{basic.name}.json" {
		t.Errorf("一层子目录被削掉了：%q（按姓名分目录会整条失效）", got)
	}
	if got := safeArtifactRel("../../x.json", "resume.json"); strings.Contains(got, "..") {
		t.Errorf("目录逃逸没被收掉：%q", got)
	}
	if got := safeArtifactRel("a/b/c.json", "resume.json"); got != "b/c.json" {
		t.Errorf("三层应截到后两段，实际 %q", got)
	}
	if got := safeArtifactRel("   ", "resume.json"); got != "resume.json" {
		t.Errorf("清成空串时应回落缺省，实际 %q", got)
	}
}

// TestWriteWorkspaceFileRelMakesSubdir 带子目录的名字要真把那层目录建出来再写。
func TestWriteWorkspaceFileRelMakesSubdir(t *testing.T) {
	dir := t.TempDir()
	abs, err := writeWorkspaceFileRel(dir, "张三/张三.json", []byte(`{}`))
	if err != nil {
		t.Fatalf("写子目录文件失败：%v", err)
	}
	if want := filepath.Join(dir, "张三", "张三.json"); abs != want {
		t.Errorf("落点不对：%q want %q", abs, want)
	}
	if st, err := os.Stat(filepath.Join(dir, "张三")); err != nil || !st.IsDir() {
		t.Errorf("姓名目录没建出来：err=%v", err)
	}
}

// ─────────────────────────────────────────────────────────── 取 JSON 与栏目判据

// nodeWithCfg 造一枚只带 workConfig 的节点（配置层用例唯一的输入）。
func nodeWithCfg(typ, cfgJSON string) *loopdao.LoopNode {
	return &loopdao.LoopNode{ID: "n_" + typ, Type: typ, WorkConfigJSON: cfgJSON}
}

func TestExtractJSONObjectShapes(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"裸对象", `{"a":1}`, `{"a":1}`},
		{"```json 围栏", "```json\n{\"a\":1}\n```", `{"a":1}`},
		{"前后各一句说明", "好的，这是简历：{\"basic\":{\"name\":\"张三\"}} 请查收", `{"basic":{"name":"张三"}}`},
		{"多段围栏取最长", "```js\nvar x=1\n```\n```json\n{\"a\":1,\"b\":2}\n```", `{"a":1,"b":2}`},
		{"没有括号原样还", "这不是 JSON", "这不是 JSON"},
		{"空正文", "   ", ""},
	}
	for _, c := range cases {
		got := string(extractJSONObject(c.in))
		if got != c.want {
			t.Errorf("%s：取到 %q，期望 %q", c.name, got, c.want)
		}
	}
}

// ─────────────────────────────────────────────────────────── 落盘工作区

func TestWorkerWorkspaceDirNeedsDataRoot(t *testing.T) {
	// 数据根为空＝本轮没接到（测试桩 / 装配点漏递），必须报错而不是拿空串按进程 cwd 解。
	broke, _ := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{}`)
	broke.WorkspaceRoot = ""
	if _, err := workerWorkspaceDir(broke); err == nil || !strings.Contains(err.Error(), "WorkspaceRoot") {
		t.Fatalf("数据根为空时必须报错并点名 WorkspaceRoot，实际 %v", err)
	}
	ctx, want := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{}`)
	dir, err := workerWorkspaceDir(ctx)
	if err != nil || dir == "" {
		t.Fatalf("正常路径应给出目录：%v", err)
	}
	// 员工配了绝对工作目录时它就是那一处（与文件工具同一套货币，不再按进程 cwd 派生第二套）。
	if filepath.Clean(dir) != filepath.Clean(want) {
		t.Errorf("目录解析成了 %q，期望沿用 worker 的 %q", dir, want)
	}
	if fi, e := os.Stat(dir); e != nil || !fi.IsDir() {
		t.Fatalf("目录没被建出来：%v", e)
	}
}

// TestWriteWorkspaceFileRelRejectsEmptyBytes 落盘那一步只按盘上事实回执：
// 写进一层子目录要真写出那层目录，而 os.WriteFile 返回 nil 但字节是 0 的「成功」必须算失败
// ——这条路径随后会被转换节点当打印输入交给浏览器，0 字节的页面要到现场才看得见。
func TestWriteWorkspaceFileRelRejectsEmptyBytes(t *testing.T) {
	dir := t.TempDir()
	abs, err := writeWorkspaceFileRel(dir, "张三/a.html", []byte("<p>hi</p>"))
	if err != nil {
		t.Fatalf("正常写入失败：%v", err)
	}
	if want := filepath.Join(dir, "张三", "a.html"); abs != want {
		t.Errorf("落点不对：%q want %q", abs, want)
	}
	if _, err := writeWorkspaceFileRel(dir, "b.html", nil); err == nil ||
		!strings.Contains(err.Error(), "0 字节") {
		t.Errorf("0 字节的写入必须算失败（回执随后会被当成打印输入），实际 %v", err)
	}
}

func TestLastHTMLArtifactExcludesOwnOutput(t *testing.T) {
	dir, err := os.MkdirTemp(os.TempDir(), "mowen-art-")
	if err != nil {
		t.Fatal(err)
	}
	tpl := filepath.Join(dir, "resume-template.html")
	pg := filepath.Join(dir, "resume.html")
	arts := []string{tpl, pg}
	ctx := &NodeContext{Artifacts: &arts}
	// 自环重跑：清单里既有上游模板也有上一轮的成品，排掉自己那份才拿得到模板。
	if got := lastHTMLArtifact(ctx, pg); got != tpl {
		t.Errorf("排掉自己输出后应取上游模板，实际 %q", got)
	}
	if got := lastHTMLArtifact(ctx, ""); got != pg {
		t.Errorf("不排时应取最后一条 HTML，实际 %q", got)
	}
	if got := lastHTMLArtifact(ctx, tpl); got != pg {
		t.Errorf("只排模板时应取成品，实际 %q", got)
	}
	// 非 HTML 与空串都不该被挑中。
	arts2 := []string{"", "a.json", "b.htm"}
	ctx2 := &NodeContext{Artifacts: &arts2}
	if got := lastHTMLArtifact(ctx2, ""); got != "b.htm" {
		t.Errorf(".htm 也要认，实际 %q", got)
	}
}

// ─────────────────────────────────────────────────────────── 渲染节点

func TestTemplateRenderRejectsEmptyContentChannel(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{}`)
	out, finish, err := (&TemplateRenderExecutor{}).Execute(ctx)
	if err != nil || finish != "error" {
		t.Fatalf("内容通道为空时必须以 error 收尾，实际 finish=%q err=%v", finish, err)
	}
	if out != "" {
		t.Errorf("失败那一档不该交出任何东西：%q", out)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "内容通道") {
		t.Errorf("报错没点名内容通道：%q", ctx.NodeRun.ErrorMsg)
	}
	if !strings.Contains(ctx.NodeRun.ResponseJSON, "templateRender") {
		t.Error("致命原因没落进 response_json.templateRender（节点明细那一屏读它）")
	}
}

func TestTemplateRenderUpstreamWritesReceipt(t *testing.T) {
	// 合并后这一格改写内容通道：交的是逐条收据而不是上游那份 JSON
	// （出口节点的最终答案读这一格，留着 JSON 就会把一整份数据当答案发给用户）。
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{"htmlName":"resume.html","formats":"docx,pptx"}`)
	// 上游那份模板：约束节点落盘的就是 render.BuiltinBytes 的那几字节，这里同源造一份。
	tplBytes, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(dir, "resume-template.html")
	if err := os.WriteFile(tplPath, tplBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tplPath)
	*ctx.LastOutput = resumeSampleJSON

	out, finish, err := (&TemplateRenderExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("渲染并导出应成功，实际 finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	if *ctx.LastOutput != out {
		t.Error("内容通道该换成那份逐条收据（出口节点读它，不是读上游 JSON）")
	}
	if strings.Contains(out, `"basic"`) {
		t.Errorf("收据里还带着整份 JSON：\n%s", out)
	}
	written := filepath.Join(dir, "resume.html")
	page, err := os.ReadFile(written)
	if err != nil {
		t.Fatalf("网页简历没落盘：%v", err)
	}
	if !strings.Contains(string(page), "张三") {
		t.Error("渲染出来的页面里没有姓名：模板与数据没接上")
	}
	if strings.Contains(string(page), "{{") {
		t.Error("页面里还有未执行的模板动作")
	}
	if len(*ctx.Artifacts) != 4 || (*ctx.Artifacts)[1] != written {
		t.Errorf("产物清单应为 模板+html+docx+pptx，实际 %v", *ctx.Artifacts)
	}
	if !*ctx.ArtifactsProduced {
		t.Error("产物闸门位没置：下游 e2e 仍按「无产物」跳过，那是半个接线")
	}
	j := *ctx.LastJudge
	if j == nil || !j.Pass || len(j.Issues) == 0 {
		t.Fatalf("判定通道要写着模板出处，实际 %+v", j)
	}
	if !strings.Contains(j.Issues[0], "上游模板文件") {
		t.Errorf("判定第一条该点名模板出处，实际 %q", j.Issues[0])
	}
	if !strings.Contains(*ctx.PendingInject, written) {
		t.Error("投递通道里没有页面路径：下游模型收不到「简历已经在哪」")
	}
	// 判定要同时落在 node_run 上：节点明细那个「判定」区块读的是 judge_json，
	// 只 SetLastJudge 的话画布上看得见「跑过了」却看不见「过没过」。
	jr := jsonx.ParseObject(ctx.NodeRun.JudgeJSON)
	if ctx.NodeRun.JudgeJSON == "" || !jr.Bool("pass") || jr.Int("failed") != 0 {
		t.Errorf("这一格的 judge_json 该写着 pass 与零条失败，实际 %q", ctx.NodeRun.JudgeJSON)
	}
}

// TestTemplateRenderWritesByNameSubdir 按姓名分目录：htmlName 里带 {basic.name} 时，
// 网页简历与三种格式必须一起落进「以姓名命名的那一层子目录」，且主干就是那个姓名。
//
// 这一条是本轮（2026-10-21）用户点的那条需求的落地判据：散在工作目录本层的
// resume.* 会让第二份简历静默覆盖第一份。
func TestTemplateRenderWritesByNameSubdir(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender,
		`{"htmlName":"{basic.name}/{basic.name}.html","formats":"docx,pptx"}`)
	tplBytes, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(dir, "resume-template.html")
	if err := os.WriteFile(tplPath, tplBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tplPath)
	*ctx.LastOutput = resumeSampleJSON

	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("按姓名输出应成功，实际 finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	sub := filepath.Join(dir, "张三")
	for _, name := range []string{"张三.html", "张三.docx", "张三.pptx"} {
		if fi, e := os.Stat(filepath.Join(sub, name)); e != nil || fi.Size() == 0 {
			t.Errorf("%s 没落在姓名目录里：%v", name, e)
		}
	}
	// 本层不许再躺着一份通用名（那就是「按姓名分目录」根本没生效）。
	if _, e := os.Stat(filepath.Join(dir, "resume.html")); e == nil {
		t.Error("工作目录本层还有一份 resume.html：按姓名分目录没生效")
	}
	if !strings.Contains(*ctx.LastOutput, filepath.Join(sub, "张三.docx")) {
		t.Errorf("收据里的路径不是姓名目录下那份：%s", *ctx.LastOutput)
	}
	// 账面那一格要连值一起钉，且钉的是 `路径=段名` 那一整串（只写「张三」会放过「路径记丢了的同名段」）。
	// 只查键名的话，把取值那一手写错（比如永远落空串）也不会红。
	if !strings.Contains(ctx.NodeRun.ResponseJSON, `"nameSegments":"{basic.name}=张三"`) {
		t.Errorf("账面没记下这一轮命名用的那几段（排查「落到哪个目录去了」没有抓手）：%s", ctx.NodeRun.ResponseJSON)
	}
}

// TestTemplateRenderRetiredNameAliasFailsLoudly 存量画布上那句 `{name}`：单段别名 2026-10-25 整枚摘掉后
// 按字面读作「顶层有个键 name」，简历形状的数据里取不到 ⇒ 本节点报死并点名那一枚占位符。
//
// 这一条钉的是两条退路都不许走：静默按姓名落盘（＝别名其实还活着），
// 以及把 `{name}` 原样落成字面带花括号的文件（＝「配置填了、没人读」的静默，泛化要消灭的那个东西）。
func TestTemplateRenderRetiredNameAliasFailsLoudly(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender,
		`{"htmlName":"{name}/{name}.html","formats":"docx,pptx"}`)
	tplBytes, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(dir, "resume-template.html")
	if err := os.WriteFile(tplPath, tplBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tplPath)
	*ctx.LastOutput = resumeSampleJSON
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "error" {
		t.Fatalf("退役别名 {name} 不该再按姓名落盘：finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "{name}") {
		t.Errorf("报错没点名面板上那一枚 {name}：%q", ctx.NodeRun.ErrorMsg)
	}
	if _, e := os.Stat(filepath.Join(dir, "张三")); e == nil {
		t.Error("姓名目录被建出来了：单段别名没真摘掉")
	}
}

// TestTemplateRenderRejectsNamelessData 数据里取不到姓名时判死（不是回落通用名）。
func TestTemplateRenderRejectsNamelessData(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{"htmlName":"{basic.name}/{basic.name}.html"}`)
	tplBytes, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(dir, "resume-template.html")
	if err := os.WriteFile(tplPath, tplBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tplPath)
	// 姓名是空串：契约里 basic.name 非空那条会先判死，这里点名的是同一件事。
	*ctx.LastOutput = `{"basic":{"name":"  "},"experience":[{"company":"某公司","position":"后端","date":"2020/01-2023/06","details":"做过导入导出"}],"skillContent":"Go"}`
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "error" {
		t.Fatalf("取不到姓名时必须报死，实际 finish=%q err=%v", finish, err)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "basic.name") {
		t.Errorf("报错没点名缺的是姓名：%q", ctx.NodeRun.ErrorMsg)
	}
}

func TestTemplateRenderBuiltinModeDoesNotReadArtifacts(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender,
		`{"templateMode":"builtin","theme":"swiss","htmlName":"out.html","formats":"docx,pptx"}`)
	*ctx.LastOutput = resumeSampleJSON
	// 清单里放一份**坏模板**：builtin 档必须完全不碰它，否则「我选了瑞士」与「用上游那份」分不清。
	bad := filepath.Join(dir, "坏模板.html")
	if err := os.WriteFile(bad, []byte("<html>{{.Nothing}}</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, bad)
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("builtin 档应成功：finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	page, err := os.ReadFile(filepath.Join(dir, "out.html"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(page), "Nothing") {
		t.Error("builtin 档读了上游那份模板")
	}
	if !strings.Contains((*ctx.LastJudge).Issues[0], "内置主题 swiss") {
		t.Errorf("判定该点名内置主题，实际 %q", (*ctx.LastJudge).Issues[0])
	}
}

func TestTemplateRenderNoUpstreamTemplateNamesTwoWays(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{}`)
	*ctx.LastOutput = resumeSampleJSON
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "error" {
		t.Fatalf("清单里没有模板时必须报死，实际 finish=%q", finish)
	}
	msg := ctx.NodeRun.ErrorMsg
	for _, needle := range []string{"模型调用约束", "builtin", "classic"} {
		if !strings.Contains(msg, needle) {
			t.Errorf("报错没点名出路 %q：%q", needle, msg)
		}
	}
}

func TestTemplateRenderRejectsEmptyTemplateFile(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{}`)
	tpl := filepath.Join(dir, "resume-template.html")
	if err := os.WriteFile(tpl, []byte("   \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tpl)
	*ctx.LastOutput = resumeSampleJSON
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "error" {
		t.Fatalf("空模板必须报死（渲出来是一张空白页而每步都绿），实际 finish=%q", finish)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "空文件") {
		t.Errorf("报错该点名「空文件」：%q", ctx.NodeRun.ErrorMsg)
	}
}

// ─────────────────────────────────────────────────────────── 模板解析（内置 ∪ 该员工上传）

// writeUserTpl 往这个员工的模板库里放一份上传模板，返回真正落盘的 id。
// 走的是面板上传那一路同一个函数（render.SaveUserTemplate），所以夹具的形状与真上传一致：
// 文件名主干即 id，落在 <dir>/template/ 下——节点解析读的就是这一处，换一处目录测了等于没测。
func writeUserTpl(t *testing.T, dir, rawID, html string) string {
	t.Helper()
	id, err := render.SaveUserTemplate(dir, rawID, html)
	if err != nil {
		t.Fatalf("存用户模板失败：%v", err)
	}
	return id
}

func TestResolveResumeTemplateThreeWays(t *testing.T) {
	dir := t.TempDir()
	userID := writeUserTpl(t, dir, "我的模板", "<b>{{.Basic.Name}}</b>")
	if userID == "" {
		t.Fatal("存进去却拿不到 id：夹具与面板上传那一路不同形")
	}

	// ① 内置：与用户上传的是同一条读法，都从 <数据根>/template/ 那棵树里读（2026-10-24 改址：
	// 它不再嵌在二进制里，所以**没有数据根就一份都读不到**——这一条由 ⑤′ 钉住）。
	// 库里此刻还根本没有 swiss.html（这一路没先列过库），读它靠的是 TemplateBytes 那次惰性自愈。
	built, err := resolveResumeTemplate(dir, "swiss")
	if err != nil {
		t.Fatalf("内置主题读不到：%v", err)
	}
	if built.ID != "swiss" || !strings.Contains(built.Source, "内置主题 swiss") || built.FallbackFrom != "" {
		t.Errorf("内置那一路解错：%+v", built)
	}
	if _, err := os.Stat(filepath.Join(dir, "template", render.BuiltinDirName, "swiss.html")); err != nil {
		t.Errorf("惰性自愈没把 swiss 落到 内置/ 那一层（下一次还是得现补）：%v", err)
	}

	// ② 该员工上传的：只有给了工作目录才读得到，出处点名「用户模板」。
	got, err := resolveResumeTemplate(dir, userID)
	if err != nil {
		t.Fatalf("上传的模板读不到（id=%q dir=%s）：%v", userID, dir, err)
	}
	if got.ID != userID || got.Source != "用户模板 "+userID || !strings.Contains(string(got.Bytes), "{{.Basic.Name}}") {
		t.Errorf("上传那一路解错：%+v", got)
	}

	// ③ 留空＝缺省主题（面板上从没点过时库里存的就是空/缺省）。
	dflt, err := resolveResumeTemplate(dir, "   ")
	if err != nil || dflt.ID != mcDefaultTheme || dflt.FallbackFrom != "" {
		t.Errorf("留空该直接落到 %s，实际 %+v err=%v", mcDefaultTheme, dflt, err)
	}

	// ④ 读不到：回落缺省并把原值留在 FallbackFrom（本族铁律：不判死，但必须出声）。
	fb, err := resolveResumeTemplate(dir, "已被删掉的那一份")
	if err != nil {
		t.Fatalf("回落失败不该报错：%v", err)
	}
	if fb.ID != mcDefaultTheme || fb.FallbackFrom != "已被删掉的那一份" {
		t.Errorf("回落没如实登记原值：%+v", fb)
	}

	// ⑤ 没有数据根＝报死，而不是去猜进程 cwd 下的 template/
	//（那是 #64 消掉的第二套目录货币，绝不能在这一层长回来）。
	//
	// 改址之前这一格走的是「回落到 classic」——那时内置那几套嵌在二进制里，不要任何目录也读得到；
	// 现在它们与用户模板同住一棵树，没有数据根就没有可回落的那一份，报死是唯一诚实的说法。
	if _, err := resolveResumeTemplate("", userID); err == nil {
		t.Fatal("没有数据根时不该解出任何模板：回落到哪儿去都没定义")
	} else if !strings.Contains(err.Error(), "数据根") {
		t.Errorf("报错该点名缺的是数据根：%v", err)
	}
}

func TestTemplateRenderBuiltinModeUsesUploadedTemplate(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{"templateMode":"builtin","formats":"docx,pptx"}`)
	userID := writeUserTpl(t, dir, "我的模板", `<html><body>【自制】{{.Basic.Name}}</body></html>`)
	// 选中态走的是面板写入 theme 那一格之后的形状：库里存的就是这一枚 id。
	ctx.Node.WorkConfigJSON = `{"templateMode":"builtin","theme":"` + userID + `","htmlName":"out.html","formats":"docx,pptx"}`
	*ctx.LastOutput = resumeSampleJSON

	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("builtin 档读本员工上传的模板应成功：finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	page, err := os.ReadFile(filepath.Join(dir, "out.html"))
	if err != nil {
		t.Fatal(err)
	}
	// 这一条是本族第一次把「面板上传的那份」接进执行链路：只断言成功证不了用的是它。
	if !strings.Contains(string(page), "【自制】张三") {
		t.Errorf("页面不是由上传的那份模板渲出来的：%s", page)
	}
	j := *ctx.LastJudge
	if j == nil || !strings.Contains(j.Issues[0], "用户模板 "+userID) {
		t.Errorf("判定第一条该点名「用户模板」这一来路，实际 %+v", j)
	}
	if !strings.Contains(ctx.NodeRun.ResponseJSON, "用户模板") {
		t.Error("模板来路没落进 response_json（节点明细那一屏读它，面板与账面要同一个说法）")
	}
}

func TestTemplateRenderDeletedUserTemplateFallsBackAndSaysSo(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeTemplateRender,
		`{"templateMode":"builtin","theme":"已被删掉的那一份","htmlName":"out.html","formats":"docx,pptx"}`)
	*ctx.LastOutput = resumeSampleJSON
	// 面板上选中的那一份已经不在盘上（删除那一路只动磁盘、不动别人的配置）：整轮不该判死，
	// 但「本轮改用 classic」与「原来填的是什么」必须同时出声，否则用户看到的就是一张没选过的版式。
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("读不到选中的模板应回落而不是报死：finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	joined := strings.Join((*ctx.LastJudge).Issues, "；")
	if !strings.Contains(joined, "已被删掉的那一份") || !strings.Contains(joined, "本轮改用 "+mcDefaultTheme) {
		t.Errorf("回落没在判定里点名原值与生效值：%q", joined)
	}
	for _, needle := range []string{"invalidTheme", "已被删掉的那一份"} {
		if !strings.Contains(ctx.NodeRun.ResponseJSON, needle) {
			t.Errorf("response_json 里没有 %q（账面要与判定同一句话）", needle)
		}
	}
}

func TestModelConstraintResolvesWorkspaceBeforeModel(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeModelConstraint, `{}`)
	ctx.WorkspaceRoot = ""
	sessionBuilt := false
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		sessionBuilt = true
		return nil, errForTest
	}
	_, finish, err := (&ModelConstraintExecutor{}).Execute(ctx)
	if err != nil || finish != "error" {
		t.Fatalf("数据根没递时要以 error 收尾，实际 finish=%q err=%v", finish, err)
	}
	// 这一条钉的是次序：目录与模板都在烧模型调用之前解。次序断了的话，
	// 用户付的是一次完整生成的钱 + 一份落不下去的产出，而账面只在最后一步才红。
	if sessionBuilt || *ctx.Calls != 0 {
		t.Error("工作目录都没解出来就已经建会话/发调用了：先解析后调用这条次序断了")
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "WorkspaceRoot") {
		t.Errorf("报错该点名缺的是数据根：%q", ctx.NodeRun.ErrorMsg)
	}
}

// ─────────────────────────────────────────────────────────── 导出那一路（合并进本节点）

func TestRenderAndExportProducesWhatItCan(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender,
		`{"formats":"docx,pptx","htmlName":"resume.html"}`)
	writeUpstreamTemplate(t, ctx, dir)
	*ctx.LastOutput = resumeSampleJSON
	out, finish, err := (&TemplateRenderExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("渲染并导出应正常收尾，实际 finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	for _, name := range []string{"resume.html", "resume.docx", "resume.pptx"} {
		if fi, e := os.Stat(filepath.Join(dir, name)); e != nil || fi.Size() == 0 {
			t.Errorf("%s 没真落盘：%v", name, e)
		}
		if !strings.Contains(out, name) {
			t.Errorf("收据里没点名 %s：%s", name, out)
		}
	}
	// 「没勾的那个不许出现」与「勾了的都在」同样重要：勾了 docx,pptx 却也出一份 pdf，
	// 读起来像「这一格很贴心」，实际是勾选那一格没有接上线（2026-10-23 用户诉求「只出勾的那几种」）。
	if fi, e := os.Stat(filepath.Join(dir, "resume.pdf")); e == nil && fi.Size() > 0 {
		t.Error("勾的是 docx,pptx，pdf 却也落盘了：勾选即契约，不偷偷补齐")
	}
	if *ctx.LastOutput != out {
		t.Error("本节点该把收据写进内容通道（出口节点的最终答案读这一格）")
	}
	j := *ctx.LastJudge
	if j == nil || !j.Pass || j.Score != 100 {
		t.Errorf("条条都产出时判定应 pass，实际 %+v", j)
	}
	// 产物清单里要有模板 + 三份文件，且与磁盘上的是同一批绝对路径。
	if len(*ctx.Artifacts) != 4 {
		t.Fatalf("产物清单=%v，期望 模板+html+docx+pptx", *ctx.Artifacts)
	}
}

// TestRenderAndExportOneFailureDoesNotKillTheRest 一条格式失败（纸张名不认）不该拖垮其余两条。
//
// 这一条钉的是「整批失败」那个最坏形状——用户会以为这一格坏了。
// 判据用**不被支持的纸张**而不是「缺 Chrome」来制造失败：前者在任何机器上都是同一条回执。
func TestRenderAndExportOneFailureDoesNotKillTheRest(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender,
		`{"formats":"pdf,docx,pptx","paper":"a5","htmlName":"resume.html"}`)
	writeUpstreamTemplate(t, ctx, dir)
	*ctx.LastOutput = resumeSampleJSON
	out, finish, err := (&TemplateRenderExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("部分失败也是 passed（回炉由分支决定），实际 finish=%q err=%v", finish, err)
	}
	if !strings.Contains(out, "pdf") || !strings.Contains(out, "未产出") {
		t.Errorf("pdf 那一条该写着未产出并点名原因：%s", out)
	}
	for _, name := range []string{"resume.html", "resume.docx", "resume.pptx"} {
		if _, e := os.Stat(filepath.Join(dir, name)); e != nil {
			t.Errorf("一条失败把 %s 也拖没了：%v", name, e)
		}
	}
	j := *ctx.LastJudge
	if j.Pass || j.Score != 0 || len(j.Issues) < 2 {
		t.Errorf("有格式没产出时判定必须不通过并逐条点名，实际 %+v", j)
	}
	// 模板 + 网页简历 + 两条成功回执（失败的那条不该进清单）。
	if len(*ctx.Artifacts) != 4 {
		t.Errorf("失败的那条不该进产物清单：%v", *ctx.Artifacts)
	}
	// 「判定不通过」这件事要能在这格的 node_run 上看出来：回炉是分支照它走的，
	// 看不见就等于「全失败也照常往下走」。
	jr := jsonx.ParseObject(ctx.NodeRun.JudgeJSON)
	if jr.Bool("pass") || jr.Int("produced") != 2 || jr.Int("failed") != 1 {
		t.Errorf("judge_json 该写着 produced=2 / failed=1 且不通过，实际 %q", ctx.NodeRun.JudgeJSON)
	}
}

// TestRenderAndExportUnknownFormatComesBackAsReceipt 勾了一个不存在的格式名：节点照常收尾，
// 但那一条必须是「未产出 + 点名不支持」，而不是悄悄多出三种。
func TestRenderAndExportUnknownFormatComesBackAsReceipt(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{"formats":"xls","htmlName":"resume.html"}`)
	writeUpstreamTemplate(t, ctx, dir)
	*ctx.LastOutput = resumeSampleJSON
	out, finish, err := (&TemplateRenderExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("这一条是「没产出」而不是「跑不动」，应 passed 收尾：finish=%q err=%v", finish, err)
	}
	if !strings.Contains(out, "xls") || !strings.Contains(out, "不支持的格式") {
		t.Errorf("收据没点名那个不认识的格式名：%s", out)
	}
	for _, gone := range []string{"· pdf", "· docx", "· pptx"} {
		if strings.Contains(out, gone) {
			t.Errorf("用户勾的是 xls，收据里却出现了 %q —— 静默把三种全出了", gone)
		}
	}
	if (*ctx.LastJudge).Pass {
		t.Error("一种都没产出却判通过")
	}
	// 网页简历仍然要出：它不属于「按勾选」那一族。
	if _, e := os.Stat(filepath.Join(dir, "resume.html")); e != nil {
		t.Errorf("勾错了格式把网页简历也拖没了：%v", e)
	}
}

// TestRenderAndExportNeedsContractData 拿不到可渲染的数据时一律判死，且说清缺什么。
func TestRenderAndExportNeedsContractData(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{}`)
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "error" {
		t.Fatalf("内容通道为空时必须报死，实际 finish=%q", finish)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "内容通道") {
		t.Errorf("报错该点名缺的是内容通道：%q", ctx.NodeRun.ErrorMsg)
	}

	ctx2, dir2 := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{}`)
	writeUpstreamTemplate(t, ctx2, dir2)
	*ctx2.LastOutput = "这是一段散文，不是 JSON"
	if _, finish, _ := (&TemplateRenderExecutor{}).Execute(ctx2); finish != "error" {
		t.Fatal("不合契约的数据必须报死，不能转出一份缺栏目的文件")
	}
	if !strings.Contains(ctx2.NodeRun.ErrorMsg, "不合模板格式") {
		t.Errorf("报错该点名不合契约：%q", ctx2.NodeRun.ErrorMsg)
	}
}

// writeUpstreamTemplate 造一份上游（约束节点）落盘的那份 HTML 模板并挂进产物清单。
// 走 render.BuiltinBytes 而不是手搓一段 HTML：本节点在 upstream 档读的就是这几字节，
// 手搓的模板渲染出来没有姓名，用例会红在「数据与模板没接上」而不是它本该测的那一手。
func writeUpstreamTemplate(t *testing.T, ctx *NodeContext, dir string) {
	t.Helper()
	b, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "resume-template.html")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, p)
}

// ─────────────────────────────────────────────────────────── 约束节点的失败出口

func TestModelConstraintEvalSessionFailureIsFatal(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeModelConstraint, `{}`)
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return nil, errForTest
	}
	_, finish, err := (&ModelConstraintExecutor{}).Execute(ctx)
	if err != nil || finish != "error" {
		t.Fatalf("建不起评估会话要以 error 收尾（与 intent/judge 同口径），实际 finish=%q err=%v", finish, err)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "建不起") && !strings.Contains(ctx.NodeRun.ErrorMsg, "eval") &&
		!strings.Contains(ctx.NodeRun.ErrorMsg, errForTest.Error()) {
		t.Errorf("报错没带上真实原因：%q", ctx.NodeRun.ErrorMsg)
	}
	if !strings.Contains(ctx.NodeRun.ResponseJSON, "modelConstraint") {
		t.Error("失败原因没落进 response_json.modelConstraint")
	}
	if *ctx.LastOutput != "" {
		t.Error("失败那一档写进了内容通道：下游会拿着一份不存在的产出继续走")
	}
}

// errForTest 固定错误，让用例的断言不依赖桩的实现细节。
var errForTest = errTestSentinel("建不起评估会话：模型配置缺失")

type errTestSentinel string

func (e errTestSentinel) Error() string { return string(e) }

// TestTemplateRenderNamesUpstreamConstraintFailure 上游判不合格时不许再报 JSON 解析错。
//
// 真实故障的形状（2026-10-23）：约束节点判不合格时刻意不动内容通道（口径 2），
// 通道里留的是成稿格那段中文正文，于是渲染格报了一句
// "invalid character 'æ' looking for beginning of value"——读它的人既看不出是谁不合格、
// 也不知道缺什么，只能看见任务红着。判定通道里那条清单才是该说出来的话。
func TestTemplateRenderNamesUpstreamConstraintFailure(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{"htmlName":"resume.html","formats":"docx"}`)
	*ctx.LastOutput = "我已尽力读取，但本轮消息未带可读正文，姓名/公司均待补充。"
	failed := &Judgment{Pass: false, Score: 0, Issues: []string{"basic.name：姓名不能为空"}}
	ctx.LastJudge = &failed

	_, finish, err := (&TemplateRenderExecutor{}).Execute(ctx)
	if err != nil || finish != "error" {
		t.Fatalf("上游判不合格时必须以 error 收尾，实际 finish=%q err=%v", finish, err)
	}
	if strings.Contains(ctx.NodeRun.ErrorMsg, "invalid character") ||
		strings.Contains(ctx.NodeRun.ErrorMsg, "不是合法的 JSON") {
		t.Errorf("不该再报 JSON 解析错（看不出是谁不合格）：%q", ctx.NodeRun.ErrorMsg)
	}
	for _, want := range []string{"约束节点判定不合格", "basic.name"} {
		if !strings.Contains(ctx.NodeRun.ErrorMsg, want) {
			t.Errorf("报错缺 %q：%q", want, ctx.NodeRun.ErrorMsg)
		}
	}
}
