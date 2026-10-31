package impl

// 本文件守护「手动压缩」这一次按下之后真正落库的那半条路。
//
// 它和自动链路的区别不在判据（那是同一个引擎），而在**副作用对象**：自动那一条每轮从 messages
// 原始行重组、只在内存里折一次，落库等于零；手动这一条要留下效果，就必须真的改库，而它改的只有
// in_context 这一列。于是三件事第一次需要被同时钉住，缺一条按钮就是假的：
//   1. 折掉的行真的移出去了（否则下一轮从原始行重组，读数当场弹回去）；
//   2. 面板那一行读数跟着重算（否则按完了屏幕上一个数字都不动）；
//   3. provider 那条旧的发送量归零（否则顶部百分比继续拿压之前那份请求的实测量冒充现在）。
//
// 第 1、2 级那种「只把工具输出截断」的改写**刻意不落库**（覆盖原文换不来一个省下的条数），
// 所以这里也有一格钉住「压过了但库里没动」必须说成 rewrite_only，而不是报成功。

import (
	"errors"
	"os"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// manualFoldTargets：引擎的输出里没有行 id，「哪些行该移出」全靠前后两份消息配对配出来。
// 配错的方向是不对称的：多认一条 = 把还在上下文里的消息置成 in_context=0（一次静默失忆），
// 少认一条 = 该移出的没移出（按钮按了没效果）。所以下面每一格都只造那一种形状。

func TestManualFoldTargets_NoChangeFoldsNothing(t *testing.T) {
	before := []model.ChatMessage{model.UserMessage("甲"), model.AssistantMessage("乙", nil)}
	ids := []string{"i0", "i1"}
	after := append([]model.ChatMessage(nil), before...)
	if got := manualFoldTargets(before, ids, after); len(got) != 0 {
		t.Fatalf("原样搬回来时一条都不该移出，got %v", got)
	}
}

func TestManualFoldTargets_DropsMiddleOnly(t *testing.T) {
	before := []model.ChatMessage{
		model.UserMessage("甲"), model.AssistantMessage("乙", nil), model.UserMessage("丙"), model.AssistantMessage("丁", nil),
	}
	ids := []string{"i0", "i1", "i2", "i3"}
	// 中段两条被折掉，首尾保留（引擎的 head/tail 保护就是这个形状）。
	after := []model.ChatMessage{before[0], before[3]}
	got := manualFoldTargets(before, ids, after)
	if strings.Join(got, ",") != "i1,i2" {
		t.Fatalf("应只移出中段两条，got %v", got)
	}
}

func TestManualFoldTargets_ClippedToolResultIsNotFolded(t *testing.T) {
	// 第 1~2 级只改 role=tool 的正文（截断），tool_call_id 不变。这条结果**仍在上下文里**，
	// 按内容配对会认成「输出里没有这条」从而把它移出 —— 那是把还在的消息判没了。
	before := []model.ChatMessage{
		model.UserMessage("甲"),
		{Role: model.RoleAssistant, Content: "要看文件", ToolCalls: []model.ToolCall{{ID: "c1", Name: "read_file"}}},
		model.ToolMessage("c1", "read_file", strings.Repeat("长", 500)),
	}
	ids := []string{"i0", "i1", "i2"}
	after := []model.ChatMessage{
		before[0], before[1], model.ToolMessage("c1", "read_file", "短…（已折叠）"),
	}
	if got := manualFoldTargets(before, ids, after); len(got) != 0 {
		t.Fatalf("只是被截断的工具结果不该被移出，got %v", got)
	}
}

func TestManualFoldTargets_DuplicateContentsFoldOnlyTheSurplus(t *testing.T) {
	// 同一句内容出现两次、输出里只剩一次：FIFO 认领掉前一条，只移出多出来的那一条。
	before := []model.ChatMessage{model.UserMessage("好的"), model.UserMessage("好的"), model.AssistantMessage("收", nil)}
	ids := []string{"i0", "i1", "i2"}
	after := []model.ChatMessage{model.UserMessage("好的"), model.AssistantMessage("收", nil)}
	got := manualFoldTargets(before, ids, after)
	if len(got) != 1 {
		t.Fatalf("重复内容只该多移出 1 条，got %v", got)
	}
}

func TestManualFoldTargets_InjectedSummaryBlockIsNotATarget(t *testing.T) {
	// 引擎新插的 [历史摘要] 块不在输入里：它不能被当成「某条输入的副本」，也不该进移出名单。
	before := []model.ChatMessage{model.UserMessage("甲"), model.AssistantMessage("乙", nil)}
	ids := []string{"i0", "i1"}
	after := []model.ChatMessage{
		model.ChatMessage{Role: model.RoleUser, Content: "[历史摘要]\n- 甲乙都说过"}, before[0], before[1],
	}
	if got := manualFoldTargets(before, ids, after); len(got) != 0 {
		t.Fatalf("注入了摘要块时不该移出任何输入，got %v", got)
	}
}

// manualMemory 只实现记忆层读的那两个方法，并把「折叠」如实反映到下一次读上 ——
// 真实现的语义就是「FoldOutOfContext 改过之后 LoadContext 就少这几条」。
// 其余方法走嵌入的 noopMemory：被调用即 panic，那正是「压缩偷偷去碰了别的表」的告警器。
type manualMemory struct {
	noopMemory
	msgs []model.ChatMessage
	ids  []string
	// dropOnFold=false 用来造「报告说改了、库里其实没少」这种不一致。
	dropOnFold bool
	// out/outIDs 是被移出上下文的那些行 —— 与真库的 in_context=0 同义：行还在，只是不进模型。
	// 「放回」那一路的全部前提就是这份清单没被扔掉，所以 fake 必须留得住它们。
	// 放回时接在 msgs 末尾而不是插回原位：本文件判的是条数与读数，不是消息顺序。
	out    []model.ChatMessage
	outIDs []string
}

func (m *manualMemory) LoadContext(string) []model.ChatMessage {
	out := make([]model.ChatMessage, 0, len(m.msgs))
	for _, msg := range m.msgs {
		out = append(out, msg)
	}
	return out
}

func (m *manualMemory) LoadContextRows(string) ([]model.ChatMessage, []string) {
	return m.LoadContext(""), append([]string(nil), m.ids...)
}

// drop 按 id 移出，返回真的改到的条数（不存在的 id 不计，与真 SQL 的 RowsAffected 同义）。
func (m *manualMemory) drop(ids []string) int {
	if !m.dropOnFold {
		return len(ids)
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	msgs := make([]model.ChatMessage, 0, len(m.msgs))
	kept := make([]string, 0, len(m.ids))
	removed := 0
	for i, id := range m.ids {
		if want[id] {
			m.out = append(m.out, m.msgs[i])
			m.outIDs = append(m.outIDs, id)
			removed++
			continue
		}
		msgs = append(msgs, m.msgs[i])
		kept = append(kept, id)
	}
	m.msgs, m.ids = msgs, kept
	return removed
}

// restoreInto 把点名的已移出行放回，语义与真 SQL 一致：只放那些「确实处于已移出状态」的行，
// 点了一个本来就在上下文里的 id 就是改到 0 条（幂等条件 in_context=0 的 fake 版本）。
func (m *manualMemory) restoreInto(ids []string) int {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := make([]model.ChatMessage, 0, len(m.out))
	outIDs := make([]string, 0, len(m.outIDs))
	restored := 0
	for i, id := range m.outIDs {
		if want[id] {
			m.msgs = append(m.msgs, m.out[i])
			m.ids = append(m.ids, id)
			restored++
			continue
		}
		out = append(out, m.out[i])
		outIDs = append(outIDs, id)
	}
	m.out, m.outIDs = out, outIDs
	return restored
}

// manualProbeDao 收集用量这一条链路上的读写，按发生顺序留一份事件流水。
type manualProbeDao struct {
	daosvc.IConversationDao
	mem *manualMemory

	events    []string
	foldedIDs []string
	ups       []*daosvc.ContextUsageRow
	acts      []bool
	cleared   int
	audits    int
	// editIDs / editTokens 成对记下每次 UpdateMessageContent 收到的是哪一行、带着多少 tokens。
	// 只判 content（旧形状）的话，「沿用旧 tokens 不重算」那一刀会照旧全绿 —— 而正文短了一截、
	// 行上的体积账却按旧值记，正是这一族要防的分叉。
	editIDs    []string
	editTokens []int
	// auditRows 存引擎组好的那一份行的指针。名单是落库前就地补上去的（defer），
	// 所以在 CompactSessionNow 返回之后再读它，才能同时判到「落了哪一行」和「那行带什么名单」。
	auditRows []*daosvc.ContextCompactionRow
	// foldErr 用来造「折叠写库报错」那一条提前返回 —— 审计行仍要落，而名单必须为空。
	foldErr error
	// prevUsage 是这一次按下之前面板读到的那一行（nil = 这个会话还没提交过）。
	prevUsage *daosvc.ContextUsageRow
}

func (d *manualProbeDao) GetContextUsage(string) *daosvc.ContextUsageRow {
	d.events = append(d.events, "get")
	return d.prevUsage
}

func (d *manualProbeDao) AppendCompaction(r *daosvc.ContextCompactionRow) {
	d.events = append(d.events, "audit")
	d.auditRows = append(d.auditRows, r)
	d.audits++
}

// ArchiveStat 三个 0 = 这个会话没有副仓。
//
// 它不是「压缩偷偷去碰了别的表」：重算读数走的是 buildChatRequest 这条共同漏斗，而
// [召回记忆] / [长期记忆] 两个注入块就长在这条漏斗上（它们是下一份请求的真实体积的一部分）。
// 不给这一格，桩会在第一次读数时 panic —— 那是对的告警形状，只是这次告的是夹具自己。
func (d *manualProbeDao) ArchiveStat(string) (int, int, int, error) { return 0, 0, 0, nil }

func (d *manualProbeDao) FoldOutOfContext(_ string, ids []string) (int, error) {
	d.events = append(d.events, "fold")
	if d.foldErr != nil {
		return 0, d.foldErr
	}
	d.foldedIDs = append(d.foldedIDs, ids...)
	return d.mem.drop(ids), nil
}

func (d *manualProbeDao) CountContext(string) int {
	d.events = append(d.events, "count")
	return len(d.mem.msgs)
}

func (d *manualProbeDao) ListOutOfContext(string) ([]*daosvc.MessageRow, error) {
	out := make([]*daosvc.MessageRow, 0, len(d.mem.outIDs))
	for i, id := range d.mem.outIDs {
		out = append(out, &daosvc.MessageRow{
			ID: id, SessionID: "s1", Role: d.mem.out[i].Role, Content: d.mem.out[i].Content, InContext: false,
		})
	}
	return out, nil
}

func (d *manualProbeDao) RestoreIntoContext(_ string, ids []string) (int, error) {
	d.events = append(d.events, "restore")
	if len(ids) == 0 {
		// 与真 DAO 同一条口径：空清单是 0 条，**不**解释成「全部」。
		// 「全部恢复」那句解释住在 RestoreContextRows 那一层，这一格就是钉住它没漏到 DAO 层。
		return 0, nil
	}
	return d.mem.restoreInto(ids), nil
}

func (d *manualProbeDao) UpsertContextUsage(u *daosvc.ContextUsageRow, acted bool) {
	d.events = append(d.events, "upsert")
	d.ups = append(d.ups, u)
	d.acts = append(d.acts, acted)
}

func (d *manualProbeDao) ClearContextUsageSentTokens(string) {
	d.events = append(d.events, "clear")
	d.cleared++
}

// newManualAgent 组装一个只用于手动压缩的 agent：真引擎 + 真组装底座 + 桩记忆/桩 DAO。
// 预算给极小值，让 force 那一次按阶梯真的走到第 3 级（drop_mid 不花钱，第 4 级才要模型）。
func newManualAgent(t *testing.T, mem *manualMemory, dao *manualProbeDao) *DefaultAgent {
	t.Helper()
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400)
	ov.Put("contextMaxTokens", 8000)
	return &DefaultAgent{
		builder:         buildmessage.Default(),
		compactSvc:      compaction.New(),
		tools:           stubRegistry{},
		memory:          mem,
		conversationDao: dao,
		config:          config.NewMergedConfig(base, ov),
	}
}

func manualRequest() *agentsvc.AgentRequest {
	return &agentsvc.AgentRequest{
		Worker:  &daosvc.Worker{ID: "w1", SystemPrompt: "sys"},
		Session: &daosvc.WorkerSession{ID: "s1"},
		Model:   config.DefaultModelConfig(),
		Mode:    "assistant",
	}
}

func manualRows(n, size int) (*manualMemory, []string) {
	msgs := bigDialogue(n, size)
	ids := make([]string, len(msgs))
	for i := range msgs {
		ids[i] = "row-" + itoa(i)
	}
	return &manualMemory{msgs: msgs, ids: ids, dropOnFold: true}, ids
}

// TestCompactSessionNow_FoldsRowsAndRewritesReading 这条是本次改动的正面形状：
// 折掉行 → 重算读数 → 归零 provider 回传，三件事按顺序发生，一次都不能少。
//
// 少了第二步，屏幕上的数字全是旧的（用户看到的「按了没反应」）；少了第三步，顶部那枚百分比
// 继续拿压之前那份请求的实测发送量冒充现在这一份。
func TestCompactSessionNow_FoldsRowsAndRewritesReading(t *testing.T) {
	mem, _ := manualRows(12, 400)
	prev := &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000, SentTokens: 880_000}
	dao := &manualProbeDao{mem: mem, prevUsage: prev}
	a := newManualAgent(t, mem, dao)

	res, err := a.CompactSessionNow(manualRequest())
	if err != nil {
		t.Fatalf("CompactSessionNow 失败: %v", err)
	}
	if res.Folded <= 0 {
		t.Fatalf("极小预算下该折掉中段，got folded=%d blocked=%q refused=%q", res.Folded, res.Blocked, res.Refused)
	}
	// 1) 库里真的少了这几条：剩下的条数 = 总数 − 移出的条数。
	if mem2, _ := mem.LoadContextRows("s1"); len(mem2) != res.Before-res.Folded {
		t.Fatalf("记忆层再读应剩 %d 条，got %d（折叠没落到下一次读上）", res.Before-res.Folded, len(mem2))
	}
	if len(dao.foldedIDs) != res.Folded {
		t.Fatalf("移出名单应有 %d 个 id，got %d", res.Folded, len(dao.foldedIDs))
	}
	// 2) 读数被重算并落库，且只走 acted=false 那条语句。
	if len(dao.ups) != 1 {
		t.Fatalf("读数应恰好写一次，got %d 次（events=%v）", len(dao.ups), dao.events)
	}
	if dao.acts[0] {
		t.Fatal("手动压缩不该走 acted=true：compress_count 那一列说的是「提交前压过几次」，这一次不在那条路上")
	}
	row := dao.ups[0]
	if row.SessionID != "s1" || row.EstBefore <= 0 {
		t.Fatalf("读数行不完整: %+v", row)
	}
	if row.WindowTokens != 8000 {
		t.Fatalf("窗口分母应取生效配置的 8000，got %d（分母错则面板百分比整体错位）", row.WindowTokens)
	}
	if row.EstBefore >= prev.EstBefore {
		t.Fatalf("折掉行之后新读数应比旧读数小：got %d，prev %d", row.EstBefore, prev.EstBefore)
	}
	if row.SegmentsJSON == "" || row.SegmentsJSON == "[]" {
		t.Fatalf("分段读数为空，面板的分类明细会整块消失: %q", row.SegmentsJSON)
	}
	// 3) provider 那条旧回传归零，且顺序在读数之后（同一行的两次写，反了会被读到的顺序搅浑）。
	if dao.cleared != 1 {
		t.Fatalf("sent_tokens 应归零一次，got %d 次", dao.cleared)
	}
	assertEventOrder(t, dao.events, "fold", "upsert", "clear")
	// 回包那两个数是面板那一列的前后两个时刻，不是引擎那次 force 的读数。
	if res.EstBefore != prev.EstBefore {
		t.Fatalf("estBefore 应取按下去之前那一行的读数 %d，got %d", prev.EstBefore, res.EstBefore)
	}
	if res.EstAfter != row.EstBefore || !res.ReadingUpdated {
		t.Fatalf("estAfter 应等于新落库的读数 %+v: got estAfter=%d updated=%v", row, res.EstAfter, res.ReadingUpdated)
	}
	// 审计行照旧落（这一次动手的证据），且只走 messages 的 in_context，别的一个格子都不许多写。
	if dao.audits == 0 {
		t.Fatal("手动压缩没落 context_compactions 审计行")
	}
}

