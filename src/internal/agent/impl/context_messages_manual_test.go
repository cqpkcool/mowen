package impl

// 本文件守护「上下文消息管理」能力（编辑原文 / 新增 / 点名移出 / 彻底删除）。
//
// 与压缩 / 放回那两路共用同一条读数重算漏斗（refreshManualReading），所以这里钉的是这一族
// **独有**的四件事：
//   1. 编辑 / 删除改不到行时（不存在 / 已移出 / 别的会话）必须 Blocked，且**不许重算读数**——
//      重算会把 provider 的 sent_tokens 归零，而这次按下什么都没发生（与 Restore 那条纪律同形）；
//   2. 新增的成功与否不能信 AppendMessage 的静默契约，必须用 CountContext 前后差对账；
//   3. 新增只认 user / assistant / system 三个角色，别的角色在入口就拒绝；
//   4. 真的动到了行就必须换读数，且必须复用同一条漏斗（事件流水里 upsert/clear 各一次）。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// ── manualProbeDao 的三个补桩（编辑 / 硬删 / 追加）。放在本文件而不是 probe 定义处：
// 它们只被这一族测试消费，别让压缩 / 放回的测试读者替它们买单。──

// UpdateMessageContent 按 ids 定位 mem.msgs 里的行改 content，模拟真 DAO 的三重圈定。
func (d *manualProbeDao) UpdateMessageContent(_ string, id, content string, tokens int) (int64, error) {
	d.events = append(d.events, "edit")
	for i := range d.mem.ids {
		if d.mem.ids[i] == id {
			d.mem.msgs[i].Content = content
			d.editIDs = append(d.editIDs, id)
			d.editTokens = append(d.editTokens, tokens)
			return 1, nil
		}
	}
	return 0, nil
}

// DeleteMessagesHard 按 ids 删 mem.msgs 里的行（模拟真 DAO 的批量硬删语义：
// 逐条累计**真删到**的条数，点名了却不在上下文里的跳过不算，与真 DAO 的返回值同口径）。
func (d *manualProbeDao) DeleteMessagesHard(_ string, ids []string) (int, error) {
	d.events = append(d.events, "delete")
	n := 0
	for _, id := range ids {
		for i := range d.mem.ids {
			if d.mem.ids[i] == id {
				d.mem.ids = append(d.mem.ids[:i], d.mem.ids[i+1:]...)
				d.mem.msgs = append(d.mem.msgs[:i], d.mem.msgs[i+1:]...)
				n++
				break
			}
		}
	}
	return n, nil
}

// AppendMessage 追加一条上下文行（模拟真 DAO 的 Insert；父行校验在桩里恒过）。
func (d *manualProbeDao) AppendMessage(m *daosvc.MessageRow) {
	d.events = append(d.events, "append")
	d.mem.msgs = append(d.mem.msgs, model.ChatMessage{Role: m.Role, Content: m.Content})
	d.mem.ids = append(d.mem.ids, m.ID)
}

// ListInContextRows 把 mem 里的行按真 DAO 的那份轻列形状交回来（id + role + content）。
// 「去首尾空白」那一路要自己扫清单，所以它读到的必须与 UpdateMessageContent 改的是同一份 mem。
func (d *manualProbeDao) ListInContextRows(_ string) ([]*daosvc.MessageRow, error) {
	d.events = append(d.events, "list")
	rows := make([]*daosvc.MessageRow, 0, len(d.mem.msgs))
	for i := range d.mem.msgs {
		rows = append(rows, &daosvc.MessageRow{
			ID: d.mem.ids[i], Role: d.mem.msgs[i].Role, Content: d.mem.msgs[i].Content,
		})
	}
	return rows, nil
}

// countEvent 数事件流水里某一类出现了几次：「整表一次重算」这类判据光看顺序看不出来
// （重算 N 次时顺序里每一样都还在），必须按次数比。
func countEvent(events []string, want string) int {
	n := 0
	for _, e := range events {
		if e == want {
			n++
		}
	}
	return n
}

