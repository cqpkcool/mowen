package groupchat

// 群聊核心逻辑单测：@提及规则、选人规则、账本 round-trip。
// 这些判据把 DS-Bot 的行为钉住，防止后续「顺手优化」把语义改歪。

import (
	"database/sql"
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	_ "modernc.org/sqlite"
)

func TestMentionsBasic(t *testing.T) {
	members := []memberAt{{ID: "w1", Name: "开发1"}, {ID: "w2", Name: "ps_designer"}, {ID: "w3", Name: "新 Bot 2"}}
	cases := []struct {
		text    string
		wantIDs []string
		wantAll bool
	}{
		{"@开发1 看一下", []string{"w1"}, false},
		{"@ps_designer 和 @开发1 都来", []string{"w2", "w1"}, false},
		{"@新 Bot 2 开工", []string{"w3"}, false},
		{"@所有人 集合", nil, true},
		{"@all 集合", nil, true},
		{"邮箱 a@b.com 不算", nil, false},
		{"链接 [x](http://a/@开发1) 不算", nil, false},
		{"代码 `@开发1` 不算", nil, false},
	}
	for _, tc := range cases {
		ids, all := MentionsIn(tc.text, members)
		if all != tc.wantAll {
			t.Errorf("%q: all=%v want %v", tc.text, all, tc.wantAll)
			continue
		}
		if strings.Join(ids, ",") != strings.Join(tc.wantIDs, ",") {
			t.Errorf("%q: ids=%v want %v", tc.text, ids, tc.wantIDs)
		}
	}
}

func TestNameProblem(t *testing.T) {
	if NameProblem("all") == "" || NameProblem("user") == "" || NameProblem("") == "" {
		t.Error("保留名/空名应被拒")
	}
	if NameProblem("开发1") != "" {
		t.Error("正常成员名应通过")
	}
}

type fakeResolver struct{ names map[string]string }

func (f *fakeResolver) WorkerName(id string) string {
	if n, ok := f.names[id]; ok {
		return n
	}
	return id
}
func (f *fakeResolver) WorkerExists(id string) bool {
	_, ok := f.names[id]
	return ok
}

func TestOpeningCallAdminMode(t *testing.T) {
	g := &Group{Mode: ModeAdmin, AdminID: "w1", Members: []string{"w1", "w2", "w3"}}
	r := &fakeResolver{names: map[string]string{"w1": "A", "w2": "B", "w3": "C"}}
	// 用户普通消息 → 只叫管理员
	call := openingCall(g, userLine("用户说点什么"), r)
	if len(call.Speakers) != 1 || call.Speakers[0].WorkerID != "w1" {
		t.Fatalf("admin 模式普通消息应只叫管理员，实际 %+v", call.Speakers)
	}
	// 用户 @w2 → 只叫 w2，并行
	call = openingCall(g, userLine("@B 开工"), r)
	if len(call.Speakers) != 1 || call.Speakers[0].WorkerID != "w2" || call.Ordered {
		t.Fatalf("@点名应只叫被点的人且并行，实际 %+v ordered=%v", call.Speakers, call.Ordered)
	}
	// 成员 @all → 无效（只有管理员能叫全员），退回管理员模式
	call = openingCall(g, &Line{Who: "B", WorkerID: "w2", Text: "@all 都来", Kind: LineKindMember}, r)
	if len(call.Speakers) == 2 { // 不应叫全员
		t.Fatalf("成员 @all 应无效，实际叫了 %d 人", len(call.Speakers))
	}
	// 管理员 @all → 叫全员
	call = openingCall(g, &Line{Who: "A", WorkerID: "w1", Text: "@all 都来", Kind: LineKindMember}, r)
	if len(call.Speakers) != 2 {
		t.Fatalf("管理员 @all 应叫另外 2 人，实际 %d", len(call.Speakers))
	}
}

func TestOpeningCallEveryoneMode(t *testing.T) {
	g := &Group{Mode: ModeEveryone, AdminID: "w1", Members: []string{"w3", "w1", "w2"}}
	r := &fakeResolver{names: map[string]string{"w1": "A", "w2": "B", "w3": "C"}}
	call := openingCall(g, userLine("大家聊聊"), r)
	if !call.Ordered || len(call.Speakers) != 3 {
		t.Fatalf("everyone 模式应全员轮流(ordered)，实际 %+v ordered=%v", call.Speakers, call.Ordered)
	}
	if call.Speakers[0].WorkerID != "w1" {
		t.Fatalf("everyone 模式管理员应第一个，实际 %s", call.Speakers[0].WorkerID)
	}
}

