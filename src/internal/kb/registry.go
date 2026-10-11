package kb

import "sync"

// 工厂注册表：实现类包在自己的 init() 里注册构造器，核心层因此不需要 import 任何实现类
// （依赖方向是 实现类 → 核心层，与 src/internal/engine/registry.go 同一套形状）。
//
// 注册「构造器」而不是注册「实例」：EmbeddingGemma 2 的权重有 174MB，
// engine 那套 init 期直接 new 的写法在它身上等于每次启动都白读一遍盘——
// 这里把构造推迟到工厂真的选型时，且实现类内部还有一层懒加载。
var (
	mu         sync.RWMutex
	embedCtors []func(Config) Embedder
	storeCtors []func(Config) (VectorStore, error)
	localCtors []func(Config) Local
	sharedSvc  *Service
)

// RegisterEmbedder 供嵌入实现类在 init() 时注册（先注册者优先）。
func RegisterEmbedder(ctor func(Config) Embedder) {
	mu.Lock()
	defer mu.Unlock()
	embedCtors = append(embedCtors, ctor)
}

// RegisterStore 供向量库实现类在 init() 时注册（先注册者优先）。
func RegisterStore(ctor func(Config) (VectorStore, error)) {
	mu.Lock()
	defer mu.Unlock()
	storeCtors = append(storeCtors, ctor)
}

func registeredEmbedders() []func(Config) Embedder {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]func(Config) Embedder, len(embedCtors))
	copy(out, embedCtors)
	return out
}

func registeredStores() []func(Config) (VectorStore, error) {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]func(Config) (VectorStore, error), len(storeCtors))
	copy(out, storeCtors)
	return out
}

// SetShared 在装配点登记进程级服务，供不便直传依赖的调用方（画布节点）取用。
//
// 为什么留这个口子而不是让节点自己 new：知识库服务里持有 174MB 的模型会话与一条 HTTP 连接池，
// 每次节点执行都建一份的话，一轮画布就能把内存打满。进程级单例是这块的正确形状，
// 但它必须可注入——否则单测只能真起 Qdrant、真加载模型（见 ReplaceSharedForTest）。
func SetShared(s *Service) {
	mu.Lock()
	defer mu.Unlock()
	sharedSvc = s
}

// Shared 读取进程级服务；未装配返回 nil（调用方按「知识库未装配」处理，不许 panic）。
func Shared() *Service {
	mu.RLock()
	defer mu.RUnlock()
	return sharedSvc
}

// ReplaceSharedForTest 换掉进程级服务并返回还原函数。
// 测试注入替身走这一条，被测代码路径与生产完全一致（不是绕开 Service 另接一份桩）。
func ReplaceSharedForTest(s *Service) func() {
	mu.Lock()
	prev := sharedSvc
	sharedSvc = s
	mu.Unlock()
	return func() {
		mu.Lock()
		sharedSvc = prev
		mu.Unlock()
	}
}

// ReplaceCtorsForTest 临时替换实现类注册表（传 nil＝该侧没有候选），返回还原函数。
//
// 为什么核心层要导出这条而不是让跨包测试用 RegisterEmbedder：注册表是**先注册者优先**且只增不减，
// 别包（画布节点、HTTP handler）的测试一旦 append 一枚替身就再也摘不掉，会污染同二进制里
// 之后每一个按注册表选型的用例。传 nil 的那一侧会落到本包降级实现，那正是「环境没就位」的形状。
func ReplaceCtorsForTest(embed func(Config) Embedder, store func(Config) (VectorStore, error)) func() {
	mu.Lock()
	prevE, prevS := embedCtors, storeCtors
	if embed != nil {
		embedCtors = []func(Config) Embedder{embed}
	} else {
		embedCtors = nil
	}
	if store != nil {
		storeCtors = []func(Config) (VectorStore, error){store}
	} else {
		storeCtors = nil
	}
	mu.Unlock()
	return func() {
		mu.Lock()
		embedCtors, storeCtors = prevE, prevS
		mu.Unlock()
	}
}
