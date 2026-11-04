package web

// 「上传简历 → AI 抽档案」这一支的判据（第 14 轮 B 段）。
//
// 两条红线各钉一面：
//   - 走不通的五种形状各说各话（正文空／没接配置 DAO／没设全局默认／全局默认不完整／模型没按格式回话），
//     绝不回 (空草稿, nil)——空草稿加 nil 会被界面画成「这份简历什么都没写」，而实际是根本没问到答案；
//   - 跑通那一趟里，正文与原件路径由我们定、不信模型给的（模型会照抄提示里的示例，
//     也会把上一份档案的 id 带过来，那会让新档案顶掉库里那一份）。
//
// 模型那一侧走真客户端注册表里的 mock 供应商（MOWEN_MOCK_REPLY 让它回一段带 JSON 的话），
// 因此读全局默认 → Usable → Create → Chat → 取 JSON → 装档案整条链是被真跑过的。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// mockCandidateRow 一枚可用的 mock 全局默认模型行（BaseURL 只为过 Usable 判据，真不发请求）。
func mockCandidateRow() *daosvc.GlobalDefaultModelRow {
	return &daosvc.GlobalDefaultModelRow{Provider: "mock", Model: "mock-cand", BaseURL: "http://mock.local"}
}

// extractCall 跑一次 Extract；wantErr 非空时断言报错并含那句病因。
func extractCall(t *testing.T, svc *applyCandidateService, text, path string, wantErr string) *applypilot.CandidateDraft {
	t.Helper()
	draft, err := svc.Extract(context.Background(), text, path)
	if wantErr != "" {
		if err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("应报错并含 %q，实得 err=%v draft=%+v", wantErr, err, draft)
		}
		return nil
	}
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	return draft
}

func TestApplyCandidateService_LoadSaveNeedRootDir(t *testing.T) {
	// rootDir 没定：读要回病因（不是「没配」），写要回 error——两边都不许静默。
	svc := newApplyCandidateService(nil, nil, nil, nil)
	if c, cause := svc.Load(); c != nil || cause == "" {
		t.Errorf("未装配时读应回病因：c=%v cause=%q", c, cause)
	}
	if err := svc.Save(&applypilot.Candidate{ID: "c"}); err == nil {
		t.Error("未装配时保存必须报错")
	}
	// 空服务指针同样不能 panic：装配体被裁掉时那一条走的就是这一支。
	var nilSvc *applyCandidateService
	if c, cause := nilSvc.Load(); c != nil || cause == "" {
		t.Errorf("nil 接收者要回病因：%v %q", c, cause)
	}
	if err := nilSvc.Save(nil); err == nil {
		t.Error("nil 接收者保存要报错")
	}
	if _, err := nilSvc.Extract(context.Background(), "有正文", ""); err == nil {
		t.Error("nil 接收者提取要报错，不能回空草稿")
	}
}

// TestApplyCandidateService_ExtractNamesEveryCause 五种走不通各说各话（一条都不许并成「生成失败」）。
func TestApplyCandidateService_ExtractNamesEveryCause(t *testing.T) {
	t.Setenv("MOWEN_MOCK_ERROR", "")
	t.Setenv("MOWEN_MOCK_REPLY", "")
	t.Setenv("MOWEN_MOCK_LOOP", "")
	svc := newApplyCandidateService(func() string { return t.TempDir() }, nil, nil, nil)

	// ① 正文为空（哪怕文件真有字节、读出来是空的）：不凭空气生成档案。
	extractCall(t, svc, "   ", "", "正文是空的")
	// ② 压根没接配置 DAO。
	extractCall(t, svc, "简历正文：张三，Go 工程师", "", "还没接模型配置")
	// ③ 接了 DAO 但没设全局默认（row 为 nil）。
	svc.configs = &fakeModelDao{}
	extractCall(t, svc, "简历正文：张三，Go 工程师", "", "还没设全局默认模型")
	// ④ DAO 那一支自己读失败：原始病因要跟着上来。
	svc.configs = &fakeModelDao{err: errors.New("库锁了")}
	extractCall(t, svc, "简历正文：张三，Go 工程师", "", "库锁了")
	// ⑤ 全局默认不完整（缺 baseUrl）：点名是 baseUrl 与 model 都要填。
	svc.configs = &fakeModelDao{row: &daosvc.GlobalDefaultModelRow{Provider: "mock", Model: "m"}}
	extractCall(t, svc, "简历正文：张三", "", "不完整")
	// ⑥ 模型回了自然语言（默认回声里没有 JSON 对象）：要说「没交出 JSON」，不许当成「档案是空的」。
	svc.configs = &fakeModelDao{row: mockCandidateRow()}
	extractCall(t, svc, "简历正文：张三", "", "没交出 JSON 对象")
}

