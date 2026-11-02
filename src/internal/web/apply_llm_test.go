package web

// 简历定制两份装配体的单测：提示词形状、长度上限、文件名消毒、以及「没配模型时如实报错」。
//
// 走真的模型客户端用 mock 供应商（clientimpl 注册表里的 "mock" 会把用户消息原样回显），
// 因此 Tailor 整条链——读全局默认 → Usable → Create → Chat → 取文本——都被真跑过一遍，
// 只有网络那一段是桩。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// fakeApplyCfg 只覆写测试要吃到的两枚目录/上限读数。
type fakeApplyCfg struct {
	config.ConfigService
	uploads string
	textCap int
}

func (f *fakeApplyCfg) UploadsDir() string { return f.uploads }
func (f *fakeApplyCfg) AttachTextCap() int { return f.textCap }

// fakeModelDao 只覆写 GetGlobalDefault；row 为 nil 即「还没设全局默认」那一档。
type fakeModelDao struct {
	daosvc.IModelConfigDao
	row *daosvc.GlobalDefaultModelRow
	err error
}

func (f *fakeModelDao) GetGlobalDefault() (*daosvc.GlobalDefaultModelRow, error) { return f.row, f.err }

func TestClipRunes(t *testing.T) {
	if got := clipRunes("abcd", 0); got != "abcd" {
		t.Errorf("上限 0 应原样返回：%q", got)
	}
	if got := clipRunes("中文测试", 2); !strings.HasPrefix(got, "中文") || !strings.Contains(got, "截断") {
		t.Errorf("按符文截断要留记号：%q", got)
	}
	if got := clipRunes("ab", 5); got != "ab" {
		t.Errorf("未超限不该改动：%q", got)
	}
}

