package services

import (
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// budgetNotice 是分档的纯函数，先把它单独锁住，再用 e2e 测试验证它真的到达模型。

func TestBudgetNoticeTiers(t *testing.T) {
	// callLimit=0 = 不限调用：没有任何预算可言，恒静默。
	tier := 0
	for calls := 0; calls <= 10; calls++ {
		if got := budgetNotice(0, calls, &tier); got != "" {
			t.Fatalf("callLimit=0 不应提示，calls=%d got=%q", calls, got)
		}
	}

	type step struct {
		calls int
		want  string // "" = 本轮不应有提示
		key   string // 提示里必须出现的片段
	}
	// callLimit=20 → 75% 在 calls=15，90% 在 calls=18。
	for _, s := range []step{
		{calls: 0, want: ""},
		{calls: 14, want: ""},
		{calls: 15, want: "提醒", key: "已用去 15/20"},
		{calls: 16, want: ""}, // 同一档不重复注入
		{calls: 17, want: ""},
		{calls: 18, want: "告警", key: "仅剩 2/20"},
		{calls: 19, want: ""},
		{calls: 20, want: ""},
		{calls: 25, want: ""},
	} {
		got := budgetNotice(20, s.calls, &tier)
		if s.want == "" {
			if got != "" {
				t.Fatalf("calls=%d 不该提示（档=%d），got=%q", s.calls, tier, got)
			}
			continue
		}
		if !strings.Contains(got, s.want) || !strings.Contains(got, s.key) {
			t.Fatalf("calls=%d 期望含 %q + %q，got=%q", s.calls, s.want, s.key, got)
		}
	}
}

// TestBudgetNoticeMonotonic 验证档位只进不退：模型调用计数不会倒退，提示也不该从「告警」退回「提醒」。
func TestBudgetNoticeMonotonic(t *testing.T) {
	tier := 0
	if got := budgetNotice(20, 19, &tier); !strings.Contains(got, "告警") {
		t.Fatalf("首次到 90%% 档应给告警，got=%q", got)
	}
	if got := budgetNotice(20, 3, &tier); got != "" {
		t.Fatalf("已进高档后回落到低档不该重发，got=%q", got)
	}
}

// TestBudgetNoticeRemainNeverNegative 验证 remain 取下界：calls 超过 callLimit（并发/额外评估会话把
// 计数推过头）时提示里不能出现负数预算。
func TestBudgetNoticeRemainNeverNegative(t *testing.T) {
	tier := 0
	got := budgetNotice(10, 10, &tier)
	if !strings.Contains(got, "仅剩 0/10") {
		t.Fatalf("超限时剩余应为 0，got=%q", got)
	}
}

func TestRunStateInjectAppendsInOrder(t *testing.T) {
	st := newRunState(0)
	st.pendingInject = "第一段：当前步骤"
	st.inject("第二段：预算提醒")
	if st.pendingInject != "第一段：当前步骤\n\n第二段：预算提醒" {
		t.Fatalf("拼接语义应与 NodeContext.Inject 一致，got=%q", st.pendingInject)
	}
	st.inject("   ")
	if strings.Contains(st.pendingInject, "   ") {
		t.Fatalf("空白文本应被忽略，got=%q", st.pendingInject)
	}
}

// ---- 并发状态隔离（共性优化 #1）

// statusLoopDao 只记录每次 Update 看到的画布状态。
type statusLoopDao struct {
	loopdao.AgentLoopDao
	statuses []string
}

func (s *statusLoopDao) Update(g *loopdao.AgentLoop) (*loopdao.AgentLoop, error) {
	s.statuses = append(s.statuses, g.Status)
	return g, nil
}

type finalizeRunDao struct {
	loopdao.LoopRunDao
	updates int
}

func (f *finalizeRunDao) Update(r *loopdao.LoopRun) (*loopdao.LoopRun, error) {
	f.updates++
	return r, nil
}

func (f *finalizeRunDao) Prune(string, int) (int, error) { return 0, nil }

// TestLoopStatusIdleOnlyAfterLastInFlightRun 验证：同一 worker 并发的两个 run，先完成者
// 不得把画布展示态改成 idle（修复前 run A 结束即写 idle，而 run B 仍在跑）。
func TestLoopStatusIdleOnlyAfterLastInFlightRun(t *testing.T) {
	loops := &statusLoopDao{}
	runs := &finalizeRunDao{}
	eng := &Engine{deps: Deps{Loops: loops, Runs: runs}, params: Params{RunRetention: 20}}
	loop := &loopdao.AgentLoop{WorkerID: "w1", Status: loopdao.LoopStatusRunning}

	if last := eng.countWorkerRun("w1", 1); last {
		t.Fatal("A 登记后仍有在飞 run，不该报 idle")
	}
	if last := eng.countWorkerRun("w1", 1); last {
		t.Fatal("B 登记后不该报 idle")
	}

	// A 先结束：还有一个在飞 → 不写画布状态。
	eng.finalizeRun(&loopdao.LoopRun{ID: "run-a", WorkerID: "w1"}, loop, "", eng.countWorkerRun("w1", -1))
	if len(loops.statuses) != 0 {
		t.Fatalf("仍有在飞 run 时不该写画布状态，实际写了 %v", loops.statuses)
	}
	if runs.updates != 1 {
		t.Fatalf("run 记录本身必须收口（updates=%d）", runs.updates)
	}

	// B 结束：最后一个在飞 → 收回 idle。
	eng.finalizeRun(&loopdao.LoopRun{ID: "run-b", WorkerID: "w1"}, loop, "", eng.countWorkerRun("w1", -1))
	if len(loops.statuses) != 1 || loops.statuses[0] != loopdao.LoopStatusIdle {
		t.Fatalf("最后一个 run 结束应写一次 idle，实际 %v", loops.statuses)
	}
	// 计数归零后必须删 key，否则 workerRuns 随 worker 数无界增长。
	if _, ok := eng.workerRuns["w1"]; ok {
		t.Fatal("在飞计数归零后应删除该 worker 的 key")
	}
}

// TestLoopStatusIdleForSingleRun 验证单 run（绝大多数场景）行为不变：结束即 idle。
func TestLoopStatusIdleForSingleRun(t *testing.T) {
	loops := &statusLoopDao{}
	eng := &Engine{deps: Deps{Loops: loops, Runs: &finalizeRunDao{}}, params: Params{RunRetention: 20}}
	loop := &loopdao.AgentLoop{WorkerID: "w2", Status: loopdao.LoopStatusRunning}
	eng.finalizeRun(&loopdao.LoopRun{ID: "r", WorkerID: "w2"}, loop, loopdao.LoopStatusError, eng.countWorkerRun("w2", -1))
	if len(loops.statuses) != 1 || loops.statuses[0] != loopdao.LoopStatusIdle {
		t.Fatalf("单 run 结束应置 idle，实际 %v", loops.statuses)
	}
}
