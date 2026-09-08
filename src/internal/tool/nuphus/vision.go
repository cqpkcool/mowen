package nuphus

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kbinani/screenshot"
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
	imageB64, err := imageB64FromPathOrScreen(args.Str("path"))
	if err != nil {
		return "", err
	}
	text, err := cfg.callVision(context.Background(), imageB64, args.Str("path"))
	if err != nil {
		return "", err
	}
	return jsonx.NewObject().Put("description", text).JSON(), nil
}

// desktopPerceive 用视觉模型对截图做 OCR + 元素定位（纯 Go：截图 + BYOK 视觉模型）。
// 要求模型返回 JSON 数组，元素含 id/kind/text/rect{x,y,w,h}/center{x,y}/confidence。
func desktopPerceive(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	imageB64, err := imageB64FromPathOrScreen(args.Str("path"))
	if err != nil {
		return "", err
	}
	cfg := loadVisionConfig()
	prompt := "对这张截图做 UI 元素检测，仅输出一个 JSON 数组（不要额外文字），" +
		"每个元素形如 {\"id\":0,\"kind\":\"button|input|text|icon\",\"text\":\"...\",\"rect\":{\"x\":0,\"y\":0,\"w\":0,\"h\":0}," +
		"\"center\":{\"x\":0,\"y\":0},\"confidence\":0.9}。kind=text 表示可读文字，button/input 表示可交互控件，icon 表示图标。"
	raw, err := cfg.callVision(context.Background(), imageB64, prompt)
	if err != nil {
		return "", err
	}
	// 从模型文本中尽力提取 JSON 数组
	elements := extractJSONArray(raw)
	out := jsonx.NewObject()
	out.Put("elements", elements)
	out.Put("count", elements.Size())
	out.Put("ocr_count", elements.Size())
	out.Put("yolo_available", false)
	out.Put("note", "desktop_perceive 以视觉模型 OCR 兜底实现（非本地 PaddleOCR），坐标由模型估计。")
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

// extractJSONArray 从模型可能夹带说明文字的回复中尽力提取 JSON 数组。
func extractJSONArray(raw string) jsonx.Array {
	arr := jsonx.NewArray()
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start < 0 || end <= start {
		return arr
	}
	slice := raw[start : end+1]
	parsed := jsonx.ParseArray(slice)
	if parsed == nil {
		return arr
	}
	for _, v := range parsed {
		arr.Add(v)
	}
	return arr
}
