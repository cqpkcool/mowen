package nuphus

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestDesktopOcrWiredToEngine 验证 desktop_ocr 实际调用 engine.NewOcrEngine()，
// 而非旧的实现内 BYOK 直连逻辑。沙箱无 BYOK/无 ONNX 时工厂返回 stub，但字段结构不变。
func TestDesktopOcrWiredToEngine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.png")
	if err := writeTestPNG(p, 4, 4); err != nil {
		t.Fatalf("造测试图失败: %v", err)
	}
	ctx := services.New(dir, "", "", nil, nil, nil)
	out, err := desktopOcr(jsonx.NewObject().Put("path", p), ctx)
	if err != nil {
		t.Fatalf("desktop_ocr 执行出错: %v", err)
	}
	obj := jsonx.ParseObject(out)
	if obj == nil {
		t.Fatalf("desktop_ocr 返回非 JSON: %q", out)
	}
	got := obj.Str("engine")
	want := engine.NewOcrEngine().Name()
	if got != want {
		t.Fatalf("engine 字段应为工厂选中引擎 %q，实际 %q", want, got)
	}
	if obj.Get("count") == nil {
		t.Fatalf("缺少 count 字段: %q", out)
	}
	if obj.Get("blocks") == nil {
		t.Fatalf("缺少 blocks 字段: %q", out)
	}
}

// TestDesktopPerceiveWiredToEngine 同理验证 desktop_perceive 也经引擎，
// 且保留与既有兼容的 elements 结构（id/kind/text/rect/center/confidence）。
func TestDesktopPerceiveWiredToEngine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.png")
	if err := writeTestPNG(p, 4, 4); err != nil {
		t.Fatalf("造测试图失败: %v", err)
	}
	ctx := services.New(dir, "", "", nil, nil, nil)
	out, err := desktopPerceive(jsonx.NewObject().Put("path", p), ctx)
	if err != nil {
		t.Fatalf("desktop_perceive 执行出错: %v", err)
	}
	obj := jsonx.ParseObject(out)
	if obj == nil {
		t.Fatalf("desktop_perceive 返回非 JSON: %q", out)
	}
	if obj.Str("engine") != engine.NewOcrEngine().Name() {
		t.Fatalf("desktop_perceive 未接入引擎: %q", out)
	}
	if obj.Get("elements") == nil {
		t.Fatalf("缺少 elements 字段: %q", out)
	}
	if obj.Str("note") == "" {
		t.Fatalf("缺少 engine 接线说明 note: %q", out)
	}
}

