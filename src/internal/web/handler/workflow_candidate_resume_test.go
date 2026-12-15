package handler

// 简历三条出口（版式清单 / 按数据渲染的预览 / 导出下载）的判据（批次 1）。
//
// 这一族最贵的三种坏法，各钉一条：
//   - 预览「没按数据执行」：交回的是模板原有样式，用户看到一张占位骨架却以为是自己填的那份；
//   - 导出把「pdf 没出」压成一句成功或一个 error：界面分不清是三条都成了还是只成了 docx；
//   - 一次只改投递阈值的保存，把整份结构化简历抹成空（表单上压根没有那一格，盘面看不出少过）。
//
// 真模板、真写手：出厂那 9 套由 render.ReleaseBuiltinTemplates 现放到测试数据根，
// docx 走的是产品同一条 export.Convert（不需要浏览器），所以这里钉的是真形状，不是桩。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// resumeFixtureData 一份「填好了」的简历数据：键名逐字取自 render.ResumeRenderData 的 json tag。
// 教育经历落在 customData（契约里没有专门的学历栏），个人优势落在 selfEvaluationContent。
const resumeFixtureData = `{
  "basic": {"name":"林羽","title":"高级 Go 工程师","email":"ly@example.com","phone":"13800000000","location":"杭州"},
  "experience": [{"company":"某厂","position":"Go 工程师","date":"2021.03 - 2024.06","details":"负责投递链路"}],
  "customData": {"教育经历": [{"title":"某大学","subtitle":"本科 计算机","dateRange":"2017.09 - 2021.06","description":""}]},
  "selfEvaluationContent": "五年后端经验，擅长高并发"
}`

// releaseBuiltin 把出厂 9 套现放进这次的数据根（产品那一条读口，不是测试自己拼路径）。
func releaseBuiltin(t *testing.T, root string) {
	t.Helper()
	if _, err := render.ReleaseBuiltinTemplates(render.ResumeLibraryBase(root)); err != nil {
		t.Fatalf("释放出厂模板失败：%v", err)
	}
}

// ① 未装配：三条出口统一 503，且都落在档案这一族（不许被 /:id 通配吃成工作流的错）。
func TestResumeRoutes_NotAssembledDegradesTo503(t *testing.T) {
	srv := wfCandServer(t, nil, t.TempDir())
	out := candRawCall(t, srv, "GET", "/api/ai/workflows/candidate/themes", "", nil, 503)
	if candCode(t, out) != "CANDIDATE_NOT_READY" {
		t.Errorf("版式清单未装配时的码不对：%v", out)
	}
	if candCode(t, out) == "WORKFLOW_NOT_READY" {
		t.Error("themes 被 /:id 通配吃掉了")
	}
	for _, p := range []string{"/api/ai/workflows/candidate/preview", "/api/ai/workflows/candidate/export"} {
		out = candRawCall(t, srv, "POST", p, "application/json",
			[]byte(`{"data":`+resumeFixtureData+`}`), 503)
		if !strings.Contains(candCode(t, out), "CANDIDATE") {
			t.Errorf("%s 的报错要落在档案这一族：%v", p, out)
		}
	}
}

// ② 版式清单：出厂 9 套全在、都带裸名 id，current 跟着档案走。
func TestResumeThemes_ListsBuiltinNineAndCurrent(t *testing.T) {
	root := t.TempDir()
	releaseBuiltin(t, root)
	svc := &fakeCandSvc{load: &applypilot.Candidate{ID: "c1", ResumeTheme: "modern"}}
	srv := wfCandServer(t, svc, root)
	d := wfData(t, candRawCall(t, srv, "GET", "/api/ai/workflows/candidate/themes", "", nil, 200))
	themes, _ := d["themes"].([]any)
	if len(themes) < len(render.BuiltinIDs()) {
		t.Fatalf("出厂 %d 套必须全列得出，实得 %d 行", len(render.BuiltinIDs()), len(themes))
	}
	var classic map[string]any
	for _, it := range themes {
		m, _ := it.(map[string]any)
		if m["id"] == "classic" {
			classic = m
		}
	}
	if classic == nil {
		t.Fatal("清单里没有 classic：面板选不到缺省版式")
	}
	if classic["builtin"] != true || classic["name"] != "经典" {
		t.Errorf("出厂件的 id 要是裸名、名字要有中文名：%v", classic)
	}
	if d["current"] != "modern" {
		t.Errorf("current 要跟盘上档案选的那一枚：%v", d["current"])
	}
}

