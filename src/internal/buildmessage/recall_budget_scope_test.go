package buildmessage

// 第 10 轮 · 判据先行（修复前必红）。问法：**一枚预算扣的，是不是它交付的那份东西？**
//
// `RecallOption.MaxTokens` 的字段注释、出厂规格的注释、面板文案与单位列四处都写着这是
// 「召回**块**的 token 预算」（面板 label「召回块 token 预算」，单位列 `token`）。
// 而 Recall() 的预算循环里 `budget` 只减 `EstimateTokens(snippet)`：块头两行说明、块尾那段
// 「别重跑原命令 / 改用 recall_context」的指引、每条命中的标注行、`参数预览`（存档列里最多
// 200 rune）、每段片段两侧的 `--- 片段 ---` 分隔符**全部不计价**。
// ⇒ 面板那句承诺在结构上量的从来不是「块」，而是「块里的正文」。
//
// 同族早已立的口径恰恰相反：`userMemoryBlock` 专门给尾部标记预留了 `userMemoryMarkerTokens`，
// 那里的理由写得明明白白——「TrimToTokens 把标记加在预算之外：不给这块预留，
// 『块 ≤ 预算』就是句假话」。本文件就是把这句话按到召回块上。
//
// 为什么既有的 TestRecall_RespectsTokenBudget 七轮全绿却量不到这件事：它断言的确实是绝对量
// （`tokens > 1200`），但夹具正文只有 ~700 rune、短于默认 900 字的片段窗口 ⇒
// bestSnippets 走「整篇即片段」的短路，每段体量粗到预算必然留下大几百的零头，
// 而零头 > 外框 ⇒ 那条判据恒绿。**夹具的剩余量必须严格小于被漏计的那部分**，
// 否则判据是摆设——这是第 8 轮「候选数须严格大于被钉上限」那条的同形推论，
// 所以下面每档都配一格归因判据（TestRecall_OverflowComesFromUnpricedFrame）来自证量到了东西。

import (
	"strconv"
	"strings"
	"testing"
)

// recallBudgetFixtureDocs n 条**工具名互不相同**的存档，每条正文约 1.2 万 rune。
//
// 正文必须明显长于最大那一档的窗口（面板上界 8000 字）：短正文会走「整篇即片段」的短路，
// 片段粒度等于整篇长度，预算零头大到足以盖住外框 ⇒ 默认档假绿（第一版夹具正是这个形状）。
// 工具名互不相同：引擎另有「同一工具最多占 2 条」的多样性约束，同名会先把条数压到 2，
// 那时量的就不是预算而是多样性。不填 Entities：实体命中走硬召回，硬召回绕过条数上限。
func recallBudgetFixtureDocs(n int) []ArchiveDoc {
	body := "数据库连接超时的排查日志，端口 6379 被拒绝。\n" +
		strings.Repeat("重试第三次仍失败，端口 6379 未监听，堆栈见下。\n", 500)
	out := make([]ArchiveDoc, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, ArchiveDoc{
			Seq:       i,
			ToolName:  "tool_" + strconv.Itoa(i),
			ArgsBrief: `{"command":"npm test -- --db-port 6379"}`,
			Content:   body,
			Size:      len([]rune(body)),
		})
	}
	return out
}

// recallBudgetTier 一档「预算 / 片段窗口」组合，都是面板能合法调出来的值
// （min/max 取自规格表 ai.context.recallMaxTokens=[500,40000]、recallSnippetChars=[200,8000]）。
// 出厂默认那一档证明这不是极端值才有的毛病。
type recallBudgetTier struct {
	name     string
	budget   int
	winChar  int
	items    int
}

var recallBudgetTiers = []recallBudgetTier{
	{name: "出厂默认三档：预算 4000 / 片段 900 字 / 6 条", budget: 4000, winChar: 900, items: 6},
	{name: "面板下界预算：500 / 片段 60 字", budget: 500, winChar: 200, items: 8},
	{name: "中档预算：1200 / 片段 200 字", budget: 1200, winChar: 200, items: 8},
	{name: "面板上界组合：40000 / 片段 8000 字 / 30 条", budget: 40000, winChar: 8000, items: 30},
}

