package buildmessage


// NewBuilder 构造组装底座。
func NewBuilder() MessageBuilder { return NewOptimizedBuilder() }

// Default 默认 builder：会话级系统提示缓存。
func Default() MessageBuilder { return NewBuilder() }