// TestDesktopPerceiveReportsIconPathHonestly 钉住图标那一路的读数：**报的必须是真的那一个**。
//
// 判据形状为什么不是「available 必须是 false」：那一路可不可用取决于构建标签（cgo）与本机
// 有没有 icon_detect.onnx，两者都不是本包说了算的。把 false 钉死等于把开发机的形状当合同 ——
// 于是 cgo+有模型的那次构建里这条必红，而红的原因不是读数撒谎。现在的钉法是「与工厂自己给的
// Available() 逐字相等」，这条对两种机器都成立，且照样抓住「恒 true」或「干脆不报」。
//
// 为什么这一格值得单独钉：合并层在没有图标时退化成「全是 OCR、kind 全是 text」，
// 那和「这个界面上真的只有文字」输出上一样。如果哪天 available 被写成恒 true（或者
// 干脆不报），模型就会把「这台机器没装图标模型」读成「这个窗口没有图标」，
// 然后开始瞎点坐标 —— 而这一步在测试里没有任何别的地方会红。
func TestDesktopPerceiveReportsIconPathHonestly(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.png")
	if err := writeTestPNG(p, 4, 4); err != nil {
		t.Fatalf("造测试图失败: %v", err)
	}
	ctx := services.New(dir, "", "", nil, nil, nil)
	out, err := desktopPerceive(jsonx.NewObject().Put("path", p), ctx)
	if err != nil {
		t.Fatalf("desktop_perceive 执行出错: %v", err)
	}
	obj := jsonx.ParseObject(out)
	if obj == nil {
		t.Fatalf("返回非 JSON: %q", out)
	}
	if obj.Get("icon_available") == nil {
		t.Fatalf("缺少 icon_available 字段（整份输出: %s）", out)
	}
	det := engine.NewIconDetector()
	if obj.Bool("icon_available") != det.Available() {
		t.Fatalf("icon_available 报的是 %v，工厂自己的 Available() 是 %v —— 读数与真值分叉",
			obj.Bool("icon_available"), det.Available())
	}
	if obj.Str("icon_engine") != det.Name() {
		t.Fatalf("icon_engine 应是图标工厂给的那一个，实际 %q", obj.Str("icon_engine"))
	}
	// icon_count 必须等于 elements 里 source 为 icon 的那几条（两份货币分叉的形状：
	// 计数从检测器直接拿、列表从合并结果拿，改一处就会不一致）。
	iconSourced := 0
	for _, e := range obj.Arr("elements").Objects() {
		if e.Str("source") == string(engine.SourceIcon) {
			iconSourced++
		}
	}
	if obj.Int("icon_count") != iconSourced {
		t.Fatalf("icon_count=%d 与 elements 里 source=icon 的 %d 条不等", obj.Int("icon_count"), iconSourced)
	}
	if det.Available() {
		// 真检测器在场时，剩下的只能靠真机看：这张 4x4 纯白图上模型给几个框就是几个，
		// 钉数字等于钉一次运气。上面的两条（读数同源 + 计数与列表同源）就是本条的全部牙齿。
		return
	}
	// 没有图标时 kind 只能全是 text，且 source 只能全是 ocr —— 两件事必须同时成立，
	// 否则说明合并层在没有框的情况下凭空造出了 kind。
	for _, e := range obj.Arr("elements").Objects() {
		if e.Str("kind") != string(engine.KindText) {
			t.Fatalf("无图标时不该有非 text 的 kind: %v", e.JSON())
		}
		if e.Str("source") != string(engine.SourceOcr) {
			t.Fatalf("无图标时 source 只能是 ocr: %v", e.JSON())
		}
	}
	if obj.Int("icon_count") != 0 {
		t.Fatalf("无图标时 icon_count 应为 0: %s", out)
	}
	// ocr_count 与 count 在退化形状下相等（都是那份 OCR 结果），这条钉住「没被合并层改动」。
	if obj.Int("ocr_count") != obj.Int("count") {
		t.Fatalf("图标缺席时 ocr_count 应等于 count: %s", out)
	}
}

