package impl

import (
	"time"

	"github.com/mowen/mowen-go/src/internal/debug/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// EchoProbe 动作探针：合成事件注入测试。对应 Java EchoProbe（等价 grok-build 的
// x.ai/debug/trigger_feedback——原样回显入参并附时间戳，用于验证「调试链路 → 响应」是否通畅）。
type EchoProbe struct {
	baseProbe
}

// NewEchoProbe 构造。
func NewEchoProbe() *EchoProbe {
	return &EchoProbe{
		baseProbe: baseProbe{
			name:    "echo",
			desc:    "合成事件注入测试：原样回显入参并附时间戳，用于验证调试链路",
			kind:    model.KindAction,
			argHint: "{\"message\":\"...\"}",
		},
	}
}

// Run 执行。对应 Java EchoProbe.run。
func (p *EchoProbe) Run(args jsonx.Object) (model.DebugResult, error) {
	if args == nil {
		args = jsonx.NewObject()
	}
	o := jsonx.NewObject()
	o.Put("echo", args)
	o.Put("at", time.Now().UnixMilli())
	return model.Success(o), nil
}
