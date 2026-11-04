package applypilot

// 第 16 轮 · N 族：错误已经到手边，那句人话却没跟着它走出来。
//
// 四件失效共用一个形状：
//   - node 脚本把「找不到表单字段：#first_name」打在 stdout，驱动只交出 exit status 1；
//   - os.Stat 的 IO／权限故障被写成「文件已不存在」；
//   - 按 id 单行读从不回问 rows.Err()，于是迭代中断等于「库里没这一行」；
//   - 投递记录库建表失败退回内存版只进日志，跨轮去重从此对着一份健忘的表说「没投过」。
// 这一族的判据都写成「那一句话必须在场／必须不在场」，因为把两种坏法并成一句正是它们的病灶。

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// ---------------------------------------------------------------- N-1：脚本的病因要跟着错误走

// TestPlaywrightDriver_SubmitPlanCarriesScriptCause 非零退出时必须把输出里那句病因并进错误。
// 脚本的 console.error 总是最后一行，所以取尾部；丢掉它，选择器改版、被验证码拦下、node 没装
// 这三种完全不同的故障在审核队列里读起来是同一句「exit status 1」。
func TestPlaywrightDriver_SubmitPlanCarriesScriptCause(t *testing.T) {
	boom := errors.New("exit status 1")
	d := &PlaywrightDriver{ScriptDir: t.TempDir()}
	d.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
		return []byte("node: internal boot noise\n找不到表单字段：#first_name\n"), boom
	})
	ctx := context.Background()
	_ = d.Open(ctx, "https://jobs.example/apply")
	_ = d.FillSelector(ctx, "#first_name", "Alen")
	err := d.SubmitPlan(ctx, "#submit_app", "application submitted")
	if err == nil {
		t.Fatal("非零退出必须回错误")
	}
	if !strings.Contains(err.Error(), "找不到表单字段：#first_name") {
		t.Fatalf("脚本点名的那一句要走进错误（口径②：降级必须点名），实得 %q", err.Error())
	}
	if !errors.Is(err, boom) {
		t.Fatalf("要包一层而不是换掉原错误（调用方还按 errors.Is 分档），实得 %v", err)
	}
	// 备注是单行文本（库里那一格、界面上那一行）：整段 stdout 原样塞进来会带换行，
	// 一条记录在队列里散成三行，读起来像坏了。
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("并进错误的输出要压成一行，实得 %q", err.Error())
	}
}

// TestPlaywrightDriver_BareFailureKeepsItsOwnWords 输出为空时不许拖一个「：」的尾巴——
// 那条空尾会把「node 没装」这类根本没起进程的失败写成一句病句。
func TestPlaywrightDriver_BareFailureKeepsItsOwnWords(t *testing.T) {
	boom := errors.New("exit status 1")
	d := &PlaywrightDriver{ScriptDir: t.TempDir()}
	d.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
		return []byte("   \n  \t \n"), boom
	})
	ctx := context.Background()
	_ = d.Open(ctx, "https://jobs.example/apply")
	err := d.SubmitPlan(ctx, "", "")
	if err == nil {
		t.Fatal("非零退出必须回错误")
	}
	if err.Error() != "exit status 1" {
		t.Fatalf("没有输出时错误逐字不变，实得 %q", err.Error())
	}
}

// TestPlaywrightDriver_SuccessWithOutputIsNotAnError 成功那一支不许把 stdout 当错误：
// Playwright 正常跑完也会打日志，无条件带输出等于「投成功了但报失败」。
func TestPlaywrightDriver_SuccessWithOutputIsNotAnError(t *testing.T) {
	d := &PlaywrightDriver{ScriptDir: t.TempDir()}
	d.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
		return []byte("submitted ok, 3 fields filled"), nil
	})
	ctx := context.Background()
	_ = d.Open(ctx, "https://jobs.example/apply")
	if err := d.SubmitPlan(ctx, "", ""); err != nil {
		t.Fatalf("退出码 0 就是成功，不许因为输出非空而报错：%v", err)
	}
}

