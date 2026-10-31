package impl

// 本文件盯的是 function calling 协议里「模型说了什么」与「我们据此做什么」必须同源。
//
// 两条病形状，各对应一组用例：
//  1. 请求侧声明的并行性与执行侧真实的并行性不一致：OpenAI 兼容协议把 parallel_tool_calls 的
//     缺省定成**允许并行**，而本仓执行侧（DefaultAgent.handleToolCalls 那个 for range toolCalls）
//     是逐条串行、每条跑完才回喂一次结果。模型以为这组调用同时在发生，于是把「先看再点」写成
//     同一轮里的两枚调用，实际执行时后一枚看到的是前一枚动作**之前**的画面。
//  2. finish_reason=tool_calls 这一形此前没人读：路由一律看 len(ToolCalls)，于是「声明要调工具、
//     实际一枚没交」在每一层都长得像「答完了」——那一轮直接结束，用户看到的是一句话都不差的假完成。
//
// 为什么都从真实 LoopSession 走：前两格的判据如果只测 model.ChatRequest.ToJSON，漏掉
// buildChatRequest 那一句时照样全绿（失效形状是「判据绿着，请求里从来没有那句话」）。
// 这里驱动的是线上那条会话路径，夹具与产品码共用同一套装配。

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// protoCtxCfg 三个数给死，别让默认值漂移把夹具变成「碰巧没触发压缩」。
const protoCtxCfg = `{"contextTokenBudget":200000,"contextCompactTriggerPercent":0.85,"contextMaxTokens":128000}`

// protoToolSpec 拼一枚 OpenAI tools 数组条目（形状照 BaseTool.Spec，只要名字）。
func protoToolSpec(name string) jsonx.Object {
	fn := jsonx.NewObject().Put("name", name).Put("description", "d").
		Put("parameters", jsonx.NewObject().Put("type", "object"))
	return jsonx.NewObject().Put("type", "function").Put("function", fn)
}

// protoClient 按脚本逐轮回复的模型桩；脚本走完固定正常收尾（不再制造空手而归）。
type protoClient struct {
	replies []*model.ChatResponse
	calls   int
}

func (c *protoClient) Kind() string                      { return "mock" }
func (c *protoClient) Model() string                     { return "mock" }
func (c *protoClient) ListModels() (jsonx.Object, error) { return jsonx.NewObject(), nil }
func (c *protoClient) Chat(*model.ChatRequest) (*model.ChatResponse, error) {
	return c.next(), nil
}
func (c *protoClient) ChatStream(*model.ChatRequest, spi.StreamListener) (*model.ChatResponse, error) {
	return c.next(), nil
}

func (c *protoClient) next() *model.ChatResponse {
	r := c.calls
	c.calls++
	if r < len(c.replies) {
		return c.replies[r]
	}
	return &model.ChatResponse{Content: "ok", FinishReason: "stop"}
}

// noticeSpy 记录会话推给前端的 notice 正文。
//
// 为什么盯 notice 而不是只数消息：提醒是「注入会话 + 展示给用户」同一串（announcedEmptyNudge
// 是唯一出处），只测 s.messages 会漏掉「模型收到了、用户什么也没看见」这一半。
type noticeSpy struct {
	texts []string
}

func (n *noticeSpy) OnEvent(e agentsvc.AgentEvent) {
	if e.Name == agentsvc.NOTICE {
		n.texts = append(n.texts, e.Data.Str("text"))
	}
}
func (n *noticeSpy) Cancelled() bool { return false }

// newProtoSession 造一个可控桩客户端 + 监听器的真实 LoopSession。
// specNames 为空 ⇒ 本轮不向模型声明任何工具。
func newProtoSession(t *testing.T, specNames []string, replies ...*model.ChatResponse) (*loopSessionState, *noticeSpy) {
	t.Helper()
	st, _ := newTestLoopSession(t, config.Create(t.TempDir()), protoCtxCfg)
	st.client = &protoClient{replies: replies}
	st.toolSpecs = jsonx.NewArray()
	for _, n := range specNames {
		st.toolSpecs.Add(protoToolSpec(n))
	}
	spy := &noticeSpy{}
	st.out = spy
	// refreshWorker 只在 workerReloader 非空时重算 toolSpecs；夹具里它是 nil，
	// 所以上面手工挂的那份能活到提交。下面的判据不依赖这个前提（无工具就整条作废）。
	return st, spy
}

// countUserWith 数会话里正文含 needle 的 user 消息。
func countUserWith(msgs []model.ChatMessage, needle string) int {
	n := 0
	for _, m := range msgs {
		if m.Role == model.RoleUser && strings.Contains(m.Content, needle) {
			n++
		}
	}
	return n
}

