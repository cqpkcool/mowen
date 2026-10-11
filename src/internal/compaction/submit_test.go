package compaction

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件钉的是「提交前压缩」这一入口的四件事，每一件都是过去某个面板读数自相矛盾的成因：
//   - 判据吃的是**真的会被发出去的那份请求**（系统块只计一次、工具声明必须计）；
//   - 压缩动作换掉的是请求里那份消息，不是别处的副本；
//   - 一行的读数（Σ 分段 == est_before）自洽，且没压时压缩那五列一个字节都不写；
//   - 两份快照有体积上界，且截断是如实标出来的（truncated=1），不是悄悄少存。

// submitCfg 造一份生效上下文配置：预算、触发比例、窗口分母三者都给显式值，
// 免得用例里出现「其实测的是某个默认值」。
func submitCfg(t *testing.T, budget int, percent float64, maxTokens int) config.ConfigService {
	t.Helper()
	patch := jsonx.NewObject().
		Put("contextTokenBudget", budget).
		Put("contextCompactTriggerPercent", percent).
		Put("contextMaxTokens", maxTokens)
	return config.NewMergedConfig(config.NewAiManagementConfig(t.TempDir()), patch)
}

// submitRequest 一份「组装完成、正要发出」的请求：系统提示在前置位（与 buildChatRequest 同形状），
// 后面才是历史。刻意不把 system 拆成另一个字段——请求里它就是 Messages[0]。
func submitRequest(system string, tools jsonx.Array, history ...model.ChatMessage) *model.ChatRequest {
	msgs := make([]model.ChatMessage, 0, len(history)+1)
	msgs = append(msgs, model.SystemMessage(system))
	msgs = append(msgs, history...)
	return &model.ChatRequest{Model: "m", Messages: msgs, Tools: tools}
}

// submitFixture 一次提交前压缩的输入：出口只给计数状态与替身构建器。
//
// SystemPrompt 刻意填一份非空的：调用方（会话侧 passInput）本来就会带系统提示，
// 入口若不清空，Messages[0] 那条系统块就会被数两遍。留空等于把这条覆盖白让过去。
func submitFixture(c config.ConfigService, build ContextBuilder) SubmitInput {
	return SubmitInput{
		Params:       ParamsFromConfig(c),
		WindowTokens: c.ContextMaxTokens(),
		Pass: PassInput{State: NewState(c), Cfg: c, SessionID: "s-submit", Build: build,
			SystemPrompt: strings.Repeat("统", 200)},
	}
}

// bigHistory n 条足够大的历史（CJK 正文，1 token/字，便于手算水位）。
func bigHistory(n, runes int) []model.ChatMessage {
	out := make([]model.ChatMessage, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, model.UserMessage(strings.Repeat("任", runes)))
	}
	return out
}

// decodeSegments 解出一行的分段读数（面板读的就是这一列）。
func decodeSegments(t *testing.T, row *daosvc.ContextUsageRow) []buildmessage.Segment {
	t.Helper()
	var segs []buildmessage.Segment
	if err := json.Unmarshal([]byte(row.SegmentsJSON), &segs); err != nil {
		t.Fatalf("segments_json 必须能直接解析: %v（%q）", err, row.SegmentsJSON)
	}
	return segs
}

