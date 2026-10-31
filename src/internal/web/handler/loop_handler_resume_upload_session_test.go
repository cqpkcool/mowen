package handler

// loop_handler_resume_upload_session_test.go：上传整理那一趟的**会话档案**与**工具那一维**
// 在真 handler 上的形状（2026-10-27 用户裁定的四条：过程记进 `<数据根>/work/tempagentloop/` 的
// JSON、有对应的临时工作目录、可以设置调用哪些工具、一趟结束后删掉临时目录）。
//
// 这一族只量**只有真 handler 才给得出**的四件事，tplsession / tplimport 各自的单测已钉过的判据不重复：
//  1. 失败那一条出路：回执里必须点名那棵目录（裁定「失败保留」——不给路径的「保留」等于不存在），
//     且档案里记的原因与人看到的必须是**同一句话**；
//  2. 成功那一条出路：整棵目录删掉，`work/tempagentloop` 下不留任何条目；
//  3. 档案里那几格（名字 / 说明书 / 两枚轮数上限 / 模型）吃的是**当时真生效**的那一组值；
//  4. 勾选那一格开了之后：下发清单多一颗、工具真被执行、结果回灌进第二次请求、
//     而工具看到的工作目录就是这趟自己的会话目录。
//
// ⚠ 这一族必须在**串行**下跑：会话根来自 `common.BindWorkRoot` 绑进包级变量的那枚全局值，
// t.Parallel() 会让两趟上传往同一棵目录里写。

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/template/tplimport"
	"github.com/mowen/mowen-go/src/internal/template/tplsession"
)

// rtScratchRoot 这一族的会话根：`<数据根>/work/tempagentloop`。
// 那两层名字写死是有意的——它与 rtUserDir 里 work/template 同一手：测试要先认一套货币，
// 改址（TempAgentLoopDirName 或 work 那一层）时这一处会当场红，而不是静默扫到一棵空目录。
func rtScratchRoot(env *rtEnv) string {
	return filepath.Join(env.rootDir, "work", "tempagentloop")
}

