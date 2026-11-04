package applypilot

// 「这份档案还不能投」那条口径的判据（第 14 轮）。
//
// 这一句要在保存之前说得出口，界面才不至于让用户带着缺姓名缺邮箱的档案去按下「立即运行」，
// 然后在投递记录里看到「表单填不进」。所以判据钉三件事：缺的一项不漏、齐的一项不多报、
// 「两个来源有一个就算齐」那两格（职位名/头衔、正文/原件）不许被改成「两个都要有」。

import (
	"strings"
	"testing"
)

// fullCandidate 一张五项齐的档案，逐项往下拆。
func fullCandidate() *Candidate {
	return &Candidate{
		Name: "张三", Email: "zhang@example.com", Phone: "13800000000", Title: "Go 工程师",
		ResumeText:  "六年 Go 后端经验",
		Preferences: Prefs{TargetRoles: []string{"Go 后端"}},
	}
}

func TestMissingSubmitFields_CompleteProfileIsSilent(t *testing.T) {
	if got := fullCandidate().MissingSubmitFields(); len(got) != 0 {
		t.Errorf("齐的档案不该报任何缺项：%v", got)
	}
	// 头衔空、但目标职位有：照样算齐（表单上要填的是「投什么岗」，两个来源有一个就填得进）。
	c := fullCandidate()
	c.Title = ""
	if got := c.MissingSubmitFields(); len(got) != 0 {
		t.Errorf("有 target_roles 就不该报「目标职位」：%v", got)
	}
	// 正文空、但存了原件路径：同理。
	d := fullCandidate()
	d.ResumeText = ""
	d.ResumePath = `D:\data\work\uploads\up_r1.docx`
	if got := d.MissingSubmitFields(); len(got) != 0 {
		t.Errorf("有 resume_path 就不该报「简历正文或原件」：%v", got)
	}
}

func TestMissingSubmitFields_NamesEachGap(t *testing.T) {
	c := fullCandidate()
	c.Name = ""
	c.Email = ""
	c.Phone = ""
	c.Title = ""
	c.Preferences.TargetRoles = nil
	c.ResumeText = ""
	c.ResumePath = ""
	got := strings.Join(c.MissingSubmitFields(), "|")
	for _, want := range []string{"姓名", "邮箱", "电话", "目标职位", "简历正文或原件"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺 %s 时那一项必须点名，实得 %q", want, got)
		}
	}
}

// TestMissingSubmitFields_BlankIsMissing 只填了空格的格＝没填：这一族缺项之后会原样填进
// 招聘站点的表单，一个空姓名照样过不了站点，说它「齐」就是让失败推迟到投递那一步。
func TestMissingSubmitFields_BlankIsMissing(t *testing.T) {
	c := fullCandidate()
	c.Name = " \t "
	c.Email = "\n"
	c.ResumeText = ""
	c.ResumePath = "  "
	got := strings.Join(c.MissingSubmitFields(), "|")
	for _, want := range []string{"姓名", "邮箱", "简历正文或原件"} {
		if !strings.Contains(got, want) {
			t.Errorf("空白格要算缺（%s），实得 %q", want, got)
		}
	}
}

// TestMissingSubmitFields_DoesNotReportProfileGaps 技能/偏好/薪资下限缺了只会让匹配变保守，
// 那是 ProfileErrs 管的另一族口径；报进这一句就会把「档案不够好」说成「档案不能投」。
func TestMissingSubmitFields_DoesNotReportProfileGaps(t *testing.T) {
	c := fullCandidate()
	c.Skills = nil
	c.Preferences = Prefs{}
	got := c.MissingSubmitFields()
	if len(got) != 0 {
		t.Errorf("技能与偏好不该进「还不能投」这一句：%v", got)
	}
}

func TestMissingSubmitFields_NilProfileNamesItself(t *testing.T) {
	var c *Candidate
	got := c.MissingSubmitFields()
	if len(got) != 1 || !strings.Contains(got[0], "档案") {
		t.Errorf("没有档案时不能 panic，也不能报空（那会被读成「什么都齐」）：%v", got)
	}
}
