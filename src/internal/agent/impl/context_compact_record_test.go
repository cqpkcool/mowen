package impl

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件守护「压缩审计的写入时机与内容」（context_compactions，schema v8）。
//
// 一句话契约：**动手尝试过一次 = 一行**，没尝试 = 零行。
// 两种失真都在这里变红：
//   - 把纯检测也写进去 → 画布上挂个 detect 节点就能把审计表刷满空转行，真正的失败原因被淹掉；
//   - 只写成功的压缩 → 「水位 131% 却没压下去」（本轮改造的起因）在库里查无此事。

// recordingCompactDao 只收集压缩审计行的测试桩。
//
// 嵌入接口而不实现它：本用例只关心 AppendCompaction，其余方法一旦被压缩路径调用会直接 panic——
// 那正是「压缩偷偷去碰了消息表 / 会话表」的告警器（messages 全量不动是这条链路的硬约束）。
type recordingCompactDao struct {
	daosvc.IConversationDao
	rows []*daosvc.ContextCompactionRow
}

func (r *recordingCompactDao) AppendCompaction(row *daosvc.ContextCompactionRow) {
	r.rows = append(r.rows, row)
}

// TestRecordCompaction_OnlyAttemptedWrites 未达阈值与纯检测都不写，越线才写。
func TestRecordCompaction_OnlyAttemptedWrites(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())

	// ① 预算充足：判据不成立 ⇒ 一行都不该有（长任务绝大多数轮次走这条，写下来就是刷屏）。
	idle := newCompactSession(base, compaction.New(), bigDialogue(4, 50))
	daoIdle := &recordingCompactDao{}
	idle.agent.conversationDao = daoIdle
	idle.round = 1
	idle.maybeCompactContext()
	if len(daoIdle.rows) != 0 {
		t.Fatalf("未达阈值时不应写审计，got %d 行", len(daoIdle.rows))
	}

	// ② 越线 + detect：判据成立但绝不动手，因此同样不该有审计行。
	ov := jsonx.NewObject().Put("contextTokenBudget", 400)
	s := newCompactSession(config.NewMergedConfig(base, ov), compaction.New(), bigDialogue(12, 400))
	dao := &recordingCompactDao{}
	s.agent.conversationDao = dao
	if rep := compactAtNode(s, compaction.ModeDetect, ov, compaction.Scope{}); !rep.WouldAct {
		t.Fatalf("夹具应让 detect 判据成立，got blocked=%s", rep.Blocked)
	}
	if len(dao.rows) != 0 {
		t.Fatalf("纯检测是只读探针，不应写审计，got %d 行", len(dao.rows))
	}

	// ③ 越线 + off：模型节点把这个入口关掉了，连水位都不问，同样零行。
	// 与 detect 的区别只在报告里那个 blocked（not_due / disabled），库里两者都不该出现。
	off := newCompactSession(config.NewMergedConfig(base, ov), compaction.New(), bigDialogue(12, 400))
	daoOff := &recordingCompactDao{}
	off.agent.conversationDao = daoOff
	if rep := compactAtNode(off, compaction.ModeOff, ov, compaction.Scope{}); rep.Blocked != compaction.BlockedDisabled {
		t.Fatalf("off 应报 disabled（压根没接线），got blocked=%s acted=%v", rep.Blocked, rep.Acted)
	}
	if len(daoOff.rows) != 0 {
		t.Fatalf("off 是「这条链路没接线」，不应写审计，got %d 行", len(daoOff.rows))
	}
}

