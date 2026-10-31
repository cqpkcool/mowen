package engine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 本文件钉的是「模型回的这段话 → 文本块」这一层的两条承诺：
// B：常见的 schema 漂移（少 kind、用 type/content、外面裹散文或 ```json 围栏）都要收得下；
// A：真的提不出数组时**必须报错并带出原文**，不许静默交一个空切片。
// 这两条都是被真实故障逼出来的：远程档接 OvisOCR2 时调用成功却回 count:0，
// 页面上分不清「图上没字」与「格式没对上」，日志里也没有响应正文可查。

// ocrStdReply 一份「模型老实按 schema 回了一条文字」的基准回复，多条用例共用。
const ocrStdReply = `[{"id":0,"kind":"text","text":"提交","rect":{"x":10,"y":20,"w":30,"h":18},"confidence":0.9}]`

// TestParseOcrReplyAcceptsSchemaVariants 钉解析器的取值域：哪些条目该收、哪些该丢。
//
// 「该丢」只有两种：声明了非 text 的类别（icon/button/input——BYOK 那一路的提示词会标），
// 以及正文为空。少写 kind、把 kind 写成 type 都不在「该丢」里。
func TestParseOcrReplyAcceptsSchemaVariants(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantCount  int
		wantParsed bool
	}{
		{"标准形状", ocrStdReply, 1, true},
		{"少写 kind", `[{"text":"提交","rect":{"x":1,"y":2,"w":3,"h":4}}]`, 1, true},
		{"用 type 和 content", `[{"type":"text","content":"提交"}]`, 1, true},
		{"用 type 标的图标", `[{"type":"icon","content":"x"}]`, 0, true},
		{"kind 压过 type", `[{"kind":"text","type":"icon","text":"提交"}]`, 1, true},
		{"kind 大小写不同", `[{"kind":"TEXT","text":"提交"}]`, 1, true},
		{"图标条目该丢", `[{"kind":"icon","text":"x"}]`, 0, true},
		{"控件条目该丢", `[{"kind":"button","text":"提交"}]`, 0, true},
		{"空正文该丢", `[{"kind":"text","text":""}]`, 0, true},
		{"空数组是合法结果", `[]`, 0, true},
		{"混合只留文字", `[{"kind":"icon","text":"图标"},{"kind":"text","text":"提交"}]`, 1, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			blocks, ok := parseOcrReply(c.raw)
			if ok != c.wantParsed {
				t.Fatalf("parsedOK 应为 %v，实际 %v（raw=%s）", c.wantParsed, ok, c.raw)
			}
			if len(blocks) != c.wantCount {
				t.Fatalf("条目数应为 %d，实际 %d（raw=%s）", c.wantCount, len(blocks), c.raw)
			}
		})
	}
}

// TestOcrReplyEntryAliasPrecedence 直接给两枚别名取值器写用例（不经过 parseOcrReply）。
//
// 「kind 优先、缺席才回退 type」「text 优先、缺席才回退 content」这两条 precedence
// 在整表用例里只是被间接触到：把回退写反（type 抢先）时，[{kind,type}] 那种混合条目
// 仍会被 kind 闸丢掉或收下列，条数照旧对得上。规矩住在 helper 上，就得点名 helper。
func TestOcrReplyEntryAliasPrecedence(t *testing.T) {
	if got := (ocrReplyEntry{Kind: "text", Type: "icon"}).kindOf(); got != "text" {
		t.Fatalf("kind 在场时应压过 type，实际 %q", got)
	}
	if got := (ocrReplyEntry{Type: "icon"}).kindOf(); got != "icon" {
		t.Fatalf("kind 缺席时应回退到 type，实际 %q", got)
	}
	if got := (ocrReplyEntry{Kind: "   ", Type: "icon"}).kindOf(); got != "icon" {
		t.Fatalf("kind 只有空白时算缺席，应回退到 type，实际 %q", got)
	}
	if got := (ocrReplyEntry{Text: "提交", Content: "另一份"}).textOf(); got != "提交" {
		t.Fatalf("text 在场时应压过 content，实际 %q", got)
	}
	if got := (ocrReplyEntry{Content: "另一份"}).textOf(); got != "另一份" {
		t.Fatalf("text 缺席时应回退到 content，实际 %q", got)
	}
}

