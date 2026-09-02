package buildmessage

// BuilderFactory 工厂类：按策略创建 MessageBuilder。
//
// 代码规范要求的「工厂类」：隐藏具体实现（OptimizedBuilder）与压缩引擎（Compactor）的构造细节，
// 调用方只通过工厂拿到接口，便于后续替换为其他实现或注入定制压缩引擎。
type BuilderFactory struct {
	compactor      Compactor
	tokenEstimator func(string) int
	compactorSet   bool
}

// Option 工厂配置项。
type Option func(*BuilderFactory)

// WithCompactor 指定压缩引擎（默认 NewDefaultCompactor）。
func WithCompactor(c Compactor) Option {
	return func(f *BuilderFactory) { f.compactor = c; f.compactorSet = true }
}

// WithTokenEstimator 指定 token 估算器（默认 len/4 启发式），仅当未同时指定 Compactor 时生效。
// 若调用方已用 WithCompactor 注入自定义引擎，则 token 估算器随该引擎自身的构造参数走。
func WithTokenEstimator(est func(string) int) Option {
	return func(f *BuilderFactory) { f.tokenEstimator = est }
}

// NewBuilder 按选项构造 MessageBuilder。
func NewBuilder(opts ...Option) MessageBuilder {
	f := &BuilderFactory{tokenEstimator: nil}
	for _, o := range opts {
		o(f)
	}
	if !f.compactorSet {
		f.compactor = NewDefaultCompactor(f.tokenEstimator)
	}
	return NewOptimizedBuilder(f.compactor)
}

// Default 默认 builder：默认压缩引擎 + 会话级系统提示缓存。
func Default() MessageBuilder {
	return NewBuilder()
}
