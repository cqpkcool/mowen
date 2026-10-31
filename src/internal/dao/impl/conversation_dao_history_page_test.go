package impl

// 历史尾页读（ListHistoryTailPage）的取数格。刷新分页整套策略的承重墙都在这一层：
// 前端只认服务端给的 hasOlder 与 olderThan，而这两个数一旦说错，表现分别是
// 「上翻永远拉不完」和「上翻一次就再也没东西了」——两种都不会报错，只能靠用例钉。
//
// 2026-10-18 这一层换过一次口径。原先页边界对齐「整轮」（一个 task 要么全在页内、要么全不在），
// 代价是**一页的行数没有天花板**：一轮的行数由模型轮次决定，实测有「3 轮 7480 行」的会话，
// 一整轮 1321 行，limit 传什么都不管用，刷新仍旧是整段加载（数字与出处见
// docs/chat-history-paging.md 第 4 节）。现在反过来 —— 行数硬封顶、一轮可以被切开，
// 轨迹轮次归属由 handler 侧的时间锚（roundBaseAt）兜住，中切那一格在 handler 那本
// history_page_test 里判。所以这里钉的不再是「一轮是否整段在页内」，而是三条：
// 行数封顶、页区间互不重叠也不遗漏、hasOlder 数得准。

import (
	"strconv"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// seedTurn 复刻生产一轮的行形状：一句 user + 若干 assistant/tool，全部挂同一个 task_id
// （记忆的 persist() 给每条消息都盖 TaskIDFor(session)，一轮 = 一个 task 是生产事实，不是测试假设）。
// 返回这一轮的行数，供用例算页边界。
func seedTurn(t *testing.T, conv *ConversationDao, sid, taskID string, roles []string) int {
	t.Helper()
	for i, role := range roles {
		conv.AppendMessage(&services.MessageRow{
			SessionID: sid, TaskID: taskID, Role: role, Content: taskID + "-" + role + "-" + strconv.Itoa(i),
		})
	}
	return len(roles)
}

// taskCounts 统计一组行里每个 task 各有多少行（空 task_id 归到 "" 这一键）。
func taskCounts(rows []*services.MessageRow) map[string]int {
	m := map[string]int{}
	for _, r := range rows {
		m[r.TaskID]++
	}
	return m
}

// TestListHistoryTailPageCapsRows 硬天花板本体，含它最反直觉的那一半：页边界**可以**切开一轮。
//
// 夹具故意让 limit=3 落在 t2 中间（t2 三行只进得来最后一行）。旧口径在这里会把 t2 整批补回来
// （页变 5 行、天花板失效）；新口径不许补，切开的另一半留给更旧那一页 —— 两侧合起来不重不漏
// 由下面那本 CursorsCoverSessionOnce 判。
func TestListHistoryTailPageCapsRows(t *testing.T) {
	ds := newConvTestStore(t) // 已含 w-test / s-test(active)
	conv := NewConversationDao(ds)

	seedTurn(t, conv, "s-test", "t1", []string{"user", "assistant", "tool"})
	seedTurn(t, conv, "s-test", "t2", []string{"user", "assistant", "tool"})
	seedTurn(t, conv, "s-test", "t3", []string{"user", "assistant"})

	page, hasOlder, err := conv.ListHistoryTailPage("s-test", 0, 3)
	if err != nil {
		t.Fatalf("尾页读失败: %v", err)
	}
	if len(page) != 3 {
		t.Fatalf("天花板就是 limit：应正好 3 行，实际 %d", len(page))
	}
	if !hasOlder {
		t.Fatal("会话共 8 行、页内 3 行，页外还有 5 行，hasOlder 必须为真")
	}
	got := taskCounts(page)
	if got["t1"] != 0 {
		t.Fatalf("t1 整轮都在页外，不该出现任何一行，实际 %d 行", got["t1"])
	}
	// t2 只有最后一行进得来 —— 这一格正是「不许再整批补回来」的落点。
	if got["t2"] != 1 || got["t3"] != 2 {
		t.Fatalf("页区间不对：t2=%d(应 1，被切开) t3=%d(应 2)", got["t2"], got["t3"])
	}
	// 升序返回：调用方与整段历史同序渲染，前端不再倒一次。
	for i := 1; i < len(page); i++ {
		if page[i-1].Seq >= page[i].Seq {
			t.Fatalf("必须按 seq 升序：%d 在 %d 前面", page[i-1].Seq, page[i].Seq)
		}
	}
	if page[0].Seq != 6 || page[len(page)-1].Seq != 8 {
		t.Fatalf("尾页必须取「最新的 limit 行」，实际页首 seq=%d 页尾 seq=%d", page[0].Seq, page[len(page)-1].Seq)
	}
}

// TestListHistoryTailPageCeilingHoldsForOneGiantTurn 换口径要修的原始故障，单独一格钉死。
//
// 一整轮 40 行、limit=13：旧口径会把这一轮整批补回来（返回 40 行），limit 形同不存在 ——
// 那就是「刷新的还是全部」的机制。新口径必须只给 13 行，且如实报还有更旧的。
func TestListHistoryTailPageCeilingHoldsForOneGiantTurn(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	roles := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		if i == 0 {
			roles = append(roles, "user")
			continue
		}
		roles = append(roles, "assistant")
	}
	seedTurn(t, conv, "s-test", "big", roles)

	page, hasOlder, err := conv.ListHistoryTailPage("s-test", 0, 13)
	if err != nil {
		t.Fatalf("尾页读失败: %v", err)
	}
	if len(page) > 13 {
		t.Fatalf("一轮装不下时也绝不许多给：limit=13 却返回 %d 行（等于没分页）", len(page))
	}
	if !hasOlder {
		t.Fatal("40 行只画 13 行，页外还有 27 行，hasOlder 必须为真")
	}
	if got := taskCounts(page)["big"]; got != 13 {
		t.Fatalf("这一轮被切开后页内应正好 13 行，实际 %d", got)
	}
}

