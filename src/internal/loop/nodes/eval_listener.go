package nodes

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
)

// cancelOnlyListener 只把「用户已点停止」透传进一次性会话，事件一律丢弃。
//
// 换掉的是这些会话原先传的 agentsvc.NOOP —— NOOP 的 Cancelled() 写死 false，而 LoopSession 的
// 三处取消轮询（ModelStep 入口、重试循环、退避等待）全靠它判断要不要收手，于是「停止」对
// 判定 / 意图 / 规划 / 节点压缩这一类单次调用完全无效：点了停止，那一次 HTTP 仍要跑到 provider
// 返回或客户端超时为止。主会话（model / e2e 节点）用的是 publishListener，它能即时中断 ——
// 同一个「停止」按钮在两类节点上效力不同，这就是缺陷本身。
//
// 事件继续丢弃是刻意的：把 eval 会话的 delta 帧接到 SSE 总线上，等于让「模型给自己打分」的内部
// 流式输出出现在用户轨迹里，那是功能增删、不在修缺陷的授权范围内。
type cancelOnlyListener struct{ ch chan struct{} }

func (cancelOnlyListener) OnEvent(agentsvc.AgentEvent) {}

// Cancelled 读的是**运行级**取消通道。nil 通道（节点单测 / 探针路径没接停止）时 select 走
// default 恒为 false，即退化成原 NOOP 的行为，不会把测试桩里的调用打断。
func (l cancelOnlyListener) Cancelled() bool {
	select {
	case <-l.ch:
		return true
	default:
		return false
	}
}

// evalListener 给本节点自建的一次性会话配一个能看见停止信号的监听器。
//
// 每个自建 eval 会话的调用点都必须经它（见 eval_listener_fence_test.go 那条整类闸门）：
// 漏一处 = 那一类节点又回到「停止打不断」的状态，而面板上的「停止」按钮不会有任何提示。
func evalListener(ctx *NodeContext) agentsvc.AgentListener {
	if ctx == nil {
		return agentsvc.NOOP
	}
	return cancelOnlyListener{ch: ctx.CancelCh}
}
