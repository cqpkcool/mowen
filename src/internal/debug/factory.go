package debug

import (
	"fmt"
	"io"
	"os"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/debug/impl"
	"github.com/mowen/mowen-go/src/internal/debug/spi"
	toolservices "github.com/mowen/mowen-go/src/internal/tool/services"
)

// Source 汇总 worker 侧运行态，构造探针的数据源。各参数均允许为 nil（对应字段降级）。
// 对应 Java DebugFactory.source。
func Source(config config.ConfigService,
	tools toolservices.ToolRegistry,
	workers services.IWorkersDao,
	sessions services.IWorkerSessionDao,
	conv services.IConversationDao,
	mcp spi.StatusProvider,
	skills spi.StatusProvider) spi.DebugSource {
	return impl.NewWorkerDebugSource(config, tools, workers, sessions, conv, mcp, skills)
}

// Create 按数据源装配探针扩展（不启动）。对应 Java DebugFactory.create(source)。
func Create(source spi.DebugSource) spi.DebugExtension {
	return impl.Create(source, true)
}

// CreateEnabled 按数据源装配探针扩展（不启动），enabled=false 时不注册任何探针。
// 对应 Java DebugFactory.create(source, enabled)。
func CreateEnabled(source spi.DebugSource, enabled bool) spi.DebugExtension {
	return impl.Create(source, enabled)
}

// Start 一步装配 + 启动；失败降级为「空探针集」而非抛异常（调试能力缺失不应阻断服务启动）。
// 对应 Java DebugFactory.start。
func Start(config config.ConfigService,
	tools toolservices.ToolRegistry,
	workers services.IWorkersDao,
	sessions services.IWorkerSessionDao,
	conv services.IConversationDao,
	mcp spi.StatusProvider,
	skills spi.StatusProvider) spi.DebugExtension {
	ext := Create(Source(config, tools, workers, sessions, conv, mcp, skills))
	if err := ext.Start(); err != nil {
		// 探针注册失败不阻断启动：沿用 Java 的 try/catch 吞掉 Throwable 的语义。
	}
	return ext
}

// Smoke 复刻 Java DebugFactory.main 的打印部分（不依赖尚未翻译的 ConfigFactory / ToolFactory）：
// 由调用方先准备好 config / tools（其余 DAO / MCP / Skill 可传 nil 降级），打印探针清单并逐个冒烟。
// 若要完整等价 main，请在宿主服务中先构造 config / tools 再调用本函数。
func Smoke(ext spi.DebugExtension, out io.Writer) {
	if out == nil {
		out = os.Stdout
	}
	fmt.Fprintf(out, "[smoke] enabled = %v，探针 %d 个\n", ext.Enabled(), ext.Count())
	for _, p := range ext.All() {
		m := p.Meta()
		if m.ArgHint != "" {
			fmt.Fprintf(out, "[smoke]   探针 %s [%s] %s（入参: %s）\n", m.Name, m.Kind.String(), m.Description, m.ArgHint)
		} else {
			fmt.Fprintf(out, "[smoke]   探针 %s [%s] %s\n", m.Name, m.Kind.String(), m.Description)
		}
	}
	fmt.Fprintf(out, "[smoke] server   -> %s\n", clip(ext.Dispatch("server", nil).JSON()))
	fmt.Fprintf(out, "[smoke] tools    -> %s\n", clip(ext.Dispatch("tools", nil).JSON()))
	fmt.Fprintf(out, "[smoke] sessions -> %s\n", clip(ext.Dispatch("sessions", nil).JSON()))
	fmt.Fprintf(out, "[smoke] echo     -> %s\n", clip(ext.Dispatch("echo", nil).JSON()))
	fmt.Fprintf(out, "[smoke] 未知探针  -> %s\n", clip(ext.Dispatch("no-such-probe", nil).JSON()))
	ext.Stop()
	fmt.Fprintln(out, "[smoke] OK")
}

// clip 截断过长输出（用于冒烟日志可读性）。对应 Java DebugFactory.clip。
func clip(s string) string {
	if len(s) <= 200 {
		return s
	}
	return s[:200] + "…"
}
