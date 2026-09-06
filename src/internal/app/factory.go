package app

// NewServerApp 构造进程启动入口的默认实现。
//
// 作为工厂方法，向调用方（cmd/server/main.go）屏蔽构造细节：当前只返回内置的
// serverApp，未来若需注入可替换的依赖（如测试桩、多环境装配）可在此扩展，而调用方不变。
func NewServerApp() ServerApp {
	return &serverApp{}
}
