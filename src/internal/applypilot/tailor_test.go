package applypilot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubTailor 简历定制桩：记调用次数、按脚本回文本或报错。
type stubTailor struct {
	calls int
	text  string
	err   error
}

func (s *stubTailor) Tailor(_ context.Context, _ *Candidate, _ *JobPosting) (string, error) {
	s.calls++
	return s.text, s.err
}

// stubRenderer 定制件落盘桩：把文本写进临时文件并回该路径（真实渲染器在 web 层，见 apply_llm.go）。
type stubRenderer struct {
	calls int
	dir   string
	err   error
}

func (r *stubRenderer) RenderResume(_ context.Context, _ *Candidate, j *JobPosting, md string) (string, error) {
	r.calls++
	if r.err != nil {
		return "", r.err
	}
	p := filepath.Join(r.dir, "resume_"+j.ID+".docx")
	if err := os.WriteFile(p, []byte(md), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// tailorRepo 一条高分 greenhouse 职位 + 自动投递档位，使 RunRound 走到 deliver（才看得见上传了哪一份）。
func tailorRepo(t *testing.T) (*Registry, *memRepo) {
	t.Helper()
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(stubFetch))
	repo := newMemRepo()
	return r, repo
}

// TestAutoPilot_RunRound_TailorOffNeverSpendsTokens 画布上没有定制节点（Tailor=false）时
// 一次模型都不许调 —— 装着模型不等于用户授权花这份 token。
func TestAutoPilot_RunRound_TailorOffNeverSpendsTokens(t *testing.T) {
	r, repo := tailorRepo(t)
	tl := &stubTailor{text: "# 张三 · 后端工程师\n"}
	rd := &stubRenderer{dir: t.TempDir()}
	ap := New(Deps{Registry: r, Browser: &recBrowser{}, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6},
		Repo: repo, LLM: tl, Renderer: rd, Log: discardLogger{}})
	if _, err := ap.RunRound(context.Background(), sampleCandidate(), Query{}, RoundOptions{}); err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	if tl.calls != 0 || rd.calls != 0 {
		t.Fatalf("Tailor=false 不该调模型/落盘：llm=%d renderer=%d", tl.calls, rd.calls)
	}
	if len(repo.rvs) != 0 {
		t.Fatalf("不该产出定制版本：%+v", repo.rvs)
	}
	appsAll, _ := repo.ListApplications()
	for _, a := range appsAll {
		if strings.Contains(a.Notes, "定制") {
			t.Errorf("不该有定制备注：%q", a.Notes)
		}
	}
}

// TestAutoPilot_RunRound_TailorRendersAndUploads 定制成功且落盘成功时，上传的必须是那一份定制件
// （旧形状是先投再定制：库里存着定制件，实际发出去的是档案原件）。
func TestAutoPilot_RunRound_TailorRendersAndUploads(t *testing.T) {
	r, repo := tailorRepo(t)
	rb := &recBrowser{}
	tl := &stubTailor{text: "# 张三 · 后端工程师\n核心技能：Go\n"}
	rd := &stubRenderer{dir: t.TempDir()}
	c := sampleCandidate()
	c.ResumePath = "D:/orig.pdf"
	ap := New(Deps{Registry: r, Browser: rb, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6},
		Repo: repo, LLM: tl, Renderer: rd, Log: discardLogger{}})
	if _, err := ap.RunRound(context.Background(), c, Query{}, RoundOptions{Tailor: true}); err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	if tl.calls == 0 {
		t.Fatal("Tailor=true 应调用模型")
	}
	ex, ok, _ := repo.FindApplication("c1", "good")
	if !ok {
		t.Fatal("应记录 good 这条投递")
	}
	if ex.ResumeVersion == "" {
		t.Fatalf("应钉住定制版本：%+v", ex)
	}
	rv, ok, _ := repo.GetResumeVersion(ex.ResumeVersion)
	if !ok {
		t.Fatalf("版本 %s 应已入库", ex.ResumeVersion)
	}
	if rv.StoragePath == "" || rv.Format != "docx" {
		t.Fatalf("落盘路径与格式要一起记：%+v", rv)
	}
	want := filepath.Join(rd.dir, "resume_good.docx")
	if rb.uploadPaths == nil {
		t.Fatal("应发生一次上传")
	}
	found := false
	for _, p := range rb.uploadPaths {
		if p == want {
			found = true
		}
		if p == "D:/orig.pdf" {
			t.Errorf("定制成功却还在上传档案原件：%v", rb.uploadPaths)
		}
	}
	if !found {
		t.Fatalf("应上传定制件 %s，实得 %v", want, rb.uploadPaths)
	}
	if !strings.Contains(ex.Notes, "已生成定制简历并投递这一份") {
		t.Errorf("备注要写明投的是这一份：%q", ex.Notes)
	}
}

