package impl

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件盯 T-16 / T-17 在记忆层的接线：
//   - 一条消息 = 一次 AppendMessageTx（三条写打包进事务后，记忆层不得再自己补 touch）；
//   - 增量计数器不能退化（每条消息回库 COUNT 一次等于把优化还回去）；
//   - 任务登记按会话分键（单槽位会让并发会话的消息互相串号）。
//
// 以及 T-23：冷启动那次 COUNT 不许抱着进程单例的 s.mu（见 TestColdCountDoesNotBlockOtherSessions）。

// recRow 一次 AppendMessageTx 的入参快照。
type recRow struct {
	sessionID string
	taskID    string
	role      string
	content   string
	count     int // 调用方给该会话写的 message_count
}

// fakeConv 只实现本文件用到的方法：其余方法走嵌入的 nil 接口，一旦被调用即 panic（fail fast）。
type fakeConv struct {
	daosvc.IConversationDao

	mu      sync.Mutex
	rows    []recRow
	dbRows  map[string]int // sessionID → 库里现有行数，给 CountBySession 一个确定值
	countQ  int            // CountBySession 调用次数：增量计数器有没有退化只看它
	cleared []string

	// 冷启动探库要能被用例卡住：T-23 的判据靠它证明「进程单例的 s.mu 没被跨 SQLite I/O 抱走」。
	// 两者都是 nil = 不拦，本文件其他用例的行为一字不动。
	countEnter   chan struct{} // 非空：探库进入时往里投一次（缓冲 1）
	countUnblock chan struct{} // 非空：探库阻塞直到它被 close

	// 写失败要能注入：AppendUser 的返回值是调用方「本轮这句已落库」的唯一读数，
	// 而 DAO 的错误在记忆层会被吞掉（只记日志），没有这一格就没人能量到它。
	// nil = 不拦，本文件其他用例的行为一字不动。
	writeErr error
}

func newFakeConv() *fakeConv {
	return &fakeConv{dbRows: map[string]int{}}
}

// newGatedFakeConv 让 CountBySession 停在库里，直到用例 close(unblock)。
func newGatedFakeConv() *fakeConv {
	return &fakeConv{dbRows: map[string]int{},
		countEnter: make(chan struct{}, 1), countUnblock: make(chan struct{})}
}

func (f *fakeConv) CountBySession(sessionID string) int {
	f.mu.Lock()
	f.countQ++
	n := f.dbRows[sessionID]
	f.mu.Unlock()
	if f.countEnter != nil {
		select {
		case f.countEnter <- struct{}{}:
		default: // 第二次冷启动（不该发生，由用例断言兜）不卡住自己
		}
	}
	if f.countUnblock != nil {
		<-f.countUnblock
	}
	return n
}

func (f *fakeConv) AppendMessageTx(m *daosvc.MessageRow, messageCount int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writeErr != nil {
		return f.writeErr
	}
	f.rows = append(f.rows, recRow{m.SessionID, m.TaskID, m.Role, m.Content, messageCount})
	f.dbRows[m.SessionID]++
	return nil
}

func (f *fakeConv) ClearSession(sessionID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dbRows[sessionID] = 0
	f.cleared = append(f.cleared, sessionID)
}

func (f *fakeConv) snapshot() (rows []recRow, countQ int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recRow(nil), f.rows...), f.countQ
}

// probeCount 读探库次数（不带 gate，供并发用例轮询）。
func (f *fakeConv) probeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.countQ
}

