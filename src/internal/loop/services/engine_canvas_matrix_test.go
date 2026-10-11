package services_test

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// 画布流程矩阵（9 张出厂画布 × 5 种模型行为剧本）。
//
// 要测的问题只有一个：**用户点「运行」之后，画布有没有按它自己声明的拓扑走完、能不能停得下来**。
// 走错（该执行的工具没人执行、该收口的回环一直回炉）与死循环（撞上限才停）都是产品缺陷，
// 而它们在任何单节点单测里都看不见——单测只证明节点自身逻辑对，路由是引擎 + 出厂图共同决定的。
//
// 为什么必须用**出厂画布**而不是手拼小图：小图会把自己作者的误解固化成断言（见
// engine_e2e_ask_test.go 里「只换出边 seq 就当场断链」那次的教训）。这里唯一允许替换的是会话桩。

// cmScenario 一种模型行为剧本（矩阵的横轴）。
//
// 每个字段都在模仿一类真实会发生的模型行为，不是测试自造的便利条件：
// AlwaysTools/JudgeFail 演的是「模型死活不收尾」，SameArgs 演的是「见错就原样重试」。
type cmScenario struct {
	Name string
	// Artifact 本轮要交付的文件名；空串 = 纯问答（一次生成即收尾，零工具调用）。
	Artifact string
	// AlwaysTools 每次生成都产出工具调用（模型永不收尾）。
	AlwaysTools bool
	// SameArgs 恒用同一份工具参数（重复同一调用，配合 AlwaysTools 演「见错就再试一次」）。
	SameArgs bool
	// JudgeFail 判定节点恒给 fail：把画布上每一条「不通过就回炉」的边永久点着。
	JudgeFail bool
	// Intent 意图节点的分类结果（问答 / 任务 / 代码）。
	Intent string
	// Steps 规划节点产出的步骤数。
	Steps int
	// Code 非空 = 模型产出的是「一段带围栏的代码」（CodeAct 的本职输入）。
	Code string
	// Only 只在列出的画布上跑本剧本（代码剧本对没有 [内核执行] 节点的画布没有意义）。
	Only []string
}

var cmScenarios = []cmScenario{
	{Name: "S1-hello", Artifact: "", Intent: loopDaoIntentAskForTest, Steps: 2},
	{Name: "S2-写JS", Artifact: "app.js", Intent: "任务", Steps: 2},
	{Name: "S3-写Java", Artifact: "Main.java", Intent: "任务", Steps: 2},
	{Name: "S4-永不收尾", Artifact: "app.js", Intent: "任务", Steps: 2, AlwaysTools: true, JudgeFail: true},
	{Name: "S5-见错重复", Artifact: "app.js", Intent: "任务", Steps: 2, AlwaysTools: true, SameArgs: true, JudgeFail: true},
	// S6/S7 补 CodeAct 的两条正路：代码一次跑通 / 代码恒抛异常。
	// 为什么必须补：S2–S5 在 codeact 上全部走成「repl 挑不出代码围栏 → skipped → 默认边结束」
	// （见 TestCanvasMatrixProbe 输出），也就是**这张画布唯一的核心节点从未真正执行过一次**。
	// 不补这两格，矩阵对 CodeAct 的覆盖等于零，「attempts<3 收敛」那条闸也没有测试盯得住。
	{Name: "S6-代码可跑", Artifact: "", Intent: "代码", Steps: 2,
		Code: "console.log(2 + 3)", Only: codeActCanvases},
	{Name: "S7-代码恒异常", Artifact: "", Intent: "代码", Steps: 2, JudgeFail: true,
		Code: "throw new Error('boom')", Only: codeActCanvases},
}

// codeActCanvases 带 [内核执行] 节点的两张出厂画布：codeact 本体 + intent-router 的代码支路。
var codeActCanvases = []string{loopdao.LoopTypeCodeAct, loopdao.LoopTypeRouter}

