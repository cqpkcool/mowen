package impl

// 本文件守护「把被手动压缩折掉的行放回模型上下文」这一路（in_context 0→1，全仓第一条往回写的路）。
//
// 它和折叠那一路共用同一对判据（同一份读数、同一条重算漏斗），所以这里只钉它**独有**的三件事：
//   1. 「全部恢复」那句解释住在 agent 层 —— 递到 DAO 的必须是一份点过名的清单，DAO 收到空清单仍然是
//      0 条。反过来（把空清单当「全部」往下传）会让一次配对失败的空调用变成整会话批量置回。
//   2. 一条都没改到就不许重算读数 —— 重算会把 provider 那条 sent_tokens 归零，而这次按下什么都没发生，
//      面板顶部的百分比就凭空成了「—」。这与折叠那一路的「没折出行就不动读数」是同一条纪律的反面。
//   3. 真的改到了就必须换读数（2026-10-06 那条裁定：动过上下文内容就得同批重算并落库），
//      而且必须复用 refreshManualReading，不能另起一套口径。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// manualWithFolded 摆一个「压过一次、还剩几条在上下文里」的现场：总条数 = in + out。
//
// 已移出的那几条是拿 mem.drop 走出来的（不是手抄字段赋值），所以这份夹具的 out 态与折叠那一路
// 落下的 out 态长得一模一样 —— 恢复测的正是那个态。
func manualWithFolded(in, out, size int) (*manualMemory, []string) {
	all := bigDialogue(in, size)
	if len(all) < out {
		panic("manualWithFolded: out 超过总条数，夹具要重新给数")
	}
	msgs := append([]model.ChatMessage(nil), all...)
	ids := make([]string, len(msgs))
	for i := range msgs {
		ids[i] = "row-" + itoa(i)
	}
	mem := &manualMemory{msgs: msgs, ids: ids, dropOnFold: true}
	drop := make([]string, out)
	copy(drop, ids[:out])
	mem.drop(drop)
	if len(mem.outIDs) != out {
		panic("manualWithFolded: 夹具没能把行置成已移出态")
	}
	return mem, drop
}

// TestRestoreContextRows_RestoresAndRewritesReading 正面形状：放回点名那几条 → 读数重算 → 回传归零。
//
// 只放点名的那几条（这里是 2 条，另有 3 条仍在库外）——「放回这一条」把别的行一起放回去，
// 用户看到的就是「我只勾了一条，上下文怎么全回来了」。
func TestRestoreContextRows_RestoresAndRewritesReading(t *testing.T) {
	mem, folded := manualWithFolded(12, 5, 400)
	prev := &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000, SentTokens: 880_000}
	dao := &manualProbeDao{mem: mem, prevUsage: prev}
	a := newManualAgent(t, mem, dao)
	beforeKept := len(mem.msgs)

	res, err := a.RestoreContextRows(manualRequest(), folded[:2])
	if err != nil {
		t.Fatalf("RestoreContextRows 失败: %v", err)
	}
	if res.Requested != 2 || res.Restored != 2 {
		t.Fatalf("点名 2 条应放回 2 条: got requested=%d restored=%d blocked=%q", res.Requested, res.Restored, res.Blocked)
	}
	if res.Kept != beforeKept+2 || len(mem.msgs) != beforeKept+2 {
		t.Fatalf("放回后上下文应是 %d 条: got kept=%d 夹具=%d", beforeKept+2, res.Kept, len(mem.msgs))
	}
	if len(mem.outIDs) != 3 {
		t.Fatalf("没点名的那 3 条该留在上下文外，got %d 条: %v", len(mem.outIDs), mem.outIDs)
	}
	// 尺子来自被写那一列之外：先数「现在在上下文里有几条」，再动那一列。
	assertEventOrder(t, dao.events, "count", "restore", "upsert", "clear")
	if len(dao.ups) != 1 || dao.acts[0] {
		t.Fatalf("读数应恰好写一次且 acted=false，got ups=%d acts=%v events=%v", len(dao.ups), dao.acts, dao.events)
	}
	if dao.ups[0].EstBefore >= prev.EstBefore {
		t.Fatalf("放回行之后新读数应比旧读数大：got %d，prev %d", dao.ups[0].EstBefore, prev.EstBefore)
	}
	if dao.cleared != 1 {
		t.Fatalf("放回同样改了上下文，provider 那条旧回传该归零一次，got %d 次", dao.cleared)
	}
	if res.EstBefore != prev.EstBefore {
		t.Fatalf("estBefore 应取按下去之前那一行的读数 %d，got %d", prev.EstBefore, res.EstBefore)
	}
	if !res.ReadingUpdated || res.EstAfter != dao.ups[0].EstBefore {
		t.Fatalf("estAfter 应等于新落库的读数 %+v: got estAfter=%d updated=%v", dao.ups[0], res.EstAfter, res.ReadingUpdated)
	}
}

