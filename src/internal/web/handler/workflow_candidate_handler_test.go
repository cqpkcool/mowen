package handler

// AI 求职员工档案三条出口的判据（第 14 轮 C 段）。
//
// 这三条路由只有两种坏法值得钉：
//   - 把「读不出来」说成「不存在」（404 / configured:false）——用户会去覆盖那份还能救的原文；
//   - 把「没成功」说成成功（回一句已保存而盘上什么都没变，或抽档案失败却回一张空草稿）。
//
// 另加一条纯路由形状的：字面段 candidate 必须赢过 /:id 通配，否则 GET 会被当成
// 「取 id=candidate 的那条工作流」，界面上看到的就是一片与工作流无关的错误。
//
// 模型与 docproc 都不在这一层：这里用 fakeCandSvc 把三条出口的契约钉死，
// 真跑一遍模型那一条住在 web 包（apply_candidate_extract_test.go）。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// fakeCandSvc 档案服务桩：三支的返回值都由字段给定，顺便记下提取那一步收到的正文与路径。
type fakeCandSvc struct {
	load    *applypilot.Candidate
	cause   string
	saved   *applypilot.Candidate
	saveErr error
	draft   *applypilot.CandidateDraft
	extErr  error
	gotText string
	gotPath string
}

func (f *fakeCandSvc) Load() (*applypilot.Candidate, string) { return f.load, f.cause }

func (f *fakeCandSvc) Save(c *applypilot.Candidate) error { f.saved = c; return f.saveErr }

func (f *fakeCandSvc) Extract(_ context.Context, text, path string) (*applypilot.CandidateDraft, error) {
	f.gotText, f.gotPath = text, path
	if f.extErr != nil {
		return nil, f.extErr
	}
	return f.draft, nil
}

// wfCandServer 只装档案这一族（store/scheduler/ap 都给 nil）：
// nil store 顺带证明「档案路由赢过 /:id 通配」——被通配吃掉的话代码会是 WORKFLOW_NOT_READY。
func wfCandServer(t *testing.T, cs CandidateService, rootDir string) *httptest.Server {
	t.Helper()
	router := services.NewRouter()
	NewWorkflowHandler(nil, nil, nil).withCandidate(cs, &stubConfig{rootDir: rootDir}).register(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

// candRawCall 发一次带体的请求（wfCall 那条只发 nil 体，PUT/POST 用它）。
func candRawCall(t *testing.T, srv *httptest.Server, method, path, contentType string, body []byte, wantStatus int) map[string]any {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("%s %s: 回包不是 JSON：%v", method, path, err)
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s 状态码 %d，应为 %d；回包=%v", method, path, resp.StatusCode, wantStatus, out)
	}
	return out
}

// candMultipartCall 按页面那条真实形状发一份文件（字段名 file）。
func candMultipartCall(t *testing.T, srv *httptest.Server, fileName string, content []byte, wantStatus int) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/extract", w.FormDataContentType(), buf.Bytes(), wantStatus)
}

func candCode(t *testing.T, out map[string]any) string {
	t.Helper()
	code, _ := out["code"].(string)
	return code
}

// ① 未装配 / 路由优先级：三条出口统一 503，且这句是档案那一族的、不是工作流那一族的。
func TestCandidateRoutes_NotAssembledDegradesTo503(t *testing.T) {
	srv := wfCandServer(t, nil, t.TempDir())
	cases := []struct {
		method, path string
		body         []byte
	}{
		{"GET", "/api/ai/workflows/candidate", nil},
		{"PUT", "/api/ai/workflows/candidate", []byte(`{"name":"张三"}`)},
	}
	for _, cs := range cases {
		out := candRawCall(t, srv, cs.method, cs.path, "application/json", cs.body, 503)
		if candCode(t, out) != "CANDIDATE_NOT_READY" {
			t.Errorf("%s %s：未装配时要报「档案模块未装配」，实得 %v", cs.method, cs.path, out)
		}
	}
	// 提取那一条同样先过装配闸：未装配时对任何请求体都回 503，不许先去碰用户上传的那些字节再说话。
	out := candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/extract", "application/json", []byte(`{}`), 503)
	if !strings.Contains(candCode(t, out), "CANDIDATE") {
		t.Errorf("提取出口的报错要落在档案这一族：%v", out)
	}
	// 字面段必须赢过 /:id：同一条 GET 若被通配接管，nil store 会先报 WORKFLOW_NOT_READY。
	if candCode(t, out) == "WORKFLOW_NOT_READY" {
		t.Error("candidate 被 /:id 通配吃掉了：档案面板会显示工作流的错误")
	}
}