// ②b 档案读不出来时：current 仍回落到 classic，但那句病因必须一起带回来，
// 不许把「我们没读到」说成「这个人选的就是经典」。
func TestResumeThemes_UnreadableProfileNamesCause(t *testing.T) {
	root := t.TempDir()
	releaseBuiltin(t, root)
	srv := wfCandServer(t, &fakeCandSvc{cause: "档案 JSON 解析失败：坏了"}, root)
	d := wfData(t, candRawCall(t, srv, "GET", "/api/ai/workflows/candidate/themes", "", nil, 200))
	if d["current"] != "classic" {
		t.Errorf("没读到档案时要回落缺省版式：%v", d["current"])
	}
	if e, _ := d["themeReadError"].(string); !strings.Contains(e, "解析失败") {
		t.Errorf("病因要跟着回给前端：%v", d)
	}
}

// ③ 预览**按数据执行**：填进去的姓名与经历要出现在 HTML 里。
// 这条是与模板库那条出口的分水岭——那一枚按裁定只交模板原有样式。
func TestResumePreview_RendersTheData(t *testing.T) {
	root := t.TempDir()
	releaseBuiltin(t, root)
	srv := wfCandServer(t, &fakeCandSvc{}, root)
	d := wfData(t, candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/preview", "application/json",
		[]byte(`{"theme":"classic","data":`+resumeFixtureData+`}`), 200))
	html, _ := d["html"].(string)
	if html == "" {
		t.Fatal("预览没交回任何 HTML")
	}
	for _, want := range []string{"林羽", "某厂", "五年后端经验", "某大学"} {
		if !strings.Contains(html, want) {
			t.Errorf("简历里填的 %q 没出现在渲出的页面上（这一枚必须按数据执行）", want)
		}
	}
	if strings.Contains(html, "{{") {
		t.Errorf("模板动作没被执行掉，交回的是模板原文：%q", html[:120])
	}
	if d["theme"] != "classic" {
		t.Errorf("回包要点名实际用的版式：%v", d)
	}
}

// ③b 预览不落盘：改十格刷十次预览不该在 uploads 里堆十份 HTML。
func TestResumePreview_WritesNothing(t *testing.T) {
	root := t.TempDir()
	releaseBuiltin(t, root)
	uploads := filepath.Join(root, "work", "uploads")
	srv := wfCandServer(t, &fakeCandSvc{}, root)
	candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/preview", "application/json",
		[]byte(`{"data":`+resumeFixtureData+`}`), 200)
	entries, err := os.ReadDir(uploads)
	if err == nil && len(entries) > 0 {
		t.Errorf("预览写了盘：%v", entries)
	}
}

// ③c 三条病因分开说：数据不合结构（点名哪一栏）/ 版式读不到 / 请求体坏。
func TestResumePreview_NamedFailures(t *testing.T) {
	root := t.TempDir()
	releaseBuiltin(t, root)
	srv := wfCandServer(t, &fakeCandSvc{}, root)

	out := candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/preview", "application/json",
		[]byte(`{"data":{}}`), 400)
	if candCode(t, out) != "RESUME_PREVIEW_FAILED" {
		t.Errorf("空数据要报渲染失败而不是回一张空页：%v", out)
	}

	out = candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/preview", "application/json",
		[]byte(`{"theme":"已被删掉的那套","data":`+resumeFixtureData+`}`), 400)
	msg, _ := out["message"].(string)
	if !strings.Contains(msg, "读不到版式") {
		t.Errorf("版式没选对要说「读不到版式」，而不是与数据缺栏目混成一句：%q", msg)
	}

	out = candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/preview", "application/json",
		[]byte(`{"theme":"classic"}`), 400)
	if candCode(t, out) != "RESUME_BAD_BODY" {
		t.Errorf("没有 data 那一格要点名坏请求体：%v", out)
	}
}

// ④ 导出 docx：文件真落 uploads、回包给的是 /uploads/ 那条既有出口，且逐格式各回各的。
func TestResumeExport_DocxLandsInUploads(t *testing.T) {
	root := t.TempDir()
	releaseBuiltin(t, root)
	srv := wfCandServer(t, &fakeCandSvc{}, root)
	d := wfData(t, candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/export", "application/json",
		[]byte(`{"theme":"classic","formats":["docx"],"data":`+resumeFixtureData+`}`), 200))
	files, _ := d["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("只勾了一条就该只回一条：%v", d["files"])
	}
	row, _ := files[0].(map[string]any)
	if row["format"] != "docx" || row["err"] != nil {
		t.Errorf("docx 那条要成，实得 %v", row)
	}
	url, _ := row["url"].(string)
	if !strings.HasPrefix(url, "/uploads/") {
		t.Errorf("下载必须走既有的 /uploads/:file 出口：%q", url)
	}
	// 文件名主干取的是数据里的姓名：下载下来叫「林羽.docx」，不是 up_xxx 那种机器名。
	name, _ := row["name"].(string)
	if !strings.HasPrefix(name, "林羽") || !strings.HasSuffix(name, ".docx") {
		t.Errorf("落盘名要跟着姓名走：%q", name)
	}
	abs := filepath.Join(root, "work", "uploads", filepath.Base(name))
	fi, err := os.Stat(abs)
	if err != nil {
		t.Fatalf("回包说文件在这里，盘上却没有：%v", err)
	}
	if fi.Size() == 0 {
		t.Error("导出的 docx 是 0 字节")
	}
	if b, _ := row["bytes"].(float64); int64(b) != fi.Size() {
		t.Errorf("回执字节数与盘上不一致：%v vs %d", row["bytes"], fi.Size())
	}
	if p, _ := d["produced"].(float64); int(p) != 1 {
		t.Errorf("produced 要按盘上事实数：%v", d["produced"])
	}
}