// TestCompressForSubmit_ReadsWholeRequestOnce 判据必须数到系统块与工具声明，而且系统块只数一次。
//
// 两个方向都会坏：漏了工具就是截图那 38% 的低估；把 Messages[0] 那条 system 再当 SystemPrompt 传一遍
// 就是同一份文本计两次——水位面板虚高，压缩比实际该压的早好几轮动手。
// 对照物取 RequestLoadOf：它从**已组装好的请求**反推三段，正是「组装前判据」与「组装后复核」的同一口径。
func TestCompressForSubmit_ReadsWholeRequestOnce(t *testing.T) {
	c := submitCfg(t, 100_000, 0.85, 128_000) // 预算宽：这一条只验读数，不验动手
	tools := toolArray(strings.Repeat("t", 12_000))
	req := submitRequest(strings.Repeat("s", 6_000), tools, bigHistory(3, 900)...)
	in := submitFixture(c, nil)
	in.Req = req
	_, row, rep := New().CompressForSubmit(in)

	if want := buildmessage.EstimateRequestTokens(buildmessage.RequestLoadOf(req)); rep.EstBefore != want {
		t.Fatalf("判据读数应等于整份请求的 %d（系统块只计一次），实际 %d", want, rep.EstBefore)
	}
	if rep.Acted {
		t.Fatalf("宽预算下不该动手，实际 reason=%s", rep.Reason)
	}
	segs := decodeSegments(t, row)
	// 恒五段（buildmessage.RequestSegments）：system / tools / messages / user_memory / memory。
	// 后两段本夹具里没有注入块，读数为 0 是对的——它们照样出现在分段里，Σ 自证才始终成立。
	if len(segs) != 5 {
		t.Fatalf("分段读数应为 system/tools/messages/user_memory/memory 五段，实际 %d 段", len(segs))
	}
	sum, byKey := 0, map[string]buildmessage.Segment{}
	for _, s := range segs {
		sum += s.Tokens
		byKey[s.Key] = s
	}
	if sum != row.EstBefore {
		t.Fatalf("Σ segments_json[*].tokens 必须等于 est_before（同一份请求、同一个口径）：%d vs %d", sum, row.EstBefore)
	}
	if byKey[buildmessage.SegmentTools].Tokens == 0 || byKey[buildmessage.SegmentSystem].Tokens == 0 {
		t.Fatalf("工具与系统段必须各有读数，否则就是又退回只数 messages：%+v", segs)
	}
	if row.WindowTokens != 128_000 || row.Threshold != int(100_000*0.85) {
		t.Fatalf("分母与触发线应取当次生效值，got window=%d threshold=%d", row.WindowTokens, row.Threshold)
	}
}

// TestCompressForSubmit_RewritesSubmittedRequest 压过的结果必须落在**将被发出的那份请求**上，
// 且压缩前后的整份请求各存一份 JSON——面板「压缩前/后」两栏读的就是这两列。
func TestCompressForSubmit_RewritesSubmittedRequest(t *testing.T) {
	c := submitCfg(t, 400, 0.85, 128_000) // 阈值 340，夹具 est 远超
	tools := toolArray(strings.Repeat("t", 1_200))
	needle := strings.Repeat("任", 400)
	req := submitRequest("SYS", tools, model.UserMessage(needle), model.UserMessage(needle),
		model.ToolMessage("c1", "read_file", needle))
	kept := []model.ChatMessage{model.SystemMessage("[历史摘要] 三段对话已折叠"), model.UserMessage("最新一轮")}
	in := submitFixture(c, stubBuilder{out: kept, rpt: &buildmessage.Report{Truncated: true, Compacted: 3}})
	in.Req = req
	_, row, rep := New().CompressForSubmit(in)

	if !rep.Acted || rep.Reason != ReasonOverBudget {
		t.Fatalf("应越线并动手，got acted=%v blocked=%s reason=%s", rep.Acted, rep.Blocked, rep.Reason)
	}
	if len(req.Messages) != len(kept) {
		t.Fatalf("请求里的消息应已被换成压缩结果：%d→%d", len(req.Messages), len(kept))
	}
	if row.LastStage != StageSummarizeAll {
		t.Fatalf("P1 引擎只有整段摘要一级，last_stage 应为 %q，实际 %q", StageSummarizeAll, row.LastStage)
	}
	if row.EstAfter >= row.EstBefore {
		t.Fatalf("est_after 必须小于 est_before：%d vs %d", row.EstAfter, row.EstBefore)
	}
	// 两份 JSON 都是**整份请求**（有 model/tools/messages 外壳），不是裸消息数组：
	// 面板展开要能回答「这一次到底发出去了什么」。
	before, after := jsonx.ParseObject(row.BeforeJSON), jsonx.ParseObject(row.AfterJSON)
	if before == nil || after == nil {
		t.Fatalf("两份快照必须是可解析的 JSON 对象：before=%d after=%d 字节", len(row.BeforeJSON), len(row.AfterJSON))
	}
	if !before.Has("tools") || !after.Has("tools") {
		t.Fatal("快照必须含工具声明：只存 messages 就答不了「工具占了多大」")
	}
	// before = 若不动手会发出的那份；after = 真的发出去的那份。反过来或写成同一份，
	// 面板的「压缩前/后」两栏就失去了意义。
	if !strings.Contains(row.BeforeJSON, needle) || strings.Contains(row.AfterJSON, needle) {
		t.Fatalf("before 应含被压掉的正文、after 应是提交的那份：before=%v after=%v",
			strings.Contains(row.BeforeJSON, needle), strings.Contains(row.AfterJSON, needle))
	}
	if !strings.Contains(row.AfterJSON, "历史摘要") {
		t.Fatal("after 应含压缩产物（[历史摘要] 那条）")
	}
	// 分段读数取的是**动手前**那份请求：面板上「系统提示 / 工具 / 对话消息」三格加起来
	// 必须等于同一行显示的水位。取成动手后的那份，三格加起来就对不上顶部那个百分比。
	segs := decodeSegments(t, row)
	sum := 0
	for _, s := range segs {
		sum += s.Tokens
	}
	if sum != row.EstBefore {
		t.Fatalf("动手那一次 Σ segments 仍须等于 est_before：%d vs %d", sum, row.EstBefore)
	}
	if row.Truncated {
		t.Fatal("夹具体量远未触发体积闸，truncated 不应为真")
	}
}

