package handler

// 「Word 模板上传」那条窄路由的判据（2026-10-19；2026-10-20 随「上传不落盘、回执带样式快照」改判）。
//
// 为什么这一族要在 HTTP 层测，而不是只测读样式的函数：这条路由的**全部价值都在它没做的事**上——
// 不带读出口、不往工作目录写任何一个字节、不收读不动的格式、不在半途留一半。
// 这四条里任何一条被改动，产品码的单测与 dao 侧都是绿的，而用户在页面上拿到的是
// 「按钮说传成功了、保存了却还是老样子」，或者更贵的那种：一条能读出别人工作目录里任意文件的 GET。

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/chat"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// wtUpWorkerID 夹具员工 id。
const wtUpWorkerID = "wk-wt-upload"

// wtUpEnv 一次模板上传请求的环境：真 router + 指向临时目录的 worker 工作目录
// （工作目录只用来核对「这条路由真的没碰它」，不再是落点）。
type wtUpEnv struct {
	router  *services.Router
	workDir string
}

// wtUpPath 那条窄路由的完整路径。
func wtUpPath(workerID string) string {
	return WORKER_LOOP_PREFIX + "/" + workerID + "/agentloop/word-template/uploads"
}

// wtUpSetup 建环境。工作目录**显式填**成 t.TempDir()：留空会走「按员工名派生默认目录」那条链，
// 那一支有自己的用例（见 common 与 nodes 两侧），在这里只会把断言指向一个每次不同的路径。
func wtUpSetup(t *testing.T, workingDir string) *wtUpEnv {
	t.Helper()
	dir := t.TempDir()
	factory, err := dao.NewFactory(filepath.Join(dir, "mowen.db"))
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { factory.Close() })
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: wtUpWorkerID, Name: "模板上传员工",
		WorkingDir: workingDir}); err != nil {
		t.Fatalf("建测试员工失败: %v", err)
	}
	loops, nodes, edges, runs, nodeRuns := loopdao.NewSqliteLoopDaos(factory.DB())
	wh := NewWorkerHandler(&chat.SessionOutputBus{}, cfg.CreateFromArgs([]string{"--rootDir", dir}),
		nil, factory.Workers, nil, nil, nil, nil, nil, nil)
	h := NewAgentLoopHandler(nil, wh, loops, nodes, edges, runs, nodeRuns, nil, nil)
	router := services.NewRouter()
	h.Register(router)
	return &wtUpEnv{router: router, workDir: workingDir}
}

// wtUpStylesXML 夹具模板的样式表：文档默认值 + 一条段落样式（断言只数「读出了几条」）。
const wtUpStylesXML = `<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Arial" w:eastAsia="宋体"/><w:sz w:val="21"/>` +
	`</w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:styleId="1"><w:name w:val="标题 1"/>` +
	`<w:pPr><w:spacing w:before="240"/></w:pPr><w:rPr><w:b/><w:sz w:val="32"/></w:rPr></w:style>`