// ② GET 的三态：真没配 / 读不出来 / 读得出来，三种形状各回各的。
func TestGetCandidate_ThreeStates(t *testing.T) {
	// (a) 真没配 ⇒ 200 + configured:false（这是正常空态，页面要显示「还没建档案」而不是报错）。
	srv := wfCandServer(t, &fakeCandSvc{}, t.TempDir())
	d := wfData(t, candRawCall(t, srv, "GET", "/api/ai/workflows/candidate", "", nil, 200))
	if d["configured"] != false {
		t.Errorf("没配时 configured 应为 false，实得 %v", d)
	}
	if _, ok := d["candidate"]; ok {
		t.Errorf("没配时不该带一份空档案：%v", d)
	}

	// (b) 文件在却读不出来 ⇒ 500 + 病因（不许并进 (a)：那会把用户推向覆盖那份原文）。
	cause := "档案 JSON 解析失败：invalid character 'n'"
	srv = wfCandServer(t, &fakeCandSvc{cause: cause}, t.TempDir())
	out := candRawCall(t, srv, "GET", "/api/ai/workflows/candidate", "", nil, 500)
	if candCode(t, out) != "CANDIDATE_LOAD_FAILED" {
		t.Errorf("读不出来要单独一个码，实得 %v", out)
	}
	if msg, _ := out["message"].(string); !strings.Contains(msg, "解析失败") {
		t.Errorf("病因要跟着回给前端：%q", msg)
	}

	// (c) 读得出来 ⇒ 档案本体 + 还缺哪几项。
	srv = wfCandServer(t, &fakeCandSvc{load: &applypilot.Candidate{ID: "cand_1", Name: "张三"}}, t.TempDir())
	d = wfData(t, candRawCall(t, srv, "GET", "/api/ai/workflows/candidate", "", nil, 200))
	if d["configured"] != true {
		t.Fatalf("有档案时 configured 必须为 true：%v", d)
	}
	c, _ := d["candidate"].(map[string]any)
	if c["name"] != "张三" || c["id"] != "cand_1" {
		t.Errorf("档案没原样回：%v", d)
	}
	missing, _ := d["missing"].([]any)
	if len(missing) < 2 {
		t.Fatalf("只有姓名的档案必须报缺邮箱/电话那几项，实得 %v", d["missing"])
	}
}

// ③ PUT 不许丢的那三格：id、created_at、简历正文与原件路径。
func TestSaveCandidate_PreservesIdentityAndResume(t *testing.T) {
	prev := &applypilot.Candidate{ID: "cand_keep", CreatedAt: 1730000000000, Name: "旧名",
		ResumeText: "简历原件正文", ResumePath: `D:\data\work\uploads\up_old.docx`, Status: "paused"}
	svc := &fakeCandSvc{load: prev}
	srv := wfCandServer(t, svc, t.TempDir())
	// 界面上只提交了可编辑的那几格（正文与原件压根不在表单里）。
	out := candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json",
		[]byte(`{"name":"新名","email":"a@b.com"}`), 200)
	if svc.saved == nil {
		t.Fatalf("说已保存却没落到服务（回包=%v）", out)
	}
	if svc.saved.ID != "cand_keep" {
		t.Errorf("id 被换掉了（等于另建一个员工，库里的投递记录还挂在旧 id 上）：%q", svc.saved.ID)
	}
	if svc.saved.CreatedAt != prev.CreatedAt {
		t.Errorf("created_at 被抹平了：%d", svc.saved.CreatedAt)
	}
	if svc.saved.UpdatedAt == 0 || svc.saved.UpdatedAt < prev.CreatedAt {
		t.Errorf("updated_at 没推进：%d", svc.saved.UpdatedAt)
	}
	if svc.saved.Name != "新名" || svc.saved.Email != "a@b.com" {
		t.Errorf("表单上改的那两格没落进去：%+v", svc.saved)
	}
	if svc.saved.ResumeText != "简历原件正文" || svc.saved.ResumePath != prev.ResumePath {
		t.Errorf("表单里没有的那两格被抹掉了：定制与真投递就发不出那份原件（%q / %q）", svc.saved.ResumeText, svc.saved.ResumePath)
	}
	if svc.saved.Status != "paused" {
		t.Errorf("状态被重置了：%q", svc.saved.Status)
	}
	// 回包要带着服务端真正落下的那一份（页面按它重画，不许前端自己编时间）。
	d := wfData(t, out)
	back, _ := d["candidate"].(map[string]any)
	if back["id"] != "cand_keep" {
		t.Errorf("回包里的 id 不对：%v", d)
	}
}