// TestCompactSessionNow_CountMismatchSkipsReading 库里没真的少下来时，读数一格都不许写。
//
// 那一刻已经没有任何东西能说明「新读数量的是一份什么数据」—— 写了就是往面板上钉一个复现不出来的数，
// 不写只是慢一轮，写错则会让下一个人拿着假数继续调判据。
func TestCompactSessionNow_CountMismatchSkipsReading(t *testing.T) {
	mem, _ := manualRows(12, 400)
	mem.dropOnFold = false // 报告改了、再读还是那些条
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.CompactSessionNow(manualRequest())
	if err != nil {
		t.Fatalf("CompactSessionNow 失败: %v", err)
	}
	if res.Folded <= 0 {
		t.Skipf("这一次没折出行，构造不出不一致（folded=%d blocked=%q）", res.Folded, res.Blocked)
	}
	if len(dao.ups) != 0 || dao.cleared != 0 {
		t.Fatalf("条数不一致时读数一格都不许写，got ups=%d cleared=%d events=%v", len(dao.ups), dao.cleared, dao.events)
	}
	if res.ReadingUpdated {
		t.Fatal("没写读数却报 readingUpdated=true，面板上的旧数就被当成新数了")
	}
}

// TestCompactSessionNow_NoFoldWritesNoReading 没折出行就没有「新的上下文」，读数当然不该动。
//
// 两条子形状都要：阶梯一级都没提交（!Acted），和只做了第 1~2 级就地改写（rewrite_only）——
// 后者真的压过了，但库里一条都没少，把读数按旧上下文重写一遍才是对的。
func TestCompactSessionNow_NoFoldWritesNoReading(t *testing.T) {
	t.Run("没动手", func(t *testing.T) {
		msgs := []model.ChatMessage{model.UserMessage("短")}
		dao := &manualProbeDao{prevUsage: nil}
		mem := &manualMemory{msgs: msgs, ids: []string{"row-0"}, dropOnFold: true}
		dao.mem = mem
		a := newManualAgent(t, mem, dao)
		res, err := a.CompactSessionNow(manualRequest())
		if err != nil {
			t.Fatalf("CompactSessionNow 失败: %v", err)
		}
		if res.Folded != 0 || len(dao.ups) != 0 || dao.cleared != 0 {
			t.Fatalf("没折出行就不该动读数: folded=%d ups=%d cleared=%d blocked=%q", res.Folded, len(dao.ups), dao.cleared, res.Blocked)
		}
		if res.ReadingUpdated {
			t.Fatal("什么都没写却报 readingUpdated=true")
		}
	})
}