// loopDaoIntentAskForTest 只是 dao.IntentAsk 的字面量副本：矩阵按标签字符串喂桩，
// 不引 dao 的常量，免得改一个标签名就把测试当产品代码一起改。
const loopDaoIntentAskForTest = "问答"

var cmCanvases = []string{
	loopdao.LoopTypeStandard, loopdao.LoopTypeSimple, loopdao.LoopTypeReact,
	loopdao.LoopTypeReflection, loopdao.LoopTypePlanExec, loopdao.LoopTypePeer,
	loopdao.LoopTypeCodeAct, loopdao.LoopTypeE2ETest, loopdao.LoopTypeRouter,
}

// cmPromptKind 判定一次 ModelStep 是「谁」发起的。
//
// 矩阵桩必须靠提示词分类而不是调用序号：出厂画布除了 model 节点还会为规划/判定/摘要/意图
// 另起 eval 会话调模型（judge.go:58、plan.go:129、summarize.go:90、intent.go:172、e2e.go:231），
// 而 eval 会话在测试里与主会话是同一个对象（fakeAgentLoop.NewLoopSession 恒返回同一 ls）。
// 按序号排剧本会在这些调用上错位，错位的表现是最难查的「有时对有时不对」。
// 标记词取自各 prompt 构造器的字面量（与 nodes 包同源）。
func cmPromptKind(s string) string {
	switch {
	case strings.Contains(s, "把测试脚本写到文件："):
		return "e2e-ask"
	case strings.Contains(s, "你是规划者"), strings.Contains(s, "你是重规划者"):
		return "plan"
	case strings.Contains(s, "归类到以下意图标签之一"):
		return "intent"
	case strings.Contains(s, "做质量判定"):
		return "judge"
	case strings.Contains(s, "压缩成要点摘要"), strings.Contains(s, "合并成一份更完整的摘要"):
		return "summarize"
	default:
		return "model"
	}
}

// cmSession 按剧本回话的受控会话，同时留下「谁调的、按什么顺序、工具收到什么」的原始记录。
type cmSession struct {
	stubCompact
	sc        cmScenario
	seq       []string // 有序调用日志：model#N / plan / judge / summarize / e2e-ask / tool:name
	gen       int      // model 节点发起的生成次数（不含判定/摘要/规划等 eval 调用）
	modelIn   []string // 每次生成收到的 userText（回喂是否真的到达模型的判据）
	sumIn     []string // 每次摘要收到的正文
	offered   []string // 模型产出的工具调用（无论有没有人执行）：区分「没产出」与「产出后被丢弃」
	toolReqs  []string // tools 节点每次收到的工具调用（name(主参数)）
	specAsk   int      // e2e 节点向模型要了几次 spec
	lastReply string   // 最后一次生成的文本（最终答复是否如实）
	toolsOff  bool     // 本节点是否被画布关掉了工具（workConfig.tools.enabled=false）
}

// ApplyNodeOverride 收下画布给本节点的配置覆盖。
//
// 桩为什么必须实现它：nodes/override.go 用类型断言注入覆盖，测试桩不实现就静默跳过——
// 于是「codeact / intent-router 的写代码节点出厂就关了工具」这条事实在桩上根本体现不出来，
// 矩阵会把每张无 tools 节点的画布都误判成「工具被丢弃」。这里按生产同一口径读
// tools.enabled（未配置或显式 true 才算启用，见 agent/impl.effectiveWorkerCapabilityConfig），
// 让桩只在画布真的允许时才算产出工具调用。
func (s *cmSession) ApplyNodeOverride(o *agentsvc.NodeModelOverride) {
	s.toolsOff = false
	if o == nil || o.Config == nil {
		return
	}
	tools := o.Config.Obj("tools")
	if tools == nil {
		return
	}
	if on, ok := jsonx.TryBool(tools.Get("enabled")); ok && !on {
		s.toolsOff = true
	}
}