// TestRecordCompaction_HistoryRowCarriesFullScene 越线压缩成功后，审计行要能独立回答
// 「谁压的、按什么参数、压掉的是什么、压成了什么」。
func TestRecordCompaction_HistoryRowCarriesFullScene(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject().Put("contextTokenBudget", 400)
	msgs := bigDialogue(12, 400)
	s := newCompactSession(config.NewMergedConfig(base, ov), compaction.New(), msgs)
	dao := &recordingCompactDao{}
	s.agent.conversationDao = dao
	s.req.Worker.ID = "w-42"
	s.round = 5

	// scope 只填 run/node，target 留空：既验证归属透传，也验证缺省口径。
	rep := compactAtNode(s, compaction.ModeAuto, ov, compaction.Scope{RunID: "run-9", NodeID: "n-c"})
	if !rep.Acted {
		t.Fatalf("夹具应真压一次，got blocked=%s", rep.Blocked)
	}
	if len(dao.rows) != 1 {
		t.Fatalf("一次动手应写一行，got %d 行", len(dao.rows))
	}
	row := dao.rows[0]
	if row.SessionID != "s1" || row.WorkerID != "w-42" || row.RunID != "run-9" || row.NodeID != "n-c" {
		t.Fatalf("归属四列应齐：session=%s worker=%s run=%s node=%s", row.SessionID, row.WorkerID, row.RunID, row.NodeID)
	}
	if row.Target != daosvc.CompactTargetHistory {
		t.Fatalf("target 缺省应为 history，got %q", row.Target)
	}
	if row.Mode != compaction.ModeAuto || row.Reason != "overBudget" || !row.Acted || row.Blocked != "" {
		t.Fatalf("模式/原因/结果落错：mode=%s reason=%s acted=%v blocked=%q", row.Mode, row.Reason, row.Acted, row.Blocked)
	}
	if row.Round != 5 || row.Threshold != rep.Threshold || row.EstBefore != rep.EstBefore || row.EstAfter != rep.EstAfter {
		t.Fatalf("轮次与 token 口径应与报告一致：round=%d est=%d→%d threshold=%d", row.Round, row.EstBefore, row.EstAfter, row.Threshold)
	}
	// 参数快照取的是**节点覆盖后**的生效值，不是全局默认：这正是「填了是不是真生效」的对答案处。
	if !strings.Contains(row.ParamsJSON, `"contextTokenBudget":400`) {
		t.Fatalf("params_json 应含本次生效的预算覆盖值，got %s", row.ParamsJSON)
	}
	// 前后两份数据必须真在库里：压掉的那份消息从没落过 messages（messages 只存对话原文，
	// 不含内存态历史），因此审计表是「压缩前到底是什么」的唯一去处。
	if !strings.Contains(row.BeforeJSON, "任") || !strings.Contains(row.BeforeJSON, "read_file") {
		t.Fatal("before_json 应是压缩前的完整会话（含用户轮次与工具调用）")
	}
	if len(row.AfterJSON) >= len(row.BeforeJSON) || !strings.HasPrefix(row.AfterJSON, "[") {
		t.Fatalf("after_json 应是压缩后那份更小的消息数组：%d vs %d", len(row.AfterJSON), len(row.BeforeJSON))
	}
	if row.LenBefore != utf8.RuneCountInString(row.BeforeJSON) || row.LenAfter != utf8.RuneCountInString(row.AfterJSON) {
		t.Fatalf("len_* 应与各自 JSON 的字符数对齐：%d/%d vs %d/%d",
			row.LenBefore, row.LenAfter, utf8.RuneCountInString(row.BeforeJSON), utf8.RuneCountInString(row.AfterJSON))
	}
	// ratio 由落库层从 len_* 算出（见 dao 侧用例）；这一层只保证原料是对的。
	if row.LenAfter >= row.LenBefore {
		t.Fatalf("真压缩后长度应下降，got %d→%d", row.LenBefore, row.LenAfter)
	}
}

// TestRecordCompaction_RollbackAlsoLeavesRow 「试了但没提交」同样要留痕：
// 压完变大的回滚路径是本轮改造后唯一保留的底线，它在库里的形态是 acted=0 + blocked=would_grow。
//
// 这一档刻意钉成 observe：本用例的对象是**阶梯自身的回滚语义**（阶梯退出时那份就是原样），
// 而默认档 clip 会在阶梯之后补一刀， acted=0 那一行就不再是终态——补刀那一路由
// TestMaybeCompactContext_ClipTrimsResidueAfterRollback 钉。
func TestRecordCompaction_RollbackAlsoLeavesRow(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject().Put("contextTokenBudget", 400).Put("contextEnforcement", compaction.EnforceObserve)
	s := newCompactSession(config.NewMergedConfig(base, ov), &growBuilder{}, bigDialogue(12, 400))
	dao := &recordingCompactDao{}
	s.agent.conversationDao = dao

	rep := compactAtNode(s, compaction.ModeAuto, ov, compaction.Scope{})
	if rep.Acted || rep.Blocked != compaction.BlockedWouldGrow {
		t.Fatalf("夹具应走 would_grow 回滚，got acted=%v blocked=%s", rep.Acted, rep.Blocked)
	}
	if len(dao.rows) != 1 {
		t.Fatalf("回滚也是一次动手尝试，应留一行，got %d 行", len(dao.rows))
	}
	row := dao.rows[0]
	if row.Acted || row.Blocked != compaction.BlockedWouldGrow || row.AfterJSON != row.BeforeJSON {
		t.Fatalf("回滚行应是 acted=0/blocked=would_grow/前后未变，got acted=%v blocked=%q same=%v",
			row.Acted, row.Blocked, row.AfterJSON == row.BeforeJSON)
	}
}

// TestRecordCompaction_OneRowPerAttempt 判据只剩阈值后（#151），连续越线的每一轮都会真压一次，
// 于是每一轮各留一行——审计表因此成为「有没有陷入压缩死循环」的直接证据。
func TestRecordCompaction_OneRowPerAttempt(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 10000)
	// 触发比例压到极低：压缩后仍越线，下一轮还会再压（与 #151 的节奏用例同一套夹具）。
	ov.Put("contextCompactTriggerPercent", 0.05)
	cb := &forcedShrinkBuilder{}
	s := newCompactSession(config.NewMergedConfig(base, ov), cb, bigDialogue(10, 200))
	dao := &recordingCompactDao{}
	s.agent.conversationDao = dao

	for r := 1; r <= 3; r++ {
		s.round = r
		s.maybeCompactContext()
		if cb.n != r {
			t.Fatalf("round=%d 应压第 %d 次，实际 BuildContext 调了 %d 次", r, r, cb.n)
		}
		if len(dao.rows) != r {
			t.Fatalf("第 %d 次尝试应留下 %d 行审计，got %d 行", r, r, len(dao.rows))
		}
	}
	for i, row := range dao.rows {
		if row.Round != i+1 {
			t.Fatalf("第 %d 行的轮次应为 %d，got %d", i+1, i+1, row.Round)
		}
	}
}