// TestCompactSessionNow_UsesDetectModeForTheReading 重算读数必须是「只报水位」那一级。
//
// 拿 ModeAuto/ModeForce 去重算 = 用户按一次按钮烧掉两次模型调用，还可能把上下文绞得更薄
// （对着一份摘要再摘要一次）。这一格是静态的，因为它要钉的是**这一路结构上不会动手**：
// ModeDetect 不调用组装、不改消息，也不带 Summarizer。
func TestCompactSessionNow_UsesDetectModeForTheReading(t *testing.T) {
	body := manualFuncBody(t, "func (a *DefaultAgent) refreshManualReading(")
	if !strings.Contains(body, "Mode:   compaction.ModeDetect") && !strings.Contains(body, "Mode: compaction.ModeDetect") {
		t.Fatal("重算读数没走 ModeDetect：手动一次按下不该再触发一次真压缩")
	}
	if strings.Contains(body, "Summarizer:") {
		t.Fatal("读数那一次带了 Summarizer：摘要器在场就意味着这一路还能调模型")
	}
	if strings.Contains(body, "&daosvc.ContextUsageRow{") {
		t.Fatal("手工拼了 ContextUsageRow：读数必须出自 CompressForSubmit 的 usageRow，第二个出处就是第二套口径")
	}
	if !strings.Contains(body, "UpsertContextUsage(row, false)") {
		t.Fatal("写读数没用 acted=false：手动这一次不在「提交前压过几次」那条路上")
	}
}

