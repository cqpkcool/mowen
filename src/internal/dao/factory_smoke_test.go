package dao

import (
	"path/filepath"
	"strconv"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// TestFactorySmoke 冒烟测试：覆盖 worker / session / message / task / model_configs 的核心路径，
// 对齐 Java 版 DaoFactory.main 的断言。
func TestFactorySmoke(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "worker.db")
	f, err := NewFactory(dbPath)
	if err != nil {
		t.Fatalf("NewFactory 失败: %v", err)
	}
	defer f.Close()

	// --- worker ---
	w := &services.Worker{Name: "冒烟-" + common.IDOf("t"), SystemPrompt: "你是一个本地助手", WorkingDir: ".mowen/workspace"}
	created, err := f.Workers.Create(w)
	if err != nil {
		t.Fatalf("create worker 失败: %v", err)
	}
	t.Logf("create worker  -> %s / %s", created.ID, created.Name)

	if got, gerr := f.Workers.FindByID(created.ID); gerr != nil {
		t.Fatalf("FindByID 错误: %v", gerr)
	} else if got == nil {
		t.Fatalf("FindByID 返回 nil")
	}

	// --- session ---
	sid := common.DefaultSession(created.ID)
	if _, err = f.Sessions.Ensure(sid, created.ID, "默认会话", "agent"); err != nil {
		t.Fatalf("ensure session 失败: %v", err)
	}
	cnt := f.Sessions.CountByWorker(created.ID)
	if cnt != 1 {
		t.Fatalf("有效会话数=%d, 期望 1", cnt)
	}
	t.Logf("ensure session -> %s, 有效会话数=%d", sid, cnt)

	// --- message ---
	// 对齐 Java 版 MessageRow.inContext=true 字段默认值：真实调用方都会显式设置 InContext。
	m := &services.MessageRow{SessionID: sid, Role: "user", Content: "你好", InContext: true}
	f.Conversations.AppendMessage(m)
	ctx, err := f.Conversations.ListContext(sid, 0, 0)
	if err != nil {
		t.Fatalf("listContext 失败: %v", err)
	}
	if len(ctx) != 1 || ctx[0].Seq != 1 {
		t.Fatalf("上下文条数=%d, seq=%d, 期望 1/1", len(ctx), safeSeq(ctx))
	}
	t.Logf("append message -> seq=%d, 上下文条数=%d", ctx[0].Seq, len(ctx))

	// --- 软删：父行仍在，在途写入不应触发外键错误 ---
	if err = f.Sessions.Delete(sid); err != nil {
		t.Fatalf("delete session 失败: %v", err)
	}
	after, _ := f.Sessions.FindByID(sid)
	if after == nil || !after.Deleted() {
		t.Fatalf("软删后 FindByID 应为已删除状态")
	}
	m2 := &services.MessageRow{SessionID: sid, Role: "assistant", Content: "软删后的在途落库", InContext: true}
	f.Conversations.AppendMessage(m2)
	hist, err := f.Conversations.ListHistory(sid, 0, 0)
	if err != nil {
		t.Fatalf("listHistory 失败: %v", err)
	}
	if len(hist) != 2 {
		t.Fatalf("软删后在途落库失败, 历史条数=%d, 期望 2", len(hist))
	}
	t.Logf("soft delete    -> status=%s, 在途落库仍成功=%v", after.Status, len(hist) == 2)

	// --- task 任务表（生产者→消费者）---
	tid := f.Tasks.Insert(created.ID, sid, "任务A", "[]", "[]", "agent")
	if tid == "" {
		t.Fatalf("task insert 返回空 id")
	}
	claimed := f.Tasks.ClaimOldest(created.ID, sid)
	if claimed == nil || claimed.ID != tid {
		t.Fatalf("claimOldest 未取到预期任务")
	}
	if claimed.Status != services.TaskRunning {
		t.Fatalf("claim 后状态=%s, 期望 running", claimed.Status)
	}
	f.Tasks.MarkDone(tid)
	// 续跑：interrupted 不应再包含已 done
	if inter := f.Tasks.ListInterrupted(); len(inter) != 0 {
		t.Fatalf("interrupted 含已 done 任务, 数量=%d", len(inter))
	}
	t.Logf("task           -> claim+done ok, interrupted=%d", len(f.Tasks.ListInterrupted()))

	// --- model_configs / global_default（内置种子 + 下游 LLM）---
	mcs, err := f.ModelConfigs.List()
	if err != nil {
		t.Fatalf("list model configs 失败: %v", err)
	}
	if len(mcs) < 3 {
		t.Fatalf("内置模型配置数量=%d, 期望≥3", len(mcs))
	}
	// 确认下游 LLM 端点在种子中
	foundDownstream := false
	for _, mc := range mcs {
		if mc.BaseURL == "http://192.168.8.223:8883/v1" {
			foundDownstream = true
		}
	}
	if !foundDownstream {
		t.Fatalf("未找到下游 LLM 端点 http://192.168.8.223:8883/v1")
	}
	g, err := f.ModelConfigs.GetGlobalDefault()
	if err != nil || g == nil {
		t.Fatalf("getGlobalDefault 失败: %v", err)
	}
	if g.BaseURL == "" || g.Model == "" {
		t.Fatalf("全局默认模型配置不完整: %+v", g)
	}
	t.Logf("model_configs  -> 种子数=%d, 全局默认=%s/%s @ %s", len(mcs), g.Provider, g.Model, g.BaseURL)

	// --- role_presets 内置种子 ---
	// 断言「恰好等于声明的那几个」而不是「≥N」：对齐式播种之后新库里不该有第 4 行，
	// 写 ≥N 就等于放过了「播种又漏插了一条」这种最可能的回归。
	rps, err := f.RolePresets.List()
	if err != nil {
		t.Fatalf("list role presets 失败: %v", err)
	}
	declared := impl.BuiltInRolePresets()
	declaredNames := make(map[string]bool, len(declared))
	for _, p := range declared {
		declaredNames[p.Name] = true
	}
	if len(rps) != len(declaredNames) {
		t.Fatalf("内置角色预设数量=%d, 期望=%d", len(rps), len(declaredNames))
	}
	for _, p := range rps {
		if !declaredNames[p.Name] {
			t.Fatalf("出现未声明的角色预设: %q（内置种子应恰好是声明的那几个）", p.Name)
		}
	}
	t.Logf("role_presets   -> 种子数=%d", len(rps))

	// --- 删除 worker ---
	if err = f.Workers.Delete(created.ID); err != nil {
		t.Fatalf("delete worker 失败: %v", err)
	}
	if list, _ := f.Workers.List(); len(list) != 0 {
		t.Fatalf("删除 worker 后剩余 %d 个, 期望 0", len(list))
	}
	t.Log("delete worker  -> OK")
	t.Log("OK -> dao 模块冒烟通过 (" + dbPath + ")")
}

