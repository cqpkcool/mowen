package styleedit

// 工厂：把实现类装成接口，调用方不再自己抄构造形状。
//
// 为什么现在就要有这一层，哪怕只有一条实现：wordproc 那一层的回退清单（factory.Engines）
// 就是靠同样的形状活着的。加一条外部兜底（例如拿命令行转换器改样式表）只改这一个文件，
// 装配与判据跟着走，不需要在调用方补 if——而「在调用方补 if」正是这类分叉唯一的出处。

import "sync"

// New 构造一台样式表编辑器。实现无状态，返回的新实例之间不共享任何东西。
func New() Editor { return &docxStyles{} }

var (
	defaultOnce   sync.Once
	defaultEditor Editor
)

// Default 进程级那一个编辑器。
//
// 用一次性的构造而不是每次 New：无状态时两种写法等价，但反复装配会让
// 「同一份文件两次操作走了不同实现」这类问题多一个无从排除的变量。
func Default() Editor {
	defaultOnce.Do(func() { defaultEditor = New() })
	return defaultEditor
}