// wtUpDocxBytes 装配一份真 .docx 的字节（zip + 三份 OOXML part）。快照读侧吃的就是这些字节，
// 替身（随便一段文本）只能用来测「读不动」那一档，测不了「读出来了」。
func wtUpDocxBytes(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	head := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	ns := `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/styles.xml"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(head +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/></Types>`),
		"_rels/.rels": []byte(head +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" ` +
			`Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(head + "<w:document " + ns + "><w:body>" +
			`<w:p><w:r><w:t>第一章</w:t></w:r></w:p>` + "</w:body></w:document>"),
		"word/styles.xml": []byte(head + "<w:styles " + ns + ">" + wtUpStylesXML + "</w:styles>"),
	}
	if err := ooxml.Build(path, order, parts); err != nil {
		t.Fatalf("装配模板夹具失败：%v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// wtUpMultipart 按字段名装配一份 multipart 请求体，同时返回它的 Content-Type。
// files 每项是 [名字, 忽略]：字节一律按名字现装配真 .docx（要塞坏字节的走 wtUpMultipartRaw）。
// boundary 是 writer 自己随机生成的，Content-Type 必须成对递出去，
// 写死一句 "multipart/form-data" 的请求会得到「no multipart boundary」，看起来像路由坏了。
func wtUpMultipart(t *testing.T, field string, files [][2]string) (*bytes.Buffer, string) {
	t.Helper()
	raw := make([][2][]byte, len(files))
	for i, f := range files {
		raw[i] = [2][]byte{[]byte(f[0]), wtUpDocxBytes(t, filepath.Base(f[0]))}
	}
	return wtUpMultipartRaw(t, field, raw)
}

// wtUpMultipartRaw 同上，但字节现给：测「读不动的那份」用。
func wtUpMultipartRaw(t *testing.T, field string, files [][2][]byte) (*bytes.Buffer, string) {
	t.Helper()
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	for _, f := range files {
		part, err := mw.CreateFormFile(field, string(f[0]))
		if err != nil {
			t.Fatalf("装配 multipart 失败: %v", err)
		}
		if _, err := part.Write(f[1]); err != nil {
			t.Fatalf("写入部件失败: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return body, mw.FormDataContentType()
}

// wtPost 装配并发送一次模板上传。Content-Type 必须由 writer 给（boundary 是它随机生成的）：
// 写死一句 "multipart/form-data" 的请求只会得到「no multipart boundary」，
// 症状看起来像这条路由本身坏了，而实际上是本文件夹具的错。
func wtPost(t *testing.T, env *wtUpEnv, workerID, field string, files [][2]string) (int, map[string]any, string) {
	t.Helper()
	body, ct := wtUpMultipart(t, field, files)
	return wtUpReq(t, env, http.MethodPost, workerID, body, ct)
}

// wtUpReq 发一次请求，返回 (状态码, 包络 data, message)。
func wtUpReq(t *testing.T, env *wtUpEnv, method, workerID string, body io.Reader, contentType string) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest(method, wtUpPath(workerID), body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, req)
	var out struct {
		OK      bool           `json:"ok"`
		Data    map[string]any `json:"data"`
		Message string         `json:"message"`
	}
	if w.Body.Len() > 0 {
		if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
			t.Fatalf("响应不是 JSON 包络：%q", w.Body.String())
		}
	}
	return w.Code, out.Data, out.Message
}

// wtUpWorkDirEmpty 断言这个员工的工作目录里一个文件都没有（递归只看顶层就够：
// 旧形状的唯一落点 .tb-uploads/ 在顶层，临时文件更不该出现在那里）。
func wtUpWorkDirEmpty(t *testing.T, env *wtUpEnv) {
	t.Helper()
	entries, err := os.ReadDir(env.workDir)
	if err != nil {
		t.Fatalf("读工作目录失败: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("工作目录被写进了 %d 项（%v）——上传路由不落盘是承重承诺，落一个字节就是回归", len(entries), entries)
	}
}

// wtUpNoTempLeft 断言系统临时目录里没有留下读快照用的 mowen-wt-*.docx：
// 用完即删是这一格的承重承诺，漏删的形状是「临时目录慢慢攒了一堆模板」。
func wtUpNoTempLeft(t *testing.T) {
	t.Helper()
	left, _ := filepath.Glob(filepath.Join(os.TempDir(), "mowen-wt-*.docx"))
	if len(left) != 0 {
		t.Fatalf("临时目录留下 %d 枚读数用临时文件：%v", len(left), left)
	}
}

// TestTemplateUploadAnswersStyleSnapshotsWithoutLanding 主链：两份 .docx → 两份样式快照，
// 每份带展示名 / 字节数 / 条数 / 整张 StyleTemplate 的 JSON；工作目录一个字节都不落。
//
// 中文名与带空格的文件名是夹具的承重部分：快照里的 Source 就是这份名字，
// 节点产出里「模板：<Source>」要让人认得出是哪一份上传。
func TestTemplateUploadAnswersStyleSnapshotsWithoutLanding(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	code, data, msg := wtPost(t, env, wtUpWorkerID, wtTemplateField, [][2]string{
		{"模板 甲.docx", ""}, {"report.docx", ""},
	})
	if code != 200 {
		t.Fatalf("code=%d message=%q", code, msg)
	}
	list, _ := data["templates"].([]any)
	if len(list) != 2 {
		t.Fatalf("templates=%d 份，期望 2：%v", len(list), data["templates"])
	}
	first, _ := list[0].(map[string]any)
	if first["name"] != "模板 甲.docx" {
		t.Fatalf("name=%v，展示名必须保持用户看见的那份，不改名不编号", first["name"])
	}
	if first["styleCount"].(float64) != 1 {
		t.Fatalf("styleCount=%v，夹具模板里就一条段落样式", first["styleCount"])
	}
	// styles 必须是一份能原样解回 StyleTemplate 的 JSON：键名形状（Engine/Source/Styles）由
	// encoding/json 从结构体反射而来，这里验「解得开、字段在」——面板存的与节点解回的必须同源。
	var tpl struct {
		Engine string `json:"Engine"`
		Source string `json:"Source"`
		Styles []struct {
			ID string `json:"ID"`
		} `json:"Styles"`
	}
	if err := json.Unmarshal([]byte(first["styles"].(string)), &tpl); err != nil {
		t.Fatalf("styles 不是合法 JSON：%v", err)
	}
	if tpl.Engine != "wordproc-native-docx" || tpl.Source != "模板 甲.docx" || len(tpl.Styles) != 1 || tpl.Styles[0].ID != "1" {
		t.Fatalf("快照内容不对：Engine=%q Source=%q styles=%d", tpl.Engine, tpl.Source, len(tpl.Styles))
	}
	wtUpWorkDirEmpty(t, env)
	wtUpNoTempLeft(t)
}

// TestTemplateUploadRejectsWholeBatchOnOneBadExt 一批里混一份非 .docx → 整批 400、什么都没保存。
func TestTemplateUploadRejectsWholeBatchOnOneBadExt(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	body, ct := wtUpMultipartRaw(t, wtTemplateField, [][2][]byte{
		{[]byte("能读.docx"), wtUpDocxBytes(t, "能读.docx")},
		{[]byte("别的.pdf"), []byte("B")},
	})
	code, _, msg := wtUpReq(t, env, http.MethodPost, wtUpWorkerID, body, ct)
	if code != 400 {
		t.Fatalf("code=%d message=%q，非 .docx 必须整批退回", code, msg)
	}
	if !strings.Contains(msg, "别的.pdf") || !strings.Contains(msg, ".pdf") {
		t.Fatalf("退回理由没点名是哪一份、扩展名是什么：%q", msg)
	}
	wtUpWorkDirEmpty(t, env)
}

// TestTemplateUploadFileNameIsSanitizedToBase 递完整路径与 .. 都只留干净的展示名。
//
// 名字如今只进快照的 Source（展示用），不再有落盘路径可越界——但节点产出里引用一个
// 带 ../ 的来源名同样让人查不到北，所以 basename 这一刀必须还在。
func TestTemplateUploadFileNameIsSanitizedToBase(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	for _, raw := range []string{"../../evil.docx", `C:\Users\other\evil.docx`, "/etc/evil.docx"} {
		code, data, msg := wtPost(t, env, wtUpWorkerID, wtTemplateField, [][2]string{{raw, ""}})
		if code != 200 {
			t.Fatalf("%s → code=%d message=%q", raw, code, msg)
		}
		list, _ := data["templates"].([]any)
		first, _ := list[0].(map[string]any)
		if first["name"] != "evil.docx" {
			t.Fatalf("%s → name=%v，展示名必须只剩 basename", raw, first["name"])
		}
	}
	wtUpWorkDirEmpty(t, env)
}

// TestTemplateUploadRejectsNameWithoutExt 原始名没有扩展名 → 400，且理由要说「没有扩展名」而不是
// 留一个空格给用户（「扩展名 」这一串在页面上读起来像缺了字段）。
func TestTemplateUploadRejectsNameWithoutExt(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	code, _, msg := wtPost(t, env, wtUpWorkerID, wtTemplateField, [][2]string{{"深层/目录/无扩展名", ""}})
	if code != 400 {
		t.Fatalf("code=%d message=%q，没有扩展名的那份要整批退回", code, msg)
	}
	if !strings.Contains(msg, "无扩展名") || !strings.Contains(msg, "没有扩展名") {
		t.Fatalf("理由没点名文件名或没说清是「没有扩展名」：%q", msg)
	}
}

// TestTemplateUploadReservedWindowsNameRejected Windows 保留设备名那一关。
//
// 只在 Windows 启用不是洁癖：那一族在 POSIX 下是合法文件名。名字如今只是展示，
// 但「模板 甲.docx」与「nul.docx」在节点产出里一个是来源一个是噪声，拒掉更干净。
func TestTemplateUploadReservedWindowsNameRejected(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	// 保留名的判定在读数之前（名字关先过）：夹具用裸字节即可——Windows 上根本造不出 nul.docx 这份文件。
	body, ct := wtUpMultipartRaw(t, wtTemplateField, [][2][]byte{{[]byte("nul.docx"), []byte("X")}})
	req := httptest.NewRequest(http.MethodPost, wtUpPath(wtUpWorkerID), body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, req)
	var out struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	code, msg := w.Code, out.Message
	if runtime.GOOS == "windows" {
		if code != 400 {
			t.Fatalf("code=%d message=%q，Windows 保留设备名该拒", code, msg)
		}
		if !strings.Contains(msg, "Windows 保留设备名") {
			t.Fatalf("理由没说清是保留名那一档：%q", msg)
		}
		return
	}
	if code != 200 {
		t.Fatalf("非 Windows 上 nul.docx 是合法文件名，code=%d message=%q", code, msg)
	}
}

// TestTemplateUploadCorruptDocxFailsWholeBatch 读不出样式表的那份 → 整批 400 并点名，
// 面板上一份都不会存（前端只认 200 的回执）。临时文件用完即删，一次都不许漏。
func TestTemplateUploadCorruptDocxFailsWholeBatch(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	body, ct := wtUpMultipartRaw(t, wtTemplateField, [][2][]byte{
		{[]byte("好的.docx"), wtUpDocxBytes(t, "好的.docx")},
		{[]byte("坏的.docx"), []byte("不是 zip 容器")},
	})
	code, _, msg := wtUpReq(t, env, http.MethodPost, wtUpWorkerID, body, ct)
	if code != 400 {
		t.Fatalf("code=%d message=%q，读不动的那份要整批退回", code, msg)
	}
	if !strings.Contains(msg, "坏的.docx") || !strings.Contains(msg, "读不出样式表") {
		t.Fatalf("理由没点名是哪一份、也没说清是读数失败：%q", msg)
	}
	if !strings.Contains(msg, "整批退回") {
		t.Fatalf("理由没交代「一份都没保存」：%q（半批成功的账面比整批报错难查）", msg)
	}
	wtUpWorkDirEmpty(t, env)
	wtUpNoTempLeft(t)
}

// TestTemplateUploadRejectsEmptyAndWrongEncoding 零文件与非 multipart 两种调用错误各说各的话。
//
// 「字段名拼错」与「用户没选文件」在这一层得到的是同一句话，所以字段名那一枚常量必须由
// 静态围栏钉住前端 FormData 那一边（见 web 包的模板配置契约测试），这里只保证两种都是 400。
func TestTemplateUploadRejectsEmptyAndWrongEncoding(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	if code, _, msg := wtPost(t, env, wtUpWorkerID, "files", nil); code != 400 ||
		!strings.Contains(msg, "没有收到模板文件") {
		t.Fatalf("零文件 code=%d message=%q", code, msg)
	}
	// 走错字段名：收到零枚，报的是「没选文件」而不是 500。
	if code, _, _ := wtPost(t, env, wtUpWorkerID, "wrongField", [][2]string{{"甲.docx", ""}}); code != 400 {
		t.Fatalf("错字段名 code=%d，应报 400 而不是别的", code)
	}
	if code, _, msg := wtUpReq(t, env, http.MethodPost, wtUpWorkerID,
		strings.NewReader(`{"files":"甲.docx"}`), "application/json"); code != 400 ||
		!strings.Contains(msg, "multipart/form-data") {
		t.Fatalf("非 multipart code=%d message=%q", code, msg)
	}
}

// TestTemplateUploadUnknownWorker404 员工不存在时 404：回执里的快照跟着员工走，
// 认不出员工就不能给任何一份。
func TestTemplateUploadUnknownWorker404(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	code, _, msg := wtPost(t, env, "wk-not-exist", wtTemplateField, [][2]string{{"甲.docx", ""}})
	if code != 404 {
		t.Fatalf("code=%d message=%q", code, msg)
	}
}

// TestTemplateUploadHasNoReadRoute 只有写、没有读：同一末段的 GET 必须不存在。
//
// 这一条判据的存在理由：本仓产品接口都不带鉴权，一条 GET 能列出/取回别人工作目录里的任意文件
// 就是这条窄路由最容易被「顺手补上」的失守形状。加读出口的那一刻这里必须变红。
func TestTemplateUploadHasNoReadRoute(t *testing.T) {
	env := wtUpSetup(t, t.TempDir())
	if code, _, _ := wtUpReq(t, env, http.MethodGet, wtUpWorkerID, nil, ""); code != 404 && code != 405 {
		t.Fatalf("GET %s 得到 code=%d —— 模板上传这一族没有读出口是刻意的", wtUpPath(wtUpWorkerID), code)
	}
	// 也没有别的动词：PUT/DELETE 同样不能碰到那份目录。
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		if code, _, _ := wtUpReq(t, env, m, wtUpWorkerID, nil, ""); code == 200 {
			t.Fatalf("%s 竟然通了（code=%d）", m, code)
		}
	}
}

// TestTemplateAcceptSizeCap 逐份大小上限（直接量判据函数，不真传 32MB）。
//
// 这一档不测就等于没写：超限的回报必须是「这份太大、点名是哪一份」，
// 而不是整批被 MaxBytesReader 掐成一句「请求体过大」。
func TestTemplateAcceptSizeCap(t *testing.T) {
	over := &multipart.FileHeader{Filename: "超大.docx", Size: wtTemplateFileMax + 1}
	name, why := wtTemplateAccept(over)
	if name != "" || !strings.Contains(why, "超大.docx") || !strings.Contains(why, "32MB") {
		t.Fatalf("name=%q why=%q，超限要整批报死并点名哪一份与上限", name, why)
	}
	ok := &multipart.FileHeader{Filename: "正好.docx", Size: wtTemplateFileMax}
	if name, why := wtTemplateAccept(ok); why != "" || name != "正好.docx" {
		t.Fatalf("恰好到上限的那份该放行，name=%q why=%q", name, why)
	}
}
