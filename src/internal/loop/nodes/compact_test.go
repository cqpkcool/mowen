package nodes

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// fakeCompactSession 只实现「被压缩节点调用到什么」所需的最小面：
// 记录 mode/overrides，并回放一份预先备好的报告。
type fakeCompactSession struct {
	gotMode      string
	gotOverrides jsonx.Object
	calls        int
	rep          *agentsvc.CompactReport
}

func (f *fakeCompactSession) ModelStep(string) (*model.ChatResponse, error) { return nil, nil }
func (f *fakeCompactSession) ToolStep([]model.ToolCall) (bool, string, error) {
	return false, "", nil
}
func (f *fakeCompactSession) SessionID() string { return "compact-fake" }
func (f *fakeCompactSession) Close()            {}

func (f *fakeCompactSession) CompactContext(mode string, ov jsonx.Object) *agentsvc.CompactReport {
	f.calls++
	f.gotMode = mode
	f.gotOverrides = ov
	if f.rep != nil {
		return f.rep
	}
	return &agentsvc.CompactReport{Mode: mode}
}

// plainSession 不支持压缩的会话桩（用于验证「底座缺失」时节点显式报错而不是假装成功）。
type plainSession struct{}

func (plainSession) ModelStep(string) (*model.ChatResponse, error) { return nil, nil }
func (plainSession) ToolStep([]model.ToolCall) (bool, string, error) {
	return false, "", nil
}
func (plainSession) SessionID() string { return "plain" }
func (plainSession) Close()            {}

func newCompactCtx(t *testing.T, workConfig string, ls agentsvc.LoopSession) *NodeContext {
	t.Helper()
	lastOut := "上游那份产出"
	inject := ""
	calls := 0
	return &NodeContext{
		Node: &loopdao.LoopNode{ID: "n1", Type: loopdao.LoopNodeCompact, WorkConfigJSON: workConfig},
		NodeRun:      &loopdao.LoopNodeRun{RunID: "run", NodeID: "n1"},
		Run:            &loopdao.LoopRun{ID: "run"},
		LS:             ls,
		Req:            &agentsvc.AgentRequest{},
		LastOutput:     &lastOut,
		Calls:          &calls,
		PendingInject:  &inject,
		NowMs:          func() int64 { return 0 },
		Persist:        false,
	}
}

// TestCompactNode_OverridesWhitelistAndIgnoredKeys 节点只把白名单参数下传给会话，
// 拼错/不支持的键必须**在报告里回显**——否则用户以为旋钮接上了，其实没人读它。
func TestCompactNode_OverridesWhitelistAndIgnoredKeys(t *testing.T) {
	ls := &fakeCompactSession{rep: &agentsvc.CompactReport{
		Mode: agentsvc.CompactModeForce, Acted: true, Reason: "manual",
		EstBefore: 9000, EstAfter: 3000, Budget: 400, Threshold: 340,
		MessagesBefore: 20, MessagesAfter: 6,
	}}
	ctx := newCompactCtx(t, `{"mode":"force","contextTokenBudget":400,"contextCompactTriggerPercent":0.7,`+
		`"contextTokenBudgt":123,"maxChars":800,"contextCharBudget":""}`, ls)

	out, finish, err := (&CompactExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("压缩节点应正常收尾，实际 finish=%s err=%v", finish, err)
	}
	if ls.calls != 1 || ls.gotMode != agentsvc.CompactModeForce {
		t.Fatalf("应以下传 mode=force 调用会话一次，实际 calls=%d mode=%s", ls.calls, ls.gotMode)
	}
	if ls.gotOverrides.Int("contextTokenBudget") != 400 {
		t.Fatalf("白名单参数应下传，实际覆盖=%s", ls.gotOverrides.JSON())
	}
	if !ls.gotOverrides.Has("contextCompactTriggerPercent") {
		t.Fatalf("阈值参数属白名单，应下传，实际覆盖=%s", ls.gotOverrides.JSON())
	}
	// 空串 = 没填：不得下传成 0（那会把预算整体关掉）。
	if ls.gotOverrides.Has("contextCharBudget") {
		t.Fatalf("留空的参数不应下覆盖，实际覆盖=%s", ls.gotOverrides.JSON())
	}
	// 非白名单键：不下传，但要被点名。
	if ls.gotOverrides.Has("contextTokenBudgt") || ls.gotOverrides.Has("maxChars") {
		t.Fatalf("非白名单键不应下传，实际覆盖=%s", ls.gotOverrides.JSON())
	}
	resp := jsonx.ParseObject(ctx.NodeRun.ResponseJSON)
	ignored := resp.Arr("ignoredKeys")
	if ignored.Size() != 2 || !jsonxArrHasStr(ignored, "contextTokenBudgt") || !jsonxArrHasStr(ignored, "maxChars") {
		t.Fatalf("被忽略的键应在报告里逐一点名，实际 ignoredKeys=%s", ignored.JSON())
	}
	if !strings.Contains(out, "已压缩") || !strings.Contains(out, "9000") || !strings.Contains(out, "3000") {
		t.Fatalf("节点产出应给出压缩前后 token，实际 %q", out)
	}
	if !strings.Contains(out, "未识别的参数已忽略") {
		t.Fatalf("节点产出应同时提示被忽略的键，实际 %q", out)
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Fatalf("节点应标记 done，实际 %s", ctx.NodeRun.Status)
	}
}