// TestParseOcrReplyKeepsRectAndConfidence 钉坐标与置信度逐字透出：
// desktop_perceive 的点击坐标和 image_ocr 的 confidence 全靠这两个字段。
func TestParseOcrReplyKeepsRectAndConfidence(t *testing.T) {
	blocks, ok := parseOcrReply(ocrStdReply)
	if !ok || len(blocks) != 1 {
		t.Fatalf("标准形状应解析出 1 条，实际 ok=%v n=%d", ok, len(blocks))
	}
	b := blocks[0]
	if b.Text != "提交" || b.X != 10 || b.Y != 20 || b.W != 30 || b.H != 18 {
		t.Fatalf("正文或坐标未逐字透出: %+v", b)
	}
	if b.Confidence < 0.89 || b.Confidence > 0.91 {
		t.Fatalf("confidence 应为 0.9，实际 %v", b.Confidence)
	}
}

// TestParseOcrReplySurvivesProseAndFences 钉「数组外面那段话」不再把解析带坏。
//
// 旧写法取「第一个 [ 到最后一个 ]」，下面每一条都会因为两头多出来的方括号而整段解析失败，
// 表现就是调用成功、count:0、什么错都没有。
func TestParseOcrReplySurvivesProseAndFences(t *testing.T) {
	cases := []struct{ name, raw, wantText string }{
		{"markdown 围栏", "```json\n" + ocrStdReply + "\n```", "提交"},
		{"前面一句带括号的散文", "看 [这张图] 的识别结果：" + ocrStdReply, "提交"},
		{"后面一句带括号的说明", ocrStdReply + "\n以上 [共 1 条]", "提交"},
		{"正文里就有右括号", `[{"kind":"text","text":"a]b[c"}]`, "a]b[c"},
		{"正文里有转义引号", `[{"kind":"text","text":"他说\"好]\"了"}]`, `他说"好]"了`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			blocks, ok := parseOcrReply(c.raw)
			if !ok {
				t.Fatalf("这段回复里有合法数组，不该判成提不出（raw=%s）", c.raw)
			}
			if len(blocks) != 1 || blocks[0].Text != c.wantText {
				t.Fatalf("应解析出正文 %q，实际 %+v（raw=%s）", c.wantText, blocks, c.raw)
			}
		})
	}
}

// TestParseOcrReplyReportsUnparsed 钉 parsedOK=false 的三种真实形状：纯散文、
// 数字数组（元素类型对不上）、压根没有右括号。这三种都必须走到「报错」那一条，
// 而不是被当成「图上没字」的空结果。
func TestParseOcrReplyReportsUnparsed(t *testing.T) {
	for _, raw := range []string{"这张图里有：提交、取消", "[1,2,3]", "", "["} {
		if blocks, ok := parseOcrReply(raw); ok || len(blocks) != 0 {
			t.Fatalf("这段回复提不出合法数组，parsedOK 应为 false（raw=%q，got ok=%v n=%d）", raw, ok, len(blocks))
		}
	}
}

// TestErrOcrReplyUnparsedEchoesRawHead 钉报错消息真的把原文带出来（A 的全部价值在这句），
// 以及超长原文按 rune 截断——按字节截会把中文劈成半个字。
func TestErrOcrReplyUnparsedEchoesRawHead(t *testing.T) {
	msg := errOcrReplyUnparsed("远程 OCR", "这是一段散文回复").Error()
	if !strings.Contains(msg, "提不出 JSON 数组") || !strings.Contains(msg, "这是一段散文回复") {
		t.Fatalf("报错要同时说出「提不出数组」和原文，实际 %q", msg)
	}
	// 自救文案必须给两条出路：版面解析类模型（OvisOCR2 那一路）的格式是训练定死的，
	// 只说「把提示词写得更硬」等于把人往改不成的地方推——本机就是照着那句折腾过一轮才认出成因。
	for _, want := range []string{"提示词无效", "换一只通用视觉模型", "任务提示词"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("报错的自救文案缺 %q：两条成因该分开给（实际 %q）", want, msg)
		}
	}
	long := strings.Repeat("啊", 301) + "TAIL"
	msg = errOcrReplyUnparsed("远程 OCR", long).Error()
	if strings.Contains(msg, "TAIL") {
		t.Fatalf("超长原文必须截断，不该把尾巴也塞进消息：%q", msg)
	}
	if !strings.Contains(msg, "前 300 字") || !strings.HasSuffix(strings.TrimSpace(msg), "）") {
		t.Fatalf("消息应报出截断后的字数，实际 %q", msg)
	}
	// 上面那把夹具全是三字节中文，第 300 个**字节**正好落在 rune 边界上，
	// 按字节截也漏不出尾巴——这条混排夹具才是「按 rune 还是按字节」的差分。
	mixed := strings.Repeat("a", 299) + "啊啊啊" + "TAIL"
	msg = errOcrReplyUnparsed("远程 OCR", mixed).Error()
	if strings.Contains(msg, "TAIL") {
		t.Fatalf("第 300 字之后的内容不该进消息：%q", msg)
	}
	if strings.Contains(msg, `\x`) {
		t.Fatalf("截断必须按 rune 走，按字节截会留下半个中文（%q 会把它打成 \\xNN）：%q", "啊", msg)
	}
	if !strings.Contains(errOcrReplyUnparsed("远程 OCR", "   ").Error(), "空响应") {
		t.Fatal("空回复要走另一句文案：它和「回了散文」是两件事")
	}
}

