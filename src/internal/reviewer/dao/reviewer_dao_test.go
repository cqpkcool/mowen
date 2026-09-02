package dao

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	revmodel "github.com/mowen/mowen-go/src/internal/reviewer/model"
)

// newTestDaos 用临时库（触发 v15 迁移建好 5 张评审员独立表）+ 构造 4 个独立 DAO。
func newTestDaos(t *testing.T) (*dao.Factory, ReviewerDao, ReviewerRunDao, ReviewerMessageDao, ReviewerDecisionDao, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "rev-dao")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	factory, err := dao.NewFactory(filepath.Join(dir, "rev.db"))
	if err != nil {
		os.RemoveAll(dir)
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	revDao, runDao, msgDao, decDao := NewSqliteReviewerDaos(factory.DB())
	cleanup := func() { factory.Close(); os.RemoveAll(dir) }
	return factory, revDao, runDao, msgDao, decDao, cleanup
}

func TestReviewerDao_CRUDAndWorker(t *testing.T) {
	factory, revDao, _, _, _, cleanup := newTestDaos(t)
	defer cleanup()

	// 无工作室化：评审员直接归属员工（reviewers.worker_id），无需先建 studio。
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: "w-1", Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}

	// Create（带 WorkerID / Enabled / OrderNo / MaxRevisions）
	r, err := revDao.Create(&revmodel.Reviewer{
		WorkerID: "w-1", Name: "审查员A", Role: "reviewer", Enabled: true, OrderNo: 2, MaxRevisions: 5,
		SystemPrompt: "请审查代码", ModelConfig: `{"provider":"mock","model":"mock"}`,
	})
	if err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	if r.ID == "" {
		t.Fatalf("期望自动生成 ID")
	}
	// 空 ToolConfig 应兜底为 {}
	if r.ToolConfig != "{}" {
		t.Fatalf("空 ToolConfig 应兜底为 {}，实际 %q", r.ToolConfig)
	}
	if r.EffectiveMaxRevisions() != 5 {
		t.Fatalf("MaxRevisions 应=5，实际 %d", r.EffectiveMaxRevisions())
	}
	// 0 / 负数应回退默认 3
	var zeroRev revmodel.Reviewer
	if zeroRev.EffectiveMaxRevisions() != revmodel.DefaultMaxRevisions {
		t.Fatalf("MaxRevisions=0 应回退默认 3，实际 %d", zeroRev.EffectiveMaxRevisions())
	}

	// FindByID
	got, err := revDao.FindByID(r.ID)
	if err != nil || got == nil || got.Name != "审查员A" {
		t.Fatalf("FindByID 失败: %v %+v", err, got)
	}

	// ListByWorker（按 order_no 升序、归属启用状态）
	// 第二个评审员，order_no=1（应排在前面）
	r2, _ := revDao.Create(&revmodel.Reviewer{WorkerID: "w-1", Name: "审查员B", Enabled: true, OrderNo: 1})
	list, err := revDao.ListByWorker("w-1")
	if err != nil {
		t.Fatalf("ListByWorker 失败: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("期望 2 个评审员，实际 %d", len(list))
	}
	if list[0].ID != r2.ID || list[0].OrderNo != 1 {
		t.Fatalf("ListByWorker 应按 order_no 升序：期望首位 orderNo=1，实际 %+v", list[0])
	}
	if !list[0].Enabled {
		t.Fatalf("ListByWorker 应返回归属启用状态")
	}

	// Update 改为停用 + 改 MaxRevisions
	r.Enabled = false
	r.MaxRevisions = 7
	if _, err := revDao.Update(r); err != nil {
		t.Fatalf("Update 失败: %v", err)
	}
	list2, _ := revDao.ListByWorker("w-1")
	for _, x := range list2 {
		if x.ID == r.ID {
			if x.Enabled {
				t.Fatalf("Update 未生效（Enabled）")
			}
			if x.EffectiveMaxRevisions() != 7 {
				t.Fatalf("Update 未生效（MaxRevisions），实际 %d", x.EffectiveMaxRevisions())
			}
		}
	}

	// Delete（单条）
	if err := revDao.Delete(r.ID); err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	afterDel, _ := revDao.ListByWorker("w-1")
	if len(afterDel) != 1 || afterDel[0].ID != r2.ID {
		t.Fatalf("Delete 后应只剩 r2，实际 %+v", afterDel)
	}

	// DeleteByWorker 清空该员工名下全部评审员
	if n, err := revDao.DeleteByWorker("w-1"); err != nil || n != 1 {
		t.Fatalf("DeleteByWorker 期望删 1，实际 n=%d err=%v", n, err)
	}
	if list, _ := revDao.ListByWorker("w-1"); len(list) != 0 {
		t.Fatalf("DeleteByWorker 后应为空，实际 %d", len(list))
	}
}

func TestReviewerRunMessageDecision(t *testing.T) {
	factory, revDao, runDao, msgDao, decDao, cleanup := newTestDaos(t)
	defer cleanup()

	// 无工作室化：运行历史按 worker_id 归属，无需先建 studio。
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: "w-1", Name: "执行员工", Enabled: true}); err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}

	r, _ := revDao.Create(&revmodel.Reviewer{WorkerID: "w-1", Name: "审查员", Role: "reviewer"})

	// 无工作室化：评审跑次按 worker_id 直接归属本员工，无需任何「评审记录容器」。
	run, err := runDao.Create(&revmodel.ReviewerRun{
		WorkerID: "w-1", ReviewerID: r.ID, SessionID: "s1", TaskID: "t1", Status: "running",
	})
	if err != nil {
		t.Fatalf("Run Create 失败: %v", err)
	}
	if run.ID == "" {
		t.Fatalf("期望自动生成 run ID")
	}

	// Message（独立对话流）
	if err := msgDao.Append(&revmodel.ReviewerMessage{
		RunID: run.ID, ReviewerID: r.ID, Role: "assistant", Content: "评审意见", Seq: 1,
	}); err != nil {
		t.Fatalf("Message Append 失败: %v", err)
	}
	msgs, err := msgDao.ListByRun(run.ID)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("ListByRun 期望 1 条，实际 %d err=%v", len(msgs), err)
	}
	if msgs[0].Content != "评审意见" {
		t.Fatalf("Message 内容不符")
	}

	// Decision（按 worker_id 归属）
	if _, err = decDao.Create(&revmodel.ReviewerDecision{
		RunID: run.ID, ReviewerID: r.ID, WorkerID: "w-1", TaskID: "t1",
		Decision: "pass", Score: 100, EvidenceJSON: jsonx.NewArray().String(),
	}); err != nil {
		t.Fatalf("Decision Create 失败: %v", err)
	}
	byRun, err := decDao.FindByRun(run.ID)
	if err != nil || byRun == nil || byRun.Decision != "pass" {
		t.Fatalf("FindByRun 失败: %v %+v", err, byRun)
	}
	byWorker, err := decDao.ListByWorker("w-1")
	if err != nil || len(byWorker) != 1 {
		t.Fatalf("ListByWorker 决策期望 1 条，实际 %d err=%v", len(byWorker), err)
	}

	// 终态更新
	_ = runDao.Update(&revmodel.ReviewerRun{ID: run.ID, Status: "done"})
	got, _ := runDao.FindByID(run.ID)
	if got.Status != "done" {
		t.Fatalf("Run 终态更新失败，实际 %q", got.Status)
	}
}
