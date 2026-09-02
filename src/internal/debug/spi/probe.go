package spi

import (
	"github.com/mowen/mowen-go/src/internal/debug/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// DebugProbe 单个调试能力（探针）。每个探针对应 grok-build 的 x.ai/debug/<method> 子处理，
// 由 DebugExtension 按名称路由分发。对应 Java com.mowen.chatroom.debug.spi.DebugProbe。
//
// Go 接口无法表达 Java 的 default 方法，故 name/description/kind/argHint/meta 全部由实现方提供；
// impl.baseProbe 以嵌入方式提供与 Java 默认方法等价的默认实现，各探针嵌入即可，仅补 Run。
type DebugProbe interface {
	// Name 探针名称（即方法名，如 server / sessions / tools / echo / arm）。
	Name() string
	// Description 人类可读说明。
	Description() string
	// Kind 探针类型：DIAGNOSTIC（只读诊断）或 ACTION（会变更状态 / 注入合成事件）。
	Kind() model.Kind
	// ArgHint 入参说明（JSON 结构提示），用于前端展示。
	ArgHint() string
	// Meta 元信息（描述 / 类型 / 入参提示的组合，便于列表展示）。
	Meta() model.DebugProbeMeta
	// Run 执行探针；args 可能为 nil / 空对象。error 用于承载「探针自身抛异常」的情形
	// （对齐 Java run() throws Exception），由分发器兜底成失败 JSON。
	Run(args jsonx.Object) (model.DebugResult, error)
}
