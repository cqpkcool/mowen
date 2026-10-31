package engine

import (
	"fmt"
	"image"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/config"
)

// ModelOcr 以「模型配置表里的一行」（config.ModelConfig，可为 oMLX / OpenAI / DeepSeek 等
// OpenAI 兼容供应商）做 OCR，是 OcrEngine 的远程实现类。
//
// 与 ByokVisionOcr 的分工：BYOK 那一档读环境变量、是「本地 ONNX 缺席时的隐形兜底」；
// 本档读用户在「全局配置 → 图像与 OCR」里显式选定的那一行模型配置，凭证只存在于
// model_configs 表（本引擎不落任何 baseUrl / apiKey 到配置文件），因此不会新增密钥出口。
//
// 输出契约：向模型要「带 rect 的 JSON 数组」并复用 parseOcrReply，
// 因此远程档与本地 PP-OCRv4 吐的是同一种货币（[]TextBlock，像素坐标），
// desktop_perceive 靠 rect 点击的那条链在远程档同样成立。
type ModelOcr struct {
	// client 由 impl.Create 按配置行的 provider 构造好的模型客户端。
	client spi.ModelClient
	// prompt 发给模型的任务提示词（要求回带 rect 的 JSON 数组），来自 ai.ocr.taskPrompt。
	prompt string
	// name 引擎标识，形如 model:omlx/OvisOCR2-8bit，随工具输出给模型看。
	name string
}

// NewModelOcr 按模型配置行构造远程 OCR 引擎。
//
// 契约：cfg 必须 Usable（baseUrl 与 model 均非空）、prompt 必须非空，否则返回 error
// 由调用方转成 misconfiguredOcr 的报错文案——这里绝不静默改用别的引擎或别的提示词。
func NewModelOcr(cfg config.ModelConfig, prompt string) (*ModelOcr, error) {
	if !cfg.Usable() {
		return nil, fmt.Errorf("模型配置缺 baseUrl 或 model，无法作为远程 OCR 引擎使用")
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("远程 OCR 任务提示词为空（ai.ocr.taskPrompt），无法约束模型回带 rect 的 JSON 数组")
	}
	// OCR 是一次性结构化抽取，不要思维链：applyDefaults 的 Thinking 是「请求 || 配置」的
	// 或语义，请求侧传 false 关不掉配置行为 true 的行，只能在把配置交给客户端之前摘掉开关。
	// ReasoningEffort 同理（继承后会给推理型端点多塞一个参数）。
	cfg.Thinking = false
	cfg.ReasoningEffort = ""
	client, err := impl.Create(cfg)
	if err != nil {
		return nil, err
	}
	return &ModelOcr{
		client: client,
		prompt: prompt,
		name:   "model:" + client.Kind() + "/" + client.Model(),
	}, nil
}

// Name 实现 OcrEngine。
func (m *ModelOcr) Name() string { return m.name }

// Available 实现 OcrEngine：构造成功即代表配置行可用（Usable 已在 NewModelOcr 校验）。
func (m *ModelOcr) Available() bool { return true }

// Recognize 实现 OcrEngine：把图像编成 PNG data URL，连同任务提示词发给模型，
// 再从其回复里提取 kind=text 的文本块。坐标经 pixelRects 换成原图像素
// （模型可能回 0..1000 归一化值，判据见 ocr_reply_rect.go）。
func (m *ModelOcr) Recognize(img image.Image) ([]TextBlock, error) {
	b64, err := encodePNGBase64(img)
	if err != nil {
		return nil, err
	}
	msg := model.UserMessage(m.prompt)
	msg.Images = []model.ImageRef{{
		MIME:    "image/png",
		DataURL: "data:image/png;base64," + b64,
	}}
	req := &model.ChatRequest{Model: m.client.Model(), Messages: []model.ChatMessage{msg}}
	resp, err := m.client.Chat(req)
	if err != nil {
		return nil, fmt.Errorf("远程 OCR 调用失败(%s): %w", m.name, err)
	}
	blocks, ok := parseOcrReply(resp.Content)
	if !ok {
		return nil, errOcrReplyUnparsed("远程 OCR("+m.name+")", resp.Content)
	}
	// 模型自报的币种不一定是像素（Qwen-VL 那族回 0..1000 归一化），交给唯一换算处判一次。
	return pixelRects(blocks, img), nil
}

// OcrSelection 一次 OCR 引擎选型的输入，由调用方（工具层）从全局配置解析而来。
//
// 引擎层刻意不认识 DAO：它只接已解析好的 config.ModelConfig 值对象，
// 「id → 那一行」的查询留在工具层，避免 engine 反向依赖数据访问。
type OcrSelection struct {
	// Kind 引擎档位，取值同 ai.ocr.engine：local / v6 / windows / model / off
	// （往后要加点名本地模型的档，加一个 case ocrTier… 走 localTierEngine，别加进 default）。
	Kind string
	// ModelConfig Kind=model 时选中的那一行模型配置（provider/baseUrl/apiKey/model）。
	ModelConfig config.ModelConfig
	// Prompt Kind=model 时的任务提示词，来自 ai.ocr.taskPrompt。
	Prompt string
	// MissingReason 选了 model 档位却拿不到可用配置时，这里写清缺了什么
	// （例如 id 为空、那一行已被删除）。非空即直接作为报错文案，不再尝试构造。
	MissingReason string
}

