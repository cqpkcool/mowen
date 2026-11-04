package web

// 档案写侧与「每轮现读」的判据（第 14 轮 A 段）。
//
// 承重的不是「读能用、写也能用」这两条各自成立，而是那一条把它们接起来的性质：
// **保存之后不重启，下一轮就读到新的一份**。旧形状是 factory 在装配时读一次、把结果冻进
// runner 的字段——界面上那条「保存」只改盘，用户按下去照样得到「无候选人配置，请去配
// candidate.json」，而那格空档会被读成「界面保存没生效」，真凶其实是那份装配期快照。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/common"
)

// candPath 取盘上那份档案的绝对路径（测试自己拼一次，用来验写侧落点与读侧同一处）。
func candPath(rootDir string) string {
	return filepath.Join(rootDir, common.ApplyPilotDirName, "candidate.json")
}

func TestSaveApplyCandidate_RoundTripAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	want := &applypilot.Candidate{
		ID:         "cand_r1",
		Name:       "李四",
		Email:      "lisi@example.com",
		Phone:      "13800000000",
		Title:      "高级 Go 工程师",
		YearsExp:   6,
		Skills:     []string{"Go", "PostgreSQL"},
		ResumePath: filepath.Join(dir, "up_r1.txt"),
		Preferences: applypilot.Prefs{
			TargetRoles:   []string{"Go 后端"},
			Locations:     []string{"上海"},
			RemoteOK:      true,
			MinSalary:     300000,
			MinScore:      0.65,
			MaxPerCompany: 2,
			MaxPerRound:   15,
		},
		Status:    "active",
		CreatedAt: 1730000000000,
		UpdatedAt: 1730000000001,
	}
	if err := saveApplyCandidate(dir, want); err != nil {
		t.Fatalf("保存应成功：%v", err)
	}
	got, cause := loadApplyCandidate(dir)
	if cause != "" {
		t.Fatalf("刚存的档案却带着病因：%q", cause)
	}
	if got == nil {
		t.Fatal("保存后读回 nil")
	}
	// 逐字段比而不是整份比：ColumnErrs 只住在读侧，整份比会把它算成差异。
	if got.ID != want.ID || got.Name != want.Name || got.Email != want.Email || got.Phone != want.Phone ||
		got.Title != want.Title || got.YearsExp != want.YearsExp || got.Status != want.Status ||
		got.CreatedAt != want.CreatedAt || got.UpdatedAt != want.UpdatedAt || got.ResumePath != want.ResumePath {
		t.Fatalf("标量字段没原样回：%+v", got)
	}
	if strings.Join(got.Skills, ",") != "Go,PostgreSQL" {
		t.Errorf("技能清单没原样回：%v", got.Skills)
	}
	p := got.Preferences
	if strings.Join(p.TargetRoles, ",") != "Go 后端" || strings.Join(p.Locations, ",") != "上海" ||
		!p.RemoteOK || p.MinSalary != 300000 || p.MinScore != 0.65 || p.MaxPerCompany != 2 || p.MaxPerRound != 15 {
		t.Errorf("偏好没原样回：%+v", p)
	}
	// 临时文件必须被改名吃掉：留下一份 candidate.json.tmp 意味着「替换」那一步其实没成，
	// 而下一次保存会盖住这条唯一的线索。
	if _, err := os.Stat(candPath(dir) + ".tmp"); err == nil {
		t.Error("盘上残留 candidate.json.tmp：原子替换没走完")
	}
	// 落点必须是 <数据根>/applypilot/candidate.json——与 rootlayout 登记的目录名同源，别自己拼第二处。
	if _, err := os.Stat(candPath(dir)); err != nil {
		t.Fatalf("档案没落在登记的那一格：%v", err)
	}
}

func TestSaveApplyCandidate_RefusesUnusableInput(t *testing.T) {
	dir := t.TempDir()
	// ① 数据根没定：没处可写，必须回 error 而不是悄悄丢一次保存。
	if err := saveApplyCandidate("", &applypilot.Candidate{ID: "c"}); err == nil {
		t.Error("rootDir 为空必须报错")
	}
	// ②  nil 档案。
	if err := saveApplyCandidate(dir, nil); err == nil {
		t.Error("没有档案内容必须报错")
	}
	// ③ 缺 id：loadApplyCandidate 认「缺 id」为不能用，写出去就是一份下一轮读不动的档案，
	//    而用户在界面上刚看到「已保存」。
	err := saveApplyCandidate(dir, &applypilot.Candidate{Name: "张三"})
	if err == nil {
		t.Fatal("缺 id 的档案必须拒绝")
	}
	if !strings.Contains(err.Error(), "id") {
		t.Errorf("报错要点名是 id：%q", err)
	}
	if _, statErr := os.Stat(candPath(dir)); statErr == nil {
		t.Error("拒绝的那一次不许在盘上留下半个文件")
	}
}

