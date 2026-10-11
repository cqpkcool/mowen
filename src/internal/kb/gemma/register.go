package gemma

import "github.com/mowen/mowen-go/src/internal/kb"

// 把实现类登记进工厂。
//
// 为什么登记的是构造函数而不是实例（与 kb/qdrant 那侧同一个理由）：
// 构造一份引擎在 cgo 下要读 174MB 权重、32MB 词表，而工厂在选型阶段只想知道「有没有」。
// 如果这里交出去的是已经建好的引擎，import 这个包 = 立刻加载模型。
//
// 为什么是 init() 而不是让调用方显式调一次 Register：注册表的意义就是
// 「把包 import 进来 = 这个实现可用」，装配点（cmd/server）少 import 一行的后果是
// 工厂报「没有嵌入引擎被编译进来」，而那句话看起来像功能没做。

func init() { kb.RegisterEmbedder(New) }