// 结束原因一律写协议字面量 "tool_calls"，不写 model.FinishToolCalls：夹具与产品码共用同一个
// 常量的话，常量本身写错一个字母（"tool_call"）两边一起错，判据照样自洽——台账 S3 那一格
// 第一轮就是这么活下来的。字面量才钉得住「线上真的发的是这四个字母」。

// nudgeNeedle 提醒正文里那段别处不会出现的话（只用于定位，不断言整串）。
const nudgeNeedle = "没有交出任何一次可执行的工具调用"

// TestModelStep_DeclaresSerialToolExecution 共同漏斗真的置了串行声明那一位。
//
// 这条是「接线围栏」：不测序列化（那是 client/impl 那三格），只测 buildChatRequest 漏一句时
// 请求里到底有没有那句话。
func TestModelStep_DeclaresSerialToolExecution(t *testing.T) {
	st, _ := newProtoSession(t, []string{"desktop_move", "desktop_click"})
	defer st.Close()

	var gotSerial bool
	var gotTools int
	st.onModelSubmit = func(cr *model.ChatRequest) {
		gotSerial = cr.SerialToolExecution
		gotTools = len(cr.Tools)
	}
	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("ModelStep 失败：%v", err)
	}
	if gotTools != 2 {
		t.Fatalf("夹具失效：本轮声明了 %d 枚工具（应为 2），此时本条判不出任何东西", gotTools)
	}
	if !gotSerial {
		t.Error("带工具的请求没声明串行执行：模型会按「允许并行」的缺省一次交多枚调用，而执行侧是逐条跑")
	}
}

// TestModelStep_WithoutTools_LeavesSerialFlagUndeclared 不带工具时这一位必须是零值。
//
// 反面对照：无条件置位时，无工具的普通问答也会带上 parallel_tool_calls，严格的兼容端把
// 它判成无效参数直接 400——那一轮问答根本不是工具调用，却因为这一位整轮死掉。
func TestModelStep_WithoutTools_LeavesSerialFlagUndeclared(t *testing.T) {
	st, _ := newProtoSession(t, nil)
	defer st.Close()

	var gotSerial bool
	var gotTools int
	st.onModelSubmit = func(cr *model.ChatRequest) {
		gotSerial = cr.SerialToolExecution
		gotTools = len(cr.Tools)
	}
	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("ModelStep 失败：%v", err)
	}
	if gotTools != 0 {
		t.Fatalf("夹具失效：本轮本不该声明任何工具，实际 %d 枚", gotTools)
	}
	if gotSerial {
		t.Error("无工具的请求也置了串行声明：严格端会把它当成无效参数判 400")
	}
}

// TestModelStep_NudgesAnnouncedButEmptyToolCalls 「自报调工具、一枚没交」必须补一句并落在正确位置。
//
// 四条一起看才成立：
//  1. 会话里多出一条 user 提醒（模型真的收到，不是只写在日志里）；
//  2. 它排在 assistant **之后**——插在前面会留下「assistant 没被任何工具结果闭合」的断链；
//  3. 同一串也推给了用户（notice）；
//  4. 名录里带的是会话**声明给模型**的那份工具名。
func TestModelStep_NudgesAnnouncedButEmptyToolCalls(t *testing.T) {
	st, spy := newProtoSession(t, []string{"desktop_click"},
		&model.ChatResponse{FinishReason: "tool_calls", Content: "我先调用一下 <invoke name=\"x\"/>"})
	defer st.Close()

	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("ModelStep 失败：%v", err)
	}
	if got := countUserWith(st.messages, nudgeNeedle); got != 1 {
		t.Fatalf("应补进一条 user 提醒，实际 %d 条", got)
	}
	last := st.messages[len(st.messages)-1]
	prev := st.messages[len(st.messages)-2]
	if last.Role != model.RoleUser || prev.Role != model.RoleAssistant {
		t.Fatalf("提醒必须紧跟在 assistant 之后：倒数第二=%s 末位=%s", prev.Role, last.Role)
	}
	if !strings.Contains(last.Content, "desktop_click") {
		t.Errorf("提醒没带上本轮可调用的工具名，模型无从选择： %s", last.Content)
	}
	if len(spy.texts) != 1 || !strings.Contains(spy.texts[0], nudgeNeedle) {
		t.Errorf("提醒没有同时推给用户（notice=%q）", spy.texts)
	}
}

// TestModelStep_NoNudgeWhenCallsAreExecutable 交出可执行调用时一个字都不许多。
//
// 只看结束原因的那一判据在这里必须放过：这一形是正常推进，工具马上就跑。
func TestModelStep_NoNudgeWhenCallsAreExecutable(t *testing.T) {
	st, spy := newProtoSession(t, []string{"desktop_click"},
		&model.ChatResponse{FinishReason: "tool_calls",
			ToolCalls: []model.ToolCall{{ID: "c1", Type: "function", Name: "desktop_click", Arguments: `{"x":1,"y":2}`}}})
	defer st.Close()

	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("ModelStep 失败：%v", err)
	}
	if got := countUserWith(st.messages, nudgeNeedle); got != 0 {
		t.Fatalf("真有可执行调用时不该提醒，实际补了 %d 条", got)
	}
	if len(spy.texts) != 0 {
		t.Fatalf("不该有任何 notice：%q", spy.texts)
	}
}

