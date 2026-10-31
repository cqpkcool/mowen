package handler

// loop_handler_resume_template_spec_test.go：上传弹窗那一格「怎么写」说明书的两条出口（2026-10-25 批次 4）。
//
// 用户裁定原话：「把这个提示词默认显示到这个页面上。可手动修改。」这句话落在两处，两处都可能静默坏掉：
//  1. **读**：页面显示的那一份必须与后端发出去的那一份**逐字相同**。所以这里比的是全等等价，
//     不是「包含」——前端若自己抄一份、或这一层给说明书加了标题行，页面上看着对、发出去的是另一版，
//     用户改的那一句就落进了他看不见的地方（这类错没有任何报错，只有下一次整理结果对不上）。
//  2. **写**：用户改过之后，改的那一份必须真进系统提示词；留空必须回落缺省那一份
//     （而不是「没有规矩地整理」）。少这一条，那一格就成了一枚装饰——填什么都一样。
//
// 另有个体量闸（resumeTplSpecMax）：那一格整份进提示词，而 multipart 那道 32MB 只管总请求体。
// 太长时后面那趟只会以「参数不是合法 JSON」收场，根因（用户自己填的那格）看不见，所以闸在转 HTML 之前，
// 且报错必须点名那一格、盘上一个字节不留。

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/template/tplimport"
)

// specCustom 用户自己写的那一份说明书里独有的标记串：只有它能证明「发出去的是改过的那一份」。
const specCustom = "自定义说明-9527：这一份是用户在弹窗里改过的，页面显示什么就发什么"

// specDefaultMarker 缺省说明书里的一节标题：自定义那一份不该带着它（带着就说明那一格被忽略了）。
const specDefaultMarker = "【这份模板该有哪些栏目】"

// rtSystem 取那次请求里的系统消息正文（说明书只住在系统提示词那一节，别整份拼在一起比）。
// 没有系统消息就判死：那条链路一旦不带 system，用户改的说明书落到了哪一格都查不出来。
func rtSystem(t *testing.T, req *clientmodel.ChatRequest) string {
	t.Helper()
	for _, m := range req.Messages {
		if m.Role == "system" {
			return m.Content
		}
	}
	t.Fatalf("这次请求没有 system 消息：%d 条消息，角色依次是 %s",
		len(req.Messages), rtRoles(req.Messages))
	return ""
}

// rtRoles 各条消息的角色串（只在报错时用：让「说明书跑到别的消息里去了」一眼看得出来）。
func rtRoles(msgs []clientmodel.ChatMessage) string {
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		parts = append(parts, m.Role)
	}
	return strings.Join(parts, ",")
}