// TestAutoPilot_RunRound_TailorFailureFallsBackHonest 定制失败不拦投递，但必须：
// 用档案原件、把原因写进备注、不留下任何「定制版本」记录。
func TestAutoPilot_RunRound_TailorFailureFallsBackHonest(t *testing.T) {
	r, repo := tailorRepo(t)
	rb := &recBrowser{}
	tl := &stubTailor{err: errors.New("模型返回空内容")}
	rd := &stubRenderer{dir: t.TempDir()}
	c := sampleCandidate()
	c.ResumePath = "D:/orig.pdf"
	ap := New(Deps{Registry: r, Browser: rb, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6},
		Repo: repo, LLM: tl, Renderer: rd, Log: discardLogger{}})
	if _, err := ap.RunRound(context.Background(), c, Query{}, RoundOptions{Tailor: true}); err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	if rd.calls != 0 {
		t.Errorf("定制失败不该再落盘：%d", rd.calls)
	}
	ex, ok, _ := repo.FindApplication("c1", "good")
	if !ok {
		t.Fatal("应记录 good 这条投递")
	}
	if ex.ResumeVersion != "" {
		t.Errorf("定制失败不该钉版本：%q", ex.ResumeVersion)
	}
	if !strings.Contains(ex.Notes, "简历定制未成功") || !strings.Contains(ex.Notes, "模型返回空内容") {
		t.Errorf("备注要点名失败原因：%q", ex.Notes)
	}
	for _, p := range rb.uploadPaths {
		if p != "D:/orig.pdf" {
			t.Errorf("定制失败应上传档案原件：%v", rb.uploadPaths)
		}
	}
	if ex.Status != AppApplied {
		t.Errorf("定制失败不影响投递本身，应仍为 applied，实得 %q", ex.Status)
	}
}

// TestAutoPilot_RunRound_RendererMissingKeepsOriginal 只装配了模型、没有落盘器时：
// 文本入库但不钉成「投递的那一份」，备注不许写成「已生成定制简历并投递这一份」。
func TestAutoPilot_RunRound_RendererMissingKeepsOriginal(t *testing.T) {
	r, repo := tailorRepo(t)
	rb := &recBrowser{}
	tl := &stubTailor{text: "# 张三\n"}
	c := sampleCandidate()
	c.ResumePath = "D:/orig.pdf"
	ap := New(Deps{Registry: r, Browser: rb, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6},
		Repo: repo, LLM: tl, Log: discardLogger{}})
	if _, err := ap.RunRound(context.Background(), c, Query{}, RoundOptions{Tailor: true}); err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	ex, ok, _ := repo.FindApplication("c1", "good")
	if !ok {
		t.Fatal("应记录 good 这条投递")
	}
	if strings.Contains(ex.Notes, "并投递这一份") {
		t.Errorf("没落盘就不能说投的是这一份：%q", ex.Notes)
	}
	if !strings.Contains(ex.Notes, "已生成定制简历") {
		t.Errorf("文本入库要看得见：%q", ex.Notes)
	}
	for _, p := range rb.uploadPaths {
		if p != "D:/orig.pdf" {
			t.Errorf("无落盘件时上传档案原件：%v", rb.uploadPaths)
		}
	}
}

// TestAutoPilot_Approve_UploadsPinnedVersion 审核通过这一趟必须取记录钉住的那份定制件；
// 文件已经不在了（被清理/换机）则如实回退原件并在备注里说明。
func TestAutoPilot_Approve_UploadsPinnedVersion(t *testing.T) {
	dir := t.TempDir()
	pinned := filepath.Join(dir, "rv_pinned.docx")
	if err := os.WriteFile(pinned, []byte("x"), 0o600); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}
	absent := filepath.Join(dir, "rv_absent.docx")

	type want struct {
		appID  string
		resume string
		note   string
	}
	cases := []want{
		{"app_pinned", pinned, "上传定制简历"},
		{"app_absent", "D:/orig.pdf", "定制简历文件已不存在"},
	}
	for i, tc := range cases {
		var gotResume string
		r := NewRegistry()
		gh, _ := r.Get("greenhouse")
		r.Register(gh.(*adapter).WithSubmit(func(_ context.Context, _ JobPosting, _ Application, resumePath string) error {
			gotResume = resumePath
			return nil
		}))
		repo := newMemRepo()
		c := sampleCandidate()
		c.ResumePath = "D:/orig.pdf"
		_ = repo.SaveCandidate(c)
		jid := "j" + string(rune('a'+i))
		_ = repo.SaveJob(JobPosting{ID: jid, Source: "greenhouse", Company: "G", Title: "Go 后端工程师",
			ApplyURL: "https://boards.greenhouse.io/acme/jobs/" + jid})
		rvid := "rv_" + tc.appID
		_ = repo.SaveResumeVersion(ResumeVersion{ID: rvid, CandidateID: c.ID, Format: "docx",
			Content: "# 张三", StoragePath: pinned, SnapshotOfJob: jid})
		if tc.appID == "app_absent" {
			// 这条钉的版本指向一个盘上不存在的路径（模拟定制件被清走）。
			_ = repo.SaveResumeVersion(ResumeVersion{ID: rvid, CandidateID: c.ID, Format: "docx",
				StoragePath: absent, SnapshotOfJob: jid})
		}
		_ = repo.SaveApplication(Application{ID: tc.appID, CandidateID: c.ID, JobID: jid,
			Status: AppPending, ResumeVersion: rvid})
		ap := New(Deps{Registry: r, Repo: repo, Log: discardLogger{}})
		got, err := ap.Approve(context.Background(), tc.appID)
		if err != nil {
			t.Fatalf("Approve(%s) 不应报错：%v", tc.appID, err)
		}
		if gotResume != tc.resume {
			t.Errorf("%s 应上传 %q，实得 %q", tc.appID, tc.resume, gotResume)
		}
		if !strings.Contains(got.Notes, tc.note) {
			t.Errorf("%s 备注要写明上传的是哪一份（%s）：%q", tc.appID, tc.note, got.Notes)
		}
	}
}