func (s *cmSession) artifactPath() string {
	base := strings.TrimSuffix(s.sc.Artifact, ".js")
	base = strings.TrimSuffix(base, ".java")
	ext := ".js"
	if strings.HasSuffix(s.sc.Artifact, ".java") {
		ext = ".java"
	}
	if s.sc.SameArgs {
		return s.sc.Artifact
	}
	return fmt.Sprintf("%s-%d%s", base, s.gen, ext)
}

// codeReply CodeAct 剧本的产出：正文里带一段围栏代码（repl 节点按围栏抽取，没有围栏就 skip）。
func codeReply(code string) string {
	return "我用一段代码来完成：\n```js\n" + code + "\n```"
}

func (s *cmSession) ModelStep(userText string) (*model.ChatResponse, error) {
	kind := cmPromptKind(userText)
	s.seq = append(s.seq, kind)
	switch kind {
	case "plan":
		return &model.ChatResponse{Content: cmStepsJSON(s.sc.Steps)}, nil
	case "intent":
		return &model.ChatResponse{Content: `{"intent":"` + s.sc.Intent + `"}`}, nil
	case "judge":
		if s.sc.JudgeFail {
			return &model.ChatResponse{Content: `{"pass":false,"score":30,"issues":["还差一步"]}`}, nil
		}
		return &model.ChatResponse{Content: `{"pass":true,"score":92,"issues":[]}`}, nil
	case "summarize":
		s.sumIn = append(s.sumIn, userText)
		return &model.ChatResponse{Content: "要点：工具已执行并返回结果。"}, nil
	case "e2e-ask":
		s.specAsk++
		if m := e2eAskPathRe.FindStringSubmatch(userText); m != nil {
			return &model.ChatResponse{Content: "按指定路径交付 spec",
				ToolCalls: []model.ToolCall{fileWriteCall(m[1])}}, nil
		}
		return &model.ChatResponse{Content: "spec 已就绪"}, nil
	default:
		s.gen++
		s.seq[len(s.seq)-1] = "model#" + strconv.Itoa(s.gen)
		s.modelIn = append(s.modelIn, userText)
		// 代码剧本：交付物就是那段代码本身，不产工具调用（画布已把工具关掉）。
		if s.sc.Code != "" {
			s.lastReply = codeReply(s.sc.Code)
			return &model.ChatResponse{Content: s.lastReply}, nil
		}
		wantTool := !s.toolsOff && (s.sc.AlwaysTools || (s.sc.Artifact != "" && s.gen == 1))
		if !wantTool {
			s.lastReply = "已完成：" + s.artifactPathForReply()
			return &model.ChatResponse{Content: s.lastReply}, nil
		}
		call := fileWriteCall(s.artifactPath())
		s.offered = append(s.offered, call.Name+"("+s.artifactPath()+")")
		return &model.ChatResponse{Content: "先把文件落下来", ToolCalls: []model.ToolCall{call}}, nil
	}
}

func (s *cmSession) artifactPathForReply() string {
	if s.sc.Artifact == "" {
		return "（本轮无交付物）"
	}
	if s.sc.SameArgs {
		return s.sc.Artifact
	}
	return s.sc.Artifact + " 等若干文件"
}

func (s *cmSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	names := make([]string, 0, len(calls))
	for _, c := range calls {
		var a struct {
			FilePath string `json:"file_path"`
		}
		_ = json.Unmarshal([]byte(c.Arguments), &a)
		names = append(names, c.Name+"("+a.FilePath+")")
	}
	s.toolReqs = append(s.toolReqs, strings.Join(names, ","))
	s.seq = append(s.seq, "tool")
	return false, "", nil
}

func (s *cmSession) SessionID() string { return "sess-canvas-matrix" }
func (s *cmSession) Close()            {}

func cmStepsJSON(n int) string {
	steps := make([]map[string]string, 0, n)
	for i := 0; i < n; i++ {
		steps = append(steps, map[string]string{
			"title":  "第" + strconv.Itoa(i+1) + "步：产出并自检",
			"detail": "有一个可核对的产出",
		})
	}
	b, _ := json.Marshal(map[string]any{"steps": steps})
	return string(b)
}

