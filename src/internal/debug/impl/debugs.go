package impl

import "github.com/mowen/mowen-go/src/internal/debug/spi"

// Create 按数据源装配探针扩展（不启动）。对应 Java Debugs.create。
//
// 内置探针集：server / sessions / tools（诊断）+ events / sampling（落盘回看）+ echo / arm（动作）。
// 传入的 DebugSource 仅被探针在运行期惰性使用（读健康快照、工具清单、会话列表、落盘）。
func Create(source spi.DebugSource, enabled bool) spi.DebugExtension {
	state := NewDebugState()
	probes := []spi.DebugProbe{
		NewServerSnapshotProbe(source, state),
		NewSessionsProbe(source),
		NewToolsProbe(source),
		NewEventsProbe(source),
		NewSamplingProbe(source),
		NewEchoProbe(),
		NewArmProbe(state),
	}
	return NewDefaultDebugExtension(enabled, probes)
}
