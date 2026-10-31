//go:build cgo

package impl

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine"
	// 工具层只认 engine 的门面；检测工厂由 onnx 子包的 init 登记，这行导入就是「本机真有推理」的前提。
	_ "github.com/mowen/mowen-go/src/internal/engine/onnx"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestYoloDetectWithRealModel 用盘上那枚现役模型跑一遍**工具层**的完整链路。
//
// 为什么要这一格（engine/onnx 那边已经有一条真模型判据）：那一格证的是会话本身，
// 而这一格证的是「工具 → engine 门面 → 会话」这条接线在工具层真的通：JSON 信封的键、
// 预览图确实落了盘、检测框数量与 detections 数组长度对得上。阈值压到 0.01 的理由同那边 ——
// 合成画面上没有真图标，阈值高就是零个框，断言一圈都跑不到。
//
// 环境缺模型或缺 onnxruntime 时跳过：这一格判的是接线，不是「这台机器装没装推理环境」。
func TestYoloDetectWithRealModel(t *testing.T) {
	model, err := engine.DefaultDetectModelPath()
	if err != nil {
		t.Skipf("盘上没有现役 YOLO 模型（%v），这一格不适用", err)
	}
	if s, e := engine.NewDetectSession(model); e != nil {
		t.Skipf("本机建不起检测会话（%v），这一格不适用", e)
	} else {
		s.Close()
	}

	dir := t.TempDir()
	writeYoloNoisePNG(t, filepath.Join(dir, "a.png"), 320, 180)
	raw, err := NewYoloDetectTool().Execute(jsonx.NewObject().
		Put("image_path", "a.png").
		Put("conf_threshold", 0.01).
		Put("output_path", "preview.png"), services.Of(dir))
	if err != nil {
		t.Fatalf("检测失败：%v", err)
	}
	var out map[string]any
	if e := json.Unmarshal([]byte(raw), &out); e != nil {
		t.Fatalf("回执不是 JSON（%v）：%s", e, raw)
	}
	if w, h := int(out["width"].(float64)), int(out["height"].(float64)); w != 320 || h != 180 {
		t.Errorf("回执里的画面 = %dx%d，应为 320x180（框坐标按它换算）", w, h)
	}
	dets, ok := out["detections"].([]any)
	if !ok {
		t.Fatalf("detections 不是数组：%T", out["detections"])
	}
	if n := int(out["count"].(float64)); n != len(dets) {
		t.Errorf("count=%d 与 detections 长度 %d 不一致：调用方按 count 循环会越界", n, len(dets))
	}
	if len(dets) == 0 {
		t.Fatalf("阈值压到 0.01 仍是零个框：工具层的会话调用那段可能整段没跑到")
	}
	for i, d := range dets {
		box := d.(map[string]any)
		if label, _ := box["label"].(string); label == "" {
			t.Errorf("第 %d 个框没有 label：%v", i, box)
		}
		x, y := box["x"].(float64), box["y"].(float64)
		w, h := box["w"].(float64), box["h"].(float64)
		if w <= 0 || h <= 0 || x < 0 || y < 0 || x+w > 320 || y+h > 180 {
			t.Errorf("第 %d 个框跑出画面或宽高非正：%v", i, box)
		}
	}
	if names, ok := out["class_names"].([]any); !ok || len(names) == 0 {
		t.Errorf("class_names 为空或不是数组：%v（类名来自模型元数据）", out["class_names"])
	}
	if st, e := os.Stat(filepath.Join(dir, "preview.png")); e != nil || st.Size() == 0 {
		t.Errorf("预览图没有落盘：%v", e)
	}
}

// writeYoloNoisePNG 写一张渐变噪声图：纯色图在这枚模型上可能一个框都不出（阈值压到 0.01 也是），
// 那样解码与坐标还原那两段一次都跑不到，断言全绿却不证明任何事。
func writeYoloNoisePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	f, e := os.Create(path)
	if e != nil {
		t.Fatalf("创建测试图片失败：%v", e)
	}
	defer f.Close()
	if e := png.Encode(f, img); e != nil {
		t.Fatalf("编码测试图片失败：%v", e)
	}
}
