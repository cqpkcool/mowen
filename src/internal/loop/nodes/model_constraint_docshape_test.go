package nodes

// 约束节点换成「从模板文本推形状」这把尺之后的判据（2026-10-25 通用文档模板助手，批次 2）。
//
// 住独立文件而不塞进 resume_nodes_test.go：那一片已顶在 1,000 行体量围栏上
// （internal/web/repo_size_fence_test.go 把测试文件一起计入），而这一组用例自带一份跑动夹具。
//
// 这一族钉的是泛化落地的**那一半**：闸门只管结构、格式与栏目清单来自正在用的那份模板、
// 简历业务判据整批退役（缺姓名不再拦路、占位名归到「命名」那一格、
// 「模板没引用的键」与「模板引用而数据没写」两条都不判死、后者只进 note 与账面）。
// 2026-10-25 批次 4 起，「渲染并导出」那一格的泛化判据也住这里（TestTemplateRenderFollows…：
// 它与约束节点吃同一把尺、同一份模板推导，夹具分开放就会有两把尺）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/template/render"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	wspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// constraintRun 一轮约束节点跑动的现场：上下文、逐轮提示词、模型调用次数、工作目录。
type constraintRun struct {
	ctx     *NodeContext
	prompts []string
	calls   int
	dir     string
	// finish 本轮怎么收尾（"passed" / "error"）。
	finish string
}

// runConstraintOn 跑一次约束节点：cfgJSON 里的 %TPL% 换成刚落进数据根的那份模板的 id
// （tplHTML 传空串＝不上传，走缺省主题 classic）。
//
// 模板走 render.SaveUserTemplate 存进**数据根**：那正是节点解析模板时去读的那一处
// （resumeLibraryDir），换一处目录存就只是给夹具自己看的，测不到那一条路。
func runConstraintOn(t *testing.T, cfgJSON, tplName, tplHTML string, answers ...string) constraintRun {
	t.Helper()
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeModelConstraint, `{}`)
	if tplHTML != "" {
		id, err := render.SaveUserTemplate(dir, tplName, tplHTML)
		if err != nil {
			t.Fatalf("存模板失败：%v", err)
		}
		cfgJSON = strings.ReplaceAll(cfgJSON, "%TPL%", id)
	}
	ctx.Node.WorkConfigJSON = cfgJSON
	prompts := make([]string, 0, len(answers)+1)
	stub := &scriptedEvalSession{answers: answers, prompts: &prompts}
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return stub, nil
	}
	_, finish, err := (&ModelConstraintExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("Execute 返回了 error（本族的终态只该走 finish 那两条）：%v msg=%q", err, ctx.NodeRun.ErrorMsg)
	}
	return constraintRun{ctx: ctx, prompts: prompts, calls: stub.calls, dir: dir, finish: finish}
}

// 一份与简历毫无关系的模板：三个顶层栏目，其中一个藏在 range 体里（那是条目字段，不是栏目）。
const minutesTplName = "季度纪要"
const minutesTplHTML = `<h1>{{.Title}}</h1><ul>{{range .Items}}<li>{{.Name}}</li>{{end}}</ul><p>{{.Footer}}</p>`

// TestConstraintPromptFormatComesFromTemplate 提示词里那份骨架与顶层键清单来自正在用的那份模板。
//
// 判据写成两头都钉：模板里有的键都要出现、模板里没有的简历键一个都不许出现。
// 只断言「提示词非空」的话，把反射骨架 SchemaHelp() 原样留着也照样绿——而泛化恰恰没落地。
func TestConstraintPromptFormatComesFromTemplate(t *testing.T) {
	run := runConstraintOn(t, `{"theme":"%TPL%"}`, minutesTplName, minutesTplHTML,
		`{"title":"季度纪要","items":[{"name":"上线两次"}],"footer":"由平台自动汇总"}`)
	if len(run.prompts) == 0 {
		t.Fatal("一轮提示词都没记下来")
	}
	first := run.prompts[0]
	for _, want := range []string{
		`{"footer":"","items":[{"name":""}],"title":""}`, // 骨架：形状照这份模板，值全空
		"footer / items / title",                         // 顶层键清单（字典序，与骨架同源）
	} {
		if !strings.Contains(first, want) {
			t.Errorf("提示词缺了模板推出来的那一手（%q）：\n%s", want, first)
		}
	}
	for _, banned := range []string{"basic", "experience", "skillContent", "selfEvaluationContent"} {
		if strings.Contains(first, banned) {
			t.Errorf("提示词里还留着简历契约的 %q（骨架没换尺）：\n%s", banned, first)
		}
	}
}