// ④b 勾了一条不认的格式：原样还一条失败回执，不静默丢掉、也不连累成了的那条。
func TestResumeExport_BadFormatReturnedNotSwallowed(t *testing.T) {
	root := t.TempDir()
	releaseBuiltin(t, root)
	srv := wfCandServer(t, &fakeCandSvc{}, root)
	d := wfData(t, candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/export", "application/json",
		[]byte(`{"formats":["docx","rtf"],"data":`+resumeFixtureData+`}`), 200))
	files, _ := d["files"].([]any)
	if len(files) != 2 {
		t.Fatalf("两条勾选要回两条：%v", d["files"])
	}
	var badSeen bool
	for _, it := range files {
		row, _ := it.(map[string]any)
		if row["format"] == "rtf" {
			badSeen = true
			if e, _ := row["err"].(string); e == "" {
				t.Error("不认识的格式必须点名失败")
			}
		}
	}
	if !badSeen {
		t.Error("rtf 那一条被悄悄吞掉了")
	}

	// 一条合法的都没勾上（只剩不认识的那枚）：不是「没跑」，而是逐条点名失败 + produced:0。
	// 这一支刻意不走 400——导出侧的契约是逐格式独立成单（export.Convert 不返回 error），
	// 压成一个码就会丢掉「哪条成了」。
	out := candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/export", "application/json",
		[]byte(`{"formats":["rtf"],"data":`+resumeFixtureData+`}`), 200)
	d = wfData(t, out)
	if p, _ := d["produced"].(float64); int(p) != 0 {
		t.Errorf("全是不认识的格式时 produced 必须是 0：%v", d)
	}

	// 勾选里一个能认的名字都没有（全是空白名）：这一档必须点名，别让界面拿到空数组去猜是没勾还是没跑。
	out = candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/export", "application/json",
		[]byte(`{"formats":[""],"data":`+resumeFixtureData+`}`), 400)
	if candCode(t, out) != "RESUME_EXPORT_NO_FORMAT" {
		t.Errorf("空勾选要点名「没勾任何能导出的格式」：%v", out)
	}
}

// ④c 主干净化：带分隔符的名字不许写到 uploads 外面（这一枚直接进 filepath.Join）。
func TestResumeExport_StemNeverEscapesUploads(t *testing.T) {
	root := t.TempDir()
	releaseBuiltin(t, root)
	srv := wfCandServer(t, &fakeCandSvc{}, root)
	uploads := filepath.Clean(filepath.Join(root, "work", "uploads"))
	for _, stem := range []string{`../../evil`, `a\b`, ".."} {
		body, err := json.Marshal(map[string]any{"stem": stem, "formats": []string{"docx"},
			"data": json.RawMessage(resumeFixtureData)})
		if err != nil {
			t.Fatal(err)
		}
		candRawCall(t, srv, "POST", "/api/ai/workflows/candidate/export", "application/json", body, 200)
	}
	for _, leak := range []string{"evil.docx", "b.docx"} {
		if _, err := os.Stat(filepath.Join(root, leak)); err == nil {
			t.Errorf("导出的文件漏到了 uploads 之外：%s", leak)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(uploads), "evil.docx")); err == nil {
		t.Error("数据根里出现了导出文件")
	}
}

// ⑤ 保存：结构化简历与版式是「表单里没有的那两格」，留空必须沿用盘上那一份。
func TestSaveCandidate_PreservesResumeDataAndTheme(t *testing.T) {
	prev := &applypilot.Candidate{ID: "c_keep", Name: "林羽", ResumeTheme: "modern",
		ResumeData: json.RawMessage(resumeFixtureData)}
	svc := &fakeCandSvc{load: prev}
	srv := wfCandServer(t, svc, t.TempDir())
	// 投递设置那一页只带阈值那一格回来，压根不带 resume_data / resume_theme。
	candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json",
		[]byte(`{"preferences":{"min_score":0.8}}`), 200)
	if svc.saved == nil {
		t.Fatal("没保存")
	}
	if len(svc.saved.ResumeData) == 0 || !strings.Contains(string(svc.saved.ResumeData), "林羽") {
		t.Errorf("一次只改阈值的保存把整份结构化简历抹掉了：%q", string(svc.saved.ResumeData))
	}
	if svc.saved.ResumeTheme != "modern" {
		t.Errorf("版式被重置了：%q", svc.saved.ResumeTheme)
	}
	if svc.saved.Name != "林羽" {
		t.Errorf("平铺姓名被一次空保存洗掉了：%q", svc.saved.Name)
	}
}