// captureRunner 只记下「谁、拿哪段话、在哪个会话里」被叫起来，arthropod 不跑真画布。
type captureRunner struct {
	workerID string
	task     string
	session  string
	opts     loopsvc.RunOptions
}

func (f *captureRunner) RunForWorker(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error) {
	f.workerID, f.task, f.session, f.opts = workerID, task, chatSessionID, opts
	return &loopdao.LoopRun{LastOutput: "收到"}, nil
}

func TestMemberTurnUsesItsOwnWorkerAndSession(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	store := NewStore(db)
	if err := store.EnsureSchema(); err != nil {
		t.Fatal(err)
	}
	g := NewGroup("g1", "测试群", ModeAdmin, "w1", "公告", []string{"w1", "w2"}, nowMs())
	if err := store.CreateGroup(g); err != nil {
		t.Fatal(err)
	}
	runner := &captureRunner{}
	e := NewEngine(store, &fakeResolver{names: map[string]string{"w1": "A", "w2": "B"}}, runner, nil)
	r := &Round{ID: "gr1", GroupID: "g1", StartSeq: 1, Batches: map[string]*Batch{}, abort: make(chan struct{})}
	defer close(r.abort)
	s := &Slot{WorkerID: "w2", Name: "B", Status: SlotWaiting}
	e.runMemberTurn(g, r, s)

	if runner.workerID != "w2" {
		t.Errorf("成员回合跑错了 worker: %q", runner.workerID)
	}
	if runner.session != "gc-g1-w-w2" {
		t.Errorf("群成员没有用独立 session: %q", runner.session)
	}
	if !strings.Contains(runner.task, "Group notice") || !strings.Contains(runner.task, "公告") {
		t.Errorf("群上下文没进提示词: %q", runner.task)
	}
	if runner.opts.CancelKey != "gc-gr1-w2" {
		t.Errorf("取消寻址没带群轮次和 worker: %q", runner.opts.CancelKey)
	}
	if s.Status != SlotPosted {
		t.Errorf("正常 reply 应落 posted，实际 %s", s.Status)
	}
	lines, _ := store.LinesSince("g1", 0, 0)
	if len(lines) != 1 || lines[0].Kind != LineKindMember || lines[0].Text != "收到" {
		t.Errorf("成员回复没进账本: %+v", lines)
	}
}

// scriptedRunner 按给定 run 返回，用来覆盖「模型失败 / 被中止」等 RunForWorker 非 done 终态。
// 真实引擎同步路径失败时 err 也为 nil（见 engine_run.go startRun 的 return run, nil），
// 所以这里的 err 恒为 nil 才是对真实行为的忠实模拟。
type scriptedRunner struct {
	run *loopdao.LoopRun
}

func (f *scriptedRunner) RunForWorker(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error) {
	return f.run, nil
}

// TestFailedRunIsNotSilentPass 钉住「群聊全静默 PASS」根因：
// 模型失败时 run.Status=error / LastOutput 空，err==nil，绝不能写成 pass。
func TestFailedRunIsNotSilentPass(t *testing.T) {
	db, _ := sql.Open("sqlite", ":memory:")
	defer db.Close()
	db.SetMaxOpenConns(1)
	store := NewStore(db)
	if err := store.EnsureSchema(); err != nil {
		t.Fatal(err)
	}
	g := NewGroup("g1", "测试群", ModeAdmin, "w1", "", []string{"w1", "w2"}, nowMs())
	_ = store.CreateGroup(g)

	runner := &scriptedRunner{run: &loopdao.LoopRun{Status: loopdao.LoopStatusError, ErrorMsg: "模型连不上"}}
	e := NewEngine(store, &fakeResolver{names: map[string]string{"w1": "A", "w2": "B"}}, runner, nil)
	r := &Round{ID: "gr1", GroupID: "g1", StartSeq: 1, Batches: map[string]*Batch{}, abort: make(chan struct{})}
	defer close(r.abort)
	s := &Slot{WorkerID: "w2", Name: "B", Status: SlotWaiting}
	e.runMemberTurn(g, r, s)

	if s.Status != SlotFailed {
		t.Fatalf("失败 run 应记 failed，实际 %s", s.Status)
	}
	lines, _ := store.LinesSince("g1", 0, 0)
	if len(lines) != 1 || lines[0].Kind != LineKindFailed || !strings.Contains(lines[0].Text, "模型连不上") {
		t.Fatalf("失败原因必须上账本让用户看见，实际 %+v", lines)
	}
}