// TestConstraintGenericDataPassesWithoutResumeCoupling 通用模板 + 通用数据：闸门过，
// 模板没引用的键原样留下，模板引用而数据整栏没写只进 note（两条都不判死，2026-10-25 裁定）。
func TestConstraintGenericDataPassesWithoutResumeCoupling(t *testing.T) {
	answer := `{"title":"季度纪要","items":[{"name":"上线两次"}],"owner":"外部协作方"}`
	run := runConstraintOn(t, `{"theme":"%TPL%"}`, minutesTplName, minutesTplHTML, answer)
	if run.calls != 1 {
		t.Errorf("合法数据不该重问，模型被叫了 %d 次：%+v", run.calls, run.judgeOf(t))
	}
	j := run.judgeOf(t)
	if !j.Pass {
		t.Fatalf("合法数据被判死：%+v", j)
	}
	// 多余键不许被削掉：泛化之后这份数据本身就是交付物（docx 按它出条目），版式不渲 ≠ 内容该丢。
	if got := run.ctx.LastOutputVal(); !strings.Contains(got, `"owner":"外部协作方"`) {
		t.Errorf("模板没引用的键被削掉了：%s", got)
	}
	joined := strings.Join(j.Issues, "；")
	if !strings.Contains(joined, "footer") {
		t.Errorf("模板引用而数据没写的栏目没在判定里点名：%q", joined)
	}
	if inj := *run.ctx.PendingInject; !strings.Contains(inj, "footer") {
		t.Errorf("注入块没写那一栏（下游看不见就是没提醒）：%q", inj)
	}
	if !strings.Contains(run.ctx.NodeRun.ResponseJSON, "unfilledSections") {
		t.Errorf("账面没登记 unfilledSections：%s", run.ctx.NodeRun.ResponseJSON)
	}
	// filledSections 报的是**这份数据里真有内容的栏目**（不是模板要哪些，那一格叫 templateSections）：
	// 读账的人要能一眼看出「这轮收下了哪几栏」，写成模板的栏目清单就成了假账。
	if !strings.Contains(run.ctx.NodeRun.ResponseJSON, `"filledSections":"items、owner、title"`) {
		t.Errorf("账面 filledSections 不是这份数据真正填上的那三栏：%s", run.ctx.NodeRun.ResponseJSON)
	}
	// 落盘的那一份与内容通道同字节：两份各说一半的话，下游读哪一份都行就总有读错的那一份。
	data, err := os.ReadFile(filepath.Join(run.dir, mcDefaultJSONName))
	if err != nil {
		t.Fatalf("数据没落盘：%v", err)
	}
	if !strings.Contains(string(data), "owner") {
		t.Errorf("落盘数据缺了那个键：%s", data)
	}
}

// judgeOf 本轮的判定通道：不合格的那几次里它是唯一的出声处，节点没写就是哑巴失败。
func (r constraintRun) judgeOf(t *testing.T) *Judgment {
	t.Helper()
	if r.finish == "error" {
		t.Fatalf("节点以 error 收尾：%q", r.ctx.NodeRun.ErrorMsg)
	}
	j := *r.ctx.LastJudge
	if j == nil {
		t.Fatal("判定通道没写（不合格也要把结论写在这一格，分支才走得了）")
	}
	return j
}

