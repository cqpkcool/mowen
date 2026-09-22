package tool

import "testing"

// TestDefaultRegistryIncludesRecallContext 锁定「recall_context 真的进了内置注册表」。
//
// 这条断言存在的原因：工具没注册进 Create() 时，实现文件、单测、文案指引全都照样通过，
// 只有运行时模型看不到它——而占位符文案已经在告诉模型「用 recall_context 取回」。
// 那才是最糟的组合：模型照着指引调一个不存在的工具，每轮白费一次调用。
// 因此必须在**出厂注册表**这一层把它钉住（impl 包内的单测只测工具自身，测不到接线）。
func TestDefaultRegistryIncludesRecallContext(t *testing.T) {
	reg := Create(nil, nil, nil, nil)
	tool := reg.Get("recall_context")
	if tool == nil {
		t.Fatalf("内置注册表未注册 recall_context：占位符文案已指向该工具，缺失会让模型调用一个不存在的工具")
	}
	if !tool.ReadOnly() {
		t.Fatalf("recall_context 必须只读（重放不幂等的历史调用会改动工作区状态）")
	}
}