func TestSaveCandidate_FirstProfileGetsID(t *testing.T) {
	svc := &fakeCandSvc{}
	srv := wfCandServer(t, svc, t.TempDir())
	candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json", []byte(`{"name":"张三"}`), 200)
	if svc.saved == nil || !strings.HasPrefix(svc.saved.ID, "cand-") {
		t.Fatalf("第一份档案要生成 id：%+v", svc.saved)
	}
	if svc.saved.Status != "active" || svc.saved.CreatedAt == 0 || svc.saved.UpdatedAt == 0 {
		t.Errorf("缺省状态与两个时间戳都要填上：%+v", svc.saved)
	}
}

// ④ 盘上那份读不出来时不许盖掉：原文是唯一线索，盖了就没法修了。
func TestSaveCandidate_RefusesToOverwriteUnreadable(t *testing.T) {
	svc := &fakeCandSvc{cause: "档案 JSON 解析失败：坏在半截文件"}
	srv := wfCandServer(t, svc, t.TempDir())
	out := candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json", []byte(`{"name":"张三"}`), 500)
	if candCode(t, out) != "CANDIDATE_LOAD_FAILED" {
		t.Errorf("要单独一个读失败的码：%v", out)
	}
	if svc.saved != nil {
		t.Error("读不出来的那一份被盖掉了")
	}
	if msg, _ := out["message"].(string); !strings.Contains(msg, "不保存") {
		t.Errorf("要说清「因此这次不保存」：%q", msg)
	}
}

// ⑤ 坏请求体当场点名，不被洗成「一份全空的档案」。
func TestSaveCandidate_BadBodyIs400NotEmptyProfile(t *testing.T) {
	svc := &fakeCandSvc{load: &applypilot.Candidate{ID: "cand_x", Name: "张三", Email: "z@e.com"}}
	srv := wfCandServer(t, svc, t.TempDir())
	for _, body := range []string{``, `   `, `{"name":`, `{"name":123}`} {
		out := candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json", []byte(body), 400)
		if candCode(t, out) != "CANDIDATE_BAD_BODY" {
			t.Errorf("体 %q 要报坏请求体：%v", body, out)
		}
	}
	if svc.saved != nil {
		t.Error("坏体一次都不许落到保存那一步")
	}
	// 服务层报错 ⇒ 500 并带上原因，界面才知道「已保存」那句没发生过。
	svc.saveErr = errors.New("磁盘满了")
	out := candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json", []byte(`{"name":"李四"}`), 500)
	if msg, _ := out["message"].(string); !strings.Contains(msg, "磁盘满了") {
		t.Errorf("写盘失败的原因要上交：%q", msg)
	}
}