// TestConstraintRequireSectionsStillFatalButNothingElse 业务必填退役之后，「必须有内容」
// 只剩画布上那一格 requireSections：它判死并触发重问，其余内容级判据一律不再拦路。
//
// 夹具用内置 classic（那份确实是简历形状）+ 一个空 basic：旧的尺子在这里会判「姓名不能为空」，
// 现在只有被点名的 requireSections 能判死它。
func TestConstraintRequireSectionsStillFatalButNothingElse(t *testing.T) {
	run := runConstraintOn(t, `{"requireSections":"basic"}`, "", "",
		`{"basic":{"name":""},"skillContent":"Go"}`,
		`{"basic":{"name":"张三","title":"后端"},"skillContent":"Go"}`)
	if run.calls != 2 {
		t.Fatalf("空 basic 该重问一次，实际叫了 %d 次（提示词：%d 条）", run.calls, len(run.prompts))
	}
	if len(run.prompts) < 2 || !strings.Contains(run.prompts[1], "这一栏被要求必须有内容") {
		t.Errorf("重问那一轮没把「哪一栏被要求有内容」说破：%.200q", firstOrEmpty(run.prompts, 1))
	}
	if j := run.judgeOf(t); !j.Pass {
		t.Errorf("第二轮的数据本该过闸门：%+v", j)
	}
}

// TestConstraintNamelessDataFallsBackInsteadOfFailing 数据里没有那枚占位路径指向的键，
// **不再是判据**（2026-10-26 用户裁定，撤销 2026-10-21 的「取不到姓名判不合格」）：
// 闸门只由结构与画布点名的 requireSections 决定，命名走回落链。
//
// 这一条同时钉两件事，缺一条都会放过一类坏法：
// ① 判定通过、一次模型都不重问（旧那把尺在这里会连判三轮，最后交出一句「没有可渲染的配套数据」）；
// ② 落盘仍然发生，且落在**回落链算出来的那一层目录**里（把回落值写成空串，
//
//	名字会静默退化成 `{basic.name}.json` 那种字面带花括号的怪文件，而每一步回执都是绿的）。
func TestConstraintNamelessDataFallsBackInsteadOfFailing(t *testing.T) {
	// ① 名字里写了 {basic.name}、数据里却没有，模型也没起主干 ⇒ 过闸门、不重问、按上传文档名落盘。
	withName := runConstraintOn(t, `{"theme":"%TPL%","jsonName":"{basic.name}/{basic.name}.json","maxRepair":0}`,
		minutesTplName, `<p>{{.Overview}}</p>`, `{"overview":"八年经验"}`)
	if withName.calls != 1 {
		t.Errorf("命名取不到不该重问模型，实际叫了 %d 次", withName.calls)
	}
	j := withName.judgeOf(t)
	if !j.Pass {
		t.Errorf("这份数据结构与栏目都合规，命名取不到不该判死：%+v", j)
	}
	if got := *withName.ctx.PendingInject; got == "" {
		t.Error("判定通过就该写内容通道（下游渲染节点拿不到数据是另一件事）")
	}
	// ② 回落那一级要写在账面上，读的人才知道「这一轮落到哪个目录」是凭什么定的。
	resp := withName.ctx.NodeRun.ResponseJSON
	if !strings.Contains(resp, `"namingLevel"`) {
		t.Errorf("账面没登记本轮命名走的是哪一级：%s", resp)
	}
	// ③ 模型起了主干 ⇒ 主干赢过「取不到的那枚路径」，且数据里那枚保留键不留在交付数据中。
	stemmed := runConstraintOn(t, `{"theme":"%TPL%","jsonName":"{basic.name}/{basic.name}.json","maxRepair":0}`,
		minutesTplName, `<p>{{.Overview}}</p>`, `{"__fileStem__":"宋哈娜","overview":"八年经验"}`)
	if got := stemmed.judgeOf(t); !got.Pass {
		t.Errorf("有模型主干时更不该判死：%+v", got)
	}
	saved, err := os.ReadFile(filepath.Join(stemmed.dir, "宋哈娜", "宋哈娜.json"))
	if err != nil {
		t.Fatalf("没落进模型起的那层目录（%s）：%v（账面：%s）", filepath.Join(stemmed.dir, "宋哈娜"), err, stemmed.ctx.NodeRun.ResponseJSON)
	}
	if strings.Contains(string(saved), artifactFileStemKey) {
		t.Errorf("保留键留在了交付数据里（docx/pptx 会把它当一栏渲出来）：%s", saved)
	}
	// 名字来自模型起的那一枚主干（回落链第二级）：账面必须点名是哪一级，
	// 读的人才知道「这一轮落到哪个目录」是凭什么定的——只写目录名会看不出它其实不是数据里那条路径。
	if !strings.Contains(stemmed.ctx.NodeRun.ResponseJSON, `"namingLevel":"模型取名"`) {
		t.Errorf("账面没把这一轮命名记成模型取名那一级：%s", stemmed.ctx.NodeRun.ResponseJSON)
	}
	// 边车同批落下：下游「渲染并导出」只有这一条路能对上同一个主干。
	if _, err := os.Stat(filepath.Join(stemmed.dir, "宋哈娜", "宋哈娜"+nameSidecarSuffix)); err != nil {
		t.Errorf("命名边车没落盘，下游会自己另起一个名字：%v", err)
	}
	// ④ 名字里没用占位符：同一份数据照常过闸门、照常落在工作目录本层。
	noName := runConstraintOn(t, `{"theme":"%TPL%","maxRepair":0}`,
		minutesTplName, `<p>{{.Overview}}</p>`, `{"overview":"八年经验"}`)
	if !noName.judgeOf(t).Pass {
		t.Errorf("这份模板的落盘名压根不要名字，不该判死：%+v", *noName.ctx.LastJudge)
	}
	if _, err := os.Stat(filepath.Join(noName.dir, mcDefaultJSONName)); err != nil {
		t.Errorf("没有占位符时该直接落在工作目录：%v", err)
	}
}