// rtScratchDirs 会话根下的条目名（排序由 os.ReadDir 给：按名字，够用）。
// 目录还没长出来时回 nil 而不是判死——「成功后整棵删光」与「压根没建过」在这条判据下同形，
// 而真正要拦的是「留下了没删干净」。
func rtScratchDirs(t *testing.T, env *rtEnv) []string {
	t.Helper()
	ents, err := os.ReadDir(rtScratchRoot(env))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("读会话根失败：%v", err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// rtOnlyArchive 失败出路下的那一份档案：目录必须恰好一枚，多一枚就是上一趟没删干净。
// 返回（会话目录绝对路径, 档案）。
func rtOnlyArchive(t *testing.T, env *rtEnv) (string, tplsession.Record) {
	t.Helper()
	dirs := rtScratchDirs(t, env)
	if len(dirs) != 1 {
		t.Fatalf("会话根下应当恰好留一枚目录，实际 %v（根：%s）", dirs, rtScratchRoot(env))
	}
	dir := filepath.Join(rtScratchRoot(env), dirs[0])
	p := filepath.Join(dir, "session.json")
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("会话目录里没有档案 %s：%v", p, err)
	}
	var rec tplsession.Record
	if e := json.Unmarshal(body, &rec); e != nil {
		t.Fatalf("档案不是合法 JSON（%s）：%v", p, e)
	}
	return dir, rec
}

// rtUploadForm 装配一次上传：若干份文件 + 任意若干个普通字段（可重复，所以用切片不是 map）。
//
// 不复用 rtUpload(files, prompt) 再叠参数，是因为这一族要发的正是「重复的 tools 那一格」——
// 把 rtUpload 改成variadic 会让 19 处既有调用点跟着变形状，而它们的判据本来与这一维无关。
func rtUploadForm(t *testing.T, env *rtEnv, files [][2]string, fields [][2]string) (int, map[string]any, string) {
	t.Helper()
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	for _, f := range files {
		part, err := mw.CreateFormFile(resumeTplField, f[0])
		if err != nil {
			t.Fatalf("装配 multipart 失败: %v", err)
		}
		if _, err := part.Write([]byte(f[1])); err != nil {
			t.Fatalf("写入部件失败: %v", err)
		}
	}
	for _, kv := range fields {
		if err := mw.WriteField(kv[0], kv[1]); err != nil {
			t.Fatalf("写入字段 %s 失败: %v", kv[0], err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/uploads"), body, mw.FormDataContentType())
}

// rtProductToolName 下发清单里那颗**输出工具**：把已知的工具名剔掉，剩下的就是它。
//
// 刻意不在测试里写死那颗的名字（tplimport 那边是包内常量）：工具那一维一开，清单就不止一颗，
// 旧的 rtToolName「必须恰好一颗」这条判据随之失效；改成「点名剔除后唯一剩下的一颗」，
// 既量得到「勾选真的往清单里添了东西」，也让两颗以上当场红。
func rtProductToolName(t *testing.T, req *clientmodel.ChatRequest, known ...string) string {
	t.Helper()
	off := map[string]bool{}
	for _, n := range known {
		off[n] = true
	}
	var want []string
	for i := range req.Tools {
		one := jsonx.ToObject(req.Tools[i])
		if one == nil {
			t.Fatalf("工具清单第 %d 项不是对象：%s", i, req.Tools.JSON())
		}
		if n := one.Obj("function").Str("name"); n != "" && !off[n] {
			want = append(want, n)
		}
	}
	if len(want) != 1 {
		t.Fatalf("剔掉已知工具后应只剩那颗输出工具，实际 %v（整份清单：%s）", want, req.Tools.JSON())
	}
	return want[0]
}

// rtToolCall 拼一条「只调这颗工具」的响应（演模型先去读文件、下一轮才交产出）。
func rtToolCall(name, id, args string) *clientmodel.ChatResponse {
	return &clientmodel.ChatResponse{
		FinishReason: "tool_calls",
		ToolCalls:    []clientmodel.ToolCall{{ID: id, Type: "function", Name: name, Arguments: args}},
	}
}

// rtAnswerProduct 与 rtAnswerWith 同一份产出形状，但那颗工具名现取（清单不止一颗时用这一枚）。
func rtAnswerProduct(t *testing.T, req *clientmodel.ChatRequest, tpl string, data map[string]any,
	known ...string) *clientmodel.ChatResponse {
	t.Helper()
	args, err := json.Marshal(map[string]any{"template": tpl, "data": data})
	if err != nil {
		t.Fatal(err)
	}
	return rtToolCall(rtProductToolName(t, req, known...), "call_out", string(args))
}

// TestResumeUploadFailureKeepsArchiveWithRounds 整理失败 ⇒ 400 回执点名那棵目录，
// 目录里留下档案（逐轮往来 + 底稿），且档案里的原因与人看到的**是同一句话**。
func TestResumeUploadFailureKeepsArchiveWithRounds(t *testing.T) {
	env := rtSetup(t)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return &clientmodel.ChatResponse{Content: "我觉得这份已经很好了。", FinishReason: "stop"}
	}}
	rtUseLLM(t, env, stub, nil)

	code, _, msg := rtUploadForm(t, env, [][2]string{{"留痕这份.html", rtPlainDoc}}, nil)
	if code != 400 {
		t.Fatalf("整理失败应 400，code=%d message=%q", code, msg)
	}
	dir, rec := rtOnlyArchive(t, env)

	// 回执必须给得出落点：这一条是「失败保留」这半裁定的唯一可见面。
	if !strings.Contains(msg, dir) {
		t.Errorf("回执没点名会话目录 %q：%q", dir, msg)
	}
	if rec.Status != tplsession.StatusFailed {
		t.Errorf("档案终态=%q，想要 %q", rec.Status, tplsession.StatusFailed)
	}
	if rec.Error == "" || !strings.Contains(msg, rec.Error) {
		t.Errorf("档案里那句原因不是人看到的同一句话：档案=%q 回执=%q", rec.Error, msg)
	}
	if rec.Scratch != dir {
		t.Errorf("档案里的 scratch=%q，与目录实际位置 %q 不一致", rec.Scratch, dir)
	}
	if rec.EndedAt == "" {
		t.Error("失败档案没记下结束时刻（读的人无法判断这场现场放了多久）")
	}
	// 三轮往来都要在：只记首轮的话，「它到底问了模型几次」这个档案存在的理由就没兑现。
	if len(rec.Rounds) != 3 {
		t.Errorf("档案里只有 %d 笔往来，想要 3 轮（1+2 次重问）：%s", len(rec.Rounds), dumpRounds(rec.Rounds))
	}
	for _, r := range rec.Rounds {
		if r.Phase != tplimport.PhaseImport {
			t.Errorf("有一笔 phase=%q，这份文档走的是整理那一步（%q）：%s", r.Phase, tplimport.PhaseImport, r.Role)
		}
	}
	// 底稿：档案只记指针与指纹，正文落成一枚文件。
	if len(rec.Files) != 1 || rec.Files[0].Path != "draft.html" {
		t.Fatalf("档案里的产物清单=%v，想要一枚 draft.html", rec.Files)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "draft.html"))
	if err != nil {
		t.Fatalf("底稿没落在那棵目录里：%v", err)
	}
	f := rec.Files[0]
	if f.Kind != tplimport.ArtifactDraft || int(f.Bytes) != len(raw) {
		t.Errorf("产物那一格 kind=%q bytes=%d，想要 %q / %d", f.Kind, f.Bytes, tplimport.ArtifactDraft, len(raw))
	}
	sum := sha1.Sum(raw)
	if got := hex.EncodeToString(sum[:]); got != f.SHA1 {
		t.Errorf("档案里的指纹对不上盘上那份：%q ≠ %q", got, f.SHA1)
	}
	// 正文不许抄进 JSON（口径 2：档案是给人读的，那份字节本来就在同一棵目录里）。
	body, _ := os.ReadFile(filepath.Join(dir, "session.json"))
	if strings.Contains(string(body), "<!doctype") {
		t.Error("档案里出现了 HTML 正文（该只记路径+字节+sha1）")
	}
	// 名字那一格来自文档名主干（这一趟没填 name），且带 id 后缀。
	if !strings.HasPrefix(filepath.Base(dir), "留痕这份-") {
		t.Errorf("目录名=%q，想要以「留痕这份-」开头", filepath.Base(dir))
	}
	if rec.Name != "留痕这份" {
		t.Errorf("档案 name=%q，想要「留痕这份」", rec.Name)
	}
	if rec.ID == "" || !strings.Contains(filepath.Base(dir), rec.ID) {
		t.Errorf("档案 id=%q 没出现在目录名里：%q", rec.ID, filepath.Base(dir))
	}
}

// TestResumeUploadSuccessDeletesArchive 整理成功 ⇒ 会话目录整棵删掉（裁定「成功即删」）。
//
// 断言的是「会话根下**一枚条目都没有**」而不是「那一枚不在了」：留着空目录等于每上传一次
// 就往数据根里添一枚没人解释得了的条目，而那正是数据根规划要拦的事。
func TestResumeUploadSuccessDeletesArchive(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)

	code, _, msg := rtUploadForm(t, env, [][2]string{{"删干净这份.html", rtPlainDoc}}, nil)
	if code != 200 {
		t.Fatalf("这一条要的是成功出路，code=%d message=%q", code, msg)
	}
	if list := rtList(t, env); len(list) != 10 {
		t.Fatalf("模板应当落了库（9 内置 + 1 新增），实际 %d", len(list))
	}
	if dirs := rtScratchDirs(t, env); len(dirs) != 0 {
		t.Errorf("成功后会话根下还留着 %v（成功即删没兑现）", dirs)
	}
}

