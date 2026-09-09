package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ByokVisionOcr 以「自带密钥的远程视觉模型」（OpenAI / Anthropic 兼容）做 OCR 兜底。
//
// 它是 OcrEngine 的一个实现类：当本地 PP-OCRv4（cgo ONNX）不可用时的降级路径，
// 与 nuphus 包原有 desktop_perceive 行为一致（见 internal/tool/nuphus/vision.go）。
// 复用同一组环境变量，现有配置无需改动。
type ByokVisionOcr struct {
	apiKey    string
	baseURL   string
	model     string
	provider  string
	maxTokens int
}

// NewByokVisionOcr 从环境变量构造 BYOK OCR 引擎（不校验可用性，由 Available 决定）。
func NewByokVisionOcr() *ByokVisionOcr {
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
	return &ByokVisionOcr{
		apiKey:    os.Getenv("NUPHUS_MCP_VISION_API_KEY"),
		baseURL:   strings.TrimRight(base, "/"),
		model:     os.Getenv("NUPHUS_MCP_VISION_MODEL"),
		provider:  provider,
		maxTokens: mt,
	}
}

// Name 实现 OcrEngine。
func (b *ByokVisionOcr) Name() string { return "byok-vision" }

// Available 实现 OcrEngine：需同时配置 API Key 与模型名。
func (b *ByokVisionOcr) Available() bool {
	return b.apiKey != "" && b.model != ""
}

// Recognize 实现 OcrEngine：把图像编码为 PNG 发给视觉模型，解析其返回的 JSON 数组。
func (b *ByokVisionOcr) Recognize(img image.Image) ([]TextBlock, error) {
	if !b.Available() {
		return nil, fmt.Errorf("视觉模型未配置：请设置 NUPHUS_MCP_VISION_API_KEY 与 NUPHUS_MCP_VISION_MODEL")
	}
	b64, err := encodePNGBase64(img)
	if err != nil {
		return nil, err
	}
	prompt := "对这张截图做 UI 元素与文字检测，仅输出一个 JSON 数组（不要额外文字），" +
		"每个元素形如 {\"id\":0,\"kind\":\"button|input|text|icon\",\"text\":\"...\",\"rect\":{\"x\":0,\"y\":0,\"w\":0,\"h\":0}," +
		"\"confidence\":0.9}。kind=text 表示可读文字，button/input 表示可交互控件，icon 表示图标。"
	raw, err := b.callVision(context.Background(), b64, prompt)
	if err != nil {
		return nil, err
	}
	return parseTextBlocks(raw), nil
}

// callVision 把图片 + prompt 发给视觉模型，返回模型文本。
func (b *ByokVisionOcr) callVision(ctx context.Context, imageB64, prompt string) (string, error) {
	var body []byte
	var url string
	if b.provider == "anthropic" {
		url = b.baseURL + "/messages"
		payload := map[string]any{
			"model":      b.model,
			"max_tokens": b.maxTokens,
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
		url = b.baseURL + "/chat/completions"
		payload := map[string]any{
			"model":       b.model,
			"max_tokens":  b.maxTokens,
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
	if b.provider == "anthropic" {
		req.Header.Set("x-api-key", b.apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("content-type", "application/json")
	} else {
		req.Header.Set("authorization", "Bearer "+b.apiKey)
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
	return extractVisionText(b.provider, rb), nil
}

// ───────────────────────── 内部工具 ─────────────────────────

func encodePNGBase64(img image.Image) (string, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func extractVisionText(provider string, raw []byte) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return string(raw)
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
			return sb.String()
		}
	}
	if choices, ok := m["choices"].([]any); ok && len(choices) > 0 {
		if c0, ok := choices[0].(map[string]any); ok {
			if msg, ok := c0["message"].(map[string]any); ok {
				if t, ok := msg["content"].(string); ok {
					return t
				}
			}
		}
	}
	return string(raw)
}

// parseTextBlocks 从视觉模型回复中尽力提取文本块（kind=text 视为可读文字）。
func parseTextBlocks(raw string) []TextBlock {
	var arr []struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
		Rect struct {
			X, Y, W, H int
		} `json:"rect"`
		Confidence float32 `json:"confidence"`
	}
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start < 0 || end <= start {
		return nil
	}
	if err := json.Unmarshal([]byte(raw[start:end+1]), &arr); err != nil {
		return nil
	}
	out := make([]TextBlock, 0, len(arr))
	for _, e := range arr {
		if e.Kind != "text" || e.Text == "" {
			continue
		}
		out = append(out, TextBlock{
			Text:       e.Text,
			X:          e.Rect.X,
			Y:          e.Rect.Y,
			W:          e.Rect.W,
			H:          e.Rect.H,
			Confidence: e.Confidence,
		})
	}
	return out
}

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
