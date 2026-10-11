package nodes

import (
	"encoding/json"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/compaction"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// compressCtxOf 与 compressCtx 同一份夹具，只是节点类型可换。
//
// 让评估会话与主会话回到同一个桩：摘要器那一次与节点自己那一次的先后，就是 prompts 的下标先后。
func compressCtxOf(t *testing.T, nodeType, workCfg string, script []string, eff compaction.Effective) (*NodeContext, *compactLS) {
	t.Helper()
	ctx, script0 := injectCtx(nodeType, "n-"+nodeType, workCfg, script, true)
	ls := &compactLS{scriptSession: script0, eff: eff}
	ctx.LS = ls
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return ls, nil
	}
	ctx.SetLastOutput(longInject())
	return ctx, ls
}

// compactionOfNodeRun 读出落进 node_run.response_json 的那份压缩读数（键名与前端 10-timeline-node-tree.js 同源）。
func compactionOfNodeRun(t *testing.T, ctx *NodeContext) map[string]any {
	t.Helper()
	raw := ctx.NodeRun.ResponseJSON
	if strings.TrimSpace(raw) == "" {
		t.Fatal("response_json 是空的：压缩读数压根没落库")
	}
	parsed := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("落库的 response_json 解不开：%v\n%s", err, raw)
	}
	c, ok := parsed["compaction"].(map[string]any)
	if !ok {
		t.Fatalf("response_json 里没有 compaction 小节（节点执行明细那一格会永久空白）：%s", raw)
	}
	return c
}

