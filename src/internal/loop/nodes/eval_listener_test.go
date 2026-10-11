package nodes

import (
	"os"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// captureEvalListener 把上下文里已有的会话工厂套一层，记下每次建 eval 会话时收到的监听器。
// 会话本体仍是原来那根桩：这里要验的是「传进去的是谁」，不是会话行为。
func captureEvalListener(ctx *NodeContext) *[]agentsvc.AgentListener {
	var seen []agentsvc.AgentListener
	next := ctx.NewEvalSession
	ctx.NewEvalSession = func(r *agentsvc.AgentRequest, l agentsvc.AgentListener, id string) (agentsvc.LoopSession, error) {
		seen = append(seen, l)
		return next(r, l, id)
	}
	return &seen
}

type evalCancelCase struct {
	name, nodeType, workCfg string
	// script 两项：第一项给摘要器（压缩那一次），第二项给本节点自己那一次调用。
	// 用 compressCtxOf 同一份夹具是刻意的：它保证每一类**必定**起一次 eval 会话，
	// 而 summarize 这类在输入不超预算时压根不起会话（拿它做夹具会退化成「断言了个空集」）。
	script []string
	run    func(t *testing.T, ctx *NodeContext)
}

// llmEvalNodes 五类「自己起一次性 eval 会话去调模型」的节点。
//
// 这五类就是此前「停止」打不断的整族：model 与 e2e 用各自的主会话（publishListener，本来就听得见
// 取消），而它们五处全传 agentsvc.NOOP。少列一类 = 那一类回到无人看管的状态。
func llmEvalNodes() []evalCancelCase {
	return []evalCancelCase{
		{"judge", loopdao.LoopNodeJudge, `{"compressMode":"force","passScore":60}`,
			[]string{"压缩后的判定输入", `{"pass":true,"score":90,"issues":[]}`},
			func(t *testing.T, ctx *NodeContext) {
				if _, _, err := (&JudgeExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("judge Execute 出错：%v", err)
				}
			}},
		{"validate", loopdao.LoopNodeValidate, `{"compressMode":"force","passScore":60}`,
			[]string{"压缩后的校验输入", `{"pass":true,"score":90,"issues":[]}`},
			func(t *testing.T, ctx *NodeContext) {
				if _, _, err := (&ValidateExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("validate Execute 出错：%v", err)
				}
			}},
		{"intent", loopdao.LoopNodeIntent, `{"compressMode":"force"}`,
			[]string{"压缩后的分类输入", `{"intent":"修复"}`},
			func(t *testing.T, ctx *NodeContext) {
				// 没规则的意图节点零成本透传、压根不调模型，取消信号也就无从观测。
				ctx.Node.BranchCondJSON = intentCond("修复", "咨询")
				if _, _, err := (&IntentExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("intent Execute 出错：%v", err)
				}
			}},
		{"plan", loopdao.LoopNodePlan, `{"compressMode":"force","mode":"generate","maxSteps":5}`,
			[]string{"压缩后的现场", twoStepPlan},
			func(t *testing.T, ctx *NodeContext) {
				if _, _, err := (&PlanExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("plan Execute 出错：%v", err)
				}
			}},
		{"summarize", loopdao.LoopNodeSummarize, `{"compressMode":"force","maxChars":200}`,
			[]string{"压缩后的观察", "摘要：先改登录接口"},
			func(t *testing.T, ctx *NodeContext) {
				if _, _, err := (&SummarizeExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("summarize Execute 出错：%v", err)
				}
			}},
	}
}

func evalCancelCtx(t *testing.T, c evalCancelCase, cancelled bool) *[]agentsvc.AgentListener {
	t.Helper()
	ctx, _ := compressCtxOf(t, c.nodeType, c.workCfg, c.script, smallBudget())
	seen := captureEvalListener(ctx)
	ch := make(chan struct{})
	if cancelled {
		close(ch) // 等价于用户已点「停止」
	}
	ctx.CancelCh = ch
	ctx.SetLastOutput(longInject())
	c.run(t, ctx)
	if len(*seen) == 0 {
		t.Fatalf("%s 节点一次 eval 会话都没起，取消信号无从谈起（夹具或实现变了）", c.name)
	}
	return seen
}

// TestEvalSessionsSeeRunCancel 用户点「停止」后，这五类节点自建的一次性会话必须看得见取消。
//
// 断言落在「会话拿到的那个监听器」的 Cancelled() 上，因为整条中断链只有这一环在节点侧：
// LoopSession 的三处取消轮询（ModelStep 入口、重试循环、退避等待）都读它。写死 false 时那一次
// HTTP 只能等 provider 返回或客户端超时 —— 面板上的「停止」对判定/规划/摘要形同虚设。
// 引擎侧的收尾（error + CancelCh 已关 → aborted「用户已停止」）不在这里重复验，见 engine_run.go。
func TestEvalSessionsSeeRunCancel(t *testing.T) {
	for _, c := range llmEvalNodes() {
		t.Run(c.name+"-已停止", func(t *testing.T) {
			for i, l := range *evalCancelCtx(t, c, true) {
				if !l.Cancelled() {
					t.Fatalf("%s：第 %d 个 eval 会话的监听器看不到停止信号（CancelCh 已关），「停止」打不断这一次模型调用", c.name, i)
				}
			}
		})
	}
}

// TestEvalSessionsDoNotCancelPrematurely 没点停止时必须恒为 false。
//
// 反向那一格不是凑数：把 select 的 default 写成返回 true（或同类手误），表现是每一次判定/规划调用
// 一开头就被自己掐成「用户已取消」、整类节点跑不动，而上面那条「已停止」用例照样绿。
func TestEvalSessionsDoNotCancelPrematurely(t *testing.T) {
	for _, c := range llmEvalNodes() {
		t.Run(c.name+"-未停止", func(t *testing.T) {
			for i, l := range *evalCancelCtx(t, c, false) {
				if l.Cancelled() {
					t.Fatalf("%s：第 %d 个会话在没人点停止时报了已取消，这一次调用会被凭空掐掉", c.name, i)
				}
			}
		})
	}
}

// TestEvalListenerNilSafeContext 桩/探针路径（无上下文、无取消通道）退化成 NOOP 语义。
func TestEvalListenerNilSafeContext(t *testing.T) {
	if evalListener(nil) != agentsvc.NOOP {
		t.Fatal("ctx 为 nil 时应原样给回 NOOP，而不是构造一个空通道监听器")
	}
	if evalListener(&NodeContext{}).Cancelled() {
		t.Fatal("CancelCh 为 nil（单测/探针路径）时不得报已取消")
	}
	closed := make(chan struct{})
	close(closed)
	if !evalListener(&NodeContext{CancelCh: closed}).Cancelled() {
		t.Fatal("CancelCh 已关闭却读不到取消")
	}
	if l := evalListener(&NodeContext{}); l == nil {
		t.Fatal("监听器不得为 nil：会话侧每次轮询都会直接 panic")
	}
}

// TestCancelOnlyListenerStaysEventSilent 取消信号接上了，事件仍必须一律丢弃。
//
// 另一半的口径：把 eval 会话的 delta / round 帧接到 SSE 总线上，等于让「模型给自己打分」的内部
// 流式输出出现在用户轨迹里 —— 那是要单独裁定的功能改动，不该夹在这次修缺陷里顺手做掉。
func TestCancelOnlyListenerStaysEventSilent(t *testing.T) {
	l := cancelOnlyListener{}
	l.OnEvent(agentsvc.Of(agentsvc.ROUND, "round", 1, "max", 9)) // 不 panic、不外发即通过
	if l.Cancelled() {
		t.Fatal("空通道应读作「未取消」")
	}
}

// TestNoEvalSessionPassesNoopListener 整类闸门：nodes 包里每一处自建 eval 会话都必须接取消信号。
//
// 为什么还要一条静态的：上面两族用例只覆盖这五类**当前**的执行器；将来新增一个自己起 eval 会话的
// 节点类型时，行为用例不会自动长出新的一格，而它会安静地继续传 NOOP ——「停止对它无效」在面板上
// 没有任何表征。这条闸门把「漏接」变成立刻红。
func TestNoEvalSessionPassesNoopListener(t *testing.T) {
	var sites []string
	var wired int
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读不到包目录：%v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatalf("读 %s 失败：%v", e.Name(), err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if !strings.Contains(line, "NewEvalSession(") {
				continue
			}
			sites = append(sites, e.Name()+": "+strings.TrimSpace(line))
			if strings.Contains(line, "evalListener(ctx)") {
				wired++
			}
		}
	}
	if len(sites) < 4 {
		t.Fatalf("只找到 %d 处 NewEvalSession 调用点，少于已知的 4 处（工厂改名或扫描脱节，这条闸门已失明）：%v", len(sites), sites)
	}
	if wired != len(sites) {
		t.Fatalf("%d 处自建 eval 会话里只有 %d 处接了 evalListener(ctx)，剩下的传的是取消信号恒为 false 的监听器（「停止」打不断它那一次模型调用）：\n%s",
			len(sites), wired, strings.Join(sites, "\n"))
	}
}
