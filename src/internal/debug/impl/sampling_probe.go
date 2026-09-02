package impl

import (
	"github.com/mowen/mowen-go/src/internal/debug/model"
	"github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// SamplingProbe 调试探针：回看某会话的 LLM 采样日志（取自 sampling 表，经 IConversationDao）。
// 对应 Java SamplingProbe（对标 grok-build 的 sampling.jsonl / --log-sampling）。
type SamplingProbe struct {
	baseProbe
	source spi.DebugSource
}

// NewSamplingProbe 构造。
func NewSamplingProbe(source spi.DebugSource) *SamplingProbe {
	return &SamplingProbe{
		baseProbe: baseProbe{
			name:    "sampling",
			desc:    "回看某会话的 LLM 采样日志（sampling 表）：含 provider/model/base_url/tokens/firstTokenMs/latencyMs",
			kind:    model.KindDiagnostic,
			argHint: "sessionId=必填 & limit?(默认20,上限200)",
		},
		source: source,
	}
}

// Run 执行。对应 Java SamplingProbe.run。
func (p *SamplingProbe) Run(args jsonx.Object) (model.DebugResult, error) {
	sid := ""
	if args != nil {
		sid = args.Str("sessionId")
	}
	if isBlank(sid) {
		return model.Error("缺少必填入参 sessionId（例如 /api/debug/sampling?sessionId=<会话ID>）"), nil
	}
	limit := 20
	if args != nil {
		limit = args.IntOr("limit", 20)
	}
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	arr := p.source.SamplingLogs(sid, limit)
	data := jsonx.NewObject()
	data.Put("sessionId", sid)
	data.Put("count", len(arr))
	data.Put("samples", arr)
	return model.Success(data), nil
}