func TestSafeFileStem(t *testing.T) {
	cases := []struct{ in, want string }{
		{"job_123", "job_123"},
		{"../../etc/passwd", "______etc_passwd"}, // 外部招聘接口的 id 可以任意，路径符号必须全被吃掉
		{"", "job"},
		{"C:\\abs\\path.docx", "C__abs_path_docx"}, // 绝对路径也要吃成一枚普通文件名
	}
	for _, c := range cases {
		if got := safeFileStem(c.in); got != c.want {
			t.Errorf("safeFileStem(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
	if len(safeFileStem(strings.Repeat("a", 200))) > 40 {
		t.Error("要封顶长度")
	}
}

// TestTailorUserPrompt 提示词必须把档案事实、JD 与「没有正文」那一句都写出来：
// 少任何一块，模型就会拿自己想象的经历去填这份简历。
func TestTailorUserPrompt(t *testing.T) {
	c := &applypilot.Candidate{ID: "c1", Name: "张三", Title: "后端工程师", YearsExp: 5,
		Location: "北京", Email: "z@ex.com", Skills: []string{"Go", "PostgreSQL"},
		Preferences: applypilot.Prefs{TargetRoles: []string{"Go 后端"}}}
	j := &applypilot.JobPosting{ID: "j1", Company: "A 公司", Title: "高级 Go 后端工程师",
		Location: "北京", Description: "要求精通 Go 与 PostgreSQL", RequiredSkills: []string{"Go"}}
	p := tailorUserPrompt(c, "熟悉 Go 与 PostgreSQL。", j, 8000)
	for _, want := range []string{"张三", "后端工程师", "5 年", "z@ex.com", "Go、PostgreSQL",
		"熟悉 Go 与 PostgreSQL。", "A 公司", "要求精通 Go 与 PostgreSQL", "目标职位：Go 后端"} {
		if !strings.Contains(p, want) {
			t.Errorf("提示词缺 %q：\n%s", want, p)
		}
	}
	if strings.Contains(p, "没有可用的简历正文") {
		t.Error("有正文时不该出现「没有正文」那句")
	}
	empty := tailorUserPrompt(c, "", j, 8000)
	if !strings.Contains(empty, "没有可用的简历正文") {
		t.Errorf("正文缺失必须显式交代：\n%s", empty)
	}
	// 年限脏数据（0/负）不许写成「0 年」，否则模型会照抄一个不可能的资历。
	zero := tailorUserPrompt(&applypilot.Candidate{ID: "c2", Name: "李四"}, "x", j, 8000)
	if !strings.Contains(zero, "工作年限：（未填写）") {
		t.Errorf("年限未填写要写「未填写」：\n%s", zero)
	}
}

// TestApplyDocxRendererWritesRealDocx 落盘必须是**能读回来的 docx**，不是一个同名空文件：
// 投递上传的就是这一份，坏了要到招聘方那边才发现。
func TestApplyDocxRendererWritesRealDocx(t *testing.T) {
	dir := t.TempDir()
	r := newApplyDocxRenderer(&fakeApplyCfg{uploads: dir})
	c := &applypilot.Candidate{ID: "c1", Name: "张三", Title: "后端工程师"}
	j := &applypilot.JobPosting{ID: "greenhouse/12345", Company: "A 公司", Title: "高级 Go 后端工程师"}
	md := "# 张三 · 后端工程师\n\n核心技能：Go、PostgreSQL\n"
	p, err := r.RenderResume(context.Background(), c, j, md)
	if err != nil {
		t.Fatalf("RenderResume 不应报错：%v", err)
	}
	if filepath.Dir(p) != dir {
		t.Errorf("必须落在 uploads 目录内：%q（目录=%q）", p, dir)
	}
	if !strings.HasPrefix(filepath.Base(p), "applypilot_greenhouse_12345_") || !strings.HasSuffix(p, ".docx") {
		t.Errorf("文件名要带前缀并消毒：%q", filepath.Base(p))
	}
	if fi, serr := os.Stat(p); serr != nil || fi.Size() == 0 {
		t.Fatalf("文件没落出来：%v", serr)
	}
	res, rerr := docproc.Default().Read(p, dpi.ReadOptions{})
	if rerr != nil {
		t.Fatalf("读回落失败（写出的不是合法 docx）：%v", rerr)
	}
	if !strings.Contains(res.Markdown, "张三") || !strings.Contains(res.Markdown, "PostgreSQL") {
		t.Errorf("正文没写进去：%q", res.Markdown)
	}

	// 空文本与没有 uploads 都是错，不许回 ("", nil) 让调用方拿空路径去上传。
	if _, err := r.RenderResume(context.Background(), c, j, "   "); err == nil {
		t.Error("空定制文本必须报错")
	}
	none := newApplyDocxRenderer(&fakeApplyCfg{uploads: "  "})
	if _, err := none.RenderResume(context.Background(), c, j, md); err == nil {
		t.Error("uploads 目录不可用必须报错，不回落临时目录")
	}
}

// TestNewApplySeimsReturnNilInterface 未装配时必须回真 nil：typed nil 装进接口会让引擎以为接上了。
func TestNewApplySeimsReturnNilInterface(t *testing.T) {
	if newApplyModelTailor(nil, &fakeApplyCfg{}, nil) != nil {
		t.Error("没有模型配置 DAO 时应回 nil")
	}
	if newApplyDocxRenderer(nil) != nil {
		t.Error("没有配置服务时应回 nil")
	}
	if newApplyModelTailor(&fakeModelDao{}, &fakeApplyCfg{}, nil) == nil {
		t.Error("装了 DAO 就应回非 nil")
	}
}

// TestApplyModelTailor_HonestErrors 三条「跑不动」的出口都要点名原因，绝不回 ("", nil)。
func TestApplyModelTailor_HonestErrors(t *testing.T) {
	// 1) 读配置本身失败
	daoErr := &fakeModelDao{err: context.DeadlineExceeded}
	if _, err := (&applyModelTailor{configs: daoErr}).Tailor(context.Background(),
		&applypilot.Candidate{ID: "c1"}, &applypilot.JobPosting{ID: "j1"}); err == nil ||
		!strings.Contains(err.Error(), "读全局默认模型配置失败") {
		t.Errorf("读配置失败要报错并点名：v=%v", err)
	}

	// 2) 没设全局默认
	none := &fakeModelDao{}
	msg := tailorCall(t, none, "还没设全局默认模型")
	if msg != "" {
		t.Errorf("没设默认模型应报错，实得文本 %q", msg)
	}

	// 3) 配置不完整（Usable 为假）
	bad := &fakeModelDao{row: &daosvc.GlobalDefaultModelRow{Provider: "openai", Model: "gpt-x"}}
	tailorCall(t, bad, "不完整")

	// 4) 档案/职位缺一
	if _, err := (&applyModelTailor{configs: &fakeModelDao{}}).Tailor(context.Background(), nil, nil); err == nil {
		t.Error("缺档案或职位必须报错")
	}
}

// tailorCall 跑一次 Tailor，断言报错并含 want，返回文本（正常应为空）。
func tailorCall(t *testing.T, dao daosvc.IModelConfigDao, want string) string {
	t.Helper()
	text, err := (&applyModelTailor{configs: dao}).Tailor(context.Background(),
		&applypilot.Candidate{ID: "c1", Name: "张三"}, &applypilot.JobPosting{ID: "j1", Title: "Go 后端"})
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("应报错并含 %q，实得 err=%v text=%q", want, err, text)
	}
	return text
}

// TestApplyModelTailor_RunsRealClientWithMock 走 mock 供应商把整条链真跑一遍：
// mock 会回显用户消息，因此能同时验到「提示词真的送到了模型」与「取回了非空文本」。
func TestApplyModelTailor_RunsRealClientWithMock(t *testing.T) {
	t.Setenv("MOWEN_MOCK_ERROR", "")
	t.Setenv("MOWEN_MOCK_LOOP", "")
	dao := &fakeModelDao{row: &daosvc.GlobalDefaultModelRow{Provider: "mock", Model: "mock-resume", BaseURL: "http://mock.local"}}
	c := &applypilot.Candidate{ID: "c1", Name: "张三", Title: "后端工程师", YearsExp: 5, ResumeText: "熟悉 Go 与 PostgreSQL。"}
	j := &applypilot.JobPosting{ID: "j1", Company: "A 公司", Title: "高级 Go 后端工程师", Description: "要求精通 Go"}
	text, err := (&applyModelTailor{configs: dao, cfg: &fakeApplyCfg{textCap: 8000}}).
		Tailor(context.Background(), c, j)
	if err != nil {
		t.Fatalf("mock 客户端应跑通：%v", err)
	}
	if !strings.Contains(text, "【候选人档案】") || !strings.Contains(text, "要求精通 Go") {
		t.Errorf("回显应含提示词两块内容：%q", text)
	}
}

// TestApplyModelTailor_ResumeBaseText 底本来源三档：档案纯文本 / 真读得出文件的原件 / 没配原件；外加「配了路径却读不出来」必须回 error。
func TestApplyModelTailor_ResumeBaseText(t *testing.T) {
	tr := &applyModelTailor{log: nil}
	if got, err := tr.resumeBaseText(&applypilot.Candidate{ResumeText: "  原文  "}); err != nil || got != "原文" {
		t.Errorf("优先取档案纯文本：%q err=%v", got, err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "r.docx")
	if err := docproc.Default().Write("# 简历\n\nGo 后端\n", p, dpi.WriteOptions{Title: "简历"}); err != nil {
		t.Fatalf("写夹具 docx 失败：%v", err)
	}
	// 只有路径时交给 docproc 读（与文档预览同一把注册表）。
	if got, err := tr.resumeBaseText(&applypilot.Candidate{ResumePath: p}); err != nil || !strings.Contains(got, "Go") {
		t.Errorf("没从 docx 里读出正文：%q err=%v", got, err)
	}
	// 两者皆空 = 真的没有原件：回空串且不带错，提示词那一行会显式写「没有」。
	if got, err := tr.resumeBaseText(&applypilot.Candidate{}); err != nil || got != "" {
		t.Errorf("两者皆空应回空串且不报错：%q err=%v", got, err)
	}
	// 路径配了却读不出来 ⇒ 必须回 error。旧写法回空串 + 一笔日志，调用方读成「材料齐了」，于是模型凭档案字段编一份、记录写着「已生成定制简历」。缺行也算读不出来：
	// 档案指着这个文件，文件却不在，那就没有任何原件可依据——不能既说「按原件定制」又什么都没读到。
	for _, miss := range []string{"missing.docx", "sub/missing.docx"} {
		if got, err := tr.resumeBaseText(&applypilot.Candidate{ResumePath: filepath.Join(dir, miss)}); err == nil {
			t.Errorf("原件读不出来必须回 error（%s），实得 %q", miss, got)
		}
	}
}

// TestResumeDocTitle 标题要带上姓名与职位（docx 的核心属性与首个标题都吃它）。
func TestResumeDocTitle(t *testing.T) {
	c := &applypilot.Candidate{Name: "张三"}
	j := &applypilot.JobPosting{Title: "Go 后端工程师"}
	if got := resumeDocTitle(c, j); got != "张三 · Go 后端工程师" {
		t.Errorf("标题形状不对：%q", got)
	}
	if got := resumeDocTitle(&applypilot.Candidate{}, j); got != "定制简历 · Go 后端工程师" {
		t.Errorf("无名时用兜底标题：%q", got)
	}
	if got := resumeDocTitle(nil, nil); got != "定制简历" {
		t.Errorf("缺档时用「定制简历」：%q", got)
	}
}