// TestRestoreContextRows_EmptyIDsMeansAll ids 为空 = 放回这个会话当前全部已移出的行。
//
// 这一格钉的是解释的**所在层**：agent 层要把它展开成一份具体清单再往下递。前端那个「全部恢复」
// 传的就是空 ids，而 DAO 那层空清单返回 0 条 —— 两边都按自己的规矩来才会漏操作。
func TestRestoreContextRows_EmptyIDsMeansAll(t *testing.T) {
	mem, folded := manualWithFolded(12, 4, 400)
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.RestoreContextRows(manualRequest(), nil)
	if err != nil {
		t.Fatalf("RestoreContextRows 失败: %v", err)
	}
	if res.Requested != 4 || res.Restored != 4 {
		t.Fatalf("空 ids 应展开成当前全部已移出的 4 条: got requested=%d restored=%d", res.Requested, res.Restored)
	}
	if len(mem.outIDs) != 0 {
		t.Fatalf("全部恢复后库里不该有已移出的行，got %v", mem.outIDs)
	}
	// 展开必须发生在往下递之前：DAO 收到空清单就直接返回 0，那一步不能靠 DAO 兜。
	if len(folded) != 4 {
		t.Fatalf("夹具本身就该有 4 条已移出，got %d", len(folded))
	}
	if !res.ReadingUpdated {
		t.Fatal("全部放回同样动了上下文，读数必须重算")
	}
}

// TestRestoreContextRows_NothingFoldedWritesNothing 这个会话没有已移出的行 → 一句话，一格都不写。
func TestRestoreContextRows_NothingFoldedWritesNothing(t *testing.T) {
	mem, _ := manualWithFolded(12, 0, 400)
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.RestoreContextRows(manualRequest(), nil)
	if err != nil {
		t.Fatalf("RestoreContextRows 失败: %v", err)
	}
	if res.Blocked != "nothing_to_restore" || res.Requested != 0 || res.Restored != 0 {
		t.Fatalf("没有已移出的行要说成 nothing_to_restore: got %+v", res)
	}
	if len(dao.ups) != 0 || dao.cleared != 0 || res.ReadingUpdated {
		t.Fatalf("什么都没放回就不该动读数: ups=%d cleared=%d updated=%v", len(dao.ups), dao.cleared, res.ReadingUpdated)
	}
}

// TestRestoreContextRows_AlreadyInContextWritesNothing 点名的行本来就都在上下文里 → 一条没改。
//
// 这一格是这条路上最便宜也最要紧的一格：改 0 条却去重算读数，代价是把 sent_tokens 归零 ——
// 用户重复点了一次「放回」，顶部那枚百分比就凭空消失了，而库里一个字节都没动。
// 名单来自别的会话也是同一条形状（RestoreIntoContext 带 session_id 圈定，改不到就是改不到）。
func TestRestoreContextRows_AlreadyInContextWritesNothing(t *testing.T) {
	mem, _ := manualWithFolded(12, 3, 400)
	dao := &manualProbeDao{mem: mem, prevUsage: &daosvc.ContextUsageRow{SessionID: "s1", EstBefore: 900_000}}
	a := newManualAgent(t, mem, dao)

	res, err := a.RestoreContextRows(manualRequest(), []string{"not-a-row", "row-9"})
	if err != nil {
		t.Fatalf("RestoreContextRows 失败: %v", err)
	}
	if res.Requested != 2 || res.Restored != 0 {
		t.Fatalf("点名的两条都不在已移出态，应改 0 条: got requested=%d restored=%d", res.Requested, res.Restored)
	}
	if res.Blocked != "already_in_context" {
		t.Fatalf("应说成 already_in_context，got %q（回包 %+v）", res.Blocked, res)
	}
	if len(dao.ups) != 0 || dao.cleared != 0 {
		t.Fatalf("一条没改就不许重算读数、更不许把 sent_tokens 归零: ups=%d cleared=%d events=%v", len(dao.ups), dao.cleared, dao.events)
	}
	if res.ReadingUpdated {
		t.Fatal("没写读数却报 readingUpdated=true")
	}
	if len(mem.outIDs) != 3 {
		t.Fatalf("已移出的那 3 条该原样留着，got %v", mem.outIDs)
	}
}

// TestRestoreContextRows_UsesTheSameReadingFunnel 放回那一路的重算必须复用同一个函数。
//
// 静态格：它要钉的是「这一路没有第二个读数出处」。第二套口径长出来之后的症状是面板与真提交
// 两个数互相对不上，而那在行为用例里表现成「绿」——只有对着源码才看得见。
func TestRestoreContextRows_UsesTheSameReadingFunnel(t *testing.T) {
	body := manualFuncBody(t, "func (a *DefaultAgent) RestoreContextRows(")
	if !strings.Contains(body, "a.refreshManualReading(") {
		t.Fatal("放回那一路没复用 refreshManualReading：动过上下文就必须走同一条重算漏斗")
	}
	if strings.Contains(body, "&daosvc.ContextUsageRow{") {
		t.Fatal("RestoreContextRows 里手工拼了 ContextUsageRow：读数必须出自 CompressForSubmit 的 usageRow")
	}
	if strings.Contains(body, "UpsertContextUsage(") || strings.Contains(body, "ClearContextUsageSentTokens(") {
		t.Fatal("RestoreContextRows 直接写了读数那一行/直接归零了回传：这两笔只能住在 refreshManualReading 里")
	}
	// 条数的尺子来自被写那一列之外：动手前先读一次 CountContext（先后次序由
	// TestRestoreContextRows_RestoresAndRewritesReading 里那条 count→restore 的事件顺序负责）。
	if !strings.Contains(body, "beforeKept := a.conversationDao.CountContext(sid)") {
		t.Fatal("没在动手前读一次 CountContext：放回后应剩几条就不能靠写口自己报")
	}
	if !strings.Contains(body, "res.Kept = beforeKept + n") {
		t.Fatal("Kept 不是「动手前条数 + 真的改到几条」：那它就和 refreshManualReading 的对账尺脱钩了")
	}
}