// TestCompressForSubmit_TruncatedFlagCoversBothSnapshots truncated 说的是「这两份里任何一份
// 被体积闸摘要过」，而不是只说压缩前那一份。
//
// 夹具刻意造出「只有 after 被剪」的形状：压缩前是四十条各自不到上限的消息（整份很大但条条不超限，
// 一条都没剪），压缩后是一整块超长摘要。这时只看 before 的剪痕就会如实写下 0，
// 面板于是把一份「已经不是原文」的快照当原文展开对比——这正是这一列存在要防的事。
func TestCompressForSubmit_TruncatedFlagCoversBothSnapshots(t *testing.T) {
	c := submitCfg(t, 400, 0.85, 128_000) // 阈值 340
	// 四十条各 3000 字：条条都在单条上限内，整份却远超阈值。
	msgs := bigHistory(40, 3_000)
	req := submitRequest("SYS", toolArray("工具说明"), msgs...)
	fat := strings.Repeat("摘", 20_000) // 摘要器吐回一整块超上限的文本（比原文更长，但被下面这条闸挡住）
	kept := []model.ChatMessage{model.SystemMessage("[历史摘要] " + fat), model.UserMessage("最新一轮")}
	in := submitFixture(c, stubBuilder{out: kept, rpt: &buildmessage.Report{Truncated: true, Compacted: 40}})
	in.Req = req
	_, row, rep := New().CompressForSubmit(in)
	if !rep.Acted {
		t.Fatalf("夹具应真压一次（摘要虽肥但仍短于原文），got blocked=%s", rep.Blocked)
	}
	if strings.Contains(row.BeforeJSON, "快照已截断") {
		t.Fatal("before 那份条条都在单条上限内，不该被剪")
	}
	if !strings.Contains(row.AfterJSON, "快照已截断") {
		t.Fatal("after 那份的超长摘要必须被剪")
	}
	if !row.Truncated {
		t.Fatal("只要两份里有一份被剪，truncated 就得为 1")
	}
}

