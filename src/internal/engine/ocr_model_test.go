package engine

import (
	"image"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// capturedCall 记录替身服务收到的一次请求，供测试按字段回问。
//
// 为什么必须读请求体而不是看返回值：本文件要钉的三条承诺（图片以 data URL 出站、
// 提示词是配置里那句、思维链开关被摘掉）都只在出站方向。返回值是模型回的那一段，
// 判据方向相反，改错了也照样绿。
type capturedCall struct {
	mu       sync.Mutex
	path     string
	body     string
	hitCount int
}

// record 在 handler 里落一笔（加锁是因为 client 可能重试，命中次数也要被断言）。
func (c *capturedCall) record(path, body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.path = path
	c.body = body
	c.hitCount++
}

// snapshot 取回当前读数（避免与 handler 并发读写）。
func (c *capturedCall) snapshot() (string, string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.path, c.body, c.hitCount
}

// newOcrStubServer 起一台 OpenAI 兼容的替身服务，固定回 content 那段文字。
//
// content 就是 ModelOcr 之后交给 parseOcrReply 的那一串，测试用它来控制「模型回什么」。
func newOcrStubServer(t *testing.T, content string) (*httptest.Server, *capturedCall) {
	t.Helper()
	call := &capturedCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		call.record(r.URL.Path, string(b))
		w.Header().Set("Content-Type", "application/json")
		obj := jsonx.NewObject()
		msg := jsonx.NewObject().Put("role", "assistant").Put("content", content)
		choices := jsonx.NewArray()
		choices.Add(jsonx.NewObject().Put("message", msg))
		obj.Put("choices", choices)
		_, _ = w.Write([]byte(obj.JSON()))
	}))
	t.Cleanup(srv.Close)
	return srv, call
}

// ocrStubConfig 造一行「可用」的模型配置（provider 用 omlx，与本轮上线的远程档同形）。
//
// Thinking / ReasoningEffort 刻意填成开启态：NewModelOcr 必须把它们摘掉，
// 缺省值（false / ""）会让「忘摘」这一变异无从暴露。
func ocrStubConfig(baseURL string) config.ModelConfig {
	return config.ModelConfig{
		Provider:        "omlx",
		Model:           "OvisOCR2-8bit",
		BaseURL:         baseURL,
		APIKey:          "",
		Thinking:        true,
		ReasoningEffort: "high",
	}
}

// whiteImage 一张 2x2 纯白图，只为让 PNG 编码有真字节可编。
func whiteImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	return img
}

// TestModelOcrSendsPromptAndDataImage 钉远程 OCR 的出站形状：
// 打到 /chat/completions、模型名取自配置行、用户消息是「文本块 + image_url data URL」两段。
func TestModelOcrSendsPromptAndDataImage(t *testing.T) {
	const prompt = "识别这张图，返回带 rect 的 JSON 数组"
	srv, call := newOcrStubServer(t, `[{"id":0,"kind":"text","text":"提交","rect":{"x":10,"y":20,"w":30,"h":18},"confidence":0.9}]`)

	e, err := NewModelOcr(ocrStubConfig(srv.URL), prompt)
	if err != nil {
		t.Fatalf("构造远程 OCR 引擎失败: %v", err)
	}
	if _, err := e.Recognize(whiteImage()); err != nil {
		t.Fatalf("Recognize 出错: %v", err)
	}

	path, body, hits := call.snapshot()
	if hits != 1 {
		t.Fatalf("应只发一次请求，实际 %d 次", hits)
	}
	if path != "/chat/completions" {
		t.Fatalf("端点应是 baseUrl + /chat/completions，实际 %q", path)
	}
	if !strings.Contains(body, prompt) {
		t.Fatalf("请求体里没有配置里那句任务提示词: %s", body)
	}
	if !strings.Contains(body, `"data:image/png;base64,`) {
		t.Fatalf("图片必须以 PNG data URL 出站（模型拿不到字节就只能瞎猜）: %s", body)
	}

	root := jsonx.ParseObject(body)
	if root == nil {
		t.Fatalf("请求体不是合法 JSON: %s", body)
	}
	if root.Str("model") != "OvisOCR2-8bit" {
		t.Fatalf("模型名应取自配置行，实际 %q", root.Str("model"))
	}
	msgs := root.Arr("messages")
	if msgs == nil || msgs.Size() != 1 {
		t.Fatalf("OCR 单次调用应只带一条用户消息: %s", body)
	}
	first := msgs.Obj(0)
	if first.Str("role") != "user" {
		t.Fatalf("那条消息该是 user，实际 %q", first.Str("role"))
	}
	// content 必须是多模态数组（字符串意味着图片被丢了）。
	parts := first.Arr("content")
	if parts == nil || parts.Size() != 2 {
		t.Fatalf("content 应为 [文本块, 图片块] 两段，实际: %v", first.Get("content"))
	}
	if parts.Obj(0).Str("type") != "text" || parts.Obj(0).Str("text") != prompt {
		t.Fatalf("第一段该是原样的任务提示词: %v", parts.Obj(0).JSON())
	}
	if parts.Obj(1).Str("type") != "image_url" {
		t.Fatalf("第二段该是 image_url: %v", parts.Obj(1).JSON())
	}
	if u := parts.Obj(1).Obj("image_url").Str("url"); !strings.HasPrefix(u, "data:image/png;base64,") {
		t.Fatalf("图片块该带 PNG data URL，实际 %q", truncate(u, 80))
	}
}