// ⑥ 提取：格式闸门、空正文闸门、原件落 uploads、以及模型侧报错各说各话。
func TestExtractCandidate_NamedFailuresAndOriginalFile(t *testing.T) {
	root := t.TempDir()

	// (a) 没有 file 字段：400，不是「生成了一份空档案」。
	srv := wfCandServer(t, &fakeCandSvc{}, root)
	out := candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/extract", "application/json", []byte(`{}`), 400)
	if candCode(t, out) != "CANDIDATE_BAD_FORM" {
		t.Errorf("非 multipart 要点名表单形状：%v", out)
	}

	// (b) 没有正文读者的格式（旧版 .xls / 压缩包）：报错必须列出能读的有哪几种。
	out = candMultipartCall(t, srv, "resume.zip", []byte("PK\x03\x04 fake"), 400)
	if candCode(t, out) != "CANDIDATE_UNSUPPORTED_EXT" {
		t.Fatalf("不支持的格式要单独一个码：%v", out)
	}
	msg, _ := out["message"].(string)
	for _, want := range []string{"pdf", "docx", "xlsx"} {
		if !strings.Contains(msg, want) {
			t.Errorf("拒绝语要列出能读的格式，缺 %s：%q", want, msg)
		}
	}

	// (c) 文本简历但不是有效 UTF-8（GBK/UTF-16 存盘）：说「读出来是空的」，不猜编码。
	srv = wfCandServer(t, &fakeCandSvc{}, root)
	out = candMultipartCall(t, srv, "resume.txt", []byte{0xFF, 0xFE, 0x00, 0x01, 0x02}, 400)
	if candCode(t, out) != "CANDIDATE_EMPTY_TEXT" {
		t.Errorf("非 UTF-8 文本要单独点名：%v", out)
	}

	// (d) 配置服务没装配：原件没处存，必须降级而不是只把正文留着假装成功。
	routerOnly := services.NewRouter()
	NewWorkflowHandler(nil, nil, nil).withCandidate(&fakeCandSvc{}, nil).register(routerOnly)
	bad := httptest.NewServer(routerOnly)
	t.Cleanup(bad.Close)
	out = candMultipartCall(t, bad, "resume.txt", []byte("张三 Go 工程师"), 503)
	if msg, _ := out["message"].(string); !strings.Contains(msg, "配置服务") {
		t.Errorf("要说清是配置没装配：%v", out)
	}
}

func TestExtractCandidate_HappyPathStoresOriginalAndReturnsDraft(t *testing.T) {
	root := t.TempDir()
	svc := &fakeCandSvc{draft: &applypilot.CandidateDraft{
		Candidate: &applypilot.Candidate{Name: "张三", Email: "z@e.com"},
		Model:     "mock-cand",
		Missing:   []string{"电话"},
	}}
	srv := wfCandServer(t, svc, root)
	text := "张三\n高级 Go 工程师\n邮箱 z@e.com\n技能：Go、PostgreSQL\n"
	out := candMultipartCall(t, srv, "简历.txt", []byte(text), 200)
	d := wfData(t, out)
	if d["model"] != "mock-cand" {
		t.Errorf("要点名这次 token 花在哪个模型上：%v", d)
	}
	if ch, _ := d["chars"].(float64); int(ch) != len([]rune(text)) {
		t.Errorf("回执的字数应与读到的正文同尺：%v vs %d", d["chars"], len([]rune(text)))
	}
	missing, _ := d["missing"].([]any)
	if len(missing) != 1 || missing[0] != "电话" {
		t.Errorf("缺项要原样上屏：%v", d["missing"])
	}
	cand, _ := d["candidate"].(map[string]any)
	if cand["name"] != "张三" {
		t.Errorf("草稿没回给前端：%v", d)
	}

	// 原件必须真落进 uploads，且档案里那一格指向它：只留正文不留原件＝我们承认读得到却发不出去。
	path, _ := d["resumePath"].(string)
	if path == "" {
		t.Fatal("没回原件落点")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("回包说原件在这里，盘上却没有：%v", err)
	}
	if !strings.HasPrefix(filepath.Dir(path), filepath.Clean(filepath.Join(root, "work", "uploads"))) {
		t.Errorf("原件必须落在 uploads 目录里：%q", path)
	}
	if svc.gotPath != path {
		t.Errorf("交给提取的原件路径与回包不一致：%q vs %q", svc.gotPath, path)
	}
	if !strings.Contains(svc.gotText, "高级 Go 工程师") {
		t.Errorf("交给模型的正文不对：%q", svc.gotText)
	}
}