// TestConstraintTemplateWithoutRefsStopsBeforeModel 模板里一个数据引用都没有 ⇒ 一次模型都不烧。
//
// 拿 `{}` 那份空骨架去问模型「照这个格式写点什么」必然换回一份谁也用不上的 JSON，
// 而面板上只会显示「跑完了，判定不通过」，读不出问题出在模板。
func TestConstraintTemplateWithoutRefsStopsBeforeModel(t *testing.T) {
	run := runConstraintOn(t, `{"theme":"%TPL%"}`, "静态一页纸", `<p>固定文案，没有任何引用</p>`, `{"a":1}`)
	if run.calls != 0 {
		t.Errorf("没引用可约束时一次模型都不该叫，实际 %d 次", run.calls)
	}
	if run.finish != "error" {
		t.Fatalf("这一条是输入侧的失败，必须以 error 收尾：finish=%q msg=%q judge=%v",
			run.finish, run.ctx.NodeRun.ErrorMsg, *run.ctx.LastJudge)
	}
	if !strings.Contains(run.ctx.NodeRun.ErrorMsg, "没有引用任何数据栏目") {
		t.Errorf("报错没点名是模板没有引用：%q", run.ctx.NodeRun.ErrorMsg)
	}
}

// TestConstraintShapeFoldedIsNoteNotFatal 形状歪但扶得正的（数字当标题写）只记 note、照常过闸门。
//
// 这一条与「多余/缺失都不拦路」那条各钉一件事：换尺换掉的是**简历业务判据**，
// 容错那一手（数字收成文本并点名）必须还在——少钉这一条，把整把尺换成一把什么都不说的
// 新尺也能让前面那几条全绿。
func TestConstraintShapeFoldedIsNoteNotFatal(t *testing.T) {
	run := runConstraintOn(t, `{"theme":"%TPL%"}`, minutesTplName, minutesTplHTML,
		`{"title":2026,"items":[{"name":"上线两次"}],"footer":"由平台自动汇总"}`)
	j := run.judgeOf(t)
	if !j.Pass {
		t.Fatalf("数字标题该被扶成文本而不是判死：%+v", j)
	}
	joined := strings.Join(j.Issues, "；")
	if !strings.Contains(joined, "title") || !strings.Contains(joined, "数字") {
		t.Errorf("扶正没在判定里点名那一栏：%q", joined)
	}
	if got := run.ctx.LastOutputVal(); !strings.Contains(got, `"title":"2026"`) {
		t.Errorf("内容通道里那枚数字没被收成文本：%s", got)
	}
}