// TestWithNodeOutputKeepsWholeRunes 尾部截断必须按 rune：按字节切会把中文截成半个字，
// 备注里出现乱码比少几个字更糟。整段输出可能是几百 KB 的 dump，所以只留尾部。
func TestWithNodeOutputKeepsWholeRunes(t *testing.T) {
	long := strings.Repeat("薪", 500) + "找不到提交按钮：#apply_now"
	err := withNodeOutput(errors.New("exit status 1"), []byte(long))
	msg := err.Error()
	if !strings.Contains(msg, "找不到提交按钮：#apply_now") {
		t.Fatalf("病因在输出尾部，必须留住，实得 %q", msg)
	}
	if !utf8.ValidString(msg) {
		t.Fatalf("截断截坏了多字节字符：%q", msg)
	}
	if !strings.HasPrefix(strings.SplitN(msg, "：", 2)[1], "…") {
		t.Errorf("超长输出要以省略号开头表明是截取的尾部：%q", msg)
	}
	if n := len([]rune(msg)); n > 300 {
		t.Errorf("错误文本要短到能进一行备注，实得 %d rune", n)
	}
}

// TestAutoPilot_Approve_NoteCarriesScriptCause 承重线：脚本那句病因要一路走到审核队列的备注。
// 用真驱动（PlaywrightDriver + 桩 runner），而不是在测试里重造一句错误——只测 helper 抓不到接线。
func TestAutoPilot_Approve_NoteCarriesScriptCause(t *testing.T) {
	dir := t.TempDir()
	orig := filepath.Join(dir, "orig.pdf")
	if err := os.WriteFile(orig, []byte("x"), 0o600); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}
	d := &PlaywrightDriver{ScriptDir: dir}
	d.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
		return []byte("提交后未检测到成功确认（可能被验证码或必填项拦下）"), errors.New("exit status 1")
	})
	repo := newMemRepo()
	c := sampleCandidate()
	c.ResumePath = orig
	_ = repo.SaveCandidate(c)
	_ = repo.SaveJob(JobPosting{ID: "j_script", Source: "greenhouse", Company: "G",
		Title: "Go 后端工程师", ApplyURL: "https://boards.greenhouse.io/acme/jobs/j_script"})
	_ = repo.SaveApplication(Application{ID: "app_script", CandidateID: c.ID, JobID: "j_script",
		Status: AppPending})
	ap := New(Deps{Registry: NewRegistry(), Browser: d, Repo: repo,
		Strategy: DefaultStrategy(), Log: discardLogger{}})
	got, err := ap.Approve(context.Background(), "app_script")
	if err == nil {
		t.Fatal("脚本没确认成功就不算投出去")
	}
	if got.Status == AppApplied {
		t.Fatalf("绝不许把「按钮点到了」记成 applied，实得 %s", got.Status)
	}
	if !strings.Contains(got.Notes, "提交后未检测到成功确认") {
		t.Fatalf("备注要带上脚本点名的那句病因，实得 %q", got.Notes)
	}
}

// ---------------------------------------------------------------- N-2：Stat 坏掉不是「文件被清走」

// TestResumePath_UnreadableFileIsNotMissingFile 「读不到」与「不存在」是两件事（第 12 轮那份
// 五档点名的最后一刀）：Stat 还能因为名字非法／没权限／IO 故障失败，那一刻文件可能在盘上
// 好好待着。说成「已不存在」会把人支去重传原件，而该查的是这一条路径为什么读不到。
func TestResumePath_UnreadableFileIsNotMissingFile(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		want    string
		notWant string
	}{
		{"盘上确实没有", "D:/no/such/rv.docx", "定制简历文件已不存在", "读不到"},
		// 名字里带 NUL：Go 在进系统调用之前就回 EINVAL，跨平台确定性，且 os.IsNotExist 为假。
		{"在但读不到", "D:/bad\x00name.docx", "定制简历文件读不到", "已不存在"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newMemRepo()
			_ = repo.SaveResumeVersion(ResumeVersion{ID: "rv_x", CandidateID: "c1",
				Format: "docx", StoragePath: tc.path})
			ap := New(Deps{Repo: repo, Log: discardLogger{}})
			c := sampleCandidate()
			c.ResumePath = "D:/orig.pdf"
			got, why := ap.resumePath("rv_x", c)
			if got != c.ResumePath {
				t.Errorf("两种坏法都该回退档案原件，实得 %q", got)
			}
			if !strings.Contains(why, tc.want) {
				t.Errorf("那句话必须是 %q，实得 %q", tc.want, why)
			}
			if strings.Contains(why, tc.notWant) {
				t.Errorf("两种坏法不许互相冒充（不该出现 %q）：%q", tc.notWant, why)
			}
		})
	}
}