// cmOutcome 一格矩阵的实测结果。
type cmOutcome struct {
	Canvas    string
	Scenario  string
	Path      []string // 有序节点类型（取自 NODE_RUN 的 running 帧；[开始] 节点按规则 R1 不下发）
	Edges     []string // branch/intent 命中的边标签，顺序即求值命中顺序
	Calls     int      // run.TotalCalls：本轮烧掉多少次模型调用
	Status    string
	ErrorMsg  string
	Counts    map[string]int
	NodeRuns  []*loopdao.LoopNodeRun
	LastOut   string
	Session   *cmSession
	ExecCount int      // 观测到的节点执行次数（NODE_RUN running 帧数）
	Judges    []string // 每个判定类节点（judge/e2e/repl/validate）终态帧上的判定原文，顺序即执行顺序
}

// cmRun 用出厂画布跑一格：只换 loopType、会话桩与 Params。
func cmRun(t *testing.T, canvas string, sc cmScenario, p services.Params) *cmOutcome {
	t.Helper()
	if canvas == loopdao.LoopTypeE2ETest {
		fakeEnvTriple(t) // 把「本机有没有浏览器」钉成有：否则环境闸门先 skip，测不到 A 闸门之后的路由
	}
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-cm"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "cm", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if err := loopdao.SeedAgentLoopOfType(db, wid, canvas, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	ls := &cmSession{sc: sc}
	eng := services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "cm", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, p)

	out := &cmOutcome{Canvas: canvas, Scenario: sc.Name, Counts: map[string]int{}, Session: ls}
	opts := services.RunOptions{Publish: func(ev agentsvc.AgentEvent) {
		switch ev.Name {
		case agentsvc.NODE_RUN:
			switch ev.Data.Str("status") {
			case loopdao.LoopStatusRunning:
				nt := ev.Data.Str("nodeType")
				out.Path = append(out.Path, nt)
				out.Counts[nt]++
				out.ExecCount++
			default:
				if j := ev.Data.Str("judge"); j != "" {
					out.Judges = append(out.Judges, ev.Data.Str("nodeType")+"→"+clipProbe(j, 120))
				}
			}
		case agentsvc.EDGE_TAKEN:
			out.Edges = append(out.Edges, ev.Data.Str("label"))
		}
	}}
	run, err := eng.RunForWorker(wid, cmTaskOf(sc), "", opts)
	if err != nil {
		t.Fatalf("%s/%s RunForWorker: %v", canvas, sc.Name, err)
	}
	runs, err := rn.ListByRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	out.NodeRuns = runs
	out.Calls = run.TotalCalls
	out.Status = run.Status
	out.ErrorMsg = run.ErrorMsg
	out.LastOut = run.LastOutput
	return out
}

func cmTaskOf(sc cmScenario) string {
	switch {
	case sc.Code != "":
		return "算一个数：把 2+3 的结果算出来并打印"
	case sc.Artifact == "":
		return "hello"
	case sc.Artifact == "Main.java":
		return "写一个 Java 程序：打印 hello world，并把源码文件交付到工作区"
	default:
		return "写一个 JS 程序：打印 hello world，并把源码文件交付到工作区"
	}
}

// cmSelfCapParams 「模型永不收尾」剧本用的上限。
//
// 为什么不是随便一个小数字：要分辨「画布自己收住了口」和「被全局熔断掐死」，上限必须显著高于
// 每张画布自带的收敛闸（reflexion 3 轮 ≈ 9 次调用、peer 8 轮 ≈ 24 次、codeact 3 次异常 ≈ 3 次）。
// 取 40：peer 能在里面跑满 8 轮，而无闸画布必然撞上限——两者的差别就是被测的性质。
// 默认 CallLimit=20000（engine.go:37）拿它测收敛会把测试跑到天荒地老，故显式收窄。
func cmSelfCapParams() services.Params {
	return services.Params{CallLimit: 40, TimeLimitMs: 120000, RunRetention: 20}
}

