package nodes

import "fmt"

// NodeExecutor 单个画布节点的执行器接口。
// 每个节点类型对应一个独立实现类；工厂按 node.Type 创建实例。
// Execute 返回：output（节点输出给下游的文本）、finish、err。
// finish 三态："passed" 继续路由 / "error" 中断整轮按失败收尾 / "stopped" 护栏或取消触发的
// 正常终止（run 记 aborted 而非 error）；终态经 NodeContext.MarkError/MarkStopped 同时写入
// NodeRun 的 Status/ErrorMsg。内置实现均以 finish 表达失败、err 恒为 nil，引擎对违约的
// 非 nil err 有兜底（见 Engine.executeNode）。
type NodeExecutor interface {
	Type() string
	Execute(ctx *NodeContext) (output string, finish string, err error)
}

// Factory 按节点类型创建执行器。
type Factory struct {
	registry map[string]NodeExecutor
}

// NewFactory 构造执行器工厂，注册全部内置节点实现。
func NewFactory() *Factory {
	f := &Factory{registry: make(map[string]NodeExecutor)}
	f.register(&StartExecutor{})
	f.register(&ModelExecutor{})
	f.register(&ToolsExecutor{})
	f.register(&JudgeExecutor{})
	f.register(&ValidateExecutor{})
	f.register(&BranchExecutor{})
	f.register(&IntentExecutor{})
	f.register(&PlanExecutor{})
	f.register(&SummarizeExecutor{})
	f.register(&CompressExecutor{})
	f.register(&ReplExecutor{})
	f.register(&E2EExecutor{})
	f.register(&KnowledgeExecutor{})
	f.register(&WordTemplateExecutor{})
	f.register(&ModelConstraintExecutor{})
	f.register(&TemplateRenderExecutor{})
	f.register(&EndExecutor{})
	return f
}

func (f *Factory) register(e NodeExecutor) {
	f.registry[e.Type()] = e
}

// Get 取某类型的执行器；未注册返回错误。
func (f *Factory) Get(nodeType string) (NodeExecutor, error) {
	if e, ok := f.registry[nodeType]; ok {
		return e, nil
	}
	return nil, fmt.Errorf("未知节点类型: %s", nodeType)
}

// Types 返回已注册节点类型列表。
func (f *Factory) Types() []string {
	out := make([]string, 0, len(f.registry))
	for k := range f.registry {
		out = append(out, k)
	}
	return out
}