// TestModelOcrStripsThinkingChain 钉「OCR 不带思维链」：配置行开着 thinking + reasoning_effort，
// 发给远程模型的请求体里两个参数都不许出现。
//
// 为什么必须在请求体上判：applyDefaults 的 Thinking 是「请求 || 配置」的或语义，
// 请求侧传 false 关不掉配置为 true 的行——所以摘开关这件事只能发生在把配置交给客户端之前，
// 一旦有人改回「直接传配置原值」，这条立刻红。推理型端点多收一个 reasoning_effort 会
// 拖慢一次纯抽取调用，同样属于要钉住的后果。
func TestModelOcrStripsThinkingChain(t *testing.T) {
	srv, call := newOcrStubServer(t, "[]")
	e, err := NewModelOcr(ocrStubConfig(srv.URL), "识别并返回 JSON 数组")
	if err != nil {
		t.Fatalf("构造远程 OCR 引擎失败: %v", err)
	}
	if _, err := e.Recognize(whiteImage()); err != nil {
		t.Fatalf("Recognize 出错: %v", err)
	}

	_, body, _ := call.snapshot()
	root := jsonx.ParseObject(body)
	if root.Has("thinking") {
		t.Fatalf("OCR 请求不该带 thinking 参数（配置行为 true 已被摘掉才是对的）: %s", body)
	}
	if root.Has("reasoning_effort") {
		t.Fatalf("OCR 请求不该带 reasoning_effort 参数: %s", body)
	}
}