// TestCompressForSubmit_NoActionWritesOnlyReadings 没压时那五列一个都不写（裁定 3）。
//
// 三份数据都要空：last_stage / 两份 JSON / est_after。只要有一份「顺手填成 before 的样子」，
// 面板就会把「压根没压」显示成「压了但没省下来」。
func TestCompressForSubmit_NoActionWritesOnlyReadings(t *testing.T) {
	cases := []struct {
		name  string
		build ContextBuilder
		c     config.ConfigService
		want  string
	}{
		{"未达阈值", nil, submitCfg(t, 100_000, 0.85, 128_000), BlockedNotDue},
		{"压完变大回滚", stubBuilder{out: []model.ChatMessage{model.UserMessage(strings.Repeat("肥", 40_000))},
			rpt: &buildmessage.Report{Truncated: true}}, submitCfg(t, 400, 0.85, 128_000), BlockedWouldGrow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := submitRequest("SYS", toolArray(strings.Repeat("t", 1_200)), bigHistory(6, 400)...)
			before := len(req.Messages)
			in := submitFixture(tc.c, tc.build)
			in.Req = req
			_, row, rep := New().CompressForSubmit(in)
			if rep.Acted || rep.Blocked != tc.want {
				t.Fatalf("应报 %s 且不动手，got acted=%v blocked=%s", tc.want, rep.Acted, rep.Blocked)
			}
			if len(req.Messages) != before {
				t.Fatalf("未动手必须原样发出：%d→%d 条", before, len(req.Messages))
			}
			if row.LastStage != "" || row.BeforeJSON != "" || row.AfterJSON != "" || row.EstAfter != 0 {
				t.Fatalf("未压时压缩那五列应全留空，got stage=%q estAfter=%d json=%d/%d 字节",
					row.LastStage, row.EstAfter, len(row.BeforeJSON), len(row.AfterJSON))
			}
			if row.EstBefore == 0 || row.Threshold == 0 || row.SegmentsJSON == "" {
				t.Fatalf("读数每次提交都要有，got est=%d threshold=%d seg=%q", row.EstBefore, row.Threshold, row.SegmentsJSON)
			}
		})
	}
}

// TestCompressForSubmit_AnchorRaisesJudgement 真实锚点参与判据（方案 §2.2）：
// 启发式恒偏低，同一份请求在「上一条 provider 报了 2.2K、当时估 800」之后必须按真实缺口补判据。
//
// 这一条是「面板说 59.9%、判据说不该压」的正面解药：两处用同一个数（同一行的 sent_tokens/est_after）。
// 反过来也要成立——没有锚点（首轮）时绝不能把水位钉在某个绝对值上，否则压过一轮就再不触发。
func TestCompressForSubmit_AnchorRaisesJudgement(t *testing.T) {
	c := submitCfg(t, 1_000, 0.85, 128_000) // 阈值 850
	// 夹具纯估算 ≈ 450（工具 150 + 正文 300）：无锚点不越线。
	fresh := func() *model.ChatRequest {
		return submitRequest("SYS", toolArray(strings.Repeat("t", 600)), model.UserMessage(strings.Repeat("任", 300)))
	}
	plain := submitFixture(c, stubBuilder{out: []model.ChatMessage{model.UserMessage("短")},
		rpt: &buildmessage.Report{Truncated: true}})
	plain.Req = fresh()
	_, _, repPlain := New().CompressForSubmit(plain)
	if repPlain.Acted || repPlain.Blocked != BlockedNotDue {
		t.Fatalf("无锚点时 %d 未越 850，不该动手，got acted=%v blocked=%s est=%d",
			repPlain.EstBefore, repPlain.Acted, repPlain.Blocked, repPlain.EstBefore)
	}

	anchored := submitFixture(c, stubBuilder{out: []model.ChatMessage{model.UserMessage("短")},
		rpt: &buildmessage.Report{Truncated: true}})
	anchored.Req = fresh()
	// 上一条真实提交 3_000 tokens，当时估的是 800 ⇒ 本轮判据补 +2_200，越线。
	anchored.Anchor, anchored.AnchorBase = 3_000, 800
	_, row, repAnchored := New().CompressForSubmit(anchored)
	if !repAnchored.Acted {
		t.Fatalf("锚点应把判据抬到 850 以上并动手，got blocked=%s est=%d", repAnchored.Blocked, repAnchored.EstBefore)
	}
	if repAnchored.EstBefore != repPlain.EstBefore {
		t.Fatalf("落库读数必须是纯估算（锚点只进判据，否则「估算误差」那一格恒为 0）：%d vs %d",
			repAnchored.EstBefore, repPlain.EstBefore)
	}
	if row.EstBefore != repAnchored.EstBefore {
		t.Fatalf("用量行的 est_before 应等于报告的纯估算 %d，实际 %d", repAnchored.EstBefore, row.EstBefore)
	}
}