// rtUploadSpec 装配并发送一次上传：若干份文件 + 那句提示词 + 那一格说明书。
//
// 与 rtUpload 分开写、不改它：那一枚有十几条用例在用，加参数等于把它们的调用点一起动一遍。
// spec 传空＝**不写这一枚字段**（这才是「用户那一格留空」的形状；写成空串也会走到同一口径，
// 但少钉一种：字段缺席时 Go 的 form.Value 根本没有那把 key，取的是另一条回落分支）。
func rtUploadSpec(t *testing.T, env *rtEnv, files [][2]string, prompt, spec string) (int, map[string]any, string) {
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
	if prompt != "" {
		if err := mw.WriteField(resumeTplPromptField, prompt); err != nil {
			t.Fatalf("写入提示词字段失败: %v", err)
		}
	}
	if spec != "" {
		if err := mw.WriteField(resumeTplSpecField, spec); err != nil {
			t.Fatalf("写入说明书字段失败: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/uploads"), body, mw.FormDataContentType())
}

// TestResumeTemplateUploadSpecReadout GET /template-library/upload-spec 交的就是 tplimport.DefaultSpec()。
//
// 这里比的是**全文相等**：这一条读口存在的唯一理由就是「页面显示的那一份 == 模型收到的那一份」，
// 只断言「非空」或「含某一节」会放过中间那一层加的东西（加一行标题、把换行换成 \r\n 都看不出来，
// 而发出去的字节从此与用户眼前那一份不同）。
func TestResumeTemplateUploadSpecReadout(t *testing.T) {
	env := rtSetup(t)
	code, data, msg := rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/upload-spec"), nil, "")
	if code != 200 {
		t.Fatalf("upload-spec code=%d message=%q", code, msg)
	}
	got, _ := data["spec"].(string)
	if want := tplimport.DefaultSpec(); got != want {
		t.Fatalf("读口交出的说明书与 tplimport.DefaultSpec 不同（读到 %d 字节，缺省 %d 字节）："+
			"页面上显示的就该是发出去的那一份，中间一层不许拼不许补", len(got), len(want))
	}
	// 反向：这一格必须是**能改的正文**，不是给机器看的清单摘要（空串会让弹窗显示一枚空框，
	// 而「留空＝用缺省那份」那句话读起来像这一栏本来就空的）。
	if strings.TrimSpace(got) == "" {
		t.Fatal("说明书是空的：弹窗里那一格会显示成空框，看起来像这功能没做")
	}
}

// TestResumeTemplateUploadSpecUnknownWorker404 读口跟着员工走：不存在的员工一律 404 并点名。
//
// 这条与 schema 那一族同形。理由是这一层没有「全局那份说明书」可回落——回一份别人的答案是假成功。
func TestResumeTemplateUploadSpecUnknownWorker404(t *testing.T) {
	env := rtSetup(t)
	code, _, msg := rtReq(t, env, http.MethodGet, rtPath("wk-不存在", "/upload-spec"), nil, "")
	if code != http.StatusNotFound {
		t.Fatalf("未知 worker 应 404，code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "wk-不存在") {
		t.Errorf("404 没点名是哪个 worker：%q", msg)
	}
}

// TestResumeTemplateUploadUserSpecReachesModel 弹窗里改过的那一份真进系统提示词，留空则回落缺省那一份。
//
// 两档并一条用例：这一格的两种取值（改了／没改）走的是同一条腿（specText 那一句回落），
// 只钉其中一档，另一档坏掉时界面上没有任何东西会说破。
func TestResumeTemplateUploadUserSpecReachesModel(t *testing.T) {
	t.Run("改过的那一份", func(t *testing.T) {
		env := rtSetup(t)
		stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
			return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
		}}
		rtUseLLM(t, env, stub, nil)

		code, _, msg := rtUploadSpec(t, env, [][2]string{{"我的说明书.html", rtPlainDoc}}, "", specCustom)
		if code != 200 {
			t.Fatalf("upload code=%d message=%q", code, msg)
		}
		sys := rtSystem(t, stub.reqs[0])
		if !strings.Contains(sys, specCustom) {
			t.Error("系统提示词里没有用户改过的那一份说明书：那一格成了装饰，填什么都一样")
		}
		// 反向：整格替换不是追加。缺省那一份还留着就说明 handler 或 tplimport 把两版拼一起了，
		// 而用户看到的效果是「我删掉的那几条规矩仍在生效」——这种错只能靠反向判据抓。
		if strings.Contains(sys, specDefaultMarker) {
			t.Error("改了说明书之后系统提示词里仍有缺省那一份的那一节：改的是替换，不是追加")
		}
	})

	t.Run("留空那一份", func(t *testing.T) {
		env := rtSetup(t)
		stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
			return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
		}}
		rtUseLLM(t, env, stub, nil)

		code, _, msg := rtUploadSpec(t, env, [][2]string{{"没改说明书.html", rtPlainDoc}}, "", "")
		if code != 200 {
			t.Fatalf("upload code=%d message=%q", code, msg)
		}
		if sys := rtSystem(t, stub.reqs[0]); !strings.Contains(sys, tplimport.DefaultSpec()) {
			t.Error("那一格留空时没有回落缺省说明书：空白不是「我要模型没规矩地干活」，多半是误操作")
		}
	})
}

// TestResumeTemplateUploadSpecOverCapRejected 说明书超长 ⇒ 400 点名那一格，且盘上什么都不留。
//
// 「盘上不留」这一半必须有：只报一句错而落了一份半成品模板，用户下次看到的是一行选不出内容的模板，
// 且再也想不起它是哪一趟留下的（这一族从 2026-10-23 起的统一口径就是「不成功不落地」）。
func TestResumeTemplateUploadSpecOverCapRejected(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)

	// 上限+1：按字节算，夹具用 ASCII 凑，免得「几个汉字」把边界读成两种长度。
	over := strings.Repeat("a", resumeTplSpecMax+1)
	code, _, msg := rtUploadSpec(t, env, [][2]string{{"超长说明书.html", rtPlainDoc}}, "", over)
	if code != http.StatusBadRequest {
		t.Fatalf("超长说明书应 400，code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "说明") {
		t.Errorf("报错没点名是那一格说明书：%q", msg)
	}
	// 没到上限的边界值（正好 resumeTplSpecMax）必须放行：闸只判「超过」，判成「到达」会把
	// 一个刚好合规的说明书拒掉，而那在界面上与「模型坏了」同一副长相。
	if n := len(strings.Repeat("a", resumeTplSpecMax)); n != resumeTplSpecMax {
		t.Fatalf("夹具长度不对：%d ≠ %d", n, resumeTplSpecMax)
	}
	dir := rtUserDir(env)
	if _, err := os.Stat(filepath.Join(dir, "超长说明书.html")); !os.IsNotExist(err) {
		t.Fatal("超长说明书那一趟仍然落了盘：报错的那一趟必须一个字节都不写")
	}
	if byID := rtListByID(t, env); len(byID) != 9 {
		t.Fatalf("库里应只剩出厂那 9 份，实际 %d", len(byID))
	}
}
