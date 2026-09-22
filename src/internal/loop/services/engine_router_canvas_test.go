package services_test

import (
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// routerLS 一个受控会话同时扮演「意图分类」与「业务流程模型」：按 prompt 里是否有分类指令区分，
// 业务侧按调用序号取脚本产出。与 intentRouteLS 同构，但业务产出可脚本化（代码支路要给围栏）。
type routerLS struct {
	stubCompact
	label   string   // 分类返回的意图标签（不在候选集内即为「未识别」）
	biz     []string // 业务模型每次调用的产出，用完即返回空串
	seq     []string // 调用序列，元素为 intent / model
	prompts []string // 业务模型实收的 userText（验证注入通路）
	// intentPrompts 分类调用实收的 prompt。必须有这一路记录：桩若无视 prompt 直接吐脚本标签，
	// 「任务原文到底有没有送进分类器」就完全没被覆盖——生产上正是这里空着（start 不写
	// lastOutput），于是对空串归类、稳定落到第一个标签，而所有路径断言照样全绿。
	intentPrompts []string
}

func (s *routerLS) ModelStep(userText string) (*model.ChatResponse, error) {
	if strings.Contains(userText, "归类到以下意图标签") {
		s.seq = append(s.seq, "intent")
		s.intentPrompts = append(s.intentPrompts, userText)
		return &model.ChatResponse{Content: `{"intent":"` + s.label + `"}`, FinishReason: "stop"}, nil
	}
	s.seq = append(s.seq, "model")
	s.prompts = append(s.prompts, userText)
	out := ""
	if i := len(s.prompts) - 1; i < len(s.biz) {
		out = s.biz[i]
	}
	return &model.ChatResponse{Content: out, FinishReason: "stop"}, nil
}
func (s *routerLS) ToolStep([]model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *routerLS) SessionID() string                               { return "sess-router" }
func (s *routerLS) Close()                                          {}

// newRouterEngine 装载「意图路由」默认画布（真模板，不手搓图）并返回引擎与按名称取节点 id 的函数。
func newRouterEngine(t *testing.T, ls *routerLS) (*services.Engine, func(runID string) []*loopdao.LoopNodeRun, map[string]string) {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-router"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "router", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if err := loopdao.SeedAgentLoopOfType(db, wid, loopdao.LoopTypeRouter, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	_, nodes, _, err := loopdao.ListLoopGraph(db, wid)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, nd := range nodes {
		ids[nd.TaskDesc] = nd.ID
	}
	for _, want := range []string{"开始", "意图识别", "直接回答", "任务处理", "是否调用工具", "执行工具", "写代码", "内核执行", "执行结果分流", "结束"} {
		if ids[want] == "" {
			t.Fatalf("模板缺节点「%s」", want)
		}
	}
	eng := services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())
	return eng, func(runID string) []*loopdao.LoopNodeRun {
		list, err := rn.ListByRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}, ids
}

// visitedNames 把 node_run 列表还原成「走过哪些节点」的有序序列（按落库顺序）。
func visitedNames(t *testing.T, runs func(string) []*loopdao.LoopNodeRun, runID string, ids map[string]string) []string {
	t.Helper()
	byID := map[string]string{}
	for name, id := range ids {
		byID[id] = name
	}
	var out []string
	for _, nr := range runs(runID) {
		if nm := byID[nr.NodeID]; nm != "" {
			out = append(out, nm)
		}
	}
	return out
}

// TestRouterCanvasDispatchesByIntent 引擎驱动真模板：三种意图各走一条**不同架构**，
// 且未识别意图落到「直接回答」而不是结束节点。这是「按意图选架构」的全部承诺——
// 只测模板接线（templates_test.go）不够，选边发生在引擎的 routeNextNode。
func TestRouterCanvasDispatchesByIntent(t *testing.T) {
	cases := []struct {
		name  string
		label string
		biz   []string
		want  []string
	}{
		{
			name: "问答走单步生成", label: loopdao.IntentAsk, biz: []string{"K 线图是用蜡烛图…"},
			want: []string{"开始", "意图识别", "直接回答", "结束"},
		},
		{
			name: "任务走工具循环", label: loopdao.IntentTask, biz: []string{"已查到，无需工具即可答复"},
			want: []string{"开始", "意图识别", "任务处理", "是否调用工具", "结束"},
		},
		{
			name: "代码走内核执行", label: loopdao.IntentCode, biz: []string{"这是页面：\n```html\n<b>x</b>\n```"},
			want: []string{"开始", "意图识别", "写代码", "内核执行", "执行结果分流", "结束"},
		},
		{
			name: "未识别回落直答", label: "写首诗", biz: []string{"床前明月光"},
			want: []string{"开始", "意图识别", "直接回答", "结束"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ls := &routerLS{label: c.label, biz: c.biz}
			eng, runs, ids := newRouterEngine(t, ls)
			run, err := eng.RunForWorker("w-router", "任务文本", "", services.RunOptions{})
			if err != nil {
				t.Fatalf("RunForWorker 出错：%v", err)
			}
			if run.Status != loopdao.LoopStatusDone {
				t.Fatalf("期望 done，实际 %s / %s", run.Status, run.ErrorMsg)
			}
			got := visitedNames(t, runs, run.ID, ids)
			if strings.Join(got, "→") != strings.Join(c.want, "→") {
				t.Fatalf("路径应为 %v，实际 %v", c.want, got)
			}
			if strings.Join(ls.seq, ",") != "intent,model" {
				t.Fatalf("应恰好一次分类 + 一次业务生成，实际 %v", ls.seq)
			}
			// 分类器的输入侧：任务原文必须真的出现在分类 prompt 里。
			if len(ls.intentPrompts) != 1 || !strings.Contains(ls.intentPrompts[0], "任务文本") {
				t.Fatalf("分类 prompt 应含本次任务原文（否则是对空串归类），实际 %#v", ls.intentPrompts)
			}
		})
	}
}

