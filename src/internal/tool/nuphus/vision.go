package nuphus

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kbinani/screenshot"
	"github.com/mowen/mowen-go/src/internal/engine"
	// 触发 engine/onnx 包在 CGO 构建下的 init() 注册（本地 PP-OCRv4 / BGE 引擎）。
	// CGO 禁用构建下该子包仅编译非 cgo 文件，不会注册，工厂自动降级到 BYOK/桩。
	_ "github.com/mowen/mowen-go/src/internal/engine/onnx"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// visionConfig 从环境变量读取的 BYOK 视觉模型配置（对应文档「视觉与本地模型」）。
type visionConfig struct {
	APIKey    string
	BaseURL   string
	Model     string
	Provider  string
	MaxTokens int
}

func loadVisionConfig() visionConfig {
	base := os.Getenv("NUPHUS_MCP_VISION_BASE_URL")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	mt := 1024
	if v := os.Getenv("NUPHUS_MCP_VISION_MAX_TOKENS"); v != "" {
		if n := atoiSafe(v); n > 0 {
			mt = n
		}
	}
	provider := engine.ResolveVisionProvider(os.Getenv("NUPHUS_MCP_VISION_PROVIDER"), base)
	return visionConfig{
		APIKey:    os.Getenv("NUPHUS_MCP_VISION_API_KEY"),
		BaseURL:   strings.TrimRight(base, "/"),
		Model:     os.Getenv("NUPHUS_MCP_VISION_MODEL"),
		Provider:  provider,
		MaxTokens: mt,
	}
}

func (c visionConfig) configured() bool {
	return c.APIKey != "" && c.Model != ""
}

