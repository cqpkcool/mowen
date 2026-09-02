package impl

import (
	"github.com/mowen/mowen-go/src/internal/debug/model"
	"github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// SessionsProbe 诊断探针：列举会话及其归属 worker / 模式 / 消息数。对应 Java SessionsProbe。
type SessionsProbe struct {
	baseProbe
	source spi.DebugSource
}

// NewSessionsProbe 构造。
func NewSessionsProbe(source spi.DebugSource) *SessionsProbe {
	return &SessionsProbe{
		baseProbe: baseProbe{
			name:    "sessions",
			desc:    "列举会话及其归属 worker / 模式 / 消息数；可传 workerId 过滤",
			kind:    model.KindDiagnostic,
			argHint: "workerId=<worker 主键，可选>",
		},
		source: source,
	}
}

// Run 执行。对应 Java SessionsProbe.run（支持按 workerId 过滤）。
func (p *SessionsProbe) Run(args jsonx.Object) (model.DebugResult, error) {
	filter := ""
	if args != nil {
		filter = args.Str("workerId")
	}
	all := p.source.Sessions()
	arr := jsonx.NewArray()
	for i := 0; i < len(all); i++ {
		s := all.Obj(i)
		if s == nil {
			continue
		}
		if filter != "" && filter != s.Str("workerId") {
			continue
		}
		arr = append(arr, s)
	}
	o := jsonx.NewObject()
	o.Put("totalSessions", len(all))
	o.Put("matched", len(arr))
	if filter != "" {
		o.Put("workerId", filter)
	}
	o.Put("sessions", arr)
	return model.Success(o), nil
}