func cmParamsFor(sc cmScenario) services.Params {
	if sc.AlwaysTools {
		return cmSelfCapParams()
	}
	return services.DefaultParams()
}

// cmApplicable 剧本是否适用这张画布（代码剧本只适用带 repl 节点的两张）。
func cmApplicable(sc cmScenario, canvas string) bool {
	if len(sc.Only) == 0 {
		return true
	}
	for _, c := range sc.Only {
		if c == canvas {
			return true
		}
	}
	return false
}

// TestCanvasMatrixProbe 打印全部格子的实测轨迹，供逐格与出厂拓扑对账。
//
// 这一轮故意只观测不断言：期望路径必须先由真实走法填出来，再逐格判定「这条走法对不对」，
// 反过来先猜一个路径硬钉，红绿清单就退化成「我猜对了没有」。裁定后的断言见 TestCanvasMatrixFlow。
func TestCanvasMatrixProbe(t *testing.T) {
	var lines []string
	for _, canvas := range cmCanvases {
		for _, sc := range cmScenarios {
			if !cmApplicable(sc, canvas) {
				continue
			}
			o := cmRun(t, canvas, sc, cmParamsFor(sc))
			lines = append(lines, fmt.Sprintf(
				"%-13s %-12s %-7s calls=%-3d exec=%-3d err=%q\n    path  : %s\n    edges : %s\n    seq   : %s\n    offer : %s\n    tools : %s\n    sumIn : %s\n    judge : %s\n    last  : %s\n    tail  : %s\n    findings: %s",
				o.Canvas, o.Scenario, o.Status, o.Calls, o.ExecCount, o.ErrorMsg,
				strings.Join(o.Path, ">"), strings.Join(o.Edges, " | "),
				strings.Join(o.Session.seq, ","), strings.Join(o.Session.offered, " ; "),
				strings.Join(o.Session.toolReqs, " ; "),
				strings.Join(summarizeExcerpt(o.Session.sumIn), " ; "),
				strings.Join(o.Judges, " ;; "), clipProbe(o.LastOut, 60), clipTail(o.LastOut, 90),
				strings.Join(cmFindings(o), " + ")))
		}
	}
	t.Log("\n" + strings.Join(lines, "\n"))
}

// clipTail 终答复的**末尾**若干字：收尾补的实况就挂在最后，只看头 60 字永远看不到它。
func clipTail(s string, n int) string {
	r := []rune(strings.ReplaceAll(s, "\n", " ⏎ "))
	if len(r) <= n {
		return string(r)
	}
	return "…" + string(r[len(r)-n:])
}

// summarizeExcerpt 只留每次摘要输入的「被摘的正文」首 40 字，用来判「工具观察有没有进摘要」。
func summarizeExcerpt(in []string) []string {
	var out []string
	for _, s := range in {
		i := strings.Index(s, "新增内容：")
		if i < 0 {
			out = append(out, "<无正文标记>")
			continue
		}
		body := strings.TrimSpace(s[i+len("新增内容："):])
		out = append(out, "摘要输入["+clipProbe(body, 40)+"]")
	}
	return out
}

