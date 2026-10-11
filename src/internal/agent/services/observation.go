package services

// ToolObservationReader 可选能力：底层会话能把「最近一次 ToolStep 真正回喂给模型的工具观察原文」读出来。
//
// 与 ContextCompactor 同样的取舍——刻意不塞进 LoopSession，那会逼所有测试桩都实现一遍它；
// 画布 [执行工具] 节点用类型断言做能力探测，探测不到就回落到旧口径（透传上游输出）。
// 声明放在本包而不是 loop/nodes，是为了让「提供方（agent/impl）」与「探测方（loop/nodes）」
// 共用一份签名，不会各写一份而漂移。
//
// 为什么需要这份读口：工具结果只进会话历史（模型下一轮看得到），节点之间的数据通道 lastOutput
// 却从不被 [执行工具] 写回——于是挂在工具下游的 [观察摘要] 永远只拿到模型那句「我先把文件写下来」，
// 短到够不上压缩阈值，节点空转。
type ToolObservationReader interface {
	// LastToolObservations 返回最近一次 ToolStep 追加给模型的观察，即那几条 role=tool 消息的正文：
	// 多条以空行分隔，每条以「[工具名]」起头。口径与模型收到的完全一致（已按工具语义截断）。
	// 本轮没有工具执行（或上次执行已被本次覆盖前的空档）时返回空串。
	LastToolObservations() string
}