// measureRecallBudget 跑一次召回，把「正文合计」与「交付块总量」分开量出来。
// delivered 取 BuildRecallBlock 自报的数，并当场与重算对一次账——
// 它自报的不是交付块的量的话，下面所有判据量的都是别的东西。
func measureRecallBudget(t *testing.T, tier recallBudgetTier) (hits []RecallHit, block string, body, delivered int) {
	t.Helper()
	hits = Recall(IndexArchive(recallBudgetFixtureDocs(30)), "数据库连接超时 端口 6379 未监听", "",
		RecallOption{MaxItems: tier.items, MaxTokens: tier.budget, SnippetChars: tier.winChar})
	if len(hits) == 0 {
		t.Fatalf("%s 档一条召回都没有：夹具失效，本判据已经量不到东西", tier.name)
	}
	block, delivered = BuildRecallBlock(hits)
	if block == "" || delivered == 0 {
		t.Fatalf("%s 档有 %d 条命中却产出空块", tier.name, len(hits))
	}
	if again := EstimateTokens(block); again != delivered {
		t.Fatalf("%s 档 BuildRecallBlock 自报 %d 而重算是 %d：它报的不是交付块的量，本文件全部判据失真",
			tier.name, delivered, again)
	}
	for _, h := range hits {
		for _, s := range h.Snippets {
			body += EstimateTokens(s)
		}
	}
	return hits, block, body, delivered
}

func TestRecall_DeliveredBlockFitsTokenBudget(t *testing.T) {
	for _, tier := range recallBudgetTiers {
		t.Run(tier.name, func(t *testing.T) {
			_, _, body, delivered := measureRecallBudget(t, tier)
			if delivered > tier.budget {
				t.Fatalf("交付块 %d token 超出预算 %d（正文 %d + 未计价外框 %d）："+
					"预算只扣片段正文，块头块尾、标注行、参数预览、片段分隔符都是白送的 ⇒ "+
					"面板那句「召回块 token 预算」实际只覆盖正文",
					delivered, tier.budget, body, delivered-body)
			}
		})
	}
}

// TestRecall_OverflowComesFromUnpricedFrame 把上一条判据的红**归因**到外框，而不是让 Message
// 里那句「差多少」自行解释。三件事必须同时成立：
//   - 正文合计仍在预算之内 ⇒ 超支不可能来自「正文自己就装不下」；
//   - 差额为正 ⇒ 交付块里确实躺着未计价的东西；
//   - 块里能找到标注行与参数预览 ⇒ 那份差额就是这些外框，而不是测量口径出错。
//
// 这一格修复前后都必须绿：修复只是把外框纳进计价，外框本身永久存在。
// 它红了而上一格也红 ⇒ 红来自别处（先看夹具是否短路了片段窗口）。
func TestRecall_OverflowComesFromUnpricedFrame(t *testing.T) {
	for _, tier := range recallBudgetTiers {
		t.Run(tier.name, func(t *testing.T) {
			_, block, body, delivered := measureRecallBudget(t, tier)
			if body > tier.budget {
				t.Fatalf("正文合计 %d 已超预算 %d ⇒ 超支归因不到外框，本文件的靶子换了", body, tier.budget)
			}
			if delivered-body <= 0 {
				t.Fatalf("交付块 %d 不比正文 %d 大：一块没有外框的召回块不是本判据的靶子", delivered, body)
			}
			// 「次工具调用 · 」只出现在每条命中的标注行里（块尾那句指引不带中点），
			// 数它就是在数外框的逐条那一份。
			if got := strings.Count(block, "次工具调用 · "); got < 1 {
				t.Fatalf("块里一条标注行都没有（数到 %d）⇒ 交付形状变了，判据的靶子不再是这块", got)
			}
			if !strings.Contains(block, "npm test") {
				t.Fatalf("块里找不到参数预览 ⇒ 交付形状变了")
			}
			if !strings.Contains(block, "若片段不够完整") {
				t.Fatalf("块尾那段取回指引不见了 ⇒ 它正是未计价外框的大头，没了它这一格失去意义")
			}
		})
	}
}