func TestEditContextMessage_EditsAndRewritesReading(t *testing.T) {
	mem, ids := manualRows(6, 200)
	baseN := len(mem.msgs)
	prev := &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000, SentTokens: 880_000}
	dao := &manualProbeDao{mem: mem, prevUsage: prev}
	a := newManualAgent(t, mem, dao)

	res, err := a.EditContextMessage(manualRequest(), ids[2], "改后的正文")
	if err != nil {
		t.Fatalf("EditContextMessage 失败: %v", err)
	}
	if res.Changed != 1 || res.Blocked != "" {
		t.Fatalf("应恰好改到 1 行: got changed=%d blocked=%q", res.Changed, res.Blocked)
	}
	if res.Kept != baseN || len(mem.msgs) != baseN {
		t.Fatalf("编辑不改变条数: got kept=%d 夹具=%d", res.Kept, len(mem.msgs))
	}
	if mem.msgs[2].Content != "改后的正文" {
		t.Fatalf("第 3 行正文应已更新: got %q", mem.msgs[2].Content)
	}
	// 动了上下文组成（tokens 变了）就必须换读数：漏斗走一遍，sent_tokens 归零一次。
	assertEventOrder(t, dao.events, "get", "count", "edit", "upsert", "clear")
	if res.EstBefore != prev.EstBefore || !res.ReadingUpdated {
		t.Fatalf("estBefore 应取按下前的读数、readingUpdated 应为真: got %d/%v", res.EstBefore, res.ReadingUpdated)
	}
}

func TestEditContextMessage_MissDoesNothing(t *testing.T) {
	mem, _ := manualRows(6, 200)
	baseN := len(mem.msgs)
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.EditContextMessage(manualRequest(), "no-such-row", "越界改")
	if err != nil {
		t.Fatalf("EditContextMessage 不该报传输层错: %v", err)
	}
	if res.Changed != 0 || res.Blocked != "row_not_in_context" {
		t.Fatalf("改不到必须如实报: got changed=%d blocked=%q", res.Changed, res.Blocked)
	}
	for _, e := range dao.events {
		if e == "upsert" || e == "clear" {
			t.Fatalf("没改到行不许重算读数，事件流水里出现了 %q", e)
		}
	}
	if len(mem.msgs) != baseN {
		t.Fatalf("夹具不得被误改，got %d 条", len(mem.msgs))
	}
}

func TestAddContextMessage_AddsAndRewritesReading(t *testing.T) {
	mem, _ := manualRows(6, 200)
	baseN := len(mem.msgs)
	prev := &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000, SentTokens: 880_000}
	dao := &manualProbeDao{mem: mem, prevUsage: prev}
	a := newManualAgent(t, mem, dao)

	res, err := a.AddContextMessage(manualRequest(), "system", "注入的补充说明")
	if err != nil {
		t.Fatalf("AddContextMessage 失败: %v", err)
	}
	if res.Changed != 1 || res.Kept != baseN+1 || len(mem.msgs) != baseN+1 {
		t.Fatalf("新增应落 1 行: got changed=%d kept=%d 夹具=%d", res.Changed, res.Kept, len(mem.msgs))
	}
	if mem.msgs[baseN].Role != "system" || mem.msgs[baseN].Content != "注入的补充说明" {
		t.Fatalf("新行角色/正文不符: got %s/%q", mem.msgs[6].Role, mem.msgs[6].Content)
	}
	assertEventOrder(t, dao.events, "get", "count", "append", "count", "upsert", "clear")
	if res.EstBefore != prev.EstBefore || !res.ReadingUpdated {
		t.Fatalf("新增同样改了上下文，读数必须换: got %d/%v", res.EstBefore, res.ReadingUpdated)
	}
}