// TestDesktopVisionSendsPromptNotPath 钉住 desktop_vision 的两个入参各走各的出口：
// path 只决定图片字节，prompt 才是发给模型的那句话。
//
// 为什么要两种协议各测一遍：请求体是两份不同形状的 JSON（OpenAI 的 image_url data URL
// 对 Anthropic 的 base64 source block），prompt 在两处各被塞一次，只测一条时另一条被改成
// 「又喂一遍路径」不会响 —— 而这两条路都是真配置会走到的（NUPHUS_MCP_VISION_BASE_URL
// 里带不带 anthropic 决定进哪扇门，判定链见 engine.ResolveVisionProvider）。
//
// 为什么判据不吃「返回文本里有没有那句话」：返回值是模型回的那一句，与本条要钉的出站方向相反。
// 请求体里的字节才是唯一证据，所以这里起一台真 HTTP 替身把 body 读回来。
func TestDesktopVisionSendsPromptNotPath(t *testing.T) {
	const needle = "数一下有几个按钮"

	for _, tc := range []struct{ name, baseURLSuffix, wantPath, resp string }{
		{"openai", "", "/chat/completions", `{"choices":[{"message":{"content":"三个按钮"}}]}`},
		{"anthropic", "/anthropic", "/messages", `{"content":[{"type":"text","text":"三个按钮"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			var gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				b, _ := io.ReadAll(r.Body)
				gotBody = string(b)
				w.Header().Set("content-type", "application/json")
				_, _ = w.Write([]byte(tc.resp))
			}))
			defer srv.Close()

			// 只给 BASE_URL：协议名由那一条判定链从主机串里推断，本条顺带钉「推断到的门 = 请求真的打到的门」。
			t.Setenv("NUPHUS_MCP_VISION_API_KEY", "test-key")
			t.Setenv("NUPHUS_MCP_VISION_MODEL", "test-model")
			t.Setenv("NUPHUS_MCP_VISION_BASE_URL", srv.URL+tc.baseURLSuffix)
			t.Setenv("NUPHUS_MCP_VISION_PROVIDER", "")

			dir := t.TempDir()
			p := filepath.Join(dir, "shot.png")
			if err := writeTestPNG(p, 4, 4); err != nil {
				t.Fatalf("造测试图失败: %v", err)
			}
			ctx := services.New(dir, "", "", nil, nil, nil)

			out, err := desktopVision(jsonx.NewObject().Put("path", p).Put("prompt", needle), ctx)
			if err != nil {
				t.Fatalf("desktop_vision 执行出错: %v", err)
			}
			if !strings.Contains(out, "三个按钮") {
				t.Fatalf("模型回的文本没透出: %q", out)
			}
			// 用后缀而不是全等：BASE_URL 本身可以带一段路径（那正是 anthropic 那档的形状）。
			if !strings.HasSuffix(gotPath, tc.wantPath) {
				t.Errorf("请求打到了 %s，期望以 %s 结尾（协议选错门）", gotPath, tc.wantPath)
			}
			if !strings.Contains(gotBody, needle) {
				t.Errorf("发给模型的请求体里没有 prompt 那句话: %s", truncate(gotBody, 400))
			}
			// 路径出现在 body 里 = 它被当成了指令。Windows 路径带反斜杠与冒号，
			// 不可能出现在 base64 图片串里，所以这一条不会因图片字节误报。
			if strings.Contains(gotBody, p) {
				t.Errorf("图片路径 %q 被当指令发给了模型: %s", p, truncate(gotBody, 400))
			}
		})
	}
}

// TestDesktopVisionEmptyPromptUsesDefault 钉 prompt 缺席时的那半：仍然不许把路径递上去。
// 少了这一格时，「空 prompt 就回退到 imgPath」这种写法可以静存活（上一格只测了非空那一路）。
func TestDesktopVisionEmptyPromptUsesDefault(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()

	t.Setenv("NUPHUS_MCP_VISION_API_KEY", "test-key")
	t.Setenv("NUPHUS_MCP_VISION_MODEL", "test-model")
	t.Setenv("NUPHUS_MCP_VISION_BASE_URL", srv.URL)
	t.Setenv("NUPHUS_MCP_VISION_PROVIDER", "")

	dir := t.TempDir()
	p := filepath.Join(dir, "shot.png")
	if err := writeTestPNG(p, 4, 4); err != nil {
		t.Fatalf("造测试图失败: %v", err)
	}
	ctx := services.New(dir, "", "", nil, nil, nil)

	if _, err := desktopVision(jsonx.NewObject().Put("path", p), ctx); err != nil {
		t.Fatalf("desktop_vision 执行出错: %v", err)
	}
	if strings.Contains(gotBody, p) {
		t.Errorf("没传 prompt 时图片路径 %q 被当指令发了出去: %s", p, truncate(gotBody, 400))
	}
	if !strings.Contains(gotBody, "请描述这张截图。") {
		t.Errorf("prompt 缺席时该用默认那句指令: %s", truncate(gotBody, 400))
	}
}

// writeTestPNG 造一张最小合法 PNG，避免依赖显示器截图（沙箱无显示）。
func writeTestPNG(path string, w, h int) error {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.White)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}