func TestExtractCandidate_HtmlResumeStripsTags(t *testing.T) {
	svc := &fakeCandSvc{draft: &applypilot.CandidateDraft{Candidate: &applypilot.Candidate{Name: "张三"}, Model: "m"}}
	srv := wfCandServer(t, svc, t.TempDir())
	body := []byte("<html><head><style>b{color:red}</style></head><body><h1>张三</h1>" +
		"<p>高级 <b>Go</b> 工程师</p><script>var x=1;</script></body></html>")
	candMultipartCall(t, srv, "resume.html", body, 200)
	if strings.Contains(svc.gotText, "<") || strings.Contains(svc.gotText, "color:red") || strings.Contains(svc.gotText, "var x=1") {
		t.Errorf("html 的标签与内联脚本要剥掉，模型吃的是正文：%q", svc.gotText)
	}
	if !strings.Contains(svc.gotText, "张三") || !strings.Contains(svc.gotText, "Go") {
		t.Errorf("剥标签不能把正文一起剥掉：%q", svc.gotText)
	}
}

func TestExtractCandidate_DocWithoutReaderAndModelErrors(t *testing.T) {
	root := t.TempDir()
	// (a) 有注册表、内容却是坏的：读正文那一步的病因要上屏（这一支走 docproc，不走文本兜底）。
	srv := wfCandServer(t, &fakeCandSvc{}, root)
	out := candMultipartCall(t, srv, "resume.docx", []byte("这不是一个 zip 包"), 500)
	if candCode(t, out) != "CANDIDATE_READ_FAILED" {
		t.Errorf("文档读不出来要单独一个码：%v", out)
	}

	// (b) 模型侧报错：原样上交，不许回一张空草稿让页面画成「这份简历什么都没写」。
	svc := &fakeCandSvc{extErr: errors.New("模型没交出 JSON 对象：回的是自然语言")}
	srv = wfCandServer(t, svc, root)
	out = candMultipartCall(t, srv, "resume.txt", []byte("张三，Go 工程师"), 500)
	if candCode(t, out) != "CANDIDATE_EXTRACT_FAILED" {
		t.Errorf("提取失败要单独一个码：%v", out)
	}
	if msg, _ := out["message"].(string); !strings.Contains(msg, "自然语言") {
		t.Errorf("模型侧的病因要跟着上来：%q", msg)
	}
}

// ⑦ 文件名那一格会被拼进磁盘路径与扩展名推导，所以闸门必须在。判据按可观察的形状来：
// 真正的落点名是我们自己生成的 up_*，客户端给的那个名字只用来判格式——
// 于是「不管客户端怎么递，原件都不会出现在 uploads 之外」才是这条链成立的说法。
// （Go 的 multipart 读者会先把路径成分剥掉，那是第一道；handler 里的名字闸门与 up_ 前缀是第二道。）
func TestExtractCandidate_NeverWritesOutsideUploads(t *testing.T) {
	root := t.TempDir()
	uploads := filepath.Clean(filepath.Join(root, "work", "uploads"))
	svc := &fakeCandSvc{draft: &applypilot.CandidateDraft{Candidate: &applypilot.Candidate{Name: "张三"}, Model: "m"}}
	srv := wfCandServer(t, svc, root)
	for _, name := range []string{`../../evil.txt`, `..\evil.txt`, "evil.txt"} {
		var buf bytes.Buffer
		boundary := "r14boundary"
		buf.WriteString("--" + boundary + "\r\n")
		buf.WriteString("Content-Disposition: form-data; name=\"file\"; filename=\"" + name + "\"\r\n")
		buf.WriteString("Content-Type: text/plain\r\n\r\n")
		buf.WriteString("张三 Go 工程师\r\n")
		buf.WriteString("--" + boundary + "--\r\n")
		out := candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/extract",
			"multipart/form-data; boundary="+boundary, buf.Bytes(), 200)
		d := wfData(t, out)
		p, _ := d["resumePath"].(string)
		if filepath.Dir(filepath.Clean(p)) != uploads && !strings.HasPrefix(filepath.Dir(filepath.Clean(p))+string(os.PathSeparator), uploads+string(os.PathSeparator)) {
			t.Errorf("文件名 %q 的原件落到了 uploads 之外：%q", name, p)
		}
		if base := filepath.Base(p); !strings.HasPrefix(base, "up_") || !strings.HasSuffix(base, ".txt") {
			t.Errorf("落点必须由我们改名（up_*），实得 %q", base)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "evil.txt")); err == nil {
		t.Error("穿越名在数据根拉出了一个文件")
	}
}