// TestListHistoryTailPageCursorsCoverSessionOnce 逐页翻到底：页区间不重叠、并集等于整段历史。
//
// 这条判的是前端那条循环的命门 —— 游标一旦不前进就会重复前插同一段，一旦跳号就会漏掉整轮。
// 天花板之后它比任何时候都重要：切开一轮是常态，靠的就是「seq 连续切」这一条不重不漏。
func TestListHistoryTailPageCursorsCoverSessionOnce(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	seedTurn(t, conv, "s-test", "t1", []string{"user", "assistant"})
	seedTurn(t, conv, "s-test", "t2", []string{"user", "assistant", "tool"})
	seedTurn(t, conv, "s-test", "t3", []string{"user", "assistant"})
	seedTurn(t, conv, "s-test", "t4", []string{"user", "assistant"})
	all, _, _ := conv.ListHistoryTailPage("s-test", 0, 0) // limit<=0 退化为整段，当基准

	seen := map[int]string{}
	before, pages := 0, 0
	for {
		page, hasOlder, err := conv.ListHistoryTailPage("s-test", before, 2)
		if err != nil {
			t.Fatalf("第 %d 页取数失败: %v", pages+1, err)
		}
		pages++
		if pages > 20 {
			t.Fatalf("翻页没有收敛，游标不前进（before=%d）", before)
		}
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			if prev, dup := seen[r.Seq]; dup {
				t.Fatalf("第 %d 页与更早的页重复取了 seq=%d（%s）—— 前端会前插出重复消息", pages, r.Seq, prev)
			}
			seen[r.Seq] = r.TaskID
		}
		if !hasOlder {
			break
		}
		before = page[0].Seq
	}
	if len(seen) != len(all) {
		t.Fatalf("翻到底共见到 %d 行，整段历史有 %d 行 —— 漏了 %d 行", len(seen), len(all), len(all)-len(seen))
	}
	if pages < 2 {
		t.Fatalf("9 行按 limit=2 至少该翻两页，实际 %d 页：hasOlder 大概第一页就关门了", pages)
	}
}