// TestConstraintNameGateFollowsNaming 「姓名那条判据」住在命名这一格，不住在数据判据里
// （2026-10-25 泛化：简历业务必填整批退役之后，「数据里没有 basic.name」这件事
// 只在落盘名真用了 {basic.name} 时才是问题）。
//
// 三档都要量到：命名不要姓名（缺姓名照常过）、命名要姓名（缺/占位都出一句可重问的结论）、
// 以及那条路径的取法在形状不对时不许炸（叶子是数组、中间层是字符串）。
func TestConstraintNameGateFollowsNaming(t *testing.T) {
	noName := modelConstraintConfig{JSONName: mcDefaultJSONName, TemplateName: mcDefaultTemplateName}
	if len(artifactNamePaths(noName.JSONName, noName.TemplateName)) != 0 {
		t.Error("两份落盘名里都没有占位符，本轮却被要求算出名字段")
	}
	byName := modelConstraintConfig{JSONName: "{basic.name}/{basic.name}.json", TemplateName: "doc-template.html"}
	if len(artifactNamePaths(byName.JSONName, byName.TemplateName)) == 0 {
		t.Error("数据名里写了 {basic.name} 却没被认出来（按姓名分目录整条失效）")
	}
	// 只一份名字用占位符也算要取名：两份产出落在同一个目录才配得上「同批落盘」那条口径。
	onlyTpl := modelConstraintConfig{JSONName: "data.json", TemplateName: "{company}-template.html"}
	if len(artifactNamePaths(onlyTpl.JSONName, onlyTpl.TemplateName)) == 0 {
		t.Error("只有模板名用占位符时也该要求取名")
	}

	// 命名要姓名 + 数据里没有那一栏 ⇒ 段名这一手报错（那是回落链的**问路**，不再是判死的入口）。
	nameless := render.ValidateDocData([]byte(`{"overview":"八年经验"}`))
	if !nameless.OK() {
		t.Fatalf("夹具数据本该过闸门：%s", nameless.FatalsText())
	}
	if s, err := artifactNameSegment(nameless.StringAt("basic.name"), "basic.name"); err == nil || s != "" {
		t.Errorf("取不到姓名时段名该报错并交出空串（好让调用方往下回落），实际段名=%q err=%v", s, err)
	}
	// 占位名同样报错并被跳过（2026-10-22 那条裁定搬到回落链上：每一级都过这把尺）。
	for _, ph := range []string{"待填写", "待填写姓名", "TODO"} {
		rep := render.ValidateDocData([]byte(`{"basic":{"name":"` + ph + `"}}`))
		if _, err := artifactNameSegment(rep.StringAt("basic.name"), "basic.name"); err == nil {
			t.Errorf("占位姓名 %q 没被拦下", ph)
		}
	}
	// 真名照常取出。
	real := render.ValidateDocData([]byte(`{"basic":{"name":"张三"}}`))
	if got := real.StringAt("basic.name"); got != "张三" {
		t.Errorf("StringAt 取到 %q，期望 张三", got)
	}
	// 路径走歪不许 panic，一律答「取不到」：中间层是文本、叶子是数组、键缺失都算没有。
	weird := render.ValidateDocData([]byte(`{"basic":"一段文本","tags":["a"],"other":{"deep":{"name":"李四"}}}`))
	for _, p := range []string{"basic.name", "tags.name", "nope.name", "tags[0]"} {
		if got := weird.StringAt(p); got != "" {
			t.Errorf("路径 %q 该取不到，实际 %q", p, got)
		}
	}
	if got := weird.StringAt("other.deep.name"); got != "李四" {
		t.Errorf("多层路径取到 %q，期望 李四", got)
	}
}