// TestAbortedRunIsNotPass aborted 但没有用户取消信号时记 failed，绝不记 pass。
// （用户主动停群→left 的分支由 isClosed 单测覆盖，这里避开 goroutine 竞态。）
func TestAbortedRunIsNotPass(t *testing.T) {
	db, _ := sql.Open("sqlite", ":memory:")
	defer db.Close()
	db.SetMaxOpenConns(1)
	store := NewStore(db)
	_ = store.EnsureSchema()
	g := NewGroup("g1", "测试群", ModeAdmin, "w1", "", []string{"w1", "w2"}, nowMs())
	_ = store.CreateGroup(g)

	runner := &scriptedRunner{run: &loopdao.LoopRun{Status: loopdao.LoopStatusAborted}}
	e := NewEngine(store, &fakeResolver{names: map[string]string{"w1": "A", "w2": "B"}}, runner, nil)
	r := &Round{ID: "gr1", GroupID: "g1", StartSeq: 1, Batches: map[string]*Batch{}, abort: make(chan struct{})}
	defer close(r.abort)
	s := &Slot{WorkerID: "w2", Name: "B", Status: SlotWaiting}
	e.runMemberTurn(g, r, s)

	if s.Status == SlotPassed {
		t.Fatalf("被中止的 run 绝不能记 pass，实际 %s", s.Status)
	}
	lines, _ := store.LinesSince("g1", 0, 0)
	for _, l := range lines {
		if l.Kind == LineKindPass {
			t.Fatalf("被中止的 run 不能产生 pass 账本行: %+v", lines)
		}
	}
}

// TestIsClosed 覆盖 isClosed 三态，钉住「用户停群→left」判定的地基。
func TestIsClosed(t *testing.T) {
	if isClosed(nil) {
		t.Error("nil 通道应视为未关")
	}
	ch := make(chan struct{})
	if isClosed(ch) {
		t.Error("未关通道应为 false")
	}
	close(ch)
	if !isClosed(ch) {
		t.Error("已关通道应为 true")
	}
}

// TestPassReplyStrict PASS 判定只认整条，不吞正常回复。
func TestPassReplyStrict(t *testing.T) {
	yes := []string{"[PASS]", "[pass]", "  [PASS]  ", "[PASS]。", "[PASS],"}
	for _, s := range yes {
		if !isPassReply(s) {
			t.Errorf("%q 应判为 PASS", s)
		}
	}
	no := []string{"[PASS]，不过我补充一句", "先 [PASS] 再说", "收到", ""}
	for _, s := range no {
		if isPassReply(s) {
			t.Errorf("%q 不应判为 PASS", s)
		}
	}
}

func TestSessionOfIsIsolatedPerGroupAndWorker(t *testing.T) {
	want := map[string]string{
		"g1|w1": "gc-g1-w-w1",
		"g1|w2": "gc-g1-w-w2",
		"g2|w1": "gc-g2-w-w1",
	}
	seen := map[string]bool{}
	for key, expect := range want {
		parts := strings.Split(key, "|")
		got := sessionOf(parts[0], parts[1])
		if got != expect {
			t.Errorf("sessionOf(%s)=%q want %q", key, got, expect)
		}
		if seen[got] {
			t.Errorf("两个成员/群撞了同一个会话 %q：上下文会串台", got)
		}
		seen[got] = true
	}
}

// userLine 造一条用户发言（测试用辅助）。
func userLine(text string) *Line {
	return &Line{Who: "User", Kind: LineKindAnchor, Text: text}
}

func TestStoreRoundTrip(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	s := NewStore(db)
	if err := s.EnsureSchema(); err != nil {
		t.Fatal(err)
	}
	g := NewGroup("g1", "测试群", ModeAdmin, "w1", "公告", []string{"w1", "w2"}, nowMs())
	if err := s.CreateGroup(g); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetGroup("g1")
	if err != nil || got == nil || got.Name != "测试群" || len(got.Members) != 2 {
		t.Fatalf("GetGroup round-trip 失败: g=%+v err=%v", got, err)
	}
	l1, _ := s.AppendLine(&Line{GroupID: "g1", Who: "User", Text: "hi"})
	l2, _ := s.AppendLine(&Line{GroupID: "g1", Who: "A", WorkerID: "w1", Kind: LineKindMember, Text: "hello"})
	if l1.Seq != 1 || l2.Seq != 2 {
		t.Fatalf("seq 不对: %d %d", l1.Seq, l2.Seq)
	}
	lines, _ := s.LinesSince("g1", 0, 0)
	if len(lines) != 2 || lines[0].Text != "hi" || lines[1].Text != "hello" {
		t.Fatalf("LinesSince 失败: %+v", lines)
	}
	if err := s.DeleteGroup("g1"); err != nil {
		t.Fatal(err)
	}
	got2, _ := s.GetGroup("g1")
	if got2 != nil {
		t.Error("删群后还能读到")
	}
}