// waitForExtraProbe 轮询到「多出来的一次探库」为止，或预算用完。
//
// 为什么只能轮询而不是等一个信号：正确的形状下第二条消息**不会**去探库，
// 用例就没有可等的东西 —— 这类「断言某件事没发生」只能给它一段时间。
// 时间给得不心虚的理由是另一半：变异形状下乙离探库只隔一次函数调用，几十毫秒就到。
func (f *fakeConv) waitForExtraProbe(want int, budget time.Duration) int {
	deadline := time.Now().Add(budget)
	for {
		if n := f.probeCount(); n >= want || time.Now().After(deadline) {
			return n
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// fakeSessions 只为了接住 Clear 里那次 Touch。
type fakeSessions struct {
	daosvc.IWorkerSessionDao

	mu        sync.Mutex
	touches   map[string]int
	lastCount map[string]int
}

func newFakeSessions() *fakeSessions {
	return &fakeSessions{touches: map[string]int{}, lastCount: map[string]int{}}
}

func (f *fakeSessions) Touch(sessionID string, messageCount int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touches[sessionID]++
	f.lastCount[sessionID] = messageCount
	return nil
}

func (f *fakeSessions) snapshot(sessionID string) (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.touches[sessionID], f.lastCount[sessionID]
}

// ask 本文件专用的便捷入口：AppendUser 的完整签名要带图片/附件，这里只关心落库链路与键。
func (store *SqliteMemoryStore) ask(sessionID, text string) {
	store.AppendUser(sessionID, text, nil, nil)
}

// TestPersistWritesEachMessageOnce 一条消息只该有**一次** DAO 调用：
// 三条写打包进 AppendMessageTx 之后，记忆层若再补 AppendChatLog / Touch 就是双份展示行与双份触碰。
func TestPersistWritesEachMessageOnce(t *testing.T) {
	conv, sess := newFakeConv(), newFakeSessions()
	s := NewSqliteMemoryStore(conv, sess)

	s.ask("s1", "问")
	s.AppendAssistant("s1", &model.ChatResponse{Content: "答"})
	s.AppendNotice("s1", "提示")

	rows, countQ := conv.snapshot()
	if len(rows) != 3 {
		t.Fatalf("3 条消息应有 3 次事务写入，实际 %d", len(rows))
	}
	for i, want := range []struct {
		role    string
		content string
		count   int
	}{
		{model.RoleUser, "问", 1},
		{model.RoleAssistant, "答", 2},
		{model.RoleNotice, "提示", 3},
	} {
		if rows[i].role != want.role || rows[i].content != want.content {
			t.Fatalf("第 %d 行内容错: role=%q content=%q，期望 %q/%q",
				i+1, rows[i].role, rows[i].content, want.role, want.content)
		}
		if rows[i].count != want.count {
			t.Fatalf("第 %d 行的 message_count=%d，期望 %d（无基线那次要含本条）",
				i+1, rows[i].count, want.count)
		}
	}
	if countQ != 1 {
		t.Fatalf("CountBySession 被调 %d 次，期望 1：每条消息回库 COUNT 就是 N+1 回归", countQ)
	}
	if n, _ := sess.snapshot("s1"); n != 0 {
		t.Fatalf("记忆层又直接 Touch 了会话行 %d 次：触碰已进事务，这里补就是双写", n)
	}
}

// TestTaskIDIsScopedPerSession 任务登记必须按会话分键。
// 单一全局槽位在这条用眼下当场变红：s2 的消息会挂到 s1 的任务上。
func TestTaskIDIsScopedPerSession(t *testing.T) {
	conv := newFakeConv()
	s := NewSqliteMemoryStore(conv, newFakeSessions())

	s.SetTaskID("s1", "t-A")
	s.SetTaskID("s2", "t-B")
	s.ask("s1", "一")
	s.ask("s2", "二")
	s.AppendTool("s1", "call-1", "read_file", "内容")

	rows, _ := conv.snapshot()
	want := []struct {
		session string
		task    string
	}{
		{"s1", "t-A"}, {"s2", "t-B"}, {"s1", "t-A"},
	}
	if len(rows) != len(want) {
		t.Fatalf("应写 3 行，实际 %d", len(rows))
	}
	for i, w := range want {
		if rows[i].sessionID != w.session || rows[i].taskID != w.task {
			t.Fatalf("第 %d 行串号: (session=%q task=%q)，期望 (%q %q)",
				i+1, rows[i].sessionID, rows[i].taskID, w.session, w.task)
		}
	}
	if got := s.TaskIDFor("ghost"); got != "" {
		t.Fatalf("未登记会话应返回空串，实际 %q", got)
	}

	// 撤销登记后落库的消息不得还挂着旧任务
	s.SetTaskID("s1", "")
	if got := s.TaskIDFor("s1"); got != "" {
		t.Fatalf("SetTaskID(sid,\"\") 应撤销登记，实际仍是 %q", got)
	}
	s.ask("s1", "三")
	rows, _ = conv.snapshot()
	if rows[len(rows)-1].taskID != "" {
		t.Fatalf("撤销登记后落库仍带 taskID=%q", rows[len(rows)-1].taskID)
	}
}

// TestConcurrentSessionsNeverShareTaskID 跨 worker 的 run 是真并发的（闸门只在 worker 内串行），
// 所以「登记 + 读取」这条链必须能在并发下保持每个会话对得上自己的任务。
func TestConcurrentSessionsNeverShareTaskID(t *testing.T) {
	const sessions, perSession = 8, 25
	conv := newFakeConv()
	s := NewSqliteMemoryStore(conv, newFakeSessions())

	var wg sync.WaitGroup
	for i := 0; i < sessions; i++ {
		sid := fmt.Sprintf("s-%d", i)
		s.SetTaskID(sid, "task-"+sid)
		wg.Add(1)
		go func(sid string) {
			defer wg.Done()
			for j := 0; j < perSession; j++ {
				s.ask(sid, fmt.Sprintf("%s-%d", sid, j))
			}
		}(sid)
	}
	wg.Wait()

	rows, countQ := conv.snapshot()
	if len(rows) != sessions*perSession {
		t.Fatalf("应写 %d 行，实际 %d", sessions*perSession, len(rows))
	}
	seen := map[string]int{}
	for _, r := range rows {
		if r.taskID != "task-"+r.sessionID {
			t.Fatalf("串号：会话 %s 的消息挂到了 %q", r.sessionID, r.taskID)
		}
		seen[r.sessionID]++
		if r.count < 1 || r.count > perSession {
			t.Fatalf("会话 %s 的 message_count 跳出 1..%d 区间: %d", r.sessionID, perSession, r.count)
		}
	}
	if len(seen) != sessions {
		t.Fatalf("只有 %d 个会话写进去了", len(seen))
	}
	if countQ > sessions {
		t.Fatalf("CountBySession 被调 %d 次，每会话最多 1 次（基线没写回就是 N+1 回归）", countQ)
	}
}

// TestClearDropsPerSessionState Clear 之后两个按会话的状态都得归零：
// counts 留着会让新消息从一条不存在的基线往上加，taskIDs 留着则指向已删数据的任务。
func TestClearDropsPerSessionState(t *testing.T) {
	conv, sess := newFakeConv(), newFakeSessions()
	s := NewSqliteMemoryStore(conv, sess)

	s.SetTaskID("s1", "t-A")
	s.ask("s1", "一")
	s.ask("s1", "二")
	s.Clear("s1")

	if got := s.TaskIDFor("s1"); got != "" {
		t.Fatalf("Clear 后任务登记还在: %q", got)
	}
	s.ask("s1", "三")

	rows, countQ := conv.snapshot()
	if len(rows) != 3 {
		t.Fatalf("应有 3 次写入，实际 %d", len(rows))
	}
	if countQ != 2 {
		t.Fatalf("CountBySession 被调 %d 次，期望 2（Clear 后必须重建基线）", countQ)
	}
	if rows[2].count != 1 {
		t.Fatalf("Clear 后首条消息的 message_count=%d，期望 1（旧基线没清）", rows[2].count)
	}
	if rows[2].taskID != "" {
		t.Fatalf("Clear 后落库仍带旧任务 %q", rows[2].taskID)
	}
	if n, last := sess.snapshot("s1"); n != 1 || last != 0 {
		t.Fatalf("Clear 应把会话触碰归零一次，实际 calls=%d message_count=%d", n, last)
	}
}

// TestColdCountDoesNotBlockOtherSessions T-23 判据①：冷启动那次 COUNT 不许抱着进程单例的 s.mu。
//
// 为什么只能这样证：真库里 CountBySession 要排单连接的 ds.mu（最长 busy_timeout 8 秒），
// 用例里等不到那么久，也复现不出「别的会话 Freeze」——所以夹具把探库停在库里。
// 只要 nextCount 还抱着 s.mu，另一会话的 SetTaskID 就永远进不来，2 秒足够判红。
func TestColdCountDoesNotBlockOtherSessions(t *testing.T) {
	conv := newGatedFakeConv()
	s := NewSqliteMemoryStore(conv, newFakeSessions())

	appendDone := make(chan struct{})
	go func() {
		defer close(appendDone)
		s.ask("s1", "甲")
	}()
	<-conv.countEnter // s1 的冷启动确实停在库里，基线还没建好

	setDone := make(chan struct{})
	go func() {
		defer close(setDone)
		s.SetTaskID("s2", "t2")
	}()
	select {
	case <-setDone:
	case <-time.After(2 * time.Second):
		close(conv.countUnblock) // 不放行就带着一个卡死的 goroutine 收尾，下一个用例会被它拖累
		<-appendDone
		<-setDone
		t.Fatal("另一会话的任务登记被 s1 冷启动那次 COUNT 钉住了：s.mu 还抱着 SQLite I/O")
	}

	close(conv.countUnblock)
	<-appendDone
	if got := s.TaskIDFor("s2"); got != "t2" {
		t.Fatalf("s2 的登记没落地: %q", got)
	}
	if _, countQ := conv.snapshot(); countQ != 1 {
		t.Fatalf("CountBySession 被调 %d 次，期望 1", countQ)
	}
}

// TestConcurrentColdStartProbesOnce T-23 判据②：同会话并发冷启动只探一次库，两条消息的计数不重不漏。
//
// 拆锁时最容易丢掉的就是这条：把探库挪出 s.mu 之后，若没有串行（coldMu）或没有拿到串行后的双检，
// 两条并发写会各查一次空基线、各写 1，于是 message_count 变成 {1,1} —— 总数从此永久少算一条。
func TestConcurrentColdStartProbesOnce(t *testing.T) {
	conv := newGatedFakeConv()
	s := NewSqliteMemoryStore(conv, newFakeSessions())

	appendA := make(chan struct{})
	go func() {
		defer close(appendA)
		s.ask("s1", "甲")
	}()
	<-conv.countEnter // 甲停在探库里，基线还没建好

	appendB := make(chan struct{})
	go func() {
		defer close(appendB)
		s.ask("s1", "乙")
	}()
	if n := conv.waitForExtraProbe(2, 300*time.Millisecond); n >= 2 {
		close(conv.countUnblock)
		<-appendA
		<-appendB
		t.Fatalf("CountBySession 被调 %d 次：乙没排在甲的冷启动之后，两条各算一次空基线", n)
	}

	close(conv.countUnblock)
	<-appendA
	<-appendB

	rows, countQ := conv.snapshot()
	if len(rows) != 2 {
		t.Fatalf("应写 2 行，实际 %d", len(rows))
	}
	// 乙可能是在「甲交回 coldMu 之后」才被调度的，上面那段时间窗证明不了它没重探 —— 这里再算总账。
	// 少了双检的形状就是在这一格变红的。
	if countQ != 1 {
		t.Fatalf("CountBySession 被调 %d 次，期望 1：并发冷启动各查一次会把 message_count 少算一条", countQ)
	}
	seen := map[int]bool{}
	for _, r := range rows {
		seen[r.count] = true
	}
	if !seen[1] || !seen[2] || len(seen) != 2 {
		t.Fatalf("两条消息的 message_count 应为 {1,2}，实际 %v", rows)
	}
}

// TestFence_PersistUsesOnlyTheTransaction 源码形状：persist 只能有一次 DAO 写调用。
//
// 行为用例已经能抓到「漏写展示行」，抓不到「补了一条事务外的 Touch」——
// 那条写几乎不会失败，所以只在源码层面钉一次。
func TestFence_PersistUsesOnlyTheTransaction(t *testing.T) {
	raw, err := os.ReadFile("sqlite_memory_store.go")
	if err != nil {
		t.Fatalf("读源码失败: %v", err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(src, "func (s *SqliteMemoryStore) persist(")
	if start < 0 {
		t.Fatal("找不到 persist")
	}
	end := strings.Index(src[start:], "\n}\n")
	if end < 0 {
		t.Fatal("persist 没有正常收尾")
	}
	body := src[start : start+end+3]

	if n := strings.Count(body, "AppendMessageTx("); n != 1 {
		t.Fatalf("persist 里 AppendMessageTx 出现 %d 次，期望 1", n)
	}
	for _, forbid := range []string{"sessionDao.", "AppendChatLogRow(", ".AppendMessage("} {
		if strings.Contains(body, forbid) {
			t.Fatalf("persist 里出现了 %s：事务外的补写会绕过回滚", forbid)
		}
	}
}

// TestAppendUserReportsWriteFailure AppendUser 的返回值是调用方唯一的「本轮这句已落库」读数，
// 所以 DAO 报错时必须返回空串 —— 返回一个自己生成的行 id 等于让上游把「没写进去」读成「写好了」。
//
// 后果链在那一侧：chat_session_manager.runOne 与 web/handler.persistSyncUserMessage 都按
// `!= ""` 置 UserPersisted；恒真 ⇒ model 节点不再注入任务文本，而 agent 会话侧按正文兜底也只在
// 本轮这句缺席时才补 —— 两个读数同时说谎，用户那句提问就整条静默消失。
func TestAppendUserReportsWriteFailure(t *testing.T) {
	conv, sess := newFakeConv(), newFakeSessions()
	s := NewSqliteMemoryStore(conv, sess)

	conv.writeErr = errors.New("disk I/O error")
	if id := s.AppendUser("s1", "本轮这句", nil, nil); id != "" {
		t.Fatalf("写失败仍返回行 id %q：调用方据此置 UserPersisted，本轮提问会被判成已落库", id)
	}
	if n, _ := conv.snapshot(); len(n) != 0 {
		t.Fatalf("写失败却记了 %d 行入参快照：夹具没拦住", len(n))
	}

	// 反向那一半（成功侧必须仍给 id）：只测失败会放过「永远返回空串」这种退化，
	// 而那条退化会让同步路径每轮重复注入提问。
	conv.writeErr = nil
	if id := s.AppendUser("s1", "本轮这句", nil, nil); id == "" {
		t.Fatal("写成功却返回空串：调用方会当成落库失败，本轮提问在上下文里出现两遍")
	}
}

// TestAppendUserNotFoundAlsoReportsFailure 会话行缺失那一路（CodeNotFound）原本只记一行 Warn 就吞掉，
// 它与上面那条分开钉：这一路的日志与错误码都不同，容易被「只补通用错误分支」的改动漏掉。
func TestAppendUserNotFoundAlsoReportsFailure(t *testing.T) {
	conv, sess := newFakeConv(), newFakeSessions()
	s := NewSqliteMemoryStore(conv, sess)
	conv.writeErr = common.NewBizError(common.CodeNotFound, "session gone")
	if id := s.AppendUser("missing-session", "本轮这句", nil, nil); id != "" {
		t.Fatalf("会话不存在仍返回行 id %q：这一路是最常见的落库失败形状", id)
	}
}

// TestOtherAppendsIgnoreWriteFailure 只有 user 那一侧有「已落库」读者，其余三条写保持吞错不打扰主流程。
// 这条钉的是范围，不是正确性：把它们也改成回传错误会牵动 assistant/tool/notice 的全部调用点，
// 而那三个读者一个都没有（谁都不据它改行为），改了只会多出一批必须忽略返回值的调用点。
func TestOtherAppendsIgnoreWriteFailure(t *testing.T) {
	conv, sess := newFakeConv(), newFakeSessions()
	s := NewSqliteMemoryStore(conv, sess)
	conv.writeErr = errors.New("disk I/O error")

	s.AppendNotice("s1", "提示")
	s.AppendTool("s1", "call-1", "read_file", "内容")
	s.AppendAssistant("s1", &model.ChatResponse{Content: "答"})
}