// TestResumeUploadArchiveCarriesWhatWasInEffect 档案里那几格必须是**当时真生效**的那一组值：
// 名字吃表单那一格（不是文件名）、说明书吃用户改过的那一份、两枚上限吃这一刻的、模型吃该员工的生效配置。
//
// 「工具那一维没开」也要在同一份档案里读得出来：tools 为空且 maxToolRounds=0——
// 两者必须同时为「没开」的形状，否则档案会念出一套循环里根本不存在的旋钮。
func TestResumeUploadArchiveCarriesWhatWasInEffect(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return &clientmodel.ChatResponse{Content: "一个字都没交。", FinishReason: "stop"}
	}}, nil)

	const wantName = "名字吃表单"
	code, _, msg := rtUploadForm(t, env, [][2]string{{"文件名主干.html", rtPlainDoc}}, [][2]string{
		{resumeTplNameField, wantName},
		{resumeTplSpecField, "只要单栏版式，栏目名一律两字。"},
	})
	if code != 400 {
		t.Fatalf("应走失败出路（档案才留得下来），code=%d message=%q", code, msg)
	}
	dir, rec := rtOnlyArchive(t, env)
	if rec.Name != wantName {
		t.Errorf("档案 name=%q，想要表单里那一格 %q（回落成文件名主干说明那一格没吃到）", rec.Name, wantName)
	}
	if !strings.HasPrefix(filepath.Base(dir), wantName+"-") {
		t.Errorf("目录名=%q 没以那一格开头", filepath.Base(dir))
	}
	if rec.Spec != "只要单栏版式，栏目名一律两字。" {
		t.Errorf("档案里的说明书不是用户填的那一份：%q", rec.Spec)
	}
	if rec.Model != env.mc.Model {
		t.Errorf("档案 model=%q，与该员工生效配置里的 %q 不一致", rec.Model, env.mc.Model)
	}
	if rec.Limits.MaxRepair != tplimport.DefaultMaxRepair {
		t.Errorf("maxRepair=%d，想要 %d", rec.Limits.MaxRepair, tplimport.DefaultMaxRepair)
	}
	if rec.Limits.MaxToolRounds != 0 {
		t.Errorf("没勾工具时 maxToolRounds=%d，想要 0（那一维没开）", rec.Limits.MaxToolRounds)
	}
	if len(rec.Tools) != 0 {
		t.Errorf("没勾工具时档案里却有名单 %v", rec.Tools)
	}
}