// TestApplyCandidateService_ExtractRunsRealClientWithMock 跑通那一趟：mock 回一段带 JSON 围栏的话，
// 整条链（读配置 → 建客户端 → Chat → 取 JSON → 装档案 → 算还缺哪几项）真走一遍。
func TestApplyCandidateService_ExtractRunsRealClientWithMock(t *testing.T) {
	t.Setenv("MOWEN_MOCK_ERROR", "")
	t.Setenv("MOWEN_MOCK_LOOP", "")
	t.Setenv("MOWEN_MOCK_REPLY", `草稿如下：
`+"```json"+`
{"id":"cand_从模型抄来的","name":"张三","email":"zhang@example.com","phone":"13800000000",
 "location":"上海","title":"高级 Go 工程师","years_exp":6,"skills":["Go","Kubernetes"],
 "preferences":{"target_roles":["Go 后端"],"locations":["上海"],"remote_ok":true,"min_salary":300000,
 "exclude_words":["驻场"],"min_score":0.6,"max_per_company":2,"max_per_round":20}}
`+"```"+`
以上。`)
	svc := newApplyCandidateService(func() string { return t.TempDir() }, &fakeModelDao{row: mockCandidateRow()}, nil, nil)
	text := "张三，高级 Go 工程师，六年后端经验，熟悉 Go 与 Kubernetes。"
	draft := extractCall(t, svc, text, `D:\data\work\uploads\up_r1.docx`, "")

	if draft.Model != "mock-cand" {
		t.Errorf("草稿要点名这次 token 花在哪个模型上：%q", draft.Model)
	}
	c := draft.Candidate
	if c == nil {
		t.Fatal("跑通时必须有草稿")
	}
	// id 一律抹掉：换了 id 等于另建一个员工，而库里那些投递记录还挂在旧 id 上。
	if c.ID != "" {
		t.Errorf("模型给的 id 必须抹掉，实得 %q", c.ID)
	}
	if c.Name != "张三" || c.Email != "zhang@example.com" || c.YearsExp != 6 || len(c.Skills) != 2 {
		t.Errorf("草稿字段没按模型给的填：%+v", c)
	}
	p := c.Preferences
	if p.MinSalary != 300000 || !p.RemoteOK || p.MinScore != 0.6 || p.MaxPerRound != 20 ||
		len(p.TargetRoles) != 1 || len(p.ExcludeWords) != 1 {
		t.Errorf("偏好没填上：%+v", p)
	}
	// 正文与原件路径以我们手上的为准，不是模型说的。
	if c.ResumeText != text {
		t.Errorf("正文该是读出来那一份：%q", c.ResumeText)
	}
	if c.ResumePath != `D:\data\work\uploads\up_r1.docx` {
		t.Errorf("原件路径没带进草稿：%q", c.ResumePath)
	}
	if len(draft.Missing) != 0 {
		t.Errorf("齐的草稿不该报缺项：%v", draft.Missing)
	}
}

