package impl

// PDF 走「文件块」而不是「正文内联」的判据。
//
// 钉的是 2026-10-23 那个真实故障：正文折进 Content 之后就成了**消息文本**的一部分，
// 会随历史一起被压缩器摘要掉。画布跑到第 8、10 轮时模型手上已经没有素材，
// 只能凭记忆重写一份——用户看到的就是「中间那份完整简历，最后被覆盖成只剩几栏」。
// 文件块是每次发请求时现挂上去的（与图片同一条路），不占历史文本，压不掉。
//
// 与 attachment_inject_test.go 的分工：那边钉「正文到达请求」，这边钉「PDF 不再走正文」。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// writeUpload 在 <rootDir>/uploads 下写一份文件，返回它在附件对象里出现的那个 url。
func writeUpload(t *testing.T, a *DefaultAgent, name string, body []byte) string {
	t.Helper()
	dir := a.config.UploadsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
		t.Fatal(err)
	}
	return "/uploads/" + name
}

// pdfAttachment 造一份 PDF 附件（字段与上传回执同形）。
func pdfAttachment(name, url, content string) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", "up_test")
	o.Put("url", url)
	o.Put("name", name)
	o.Put("kind", "file")
	o.Put("mime", "application/pdf")
	if content != "" {
		o.Put("content", content)
	}
	return o
}

// apiContent 消息进入请求体后的 content（多模态时是数组，纯文本时是字符串，两者都要看）。
func apiContent(t *testing.T, m model.ChatMessage) string {
	t.Helper()
	o := jsonx.NewObject()
	o.Put("content", m.ToAPI(false).Get("content"))
	return o.JSON()
}

// TestPDFAttachmentBecomesFileBlock PDF 必须挂成 file 块：模型读的是原文件，不是我们转的一道文字。
func TestPDFAttachmentBecomesFileBlock(t *testing.T) {
	a := newAttachmentAgent(t)
	url := writeUpload(t, a, "up_test.pdf", []byte("%PDF-1.4\n正文占位"))
	at := pdfAttachment("简历.pdf", url, "本地抽出的正文")

	cr := buildOneUserRequest(t, a, at)
	body := apiContent(t, cr.Messages[len(cr.Messages)-1])
	if !strings.Contains(body, `"type":"file"`) {
		t.Fatalf("PDF 没挂成 file 块，请求 content=%s", body)
	}
	if !strings.Contains(body, `"file_data":"data:application/pdf;base64,`) {
		t.Fatalf("file 块里不是 PDF 的 base64 data URL：%s", body)
	}
	if !strings.Contains(body, `"filename":"简历.pdf"`) {
		t.Fatalf("file 块没带上原始文件名：%s", body)
	}
}

// TestPDFFileBlockReplacesInlineText 既已把原文件交给模型，就不该再把正文折一遍。
//
// 同一份素材在请求里出现两遍，除了撑大请求体，还会让模型以为这是两份不同的文件。
func TestPDFFileBlockReplacesInlineText(t *testing.T) {
	a := newAttachmentAgent(t)
	url := writeUpload(t, a, "up_test.pdf", []byte("%PDF-1.4\n正文占位"))
	at := pdfAttachment("简历.pdf", url, "本地抽出的正文")

	cr := buildOneUserRequest(t, a, at)
	body := requestText(cr)
	if strings.Contains(body, "<file_contents") {
		t.Errorf("PDF 已挂 file 块，不该再内联正文（请求里仍有 <file_contents>）：%s", body)
	}
}

// TestPDFFileBlockFallsBackToTextWhenFileMissing 读不到原文件时退回正文内联：
// 宁可给模型一份抽好的文字，也不能只剩一个文件名。
func TestPDFFileBlockFallsBackToTextWhenFileMissing(t *testing.T) {
	a := newAttachmentAgent(t)
	at := pdfAttachment("简历.pdf", "/uploads/up_不存在.pdf", "本地抽出的正文")

	cr := buildOneUserRequest(t, a, at)
	body := requestText(cr)
	if !strings.Contains(body, "本地抽出的正文") {
		t.Errorf("原文件读不到时该退回正文内联，实际请求=%s", body)
	}
}

// TestPDFAttachmentDetectedByExtensionOnly 只有 url、没有 mime 时也必须认出是 PDF。
//
// 从文件面板挂上来的附件常常没有 mime，只认 mime 会让这一类悄悄退回正文内联——
// 而回退是静默的，日志一行 WARN 之后没人再看。
func TestPDFAttachmentDetectedByExtensionOnly(t *testing.T) {
	a := newAttachmentAgent(t)
	url := writeUpload(t, a, "up_test.pdf", []byte("%PDF-1.4"))
	at := jsonx.NewObject()
	at.Put("url", url)
	at.Put("name", "no-mime.pdf")

	cr := buildOneUserRequest(t, a, at)
	if !strings.Contains(apiContent(t, cr.Messages[len(cr.Messages)-1]), `"type":"file"`) {
		t.Error("只给扩展名也该认出 PDF 并挂 file 块")
	}
}

