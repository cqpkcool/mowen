package web

// 简历定制的依据（原件）读不出来时，这一步必须收手（用户口径②：任何跑不动都要点名原因，
// 绝不伪造成功，也绝不回落成一份编出来的材料）。
//
// 生产后果：旧写法在 docproc 读不动时只 warn 一句并回空串，Tailor 照样问模型——模型只能凭档案里
// 那几个字段（姓名/职位/年限/技能）编一份「看着像简历」的文本，落盘成 .docx 上传给招聘方，
// 而库里写着「已生成定制简历并投递这一份」。那份材料没依据过任何原件，编出来的经历我们负不起责。

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// mockDao 一份指向 mock 供应商的全局默认配置：clientimpl 会把用户消息原样回显，
// 因此「问没问过模型」在返回值上量得出来，不必再造一层桩。
func mockDao() *fakeModelDao {
	return &fakeModelDao{row: &daosvc.GlobalDefaultModelRow{
		Provider: "mock", Model: "mock-resume", BaseURL: "http://mock.local"}}
}

// TestApplyModelTailor_UnreadableResumeBaseStopsBeforeChat 配了原件路径却读不出来 ⇒ 报错且不问模型。
func TestApplyModelTailor_UnreadableResumeBaseStopsBeforeChat(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone.docx")
	text, err := (&applyModelTailor{configs: mockDao(), cfg: &fakeApplyCfg{textCap: 8000}}).
		Tailor(context.Background(),
			&applypilot.Candidate{ID: "c1", Name: "张三", Title: "后端工程师", YearsExp: 5, ResumePath: missing},
			&applypilot.JobPosting{ID: "j1", Title: "高级 Go 后端工程师"})
	if err == nil || !strings.Contains(err.Error(), "简历原件读不出来") {
		t.Fatalf("原件读不出来必须报错并点名这一档，实得 err=%v text=%q", err, text)
	}
	// 空文本 + 这个病因就是「没往下走」的证据：mock 会回显提示词，真问过一次必然带回非空文本
	// （见 TestApplyModelTailor_RunsRealClientWithMock）。
	if text != "" {
		t.Fatalf("收手时不许交出任何定制文本：%q", text)
	}
	if strings.Contains(err.Error(), "模型调用失败") {
		t.Fatalf("这一步不该走到模型那一段：%v", err)
	}
}

// TestApplyModelTailor_TailorsFromResumeFileOnDisk 只有文件路径（没存纯文本）时，那份原件必须真的读给模型。
// 反向也要量到：把读原件那段改成回空串，回显里就没有正文那几行了。
func TestApplyModelTailor_TailorsFromResumeFileOnDisk(t *testing.T) {
	t.Setenv("MOWEN_MOCK_ERROR", "")
	t.Setenv("MOWEN_MOCK_LOOP", "")
	dir := t.TempDir()
	p := filepath.Join(dir, "r.docx")
	if err := docproc.Default().Write("# 简历\n\n精通 Go 与 PostgreSQL，做过分布式订单系统。\n", p,
		dpi.WriteOptions{Title: "简历"}); err != nil {
		t.Fatalf("写夹具 docx 失败：%v", err)
	}
	text, err := (&applyModelTailor{configs: mockDao(), cfg: &fakeApplyCfg{textCap: 8000}}).
		Tailor(context.Background(),
			&applypilot.Candidate{ID: "c1", Name: "张三", YearsExp: 5, ResumePath: p},
			&applypilot.JobPosting{ID: "j1", Title: "高级 Go 后端工程师", Description: "要求精通 Go"})
	if err != nil {
		t.Fatalf("原件读得出来时应跑通：%v", err)
	}
	if !strings.Contains(text, "分布式订单系统") {
		t.Fatalf("磁盘上的原件正文必须进到提示词里（回显即证据）：%q", text)
	}
}
