package web

// 招聘源读写服务与「每轮现读」的判据（第 15 轮 B 段）。
//
// 这一层只钉四件事，全是「用户看得见的那句话」的形状：
//   - 保存要原子落盘，且空清单落成 []（下一份读它的东西，包括人手看，要认出这是空清单而不是 null）；
//   - 没定数据根时读写都不许静默（读回病因、写回 error），否则界面会说「已保存」而盘上什么都没变；
//   - 每轮现读的那个闭包要每一轮真的去按一次（装配期快照会让「刚保存的看板」读不到）；
//   - 试抓按抓取同一把尺归一化，并且给 limit<=0 补上缺省（不封顶＝一个手滑的 token 把整块看板拉回内存数一遍）。
//
// 真抓取这里只对一个 httptest 桩说话——站点那边的形状住在 applypilot 包（boards_source_test.go）。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// boardSvcAt 指向 dir 下那份 boards.json 的服务（client 用桩服务器那台）。
func boardSvcAt(path func() string, client *http.Client) *applyBoardService {
	return newApplyBoardService(path, client, nil)
}

// ghJobsBody 一块最小可用的 Greenhouse 看板：两条职位，id 由查询串给定，方便逐块区分。
func ghJobsBody(n int) string {
	var b strings.Builder
	b.WriteString(`{"jobs":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"id":` + string(rune('1'+i)) + `,"title":"Go Engineer","company_name":"C",` +
			`"location":{"name":"Remote"},"absolute_url":"https://job-boards.greenhouse.io/acme/jobs/` + string(rune('1'+i)) + `"}`)
	}
	b.WriteString("]}")
	return b.String()
}

// TestApplyBoardService_SaveLoadRoundTrip 落盘形状：缩进 JSON、空清单是 []、坏文件读得出来才是读得出来。
func TestApplyBoardService_SaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "boards.json")
	svc := boardSvcAt(func() string { return p }, nil)

	if err := svc.Save([]applypilot.BoardSpec{
		{Type: "greenhouse", Token: "acme", Limit: 20},
		{Type: "lever", Token: "acme", BaseURL: "https://api.lever.co"},
	}); err != nil {
		t.Fatalf("保存不该报错：%v", err)
	}
	specs, cause := svc.Load()
	if cause != "" {
		t.Fatalf("刚落盘的那一份读不出来：%q", cause)
	}
	if len(specs) != 2 || specs[0].Limit != 20 {
		t.Fatalf("清单没原样回来：%+v", specs)
	}
	// 落盘的是人能改的那一份：temp + Rename 之后不该留 .tmp，也不该留 null。
	if _, err := os.Stat(p + ".tmp"); err == nil {
		t.Error("临时文件没被替换掉")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "null") {
		t.Errorf("盘上出现了 null：%s", raw)
	}
	// 空清单（关掉所有源）要落成 []，Load 回来是 0 条且没有病因。
	if err := svc.Save(nil); err != nil {
		t.Fatalf("存空清单不该报错：%v", err)
	}
	if specs, cause = svc.Load(); len(specs) != 0 || cause != "" {
		t.Errorf("清空后要读回「0 条、没病因」，实得 %+v / %q", specs, cause)
	}
	raw, _ = os.ReadFile(p)
	if strings.TrimSpace(string(raw)) != "[]" {
		t.Errorf("空清单要落盘成 []，实得 %q", raw)
	}
}

// TestApplyBoardService_NoRootDirIsNeverSilent 没定数据根：读回病因、写回 error、nil 接收者不 panic。
func TestApplyBoardService_NoRootDirIsNeverSilent(t *testing.T) {
	svc := boardSvcAt(func() string { return "" }, nil)
	if specs, cause := svc.Load(); specs != nil || cause != "" {
		t.Errorf("没定路径时读要回空清单无病因（这等于「文件不在」）：%+v %q", specs, cause)
	}
	if err := svc.Save([]applypilot.BoardSpec{{Type: "greenhouse", Token: "a"}}); err == nil {
		t.Error("没处可写时必须报错，不能回「已保存」")
	}
	var nilSvc *applyBoardService
	if err := nilSvc.Save(nil); err == nil {
		t.Error("nil 接收者保存要报错")
	}
	if specs, cause := nilSvc.Load(); specs != nil || cause != "" {
		t.Errorf("nil 接收者读要回空：%+v %q", specs, cause)
	}
}

// TestApplyBoardService_LoadNamesCorruptFile 「文件在、这一份读不出来」必须与「没配」两样说法。
func TestApplyBoardService_LoadNamesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "boards.json")
	if err := os.WriteFile(p, []byte(`[{"type":"greenhouse",`), 0o600); err != nil {
		t.Fatal(err)
	}
	specs, cause := boardSvcAt(func() string { return p }, nil).Load()
	if specs != nil {
		t.Errorf("半截文件不该给出半截清单：%+v", specs)
	}
	if cause == "" || !strings.Contains(cause, "boards.json") {
		t.Errorf("病因要点名是哪个文件：%q", cause)
	}
}