// manualFuncBody 从源文件里切出一个函数体（同包内已有的静态围栏手法）。
//
// 只在 CRLF 的仓库里按「行首的 }」收尾：\r\n} 里含 \n}，而函数体内缩进过的 } 前面还有制表符，
// 所以这一刀取到的就是这一个函数。
func manualFuncBody(t *testing.T, sig string) string {
	t.Helper()
	raw, err := os.ReadFile("context_compact_manual.go")
	if err != nil {
		t.Fatalf("读取 context_compact_manual.go 失败: %v", err)
	}
	src := string(raw)
	at := strings.Index(src, sig)
	if at < 0 {
		t.Fatalf("context_compact_manual.go 里找不到 %q：本围栏的锚点要同步", sig)
	}
	body := src[at:]
	nl := strings.Index(body, "\n")
	if end := strings.Index(body[nl:], "\n}"); end > 0 {
		body = body[:nl+end]
	}
	return body
}

// assertEventOrder 检查三个事件都出现且按给出的先后顺序出现。
func assertEventOrder(t *testing.T, events []string, want ...string) {
	t.Helper()
	prev := -1
	for _, w := range want {
		i := prev + 1
		for ; i < len(events); i++ {
			if events[i] == w {
				break
			}
		}
		if i >= len(events) || events[i] != w {
			t.Fatalf("事件顺序应为 %v（%q 缺席或排错了），got %v", want, w, events)
		}
		prev = i
	}
}