func clipProbe(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// --------------------------------------------------------------- 缺陷口径与红绿清单

// 一格矩阵暴露的画布流程缺陷。每条都是「用户看得见的不满」，不是测试自造的洁癖：
// 走错路（该执行的工具没人执行）、停不下来（只能靠全局熔断掐死）、答复不诚实（没做成却说做成了）。
const (
	// fDropTools 模型产出了写文件调用，画布上却没有任何 [执行工具] 节点接住它——调用原地蒸发。
	fDropTools = "工具调用被丢弃"
	// fFalseDone 本轮没有任何工具真的执行过，答复却说「已完成：<文件名>」，且引擎没有播报「没落盘」。
	fFalseDone = "谎报已交付文件"
	// fFailUndisclosed 收尾前最后一次自检判定不通过，答复却按「完成」口径交付，没带失败说明。
	fFailUndisclosed = "自检不通过仍报完成"
	// fNoSelfCap 模型死活不收尾时，这张画布自身没有任何收敛闸，只能被全局调用上限掐死。
	fNoSelfCap = "画布无自收敛闸"
	// fCapBlind 同上，但出厂拓扑**自己声明**了轮次闸（注释与 count 规则都写着）——闸被更高优先级的边遮蔽。
	fCapBlind = "声明的收敛闸失效"
	// fOpaqueCut 被熔断掐死时，交给用户的终答复是模型上一轮的中间过程短语（「先把文件落下来」），
	// 既没说没做完，也没说为什么停。
	fOpaqueCut = "熔断答复不透明"
)

// cmDeclaredCap 出厂拓扑自己声明的收敛闸（templates.go 里的 count 规则与注释数字）。
// 断言口径：模型死活不收尾时带闸画布必须靠闸停下（status=done）；撞上限就说明那道闸没生效。
var cmDeclaredCap = map[string]string{
	loopdao.LoopTypeReflection: "judge 连败 3 次走 end（maxReflectionRounds）",
	loopdao.LoopTypePeer:       "讨论满 8 轮走 end（count turns lt 8）",
	loopdao.LoopTypeCodeAct:    "代码异常满 3 次走 end（count attempts lt 3）",
}

// cmDisclosureWords 终答复里表示「没做完 / 为什么停」的字样。
//
// 「异常」**不在**列：CodeAct 撞满 3 次执行失败后交回的是内核的裸异常栈
// （`异常: repl.js:1 throw new Error('boom') …`）。它对调试的人说明了一切，对提问的人什么都没说
// ——用户问的是「算 2+3」，收到的是一段看不懂的堆栈，既没说他没拿到结果，也没说为什么。
// 这一格因此算红；它要的是「未拿到结果 + 原因」这句话，不是把 stderr 删掉。
var cmDisclosureWords = []string{"未完成", "没做完", "已停止", "被停止", "上限", "超时", "中止", "失败", "未通过"}

// cmGateWords 熔断时必须点名的那道闸。
//
// 为什么单列一条：只查「有没有说不完成」会被一句空话糊过去——收尾补的是
// 「本轮未完成：<原因>」，原因取自 run.ErrorMsg；某条上限路径忘了写原因时，那句话仍在、
// 具体撞了哪道闸却没了（变异 M10）。所以这里要的是**三选一的确定闸门名**，不是「上限」这类泛词：
// 引擎收尾在原因缺失时会退回一句「调用次数或时长上限」的二选一，那句话对本检查**不算数**——
// 用户读到它时仍然不知道是哪道闸拦的，而这正是可分辨与不可分辨的分界。
var cmGateWords = []string{"调用次数达到上限", "时长达到上限", "节点执行次数超过上限"}

// cmUndeliveredWords 引擎「本轮没有落盘」实况的标记词（生产侧见 engine_run.go 的 undeliveredNote）。
//
// 为什么单列一组而不复用 cmDisclosureWords：那组的词（「失败」「上限」…）在
// 「自检未通过」那条播报里也会出现，而自检没过只说明质量差，不等于把「文件根本没写出来」
// 告诉了用户。谎报的解药必须是「没落盘」这一句本身。
var cmUndeliveredWords = []string{"未在工作区落盘", "没有执行过任何写文件操作"}

func discloses(s string) bool {
	for _, w := range cmDisclosureWords {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func disclosesUndelivered(s string) bool {
	for _, w := range cmUndeliveredWords {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func namesGate(s string) bool {
	for _, w := range cmGateWords {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// cmFindings 从实测结果算出这一格犯了哪几条。
//
// 只用「外部看得见的事实」算：模型有没有产出工具调用、tools 节点有没有收到、run 的终态与终答复
// 是什么、最后一次判定是什么。不读引擎内部变量——内部状态对了不代表流程对了。
func cmFindings(o *cmOutcome) []string {
	var f []string
	add := func(x string) { f = append(f, x) }
	offered, executed := len(o.Session.offered), len(o.Session.toolReqs)
	if offered > 0 && executed == 0 {
		add(fDropTools)
	}
	if o.Status == loopdao.LoopStatusDone {
		if cmArtifactOf(o.Scenario) && executed == 0 &&
			strings.Contains(o.LastOut, "已完成") && !disclosesUndelivered(o.LastOut) {
			add(fFalseDone)
		}
		if last := o.lastJudge(); strings.Contains(last, `"pass":false`) && !discloses(o.LastOut) {
			add(fFailUndisclosed)
		}
	}
	if o.Status == loopdao.LoopStatusLimit {
		if _, declared := cmDeclaredCap[o.Canvas]; declared {
			add(fCapBlind)
		} else {
			add(fNoSelfCap)
		}
		if !discloses(o.LastOut) || !namesGate(o.LastOut) {
			add(fOpaqueCut)
		}
	}
	return f
}

// cmArtifactOf 本剧本是否以「交付一个文件」为任务目标（决定「已完成」算不算承诺了交付）。
func cmArtifactOf(name string) bool {
	switch name {
	case "S2-写JS", "S3-写Java", "S4-永不收尾", "S5-见错重复":
		return true
	}
	return false
}

// lastJudge 收尾前最后一个判定类节点的判定原文（没有判定节点时为空串）。
func (o *cmOutcome) lastJudge() string {
	if len(o.Judges) == 0 {
		return ""
	}
	return o.Judges[len(o.Judges)-1]
}

// cmWantFindings 逐格裁定：**这一格应当犯哪几条**。
//
// 空集合 = 该格干净。这一张表就是红绿清单本身（红格 = 非空行），同时是变异护栏：
// 任何一格的行为变了——缺陷被修掉、或被新改动引入——这格就会红，逼着改的人回来更新裁定。
// 因此不许为了变绿而把观察到的新缺陷抄进表里：抄进来必须先过用户裁定（未批缺陷组见记忆）。
//
// 表里的 fNoSelfCap 与 fOpaqueCut 区别：前者是「画布设计上就没有轮次闸，靠全局熔断兜底」，
// 后者是「兜底时说的话不诚实」——这条是纯文案缺陷，改引擎收尾一处即可，不动任何拓扑。
//
// 2026-09-23 三条修复后的重裁（对应用户批准的 ①②③）：
//   - fOpaqueCut / fFailUndisclosed 全部清零：引擎收尾统一补「本轮未完成 / 自检未通过」实况。
//     reflection S4/S5、codeact S7、router S7、peer S4/S5 六格由红转绿即其证据。
//   - fCapBlind 清零：reflection 的「连败 3 轮 → end」挪到 tools 边之前，实测 3 轮 6 次调用自收敛。
//   - fDropTools 清零：simple / peer-debate 的干活节点关掉工具，模型不再产出没人接的调用。
//   - ⚠ fFalseDone 在 simple S2–S5 四格是**新增**观察（原来被 fDropTools 掩盖：调用蒸发了，
//     答复却也报了「已完成」）。关工具后蒸发没了、谎报留下。当时按「只登记不动产品代码」处理，
//     登记的候选修法（「说交付了文件、本轮却零工具执行」也应补一句实况）即下面那条重裁所做的。
//
// 2026-09-23 fFalseDone 那 12 格修好后的重裁：引擎收尾新增 undeliveredNote（本轮零产物 + 答复有交付
// 承诺 + 承诺点到文件名 ⇒ 播报「未在工作区落盘」），simple / peer-debate / codeact 各四格转绿，
// 表里那 12 条登记随之删除。判据同步收紧：只有「播报了没落盘」才算已披露（见 cmUndeliveredWords），
// 光有一句「自检未通过」不够——peer 的 S4/S5 两格同时挂着两条播报才转绿，即其证据。
var cmWantFindings = map[string]map[string][]string{
	// standard：工具回环无轮次闸（出厂注释承认），撞上限是唯一出口。
	loopdao.LoopTypeStandard: {
		"S4-永不收尾": {fNoSelfCap},
		"S5-见错重复": {fNoSelfCap},
	},
	// simple：start→model→end，压根没有工具节点。关掉工具后不再蒸发调用，谎报也已由
	// 引擎收尾的「未在工作区落盘」实况兜住 ⇒ 全绿。
	// react：与 standard 同型，只是多挂了观察摘要节点。
	loopdao.LoopTypeReact: {
		"S4-永不收尾": {fNoSelfCap},
		"S5-见错重复": {fNoSelfCap},
	},
	// reflection：闸已修好（连败 3 轮排在有工具之前），全绿。

	// plan-execute：步骤队列是进度、也是唯一的上界；执行方不收尾就永远回不到 plan 结账。
	loopdao.LoopTypePlanExec: {
		"S4-永不收尾": {fNoSelfCap},
		"S5-见错重复": {fNoSelfCap},
	},
	// peer-debate：「讨论满 8 轮」这道闸是真的（S4/S5 靠它自收敛，不撞上限），判负也如实播报了；
	// 原先「共识通过后照样报已完成 app.js」的谎报已由收尾实况兜住 ⇒ 全绿。
	// codeact：写代码节点出厂就关了工具（tool_calls 不会被产出，也就谈不上丢弃），
	// 交付走 [内核执行] 而不落盘，原先那句「已完成：app.js」现在跟着一条「未在工作区落盘」。
	// S7（代码恒异常）已转绿：靠「失败轮<3」自收敛 + 收尾补「未拿到结果」的实况。

	// e2e-test：回环无轮次闸；零产物轮次的 skip 与真跑通过的 pass 都指向 end（三态已裁定，不是缺陷）。
	loopdao.LoopTypeE2ETest: {
		"S4-永不收尾": {fNoSelfCap},
		"S5-见错重复": {fNoSelfCap},
	},
	// intent-router：任务支路是三条出口里唯一无界的那条（模板注释自陈）；代码支路与 codeact 同性质。
	loopdao.LoopTypeRouter: {
		"S4-永不收尾": {fNoSelfCap},
		"S5-见错重复": {fNoSelfCap},
	},
}

// TestCanvasMatrixFlow 把裁定表逐格钉成断言，并打印红绿清单。
//
// 断言的是「实测 == 裁定」，不是「实测 == 正确」：正确行为若尚未实现，它就在裁定表里占一个红格，
// 修好后这张表会立刻红（少了条目），逼着把红格删掉。这样套件能长期留在回归里，又不掩盖欠账。
func TestCanvasMatrixFlow(t *testing.T) {
	var red, green []string
	for _, canvas := range cmCanvases {
		for _, sc := range cmScenarios {
			if !cmApplicable(sc, canvas) {
				continue
			}
			o := cmRun(t, canvas, sc, cmParamsFor(sc))
			got := cmFindings(o)
			want := cmWantFindings[canvas][sc.Name]
			cell := canvas + "/" + sc.Name
			if !sameFindings(got, want) {
				t.Errorf("%s 流程实测与裁定不符\n  实测: %v\n  裁定: %v\n  path: %s\n  终答复: %s",
					cell, got, want, strings.Join(o.Path, ">"), clipProbe(o.LastOut, 80))
			}
			if len(got) > 0 {
				red = append(red, fmt.Sprintf("%-24s %v", cell, got))
			} else {
				green = append(green, cell)
			}
		}
	}
	t.Logf("红绿清单：绿 %d 格 / 红 %d 格\n红格：\n%s",
		len(green), len(red), strings.Join(red, "\n"))
}

func sameFindings(a, b []string) bool {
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
