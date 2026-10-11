package impl

// 本文件守护 P1b 的**接线**：提交前压缩必须落在「请求组装完成」与「真的发出去」之间，
// 且它读的那行锚点与响应回写的那行是同一行。
//
// 为什么要单独一份用例：这三条全是时序而不是算术。compaction 包那 9 条用例证明的是
// 「CompressForSubmit 这个入口本身是对的」——入口接错位置（排在 onModelSubmit 之后，
// 或者压根没接）在它们眼里全是绿的。而接线错在面板上的表现正是本轮改造的起因：
// 读数说的是另一份数据。

import (
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// usageProbeDao 只收集「上下文用量」这条链路上的读写，其余方法一旦被调用即 panic——
// 那正是「压缩偷偷去碰了别的表」的告警器（与 recordingCompactDao 同一套做法）。
//
// events 按发生顺序记录，本文件最关键的那条断言就是它的顺序：
// get → （compact 审计）→ upsert → submit → trace → sent。
type usageProbeDao struct {
	daosvc.IConversationDao
	events      []string
	ups         []*daosvc.ContextUsageRow
	acts        []bool
	sents       []int
	traces      int
	roundTraces []*daosvc.RoundTrace
	compactions int
	// preset 下一次 GetContextUsage 的返回值：nil = 该会话还没提交过（首轮无锚点）。
	preset *daosvc.ContextUsageRow
}

func (d *usageProbeDao) GetContextUsage(sessionID string) *daosvc.ContextUsageRow {
	d.events = append(d.events, "get:"+sessionID)
	return d.preset
}

func (d *usageProbeDao) UpsertContextUsage(u *daosvc.ContextUsageRow, acted bool) {
	d.events = append(d.events, "upsert")
	d.ups = append(d.ups, u)
	d.acts = append(d.acts, acted)
}

func (d *usageProbeDao) SetContextUsageSentTokens(sessionID string, tokens int) {
	d.events = append(d.events, "sent:"+sessionID)
	d.sents = append(d.sents, tokens)
}

func (d *usageProbeDao) AppendRoundTrace(t *daosvc.RoundTrace) {
	d.events = append(d.events, "trace")
	d.traces++
	d.roundTraces = append(d.roundTraces, t)
}

func (d *usageProbeDao) AppendCompaction(*daosvc.ContextCompactionRow) {
	d.events = append(d.events, "compact")
	d.compactions++
}

// 副仓的只读口：召回块是「整份请求」的一部分，判据要看见它，所以这条路必然来问一次状态。
// 这里回 (0,0,0) + nil = 副仓是**真的空**（不是取不到），于是 loadArchive 在「一个字没动」
// 那条短路处就返回，不会再要行。错误位必须给 nil：给了就是第 7 轮那条「读失败不许伪装成空档」
// 的反面，本夹具的意图会整个反过来。
func (d *usageProbeDao) ArchiveStat(string) (int, int, int, error) { return 0, 0, 0, nil }
func (d *usageProbeDao) PruneArchiveBefore(string, int) (int, error) {
	return 0, nil
}
func (d *usageProbeDao) ListArchive(string, int) ([]*daosvc.ContextArchiveRow, error) {
	return nil, nil
}
func (d *usageProbeDao) ListArchiveAfter(string, int) ([]*daosvc.ContextArchiveRow, error) {
	return nil, nil
}

// usageChain 只留「用量」这条链上的事件，滤掉 context_compactions 的审计行。
//
// 刻意滤掉：本条用例钉的是**顺序**（读数赶在提交之前），而审计行是否落、由哪条路落，
// 是另一个契约（下面那条带标签的断言 + context_compact_record_test.go）。
// 把两件事钉进同一个字符串断言，任何一件改动都会以「顺序错了」的名义报红，而报红的地方没变。
func (d *usageProbeDao) usageChain() string {
	out := make([]string, 0, len(d.events))
	for _, e := range d.events {
		if e != "compact" {
			out = append(out, e)
		}
	}
	return strings.Join(out, "|")
}

// usageProbeClient 可控的模型桩：PromptTokens 就是 provider 回传的真实提示用量，
// sent_tokens 那一列的唯一来源。
type usageProbeClient struct {
	promptTokens int
	calls        int
}

func (c *usageProbeClient) Kind() string                      { return "mock" }
func (c *usageProbeClient) Model() string                     { return "mock" }
func (c *usageProbeClient) ListModels() (jsonx.Object, error) { return jsonx.NewObject(), nil }
func (c *usageProbeClient) Chat(*model.ChatRequest) (*model.ChatResponse, error) {
	c.calls++
	return c.reply(), nil
}
func (c *usageProbeClient) ChatStream(*model.ChatRequest, spi.StreamListener) (*model.ChatResponse, error) {
	c.calls++
	return c.reply(), nil
}

func (c *usageProbeClient) reply() *model.ChatResponse {
	return &model.ChatResponse{Content: "ok", FinishReason: "stop", PromptTokens: c.promptTokens}
}

// newUsageProbeSession 造一个「DAO 换成用量探针 + 客户端换成可控桩」的真实 LoopSession。
// 预算 / 触发比例 / 窗口三个数一律由 worker 配置显式给死：走的就是线上那条覆盖通道
// （resolveContextConfig → NewMergedConfig），同时不给默认值漂移留余地。
//
// 系统提示给一份非空的：它同时是 s.effSystemPrompt（会话侧交给判据的那份）与请求里
// Messages[0] 那条（提交侧真正发出去的那份）。留空就等于让「同一份系统文本被数两遍」
// 这种错误悄悄通过——两条路各报一个数，而两边都「和自己是自洽的」。
func newUsageProbeSession(t *testing.T, workerCfg string, promptTokens int) (*loopSessionState, *usageProbeDao) {
	t.Helper()
	st, _ := newTestLoopSession(t, config.Create(t.TempDir()), workerCfg)
	sys := strings.Repeat("你是本机的编码助手。", 12) // 120 字：够被计出差别，又不至于把会话侧判据顶过阈值
	st.req.Worker.SystemPrompt = sys
	st.effSystemPrompt = sys
	probe := &usageProbeDao{}
	st.agent.conversationDao = probe
	st.client = &usageProbeClient{promptTokens: promptTokens}
	return st, probe
}

func hasMsgWith(msgs []model.ChatMessage, needle string) bool {
	for _, m := range msgs {
		if strings.Contains(m.Content, needle) {
			return true
		}
	}
	return false
}

func usageEventsOf(d *usageProbeDao, prefix string) int {
	n := 0
	for _, e := range d.events {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

// TestModelStep_WritesUsageRowBeforeSubmit 未越线时也要落读数，而且必须**赶在提交之前**落。
//
// 三条一起看才成立：
//  1. 顺序 get→upsert→submit→trace→sent：画布 model 节点在 onModelSubmit 里落 request_json，
//     用量行必须在那之前写好，否则面板与轨迹读的是两份数据；
//  2. row.est_before 与「此刻真正要发出去的那份请求」的整份估算逐字相等——这就是「同一份数据」的
//     可证形式，比「调用了函数」强得多；
//  3. 没压过时压缩那五列一个都没动（acted=false 由 DAO 兜，这里保证传进去的就是 false + 零值）。
func TestModelStep_WritesUsageRowBeforeSubmit(t *testing.T) {
	st, probe := newUsageProbeSession(t,
		`{"contextTokenBudget":200000,"contextCompactTriggerPercent":0.85,"contextMaxTokens":128000}`, 1234)
	defer st.Close()

	st.messages = append(st.messages, model.UserMessage(strings.Repeat("历", 200)))

	var estAtSubmit, msgsAtSubmit int
	st.onModelSubmit = func(cr *model.ChatRequest) {
		estAtSubmit = buildmessage.EstimateRequestTokens(buildmessage.RequestLoadOf(cr))
		msgsAtSubmit = len(cr.Messages)
		probe.events = append(probe.events, "submit")
	}

	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("ModelStep 失败: %v", err)
	}

	if got, want := probe.usageChain(), "get:s1|upsert|submit|trace|sent:s1"; got != want {
		t.Fatalf("用量读写时序错位（get→upsert→submit→trace→sent）：%s", got)
	}
	if len(probe.ups) != 1 {
		t.Fatalf("一次提交应落一行读数，got %d", len(probe.ups))
	}
	row := probe.ups[0]
	if row.SessionID != "s1" {
		t.Fatalf("行必须挂在本次会话上，got %s", row.SessionID)
	}
	if row.EstBefore != estAtSubmit || estAtSubmit <= 0 {
		t.Fatalf("读数必须描述**实际提交的那份请求**：est_before=%d 提交时整份估算=%d", row.EstBefore, estAtSubmit)
	}
	if row.Threshold != 170000 || row.WindowTokens != 128000 {
		t.Fatalf("阈值/窗口应取当次生效配置（worker 覆盖后），got threshold=%d window=%d", row.Threshold, row.WindowTokens)
	}
	if row.SegmentsJSON == "" || row.SegmentsJSON == "[]" {
		t.Fatalf("分段读数必须随行落库，面板靠它填那几格，got %q", row.SegmentsJSON)
	}
	if !probe.acts[0] {
		// 未压时：压缩那五列留零值（DAO 的 acted=false 分支连列都不碰）。
		if row.LastStage != "" || row.EstAfter != 0 || row.BeforeJSON != "" || row.AfterJSON != "" || row.Truncated {
			t.Fatalf("未压过时压缩那五列必须全为空，got %+v", row)
		}
	} else {
		t.Fatal("夹具预算 200000 不该触发压缩")
	}
	if msgsAtSubmit < 2 {
		t.Fatalf("提交的请求至少要有系统提示 + 用户消息，got %d 条", msgsAtSubmit)
	}
	// 响应侧：真实 promptTokens 逐轮回写（面板顶部的分子 + 下一轮的判据锚点）。
	if len(probe.sents) != 1 || probe.sents[0] != 1234 {
		t.Fatalf("应按 provider 回传写 sent_tokens，got %v", probe.sents)
	}
}

// TestModelStep_SubmitPassActsOnRequestOnly 提交前压缩真的换了发出去的那份请求，
// 而且**只**换请求——会话内存里的那份一个字都不动。
//
// 触发方式刻意用锚点（同一行的 sent_tokens 4000 / est_before 1000）而不是把预算调到极低：
// 会话侧 compactPass 不吃锚点（它压的是内存历史，本来就没有「上次真实发了多少」），
// 于是这一条里越线的只有提交侧。这样「needle 从请求里消失」就只能归因于 submitPass，
// 而不是被上一轮的会话压缩顺手做掉了——否则这条用例证明的是别的东西。
//
// est_after 刻意留成与锚点相等的 4000：这一对必须同轮成对，配错（拿 est_after 当基准）时
// 增量归零 ⇒ 不动手 ⇒ 本条立刻变红，而不是「换个数也能压过去」的假绿。
func TestModelStep_SubmitPassActsOnRequestOnly(t *testing.T) {
	st, probe := newUsageProbeSession(t,
		`{"contextTokenBudget":1000,"contextCompactTriggerPercent":0.85,"contextMaxTokens":128000}`, 4000)
	defer st.Close()
	probe.preset = &daosvc.ContextUsageRow{SessionID: "s1", SentTokens: 4000, EstBefore: 1000, EstAfter: 4000}
	// 替掉「压一遍历史」那一步：本条测的是接线，不是压缩引擎（引擎的用例在 compaction 包）。
	st.agent.compactBuilder = &forcedShrinkBuilder{}

	needle := "needle-" + strings.Repeat("针", 300)
	// 角色交替（而不是连发四条 user）：buildmessage 会把相邻 user 合并，
	// 合并成一条就没法验证「砍掉后半段」这件事了。
	for i := 0; i < 4; i++ {
		st.messages = append(st.messages,
			model.UserMessage("q"+strconv.Itoa(i)),
			model.AssistantMessage("a"+strconv.Itoa(i), nil))
	}
	st.messages = append(st.messages, model.UserMessage(needle))
	memoryBefore := append([]model.ChatMessage{}, st.messages...)

	var submitted []model.ChatMessage
	var captured *model.ChatRequest
	st.onModelSubmit = func(cr *model.ChatRequest) {
		captured = cr
		submitted = append([]model.ChatMessage{}, cr.Messages...)
		probe.events = append(probe.events, "submit")
	}

	if _, err := st.ModelStep(""); err != nil {
		t.Fatalf("ModelStep 失败: %v", err)
	}

	if got, want := probe.usageChain(), "get:s1|upsert|submit|trace|sent:s1"; got != want {
		t.Fatalf("提交侧动手时用量链路仍要按 get→upsert→submit→trace→sent：%s", got)
	}
	if probe.compactions != 0 {
		t.Fatalf("提交侧那次压缩不得再写 context_compactions（证据在 messages_compactions 那一行 + round_traces），got %d 全序列=%s",
			probe.compactions, strings.Join(probe.events, ">"))
	}
	if len(probe.ups) != 1 || !probe.acts[0] {
		t.Fatalf("锚点越线应让提交侧动手并传 acted=true，got acts=%v", probe.acts)
	}
	row := probe.ups[0]
	if row.LastStage != compaction.StageSummarizeAll {
		t.Fatalf("真压过时 last_stage 应为第 4 级，got %q", row.LastStage)
	}
	if row.EstAfter >= row.EstBefore {
		t.Fatalf("动手后 est_after 应低于 est_before：%d→%d", row.EstBefore, row.EstAfter)
	}
	if !strings.Contains(row.BeforeJSON, needle) {
		t.Fatal("before_json 应是**动手前**那份完整请求（含被压掉的原文）")
	}
	if strings.Contains(row.AfterJSON, needle) {
		t.Fatal("after_json 应是动手后那份，不该还有被压掉的原文")
	}
	if row.Truncated {
		t.Fatal("这份小请求不该触发体积闸")
	}
	// 最关键的一格：模型那一端确实收不到被压掉的内容。
	if hasMsgWith(submitted, needle) {
		t.Fatal("onModelSubmit（画布落 request_json 的时点）看到的请求里仍有 needle ⇒ 压缩没换掉发出去的那份")
	}
	if captured != st.lastReq {
		t.Fatal("探针字段 lastReq 应与实际提交的同一份指针")
	}
	// 副作用边界：提交侧只改这一次请求，**不回写会话内存**。
	if !hasMsgWith(st.messages[:len(memoryBefore)], needle) {
		t.Fatal("needle 应仍留在会话内存的历史里（提交前压缩绝不回写 s.messages）")
	}
	for i := range memoryBefore {
		if st.messages[i].Content != memoryBefore[i].Content {
			t.Fatalf("会话内存第 %d 条被提交侧改动了", i)
		}
	}
}

// TestModelStep_AnchorLoopClosesAcrossRounds 一列两用真的闭环：第 1 轮 provider 回传的
// promptTokens 落到 sent_tokens，第 2 轮从**同一行**读回来把水位抬过阈值。
//
// 这条钉的是「读的那行 = 写的那行」：两处分别接错列（响应写进别的表 / 提交读现算配置）时，
// 第 2 轮仍然不会动手。
func TestModelStep_AnchorLoopClosesAcrossRounds(t *testing.T) {
	st, probe := newUsageProbeSession(t,
		`{"contextTokenBudget":1000,"contextCompactTriggerPercent":0.85,"contextMaxTokens":128000}`, 3000)
	defer st.Close()
	st.agent.compactBuilder = &forcedShrinkBuilder{}

	if _, err := st.ModelStep("go"); err != nil {
		t.Fatalf("首轮 ModelStep 失败: %v", err)
	}
	if len(probe.ups) != 1 || probe.acts[0] {
		t.Fatalf("首轮无锚点、纯估算未越线，不该动手，got acts=%v", probe.acts)
	}
	if len(probe.sents) != 1 || probe.sents[0] != 3000 {
		t.Fatalf("首轮应回写真实 promptTokens 3000，got %v", probe.sents)
	}
	first := probe.ups[0]

	// 模拟真实 DAO：把上一轮响应回写的 sent_tokens 与**同一行**的 est_before 一起交给下一轮。
	// est_after 这里保持 0（首轮没压过）：配错基准时 anchorTo 拿不到成对读数 ⇒ 退回纯估算 ⇒
	// 本轮不动手 ⇒ 下面那格「上一轮的真实用量应把水位抬过阈值」变红。
	probe.preset = &daosvc.ContextUsageRow{
		SessionID: "s1", SentTokens: probe.sents[0], EstBefore: first.EstBefore,
	}
	if _, err := st.ModelStep(""); err != nil {
		t.Fatalf("次轮 ModelStep 失败: %v", err)
	}
	if len(probe.ups) != 2 {
		t.Fatalf("每次提交各落一行读数，got %d", len(probe.ups))
	}
	second := probe.ups[1]
	if !probe.acts[1] {
		t.Fatalf("上一轮的真实用量应把本轮水位抬过阈值（anchor=3000、base=%d、纯估算=%d、阈值=850），实际没动手",
			first.EstBefore, second.EstBefore)
	}
	if second.EstBefore >= second.Threshold {
		t.Fatalf("动手时的纯估算仍应低于阈值（越线靠的是锚点，不是估算）：est=%d threshold=%d",
			second.EstBefore, second.Threshold)
	}
	if got := usageEventsOf(probe, "sent:"); got != 2 {
		t.Fatalf("每轮各回写一次，got %d", got)
	}
}
