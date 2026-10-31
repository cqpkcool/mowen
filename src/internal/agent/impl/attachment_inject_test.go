package impl

// 附件正文到达模型请求的判据。
//
// 钉的是一条**曾经整条断掉**的链路：上传侧能取出正文、持久化也存着 content，
// 但 buildChatRequest 从不折叠 Attachments（injectAttachments 当时零调用点），
// 于是模型收到的用户消息里只有「帮我看看这份简历」这一句——
// 它对用户说的是「我无法读取这份 PDF」，而那份 PDF 其实 4ms 就读得出来。
//
// 另一端（上传时取正文）的判据在 web/handler 的 upload_doc_test.go，两边一起才闭合。

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// newAttachmentAgent 只装 buildChatRequest 需要的两个依赖：配置与组装器。
// 会话（req.Session）刻意留 nil：那会让 injectAntiAmnesia 直接早退，
// 免得这条判据被记忆库/召回链的夹具绑架——它们与被测的折叠逻辑无关。
func newAttachmentAgent(t *testing.T) *DefaultAgent {
	t.Helper()
	return &DefaultAgent{config: config.Create(t.TempDir()), builder: buildmessage.Default()}
}

func attachmentReq() *agentsvc.AgentRequest {
	return &agentsvc.AgentRequest{Model: config.ModelConfig{Provider: "mock", Model: "mock"}}
}

// attachment 造一条附件对象（字段与 upload_handler 的产出同形）。
func attachment(name, kind, content string) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", "up_test")
	o.Put("url", "/uploads/up_test")
	o.Put("name", name)
	o.Put("kind", kind)
	if content != "" {
		o.Put("content", content)
	}
	return o
}

// requestText 把请求里所有消息的正文拼起来（判据只看「模型读到的那份字」）。
func requestText(cr *model.ChatRequest) string {
	var b strings.Builder
	for _, m := range cr.Messages {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

// TestAttachmentContentReachesModelRequest 附件正文必须出现在请求里，且带 name/url 归属。
func TestAttachmentContentReachesModelRequest(t *testing.T) {
	a := newAttachmentAgent(t)
	history := []model.ChatMessage{{
		Role:        model.RoleUser,
		Content:     "帮我看看这份简历",
		Attachments: []jsonx.Object{attachment("宋哈娜.pdf", "file", "## 第 1 页\n\n高级前端工程师\nReact / Vue.js")},
	}}

	cr, err := a.buildChatRequest(attachmentReq(), "", history, nil)
	if err != nil || cr == nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	body := requestText(cr)
	for _, want := range []string{"帮我看看这份简历", "<file_contents", `name="宋哈娜.pdf"`, "高级前端工程师"} {
		if !strings.Contains(body, want) {
			t.Fatalf("模型请求里缺 %q：\n%s", want, body)
		}
	}
	// 不写回 messages：折过的正文若跟着 messages 走，会落进 chat_events 与消息表，
	// 用户自己的气泡里就多出一大段「1→## 第 1 页」这种给模型看的形状。
	if history[0].Content != "帮我看看这份简历" {
		t.Fatalf("折叠写回了原始 messages：%q", history[0].Content)
	}
}

// TestAttachmentWithoutPDFMarkerStillInlines 看不出是 PDF 的附件仍走正文内联。
//
// 这里造的那份附件既没有 .pdf 扩展名也没有 mime（从文件面板挂上来的常常只有 url），
// 所以它走的是正文内联而不是文件块——判据要的是「正文到达模型」这件事本身，
// 与 PDF 走哪条路无关（那条在 pdf_file_block_test.go）。
// 更早之前它叫 TestPDFAttachmentInlinedLikeDoc；PDF 改走文件块后，
// 「名字说 PDF、实际测的是没标识的附件」会误导下一个人，故正名。
func TestAttachmentWithoutPDFMarkerStillInlines(t *testing.T) {
	a := newAttachmentAgent(t)
	att := attachment("简历.pdf", "file", "## 第 1 页\n\n高级前端工程师\nReact / Vue.js")
	history := []model.ChatMessage{{
		Role:        model.RoleUser,
		Content:     "帮我看看这份简历",
		Attachments: []jsonx.Object{att},
	}}
	cr, err := a.buildChatRequest(attachmentReq(), "", history, nil)
	if err != nil || cr == nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	body := requestText(cr)
	for _, want := range []string{
		`<file_contents id="up_test"`,
		`name="简历.pdf"`,
		"高级前端工程师",
		"1→", // 内联路径的行号前缀形状标记
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("PDF 正文未内联进请求，缺 %q：\n%s", want, body)
		}
	}
	// 不再有「调 pdf_to_markdown」的引用提示与 convertible 标记
	if strings.Contains(body, "convertible") || strings.Contains(body, "pdf_to_markdown") {
		t.Fatalf("PDF 附件仍被当成引用而非内联正文：\n%s", body)
	}
}

// TestAttachmentWithoutContentNeverWipesUserText 没有正文的附件（纯图片 / 无读者的旧格式）
// 不许把用户那句话抹成空——injectAttachments 在「什么都没折」时回空串，
// 直接赋值就会把正文清掉，而症状是「用户发了句话，模型说没看到」。
func TestAttachmentWithoutContentNeverWipesUserText(t *testing.T) {
	a := newAttachmentAgent(t)
	history := []model.ChatMessage{{
		Role:    model.RoleUser,
		Content: "这张图里是什么",
		Attachments: []jsonx.Object{
			attachment("a.png", "image", ""),
			attachment("legacy.ppt", "file", ""),
		},
	}}
	cr, err := a.buildChatRequest(attachmentReq(), "", history, nil)
	if err != nil || cr == nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	body := requestText(cr)
	if !strings.Contains(body, "这张图里是什么") {
		t.Fatalf("没有正文的附件把用户正文抹掉了：%q", body)
	}
	if strings.Contains(body, "<file_contents") {
		t.Fatalf("没有正文却包了一层 file_contents：\n%s", body)
	}
	if !strings.Contains(body, "[附件文件 legacy.ppt]") {
		t.Fatalf("没有读者的附件该留一句「有这么份文件」的说明：\n%s", body)
	}
}

// TestAttachmentContentHonorsAttachTextCap 单份附件的贡献由 ai.agent.attachTextCap 钉住。
// 少了这道闸，一份 300 页的 PDF 会把之后每一轮的请求都撑到爆。
func TestAttachmentContentHonorsAttachTextCap(t *testing.T) {
	a := newAttachmentAgent(t)
	patch := jsonx.NewObject()
	patch.Put("attachTextCap", 2000) // 面板下界，再小会被夹上去
	a.config.UpdateConfig(patch)
	if got := a.config.AttachTextCap(); got != 2000 {
		t.Fatalf("上限没写进去：读到 %d（键名或面板字段名对不上）", got)
	}

	long := strings.Repeat("正", 5000)
	history := []model.ChatMessage{{
		Role:        model.RoleUser,
		Content:     "读一下",
		Attachments: []jsonx.Object{attachment("长文档.pdf", "file", long)},
	}}
	cr, err := a.buildChatRequest(attachmentReq(), "", history, nil)
	if err != nil || cr == nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	body := requestText(cr)
	if !strings.Contains(body, "已截断") {
		t.Fatalf("超上限却没说明截断（模型会把半截文档当全文）：\n%s", firstN(body, 200))
	}
	if n := strings.Count(body, "正"); n > 2000 {
		t.Fatalf("正文没按 %d 字符截断，实际 %d 个", 2000, n)
	}
}
