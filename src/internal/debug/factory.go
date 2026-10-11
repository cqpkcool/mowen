package debug

import (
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
	mcp spi.StatusProvider,
	skills spi.StatusProvider) spi.DebugSource {
	return impl.NewWorkerDebugSource(config, tools, workers, sessions, mcp, skills)
}

// Create 按数据源装配探针扩展（不启动）。对应 Java DebugFactory.create(source)。
func Create(source spi.DebugSource) spi.DebugExtension {
	return impl.Create(source, true)
}


// Start 一步装配 + 启动；失败降级为「空探针集」而非抛异常（调试能力缺失不应阻断服务启动）。
// 对应 Java DebugFactory.start。
func Start(config config.ConfigService,
	tools toolservices.ToolRegistry,
	workers services.IWorkersDao,
	sessions services.IWorkerSessionDao,
	mcp spi.StatusProvider,
	skills spi.StatusProvider) spi.DebugExtension {
	ext := Create(Source(config, tools, workers, sessions, mcp, skills))
	if err := ext.Start(); err != nil {
		// 探针注册失败不阻断启动：沿用 Java 的 try/catch 吞掉 Throwable 的语义。
	}
	return ext
}


// clip 截断过长输出（用于冒烟日志可读性）。对应 Java DebugFactory.clip。
func clip(s string) string {
	if len(s) <= 200 {
		return s
	}
	return s[:200] + "…"
}