func TestMissingRequiredAndIssueLines(t *testing.T) {
	// requireSections 现在问的是**通用数据**里的栏目：键名随模板，判据仍是「这一栏有没有内容」。
	empty := render.ValidateDocData([]byte(`{"overview":"","list":[],"obj":{},"keep":"有值"}`))
	if got := missingRequired(empty, []string{"overview", "list", "obj", "keep"}); strings.Join(got, ",") != "overview,list,obj" {
		t.Errorf("空串/空数组/空对象都算没内容、keep 算有，实际缺 %v", got)
	}
	if got := missingRequired(empty, []string{"absent"}); strings.Join(got, ",") != "absent" {
		t.Errorf("整栏没写该算缺，实际 %v", got)
	}
	if missingRequired(empty, nil) != nil {
		t.Error("没有要求时不该报缺")
	}
	if got := issueLines("- 路径：说明\n\n- 另一条\n纯一行"); strings.Join(got, "|") != "路径：说明|另一条|纯一行" {
		t.Errorf("issues 拆行不对：%v", got)
	}
}

// TestConstraintRequireSectionsDomainIsCurrentTemplate 「必须有内容」那一格的取值域换到
// **这一份模板的顶层键**之后，两头都要量到（2026-10-25 批次 3）。
//
// 旧那把尺是出厂那 10 枚键（render.BuiltinSections）：按它分流会把用户模板的栏目名整批读成「表外」，
// 于是画布上那一格填了、看起来生效、实际没人执行——正是本仓反复登记的假旋钮形状。
func TestConstraintRequireSectionsDomainIsCurrentTemplate(t *testing.T) {
	// footer 是这份用户模板的栏目，而它**不在**出厂清单里：这一条不成立就说明取值域根本没换。
	for _, s := range render.BuiltinSections() {
		if s == "footer" {
			t.Fatalf("夹具失效：出厂清单里现在也有 footer 了，这一格量不出两把尺的差别（%v）", render.BuiltinSections())
		}
	}
	// ① 模板真有那一栏 ⇒ 要求真的生效：第一轮空着要重问，第二轮补上才过。
	run := runConstraintOn(t, `{"theme":"%TPL%","requireSections":"footer"}`, minutesTplName, minutesTplHTML,
		`{"title":"季度纪要","items":[{"name":"上线两次"}]}`,
		`{"title":"季度纪要","items":[{"name":"上线两次"}],"footer":"由平台自动汇总"}`)
	if run.calls != 2 {
		t.Fatalf("被点名的栏目空着该重问一次，实际叫了 %d 次", run.calls)
	}
	if len(run.prompts) < 2 || !strings.Contains(run.prompts[1], "这一栏被要求必须有内容") {
		t.Errorf("重问那一轮没点名 footer：%s", firstOrEmpty(run.prompts, 1))
	}
	if j := run.judgeOf(t); !j.Pass {
		t.Errorf("补上 footer 之后该过：%+v", j)
	}

	// ② 模板没有那一栏 ⇒ 不生效，但必须在提示词与账面各点一次名（静默丢掉就是假旋钮）。
	unknown := runConstraintOn(t, `{"theme":"%TPL%","requireSections":"basic"}`, minutesTplName, minutesTplHTML,
		`{"title":"季度纪要","items":[{"name":"上线两次"}],"footer":"由平台自动汇总"}`)
	if unknown.calls != 1 {
		t.Errorf("这份模板压根没有 basic，不该因为它重问，实际 %d 次", unknown.calls)
	}
	if !strings.Contains(unknown.prompts[0], "不是当前这份模板的栏目名") {
		t.Errorf("提示词没点名那条要求本轮不执行：%.200q", unknown.prompts[0])
	}
	resp := unknown.ctx.NodeRun.ResponseJSON
	for _, needle := range []string{`"requireSectionsRaw":"basic"`, `"unknownRequireSections":"basic"`} {
		if !strings.Contains(resp, needle) {
			t.Errorf("账面里没有 %s：%s", needle, resp)
		}
	}
}