// ⑤b 带了结构化简历时，平铺那几格由 basic 推，**含留空那一档**（表单是这几格唯一的写手）：
// 界面上清空邮箱存下去，档案顶层的 email 必须跟着空——反过来（凭盘上那一份找回来）就是
// 用户的编辑没生效也不报错那一族。
func TestSaveCandidate_FlatFieldsFollowResumeBasic(t *testing.T) {
	svc := &fakeCandSvc{load: &applypilot.Candidate{ID: "c2", Name: "旧名", Email: "old@e.com"}}
	srv := wfCandServer(t, svc, t.TempDir())
	edited := strings.Replace(resumeFixtureData, `"name":"林羽"`, `"name":"新名"`, 1)
	edited = strings.Replace(edited, `"email":"ly@example.com"`, `"email":""`, 1)
	body := `{"resume_theme":"swiss","resume_data":` + edited + `}`
	candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json", []byte(body), 200)
	if svc.saved.Name != "新名" {
		t.Errorf("basic.name 没推平铺 name：%q", svc.saved.Name)
	}
	if svc.saved.Email != "" {
		t.Errorf("basic.email 清空了，平铺那格却还留着旧值：%q", svc.saved.Email)
	}
	if svc.saved.ResumeTheme != "swiss" {
		t.Errorf("版式没落下去：%q", svc.saved.ResumeTheme)
	}
}

// ⑤d 拆成两格之后的承重一条：「简历」那一格的 PUT 压根不带 preferences，
// 盘上那份「找什么样的工作」与那三道闸门必须原样留着（没发 ≠ 清空，与 Skills 同一口径）。
// 反向那一档也要钉：显式发一枚空的 preferences 就是「我把它清光了」，必须真清——
// 只认「没发」不认「发了空的」，用户改了阈值就再也改不回去。
func TestSaveCandidate_ResumePanePutKeepsPreferences(t *testing.T) {
	prev := &applypilot.Candidate{ID: "c_pref", Name: "林羽", Preferences: applypilot.Prefs{
		TargetRoles: []string{"Go backend"}, MinScore: 0.62, MaxPerRound: 7,
	}}
	svc := &fakeCandSvc{load: prev}
	srv := wfCandServer(t, svc, t.TempDir())

	// 只存简历那一半（与 16h 的 wfResumeBody 同形状：来历几格 + resume_data + 版式）。
	body := `{"resume_data":{"basic":{"name":"林羽","title":"Go engineer"}},"resume_theme":"classic"}`
	candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json", []byte(body), 200)
	if svc.saved == nil {
		t.Fatal("没保存")
	}
	if svc.saved.Preferences.MinScore != 0.62 || svc.saved.Preferences.MaxPerRound != 7 ||
		len(svc.saved.Preferences.TargetRoles) != 1 {
		t.Errorf("一次只存简历的保存把投递偏好抹平了：%+v（这一页压根没那一格，没发不等于清空）",
			svc.saved.Preferences)
	}

	// 同一格显式发空的：这才叫表态，必须落成为空。
	svc.saved = nil
	candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json",
		[]byte(`{"preferences":{}}`), 200)
	if svc.saved == nil {
		t.Fatal("第二趟没保存")
	}
	if svc.saved.Preferences.MinScore != 0 || len(svc.saved.Preferences.TargetRoles) != 0 {
		t.Errorf("发了空的 preferences 却没清掉（那界面就改不回去了）：%+v", svc.saved.Preferences)
	}
}

// ⑤c 结构化简历里没有 basic 那一栏时，平铺五格一个字都不动：
// 这一份数据没对姓名/邮箱表态，我们不该凭「只有经历」的简历猜他改了名字。
func TestSaveCandidate_ResumeWithoutBasicLeavesFlatAlone(t *testing.T) {
	svc := &fakeCandSvc{load: &applypilot.Candidate{ID: "c3", Name: "张三", Phone: "13800000000"}}
	srv := wfCandServer(t, svc, t.TempDir())
	candRawCall(t, srv, "PUT", "/api/ai/workflows/candidate", "application/json",
		[]byte(`{"resume_data":{"experience":[{"company":"某厂","position":"Go","date":"2021","details":"x"}]}}`), 200)
	if svc.saved.Name != "张三" || svc.saved.Phone != "13800000000" {
		t.Errorf("数据里没有 basic 时平铺那几格被改动了：%+v", svc.saved)
	}
}