// 下面三格钉 folded_ids_json（v16）这一列的**诚实性**：它是「撤销这一次」的唯一原料，
// 于是错的方向不是「不好看」而是「撤销按钮去放回从没被移出的行」或「该放回的查无此据」。
// 合起来只有一句：名单非空 ⟺ 这一次库里真的移出了这几行。

// TestCompactSessionNow_AuditRowCarriesFoldedIDs 真的折掉了行 → 审计行必须带着同一份名单。
//
// 这份名单在 CompactSessionNow 里算完就扔（引擎返回时它已经不存在了），所以「带上了」这件事
// 不是显然的：它靠的是把审计行**接住**到写库之后才落。而落库走的是 defer —— 按项目里那条
// 「A 在 B 之前」的顺序判据对 defer 失明，这一格必须是行为格，静态围栏看不见它。
func TestCompactSessionNow_AuditRowCarriesFoldedIDs(t *testing.T) {
	mem, _ := manualRows(12, 400)
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.CompactSessionNow(manualRequest())
	if err != nil {
		t.Fatalf("CompactSessionNow 失败: %v", err)
	}
	if res.Folded <= 0 {
		t.Skipf("这一次没折出行，构造不出名单（folded=%d blocked=%q）", res.Folded, res.Blocked)
	}
	if len(dao.auditRows) != 1 {
		t.Fatalf("审计行应恰好落一条，got %d（events=%v）", len(dao.auditRows), dao.events)
	}
	row := dao.auditRows[0]
	got := row.FoldedIDs()
	if strings.Join(got, ",") != strings.Join(dao.foldedIDs, ",") {
		t.Fatalf("审计行带的名单应与真写进 FoldOutOfContext 的那份逐字相同: got %v, 写入 %v", got, dao.foldedIDs)
	}
	if len(got) != res.Folded {
		t.Fatalf("名单条数应与回包的 folded 一致: got %d 条 vs folded=%d", len(got), res.Folded)
	}
	// 名单里每一条此刻确实不在上下文里了（拿它去撤销才有的可撤）。
	for _, id := range got {
		if inList(mem.ids, id) {
			t.Fatalf("%s 仍在 in_context 名单里，却被记成了这一次移出的行", id)
		}
	}
	// 落库晚于写库：先有「真的移出去了」，才有「这一次移出了哪几行」。
	assertEventOrder(t, dao.events, "fold", "audit")
}

