package chat

import (
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// TestRunOneRegistersAndReleasesTaskID 任务登记的有效期必须正好是「这一轮 run 活着」这段时间。
//
// 两头都要钉：
//   - 登记晚于第一条落库 ⇒ 这一轮的用户消息挂不上任务（任务明细里少一条输入，下游读不到上下文）；
//   - 收尾不撤销 ⇒ 登记表只增不减，且 run 之后任何落库都会挂到这条已经终结的任务上。
//
// 断言取的是**库里那一行的 task_id**，不是内存里的登记值 —— 只有落到库上才算这条链真接通了。
// 助手行不在本用例覆盖范围内：runStub 这个假 agent 不写助手消息，落库发生在真实 agent 里。
func TestRunOneRegistersAndReleasesTaskID(t *testing.T) {
	mgr, agent, f, w, closeFn := poolFixture(t, 2)
	defer closeFn()
	mustSeedWorker(t, f, "w1")
	mustEnsure(t, f, "s6")
	assertParentRowExists(t, f, "s6") // Ensure 吞错：不确认这一步，后面的断言会「因为没有数据」而假绿
	key := keyOf("w1", "s6")
	mem := mgr.owner.Memory()

	code, taskID, _ := submitAsync(mgr, w, newReq(w, "s6", "PING"))
	if code != SubmitOK {
		t.Fatalf("提交失败：code=%d", code)
	}
	if !agent.awaitEntry("PING", 5*time.Second) {
		t.Fatal("任务没有进入执行体")
	}
	// agent 仍阻塞在令牌上：此刻 run 正在进行，是稳态而不是撞时间窗。
	if got := mem.TaskIDFor("s6"); got != taskID {
		t.Fatalf("run 期间该会话登记为 %q，期望 %q", got, taskID)
	}
	assertUserRowTaskID(t, f, "s6", taskID)

	agent.release()
	waitLeaseFree(t, mgr, key, 5*time.Second)
	if got := mem.TaskIDFor("s6"); got != "" {
		t.Fatalf("run 结束后登记残留 %q：下一次落库会挂到这条已终结的任务上", got)
	}
}

// mustSeedWorker 播 workers 父行（幂等：一个用例里会按会话多次进来）。
//
// 为什么非播不可：worker_sessions.worker_id 有外键指向 workers，父行缺失时 Ensure 直接报
// NOT_FOUND（它不再吞这一步），于是会话行不存在，消息落库全被「父行不存在」跳过 ——
// 不播这一步，本用例会以「库里没有行」的形式错过它真正要验的东西。
func mustSeedWorker(t *testing.T, f *dao.Factory, workerID string) {
	t.Helper()
	if w, err := f.Workers.FindByID(workerID); err != nil {
		t.Fatalf("查 worker %s 失败: %v", workerID, err)
	} else if w != nil {
		return
	}
	if _, err := f.Workers.Create(&daosvc.Worker{ID: workerID, Name: workerID}); err != nil {
		t.Fatalf("播种 worker %s 失败: %v", workerID, err)
	}
}

func assertParentRowExists(t *testing.T, f *dao.Factory, sessionID string) {
	t.Helper()
	s, err := f.Sessions.FindByID(sessionID)
	if err != nil || s == nil {
		t.Fatalf("会话父行 %s 不在库里（err=%v）：没有父行时落库全部静默跳过", sessionID, err)
	}
}

func assertUserRowTaskID(t *testing.T, f *dao.Factory, sessionID, want string) {
	t.Helper()
	rows, err := f.Conversations.ListHistory(sessionID, 0, 0)
	if err != nil {
		t.Fatalf("ListHistory 失败: %v", err)
	}
	var last *daosvc.MessageRow
	for _, r := range rows {
		if r.Role == "user" {
			last = r
		}
	}
	if last == nil {
		t.Fatalf("会话 %s 里没有 user 消息行：runOne 根本没落库（多半是会话父行没播出来）", sessionID)
	}
	if last.TaskID != want {
		t.Fatalf("用户消息的 task_id=%q，期望 %q（登记与落库的先后错了）", last.TaskID, want)
	}
}