// TestNonPDFAttachmentStillInlinesText 非 PDF（docx/txt 等）仍走正文内联：
// 换路只换 PDF，别把别的格式一起改了。
func TestNonPDFAttachmentStillInlinesText(t *testing.T) {
	a := newAttachmentAgent(t)
	url := writeUpload(t, a, "up_test.txt", []byte("纯文本正文"))
	at := jsonx.NewObject()
	at.Put("url", url)
	at.Put("name", "notes.txt")
	at.Put("kind", "file")
	at.Put("content", "纯文本正文")

	cr := buildOneUserRequest(t, a, at)
	if !strings.Contains(requestText(cr), "纯文本正文") {
		t.Error("非 PDF 附件仍该把正文折进请求")
	}
}

// TestFileDataNeverReachesStorageJSON base64 只活在一次请求里，绝不能随消息落库。
func TestFileDataNeverReachesStorageJSON(t *testing.T) {
	at := pdfAttachment("简历.pdf", "/uploads/up_test.pdf", "")
	at.Put(model.FileDataKey, "data:application/pdf;base64,AAAA")

	j := model.UserMessage("帮我做简历").ToJSON()
	// 直接对消息对象审判据：落库那份就是它（Attachments 原样进 JSON）。
	msg := model.UserMessage("帮我做简历")
	msg.Attachments = []jsonx.Object{at}
	j = msg.ToJSON()
	if strings.Contains(j.JSON(), "base64") || strings.Contains(j.JSON(), model.FileDataKey) {
		t.Errorf("落库 JSON 里带了 base64（会把 messages 表撑大三倍）：%s", j.JSON())
	}
	// 顺带钉：原始对象不能被这次剔除动作改坏——请求还要用同一份。
	if at.Str(model.FileDataKey) == "" {
		t.Error("剔除落库字段时把请求里那份也抹了：Object 是 map，必须先 Copy 再 Remove")
	}
}

// buildOneUserRequest 用一份附件构造一次请求（走真实的 buildChatRequest 漏斗）。
func buildOneUserRequest(t *testing.T, a *DefaultAgent, at jsonx.Object) *model.ChatRequest {
	t.Helper()
	msg := model.UserMessage("帮我制作简历")
	msg.Attachments = []jsonx.Object{at}
	cr, err := a.buildChatRequest(attachmentReq(), "", []model.ChatMessage{msg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cr.Messages) == 0 {
		t.Fatal("请求里一条消息都没有")
	}
	return cr
}

// TestPDFFileBlockAppearsOnceAcrossMessages 同一份 PDF 在请求里只许出现一次。
//
// 画布里 model 节点会被反复进入，每次都是新建的会话、都从库里重读历史，
// 于是同一份 PDF 跟着每一轮各挂一块——跑到第 3、4 轮，请求体里躺着三四份同样的 base64。
// 那份字节对模型没有新信息，只会把上下文顶到阈值上逼它去压缩（压掉的反而是真内容）。
func TestPDFFileBlockAppearsOnceAcrossMessages(t *testing.T) {
	a := newAttachmentAgent(t)
	url := writeUpload(t, a, "up_test.pdf", []byte("%PDF-1.4\n正文占位"))
	// 三条用户消息都挂着同一份附件（画布反复进入 model 节点后的真实形状）。
	at1 := pdfAttachment("简历.pdf", url, "")
	at2 := pdfAttachment("简历.pdf", url, "")
	at3 := pdfAttachment("简历.pdf", url, "")
	msgs := []model.ChatMessage{
		withAttachment(model.UserMessage("帮我制作简历"), at1),
		withAttachment(model.UserMessage("再改一版"), at2),
		withAttachment(model.UserMessage("再改一版"), at3),
	}
	cr, err := a.buildChatRequest(attachmentReq(), "", msgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range cr.Messages {
		n += strings.Count(apiContent(t, m), `"type":"file"`)
	}
	if n != 1 {
		t.Errorf("同一份 PDF 挂了 %d 次，期望 1（重复挂会把上下文顶到压缩阈值上）", n)
	}
}

func withAttachment(m model.ChatMessage, at jsonx.Object) model.ChatMessage {
	m.Attachments = []jsonx.Object{at}
	return m
}