// TestModelOcrParsesRectBlocks 钉返回契约：远程模型回的 JSON 数组要变成带像素坐标的 TextBlock，
// 且只有 kind=text 的条目被收下。
//
// desktop_perceive 靠 rect 点击，这条不成立时远程档会把感知工具降级成「只会读字」，
// 而三处消费者共用一个引擎，所以这一格是整个「全切」裁定的承重墙。
func TestModelOcrParsesRectBlocks(t *testing.T) {
	content := `[` +
		`{"id":0,"kind":"text","text":"提交","rect":{"x":10,"y":20,"w":30,"h":18},"confidence":0.91},` +
		`{"id":1,"kind":"icon","text":"","rect":{"x":1,"y":2,"w":3,"h":4},"confidence":0.5},` +
		`{"id":2,"kind":"text","text":"","rect":{"x":0,"y":0,"w":0,"h":0},"confidence":0}` +
		`]`
	srv, _ := newOcrStubServer(t, content)
	e, err := NewModelOcr(ocrStubConfig(srv.URL), "识别并返回 JSON 数组")
	if err != nil {
		t.Fatalf("构造远程 OCR 引擎失败: %v", err)
	}

	blocks, err := e.Recognize(whiteImage())
	if err != nil {
		t.Fatalf("Recognize 出错: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("只应收到 1 条 kind=text 且有正文的块，实际 %d 条: %+v", len(blocks), blocks)
	}
	b := blocks[0]
	if b.Text != "提交" || b.X != 10 || b.Y != 20 || b.W != 30 || b.H != 18 {
		t.Fatalf("文本与像素坐标必须逐字透出（rect 丢了点击就落空）: %+v", b)
	}
	if b.Confidence < 0.9 || b.Confidence > 0.92 {
		t.Fatalf("confidence 未透出: %v", b.Confidence)
	}
}

// TestModelOcrNormalizesNormalizedRects 钉远程档的坐标币种：模型回 0..1000 归一化值时，
// 交付出去的必须是**原图像素**（换算本体在 ocr_reply_rect.go，这里量的是它有没有接在链上）。
//
// 为什么要在 Recognize 这一层再钉一次：pixelRects 单测绿只说明函数对，说明不了有人把它从
// 调用链上摘掉。摘掉之后三处消费者（image_ocr / desktop_ocr / desktop_perceive）一起退回
// 「框缩在左上角、点击落偏」，而且一个字都不报错。
func TestModelOcrNormalizesNormalizedRects(t *testing.T) {
	srv, _ := newOcrStubServer(t, `[{"id":0,"kind":"text","text":"提交","rect":{"x":940,"y":930,"w":40,"h":40},"confidence":0.9}]`)
	e, err := NewModelOcr(ocrStubConfig(srv.URL), "识别并返回 JSON 数组")
	if err != nil {
		t.Fatalf("构造远程 OCR 引擎失败: %v", err)
	}
	blocks, err := e.Recognize(image.NewRGBA(image.Rect(0, 0, 1200, 800)))
	if err != nil {
		t.Fatalf("Recognize 出错: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("应收到 1 条文本块，实际 %d 条", len(blocks))
	}
	got := blocks[0]
	// 940/1000*1200 = 1128，930/1000*800 = 744，40/1000 各自 = 48 / 32。
	if got.X != 1128 || got.Y != 744 || got.W != 48 || got.H != 32 {
		t.Fatalf("归一化 rect 必须换成原图像素再交付：%+v", got)
	}
}

// TestModelOcrNameAndAvailability 钉引擎标识与可用性：名字里要能认出 provider 与模型，
// 构造成功即视为可用（Usable 已在构造期校验过）。
func TestModelOcrNameAndAvailability(t *testing.T) {
	srv, _ := newOcrStubServer(t, "[]")
	e, err := NewModelOcr(ocrStubConfig(srv.URL), "识别并返回 JSON 数组")
	if err != nil {
		t.Fatalf("构造远程 OCR 引擎失败: %v", err)
	}
	if got, want := e.Name(), "model:omlx/OvisOCR2-8bit"; got != want {
		t.Fatalf("引擎标识应点名 provider 与模型，got %q want %q", got, want)
	}
	if !e.Available() {
		t.Fatal("构造成功的远程引擎就该报可用，报不可用会让调用方误降级")
	}
}

// TestNewModelOcrRejectsIncompleteInput 钉两条构造期拒绝：配置行不完整、提示词为空。
//
// 空提示词这一条尤其要紧：提示词是「回带 rect 的 JSON 数组」那唯一约束来源，
// 空着也能构造成功的话，远程档会回一堆散文，parseOcrReply 提不出数组，
// 用户看到的是一句夹着半页散文的「提不出 JSON 数组」，而不是「你没填提示词」。
func TestNewModelOcrRejectsIncompleteInput(t *testing.T) {
	t.Run("配置行不完整", func(t *testing.T) {
		cfg := ocrStubConfig("http://127.0.0.1:1")
		cfg.BaseURL = " "
		if _, err := NewModelOcr(cfg, "识别"); err == nil {
			t.Fatal("baseUrl 缺失时应拒绝构造")
		} else if !strings.Contains(err.Error(), "baseUrl") {
			t.Fatalf("报错文案应点名缺 baseUrl，实际 %q", err.Error())
		}
	})
	t.Run("提示词为空", func(t *testing.T) {
		if _, err := NewModelOcr(ocrStubConfig("http://127.0.0.1:1"), "   "); err == nil {
			t.Fatal("提示词为空时应拒绝构造")
		} else if !strings.Contains(err.Error(), "ai.ocr.taskPrompt") {
			t.Fatalf("报错文案应点名配置项 ai.ocr.taskPrompt，实际 %q", err.Error())
		}
	})
}

// TestModelOcrPropagatesCallFailure 钉远程调用失败时的报错带引擎名（可观测：一眼看出是哪一档坏的）。
func TestModelOcrPropagatesCallFailure(t *testing.T) {
	call := &capturedCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		call.record(r.URL.Path, string(b))
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"model not loaded"}}`))
	}))
	defer srv.Close()

	e, err := NewModelOcr(ocrStubConfig(srv.URL), "识别并返回 JSON 数组")
	if err != nil {
		t.Fatalf("构造远程 OCR 引擎失败: %v", err)
	}
	_, err = e.Recognize(whiteImage())
	if err == nil {
		t.Fatal("远程 4xx 时 Recognize 必须报错，不能回空结果")
	}
	if !strings.Contains(err.Error(), "model:omlx/OvisOCR2-8bit") {
		t.Fatalf("报错应点名是哪只引擎: %q", err.Error())
	}
	// 4xx 属业务错误，一次即止（重试会把同一份图片再编一次 base64，白烧一次带宽）。
	if _, _, hits := call.snapshot(); hits != 1 {
		t.Fatalf("4xx 不该重试，实际命中 %d 次", hits)
	}
}

// TestNewOcrEngineForKindRouting 钉三档选型的落点，含「未识别取值按 local」那一条。
//
// 断言方式是「与既有工厂逐字同名」，不是钉死某个具体引擎名：local 档的落点取决于
// 构建标签（cgo）与本机有没有 PP-OCRv4 模型，把开发机的名字写死等于把运气当合同。
func TestNewOcrEngineForKindRouting(t *testing.T) {
	localName := NewOcrEngine().Name()

	for _, kind := range []string{"local", "", "  ", "not-a-known-kind"} {
		if got := NewOcrEngineFor(OcrSelection{Kind: kind}).Name(); got != localName {
			t.Fatalf("档位 %q 应落到本地链路 %q，实际 %q", kind, localName, got)
		}
	}

	off := NewOcrEngineFor(OcrSelection{Kind: "off"})
	if _, ok := off.(StubOcr); !ok {
		t.Fatalf("off 档应直接给桩，实际 %T（%s）", off, off.Name())
	}
	if blocks, err := off.Recognize(whiteImage()); err != nil || blocks != nil {
		t.Fatalf("off 档应回空结果，got blocks=%v err=%v", blocks, err)
	}
}

// TestNewOcrEngineForModelRouting 钉 model 档：配置齐 → ModelOcr；
// 配置不齐（MissingReason 或构造期拒绝）→ misconfiguredOcr，绝不静默回落本地。
//
// 「回落本地」是这个功能最坏的失败形状：用户以为在跑 oMLX，实际在跑一只没装好的
// 本地引擎或桩，三处 OCR 出口的结果会一路空下去且无人报错。
func TestNewOcrEngineForModelRouting(t *testing.T) {
	srv, _ := newOcrStubServer(t, "[]")

	ok := NewOcrEngineFor(OcrSelection{Kind: "model", ModelConfig: ocrStubConfig(srv.URL), Prompt: "识别并返回 JSON 数组"})
	if got, want := ok.Name(), "model:omlx/OvisOCR2-8bit"; got != want {
		t.Fatalf("model 档应落到远程引擎，got %q want %q", got, want)
	}
	if !ok.Available() {
		t.Fatal("配置齐时不该报不可用")
	}

	// MissingReason 由工具层填入（id 空 / 那一行被删 / DAO 没绑）。
	dao := NewOcrEngineFor(OcrSelection{Kind: "model", MissingReason: "模型配置 id=abc 那一行已不存在"})
	if dao.Available() {
		t.Fatal("拿不到配置行时必须如实报不可用")
	}
	if _, err := dao.Recognize(whiteImage()); err == nil ||
		!strings.Contains(err.Error(), "OCR 引擎未正确配置") ||
		!strings.Contains(err.Error(), "已不存在") {
		t.Fatalf("报错应带『未正确配置』前缀与原因，实际 %v", err)
	}

	// 配置行齐但提示词空：构造期拒绝，同样换成占位引擎。
	emptyPrompt := NewOcrEngineFor(OcrSelection{Kind: "model", ModelConfig: ocrStubConfig(srv.URL), Prompt: ""})
	if emptyPrompt.Available() {
		t.Fatal("提示词为空时不该报可用")
	}
	if _, err := emptyPrompt.Recognize(whiteImage()); err == nil ||
		!strings.Contains(err.Error(), "ai.ocr.taskPrompt") {
		t.Fatalf("应把构造期原因原样透出，实际 %v", err)
	}
}