// TestModelOcrErrorsWhenReplyIsProse 是 A 的端到端一条：远程调用**成功**（200）但回复
// 提不出数组时，Recognize 必须报错并带出原文，而不是交回 0 条让页面显示 count:0。
func TestModelOcrErrorsWhenReplyIsProse(t *testing.T) {
	srv, call := newOcrStubServer(t, "图里有这些文字：提交、取消、菜单")
	e, err := NewModelOcr(ocrStubConfig(srv.URL), "识别这张图")
	if err != nil {
		t.Fatalf("构造失败: %v", err)
	}
	blocks, err := e.Recognize(whiteImage())
	if err == nil {
		t.Fatal("回复是散文时必须报错（静默空结果 = 用户无从判断格式没对上）")
	}
	if blocks != nil {
		t.Fatalf("报错时不该再交条目，实际 %+v", blocks)
	}
	msg := err.Error()
	if !strings.Contains(msg, "提不出 JSON 数组") || !strings.Contains(msg, "提交、取消、菜单") {
		t.Fatalf("报错要带出「提不出数组」与模型原文，实际 %q", msg)
	}
	if _, _, hits := call.snapshot(); hits != 1 {
		t.Fatalf("这一趟只该发一次请求，实际 %d 次", hits)
	}
}

// TestModelOcrTreatsEmptyArrayAsNoText 钉住那条分界：`[]` 是「图上确实没字」，
// 属于成功，不许报错——否则任何一张空白截图都会变成一次失败调用。
func TestModelOcrTreatsEmptyArrayAsNoText(t *testing.T) {
	srv, _ := newOcrStubServer(t, `[]`)
	e, err := NewModelOcr(ocrStubConfig(srv.URL), "识别这张图")
	if err != nil {
		t.Fatalf("构造失败: %v", err)
	}
	blocks, err := e.Recognize(whiteImage())
	if err != nil {
		t.Fatalf("空数组是合法结果，不该报错: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("应返回 0 条，实际 %d", len(blocks))
	}
}

// TestByokVisionOcrErrorsWhenReplyIsProse 钉 A 对另一路远程 OCR 同样成立：
// BYOK（环境变量那一路）复用同一个解析器与同一条报错，不能只有新引擎有牙。
func TestByokVisionOcrErrorsWhenReplyIsProse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"这是一段散文"}}]}`))
	}))
	defer srv.Close()
	t.Setenv("NUPHUS_MCP_VISION_API_KEY", "k")
	t.Setenv("NUPHUS_MCP_VISION_MODEL", "m")
	t.Setenv("NUPHUS_MCP_VISION_BASE_URL", srv.URL)
	_, err := NewByokVisionOcr().Recognize(whiteImage())
	if err == nil {
		t.Fatal("BYOK 那一路提不出数组时同样必须报错")
	}
	if !strings.Contains(err.Error(), "提不出 JSON 数组") || !strings.Contains(err.Error(), "这是一段散文") {
		t.Fatalf("报错要带出「提不出数组」与模型原文，实际 %q", err.Error())
	}
}
