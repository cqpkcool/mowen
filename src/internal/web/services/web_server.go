package services

// WebServer web 层契约：HTTP 服务生命周期。实现细节（net/http 服务 / 路由表）锁在 web/impl。
// 对应 Java com.mowen.chatroom.web.services.WebServer。
type WebServer interface {
	Start() error
	Stop()
	Port() int
	BaseURL() string
}