// ---------------------------------------------------------------- N-3：迭代中断不是「库里没这一行」

// midwayErr 是假驱动「迭代中途坏掉」那一档的错误；midwayEOF 那档用 io.EOF（正常读到末尾）。
var midwayErr = errors.New("midway row read broke")

// midwayDriver 只回答一条查询：Rows.Next 要么正常见底（io.EOF ⇒ rows.Err() 为 nil，
// 库里真没这一行），要么半路坏掉（别的错误 ⇒ rows.Err() 回它）。
//
// 为什么自己写驱动：SQLite 的按 id 单行读不会中途坏（一次 Query 就取完），而那正是
// 「读不出来被说成不存在」这一档唯一的发生形状。没有这台假驱动，新加的那条 rows.Err()
// 支路永远没人走，改坏了也照样绿。
type midwayDriver struct{}

func (midwayDriver) Open(dsn string) (driver.Conn, error) { return midwayConn{eof: dsn == "eof"}, nil }

type midwayConn struct{ eof bool }

func (c midwayConn) Prepare(string) (driver.Stmt, error) { return midwayStmt{eof: c.eof}, nil }
func (c midwayConn) Close() error                        { return nil }
func (c midwayConn) Begin() (driver.Tx, error)           { return nil, errors.New("假驱动不支持事务") }

type midwayStmt struct{ eof bool }

func (s midwayStmt) Close() error  { return nil }
func (s midwayStmt) NumInput() int { return -1 }
func (s midwayStmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, errors.New("假驱动只回答查询")
}
func (s midwayStmt) Query([]driver.Value) (driver.Rows, error) {
	return midwayRows{eof: s.eof}, nil
}

type midwayRows struct{ eof bool }

func (r midwayRows) Columns() []string { return []string{"company"} }
func (r midwayRows) Close() error      { return nil }
func (r midwayRows) Next(dest []driver.Value) error {
	if r.eof {
		return io.EOF
	}
	dest[0] = nil
	return midwayErr
}

const midwayDriverName = "mowen-midway-rows"

func init() { sql.Register(midwayDriverName, midwayDriver{}) }

// midwayDB 开一台只回「一行都取不到」的假库：mode=eof 是正常见底，mode=broken 是半路坏。
func midwayDB(t *testing.T, mode string) *sql.DB {
	t.Helper()
	db, err := sql.Open(midwayDriverName, mode)
	if err != nil {
		t.Fatalf("开假驱动失败：%v", err)
	}
	return db
}

// TestSQLiteRepo_JobCompanyInterruptedReadIsNotMissing 每家公司上限的那一列读中断时必须回错误。
// 旧形状把中断当成「这一行不在库里」⇒ 上限少计 ⇒ 同一家被投第二遍（投出去收不回来）。
func TestSQLiteRepo_JobCompanyInterruptedReadIsNotMissing(t *testing.T) {
	r := NewSQLiteRepo(midwayDB(t, "broken"))
	comp, ok, err := r.JobCompany("j1")
	if err == nil {
		t.Fatal("迭代中途坏掉必须回错误，不许报「没这一行」")
	}
	if !errors.Is(err, midwayErr) {
		t.Fatalf("底层病因要原样上交，实得 %v", err)
	}
	if ok || comp != "" {
		t.Fatalf("读坏了不许交出值，实得 %q ok=%v", comp, ok)
	}

	// 对照：正常见底才是真的「库里没这一行」，这一支必须回 (\"\", false, nil)。
	r2 := NewSQLiteRepo(midwayDB(t, "eof"))
	if comp, ok, err := r2.JobCompany("j1"); err != nil || ok || comp != "" {
		t.Fatalf("读到末尾＝真没有（不许编造错误）：%q ok=%v err=%v", comp, ok, err)
	}
}

// ---------------------------------------------------------------- N-4：内存版记录库要每一轮点名