// TestApplyCandidateSource_SeesSavedProfileWithoutRestart 这一族承重的那一条：
// 同一个 runner 依赖（同一个闭包、同一次装配）在保存之后必须立刻读到新档案。
func TestApplyCandidateSource_SeesSavedProfileWithoutRestart(t *testing.T) {
	dir := t.TempDir()
	src := applyCandidateSource(func() string { return dir })

	// 装配后、还没配档案：回「没配」（病因空，让跳过文案去指路）。
	if c, q, cause := src(); c != nil || cause != "" || q.Keywords != "" {
		t.Fatalf("空白数据根应回「没配」且不带条件：c=%v q=%+v cause=%q", c, q, cause)
	}
	if err := saveApplyCandidate(dir, &applypilot.Candidate{
		ID: "cand_r2", Name: "王五", Preferences: applypilot.Prefs{
			TargetRoles: []string{"Go 后端", "云原生"}, Locations: []string{"杭州", "远程"},
			RemoteOK: true, MinSalary: 260000,
		},
	}); err != nil {
		t.Fatal(err)
	}
	// 不重启、不重新装配：第二次调用就要看见刚存的那一份。
	c, q, cause := src()
	if c == nil || cause != "" {
		t.Fatalf("保存后仍读不到档案（就是界面上那句「无候选人配置」的成因）：c=%v cause=%q", c, cause)
	}
	if c.Name != "王五" || c.ID != "cand_r2" {
		t.Fatalf("读到的是旧的一份：%+v", c)
	}
	// 检索条件跟着档案现算：只换档案不换条件，等于用新职位去搜旧关键词。
	if q.Keywords != "Go 后端 云原生" || q.Location != "杭州 远程" || !q.Remote || q.MinSalary != 260000 {
		t.Errorf("抓取条件没跟着新档案走：%+v", q)
	}

	// 再存一次（改头衔）：同一闭包第二次读还得跟上——「每轮现读」不是只读第一次。
	if err := saveApplyCandidate(dir, &applypilot.Candidate{
		ID: "cand_r2", Name: "王五", Title: "平台工程师",
		Preferences: applypilot.Prefs{TargetRoles: []string{"平台工程"}},
	}); err != nil {
		t.Fatal(err)
	}
	c2, q2, cause2 := src()
	if c2 == nil || cause2 != "" || c2.Title != "平台工程师" || q2.Keywords != "平台工程" {
		t.Fatalf("第二份档案没被现读到：c=%+v q=%+v cause=%q", c2, q2, cause2)
	}
}

func TestApplyCandidateSource_UnreadableFileNamesCause(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(candPath(dir)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(candPath(dir), []byte("{坏的 json"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, q, cause := applyCandidateSource(func() string { return dir })()
	if c != nil {
		t.Fatalf("坏档案不该当能用交出去：%+v", c)
	}
	if cause == "" || !strings.Contains(cause, "解析失败") {
		t.Fatalf("必须点名「这一份读不出来」，否则文案会指路去覆盖它：%q", cause)
	}
	if q != (applypilot.Query{}) {
		t.Errorf("读不出来时不许留下一份旧条件：%+v", q)
	}
	// rootDir 没定（裁剪构建、单测）：回「没配」而不是病因，也别 panic。
	nilC, nilQ, nilCause := applyCandidateSource(nil)()
	if nilC != nil || nilQ != (applypilot.Query{}) || nilCause != "" {
		t.Errorf("未装配时应回空的「没配」：%v %+v %q", nilC, nilQ, nilCause)
	}
}

// TestApplyCandidateQuery_NilProfileIsZeroQuery 派生函数单独钉：nil 与空偏好都回零条件，
// 而不是带着一份「看起来像默认值」的关键词去抓。
func TestApplyCandidateQuery_NilProfileIsZeroQuery(t *testing.T) {
	if q := applyCandidateQuery(nil); q != (applypilot.Query{}) {
		t.Errorf("没有档案应回零条件：%+v", q)
	}
	if q := applyCandidateQuery(&applypilot.Candidate{}); q.Keywords != "" || q.MinSalary != 0 || q.Remote {
		t.Errorf("空偏好不该编出条件：%+v", q)
	}
}

// TestSaveApplyCandidate_IndentIsReadableByGoAndHumans 档案是用户也会直接打开看的那一格：
// 必须是缩进 JSON，且落盘形状与 struct tag 一致（snake_case 那几枚）。
func TestSaveApplyCandidate_IndentIsReadableByGoAndHumans(t *testing.T) {
	dir := t.TempDir()
	if err := saveApplyCandidate(dir, &applypilot.Candidate{ID: "cand_r3", Name: "赵六", Skills: []string{"Go"}}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(candPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(b) {
		t.Fatalf("落盘的不是合法 JSON：%q", b)
	}
	if !strings.Contains(string(b), "\n  \"id\"") {
		t.Errorf("档案该是缩进 JSON（用户会直接开这一格看）：%q", b)
	}
	var back applypilot.Candidate
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.ID != "cand_r3" || back.Name != "赵六" {
		t.Errorf("序列化形状不对：%+v", back)
	}
}