// TestModelStep_NoNudgeOnNormalStop 正常收尾（正文答完）不许被当成「空手而归」。
//
// 只看「调用为空」的那一判据在这里必须放过：模型答完就停时调用同样为空。
func TestModelStep_NoNudgeOnNormalStop(t *testing.T) {
	st, _ := newProtoSession(t, []string{"desktop_click"},
		&model.ChatResponse{FinishReason: "stop", Content: "已经完成了。"})
	defer st.Close()

	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("ModelStep 失败：%v", err)
	}
	if got := countUserWith(st.messages, nudgeNeedle); got != 0 {
		t.Fatalf("正常收尾不该补提醒，实际 %d 条", got)
	}
}

// TestModelStep_AllCorruptCalls_GetOnlyTheTruncationTip 调用全被摘掉时只发那一条截断提示。
//
// 这一格钉的是 dropped == 0 那道闸：残缺参数被 DropCorruptToolCalls 摘空后，「结束原因说了
// tool_calls 且调用为空」同样成立，不加闸就一轮发两句口径不同的「请重新调用」，模型收到自相矛盾指示。
func TestModelStep_AllCorruptCalls_GetOnlyTheTruncationTip(t *testing.T) {
	st, spy := newProtoSession(t, []string{"write_file"},
		&model.ChatResponse{FinishReason: "tool_calls",
			ToolCalls: []model.ToolCall{{ID: "c1", Type: "function", Name: "write_file",
				Arguments: `{"path":"a.txt","content":"` + strings.Repeat("x", 40)}}})
	defer st.Close()

	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("ModelStep 失败：%v", err)
	}
	if len(spy.texts) != 1 || !strings.Contains(spy.texts[0], "截断") {
		t.Fatalf("应当只有那条截断提示，实际 notice=%q", spy.texts)
	}
	if got := countUserWith(st.messages, nudgeNeedle); got != 0 {
		t.Fatalf("截断提示已负责这一形，不该再补「空手而归」提醒，实际 %d 条", got)
	}
}

// TestModelStep_NudgeBudgetIsTwo 连补有上限，补到底就收手。
//
// 上限存在的理由：后端不支持原生 function calling 时这一形会轮轮出现，无上限就是无限烧轮次。
// 前 4 轮一律空手而归 ⇒ 只有第 1、2 轮各补一条，第 3、4 轮不再补。
func TestModelStep_NudgeBudgetIsTwo(t *testing.T) {
	empty := &model.ChatResponse{FinishReason: "tool_calls"}
	st, _ := newProtoSession(t, []string{"desktop_click"}, empty, empty, empty, empty)
	defer st.Close()

	for i := 0; i < 4; i++ {
		if _, err := st.ModelStep("go"); err != nil {
			t.Fatalf("第 %d 轮 ModelStep 失败：%v", i+1, err)
		}
	}
	if got := countUserWith(st.messages, nudgeNeedle); got != maxAnnouncedEmptyRounds {
		t.Fatalf("提醒条数应封顶在 %d，实际 %d", maxAnnouncedEmptyRounds, got)
	}
}

// TestModelStep_NudgeCounterResetsAfterARealAnswer 预算按「连续」计，不是按「整个会话」计。
//
// 中间那次正常收尾必须把计数清零，否则长任务里第一次抖动就把后面所有轮次的提醒都花光了——
// 失效形状是「会话只补过 2 次就永远不再提醒」，而线上真正需要的是每段抖动各提醒 2 次。
func TestModelStep_NudgeCounterResetsAfterARealAnswer(t *testing.T) {
	empty := &model.ChatResponse{FinishReason: "tool_calls"}
	st, _ := newProtoSession(t, []string{"desktop_click"},
		empty,
		&model.ChatResponse{FinishReason: "stop", Content: "先答一句。"},
		empty, empty)
	defer st.Close()

	for i := 0; i < 4; i++ {
		if _, err := st.ModelStep("go"); err != nil {
			t.Fatalf("第 %d 轮 ModelStep 失败：%v", i+1, err)
		}
	}
	// 第 1 轮补 1 条；第 2 轮清零；第 3、4 轮各补 1 条 ⇒ 共 3 条。
	if got := countUserWith(st.messages, nudgeNeedle); got != 3 {
		t.Fatalf("清零没生效（连补预算被上一段抖动吃掉了？）：期望 3 条，实际 %d 条", got)
	}
}