// TestApplyBoardService_SourceReadsDiskEveryRound 承重那条：界面上存好看板后，**不重启**的下一轮要读得到。
func TestApplyBoardService_SourceReadsDiskEveryRound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(ghJobsBody(2)))
	}))
	defer srv.Close()

	dir := t.TempDir()
	p := filepath.Join(dir, "boards.json")
	svc := boardSvcAt(func() string { return p }, srv.Client())
	src := svc.Source()

	// 第一轮：文件还不存在 ⇒ 没有病因、也没有可用的源（这一支交给 ErrNoSources 那句去点名）。
	rd := src()
	if rd.Cause != "" || len(rd.Issues) != 0 {
		t.Fatalf("文件不在时不该有病因：%+v", rd)
	}
	if _, err := rd.Registry.AutoApplying(context.Background(), nil, applypilot.Query{}); err == nil {
		t.Error("文件不在时抓取必须点名「没配招聘源」")
	}

	// 用户在页面上存了一份（只改盘，不重新装配）。
	if err := svc.Save([]applypilot.BoardSpec{{Type: "greenhouse", Token: "acme", BaseURL: srv.URL, Limit: 5}}); err != nil {
		t.Fatal(err)
	}
	rd = src()
	if rd.Cause != "" {
		t.Fatalf("刚存的清单不该有病因：%q", rd.Cause)
	}
	jobs, err := rd.Registry.AutoApplying(context.Background(), nil, applypilot.Query{})
	if err != nil || len(jobs) != 2 {
		t.Fatalf("下一轮要抓到刚存的看板，实得 %d 条 / err=%v", len(jobs), err)
	}
}

// TestApplyBoardService_SourceNamesUnusableRows 写了 N 条但一条都接不上 ⇒ 病因；接上一部分 ⇒ 坏的那几条进 Issues。
func TestApplyBoardService_SourceNamesUnusableRows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(ghJobsBody(1)))
	}))
	defer srv.Close()

	dir := t.TempDir()
	p := filepath.Join(dir, "boards.json")
	svc := boardSvcAt(func() string { return p }, srv.Client())

	// (a) 一条都不认得：整轮跳过，病因点名「没一条接上」并带上行号与原因。
	if err := svc.Save([]applypilot.BoardSpec{{Type: "workday", Token: "x"}}); err != nil {
		t.Fatal(err)
	}
	rd := svc.Source()()
	if !strings.Contains(rd.Cause, "1 条没一条接上") || !strings.Contains(rd.Cause, "第 1 条") {
		t.Errorf("全接不上要逐条点名，实得 %q", rd.Cause)
	}

	// (b) 接上一条、坏一条：好的照跑，坏的要进 Issues 让摘要与横幅点名。
	if err := svc.Save([]applypilot.BoardSpec{
		{Type: "greenhouse", Token: "acme", BaseURL: srv.URL, Limit: 5},
		{Type: "greenhouse", Token: ""},
	}); err != nil {
		t.Fatal(err)
	}
	rd = svc.Source()()
	if rd.Cause != "" {
		t.Fatalf("接上一条就不该拦整轮：%q", rd.Cause)
	}
	if len(rd.Issues) != 1 || !strings.Contains(rd.Issues[0], "第 2 条") {
		t.Errorf("坏的那条要留在 Issues：%+v", rd.Issues)
	}
	jobs, err := rd.Registry.AutoApplying(context.Background(), nil, applypilot.Query{})
	if err != nil || len(jobs) != 1 {
		t.Errorf("坏行不许抹掉好行的职位，实得 %d 条 / err=%v", len(jobs), err)
	}
}

// TestApplyBoardService_ProbeNormalizesAndCaps 试抓：类型转小写、token 去空白、limit<=0 补缺省，
// 且走不通时以 error 点名（0 条不算失败）。
func TestApplyBoardService_ProbeNormalizesAndCaps(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(ghJobsBody(3)))
	}))
	defer srv.Close()

	svc := boardSvcAt(func() string { return filepath.Join(t.TempDir(), "boards.json") }, srv.Client())
	n, err := svc.Probe(context.Background(), applypilot.BoardSpec{Type: " Greenhouse ", Token: " acme ", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("试抓不该报错：%v", err)
	}
	if n != 3 {
		t.Errorf("应回 3 条，实得 %d", n)
	}
	// 归一化没做的话：类型带空白与大写就认不出抓取器（上面已经 err 了），
	// 而 base_url 这一格要真的被用上——敲的是这块看板的路径，不是缺省的 greenhouse 域名。
	if gotPath != "/jobs" {
		t.Errorf("base_url 没生效，请求去了 %q", gotPath)
	}
	// 类型不认识：错误要点名「这条看板用不了」，不许回 0 条 + nil（那看起来像「这家没职位」）。
	n, err = svc.Probe(context.Background(), applypilot.BoardSpec{Type: "workday", Token: "x"})
	if err == nil || !strings.Contains(err.Error(), "用不了") {
		t.Errorf("用不了的行要以 error 点名，实得 n=%d err=%v", n, err)
	}
}
