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
	APIKey     string
	BaseURL    string
	Model      string
	Provider   string
	MaxTokens  int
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
	provider := strings.ToLower(os.Getenv("NUPHUS_MCP_VISION_PROVIDER"))
	if provider == "" || provider == "auto" {
		if strings.Contains(strings.ToLower(base), "anthropic.com") {
			provider = "anthropic"
		} else {
			provider = "openai"
		}
	}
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
		return "", fmt.Errorf("视觉模型未配置：请设置 NUPHUS_MCP_VISION_API_KEY 与 NUPHUS_MCP_VISION_MODEL"+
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
			"model":    c.Model,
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
	text, err := cfg.callVision(context.Background(), imageB64, imgPath)
	if err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("description", text).JSON(), nil
}

// desktopPerceive 用本地 AI 引擎（engine.NewOcrEngine）对截图做 OCR 文本识别。
//
// 引擎选型由工厂决定：本地 PP-OCRv4（cgo ONNX 且模型就绪）→ BYOK 视觉兜底 → 桩（空结果）。
// 输出与既有结构兼容：id/kind/text/rect/center/confidence 的 JSON 数组（kind 恒为 text）。
// 这正是 engine 包被实际调用的接线点——不再直接走 vision.go 自己的 BYOK HTTP 逻辑。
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
	ocr := engine.NewOcrEngine()
	blocks, err := ocr.Recognize(img)
	if err != nil {
		return "", err
	}
	elements := jsonx.NewArray()
	for i, b := range blocks {
		elements.Add(jsonx.NewObject().
			Put("id", i).
			Put("kind", "text").
			Put("text", b.Text).
			Put("rect", jsonx.NewObject().Put("x", b.X).Put("y", b.Y).Put("w", b.W).Put("h", b.H)).
			Put("center", jsonx.NewObject().Put("x", b.X+b.W/2).Put("y", b.Y+b.H/2)).
			Put("confidence", b.Confidence))
	}
	out := jsonx.NewObject()
	out.Put("engine", ocr.Name())
	out.Put("engine_available", ocr.Available())
	out.Put("elements", elements)
	out.Put("count", elements.Size())
	out.Put("ocr_count", elements.Size())
	out.Put("yolo_available", false)
	out.Put("note", "desktop_perceive 已接入 engine.NewOcrEngine()：本地 PP-OCRv4 就绪时走本地 OCR，否则回退 BYOK 视觉模型，再否则桩（空结果）。")
	return out.JSON(), nil
}

// desktopOcr 显式调用本地 AI 引擎做 OCR，返回文本块（text+rect+confidence）。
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
	ocr := engine.NewOcrEngine()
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
