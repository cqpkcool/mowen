package nodes

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// intentStubSession 测试桩：固定返回 given 作为分类结果，并记录收到的 prompt。
type intentStubSession struct {
	given   string
	gotProm string
	calls   int
}

func (s *intentStubSession) ModelStep(userText string) (*model.ChatResponse, error) {
	s.calls++
	s.gotProm = userText
	return &model.ChatResponse{Content: s.given, FinishReason: "stop"}, nil
}
func (s *intentStubSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	return false, "", nil
}
func (s *intentStubSession) SessionID() string { return "intent-stub" }
func (s *intentStubSession) Close()            {}

// newIntentTestContext 构造意图分流节点上下文；condJSON 是本节点的 branch_cond_json。
func newIntentTestContext(condJSON string, eval func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error)) *NodeContext {
	lastOut := "上游产出：帮我把登录接口的报错修一下"
	var lastJudge *Judgment
	lastTC := []model.ToolCall{}
	calls := 0
	return &NodeContext{
		Node: &loopdao.LoopNode{
			ID: "n_intent", Type: loopdao.LoopNodeIntent,
			BranchCondJSON:   condJSON,
			WorkSystemPrompt: "按用户诉求分类",
		},
		NodeRun:        &loopdao.LoopNodeRun{RunID: "run", NodeID: "n_intent"},
		Run:            &loopdao.LoopRun{ID: "run"},
		Host:           &daosvc.Worker{},
		Req:            &agentsvc.AgentRequest{},
		LastOutput:     &lastOut,
		LastJudge:      &lastJudge,
		LastToolCalls:  &lastTC,
		Calls:          &calls,
		NewEvalSession: eval,
	}
}