// TestCompactNode_KeepsContentChannelUntouched 压缩改写的是历史，不是往下游传的那份文本：
// 若节点顺手把「压缩报告」当产出传给下游，下游模型会收到一段运维日志。
func TestCompactNode_KeepsContentChannelUntouched(t *testing.T) {
	ls := &fakeCompactSession{rep: &agentsvc.CompactReport{
		Mode: agentsvc.CompactModeDetect, WouldAct: false, Blocked: agentsvc.CompactBlockedNotDue,
		EstBefore: 1200, Budget: 50000, Threshold: 42500,
	}}
	ctx := newCompactCtx(t, `{"mode":"detect"}`, ls)
	out, finish, _ := (&CompactExecutor{}).Execute(ctx)
	if finish != "passed" {
		t.Fatalf("detect 节点应正常收尾，实际 %s", finish)
	}
	if *ctx.LastOutput != "上游那份产出" {
		t.Fatalf("detect 不得改写内容通道，实际 lastOutput=%q", *ctx.LastOutput)
	}
	if !strings.HasPrefix(out, "检测·") || !strings.Contains(out, "未达压缩条件（not_due）") {
		t.Fatalf("detect 产出应说明未达条件与原因，实际 %q", out)
	}
	if !strings.Contains(out, "水位 2%") {
		t.Fatalf("detect 产出应给出水位百分比（1200/50000），实际 %q", out)
	}
	if ctx.LastOutputVal() != "上游那份产出" {
		t.Fatalf("下游读取的 lastOutput 必须原样，实际 %q", ctx.LastOutputVal())
	}
}

// TestCompactNode_CountsSummaryCalls 摘要器真实烧掉的模型调用必须计入 run 级 calls——
// 否则一个「压缩节点」可以悄悄把模型调用预算花光而无人知晓。
func TestCompactNode_CountsSummaryCalls(t *testing.T) {
	ls := &fakeCompactSession{rep: &agentsvc.CompactReport{
		Mode: agentsvc.CompactModeAuto, Acted: true, Reason: "overBudget",
		EstBefore: 9000, EstAfter: 2000, Budget: 400, Threshold: 340, MessagesBefore: 10, MessagesAfter: 3,
		SummaryCallCount: 2,
	}}
	ctx := newCompactCtx(t, `{}`, ls)
	if _, _, err := (&CompactExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("不应返回 err：%v", err)
	}
	if *ctx.Calls != 2 {
		t.Fatalf("两次摘要调用应计入 run 级 calls，实际 %d", *ctx.Calls)
	}
	// 空 workConfig：mode 回落 auto，且不下传任何覆盖（继承全局/worker 口径）。
	if ls.gotMode != agentsvc.CompactModeAuto || !ls.gotOverrides.IsEmpty() {
		t.Fatalf("空配置应回落 auto 且零覆盖，实际 mode=%s overrides=%s", ls.gotMode, ls.gotOverrides.JSON())
	}
}

// TestCompactNode_UnknownModeFailsLoudly 模式写错时必须把节点判错：
// 静默回落 auto 会让用户以为「强制压缩」生效了，实际什么都没发生。
func TestCompactNode_UnknownModeFailsLoudly(t *testing.T) {
	ls := &fakeCompactSession{}
	ctx := newCompactCtx(t, `{"mode":"sometimes"}`, ls)
	_, finish, _ := (&CompactExecutor{}).Execute(ctx)
	if finish != "error" || ctx.NodeRun.Status != loopdao.LoopStatusError {
		t.Fatalf("未知模式应判错，实际 finish=%s status=%s", finish, ctx.NodeRun.Status)
	}
	if !strings.Contains(ctx.NodeRun.ErrorMsg, "sometimes") || !strings.Contains(ctx.NodeRun.ErrorMsg, "auto / force / detect") {
		t.Fatalf("错误信息应给出非法值与可选值，实际 %q", ctx.NodeRun.ErrorMsg)
	}
	if ls.calls != 0 {
		t.Fatal("非法模式不应触达会话")
	}
}

// TestCompactNode_SessionWithoutCompactionErrors 底座不支持压缩时要显式失败，而不是「passed 但什么都没压」。
func TestCompactNode_SessionWithoutCompactionErrors(t *testing.T) {
	ctx := newCompactCtx(t, `{"mode":"force"}`, plainSession{})
	_, finish, _ := (&CompactExecutor{}).Execute(ctx)
	if finish != "error" || !strings.Contains(ctx.NodeRun.ErrorMsg, "不支持上下文压缩") {
		t.Fatalf("不支持压缩的会话应显式报错，实际 finish=%s err=%q", finish, ctx.NodeRun.ErrorMsg)
	}
}

// TestCompactNode_RegisteredAsCanvasNodeType 新节点类型必须三处齐全（工厂 / 常量 / 中文标签），
// 少一处就会出现「调色板能拖、运行时未知类型」的裂缝。
func TestCompactNode_RegisteredAsCanvasNodeType(t *testing.T) {
	f := NewFactory()
	e, err := f.Get(loopdao.LoopNodeCompact)
	if err != nil || e == nil {
		t.Fatalf("compact 应注册进节点工厂，实际 err=%v", err)
	}
	if e.Type() != loopdao.LoopNodeCompact {
		t.Fatalf("执行器 Type() 应为 %s，实际 %s", loopdao.LoopNodeCompact, e.Type())
	}
}

func jsonxArrHasStr(a jsonx.Array, s string) bool {
	for i := 0; i < a.Size(); i++ {
		if a.Str(i) == s {
			return true
		}
	}
	return false
}
