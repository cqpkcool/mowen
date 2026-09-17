package nuphus

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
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