func TestAddContextMessage_RejectsBadRole(t *testing.T) {
	mem, _ := manualRows(4, 200)
	dao := &manualProbeDao{mem: mem}
	a := newManualAgent(t, mem, dao)

	if _, err := a.AddContextMessage(manualRequest(), "tool", "越权角色"); err == nil {
		t.Fatal("tool 角色必须在入口拒绝（tool 消息只能由工具执行路径产生）")
	}
	for _, e := range dao.events {
		if e == "append" {
			t.Fatal("被拒绝的角色不得落任何行")
		}
	}
}

func TestRemoveContextRows_RemovesAndRewritesReading(t *testing.T) {
	mem, ids := manualRows(8, 200)
	baseN := len(mem.msgs)
	prev := &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000, SentTokens: 880_000}
	dao := &manualProbeDao{mem: mem, prevUsage: prev}
	a := newManualAgent(t, mem, dao)

	res, err := a.RemoveContextRows(manualRequest(), ids[1:3])
	if err != nil {
		t.Fatalf("RemoveContextRows 失败: %v", err)
	}
	if res.Changed != 2 || res.Kept != baseN-2 || len(mem.msgs) != baseN-2 {
		t.Fatalf("点名 2 条应移出 2 条: got changed=%d kept=%d 夹具=%d", res.Changed, res.Kept, len(mem.msgs))
	}
	if len(mem.outIDs) != 2 {
		t.Fatalf("移出的行应进入已移出态（可放回）: got %v", mem.outIDs)
	}
	assertEventOrder(t, dao.events, "get", "count", "fold", "upsert", "clear")
}

func TestRemoveContextRows_MissBlocked(t *testing.T) {
	mem, ids := manualRows(6, 200)
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)
	// 先折掉 ids[0]，再点名它：改不到就是 0，不许把「已移出」数成「又移出一次」
	if _, e := a.RemoveContextRows(manualRequest(), ids[:1]); e != nil {
		t.Fatalf("播种移出失败: %v", e)
	}
	dao.events = nil
	res, err := a.RemoveContextRows(manualRequest(), ids[:1])
	if err != nil {
		t.Fatalf("RemoveContextRows 不该报传输层错: %v", err)
	}
	if res.Changed != 0 || !strings.Contains(res.Blocked, "row_not_in_context") {
		t.Fatalf("重复移出必须 Blocked: got changed=%d blocked=%q", res.Changed, res.Blocked)
	}
	for _, e := range dao.events {
		if e == "upsert" || e == "clear" {
			t.Fatalf("没移出任何行不许重算读数，事件流水里出现了 %q", e)
		}
	}
}

func TestDeleteContextRows_DeletesAndRewritesReading(t *testing.T) {
	mem, ids := manualRows(6, 200)
	baseN := len(mem.msgs)
	// 探针的硬删是原地删除（append(nums[:i], nums[i+1:]...)），与 mem.ids 共享底层数组，
	// 目标 id 必须在删除前捕获，否则第二次点名读到的是挪位后的值。
	target := ids[1]
	prev := &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000, SentTokens: 880_000}
	dao := &manualProbeDao{mem: mem, prevUsage: prev}
	a := newManualAgent(t, mem, dao)

	res, err := a.DeleteContextRows(manualRequest(), []string{target})
	if err != nil {
		t.Fatalf("DeleteContextRows 失败: %v", err)
	}
	if res.Changed != 1 || res.Kept != baseN-1 || len(mem.msgs) != baseN-1 {
		t.Fatalf("硬删应少 1 行: got changed=%d kept=%d 夹具=%d", res.Changed, res.Kept, len(mem.msgs))
	}
	assertEventOrder(t, dao.events, "get", "count", "delete", "upsert", "clear")

	// 重复删同一条：Blocked + 不动读数
	dao.events = nil
	res2, err := a.DeleteContextRows(manualRequest(), []string{target})
	if err != nil {
		t.Fatalf("重复删除不该报传输层错: %v", err)
	}
	if res2.Changed != 0 || res2.Blocked != "row_not_in_context" {
		t.Fatalf("重复删除必须如实报: got changed=%d blocked=%q", res2.Changed, res2.Blocked)
	}
	for _, e := range dao.events {
		if e == "upsert" || e == "clear" {
			t.Fatalf("没删到行不许重算读数，事件流水里出现了 %q", e)
		}
	}
}