// TestEvalNodeCompactionWiredForEachLLMNodeType 五类走一次性 eval 会话的节点各钉三件事。
//
// 2026-09-24 裁定把压缩段从 model 专属扩到全部 7 类调 LLM 的节点（model 自己那一路由
// model_compress_entry_test.go 六条守着，e2e 在主会话上、与 model 同形）。这五类压根没有会话历史，
// 唯一能压的是「即将嵌进 prompt 的那份上游流程数据」。三条断言各对一种静默失效：
//   - 口径没交给本节点真正用来调模型的那条会话 → 画布上填的框只对主会话生效，这一次调用照旧按全局跑；
//   - 压完的没进 prompt → 白烧一次摘要调用，那份超限的上游产出仍把节点自己的窗口撑爆；
//   - 读数没落进 node_run → 节点执行明细里那一格永远是「无读数」，用户无从知道配没生效。
//
// validate 单列一条：它复用 JudgeExecutor，差别只在 phase 字符串（记日志时别混成 judge 的调用）。
func TestEvalNodeCompactionWiredForEachLLMNodeType(t *testing.T) {
	cases := []struct {
		name     string
		nodeType string
		workCfg  string
		// script：第一项给摘要器，第二项给本节点那一次真调用。
		script []string
		// keepKey：本节点自己那一次执行早已写进 response_json 的键。压缩读数是**合并**进去的，
		// 覆盖写法会让它整格只剩 compaction —— 详情面板于是从「多一节」变成「少一节」。
		keepKey string
		run     func(t *testing.T, ctx *NodeContext)
	}{
		{
			name: "judge", nodeType: loopdao.LoopNodeJudge,
			workCfg: `{"compressMode":"force","passScore":60}`,
			script:  []string{"压缩后的判定输入", `{"pass":true,"score":90,"issues":[]}`},
			keepKey: "content",
			run: func(t *testing.T, ctx *NodeContext) {
				if _, _, err := (&JudgeExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("judge Execute 出错：%v", err)
				}
			},
		},
		{
			name: "validate", nodeType: loopdao.LoopNodeValidate,
			workCfg: `{"compressMode":"force","passScore":60}`,
			script:  []string{"压缩后的校验输入", `{"pass":true,"score":90,"issues":[]}`},
			keepKey: "content",
			run: func(t *testing.T, ctx *NodeContext) {
				if _, _, err := (&ValidateExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("validate Execute 出错：%v", err)
				}
			},
		},
		{
			name: "intent", nodeType: loopdao.LoopNodeIntent,
			workCfg: `{"compressMode":"force"}`,
			script:  []string{"压缩后的分类输入", `{"intent":"修复"}`},
			keepKey: "content",
			run: func(t *testing.T, ctx *NodeContext) {
				// 意图规则挂在 branchCond 上：没规则的分类节点零成本透传、压根不调模型，压缩段无从验证。
				ctx.Node.BranchCondJSON = intentCond("修复", "咨询")
				if _, _, err := (&IntentExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("intent Execute 出错：%v", err)
				}
			},
		},
		{
			name: "plan", nodeType: loopdao.LoopNodePlan,
			workCfg: `{"compressMode":"force","mode":"generate","maxSteps":5}`,
			script:  []string{"压缩后的现场", twoStepPlan},
			keepKey: "raw",
			run: func(t *testing.T, ctx *NodeContext) {
				if _, _, err := (&PlanExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("plan Execute 出错：%v", err)
				}
			},
		},
		{
			name: "summarize", nodeType: loopdao.LoopNodeSummarize,
			workCfg: `{"compressMode":"force","maxChars":200}`,
			script:  []string{"压缩后的观察", "摘要：先改登录接口"},
			keepKey: "toChars",
			run: func(t *testing.T, ctx *NodeContext) {
				if _, _, err := (&SummarizeExecutor{}).Execute(ctx); err != nil {
					t.Fatalf("summarize Execute 出错：%v", err)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			original := longInject()
			ctx, ls := compressCtxOf(t, c.nodeType, c.workCfg, c.script, smallBudget())
			c.run(t, ctx)

			if ls.given.Mode != compaction.ModeForce {
				t.Fatalf("%s：本节点的压缩口径没交给它用来调模型的那条会话，mode=%q（画布上的框成了摆设）", c.name, ls.given.Mode)
			}
			if len(ls.prompts) != 2 {
				t.Fatalf("%s：期望两次模型调用（摘要器 + 本节点那一次），实际 %d：%q", c.name, len(ls.prompts), ls.prompts)
			}
			if !strings.Contains(ls.prompts[1], c.script[0]) {
				t.Fatalf("%s：那一次调用没收到压缩后的流程数据：%q", c.name, ls.prompts[1])
			}
			if strings.Contains(ls.prompts[1], original) {
				t.Fatalf("%s：仍把整份超限原文送进 prompt（压缩白烧了一次调用）：%q", c.name, ls.prompts[1])
			}

			raw := ctx.NodeRun.ResponseJSON
			if !strings.Contains(raw, "\""+c.keepKey+"\"") {
				t.Fatalf("%s：压缩读数把本节点原有的 %q 键挤掉了（record 必须是合并而不是覆盖）：%s", c.name, c.keepKey, raw)
			}
			tr := compactionOfNodeRun(t, ctx)
			if tr["mode"] != compaction.ModeForce {
				t.Fatalf("%s：落库的压缩读数模式不对，got %v want force", c.name, tr["mode"])
			}
			if _, ok := tr["input"].(map[string]any); !ok {
				t.Fatalf("%s：落库读数里没有 input（那份流程数据的压缩报告）：%v", c.name, tr)
			}
			if len(ls.audits) != 1 {
				t.Fatalf("%s：期望一条 input 压缩审计，实际 %d 条", c.name, len(ls.audits))
			}
		})
	}
}

// TestEvalNodeCompactionDoesNotRewriteDownstreamData 压的只是进 prompt 的那一份，下游仍拿原文。
//
// 这条纪律是 ③ 裁定里最容易顺手破掉的一处：判定类节点的内容通道是 lastOutput，
// 一旦回写压缩稿，下游 model 看到的就是「被摘要过的现场」，而审计行写的是「本节点压了给自己的那份」。
func TestEvalNodeCompactionDoesNotRewriteDownstreamData(t *testing.T) {
	original := longInject()
	ctx, ls := compressCtxOf(t, loopdao.LoopNodeJudge, `{"compressMode":"force","passScore":60}`,
		[]string{"压缩后的判定输入", `{"pass":true,"score":90,"issues":[]}`}, smallBudget())
	if _, _, err := (&JudgeExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("judge Execute 出错：%v", err)
	}
	if len(ls.prompts) != 2 {
		t.Fatalf("期望两次调用，实际 %d", len(ls.prompts))
	}
	if got := ctx.LastOutputVal(); got != original {
		t.Fatalf("判定节点把压缩稿回写进了内容通道，下游拿到的不再是原文：%q", got)
	}
}