// TestCompressForSubmit_DetectReportsWithoutTouchingRequest 纯检测零副作用，但读数照写：
// detect 是「只看看水位」的探针，它不该改请求，也不该让面板停在上一次的读数上。
func TestCompressForSubmit_DetectReportsWithoutTouchingRequest(t *testing.T) {
	c := submitCfg(t, 400, 0.85, 128_000)
	req := submitRequest("SYS", toolArray(strings.Repeat("t", 1_200)), bigHistory(6, 400)...)
	before := len(req.Messages)
	buildCalled := 0
	in := submitFixture(c, countingBuilderSpy{n: &buildCalled})
	in.Req = req
	in.Mode = ModeDetect
	_, row, rep := New().CompressForSubmit(in)
	if !rep.WouldAct || rep.Acted {
		t.Fatalf("detect 应报「该压」但永不动手，got wouldAct=%v acted=%v", rep.WouldAct, rep.Acted)
	}
	if buildCalled != 0 {
		t.Fatalf("detect 不应调用压缩引擎，实际 %d 次", buildCalled)
	}
	if len(req.Messages) != before {
		t.Fatalf("detect 之后请求不应改动：%d→%d", before, len(req.Messages))
	}
	if row.EstBefore == 0 || row.Threshold == 0 {
		t.Fatalf("detect 也要写读数，got est=%d threshold=%d", row.EstBefore, row.Threshold)
	}
}

// TestCompressForSubmit_NilRequest 没有请求就没有读数：绝不返回一个半行把面板刷成 0%。
func TestCompressForSubmit_NilRequest(t *testing.T) {
	req, row, rep := New().CompressForSubmit(submitFixture(submitCfg(t, 400, 0.85, 128_000), nil))
	if req != nil || row != nil || rep.Acted {
		t.Fatalf("空请求应三项全空，got req=%v row=%v acted=%v", req, row, rep.Acted)
	}
}

// TestCompressForSubmit_StateAlwaysPresent 调用方没给计数状态时读数仍要有：
// CompactPass 的约定是「nil 就不记账也不执行」，直接透传到提交入口就会写出一整行 0，
// 面板显示「这个会话用了 0%」——比没有这一行更糟，因为它看起来像真值。
func TestCompressForSubmit_StateAlwaysPresent(t *testing.T) {
	c := submitCfg(t, 400, 0.85, 128_000)
	req := submitRequest("SYS", toolArray(strings.Repeat("t", 1_200)), bigHistory(6, 400)...)
	in := SubmitInput{Req: req, Params: ParamsFromConfig(c), Pass: PassInput{Cfg: c, SessionID: "s-nostate"}}
	_, row, _ := New().CompressForSubmit(in)
	if row.EstBefore == 0 || row.SegmentsJSON == "" {
		t.Fatalf("缺状态也必须给出读数，got est=%d seg=%q", row.EstBefore, row.SegmentsJSON)
	}
}

// ---- 体积闸 ----

