package nodes

import (
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// fakeToolLoopSession 测试桩：固定返回预设的 ToolStep 结果。
type fakeToolLoopSession struct {
	stop   bool
	reason string
	err    error
}

func (f *fakeToolLoopSession) ModelStep(userText string) (*model.ChatResponse, error) {
	return nil, nil
}

func (f *fakeToolLoopSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	return f.stop, f.reason, f.err
}

func (f *fakeToolLoopSession) SessionID() string { return "fake-session" }

func (f *fakeToolLoopSession) Close() {}

func newToolTestContext(ls agentsvc.LoopSession, calls []model.ToolCall) *NodeContext {
	output := ""
	lastToolCalls := calls
	var callsCount int
	return &NodeContext{
		Node: &loopdao.LoopNode{},
		NodeRun: &loopdao.LoopNodeRun{
			RunID: "run-test",
		},
		Run: &loopdao.LoopRun{
			ID: "run-test",
		},
		LS:            ls,
		Req:           &agentsvc.AgentRequest{},
		LastOutput:    &output,
		LastToolCalls: &lastToolCalls,
		Calls:         &callsCount,
		NowMs:         func() int64 { return 0 },
		Persist:       false,
	}
}

// TestToolsExecutor_OtherStopReasonsStillStopped 护栏原因保持 stopped/aborted 行为（不被判死为 error）。
func TestToolsExecutor_OtherStopReasonsStillStopped(t *testing.T) {
	for _, reason := range []string{"loop_detected", "stagnation", "cancelled"} {
		ls := &fakeToolLoopSession{stop: true, reason: reason}
		ctx := newToolTestContext(ls, []model.ToolCall{
			{ID: "tc1", Name: "read_file", Arguments: `{"path":"x.txt"}`},
		})
		_, finish, err := (&ToolsExecutor{}).Execute(ctx)
		if err != nil {
			t.Fatalf("reason=%s 不应返回错误，got %v", reason, err)
		}
		if finish != "stopped" {
			t.Fatalf("reason=%s finish 应为 stopped，got %q", reason, finish)
		}
		if ctx.NodeRun.Status != loopdao.LoopStatusAborted {
			t.Fatalf("reason=%s NodeRun.Status 应为 aborted，got %q", reason, ctx.NodeRun.Status)
		}
	}
}

// TestToolsExecutor_Passed 无 stop 时正常 passed。
func TestToolsExecutor_Passed(t *testing.T) {
	ls := &fakeToolLoopSession{stop: false}
	ctx := newToolTestContext(ls, []model.ToolCall{
		{ID: "tc1", Name: "write_file", Arguments: `{"file_path":"a.html"}`},
	})
	out, finish, err := (&ToolsExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("不应返回错误，got %v", err)
	}
	if finish != "passed" {
		t.Fatalf("finish 应为 passed，got %q", finish)
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Fatalf("NodeRun.Status 应为 done，got %q", ctx.NodeRun.Status)
	}
	_ = out
}

// TestToolsExecutor_NoCalls 无工具调用时直接 passed。
func TestToolsExecutor_NoCalls(t *testing.T) {
	ls := &fakeToolLoopSession{}
	ctx := newToolTestContext(ls, nil)
	_, finish, err := (&ToolsExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("不应返回错误，got %v", err)
	}
	if finish != "passed" {
		t.Fatalf("无工具调用时应 passed，got %q", finish)
	}
}
