package applypilot

// 第 13 轮口径②：那条投递记录没写进库时，本轮这一档的落账不成立。
//
// 生产后果：摘要那四档是从 RunRound 交回的那一份记录现数的，而下一轮的去重回问读的是库里那张表。
// 记录没落库却照旧算「投递 1 条」，用户读到的是「这一条投过了、库里有据可查」；实际是雇主那边收到了
// 一份申请、我们一行都没留下——下一轮对着空表会说「没投过」，同一个职位于是再投一遍。
// 现在的形状：这一条不进 produced（四档与「本轮新决策」都数不到它），病因单独进 AutoPilotStatus.Unpersisted，
// 由本轮摘要走到人眼前。

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// unpersistJob 一条足以走满自动投递的职位：四项硬性技能与档案逐字对齐（重合度 1.0）、薪资越过下限。
// 夹具必须真能走到 ActAuto，否则「写库失败还不许算成已投」这一支永远没人走，测出来是一笔绿的假账。
func unpersistJob(id string) JobPosting {
	return JobPosting{ID: id, Source: "greenhouse", Company: "G 公司", Title: "Go 高级后端工程师",
		Location:       "北京",
		Description:    "招聘 Go 后端工程师，要求精通 PostgreSQL 与 Redis，熟悉 Kafka 消息队列，具备分布式系统经验；薪资 400k，北京或远程均可。",
		RequiredSkills: []string{"Go", "PostgreSQL", "Redis", "Kafka"},
		SalaryMin:      350000, ApplyURL: "https://gh.co/" + id}
}

// unpersistFetchRegistry 一条都不外链的注册表：抓取只回被点名的那几条职位。
func unpersistFetchRegistry(jobs ...JobPosting) *Registry {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(func(context.Context, Query) ([]JobPosting, error) {
		return jobs, nil
	}))
	return r
}

// unpersistCandidate 走满投递的档案：除了满分职位，还得有一份可上传的简历原件——
// 表单没得填、文件没得传时 deliver 会回 ErrNothingToSubmit，这一条根本走不到「投出去之后写库」那一步。
func unpersistCandidate() *Candidate {
	c := sampleCandidate()
	c.ResumePath = "D:/orig.pdf"
	return c
}

// autoRun 用同一套装配跑一轮：返回本轮交回的记录、浏览器真的上传过哪几份、以及本轮状态。
func autoRun(t *testing.T, c *Candidate, repo *memRepo, jobs ...JobPosting) ([]Application, []string, AutoPilotStatus) {
	t.Helper()
	rb := &recBrowser{}
	ap := New(Deps{Registry: unpersistFetchRegistry(jobs...), Browser: rb,
		Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}, Repo: repo, Log: discardLogger{}})
	out, err := ap.RunRound(context.Background(), c, Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	return out, rb.uploadPaths, ap.Status()
}

// TestAutoPilot_RunRound_RecordWriteFailureIsNotCountedAsApplied 写库失败的那一条：申请照发（已经点过
// 提交，收不回来），但本轮不交回它、不计入 applied，而状态里必须留下「是哪一条 + 它本来落到什么状态 + 为什么没落库」。
func TestAutoPilot_RunRound_RecordWriteFailureIsNotCountedAsApplied(t *testing.T) {
	repo := newMemRepo()
	repo.saveAppErr = errors.New("ap_applications 写不进去：database is locked")
	produced, uploads, st := autoRun(t, unpersistCandidate(), repo, unpersistJob("u1"))
	if len(uploads) != 1 {
		t.Fatalf("投递本身不许因为写库失败就不发（要先真投出去才谈得上记不住），实得上传 %v", uploads)
	}
	if len(produced) != 0 {
		t.Fatalf("记录没进库就不许把这一条交回调用方（四档计数与「本轮新决策」都从它现数），实得 %+v", produced)
	}
	if st.AppliedCount != 0 {
		t.Fatalf("写库失败的那条不许算成已投递，实得 AppliedCount=%d", st.AppliedCount)
	}
	if len(st.Unpersisted) != 1 {
		t.Fatalf("落不进库的那一条必须进本轮状态，实得 %#v", st.Unpersisted)
	}
	line := st.Unpersisted[0]
	// 三样都要在同一行里：只说「有一条没落库」等于没点名，运维拿着摘要还是不知道是哪一条、投出去过没有。
	for _, want := range []string{"u1", AppApplied, "database is locked"} {
		if !strings.Contains(line, want) {
			t.Fatalf("这一行要同时点出是哪一条、它本来落到什么状态、为什么没落库（缺 %q）：%q", want, line)
		}
	}
}

// TestAutoPilot_RunRound_UnpersistedStillConsumesCompanyCap 「已经发出去了」这件事不因写库失败而消失：
// 每家公司上限那一格照旧吃掉。少计的后果是同一家投出第二份申请——雇主那边收得到，我们两边都记不住。
func TestAutoPilot_RunRound_UnpersistedStillConsumesCompanyCap(t *testing.T) {
	jobs := []JobPosting{unpersistJob("u1"), unpersistJob("u2"), unpersistJob("u3")}
	for _, j := range jobs {
		if j.Company != jobs[0].Company {
			t.Fatalf("夹具退化：三条职位必须同一家，才量得出上限（%s vs %s）", j.Company, jobs[0].Company)
		}
	}
	c := unpersistCandidate()
	c.Preferences.MaxPerCompany = 1
	if c.Preferences.MaxPerCompany <= 0 {
		t.Fatal("夹具退化：上限闸门没打开，这一支根本走不到")
	}

	// 对照轮（库里写得进）先证明这批职位本来确实只该碰一条。少了这一趟，
	// 「失败轮也只投一条」可能只是夹具本来就不会投第二条，那一格等于没量到上限。
	if out, uploads, _ := autoRun(t, c, newMemRepo(), jobs...); len(uploads) != 1 || len(out) != 1 {
		t.Fatalf("对照轮退化：上限 1 份时应只碰 1 条，实得上传 %v / 产出 %d", uploads, len(out))
	}

	repo := newMemRepo()
	repo.saveAppErr = errors.New("ap_applications 写不进去：disk I/O error")
	_, uploads, st := autoRun(t, c, repo, jobs...)
	if len(uploads) != 1 {
		t.Fatalf("写库失败不许把上限那一格退回去（少计就会在同一家投第二份），实得上传 %v", uploads)
	}
	if got := st.Unpersisted; len(got) != 1 || !strings.Contains(got[0], "disk I/O error") {
		t.Fatalf("被上限挡住的另外两条不该出现在这一档里（它们一条都没碰过），实得 %#v", got)
	}
}