// TestAutoPilot_RunRound_VolatileRepoGoesHuman 投递记录库没落成持久化时，每一轮的自动提交
// 一律降级成需人工，并把那句病因带进记录备注与本轮状态。
//
// 内存版仓库的每一条读都「成功」，所以口径 A 那条「快照读不出来就转人工」的闸永远不会响——
// 跨轮去重与每家公司上限于是对着一份重启即忘的表说「没投过」，同一批职位被投第二遍。
func TestAutoPilot_RunRound_VolatileRepoGoesHuman(t *testing.T) {
	cause := "投递记录库没落成持久化（建表失败：disk I/O error），上一轮投过的记录不在这份表里"

	// 对照轮先跑：这一轮「真的会自动投出去」的那几条 jobID 就是降级轮的靶子。少了这一步，
	// 夹具一旦退化（阈值抬高、谁都投不出去），下面那条判据会恒绿——「一条都没投」与
	// 「全降级」读起来一模一样，产品把闸门焊死了也照样绿。
	// 档案里必须有原件路径：deliver 在「一格没填且简历没得传」时才拒绝点提交，
	// 空 ResumePath 下照样会 submitted 却一次上传都没有，下面那条「一家都不许真投出去」就量不到东西。
	c := sampleCandidate()
	c.ResumePath = "D:/orig.pdf"
	reg0, repo0 := tailorRepo(t)
	rb0 := &recBrowser{}
	ap0 := New(Deps{Registry: reg0, Browser: rb0, Repo: repo0, Log: discardLogger{},
		Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}})
	normal, err := ap0.RunRound(context.Background(), c, Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("对照轮不应报错：%v", err)
	}
	wouldAuto := map[string]bool{}
	for _, a := range normal {
		if a.Status == AppApplied {
			wouldAuto[a.JobID] = true
		}
	}
	if len(wouldAuto) == 0 || rb0.submitSel == "" || len(rb0.uploadPaths) == 0 {
		t.Fatalf("夹具退化：对照轮一条都没真投出去（提交钮=%q 上传 %v），降级这一支根本没被走到", rb0.submitSel, rb0.uploadPaths)
	}
	if st := ap0.Status(); st.HistoryErr != "" {
		t.Fatalf("正常装配不许留病因，实得 %q", st.HistoryErr)
	}

	reg, repo := tailorRepo(t)
	rb := &recBrowser{}
	ap := New(Deps{Registry: reg, Browser: rb, Repo: repo, Log: discardLogger{},
		Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}, RepoVolatileCause: cause})
	produced, err := ap.RunRound(context.Background(), c, Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	if rb.submitSel != "" || len(rb.uploadPaths) != 0 {
		t.Fatalf("一份健忘的表上不许真投出去，实得提交钮=%q 上传 %v", rb.submitSel, rb.uploadPaths)
	}
	human := map[string]bool{}
	for _, a := range produced {
		if a.Status == AppNeedsHuman {
			human[a.JobID] = true
		}
		if a.Status == AppApplied || a.Status == AppApproved {
			t.Fatalf("降级轮一条都不许投出去（job=%s），实得 %s", a.JobID, a.Status)
		}
	}
	// 降级必须恰好盖住会自动投那一档：多一条（把本来 just 评分不够的也转人工）就是闸门开大，
	// 审核队列会堆出一串从来不需要人看的条目；少一条就是这一档里还有人没被拦下来。
	for id := range wouldAuto {
		a := producedByID(produced, id)
		if a == nil {
			t.Fatalf("对照轮会自动投的那条（job=%s）在降级轮没出现", id)
		}
		if a.Status != AppNeedsHuman {
			t.Fatalf("会自动投的那条要降级成需人工（job=%s），实得 %s", id, a.Status)
		}
		if !strings.Contains(a.Notes, "投递记录库没落成持久化") {
			t.Fatalf("备注要点名降级原因是记录库（job=%s），实得 %q", id, a.Notes)
		}
	}
	for id := range human {
		if !wouldAuto[id] {
			t.Fatalf("本来不会自动投的那条（job=%s）不该被闸门改成需人工：%q", id, producedByID(produced, id).Notes)
		}
	}
	if st := ap.Status(); !strings.Contains(st.HistoryErr, "disk I/O error") {
		t.Fatalf("本轮摘要那条状态要带底层病因，实得 %q", st.HistoryErr)
	}
}

// producedByID 在本轮产出的记录里按职位 ID 找那一条（夹具的职位 ID 唯一，没有多条）。
func producedByID(produced []Application, jobID string) *Application {
	for i := range produced {
		if produced[i].JobID == jobID {
			return &produced[i]
		}
	}
	return nil
}