// TestRouterCodeBranchKeepsDeliverableOnSkip 代码支路遇到「交付物不是可运行代码」（本例：模型给了
// ```html 围栏，正是截图里那次运行）：repl 必须 skip 而非 fail、分流走 default 到结束，
// 且**最终答案仍是模型那段 HTML**——曾被跳过说明顶掉，用户拿不到交付物。
func TestRouterCodeBranchKeepsDeliverableOnSkip(t *testing.T) {
	html := "页面如下：\n```html\n<!DOCTYPE html>\n<html><body><canvas></canvas></body></html>\n```"
	ls := &routerLS{label: loopdao.IntentCode, biz: []string{html}}
	eng, runs, ids := newRouterEngine(t, ls)
	run, err := eng.RunForWorker("w-router", "用html模拟k线图", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker 出错：%v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done（skip 不是失败），实际 %s / %s", run.Status, run.ErrorMsg)
	}
	if run.LastOutput != html {
		t.Fatalf("最终答案应为模型给出的 HTML 交付物，实际 %q", run.LastOutput)
	}
	var replOut, replJudge string
	for _, nr := range runs(run.ID) {
		if nr.NodeID == ids["内核执行"] {
			replOut, replJudge = nr.Output, nr.JudgeJSON
		}
	}
	if !strings.Contains(replOut, "未检测到可执行代码") || !strings.Contains(replOut, "html") {
		t.Fatalf("内核节点轨迹应说明为何没跑（含收到的语言），实际 %q", replOut)
	}
	if !strings.Contains(replJudge, `"skipped":true`) {
		t.Fatalf("应记 skipped 而非 fail，实际判定 %q", replJudge)
	}
	// 截图那一战的输入侧：分类器必须真的看到「用html模拟k线图」，而不是空串。
	// 空串下模型只能凭分类口径自己挑，表现就是稳定落到第一个标签（问答 → 直答支路，产物不落盘）。
	if len(ls.intentPrompts) != 1 || !strings.Contains(ls.intentPrompts[0], "用html模拟k线图") {
		t.Fatalf("分类 prompt 应含本次任务原文（否则是对空串归类），实际 %#v", ls.intentPrompts)
	}
	// 跳过说明走的是上下文注入通路，不是内容通路。
	if len(ls.prompts) != 1 || strings.Contains(ls.prompts[0], "未检测到可执行代码") {
		t.Fatalf("skip 说明不该出现在本轮生成请求里（本轮就是产出 HTML 的那次）：%v", ls.prompts)
	}
}

// TestRouterIntentNoticeReachesModel 分类标签本身不进上下文：意图节点只用于路由，
// 下游模型收到的仍是用户原文（否则「问答」支路会看到一句 JSON 而不是问题）。
func TestRouterIntentNoticeReachesModel(t *testing.T) {
	ls := &routerLS{label: loopdao.IntentAsk, biz: []string{"答案"}}
	eng, _, _ := newRouterEngine(t, ls)
	if _, err := eng.RunForWorker("w-router", "蜡烛图的上下影线是什么意思", "", services.RunOptions{}); err != nil {
		t.Fatalf("RunForWorker 出错：%v", err)
	}
	if len(ls.prompts) != 1 {
		t.Fatalf("问答支路应只有一次业务生成，实际 %d 次", len(ls.prompts))
	}
	if !strings.Contains(ls.prompts[0], "蜡烛图") {
		t.Fatalf("业务模型应收到用户原文，实际 %q", ls.prompts[0])
	}
	if strings.Contains(ls.prompts[0], `"intent"`) {
		t.Fatalf("分类结果不得混进业务上下文，实际 %q", ls.prompts[0])
	}
	if len(ls.intentPrompts) != 1 || !strings.Contains(ls.intentPrompts[0], "蜡烛图的上下影线是什么意思") {
		t.Fatalf("分类器也应收到用户原文，实际 %#v", ls.intentPrompts)
	}
}

// 编译期确认：受控会话确实实现了引擎要求的接口。
var _ agentsvc.LoopSession = (*routerLS)(nil)