// TestListHistoryTailPageHasOlderIsExact hasOlder 三个边界值都要数得准，判据与最终行数同口径。
//
// 三条成对才判得出「探针写反」：行数正好等于 limit 必须报没有更旧的（否则每次刷新多撞一次空页），
// 多一整行必须改口报有，而天花板之后**报有就等于真的有** —— 旧口径在这里还有一步「补全之后按
// 最终页首再问一次」，因为补全会把探针那一行接回页里；现在没有补全，那一步连同它的错一起没了。
func TestListHistoryTailPageHasOlderIsExact(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	// 两轮各 2 行 = 4 行：limit=4 必须报「没有更旧的」。
	seedTurn(t, conv, "s-test", "t1", []string{"user", "assistant"})
	seedTurn(t, conv, "s-test", "t2", []string{"user", "assistant"})
	if _, hasOlder, _ := conv.ListHistoryTailPage("s-test", 0, 4); hasOlder {
		t.Fatal("行数正好等于 limit 时不许报 hasOlder：探针取的是 limit+1 行，这里必须数得出来")
	}
	// 再来一整轮（总 6 行）：同一请求必须改口报「有」，且页内正好 4 行。
	seedTurn(t, conv, "s-test", "t3", []string{"user", "assistant"})
	page, hasOlder, _ := conv.ListHistoryTailPage("s-test", 0, 4)
	if !hasOlder {
		t.Fatal("页外还剩 2 行，hasOlder 必须为真")
	}
	if len(page) != 4 {
		t.Fatalf("天花板下页内就该是 4 行，实际 %d", len(page))
	}

	// 反向那半（旧口径在这里会翻供）：页外只剩「半轮」时，探针说有就是有，
	// 不许把那句半轮补回页里再改口说没有 —— 那正是让 limit 失效的那一步。
	conv2 := NewConversationDao(newConvTestStore(t))
	seedTurn(t, conv2, "s-test", "u1", []string{"user", "assistant"})
	seedTurn(t, conv2, "s-test", "u2", []string{"user", "assistant"})
	conv2.AppendMessage(&services.MessageRow{SessionID: "s-test", TaskID: "u3", Role: "user", Content: "半轮"})
	p2, older2, _ := conv2.ListHistoryTailPage("s-test", 0, 4)
	if len(p2) != 4 {
		t.Fatalf("半轮不许补回来，页内应 4 行，实际 %d", len(p2))
	}
	if !older2 {
		t.Fatal("页外还有 seq=1 那一行，hasOlder 必须为真（报假就永远翻不到它）")
	}
	// 上翻一次就该走到它：拿页首当游标再取，剩下的 1 行进来且当场关门。
	last, olderLast, _ := conv2.ListHistoryTailPage("s-test", p2[0].Seq, 4)
	if len(last) != 1 || last[0].Seq != 1 {
		t.Fatalf("第二页必须补齐剩下的 1 行，实际 %d 行", len(last))
	}
	if olderLast {
		t.Fatal("已经翻到会话最旧一行，还报 hasOlder 就是让前端多撞一次空页")
	}
}