// 多选删除：一次点名 3 条，Changed 必须是 3（不是「删到了就算一次」），
// 且读数只换一次 —— 中间不许逐条重算，否则面板会连跳三下。
func TestDeleteContextRows_BatchCountsEveryRowAndRewritesOnce(t *testing.T) {
	mem, ids := manualRows(8, 200)
	baseN := len(mem.msgs)
	// 同一条就地删除的数组别名：目标在动手前全部捕获。
	targets := []string{ids[1], ids[3], ids[5]}
	prev := &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000, SentTokens: 880_000}
	dao := &manualProbeDao{mem: mem, prevUsage: prev}
	a := newManualAgent(t, mem, dao)

	res, err := a.DeleteContextRows(manualRequest(), targets)
	if err != nil {
		t.Fatalf("批量 DeleteContextRows 失败: %v", err)
	}
	if res.Changed != 3 || res.Kept != baseN-3 || len(mem.msgs) != baseN-3 {
		t.Fatalf("点名 3 条应删 3 条: got changed=%d kept=%d 夹具=%d", res.Changed, res.Kept, len(mem.msgs))
	}
	assertEventOrder(t, dao.events, "get", "count", "delete", "upsert", "clear")
	// 读数只换一次：upsert/clear 各只出现一次（不是每次删除各来一遍）
	upserts, clears := 0, 0
	for _, e := range dao.events {
		switch e {
		case "upsert":
			upserts++
		case "clear":
			clears++
		}
	}
	if upserts != 1 || clears != 1 {
		t.Fatalf("批量删除只许换一次读数: upsert=%d clear=%d", upserts, clears)
	}
	if !res.ReadingUpdated || res.EstBefore != prev.EstBefore {
		t.Fatalf("读数必须换且带上按下前的值: got %d/%v", res.EstBefore, res.ReadingUpdated)
	}
}

// 一批里混着「点不到的行」：真删到的条数照实报，不因为有一条点不到就整批 Blocked，
// 也不把点不到的算进 Changed。
func TestDeleteContextRows_PartialMissReportsOnlyDeleted(t *testing.T) {
	mem, ids := manualRows(5, 200)
	baseN := len(mem.msgs)
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.DeleteContextRows(manualRequest(), []string{"no-such-row", ids[2], "also-missing"})
	if err != nil {
		t.Fatalf("部分点不到不该报传输层错: %v", err)
	}
	if res.Changed != 1 || res.Blocked != "" || len(mem.msgs) != baseN-1 {
		t.Fatalf("只应删到 1 条且不 Blocked: got changed=%d blocked=%q 夹具=%d", res.Changed, res.Blocked, len(mem.msgs))
	}
}

// ── 去首尾空白（2026-10-13 用户裁定）：按内容判、不看勾选，一次请求改完整表、读数只换一次 ──

