package kb

// 工厂类：按注册表选型，挑不到可用的就落到本包的降级实现。
//
// 与 engine 那套工厂的两点不同，都是被这块的现实逼出来的：
//  1. 逐个问 Available() 并把「为什么不行」攒起来，降级时一次性报全（engine 的候选只有一两个本地模型，
//     这里还多了「Qdrant 没起」这一类外部进程状态，光说「不可用」用户无法自救）。
//  2. 向量库的构造本身可能返回 error（集合名非法、地址解析失败），这类错误也算进候选原因，
//     而不是往上抛——因为调用方（画布节点）要的是「输出里那句话」，不是一个 500。

// NewEmbedder 选出第一个可用的嵌入引擎；全不可用时返回 DisabledEmbedder（永不返回 nil）。
func NewEmbedder(c Config) Embedder {
	ctors := registeredEmbedders()
	reasons := make([]string, 0, len(ctors))
	for _, ctor := range ctors {
		e := ctor(c)
		if e == nil {
			continue
		}
		if ok, why := e.Available(); ok {
			return e
		} else {
			reasons = append(reasons, e.Name()+": "+why)
		}
	}
	return DisabledEmbedder{Reason: joinReasons("嵌入引擎", reasons)}
}

// NewStore 选出第一个构造成功的向量库；一个都构造不出来时返回 UnavailableStore（永不返回 nil）。
//
// 2026-10-11 真机踩坑后改了两条纪律：
//  1. **可用性不再在装配时裁决**。旧逻辑逐个问 Available()、把「暂时连不上」的候选也扔掉——
//     而 Qdrant 没起正是最常见的那一档。Store 又被 Service 按地址缓存，于是开机那一瞬间的
//     「端口上没有人在听」被烤成永久降级桩：面板「库信息」现问答运行中，读块/检索/写入却
//     永远被桩拦死，重启面板、切页签都救不回来。现在只要构造成功就返回真实现，
//     可用与否由 Store.Available() 在每次使用前现问（qdrant 实现已改成现问 /readyz）。
//  2. 构造失败（地址解析不成、集合名非法）仍是降级理由：那是配置坏，不会自己好起来，
//     一次性报全的旧纪律照旧。
//
// 地址留空按「整个知识库域关闭」处理，直接短路，不发探测请求——
// 否则每次启动都会对着空 URL 做一次 HTTP 尝试，日志里留下一条谁也看不懂的连接错误。
func NewStore(c Config) VectorStore {
	if c.QdrantBaseURL == "" {
		return UnavailableStore{Reason: "未配置知识库向量库地址（ai.kb.qdrantBaseUrl 为空），知识库功能已关闭"}
	}
	ctors := registeredStores()
	reasons := make([]string, 0, len(ctors))
	for _, ctor := range ctors {
		s, err := ctor(c)
		if err != nil {
			reasons = append(reasons, err.Error())
			continue
		}
		if s == nil {
			continue
		}
		return s
	}
	return UnavailableStore{Reason: joinReasons("向量库", reasons)}
}