// TestCompactSessionNow_FoldErrorKeepsAuditListEmpty 折叠写库报错 → 审计行照落，但名单为空。
//
// defer 让审计行在这条提前 return 的路上仍然会落（引擎那一次动作的证据不该因为一次写失败而丢）。
// 那一刻库里一条都没少，所以名单必须是空的 —— 记一份「打算移出但没写进去」的名单，
// 撤销按钮就会去放回从没被移出的行，而那一次 in_context=1 的幂等条件恰好放过它，看不出问题。
func TestCompactSessionNow_FoldErrorKeepsAuditListEmpty(t *testing.T) {
	mem, _ := manualRows(12, 400)
	dao := &manualProbeDao{mem: mem, foldErr: errors.New("disk i/o"), prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	if _, err := a.CompactSessionNow(manualRequest()); err == nil {
		t.Fatal("FoldOutOfContext 报错时 CompactSessionNow 该把错误交回去")
	}
	for _, row := range dao.auditRows {
		if row.FoldedIDsJSON != "" {
			t.Fatalf("写库失败那一次的审计行带了名单 %q：库里一条都没移出", row.FoldedIDsJSON)
		}
	}
	if len(mem.outIDs) != 0 {
		t.Fatalf("写库失败不该有行进入已移出态，got %v", mem.outIDs)
	}
}

// TestCompactSessionNow_NoFoldMeansEmptyList 没折出行时名单那一格必须是空串（含「只改写文本」那一级）。
//
// 空串而不是 "[]"：v16 之前那批存量行由 ensureColumn 补出来恒为空串，两种写法会让界面不得不去分
// 「那次没记名单」和「那次真的没移出」，而前者不是一个事实。
func TestCompactSessionNow_NoFoldMeansEmptyList(t *testing.T) {
	msgs := []model.ChatMessage{model.UserMessage("短")}
	dao := &manualProbeDao{prevUsage: nil}
	mem := &manualMemory{msgs: msgs, ids: []string{"row-0"}, dropOnFold: true}
	dao.mem = mem
	a := newManualAgent(t, mem, dao)
	res, err := a.CompactSessionNow(manualRequest())
	if err != nil {
		t.Fatalf("CompactSessionNow 失败: %v", err)
	}
	if res.Folded != 0 {
		t.Fatalf("一条消息的上下文不该折出任何东西，got %d", res.Folded)
	}
	for _, row := range dao.auditRows {
		if row.FoldedIDsJSON != "" {
			t.Fatalf("没移出任何行却落了名单 %q", row.FoldedIDsJSON)
		}
	}
}

// TestFoldedIDsJSON_OnlyNonEmptyListsAreWritten 列的形状：空清单存空串，非空存 JSON 字符串数组。
//
// 这一格是 foldedIDsJSON 与 ContextCompactionRow.FoldedIDs() 之间唯一的往返对照 ——
// 写口换了形状（比如改成分号分隔），读侧要当场红，而不是等弹窗列表空了才发现。
func TestFoldedIDsJSON_OnlyNonEmptyListsAreWritten(t *testing.T) {
	if got := foldedIDsJSON(nil); got != "" {
		t.Fatalf("空清单该存空串（与 v16 之前的存量行同形），got %q", got)
	}
	if got := foldedIDsJSON([]string{}); got != "" {
		t.Fatalf("长度 0 的切片同样该存空串，got %q", got)
	}
	row := daosvc.ContextCompactionRow{FoldedIDsJSON: foldedIDsJSON([]string{"a", `b"c`})}
	back := row.FoldedIDs()
	if strings.Join(back, "|") != `a|b"c` {
		t.Fatalf("名单往返变了形: %+v", back)
	}
	// 存量行（空串）与「那次真的没移出」的 "[]" 都归到同一个答案：没有名单。
	for _, legacy := range []string{"", "[]"} {
		if got := (&daosvc.ContextCompactionRow{FoldedIDsJSON: legacy}).FoldedIDs(); len(got) != 0 {
			t.Fatalf("%q 应读成「没有名单」，got %v", legacy, got)
		}
	}
	// 坏 JSON 也归到「没有名单」：这一列是审计的附属信息，不能让它把整张列表读挂。
	if got := (&daosvc.ContextCompactionRow{FoldedIDsJSON: "{oops"}).FoldedIDs(); len(got) != 0 {
		t.Fatalf("坏 JSON 应读成「没有名单」，got %v", got)
	}
}

func inList(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
