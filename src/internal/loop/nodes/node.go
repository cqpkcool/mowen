package nodes

import (
	"fmt"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// NodeExecutor 单个画布节点的执行器接口。
// 每个节点类型对应一个独立实现类；工厂按 node.Type 创建实例。
// Execute 返回：output（节点输出给下游的文本）、finish（"passed" 继续 / "error" 中断整轮）、error（同 error 语义）。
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
	f.register(&E2EExecutor{})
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

// IsValidType 判断 type 是否合法。
func (f *Factory) IsValidType(nodeType string) bool {
	_, ok := f.registry[nodeType]
	return ok
}

// AllNodeTypes 返回全部支持的节点类型常量（供校验/前端枚举）。
func AllNodeTypes() []string {
	return []string{
		loopdao.LoopNodeStart,
		loopdao.LoopNodeModel,
		loopdao.LoopNodeTools,
		loopdao.LoopNodeJudge,
		loopdao.LoopNodeBranch,
		loopdao.LoopNodeValidate,
		loopdao.LoopNodeE2E,
		loopdao.LoopNodeEnd,
	}
}