func safeSeq(rows []*services.MessageRow) int {
	if len(rows) == 0 {
		return -1
	}
	return rows[0].Seq
}

// TestListPaging 验证 ListHistory / ListContext 的 limit/offset 分页（E6）。
// limit<=0 返回全部；offset>=0 跳过前 N 条；按 seq 升序。
func TestListPaging(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "paging.db")
	f, err := NewFactory(dbPath)
	if err != nil {
		t.Fatalf("NewFactory 失败: %v", err)
	}
	defer f.Close()

	w := &services.Worker{Name: "分页-" + common.IDOf("t"), WorkingDir: ".mowen/workspace"}
	created, err := f.Workers.Create(w)
	if err != nil {
		t.Fatalf("create worker 失败: %v", err)
	}
	sid := common.DefaultSession(created.ID)
	if _, err = f.Sessions.Ensure(sid, created.ID, "默认会话", "agent"); err != nil {
		t.Fatalf("ensure session 失败: %v", err)
	}

	// 写入 5 条 in_context=1 消息（user/assistant 交替），seq 1..5
	for i := 1; i <= 5; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		f.Conversations.AppendMessage(&services.MessageRow{
			SessionID: sid, Role: role, Content: "msg-" + itoaP(i), InContext: true,
		})
	}
	// 额外一条 in_context=0（不进上下文）
	f.Conversations.AppendMessage(&services.MessageRow{
		SessionID: sid, Role: "user", Content: "out-of-context", InContext: false,
	})

	// ListHistory 全部 = 6 条
	all, err := f.Conversations.ListHistory(sid, 0, 0)
	if err != nil {
		t.Fatalf("ListHistory 全量失败: %v", err)
	}
	if len(all) != 6 {
		t.Fatalf("ListHistory 全量条数=%d, 期望 6", len(all))
	}

	// ListHistory limit=2 -> 前 2 条（seq 1,2）
	p2, _ := f.Conversations.ListHistory(sid, 2, 0)
	if len(p2) != 2 || p2[0].Seq != 1 || p2[1].Seq != 2 {
		t.Fatalf("ListHistory limit=2 期望 seq[1,2], 实际=%v", seqs(p2))
	}
	// ListHistory limit=2 offset=2 -> seq 3,4
	p22, _ := f.Conversations.ListHistory(sid, 2, 2)
	if len(p22) != 2 || p22[0].Seq != 3 || p22[1].Seq != 4 {
		t.Fatalf("ListHistory limit=2 offset=2 期望 seq[3,4], 实际=%v", seqs(p22))
	}
	// ListHistory limit=2 offset=10 -> 越界空
	over, _ := f.Conversations.ListHistory(sid, 2, 10)
	if len(over) != 0 {
		t.Fatalf("ListHistory offset 越界期望空, 实际=%d", len(over))
	}

	// ListContext 仅 in_context=1 = 5 条
	cAll, _ := f.Conversations.ListContext(sid, 0, 0)
	if len(cAll) != 5 {
		t.Fatalf("ListContext 全量条数=%d, 期望 5", len(cAll))
	}
	c1, _ := f.Conversations.ListContext(sid, 1, 0)
	if len(c1) != 1 || c1[0].Seq != 1 {
		t.Fatalf("ListContext limit=1 期望 seq[1], 实际=%v", seqs(c1))
	}
	c12, _ := f.Conversations.ListContext(sid, 1, 1)
	if len(c12) != 1 || c12[0].Seq != 2 {
		t.Fatalf("ListContext limit=1 offset=1 期望 seq[2], 实际=%v", seqs(c12))
	}
	t.Log("OK -> ListHistory/ListContext 分页验证通过")
}

func itoaP(n int) string { return strconv.FormatInt(int64(n), 10) }

func seqs(rows []*services.MessageRow) []int {
	out := make([]int, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Seq)
	}
	return out
}
