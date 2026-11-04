// candidate_draft.go：界面上「上传简历 → AI 生成档案」那条链的两个域类型。
//
// 放在 applypilot 而不是 web/handler：草稿的主体就是 Candidate 本身，而「什么算缺」判定的是
// 投递引擎能不能真把表单填完（ErrNothingToSubmit 那一族的前置），这条口径归引擎侧所有，
// 界面与 HTTP 层只是它的两个读者。

package applypilot

import "strings"

// CandidateDraft 一次 AI 提取的出口：草稿 + 这份草稿的来历 + 还缺什么。
//
// 为什么不直接回 Candidate：回一张缺名字的档案和回一张完整的，在调用方手上长得一模一样，
// 用户就会在按下「保存」之后才发现投递会撞在「表单填不进」上。Missing 把这件事提到保存之前说。
type CandidateDraft struct {
	Candidate *Candidate // 草稿（未落盘；id 为空，由保存那一步定）
	Model     string     // 用的哪个模型——点名这次 token 花在谁身上
	Missing   []string   // 缺哪几项（空 = 齐）
}

// MissingSubmitFields 点名「这几项空着时，真投递会被站点表单拦下」。
//
// 只收「填不进表单」那几项：技能、偏好、薪资下限缺了只会让匹配变保守或让闸门按缺省走，
// 那是另一族口径（ProfileErrs 已经管着了），不该混进「这份档案还不能投」这一句里。
func (c *Candidate) MissingSubmitFields() []string {
	if c == nil {
		return []string{"档案本身（还没生成）"}
	}
	var out []string
	if strings.TrimSpace(c.Name) == "" {
		out = append(out, "姓名")
	}
	if strings.TrimSpace(c.Email) == "" {
		out = append(out, "邮箱")
	}
	if strings.TrimSpace(c.Phone) == "" {
		out = append(out, "电话")
	}
	if strings.TrimSpace(c.Title) == "" && len(c.Preferences.TargetRoles) == 0 {
		out = append(out, "目标职位")
	}
	if strings.TrimSpace(c.ResumeText) == "" && strings.TrimSpace(c.ResumePath) == "" {
		out = append(out, "简历正文或原件")
	}
	return out
}