// TestResumeUploadToolsRoundReachesModelAndArchive 勾选真开那一维之后整条链的形状：
// 清单多一颗 → 模型先调 read_file → 真执行（工作目录＝会话目录）→ 结果回灌进第二次请求 → 交产出。
//
// 这一条同时钉住两枚只有真 handler 才连得起来的东西：适配器造的那枚 ctx（批2 的单元测不到轮次）
// 与档案里「tools / maxToolRounds 都记上了」那两格（旋钮真生效，才配写进档案）。
func TestResumeUploadToolsRoundReachesModelAndArchive(t *testing.T) {
	reg, read := newFakeReg()
	env := rtSetup(t, reg)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		if n == 1 {
			// 第一轮：清单里有 read_file，那就先去读这一趟自己的底稿。
			return rtToolCall("read_file", "call_read", `{"path":"draft.html"}`)
		}
		return rtAnswerProduct(t, req, rtGoodTpl, rtDataFixture(), "read_file", "list_dir")
	}}
	rtUseLLM(t, env, stub, nil)

	code, data, msg := rtUploadForm(t, env, [][2]string{{"带工具这份.html", rtPlainDoc}},
		[][2]string{{resumeTplToolsField, "read_file"}})
	if code != 200 {
		t.Fatalf("带工具的一趟应 200，code=%d message=%q", code, msg)
	}
	// 下发清单：勾中的那颗真添上去了（旧客户端不发这一格时仍是 1 颗，由 rtToolName 那族守着）。
	if got := len(stub.reqs[0].Tools); got != 2 {
		t.Fatalf("第一次下发清单有 %d 颗，想要 2（输出工具 + read_file）：%s", got, stub.reqs[0].Tools.JSON())
	}
	if len(stub.reqs) != 2 {
		t.Fatalf("应当问两次（一次调工具、一次交产出），实际 %d", len(stub.reqs))
	}
	if att, _ := data["attempts"].(float64); int(att) != 2 {
		t.Errorf("回执 attempts=%v，想要 2（它记的是真烧掉的模型调用次数）", data["attempts"])
	}
	if len(reg.invoked) != 1 || reg.invoked[0] != "read_file" {
		t.Fatalf("注册表被调用的是 %v，想要恰好一次 read_file", reg.invoked)
	}
	if read.calls != 1 {
		t.Errorf("工具本体被执行了 %d 次，想要 1", read.calls)
	}
	if read.seen == nil {
		t.Fatal("工具没拿到 ctx：适配器没把沙箱递下去")
	}
	if wd := read.seen.WorkingDir(); !strings.Contains(filepath.ToSlash(wd), "/work/tempagentloop/") ||
		!strings.HasPrefix(filepath.Base(wd), "带工具这份-") {
		t.Errorf("工具的工作目录=%q，想要这一趟自己的会话目录（临时工作目录那条裁定的全部含义）", wd)
	}
	// 第二次请求必须**带着这一颗的应答**：少答一条，真服务端就是 400（协议口径）。
	second := strings.Join(messageBodies(stub.reqs[1].Messages), "\n")
	if !strings.Contains(second, "这是文件正文") {
		t.Errorf("第二次请求里没有 read_file 的结果：%q", second)
	}
	// 成功了目录就删掉，所以档案只能从回执与执行现场反推——这一条钉的是「删的是整棵，
	// 而不是删完文件留下一枚空目录」。
	if dirs := rtScratchDirs(t, env); len(dirs) != 0 {
		t.Errorf("成功后会话根下还留着 %v", dirs)
	}
}