// TestApplyCandidateService_ExtractKeepsMissingNamed 模型只抽出姓名时，「还缺哪几项」必须当场点名：
// 投递会撞在「表单填不进」上，那句话说在保存之前才有用。
func TestApplyCandidateService_ExtractKeepsMissingNamed(t *testing.T) {
	t.Setenv("MOWEN_MOCK_ERROR", "")
	t.Setenv("MOWEN_MOCK_LOOP", "")
	t.Setenv("MOWEN_MOCK_REPLY", `{"name":"李四"}`)
	svc := newApplyCandidateService(func() string { return t.TempDir() }, &fakeModelDao{row: mockCandidateRow()}, nil, nil)
	draft := extractCall(t, svc, "李四的简历", "", "")
	got := strings.Join(draft.Missing, "|")
	for _, want := range []string{"邮箱", "电话", "目标职位"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺项要点名 %s，实得 %q", want, got)
		}
	}
	// 简历正文与原件至少有一格是齐的（这一格由我们填进草稿），不该报缺。
	if strings.Contains(got, "简历正文或原件") {
		t.Errorf("正文已由我们填上，不该再报缺：%q", got)
	}
}

// TestApplyCandidateService_ExtractRefusesBlankResume 正文只有空白（换行/制表）＝没读到东西：
// 一次模型调用都不许花，更不能回一张「看着齐」的草稿。
func TestApplyCandidateService_ExtractRefusesBlankResume(t *testing.T) {
	svc := newApplyCandidateService(func() string { return t.TempDir() }, &fakeModelDao{row: mockCandidateRow()}, nil, nil)
	extractCall(t, svc, "\n\t \r", "", "正文是空的")
}

func TestCandidateJSONObject(t *testing.T) {
	// ① 干净的 JSON 原样取。
	if b, err := candidateJSONObject(`{"a":1}`); err != nil || string(b) != `{"a":1}` {
		t.Errorf("整段就是 JSON：%q err=%v", b, err)
	}
	// ② 前后各带一句中文说明 + 代码块围栏：只承认第一对到最后一对花括号之间。
	content := "好的，这是档案：\n```json\n{\"name\":\"张三\",\"skills\":[\"Go\"]}\n```"
	b, err := candidateJSONObject(content)
	if err != nil {
		t.Fatalf("带围栏的回复要能取出对象：%v", err)
	}
	if !strings.HasPrefix(string(b), "{") || !strings.HasSuffix(string(b), "}") {
		t.Errorf("取出的不是一段对象：%q", b)
	}
	if !strings.Contains(string(b), "张三") {
		t.Errorf("内容丢了：%q", b)
	}
	// ③ 一句自然语言：必须报错并带回原文，不能回空对象（空对象＝「模型说这份简历什么都没写」）。
	_, err = candidateJSONObject("这份简历信息不足，无法抽取。")
	if err == nil {
		t.Fatal("没有 JSON 时必须报错")
	}
	if !strings.Contains(err.Error(), "信息不足") {
		t.Errorf("报错要带上原文片段好诊断：%q", err)
	}
	// ④ 只有左括号（被长度拦腰截断）：同样报错，不许拼一段残缺 JSON 去 Unmarshal。
	if _, err := candidateJSONObject(`{"name":"张三"`); err == nil {
		t.Error("缺右括号要报错，不能当成空档案")
	}
}

// TestCandidateUserPrompt_ClipsAndSaysSo 裁了多少要说在正文里：不说＝模型以为简历就这么短，
// 于是它按半份材料出一张「齐的」档案。
func TestCandidateUserPrompt_ClipsAndSaysSo(t *testing.T) {
	short := candidateUserPrompt("一二三", 10)
	if !strings.Contains(short, "一二三") || strings.Contains(short, "已截到") {
		t.Errorf("未超限不该改动：%q", short)
	}
	long := candidateUserPrompt(strings.Repeat("字", 12), 5)
	if !strings.Contains(long, "已截到前 5 字") || !strings.Contains(long, "共 12 字") {
		t.Errorf("超限要说明裁了多少：%q", long)
	}
	if len([]rune(strings.Split(long, "……")[0])) > 20 {
		t.Errorf("正文没真裁下去：%q", long)
	}
	// 上限 0 = 不裁（配置读不出来时的兜底，不能让档案面板永远生成半份）。
	if strings.Contains(candidateUserPrompt(strings.Repeat("字", 30), 0), "已截到") {
		t.Error("上限 0 不该裁")
	}
}