// TestGateSectionsShapes 分流那一手本身的形状：空清单两头都不必有、名字逐字比（大小写已在配置层收掉）。
func TestGateSectionsShapes(t *testing.T) {
	roots := []string{"footer", "items", "title"}
	known, unknown := gateSections([]string{"title", "basic", "items"}, roots)
	if strings.Join(known, ",") != "title,items" {
		t.Errorf("认得的收成 %v，期望保持填的顺序 [title,items]", known)
	}
	if strings.Join(unknown, ",") != "basic" {
		t.Errorf("认不出的收成 %v，期望 [basic]", unknown)
	}
	if k, u := gateSections(nil, roots); k != nil || u != nil {
		t.Errorf("没填要求时两头都该是空的，实际 %v / %v", k, u)
	}
	if k, u := gateSections([]string{"anything"}, nil); k != nil || strings.Join(u, ",") != "anything" {
		t.Errorf("模板推不出栏目时（Roots 为空）该整条落到点名那一头，实际 %v / %v", k, u)
	}
}

// TestConstraintFactoryNamePatternsLandInPersonDir 出厂那两格（`{basic.name}/{basic.name}.json` 与
// `{basic.name}/{basic.name}-template.html`）在**真磁盘**上落进同一个姓名目录，且工作目录本层不留通用名。
//
// 为什么补这一格：2026-10-25 摘掉 `{name}` 单段别名之后，出厂默认与面板上能填的都只剩逐字路径这一型，
// 而「按姓名分目录真的落下来了」此前只由 `e2e/run_resume_tpl.sh` 量过——那条套件现在卡在一枚与命名无关的
// 陈旧前置条件上（画布 2026-10-23 缩成 7 节点，它还在按 9 节点判）。节点侧此前只有反例
// （TestConstraintNamelessDataOnlyFailsWhenNamingNeedsIt ①：取不到姓名判死），正向落盘一条都没有：
// 把 expandArtifactPaths 换成原样返回、或把目录段削掉，都能全绿。
func TestConstraintFactoryNamePatternsLandInPersonDir(t *testing.T) {
	run := runConstraintOn(t,
		`{"theme":"%TPL%","jsonName":"{basic.name}/{basic.name}.json","templateName":"{basic.name}/{basic.name}-template.html","maxRepair":0}`,
		"按姓名排版", `<h1>{{.Basic.Name}}</h1><p>{{.Overview}}</p>`,
		`{"basic":{"name":"张三"},"overview":"八年后端"}`)
	if run.finish != "passed" {
		t.Fatalf("合法数据该正常收尾，实际 finish=%q msg=%q", run.finish, run.ctx.NodeRun.ErrorMsg)
	}
	if j := run.judgeOf(t); !j.Pass {
		t.Fatalf("判定不通过，落盘那一半根本没跑：%+v", j)
	}
	for _, rel := range []string{
		filepath.Join("张三", "张三.json"),
		filepath.Join("张三", "张三-template.html"),
	} {
		if _, err := os.Stat(filepath.Join(run.dir, rel)); err != nil {
			t.Errorf("按姓名分目录没落下来（%s）：%v", rel, err)
		}
	}
	// 本层不许散落那两枚通用名：落了就是目录段被削掉（六份交付分家，用户在盘上分不清哪份是谁的）。
	for _, flat := range []string{mcDefaultJSONName, mcDefaultTemplateName} {
		if _, err := os.Stat(filepath.Join(run.dir, flat)); err == nil {
			t.Errorf("工作目录本层落出了一份通用名 %s：姓名那一格没被展开成目录段", flat)
		}
	}
}

