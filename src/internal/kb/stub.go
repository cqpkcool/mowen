package kb

import (
	"context"
	"strings"
)

// 降级实现类：永远可用、永远不干活，但**必须把「为什么不能干」说清楚**。
//
// 这一族存在的意义就是那句人话。知识库最常见的失败是环境没就位（纯 Go 构建 / 模型没下载 /
// Qdrant 没起），如果实现类返回空向量、空召回，画布会照常往下生成——于是「带着空知识库的 RAG」
// 看起来和「知识库里没有相关内容」一模一样，而后者是完全正常的情况。两者必须能分开。

// DisabledEmbedder 是没有可用嵌入引擎时的替身。
type DisabledEmbedder struct {
	// Reason 不可用的原因，由工厂按候选逐个报上来的原因拼出来。
	Reason string
}

func (DisabledEmbedder) Name() string { return "disabled" }

// reason 是那句人话的唯一出处：Available 与两条嵌入路径都必须说同一句，
// 否则节点上看到的和自己探到的对不上，用户就再也没有可靠的判据了。
func (e DisabledEmbedder) reason() string {
	if strings.TrimSpace(e.Reason) == "" {
		return "没有可用的嵌入引擎"
	}
	return e.Reason
}

func (e DisabledEmbedder) Available() (bool, string) { return false, e.reason() }

func (DisabledEmbedder) Dim() int       { return 0 }
func (DisabledEmbedder) MaxTokens() int { return 0 }

func (e DisabledEmbedder) EmbedQueries(texts []string) ([][]float32, error) {
	return nil, Unavailable("%s", e.reason())
}

func (e DisabledEmbedder) EmbedPassages(texts []string) ([][]float32, error) {
	return nil, Unavailable("%s", e.reason())
}

// UnavailableStore 是没有可用向量库时的替身。
type UnavailableStore struct {
	Reason string
}

func (UnavailableStore) Name() string { return "unavailable" }

func (s UnavailableStore) reason() string {
	if strings.TrimSpace(s.Reason) == "" {
		return "向量库未配置"
	}
	return s.Reason
}

func (s UnavailableStore) Available() (bool, string) { return false, s.reason() }

func (s UnavailableStore) unavailable() error { return Unavailable("%s", s.reason()) }

func (s UnavailableStore) EnsureCollection(context.Context, int) error { return s.unavailable() }

func (s UnavailableStore) Upsert(context.Context, []Point) error { return s.unavailable() }

func (s UnavailableStore) DeleteByDoc(context.Context, string, string) (int, error) {
	return 0, s.unavailable()
}

func (s UnavailableStore) DeletePoints(context.Context, string, []string) (int, error) {
	return 0, s.unavailable()
}

func (s UnavailableStore) SetPointPayload(context.Context, string, string, Payload) error {
	return s.unavailable()
}

func (s UnavailableStore) Search(context.Context, string, []float32, int, float64) ([]Hit, error) {
	return nil, s.unavailable()
}

func (s UnavailableStore) ListByDoc(context.Context, string, string) ([]Point, error) {
	return nil, s.unavailable()
}

func (s UnavailableStore) Count(context.Context, string) (int, error) { return 0, s.unavailable() }

func (UnavailableStore) Close() error { return nil }

// joinReasons 把多个候选的实现类报上来的原因拼成一句；空清单说明压根没有实现类被注册。
// subject 只用于那句兜底文案——纯 Go 构建（CGO_ENABLED=0）下 gemma 包不注册任何东西，
// 这时「没有引擎」不是配置错误，必须把真正的原因（构建形态）说出来。
func joinReasons(subject string, reasons []string) string {
	cleaned := make([]string, 0, len(reasons))
	for _, r := range reasons {
		if strings.TrimSpace(r) != "" {
			cleaned = append(cleaned, r)
		}
	}
	if len(cleaned) == 0 {
		if subject == "嵌入引擎" {
			return "没有嵌入引擎被编译进来（本二进制是 CGO_ENABLED=0 的纯 Go 构建，知识库需要带 ONNX 的那份）"
		}
		return "没有" + subject + "实现类被编译进来"
	}
	return strings.Join(cleaned, "；")
}