// NewOcrEngineFor 按全局配置挑 OCR 引擎，是「配置驱动选型」的工厂入口。
//
// 档位语义（清单的唯一出处是 config 里 ai.ocr.engine 那格的 opts，面板下拉与落盘白名单都读它）：
//   - local（含空串与未识别取值）：沿用 NewOcrEngine 的原链路
//     （本地 ONNX → BYOK 兜底 → 桩），即本功能上线前的默认行为。
//   - v6（往后任何新本地档同此形状，见 localTierEngine）：只跑那一本，
//     起不来就显式报错。绝不在这几档里降级到 v4 —— 用户换档就是为了换模型，
//     降级会让「切了档」与「没切」在结果上一模一样。
//   - model：走 ModelOcr（远程视觉模型，带坐标提示词）。配置拿不到时返回
//     misconfiguredOcr 显式报错，绝不静默回落本地——那样「填了」等于「没填」。
//   - windows：走系统自带 OCR（Windows.Media.Ocr，零模型文件、零下载）。
//     非 Windows 平台或本机没有识别器时同样返回 misconfiguredOcr，理由见 newWindowsOcr。
//   - off：直接给桩（返回空结果），用于彻底关掉 OCR 的场合。
func NewOcrEngineFor(sel OcrSelection) OcrEngine {
	switch strings.TrimSpace(sel.Kind) {
	case "off":
		return StubOcr{}
	case "windows":
		return newWindowsOcr()
	case "model":
		if sel.MissingReason != "" {
			return misconfiguredOcr{reason: sel.MissingReason}
		}
		e, err := NewModelOcr(sel.ModelConfig, sel.Prompt)
		if err != nil {
			return misconfiguredOcr{reason: err.Error()}
		}
		return e
	case OcrTierV6:
		return localTierEngine(OcrTierV6)
	default:
		return NewOcrEngine()
	}
}

// OcrTierV6 是 PP-OCRv6 官方 ONNX 那一档的档位字面量（det/rec + 50 语字典）。
//
// 为什么导出而不是包内常量：onnx 子包登记这一档、工厂路由这一档、以及「面板清单↔工厂清单」
// 那条围栏都要认同一个写法。字面量抄两遍，早晚会有一份是旧的——旧的那份不报错，
// 只是让某一站永远选不上。config 里 ai.ocr.engine 的 opts 仍是独立一份字面量
// （config 不能反向依赖 engine），两边由 TestOcrEngineTierListRoutesSomewhere 对账。
const OcrTierV6 = "v6"

// localTierEngine 取「点名要用某一本本地模型」那一档的引擎，三条出口一条都不许静默：
//  1. 登记成功 → 那本模型的引擎；
//  2. 登记过但构造失败（模型文件不在盘上）→ misconfiguredOcr，原话就是构造期读到的缺失清单；
//  3. 压根没登记（非 cgo 构建，onnx 子包的 init 没跑）→ misconfiguredOcr 说清是构建形状。
//
// 为什么第 3 条不能退回落 default：非 cgo 构建下这一档确实没有能力，但把「用户点名要 v6」
// 解释成「那就跑 local」，等于在交付面上一边显示 PP-OCRv6 一边跑远程兜底，
// 而这两条的准确率与延迟差着一截，出了错谁也说不清跑的是谁。
func localTierEngine(tier string) OcrEngine {
	e, why, ok := ocrTier(tier)
	if !ok {
		return misconfiguredOcr{reason: fmt.Sprintf("本次构建没有登记 %s 档的引擎（非 cgo 构建，或该引擎尚未接入工厂）", tier)}
	}
	if e == nil {
		return misconfiguredOcr{reason: why}
	}
	return e
}

// misconfiguredOcr 「档位选了远程、配置却不完整」的占位引擎。
//
// 它存在的意义是让失败被看见：Available=false、Recognize 直接返回原因，
// 工具层据此把「OCR 引擎未正确配置：……」回灌给模型，而不是悄悄换一条链路跑。
type misconfiguredOcr struct{ reason string }

// Name 实现 OcrEngine。
func (m misconfiguredOcr) Name() string { return "misconfigured" }

// Available 实现 OcrEngine：配置不完整就是不可用，如实上报。
func (m misconfiguredOcr) Available() bool { return false }

// Recognize 实现 OcrEngine：返回构造期就带进来的原因。
func (m misconfiguredOcr) Recognize(_ image.Image) ([]TextBlock, error) {
	return nil, fmt.Errorf("OCR 引擎未正确配置：%s", m.reason)
}
