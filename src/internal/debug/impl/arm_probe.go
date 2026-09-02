package impl

import (
	"github.com/mowen/mowen-go/src/internal/debug/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ArmProbe 动作探针：置位 / 清除调试标志。对应 Java ArmProbe（等价 grok-build 的
// x.ai/debug/arm_auto_compact——把下一轮强制压缩的原子开关置 true；这里置位共享 DebugState 中的
// 调试标志如 verbose，供下一轮 Agent 循环消费，无需改动生产路径即可在本地联调时观察行为变化）。
type ArmProbe struct {
	baseProbe
	state *DebugState
}

// NewArmProbe 构造。
func NewArmProbe(state *DebugState) *ArmProbe {
	return &ArmProbe{
		baseProbe: baseProbe{
			name:    "arm",
			desc:    "置位调试标志（如 verbose）供下一轮次消费；或清除标志",
			kind:    model.KindAction,
			argHint: "{\"flag\":\"verbose\"} 置位；{\"clear\":\"verbose\"} 清除；clear 留空清除全部",
		},
		state: state,
	}
}

// Run 执行。对应 Java ArmProbe.run。
//
// 语义陷阱：clear 字段出现即视为清除操作（非空清除指定标志，空白清除全部），
// 即便同时传了 flag 也会被忽略 —— 与 Java 的 if/else-if 分支顺序严格一致。
func (p *ArmProbe) Run(args jsonx.Object) (model.DebugResult, error) {
	if args == nil {
		return model.Error("需要提供 flag（置位）或 clear（清除）"), nil
	}
	flag := args.Str("flag")
	// clear 字段出现即视为清除操作
	if args.Has("clear") {
		clear := args.Str("clear")
		p.state.Clear(clear)
	} else if !isBlank(flag) {
		p.state.Arm(flag)
		p.state.Bump("arm." + flag)
	} else {
		return model.Error("需要提供 flag（置位）或 clear（清除）"), nil
	}
	return model.Success(p.state.Snapshot()), nil
}