// TestResumeUploadToolsOnFailureArchivesBothHalves 开着工具那一维失败 ⇒ 档案里同时看得见
// 「这一趟允许哪些工具、上限多少」与「名单外那颗被怎么挡掉的」。
//
// 这一条是档案真正的用武之地：用户只有一行回执，而排查要的是「它调了 write_file、被挡了、
// 于是又白问两轮」。名单外那颗的执行闸在 tplimport 已钉过，这里钉的是**它进没进档案**。
func TestResumeUploadToolsOnFailureArchivesBothHalves(t *testing.T) {
	reg, _ := newFakeReg()
	env := rtSetup(t, reg)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		// 每一轮都只勾中名单外那颗（write_file 是只读档之外的，适配器根本不会把它放进清单）。
		return rtToolCall("write_file", fmt.Sprintf("call_w%d", n), `{"path":"x"}`)
	}}
	rtUseLLM(t, env, stub, nil)

	code, _, msg := rtUploadForm(t, env, [][2]string{{"名单外这份.html", rtPlainDoc}},
		[][2]string{{resumeTplToolsField, "read_file"}})
	if code != 400 {
		t.Fatalf("一直没交产出应 400，code=%d message=%q", code, msg)
	}
	_, rec := rtOnlyArchive(t, env)
	if got := strings.Join(rec.Tools, ","); got != "read_file" {
		t.Errorf("档案里的名单=%q，想要只记勾中的那一颗", got)
	}
	if rec.Limits.MaxToolRounds != tplimport.DefaultMaxToolRounds {
		t.Errorf("maxToolRounds=%d，想要 %d（那一维开了就得记当时的上限）",
			rec.Limits.MaxToolRounds, tplimport.DefaultMaxToolRounds)
	}
	if len(reg.invoked) != 0 {
		t.Errorf("名单外那颗被执行了：%v（沙箱那一圈的减法没生效）", reg.invoked)
	}
	var refused string
	for _, r := range rec.Rounds {
		if r.Role == tplimport.RoleTool && strings.Contains(r.Text, "不在清单里") {
			refused = r.Text
		}
	}
	if refused == "" {
		t.Fatalf("档案里没有那句「名单外被挡」的回灌：%s", dumpRounds(rec.Rounds))
	}
	if !strings.Contains(refused, "read_file") {
		t.Errorf("挡回那一句没把真有资格的那颗点名：%q", refused)
	}
}

// dumpRounds 失败时把往来打成一行短格式（只给测试输出看，不进产品）。
func dumpRounds(rs []tplsession.Round) string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		text := r.Text
		if len([]rune(text)) > 40 {
			text = string([]rune(text)[:40]) + "…"
		}
		parts = append(parts, fmt.Sprintf("[%d %s/%s %s] %q", r.Index, r.Phase, r.Role, r.Name, text))
	}
	return strings.Join(parts, " ")
}
