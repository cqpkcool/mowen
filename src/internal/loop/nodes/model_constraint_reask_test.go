package nodes

// 约束节点「模型没给文本」那一档的用例与桩。
//
// 从 resume_nodes_test.go 拆出来：那一份已经顶到单文件体量围栏（1000 行）的边上，
// 而这一组用例自带一枚会话桩与一句取值助手，硬塞进去只会把围栏顶穿。

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// scriptedEvalSession 按脚本回答的评估会话桩：第 n 次 ModelStep 回 answers[n]。
//
// 只实现 LoopSession 那四个方法——本族用例要证的从来不是模型客户端，
// 而是「拿到这样一份回答之后节点怎么走」。
type scriptedEvalSession struct {
	answers []string
	prompts *[]string
	calls   int
}

func (s *scriptedEvalSession) ModelStep(userText string) (*model.ChatResponse, error) {
	*s.prompts = append(*s.prompts, userText)
	i := s.calls
	s.calls++
	if i < len(s.answers) {
		return &model.ChatResponse{Content: s.answers[i]}, nil
	}
	return &model.ChatResponse{Content: s.answers[len(s.answers)-1]}, nil
}

func (s *scriptedEvalSession) ToolStep([]model.ToolCall) (bool, string, error) {
	return false, "", nil
}

func (s *scriptedEvalSession) SessionID() string { return "session-scripted" }
func (s *scriptedEvalSession) Close()            {}

// TestModelConstraintReasksWhenModelAnswersWithTools 模型只调工具、没给文本时要重问，不要判死。
//
// 真实故障的形状（2026-10-23 那轮跑到第 13 步）：验收判负后回炉到约束节点，
// 模型在这一格调了 read_file、一个字都没吐，节点当场 return fail——
// 面板上只剩「任务失败」四个字，读不出「它只是先去翻了下文件，还能接着答」。
// 重问机制本来就是为「这一轮没谈拢」准备的，少发一次调用就少一次机会。
func TestModelConstraintReasksWhenModelAnswersWithTools(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeModelConstraint, `{}`)
	prompts := make([]string, 0, 2)
	stub := &scriptedEvalSession{answers: []string{"", resumeSampleJSON}, prompts: &prompts}
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return stub, nil
	}

	_, finish, err := (&ModelConstraintExecutor{}).Execute(ctx)
	if err != nil || finish == "error" {
		t.Fatalf("第一次没给文本时应重问而不是判死，实际 finish=%q err=%v msg=%q",
			finish, err, ctx.NodeRun.ErrorMsg)
	}
	if stub.calls != 2 {
		t.Errorf("模型调用次数=%d，期望 2（一次空回答 + 一次重问）", stub.calls)
	}
	if len(prompts) < 2 || !strings.Contains(prompts[1], "不要调用工具") {
		t.Errorf("重问那一轮必须把「这一格不需要工具」说破，实际第二轮提示词开头：%.120q",
			firstOrEmpty(prompts, 1))
	}
}

// TestModelConstraintStillFailsWhenAllAttemptsAreSilent 次次都不给文本才判死，且要说清是「最后一次调了工具」。
func TestModelConstraintStillFailsWhenAllAttemptsAreSilent(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeModelConstraint, `{"maxRepair":0}`)
	stub := &scriptedEvalSession{answers: []string{""}, prompts: new([]string)}
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return stub, nil
	}

	_, finish, err := (&ModelConstraintExecutor{}).Execute(ctx)
	if err != nil || finish != "error" {
		t.Fatalf("唯一的尝试也没给文本时必须判死，实际 finish=%q err=%v", finish, err)
	}
	if stub.calls != 1 {
		t.Errorf("maxRepair=0 时只该问一次，实际 %d 次", stub.calls)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "调用的是工具") {
		t.Errorf("判死该点明「最后一次它调的是工具而不是回答」：%q", ctx.NodeRun.ErrorMsg)
	}
}

func firstOrEmpty(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return ""
}
