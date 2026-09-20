package services_test

import (
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// gateLS 受控 LoopSession：首轮 ModelStep 阻塞在 release 上，令 run 确定性地处于「在飞」状态，
// 覆盖 Cancel/取消通道在运行期被调用的路径。
type gateLS struct {
	release chan struct{}
	n       int
}

func (s *gateLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.n++
	if s.n == 1 {
		<-s.release
	}
	return &model.ChatResponse{Content: "最终答案"}, nil
}
func (s *gateLS) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *gateLS) SessionID() string                                     { return "sess-gate" }
func (s *gateLS) Close()                                                {}

func setupGateEngine(t *testing.T, wid string, ls *gateLS) (eng *services.Engine, cleanup func()) {
	t.Helper()
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	db := ds.DB()
	db.SetMaxOpenConns(4)
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, wid, "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	agent := &fakeAgentLoop{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	eng = services.NewEngine(services.Deps{
		Agent: agent, Workers: &fakeWorkers{w: w}, Sessions: &fakeSessions{},
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())
	return eng, func() { ds.Close() }
}

// awaitFinished 轮询 run 直到离开 running 态或超时。
func awaitFinished(t *testing.T, dao loopdao.LoopRunDao, id string) *loopdao.LoopRun {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		got, err := dao.FindByID(id)
		if err == nil && got != nil && got.Status != loopdao.LoopStatusRunning {
			return got
		}
		select {
		case <-deadline:
			t.Fatalf("run %s 未在超时内收尾", id)
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// TestCancelManualRunNoPanic 回归：手动 run（RunOptions 未提供 CancelCh）时，Cancel(runID)
// 不得因索引里的 nil channel 触发 close(nil) panic；run 应正常完成，且 totalCalls 由引擎回写。
func TestCancelManualRunNoPanic(t *testing.T) {
	ls := &gateLS{release: make(chan struct{})}
	eng, cleanup := setupGateEngine(t, "w-cancel-nil", ls)
	defer cleanup()

	run, err := eng.RunForWorkerAsync("w-cancel-nil", "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Cancel 命中「在飞但通道为 nil」的 run：修复前此处 close(nil) panic 直接杀死测试进程。
	eng.Cancel(run.ID)
	close(ls.release)

	got := awaitFinished(t, eng.Runs(), run.ID)
	if got.Status != loopdao.LoopStatusDone {
		t.Fatalf("无取消通道的 run 应正常完成，实际 status=%s err=%s", got.Status, got.ErrorMsg)
	}
	if got.TotalCalls < 1 {
		t.Fatalf("run.TotalCalls 应回写实际模型调用次数，实际=%d", got.TotalCalls)
	}
}

// TestCancelWithChannelAbortsRun 回归：提供 CancelCh 的运行，Cancel(runID) 关闭通道后
// run 以 aborted 干净收尾（与 CancelByWorker 语义一致）。
func TestCancelWithChannelAbortsRun(t *testing.T) {
	ls := &gateLS{release: make(chan struct{})}
	eng, cleanup := setupGateEngine(t, "w-cancel-ch", ls)
	defer cleanup()

	ch := make(chan struct{})
	run, err := eng.RunForWorkerAsync("w-cancel-ch", "任务", "", services.RunOptions{CancelCh: ch})
	if err != nil {
		t.Fatal(err)
	}
	eng.Cancel(run.ID) // 关闭 ch：run 在下一个 mustAbort 检查点收敛为 aborted
	close(ls.release)

	got := awaitFinished(t, eng.Runs(), run.ID)
	if got.Status != loopdao.LoopStatusAborted {
		t.Fatalf("取消后应以 aborted 收尾，实际=%s", got.Status)
	}
}