// TestUsageSnapshot_ClipsEveryOversizedLeaf 快照的截断按**字符串叶子**而不是按消息：
// 一条消息的体积大头可能在工具参数、可能在推理链、也可能在 base64 图片，点名各自的规则
// 必然漏掉第四种，而漏掉的那一种恰好就是撑爆这一行的那一种。
func TestUsageSnapshot_ClipsEveryOversizedLeaf(t *testing.T) {
	body := strings.Repeat("汉", 20_000)
	req := submitRequest("SYS", nil, model.ChatMessage{
		Role:      model.RoleAssistant,
		Content:   body,
		Reasoning: body,
		ToolCalls: []model.ToolCall{{ID: "c1", Type: "function", Name: "w", Arguments: body}},
	})
	// thinking=true 才会把推理链真的发出去（ToAPI 只在 thinking 模式下带 reasoning_content）：
	// 快照的对象是「被提交的那份」，不打开它就没有这一条叶子可剪。
	req.Thinking = true
	s, cut := usageSnapshot(req)
	if !cut {
		t.Fatal("巨型正文/推理链/工具参数都应被截断")
	}
	if len(s) > usageJSONByteCap {
		t.Fatalf("快照必须在上限内：%d > %d", len(s), usageJSONByteCap)
	}
	if strings.Contains(s, body) {
		t.Fatal("原文整块不得留在快照里")
	}
	if got := strings.Count(s, "快照已截断"); got < 3 {
		t.Fatalf("三类叶子都该各自标注截断，got %d 处：%s", got, firstRunes(s, 200))
	}
	if jsonx.ParseObject(s) == nil {
		t.Fatal("截断后的快照仍必须可解析（存进去就能读是审计列的底线）")
	}
}

// TestUsageSnapshot_StaysCappedUnderMassiveHistory 条数把单条上限挤爆时，逐条封顶必须继续折半，
// 折到底还装不下就整段不展开——两条合起来才是一个**真的上界**：
// 否则「每条 8 KiB × 两万条」照样能写出 160 MB 的一行，而它是面板每次刷新都要读的那一行。
func TestUsageSnapshot_StaysCappedUnderMassiveHistory(t *testing.T) {
	msgs := make([]model.ChatMessage, 0, 20_000)
	for i := 0; i < 20_000; i++ {
		msgs = append(msgs, model.UserMessage(strings.Repeat("任", usageEntryCharCap+10)))
	}
	req := submitRequest("SYS", toolArray("工具说明"), msgs...)
	s, cut := usageSnapshot(req)
	if !cut {
		t.Fatal("这份夹具不可能不触发体积闸")
	}
	if len(s) > usageJSONByteCap {
		t.Fatalf("折半/整段不展开必须把快照压进上限：%d > %d", len(s), usageJSONByteCap)
	}
	if !strings.Contains(s, "未展开") {
		t.Fatal("两万条这种量级应走「整段不展开」那条兜底，并如实写出原因")
	}
	if jsonx.ParseObject(s) == nil {
		t.Fatal("兜底形状也必须可解析")
	}
}

// TestUsageSnapshot_KeepsSmallRequestsVerbatim 没超单条上限时一个字节都不许改：
// 快照的价值就在「它就是发出去的那份」。动了一处，面板上的前后对比就成了编故事。
func TestUsageSnapshot_KeepsSmallRequestsVerbatim(t *testing.T) {
	req := submitRequest("SYS", toolArray("工具说明"), model.UserMessage("问题"), model.AssistantMessage("答复", nil))
	s, cut := usageSnapshot(req)
	if cut {
		t.Fatal("小请求不该被截断")
	}
	want := req.ToJSON().JSON()
	if s != want {
		t.Fatalf("未截断的快照应与 ToJSON 逐字相同：\n got %s\nwant %s", firstRunes(s, 160), firstRunes(want, 160))
	}
}

// countingBuilderSpy 只数 BuildContext 被调了几次（detect 的零副作用证明）。
type countingBuilderSpy struct{ n *int }

func (c countingBuilderSpy) BuildContext(buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	*c.n++
	return nil, nil, nil
}
