package compaction

// factory 工厂：按选项装配压缩门面 Service。
//
// 代码规范要求的「工厂类」：隐藏具体实现（Service）与压缩引擎（Compactor / DefaultCompactor）的
// 构造细节，调用方只通过 New 拿到门面，便于替换引擎或注入定制 token 估算器。
//
// 刻意不导出：包外唯一需要的构造入口是 New(opts...)。导出这个类型等于邀请调用方
// 攒一个 factory 再想办法塞进门面，而 New 已经把所有可换件摆在参数上。
type factory struct {
	engine         Compactor
	tokenEstimator func(string) int
	engineSet      bool
}

// Option 工厂配置项。
type Option func(*factory)

// WithEngine 指定压缩引擎（默认 NewDefaultCompactor）。
func WithEngine(c Compactor) Option {
	return func(f *factory) { f.engine = c; f.engineSet = true }
}

// WithTokenEstimator 指定 token 估算器（默认 buildmessage.EstimateTokens 的全项目唯一口径），
// 仅当未同时注入引擎时生效；若调用方已用 WithEngine 注入自定义引擎，估算器随该引擎自身的构造参数走。
func WithTokenEstimator(est func(string) int) Option {
	return func(f *factory) { f.tokenEstimator = est }
}

// New 按选项构造压缩门面。
func New(opts ...Option) *Service {
	f := &factory{}
	for _, o := range opts {
		o(f)
	}
	if !f.engineSet {
		f.engine = NewDefaultCompactor(f.tokenEstimator)
	}
	return &Service{engine: f.engine}
}