// TestListHistoryTailPageRowsWithoutTaskAreNotSkipped 不属于任何一轮（task_id 为空）的行也必须翻到。
//
// 天花板之后这格的含义变了：过去判的是「整轮补全不许把系统行顺带拉回来」，现在没有补全，
// 判的是「按 seq 连续切页不许跳号」—— notice/error 这类行是聊天区里真实存在的一行，
// 游标一旦跳过它，界面上就永久少一条通知，而且没有任何报错。
func TestListHistoryTailPageRowsWithoutTaskAreNotSkipped(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	conv.AppendMessage(&services.MessageRow{SessionID: "s-test", Role: "notice", Content: "页外的系统行"})
	seedTurn(t, conv, "s-test", "t1", []string{"user", "assistant"})
	seedTurn(t, conv, "s-test", "t2", []string{"user", "assistant"})

	page, hasOlder, _ := conv.ListHistoryTailPage("s-test", 0, 2)
	if len(page) != 2 || taskCounts(page)[""] != 0 {
		t.Fatalf("尾页应是 t2 那一轮 2 行、且不含系统行，实际 %d 行", len(page))
	}
	if !hasOlder {
		t.Fatal("页外还有 t1 整轮和那条系统行，hasOlder 必须为真")
	}
	next, olderNext, _ := conv.ListHistoryTailPage("s-test", page[0].Seq, 2)
	for _, r := range next {
		if r.Role == "notice" {
			t.Fatal("limit=2 时系统行不该出现在第二页里（它是最旧那一行，还没翻到）")
		}
	}
	if !olderNext {
		t.Fatal("第二页页外还留着那条系统行，hasOlder 必须为真（报假就永远翻不到它）")
	}
	// 一路翻到底：那条系统行必须真的被取到一次。游标一旦跳过它，界面上就永久少一条通知，且不报错。
	saw := false
	before := next[0].Seq
	for pages := 2; pages < 10; pages++ {
		rest, older, err := conv.ListHistoryTailPage("s-test", before, 2)
		if err != nil {
			t.Fatalf("第 %d 页取数失败: %v", pages+1, err)
		}
		for _, r := range rest {
			if r.Role == "notice" {
				saw = true
			}
		}
		if len(rest) == 0 || !older {
			break
		}
		before = rest[0].Seq
	}
	if !saw {
		t.Fatalf("一路翻到底仍没取到那条系统行：游标跳过了不属于任何轮的行，聊天区会永久少一条通知")
	}
}

// TestListHistoryTailPageEmptySessionIDScansNothing 空会话 id 直接给空。
// 少了这道闸，SQL 会退化成「session_id='' 且 …」的全表扫，既白读一遍库，
// 又可能把别的会话的行当成这一页画出来。
func TestListHistoryTailPageEmptySessionIDScansNothing(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	seedTurn(t, conv, "s-test", "t1", []string{"user", "assistant"})

	rows, hasOlder, err := conv.ListHistoryTailPage("", 0, 10)
	if err != nil || hasOlder || len(rows) != 0 {
		t.Fatalf("空会话 id 要给空且不再翻页，实际 rows=%d hasOlder=%v err=%v", len(rows), hasOlder, err)
	}
}

// TestLastUserSeqAnchorsNewestQuestion 重连帧那个锚点的取值域：最新一条 user 的 seq / 0 两种。
//
// 判三格：① 有提问时取**最新**那条（不是最早，也不是最后一条消息 —— 在飞那轮的行在它之后）；
// ② 会话里没有 user 行时为 0（调用方据此退回最新一页，不能拿 0 当游标去翻）；
// ③ 空会话 id 时为 0 且不扫表。
func TestLastUserSeqAnchorsNewestQuestion(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	seedTurn(t, conv, "s-test", "t1", []string{"user", "assistant", "tool"})
	seedTurn(t, conv, "s-test", "t2", []string{"user", "assistant"})
	want := 4 // t1 三行占 seq 1~3，t2 的那句提问是 seq 4
	if got := conv.LastUserSeq("s-test"); got != want {
		t.Fatalf("必须锚在最后一条提问上：want=%d got=%d", want, got)
	}

	// 只有助手行的会话（异常形状）：没有提问可锚，给 0 让调用方退回最新一页。
	ds2 := newConvTestStore(t)
	conv2 := NewConversationDao(ds2)
	conv2.AppendMessage(&services.MessageRow{SessionID: "s-test", TaskID: "t3", Role: "assistant", Content: "没人问过话"})
	if got := conv2.LastUserSeq("s-test"); got != 0 {
		t.Fatalf("会话里没有 user 行时必须给 0，实际 %d", got)
	}
	if got := conv.LastUserSeq(""); got != 0 {
		t.Fatalf("空会话 id 要给 0 且不扫表，实际 %d", got)
	}
}
