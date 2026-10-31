package services_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/tool"
)

// TestSeedResumeTemplateCanvas 整理成稿渲染输出画布的结构不变量（2026-10-23 去掉验收环节后）。
//
// 这一张的本职是「交付那一串由工程侧负责」：模型调用约束 → 渲染并导出 两枚节点一条直链，
// 所以判据里钉的是两件事——
//   - 成稿环的白名单**没有 write_file**：resume.json 的唯一写者是约束节点（校验通过才落盘），
//     两份写者会让渲染并导出拿不到统一的那一份 JSON（本张已无验收，但「两份 JSON」仍是错误数据）；
//   - 交付那两枚节点都不带 selected 白名单：它们压根不请求工具调用，名单挂上去就是假配置；
//   - 没有「验收」环节：渲染并导出之后直接结束，不再有 judge / 回炉节点。
func TestSeedResumeTemplateCanvas(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	now := time.Now().UnixMilli()
	mc := `{"provider":"openai","model":"gpt-4"}`
	workerCfg := `{"tools":{"enabled":true}}`
	if _, e := db.Exec(`INSERT INTO workers(id,name,role,system_prompt,mode,model_config_json,config_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		"w_rtpl", "w-rtpl", "W角色", "W提示词", "plan", mc, workerCfg, now, now); e != nil {
		t.Fatalf("insert worker: %v", e)
	}
	wc := loopdao.WorkerConfig{Role: "W角色", SystemPrompt: "W提示词", Mode: "plan", ModelConfig: mc, Config: workerCfg}
	if err := loopdao.SeedAgentLoopOfType(db, "w_rtpl", loopdao.LoopTypeResumeTpl, wc); err != nil {
		t.Fatal(err)
	}
	_, ns, es, err := loopdao.ListLoopGraph(db, "w_rtpl")
	if err != nil {
		t.Fatal(err)
	}

	// ── 0. 拓扑：7 节点 / 7 边，交付那一串是两枚工程侧类型 ──
	if len(ns) != 7 {
		t.Fatalf("节点数=%d want 7", len(ns))
	}
	if len(es) != 7 {
		t.Fatalf("边数=%d want 7", len(es))
	}
	types := map[string]int{}
	for _, n := range ns {
		types[n.Type]++
	}
	for typ, want := range map[string]int{
		loopdao.LoopNodeStart: 1, loopdao.LoopNodeModel: 1,
		loopdao.LoopNodeBranch: 1, loopdao.LoopNodeTools: 1, loopdao.LoopNodeEnd: 1,
		loopdao.LoopNodeModelConstraint: 1, loopdao.LoopNodeTemplateRender: 1,
	} {
		if types[typ] != want {
			t.Fatalf("节点类型 %s 数量=%d want %d（got=%v）", typ, types[typ], want, types)
		}
	}
	// 「文档转换」那一类已随 2026-10-21 的合并退场：画布上再出现它就没有执行器了。
	if types["doc-convert"] != 0 {
		t.Fatal("画布上还有 doc-convert 节点：它已合并进 template-render，留着会「点运行报未知节点类型」")
	}
	// 没有验收环节：judge 节点不应存在。
	if types[loopdao.LoopNodeJudge] != 0 {
		t.Fatal("画布上还有 judge 节点：2026-10-23 已去掉验收环节（不需要验证）")
	}
	// 每个非入口节点都要有入边（漏一条边 ValidateForRun 会报错、进而运行时被整图删除重建）。
	inDeg := map[string]int{}
	for _, e := range es {
		inDeg[e.ToNode]++
	}
	for _, n := range ns {
		if n.Type == loopdao.LoopNodeStart {
			continue
		}
		if inDeg[n.ID] == 0 {
			t.Fatalf("节点 %s(%s) 没有入边", n.TaskDesc, n.Type)
		}
	}

	var draft, constraint, render, bDraft *loopdao.LoopNode
	var toolsDraftID, endID string
	for _, n := range ns {
		switch {
		case n.Type == loopdao.LoopNodeModel && n.TaskDesc == "思考（整理简历素材）":
			draft = n
		case n.Type == loopdao.LoopNodeModelConstraint:
			constraint = n
		case n.Type == loopdao.LoopNodeTemplateRender:
			render = n
		case n.Type == loopdao.LoopNodeBranch && n.TaskDesc == "成稿分流":
			bDraft = n
		case n.Type == loopdao.LoopNodeTools:
			toolsDraftID = n.ID
		case n.Type == loopdao.LoopNodeEnd:
			endID = n.ID
		}
	}
	if draft == nil || constraint == nil || render == nil ||
		bDraft == nil || toolsDraftID == "" || endID == "" {
		t.Fatalf("resume-template 模板缺节点：draft=%v constraint=%v render=%v bDraft=%v toolsDraft=%q end=%q",
			draft != nil, constraint != nil, render != nil, bDraft != nil, toolsDraftID, endID)
	}

	// ── 1. 白名单：成稿环逐枚对表，交付那一串一枚都不该有 ──
	reg := tool.CreateDefault()
	// selectedOf 取这枚节点 workConfig 里的 tools.selected（没有 selected 返回 nil）。
	// 判据只看 selected：enabled 是 worker 那份继承来的，不是画布刻意的白名单。
	selectedOf := func(n *loopdao.LoopNode) map[string]bool {
		var cfg struct {
			Tools struct {
				Enabled  *bool    `json:"enabled"`
				Selected []string `json:"selected"`
				Disabled []string `json:"disabled"`
			} `json:"tools"`
		}
		if e := json.Unmarshal([]byte(n.WorkConfigJSON), &cfg); e != nil {
			t.Fatalf("解析 [%s] 的 workConfig 失败: %v (raw=%s)", n.TaskDesc, e, n.WorkConfigJSON)
		}
		if len(cfg.Tools.Selected) == 0 {
			return nil
		}
		if len(cfg.Tools.Disabled) != 0 {
			t.Fatalf("[%s] 应使用 selected 白名单语义，不应出现 disabled 黑名单: %v", n.TaskDesc, cfg.Tools.Disabled)
		}
		out := map[string]bool{}
		for _, s := range cfg.Tools.Selected {
			out[s] = true
		}
		return out
	}
	inList := selectedOf(draft)
	if len(inList) != len(loopdao.ResumeTplDraftToolNames) {
		t.Fatalf("[思考（整理简历素材）] 白名单数量=%d want %d（selected 与出厂名单必须一一对应）",
			len(inList), len(loopdao.ResumeTplDraftToolNames))
	}
	for _, name := range loopdao.ResumeTplDraftToolNames {
		if !inList[name] {
			t.Fatalf("[思考（整理简历素材）] 的白名单缺 %s：这一环读不到对应素材，下一格只能凭对话里那几句干活", name)
		}
		if reg.Get(name) == nil {
			t.Fatalf("白名单里的 %s 在工具注册表里不存在：这一格能力会静默消失，不会有任何报错", name)
		}
	}
	// 成稿环**没有 write_file**：resume.json 的唯一写者是约束节点。
	for _, banned := range []string{"write_file", "create_files", "doc_write", "ppt_write", "run_terminal_cmd",
		"render_resume", "html_to_pdf"} {
		if inList[banned] {
			t.Fatalf("[思考（整理简历素材）] 不该拿到 %s：盘上出现两份 resume.json（或两份 HTML），验收就分不清量的是哪一份", banned)
		}
	}
	// 交付那一串的两枚节点不请求任何工具调用：名单挂上去就是假配置。
	for _, n := range []*loopdao.LoopNode{constraint, render} {
		if s := selectedOf(n); s != nil {
			t.Fatalf("[%s]（%s）带着 tools.selected 白名单：%s 一次工具调用都不发起，这份名单没人读", n.TaskDesc, n.Type, n.Type)
		}
	}

	// ── 2. 提示词：成稿逐句点名，交付两枚由代码写提示词 ──
	if draft.WorkRole != "简历模板助手" || constraint.WorkRole != "简历模板助手" {
		t.Fatalf("成稿与约束两格的角色应同为「简历模板助手」，实际 %q / %q", draft.WorkRole, constraint.WorkRole)
	}
	for _, needle := range []string{"写在回复正文里", "list_dir", "read_file", "doc_read",
		"照素材自己的结构列", "栏目名用素材里的叫法", "素材里没有的栏目整条不写",
		"不许替用户补", "不要写文件、不要输出 JSON"} {
		if !strings.Contains(draft.WorkSystemPrompt, needle) {
			t.Fatalf("[思考（整理简历素材）] 的角色提示词缺 %q 那句：少一句就有对应的静默假产出", needle)
		}
	}
	// 反写死那一刀（2026-10-25 用户裁定：「基本信息 / 教育经历 / 工作经历 / 项目 / 证书 这种信息
	// 默认从文档结构中抽取，不要写死」）：这一格的提示词里**不许出现任何一枚简历栏目键名**。
	// 只查上面那串正向句不够——把 `basic（姓名/职位/…）` 那一段抄回来，正向句一句没少，测试照旧绿，
	// 而这张画布就又变回「只能出简历」那一张：接口文档的「床带数据推入」会在这一格被压成「工作经历」。
	// 下一格的键清单是从用户选中的那份模板现推的（render.DocSchemaOf），这里点名任何一枚键都是第二份清单。
	for _, banned := range []string{"basic", "experience", "projects", "certificates",
		"publications", "customData", "skillContent", "selfEvaluationContent", "教育经历"} {
		if strings.Contains(draft.WorkSystemPrompt, banned) {
			t.Fatalf("[思考（整理简历素材）] 的提示词里出现了写死的栏目名 %q：泛化裁定要求栏目从文档结构抽，不从这张画布预设",
				banned)
		}
	}
	// 约束 / 渲染并导出两枚的提示词与参数都在代码里（constraintPrompt 内嵌那份从模板现推的骨架），
	// 画布上不该再抄一份模型提示词——抄了就有第二份「模板格式」，与现推出来的那份迟早分叉。
	for _, n := range []*loopdao.LoopNode{render} {
		if n.WorkSystemPrompt != "W提示词" {
			t.Fatalf("[%s] 的提示词应是 worker 那份（本族没有自己的提示词），实际 %q", n.TaskDesc, n.WorkSystemPrompt)
		}
	}

	// ── 2b. 按模型起的名分目录：三格文件名参数必须都写着 {__fileStem__}，且落在同一层 ──
	//
	// 这一条钉的是「散在工作目录本层的 resume.* 会让第二份交付静默覆盖第一份」那件事本身。
	// 2026-10-26 用户裁定：分目录那一级**不再跟简历里的姓名走**，改跟模型在整理成稿那一刻
	// 按回落链（姓名 → 文档名称 → 上传文档原名 → 据内容起一个）起好的那一枚保留键走。
	// 少写一处，四种交付就分成两个地方；写成 {basic.name} 就等于把闸门又焊回「必须有姓名」那一栏。
	nameCfg := func(n *loopdao.LoopNode) map[string]string {
		out := map[string]string{}
		_ = json.Unmarshal([]byte(n.WorkConfigJSON), &out)
		return out
	}
	mcCfg := nameCfg(constraint)
	if mcCfg["jsonName"] != "{__fileStem__}/{__fileStem__}.json" {
		t.Errorf("[约束生成] 的 jsonName 应为 {__fileStem__}/{__fileStem__}.json，实际 %q（数据会落回工作目录本层）", mcCfg["jsonName"])
	}
	if mcCfg["templateName"] != "{__fileStem__}/{__fileStem__}-template.html" {
		t.Errorf("[约束生成] 的 templateName 应为 {__fileStem__}/{__fileStem__}-template.html，实际 %q", mcCfg["templateName"])
	}
	trCfg := nameCfg(render)
	if trCfg["htmlName"] != "{__fileStem__}/{__fileStem__}.html" {
		t.Errorf("[渲染并导出] 的 htmlName 应为 {__fileStem__}/{__fileStem__}.html，实际 %q（三种格式与它同目录同主干）", trCfg["htmlName"])
	}
	// 转换那一格不再有自己一套主干参数：baseName 随合并取消，改成从 htmlName 派生。
	if _, ok := trCfg["baseName"]; ok {
		t.Error("「渲染并导出」还留着 baseName：输出主干恒等于 htmlName 去扩展名，两处各写一半就会分成两个名字")
	}

	// ── 3. 前端下拉那句描述与画布此刻的承诺同步 ──
	rtDesc := ""
	for _, m := range loopdao.LoopTemplateTypes() {
		if m.Type == loopdao.LoopTypeResumeTpl {
			rtDesc = m.Description
		}
	}
	if rtDesc == "" {
		t.Fatal("resume-template 的展示条目缺失（前端下拉里没有这张画布）")
	}
	// 下拉那句描述里点名的每一枚短语，都对应画布上一条真实存在的承诺；
	// 「分目录」现在跟的是 `{点分路径}` 占位符那一格（出厂三格写的是保留键 {__fileStem__}＝模型起的名），
	// 不再是「简历里的姓名」那件死事——那条闸门 2026-10-26 已撤。
	// "现推"那一句是泛化裁定本身：下拉必须告诉不懂程序的人「栏目是从你选的那份模板里现推的」，
	// 抄回「照出厂那套字段表读」就等于这张画布又只能出简历（变异 M-E 实测：不加这一枚时那样改不会红）。
	for _, needle := range []string{"模型调用约束", "渲染并导出", "模板渲染", ".pdf", ".docx", ".pptx",
		"9 套", "不手写 HTML", "{点分路径}", "分目录", "素材自己的章节", "现推", "没有验收"} {
		if !strings.Contains(rtDesc, needle) {
			t.Fatalf("展示条目缺 %q：下拉里看不出这张画布到底交付什么、由谁渲染", needle)
		}
	}

	// ── 4. 两个环节的形状本身要画着 ──
	edgeOf := func(from, to string) bool {
		for _, e := range es {
			if e.FromNode == from && e.ToNode == to {
				return true
			}
		}
		return false
	}
	if !edgeOf(toolsDraftID, draft.ID) {
		t.Fatal("环节一没有回环边：[工具（读素材）] 执行完必须回到 [思考（整理简历素材）]")
	}
	if edgeOf(draft.ID, constraint.ID) {
		t.Fatal("[思考（整理简历素材）] 不该直达 [约束生成]：中间必须过 [成稿分流]，否则轮数上限形同虚设")
	}
	// 交付那一串是**一条直链**（合并后只剩两枚）：都不调工具，所以画布上不需要 [执行工具] 接住任何东西。
	// 本张没有验收环节，渲染并导出之后直接到结束。
	if !edgeOf(constraint.ID, render.ID) || !edgeOf(render.ID, endID) {
		t.Fatal("环节二必须是 约束生成 → 渲染并导出 → 结束 这条直链")
	}
	// 约束节点判不合格时**不写内容通道**，渲染并导出据此报错收尾——这条链的顺序就是它的可见性来源。
	for _, bad := range []string{toolsDraftID} {
		if edgeOf(constraint.ID, bad) || edgeOf(render.ID, bad) {
			t.Fatal("交付那一串不该指向 [执行工具]：两枚节点都不发起工具调用")
		}
	}

	// ── 5. 成稿分流的收敛兜底排第一，出边 seq 与规则同序 ──
	var cond struct {
		Rules []struct {
			Type    string `json:"type"`
			Of      string `json:"of"`
			Node    string `json:"node"`
			When    string `json:"when"`
			Op      string `json:"op"`
			Max     int    `json:"max"`
			Verdict string `json:"verdict"`
			To      string `json:"to"`
		} `json:"rules"`
		Default string `json:"default"`
	}
	seqOf := func(from string) map[string]int {
		out := map[string]int{}
		for _, e := range es {
			if e.FromNode == from {
				out[e.ToNode] = e.Seq
			}
		}
		return out
	}
	if err := json.Unmarshal([]byte(bDraft.BranchCondJSON), &cond); err != nil {
		t.Fatalf("解析「成稿分流」branchCondJSON 失败: %v (raw=%s)", err, bDraft.BranchCondJSON)
	}
	if len(cond.Rules) != 2 {
		t.Fatalf("「成稿分流」应有两条规则（轮数达上限 / 有工具调用），实际 %d", len(cond.Rules))
	}
	dFirst := cond.Rules[0]
	if dFirst.Type != "count" || dFirst.Of != "exec" || dFirst.Node != draft.ID || dFirst.Op != "ge" {
		t.Fatalf("首条必须是「成稿轮数达上限→约束生成」的收敛兜底（排在 toolcalls 之后会被永久遮蔽），实际 %+v", dFirst)
	}
	if dFirst.To != constraint.ID {
		t.Fatalf("环节一兜底边的目标应是 [约束生成]（%q 而非 %q）", dFirst.To, constraint.ID)
	}
	if dSecond := cond.Rules[1]; dSecond.Type != "toolcalls" || dSecond.When != "any" || dSecond.To != toolsDraftID {
		t.Fatalf("第二条必须是 toolcalls:any→[工具（读素材）]，实际 %+v", dSecond)
	}
	if cond.Default != constraint.ID {
		t.Fatalf("「成稿分流」的 default 应指向 [约束生成]，实际 %q", cond.Default)
	}
	dSeq := seqOf(bDraft.ID)
	if !(dSeq[constraint.ID] < dSeq[toolsDraftID]) {
		t.Fatalf("[成稿分流] 出边顺序必须是 约束<工具，实际 约束=%d 工具=%d", dSeq[constraint.ID], dSeq[toolsDraftID])
	}
}

// TestResumeTemplateContractIsDraftRing 工具契约表说的 resume-template 必须真的等于成稿环那一份名单，
// 且每个名字都注册着——契约与真图分叉时 TestCanvasToolContractMatchesSeededGraphs 会红，
// 这里再钉一次取值无误（2026-10-21 换形后这张只剩一份名单：交付那一串三枚节点都不调工具）。
func TestResumeTemplateContractIsDraftRing(t *testing.T) {
	got := loopdao.CanvasToolContractOf(loopdao.LoopTypeResumeTpl)
	if got.Stance != loopdao.CanvasToolsWhitelist {
		t.Fatalf("resume-template 契约 stance=%s want whitelist", got.Stance)
	}
	if !equalStrsTest(got.Required, loopdao.ResumeTplDraftToolNames) {
		t.Fatalf("resume-template 契约 Required=%v 应等于成稿环名单 %v", got.Required, loopdao.ResumeTplDraftToolNames)
	}
	reg := tool.CreateDefault()
	for _, s := range got.Required {
		if reg.Get(s) == nil {
			t.Fatalf("契约里的 %s 在工具注册表里不存在", s)
		}
	}
	// 契约里不该再出现 render_resume / html_to_pdf：那两枚工具的执行路径已经从这张画布上拿掉了，
	// 留着就是「预设要求 worker 配齐两枚谁都不调的工具」。
	for _, gone := range []string{"render_resume", "html_to_pdf", "write_file"} {
		if stringIn(gone, got.Required) {
			t.Fatalf("契约里还有 %s：这一族换形后没人用它", gone)
		}
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func equalStrsTest(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]bool{}
	for _, x := range a {
		seen[x] = true
	}
	for _, x := range b {
		if !seen[x] {
			return false
		}
	}
	return true
}

// stringIn 切片是否含某个名字（本文件与 dao 包各自的同名 helper 互不可见）。
func stringIn(s string, xs []string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
