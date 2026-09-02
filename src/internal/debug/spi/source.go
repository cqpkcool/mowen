// Package spi 对应 Java com.mowen.chatroom.debug.spi：调试扩展 / 探针 / 数据源契约。
package spi

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// StatusProvider 外部注册表（MCP / Skill）的可选状态契约。
//
// 对应 Java WorkerDebugSource 持有的 McpRegistry / SkillRegistry —— 它们各自有 status() 方法。
// Go 侧这两类注册表尚未翻译，故此处以最小接口解耦：只要类型拥有 Status() jsonx.Object 方法，
// 即可由 Go 的结构化类型系统自动满足（无需显式声明实现），待 mcp / skill 模块落地后直接传入即可。
type StatusProvider interface {
	Status() jsonx.Object
}

// DebugSource 调试模块的数据源契约：把「探针要看什么」与「本服务怎么拿到」解耦。
// 对应 Java com.mowen.chatroom.debug.spi.DebugSource。
//
// 实现须保证只读且不抛异常：调试探针在异常现场被调用，自身不能再制造故障。
type DebugSource interface {
	// Health 服务健康快照：进程运行时长、监听参数、运行期路径、各扩展计数。
	Health() jsonx.Object
	// Tools 全部已注册工具（含 mcp / skill 桥接进来的）。
	Tools() []services.Tool
	// Sessions 活跃会话快照数组，每项至少含 id / workerId / mode / messageCount。
	Sessions() jsonx.Array
	// DebugDir 连续调试落盘目录 <rootDir>/debug；未配置或不可用时返回 ""。
	// 对应 Java 默认的 Path debugDir()。
	DebugDir() string
	// SamplingLogs LLM 采样日志快照（取自 sampling 表）；sessionId 为空或接口未支持时返回空数组。
	SamplingLogs(sessionID string, limit int) jsonx.Array
}