func TestTrimContextMessages_TrimsOnlyTheEndsAndRewritesReadingOnce(t *testing.T) {
	mem, ids := manualRows(3, 40)
	baseN := len(mem.msgs)
	mem.msgs[0].Content = "\n\n  第一段正文  \n"
	mem.msgs[1].Content = "中间 两个 空格 不动"
	mem.msgs[2].Content = "   第三段\t"
	prev := &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000, SentTokens: 880_000}
	dao := &manualProbeDao{mem: mem, prevUsage: prev}
	a := newManualAgent(t, mem, dao)

	res, err := a.TrimContextMessages(manualRequest())
	if err != nil {
		t.Fatalf("TrimContextMessages 失败: %v", err)
	}
	if res.Changed != 2 || res.Blocked != "" {
		t.Fatalf("应恰好去掉 2 行（干净那行不许被点名）: got changed=%d blocked=%q", res.Changed, res.Blocked)
	}
	if mem.msgs[0].Content != "第一段正文" || mem.msgs[2].Content != "第三段" {
		t.Fatalf("首尾空白应已去掉: got %q / %q", mem.msgs[0].Content, mem.msgs[2].Content)
	}
	if mem.msgs[1].Content != "中间 两个 空格 不动" {
		t.Fatalf("正文中间的空白一字都不许动: got %q", mem.msgs[1].Content)
	}
	if res.Kept != baseN || len(mem.msgs) != baseN {
		t.Fatalf("去空白不删行: got kept=%d 夹具=%d", res.Kept, len(mem.msgs))
	}
	// 整表一次重算：两行改动只许走一遍读数漏斗（逐行各换一次会把面板抖成 N 个中间态）。
	assertEventOrder(t, dao.events, "get", "count", "list", "edit", "upsert", "clear")
	if n := countEvent(dao.events, "upsert"); n != 1 {
		t.Fatalf("读数只许重算一次，got upsert=%d events=%v", n, dao.events)
	}
	if n := countEvent(dao.events, "edit"); n != 2 {
		t.Fatalf("干净那行不该被写库，got edit=%d", n)
	}
	// 每一行的 tokens 必须按**去完的**正文重算：沿用行上的旧值，正文短了一截、体积账照旧记，
	// 面板与 messages 那两列就此分叉（这一条是 G4 那一刀活下来之后补的）。
	if len(dao.editIDs) != 2 || dao.editIDs[0] != ids[0] || dao.editIDs[1] != ids[2] {
		t.Fatalf("只许按 seq 升序写这两行，got %v", dao.editIDs)
	}
	want := []int{buildmessage.EstimateTokens("第一段正文"), buildmessage.EstimateTokens("第三段")}
	for i, w := range want {
		if dao.editTokens[i] != w {
			t.Fatalf("第 %d 行的 tokens 要按去完的正文重算: got %d want %d", i, dao.editTokens[i], w)
		}
	}
}

// 整行都是空白的不归这一枚：去空它等于凭空造一条空正文行，而那种行的归宿是「清空空正文」的删除口。
func TestTrimContextMessages_LeavesWhitespaceOnlyRowsForTheDeleteButton(t *testing.T) {
	mem, _ := manualRows(2, 40)
	const blank = "  \t\n "
	mem.msgs[0].Content = blank
	mem.msgs[1].Content = "  有正文  "
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.TrimContextMessages(manualRequest())
	if err != nil {
		t.Fatalf("TrimContextMessages 失败: %v", err)
	}
	if res.Changed != 1 {
		t.Fatalf("只应改到有正文那一行: got changed=%d", res.Changed)
	}
	if mem.msgs[0].Content != blank {
		t.Fatalf("全空白那行必须原样留下（交给「清空空正文」删），got %q", mem.msgs[0].Content)
	}
	if mem.msgs[1].Content != "有正文" {
		t.Fatalf("有正文那行应去掉首尾空白: got %q", mem.msgs[1].Content)
	}
}

func TestTrimContextMessages_NothingToTrimDoesNotRewriteReading(t *testing.T) {
	mem, _ := manualRows(3, 40)
	baseN := len(mem.msgs)
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.TrimContextMessages(manualRequest())
	if err != nil {
		t.Fatalf("TrimContextMessages 不该报传输层错: %v", err)
	}
	if res.Changed != 0 || res.Blocked != "nothing_to_trim" || res.Kept != baseN {
		t.Fatalf("没得去必须如实报: got changed=%d blocked=%q kept=%d", res.Changed, res.Blocked, res.Kept)
	}
	for _, e := range dao.events {
		if e == "upsert" || e == "clear" || e == "edit" {
			t.Fatalf("没改到行不许写库也不许重算读数，事件流水里出现了 %q（events=%v）", e, dao.events)
		}
	}
}