// imageB64FromPathOrScreen 读取给定图片文件，或截全屏返回 PNG base64。
func imageB64FromPathOrScreen(path string) (string, error) {
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("读取图片失败: %w", err)
		}
		return base64.StdEncoding.EncodeToString(b), nil
	}
	img, err := screenshot.CaptureDisplay(0)
	if err != nil {
		return "", fmt.Errorf("截屏失败: %w", err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// loadImage 读取图片文件（PNG/JPG/GIF）或截全屏，返回 image.Image，
// 供本地 OCR 引擎（engine.OcrEngine.Recognize）消费。
func loadImage(path string) (image.Image, error) {
	if path == "" {
		img, err := screenshot.CaptureDisplay(0)
		if err != nil {
			return nil, fmt.Errorf("截屏失败: %w", err)
		}
		return img, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取图片失败: %w", err)
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("解码图片失败（支持 PNG/JPG/GIF）: %w", err)
	}
	return img, nil
}

// callVision 把一张图片 + prompt 发给视觉模型，返回模型文本。
func (c visionConfig) callVision(ctx context.Context, imageB64, prompt string) (string, error) {
	if !c.configured() {
		return "", fmt.Errorf("视觉模型未配置：请设置 NUPHUS_MCP_VISION_API_KEY 与 NUPHUS_MCP_VISION_MODEL" +
			"（可选 NUPHUS_MCP_VISION_BASE_URL / NUPHUS_MCP_VISION_PROVIDER）")
	}
	var body []byte
	var url string
	if c.Provider == "anthropic" {
		url = c.BaseURL + "/messages"
		payload := map[string]any{
			"model":      c.Model,
			"max_tokens": c.MaxTokens,
			"messages": []map[string]any{{
				"role": "user",
				"content": []map[string]any{
					{"type": "image", "source": map[string]any{
						"type":       "base64",
						"media_type": "image/png",
						"data":       imageB64,
					}},
					{"type": "text", "text": orDefault(prompt, "请描述这张截图。")},
				},
			}},
		}
		body, _ = json.Marshal(payload)
	} else {
		url = c.BaseURL + "/chat/completions"
		payload := map[string]any{
			"model":      c.Model,
			"max_tokens": c.MaxTokens,
			"messages": []map[string]any{
				{"role": "user", "content": []map[string]any{
					{"type": "text", "text": orDefault(prompt, "请描述这张截图。")},
					{"type": "image_url", "image_url": map[string]any{
						"url": "data:image/png;base64," + imageB64,
					}},
				}},
			},
		}
		body, _ = json.Marshal(payload)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	if c.Provider == "anthropic" {
		req.Header.Set("x-api-key", c.APIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("content-type", "application/json")
	} else {
		req.Header.Set("authorization", "Bearer "+c.APIKey)
		req.Header.Set("content-type", "application/json")
	}

	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("视觉模型请求失败: %w", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("视觉模型返回 %d: %s", resp.StatusCode, truncate(string(rb), 500))
	}
	return extractVisionText(c.Provider, rb)
}

// extractVisionText 从 OpenAI / Anthropic 响应中提取文本。
func extractVisionText(provider string, raw []byte) (string, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return string(raw), nil
	}
	if provider == "anthropic" {
		if content, ok := m["content"].([]any); ok {
			var sb strings.Builder
			for _, part := range content {
				if p, ok := part.(map[string]any); ok && p["type"] == "text" {
					if t, ok := p["text"].(string); ok {
						sb.WriteString(t)
					}
				}
			}
			return sb.String(), nil
		}
	}
	if choices, ok := m["choices"].([]any); ok && len(choices) > 0 {
		if c0, ok := choices[0].(map[string]any); ok {
			if msg, ok := c0["message"].(map[string]any); ok {
				if t, ok := msg["content"].(string); ok {
					return t, nil
				}
			}
		}
	}
	return string(raw), nil
}

func desktopVision(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	cfg := loadVisionConfig()
	// 容错：path 非空时经 resolveInputFile 解析 file:///x、相对路径到工作目录（空 path 表示截全屏）
	imgPath := args.Str("path")
	if imgPath != "" {
		p, err := resolveInputFile(ctx, imgPath)
		if err != nil {
			return "", err
		}
		imgPath = p
	}
	imageB64, err := imageB64FromPathOrScreen(imgPath)
	if err != nil {
		return "", err
	}
	// path 与 prompt 各走各的出口：前者只决定图片字节，后者才是发给模型的指令。
	// 这里曾经把 imgPath 递进 prompt 位，于是 schema 里声明的 prompt 从不被读，
	// 而模型收到的「指令」是一串 C:\...\shot.png。
	text, err := cfg.callVision(context.Background(), imageB64, args.Str("prompt"))
	if err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("description", text).JSON(), nil
}

// desktopPerceive 跑「OCR + 图标检测 → IoU 合并」这条链（engine.MergeDetect）。
//
// 引擎选型由「全局配置 → 图像与 OCR」那一档决定（local/v6/windows/model/off，见 engine.NewOcrEngineFor）：
// local 才走「本地 PP-OCRv4 → BYOK 视觉兜底 → 桩」这条老链，其余各档（v6/windows/model/off）各自直达，拿不到就如实报错。
// 图标那一路只有本地 ONNX YOLO，没有兜底，所以无 cgo 或模型缺席时它就是不可用。
//
// 两路的可用性必须各自如实报出：图标不可用时合并层退化成「全是 OCR、kind 全是 text」，
// 那和「这个界面上根本没有图标」在输出里长得很像 —— 差别全在这两个读数上。
// 输出保持与既有结构兼容：id/kind/text/source/rect/center/confidence 的 JSON 数组。
func desktopPerceive(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	// 容错：path 非空时经 resolveInputFile 解析 file:///x、相对路径到工作目录（空 path 表示截全屏）
	imgPath := args.Str("path")
	if imgPath != "" {
		p, err := resolveInputFile(ctx, imgPath)
		if err != nil {
			return "", err
		}
		imgPath = p
	}
	img, err := loadImage(imgPath)
	if err != nil {
		return "", err
	}
	ocr := resolveOcr(ctx)
	icons := engine.NewIconDetector()
	elems, ocrCount, iconCount, ocrAvailable, iconAvailable, chainErr :=
		engine.MergeDetect(img, ocr, icons)
	// 只有 OCR 那一路失败才是整条链失败；图标失败时 elems 仍装着可用的文字结果，
	// 把它连同失败原因一起交出去（合并层特意把这两种情况分开了）。
	if elems == nil {
		return "", chainErr
	}
	elements := jsonx.NewArray()
	for _, e := range elems {
		elements.Add(jsonx.NewObject().
			Put("id", e.ID).
			Put("kind", string(e.Kind)).
			Put("text", e.Text).
			Put("source", string(e.Source)).
			Put("rect", jsonx.NewObject().Put("x", e.X).Put("y", e.Y).Put("w", e.W).Put("h", e.H)).
			Put("center", jsonx.NewObject().Put("x", e.CenterX()).Put("y", e.CenterY())).
			Put("confidence", e.Confidence))
	}
	out := jsonx.NewObject()
	out.Put("engine", ocr.Name())
	out.Put("engine_available", ocrAvailable)
	out.Put("icon_engine", icons.Name())
	out.Put("icon_available", iconAvailable)
	out.Put("elements", elements)
	out.Put("count", elements.Size())
	out.Put("ocr_count", ocrCount)
	out.Put("icon_count", iconCount)
	note := fmt.Sprintf("desktop_perceive 走 engine.MergeDetect：OCR 与图标两路按 IoU 合并（阈值 %v）。"+
		"icon_available=false 表示这台机器没有图标检测那一路（非 cgo 构建或模型缺席），此时 kind 全为 text。",
		engine.MergeIoUThreshold)
	if chainErr != nil {
		// 图标那一路跑挂了：结果还是文字那份，但必须让调用方看得见少了什么。
		note = "图标检测失败，以下仅为 OCR 结果: " + chainErr.Error() + "。" + note
	}
	out.Put("note", note)
	return out.JSON(), nil
}

// desktopOcr 按全局配置选定的 OCR 引擎做识别，返回文本块（text+rect+confidence）。
// 这是 engine.OcrEngine 被实际调用的标准入口，便于能力自检与局部测试。
func desktopOcr(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	// 容错：path 非空时经 resolveInputFile 解析 file:///x、相对路径到工作目录（空 path 表示截全屏）
	imgPath := args.Str("path")
	if imgPath != "" {
		p, err := resolveInputFile(ctx, imgPath)
		if err != nil {
			return "", err
		}
		imgPath = p
	}
	img, err := loadImage(imgPath)
	if err != nil {
		return "", err
	}
	ocr := resolveOcr(ctx)
	blocks, err := ocr.Recognize(img)
	if err != nil {
		return "", err
	}
	arr := jsonx.NewArray()
	for _, b := range blocks {
		arr.Add(jsonx.NewObject().
			Put("text", b.Text).
			Put("rect", jsonx.NewObject().Put("x", b.X).Put("y", b.Y).Put("w", b.W).Put("h", b.H)).
			Put("confidence", b.Confidence))
	}
	out := jsonx.NewObject()
	out.Put("engine", ocr.Name())
	out.Put("engine_available", ocr.Available())
	out.Put("count", len(blocks))
	out.Put("blocks", arr)
	return out.JSON(), nil
}

// ───────────────────────── 小工具 ─────────────────────────

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func atoiSafe(s string) int {
	var n int
	_, err := fmt.Sscanf(s, "%d", &n)
	if err != nil {
		return 0
	}
	return n
}
