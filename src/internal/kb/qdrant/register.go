// Package qdrant 是 kb.VectorStore 的实现类：Qdrant 的 REST 客户端（标准库，无第三方 SDK）。
//
// 只走 REST 的理由：Qdrant 的 gRPC 面要引 grpc + protobuf 两坨依赖，而这里的调用面只有五个端点、
// 全机一个集合、单用户本机部署——REST 的开销（一次 JSON 编解码）在这个量级上看不见。
// 少两个直接依赖对「桌面单文件交付」这条线是实打实的收益。
//
// 依赖方向与本仓库其余实现类一致：qdrant → kb（核心层），由 init() 把构造器注册进工厂，
// 核心层不 import 本包。装配点 import 本包一次即让工厂有能力选出它。
package qdrant

import (
	"github.com/mowen/mowen-go/src/internal/kb"
)

// init 把构造器注册进知识库工厂（先注册者优先，本包是目前唯一的 VectorStore 实现）。
//
// 注册的是构造器而不是实例：Available() 会发一次 /readyz 网络请求，
// 在 init 期做它等于「没配知识库的机器也在启动时联网试一次」，还会拖慢启动。
func init() {
	kb.RegisterStore(New)
}
