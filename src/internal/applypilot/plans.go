package applypilot

import (
	"errors"
	"strings"
)

// ErrManualApplyRequired 该 ATS 的申请表无法由脚本走通（多步向导 / 强制登录 / iframe），
// 自动投递必须诚实转人工，而不是拿「找不到控件」的错去冒充「本轮没投成」。
var ErrManualApplyRequired = errors.New("该站点需要人工在浏览器里完成申请（多步表单或登录墙），自动投递已转人工")

// FormField 一格表单：选择器（Playwright CSS，逗号分隔可兼容一家的多种命名）+ 取值器。
//
// 取值器返回空串时这一格整条跳过——档案里没填手机号，不该让整趟投递卡在手机号上。
type FormField struct {
	Selector string
	Value    func(c *Candidate) string
}

// FormPlan 一家 ATS 的投递脚本（对齐 AutoApply 的 BaseATSAdapter：fill_form / upload / submit 三段）。
//
// 只有「选择器」这一层是每家不同的；抓取与去重在 adapter.go，评分与闸门在 strategy.go，
// 这一份计划只回答「这个站点的表单长什么样、怎么才算交上去了」。
type FormPlan struct {
	Source  string      // 适配器类型（greenhouse / lever / ashby / workday / board）
	Fields  []FormField // 文本字段，按顺序填
	Upload  string      // 简历上传控件的选择器（空 = 不上传）
	Submit  string      // 提交按钮选择器（空 = 用浏览器默认那组）
	Success string      // `|` 分隔的成功确认文案，任一命中才算投递成功（空 = 不校验）
	Manual  bool        // true = 该站点不做脚本投递，直接转人工
}

// uploadSelector 各家上传控件的公共形状（含多文件 input 兜底）。
const uploadSelector = `input[type=file]`

// defaultSuccess 通用招聘板的成功文案（中英双语，命中任一即可）。
const defaultSuccess = "thank you|submitted|received|已提交|投递成功|申请成功"

// PlanFor 取一个职位对应的投递计划。
//
// 渠道优先看 JobPosting.Source（抓取时就知道是谁家的板子），其次按 ApplyURL 反推，
// 最后落到通用 board 计划——通用计划用 name/id 双路选择器，多数自建招聘页能吃下。
func PlanFor(job JobPosting) FormPlan {
	src := strings.TrimSpace(strings.ToLower(job.Source))
	if src == "" {
		src = DetectSource(job.ApplyURL)
	}
	switch src {
	case "greenhouse":
		return greenhousePlan
	case "lever":
		return leverPlan
	case "ashby":
		return ashbyPlan
	case "workday":
		return workdayPlan
	default:
		return boardPlan
	}
}

// DetectSource 按投递入口 URL 推断 ATS 类型（首命中即止，与 Registry.Detect 同一份表）。
func DetectSource(url string) string {
	u := strings.ToLower(url)
	for _, c := range sourceHosts {
		if strings.Contains(u, c.host) {
			return c.t
		}
	}
	return "board"
}

// sourceHosts URL 片段 → 适配器类型（唯一出处，Registry.Detect 与 PlanFor 共用）。
var sourceHosts = []struct {
	host string
	t    string
}{
	{"greenhouse.io", "greenhouse"},
	{"boards.greenhouse", "greenhouse"},
	{"lever.co", "lever"},
	{"ashbyhq.com", "ashby"},
	{"myworkdayjobs", "workday"},
	{"workday", "workday"},
}

var greenhousePlan = FormPlan{
	Source: "greenhouse",
	Fields: []FormField{
		{Selector: `#first_name, input[name="first_name"]`, Value: func(c *Candidate) string { f, _ := splitName(c.Name); return f }},
		{Selector: `#last_name, input[name="last_name"]`, Value: func(c *Candidate) string { _, l := splitName(c.Name); return l }},
		{Selector: `#email, input[name="email"], input[type="email"]`, Value: func(c *Candidate) string { return c.Email }},
		{Selector: `#phone, input[name="phone"], input[type="tel"]`, Value: func(c *Candidate) string { return c.Phone }},
	},
	Upload:  uploadSelector,
	Submit:  `#submit_app, button[type="submit"], input[type="submit"]`,
	Success: "thank you for applying|application submitted|thanks for applying|application received",
}

var leverPlan = FormPlan{
	Source: "lever",
	Fields: []FormField{
		{Selector: `input[name="name"], #applicant_name, input[name="first_name"]`, Value: func(c *Candidate) string { return c.Name }},
		{Selector: `input[name="email"], input[type="email"]`, Value: func(c *Candidate) string { return c.Email }},
		{Selector: `input[name="phone"], input[type="tel"]`, Value: func(c *Candidate) string { return c.Phone }},
	},
	Upload:  uploadSelector,
	Submit:  `button[type="submit"], input[type="submit"]`,
	Success: "application submitted|thank you for applying|thanks for applying|we have received",
}

var ashbyPlan = FormPlan{
	Source: "ashby",
	Fields: []FormField{
		{Selector: `input[name="_systemfield_name"], input[name="name"]`, Value: func(c *Candidate) string { return c.Name }},
		{Selector: `input[name="_systemfield_email"], input[name="email"], input[type="email"]`, Value: func(c *Candidate) string { return c.Email }},
		{Selector: `input[name="_systemfield_phone"], input[name="phone"], input[type="tel"]`, Value: func(c *Candidate) string { return c.Phone }},
	},
	Upload:  uploadSelector,
	Submit:  `button[type="submit"], input[type="submit"]`,
	Success: "application submitted|thank you for applying|thanks for applying|application received",
}

// workdayPlan Workday（含相对 myworkdayjobs）走多步向导 + 强制建号，脚本投递无法可靠收口：
// 显式标 Manual，让自动环节直接转 needs_human，而不是在第三页的「Location」上抛一句找不到控件。
var workdayPlan = FormPlan{
	Source: "workday",
	Manual: true,
}

var boardPlan = FormPlan{
	Source: "board",
	Fields: []FormField{
		{Selector: `input[name="name"], input[id="name"], input[name="full_name"]`, Value: func(c *Candidate) string { return c.Name }},
		{Selector: `input[name="email"], input[id="email"], input[type="email"]`, Value: func(c *Candidate) string { return c.Email }},
		{Selector: `input[name="phone"], input[id="phone"], input[type="tel"]`, Value: func(c *Candidate) string { return c.Phone }},
	},
	Upload:  uploadSelector,
	Submit:  `button[type="submit"], input[type="submit"]`,
	Success: defaultSuccess,
}

// splitName 把姓名拆成 ATS 的 first / last 两格。
//
// 三个分支都是量出来的取舍，不是随手写的：
//   - 带空格（「John Smith」「三 张」）：首词当 first、其余并成 last——西式写法就是名在前；
//   - 单个中文词（「张三」）：首字作姓归 last、余下作名归 first——中文写法姓在前，逐 rune 切；
//   - 单个非中文词（「Madonna」）：整串填 first、last 留空，让空的那格被跳过而不是硬编一个姓。
func splitName(name string) (first, last string) {
	n := strings.TrimSpace(name)
	if n == "" {
		return "", ""
	}
	if parts := strings.Fields(n); len(parts) >= 2 {
		return parts[0], strings.Join(parts[1:], " ")
	}
	r := []rune(n)
	if len(r) > 1 && isCJK(r[0]) { // 区间判据复用 scoring.go 的 isCJK，不再写第二份
		return string(r[1:]), string(r[:1])
	}
	return n, ""
}