// TestTemplateRenderFollowsGenericTemplateNotResumeRuler 「渲染并导出」那一格也吃通用尺、也只认模板的形状（批次 4）。
//
// 泛化之前这一格做两件与简历绑死的事：先按简历契约校验那份数据，再按 ResumeRenderData 的字段排 Word 的正文栏目。
// 于是上传一份接口文档整理出来的模板会撞上两道静默——闸门在「缺姓名」那类业务必填上判死；
// 就算放行，导出的 Word 也整篇空白（结构体里根本没有「纪要」这种字段）。
//
// 夹具的三处刻意形状，每一处对应一格坏法：
//   - 顶层键与简历无关（overview / agenda）：旧尺在这里当场判死；
//   - 模板先引用 overview、后引用 agenda，与字典序**相反**：于是「递给导出的次序真从模板推」量得到（M41），
//     导出那一层自己再排一次也量得到（台账 M40）；
//   - 落盘名用的是 `{overview.name}` 而不是 `{basic.name}`：这一族其余用例的姓名段全都通吃
//     （不管配置写的是哪一枚路径，basic.name 都取得到），只有拿一枚**简历里没有的路径**去问，
//     「取值那一手其实写死在 basic.name 上」那种坏法才看得见（M25）。
func TestTemplateRenderFollowsGenericTemplateNotResumeRuler(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{"htmlName":"{overview.name}/纪要.html","formats":"docx"}`)
	tplPath := filepath.Join(dir, "minutes-template.html")
	const tplHTML = `<h1>{{.Overview.Name}}</h1><ul>{{range .Agenda}}<li>{{.Name}}</li>{{end}}</ul>`
	if err := os.WriteFile(tplPath, []byte(tplHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tplPath)
	*ctx.LastOutput = `{"overview":{"name":"季度上线纪要"},"agenda":[{"name":"发布两次"},{"name":"复盘一次"}]}`

	out, finish, err := (&TemplateRenderExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("一份与简历无关的模板该渲得出来，实际 finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	// 页面与 Word 都在「以那一栏的值命名的目录」里（口径 3：同目录、同主干）在通用形状上的样子。
	sub := filepath.Join(dir, "季度上线纪要")
	page, err := os.ReadFile(filepath.Join(sub, "纪要.html"))
	if err != nil {
		t.Fatalf("页面没落进那枚路径取到的目录（%s）：%v（收据：%s）", sub, err, out)
	}
	for _, want := range []string{"季度上线纪要", "发布两次", "复盘一次"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("页面里缺 %q（通用数据没接到模板）：\n%s", want, page)
		}
	}
	// Word 那一半从**盘上那份**读回来：只断言产物存在，放过的是「页面全对、Word 空白」这条本族最静的缺口。
	rendered, err := wordproc.Default().RenderHTML(filepath.Join(sub, "纪要.docx"), wspi.RenderOptions{})
	if err != nil {
		t.Fatalf("读不回刚导出的那份 Word（%s）：%v", sub, err)
	}
	body := rendered.HTML
	for _, want := range []string{"季度上线纪要", "发布两次", "复盘一次"} {
		if !strings.Contains(body, want) {
			t.Errorf("Word 正文里缺 %q（交给导出的栏目清单不是从模板推的那一份）：\n%s", want, body)
		}
	}
	// 次序逐枚点名：模板先引用 overview，它在正文里必须排在 agenda 之前（字典序恰好相反）。
	iOv, iAg := strings.Index(body, "overview"), strings.Index(body, "agenda")
	if iOv < 0 || iAg < 0 || iOv > iAg {
		t.Fatalf("Word 正文的栏目次序不是模板引用的先后（overview@%d，agenda@%d）：\n%s", iOv, iAg, body)
	}
}