func intentCond(rules ...string) string {
	var sb strings.Builder
	sb.WriteString(`{"default":"n_end","rules":[`)
	for i, r := range rules {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"type":"intent","is":%q,"to":"n_%d"}`, r, i)
	}
	sb.WriteString("]}")
	return sb.String()
}

func TestIntentLabels(t *testing.T) {
	got := intentLabels(`{"rules":[{"type":"intent","is":"修复","to":"a"},` +
		`{"type":"intent","is":" 修复 ","to":"b"},{"type":"intent","is":"咨询","to":"c"},` +
		`{"type":"judge","verdict":"pass","is":"不该算","to":"d"},{"type":"intent","is":"","to":"e"}]}`)
	if len(got) != 2 || got[0] != "修复" || got[1] != "咨询" {
		t.Fatalf("intentLabels 期望 [修复 咨询]，实际 %v", got)
	}
	if n := len(intentLabels("")); n != 0 {
		t.Fatalf("空配置应无标签，实际 %d", n)
	}
}

func TestParseIntent(t *testing.T) {
	labels := []string{"修复", "咨询", "bug_fix"}
	cases := []struct{ in, want string }{
		{`{"intent":"修复"}`, "修复"},
		{`前缀噪音 {"intent":" 咨询 "} 后缀噪音`, "咨询"},
		{`{"intent":"BUG_FIX"}`, "bug_fix"}, // 大小写归一
		{`意图：bug_fix（需要改代码）`, "bug_fix"},    // 非 JSON：子串兜底
		{`{"intent":"写诗"}`, ""},             // 标签集外 → 未识别
		{``, ""},
	}
	for _, c := range cases {
		if got := parseIntent(c.in, labels); got != c.want {
			t.Errorf("parseIntent(%q) 期望 %q，实际 %q", c.in, c.want, got)
		}
	}
}

// TestIntentNoRulesPassthrough 未配置任何意图规则：零成本透传，绝不发起 LLM 调用。
func TestIntentNoRulesPassthrough(t *testing.T) {
	ctx := newIntentTestContext(`{"default":"n_end"}`, func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		t.Fatalf("无意图规则时不应创建 eval 会话")
		return nil, nil
	})
	out, finish, err := (&IntentExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("期望 passed/nil，实际 %q/%v", finish, err)
	}
	if out != *ctx.LastOutput {
		t.Fatalf("应原样透传上游产出，实际 %q", out)
	}
	if ctx.LastJudgeVal() != nil {
		t.Fatalf("透传路径不应写 lastJudge，实际 %+v", ctx.LastJudgeVal())
	}
	if *ctx.Calls != 0 {
		t.Fatalf("透传路径不应计入模型调用，实际 %d", *ctx.Calls)
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望节点状态 done，实际 %s", ctx.NodeRun.Status)
	}
}

// TestIntentClassifiesAndRoutes 分类结果只进判定通道：lastJudge.Intent 写入、
// lastOutput 不被改写、模型调用计数 +1、JudgeJSON 记录标签与原始返回。
func TestIntentClassifiesAndRoutes(t *testing.T) {
	stub := &intentStubSession{given: `{"intent":"修复"}`}
	ctx := newIntentTestContext(intentCond("修复", "咨询"),
		func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
			return stub, nil
		})
	upstream := *ctx.LastOutput
	out, finish, err := (&IntentExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("期望 passed/nil，实际 %q/%v", finish, err)
	}
	j := ctx.LastJudgeVal()
	if j == nil || j.Intent != "修复" {
		t.Fatalf("lastJudge.Intent 期望「修复」，实际 %+v", j)
	}
	if !j.Pass {
		t.Fatalf("意图节点判定的 Pass 应恒为 true（路由与通过与否解耦）")
	}
	if out != upstream || *ctx.LastOutput != upstream {
		t.Fatalf("分类结果不得污染内容通道，实际 out=%q last=%q", out, *ctx.LastOutput)
	}
	if *ctx.Calls != 1 {
		t.Fatalf("分类应计入 1 次模型调用，实际 %d", *ctx.Calls)
	}
	if !strings.Contains(stub.gotProm, "修复") || !strings.Contains(stub.gotProm, "咨询") {
		t.Fatalf("prompt 应枚举候选标签，实际 %q", stub.gotProm)
	}
	if !strings.Contains(stub.gotProm, "按用户诉求分类") {
		t.Fatalf("workSystemPrompt 应作为自定义分类口径注入，实际 %q", stub.gotProm)
	}
	var jr struct {
		Intent string `json:"intent"`
		Raw    string `json:"raw"`
	}
	if err := json.Unmarshal([]byte(ctx.NodeRun.JudgeJSON), &jr); err != nil {
		t.Fatalf("JudgeJSON 非法：%v (%s)", err, ctx.NodeRun.JudgeJSON)
	}
	if jr.Intent != "修复" || jr.Raw == "" {
		t.Fatalf("JudgeJSON 期望含 intent+raw，实际 %+v", jr)
	}
}

// TestIntentSourceStripsStartPreview 画布入口紧跟 start 时，分类只看 user 段：
// 整段调试预览里塞着最多 600 字的系统提示词，直接拿去分类会抢走注意力（Router 误路由的主要来源）。
func TestIntentSourceStripsStartPreview(t *testing.T) {
	cases := []struct{ name, last, task, want string }{
		{"start 预览只取 user 段", "[system] 你是一名资深客服……\n[user] 帮我把登录接口的报错修一下", "", "帮我把登录接口的报错修一下"},
		{"user 段是占位时回落任务原文", "[system] 提示词\n[user] (已注入，不重复追加)", "原始任务", "原始任务"},
		{"user 段为空时回落任务原文", "[system] 提示词\n[user]   ", "原始任务", "原始任务"},
		{"非 start 预览原样使用", "上游产出：修一下", "", "上游产出：修一下"},
	}
	for _, c := range cases {
		last := c.last
		var lj *Judgment
		tc := []model.ToolCall{}
		n := 0
		ctx := &NodeContext{
			Node: &loopdao.LoopNode{ID: "i", Type: loopdao.LoopNodeIntent},
			Task: c.task, LastOutput: &last, LastJudge: &lj, LastToolCalls: &tc, Calls: &n,
		}
		if got := intentSource(ctx); got != c.want {
			t.Errorf("%s：期望 %q，实际 %q", c.name, c.want, got)
		}
	}
}

// TestIntentClassifiesTaskNotPreview 分类调用收到的必须是任务原文，系统提示词不进分类 prompt；
// 且内容通道（lastOutput）不被改写——下游流程仍要拿到完整原文。
func TestIntentClassifiesTaskNotPreview(t *testing.T) {
	stub := &intentStubSession{given: `{"intent":"修复"}`}
	ctx := newIntentTestContext(intentCond("修复", "咨询"),
		func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
			return stub, nil
		})
	preview := "[system] 你是一名面向企业客户的资深客服，请遵循以下话术规范……\n[user] 修一下登录接口"
	*ctx.LastOutput = preview
	if _, _, err := (&IntentExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("Execute 出错：%v", err)
	}
	if !strings.Contains(stub.gotProm, "修一下登录接口") {
		t.Fatalf("分类 prompt 应含任务原文，实际 %q", stub.gotProm)
	}
	if strings.Contains(stub.gotProm, "话术规范") {
		t.Fatalf("分类 prompt 不应带上 start 预览里的系统提示词，实际 %q", stub.gotProm)
	}
	if *ctx.LastOutput != preview {
		t.Fatalf("lastOutput 必须保持完整原文供下游流程使用，实际 %q", *ctx.LastOutput)
	}
}

// TestIntentUnknownLabelIsEmpty 分类落在标签集外：Intent 置空，交由引擎走 default 兜底。
func TestIntentUnknownLabelIsEmpty(t *testing.T) {
	stub := &intentStubSession{given: "抱歉，我无法判断"}
	ctx := newIntentTestContext(intentCond("修复", "咨询"),
		func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
			return stub, nil
		})
	if _, _, err := (&IntentExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("Execute 出错：%v", err)
	}
	j := ctx.LastJudgeVal()
	if j == nil || j.Intent != "" {
		t.Fatalf("未识别意图应记空标签，实际 %+v", j)
	}
}
