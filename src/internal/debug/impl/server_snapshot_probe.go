package impl

import (
	"github.com/mowen/mowen-go/src/internal/debug/model"
	"github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ServerSnapshotProbe 诊断探针：服务注册表快照。对应 Java ServerSnapshotProbe。
type ServerSnapshotProbe struct {
	baseProbe
	source spi.DebugSource
	state  *DebugState
}

// NewServerSnapshotProbe 构造。
func NewServerSnapshotProbe(source spi.DebugSource, state *DebugState) *ServerSnapshotProbe {
	return &ServerSnapshotProbe{
		baseProbe: baseProbe{
			name:    "server",
			desc:    "服务注册表快照：MCP / Skill / 会话 / 工具分组计数与运行时长",
			kind:    model.KindDiagnostic,
			argHint: "",
		},
		source: source,
		state:  state,
	}
}

// Run 执行。对应 Java ServerSnapshotProbe.run。
func (p *ServerSnapshotProbe) Run(args jsonx.Object) (model.DebugResult, error) {
	o := p.source.Health()
	if o == nil {
		o = jsonx.NewObject()
	}
	// 工具分组计数（core / mcp / skill）
	groups := jsonx.NewObject()
	for _, t := range p.source.Tools() {
		g := t.Group()
		groups.Put(g, groups.Int(g)+1)
	}
	o.Put("toolGroups", groups)
	o.Put("debugState", p.state.Snapshot())
	return model.Success(o), nil
}
