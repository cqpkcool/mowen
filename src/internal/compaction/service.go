package compaction

import (
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// ContextBuilder 「压一遍历史」这一步的出口：*Service 是生产实现，测试可注入桩。
//
// 为什么单列一个接口：判据、回滚、审计、计数这些是本包的职责，必须由真实实现跑；而「压完剩下什么」
// 取决于模型吐回的摘要，测试无法真调模型。把可注入点精确放在这一条缝上，桩就能只替这一步，
// 而不是把整个压缩流程一起换掉（换掉的话测的就不再是线上那份判据了）。
type ContextBuilder interface {
	BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error)
}

// Service 压缩能力的**实现类门面**：一次 BuildContext = 「压缩引擎 + 轻量归一化」，
// 一次 CompactPass = 「判据 + 执行 + 回滚 + 记账 + 审计」（见 pass.go）。
//
// 刻意与 buildmessage.OptimizedBuilder 分家：那个是「组装底座」（把消息拼成 ChatRequest，每轮都跑，
// 必须轻），这里是「压缩」（重、只在安全边界上跑）。两者混在一个 builder 里时，画布节点想单独压一份
// 数据就得连组装一起调，判据与副作用也无处落脚——本包存在的理由就是把这条缝显式画出来。
//
// 构造走工厂 New(opts...)（见 factory.go），不要手写结构体字面量。
type Service struct {
	engine Compactor
}

var _ ContextBuilder = (*Service)(nil)

// BuildContext 对持久历史做「压缩 + 归一化」，返回送入对话循环的消息列表（不含系统提示）。
//
// 系统提示在 BuildRequest 时由会话级缓存注入，因此这里返回的消息列表可直接进对话循环。
func (s *Service) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	eng := s.compactor()
	// 压缩前先拷一份：内置引擎的 Compact 第一步就会重建切片，但 WithEngine 换进去的实现没有这条约定，
	// 就地改写调用方历史是最容易犯的错（那条历史还要继续用于落库与压缩前评估）。
	// 这条守卫在包内无法用变异测试证红，别再为它补「看起来能挂住它」的用例。
	hist := append([]model.ChatMessage(nil), req.History...)
	compacted, compRpt := eng.Compact(hist, req)
	// 轻量归一化（工具对修复 + 合并 user + 多模态降级）
	normalized, orphan := buildmessage.Normalize(compacted, req.UserText, req.Model.SupportsImages)
	return normalized, mergeReports(compRpt, orphan), nil
}

// compactor 本次压缩真正用的引擎：WithEngine 换进去的替身优先，否则内置引擎。
//
// 阶梯第 3 级要对它做能力探测（middleDropper），所以取引擎这件事必须有一个出口——
// 两处各自 `s.engine` 兜底一份，就会有一处忘了兜底。
func (s *Service) compactor() Compactor {
	if s != nil && s.engine != nil {
		return s.engine
	}
	return NewDefaultCompactor()
}

var _ middleDropper = (*Service)(nil)

// dropMid 阶梯第 3 级那一步的出口：门面把它转给引擎，测试桩不需要实现。
//
// 为什么第 3 级要经过这里而不是让阶梯直接调引擎：见 ladder.go 的 middleDropper——被注入的
// 「压完剩下什么」必须同时覆盖第 3、4 两级，否则用例会变成「第 4 级是桩、第 3 级跑真算法」。
// 引擎不提供这种动作（WithEngine 换进去的替身）时原样退回：本级判为白跑，阶梯继续往上走。
func (s *Service) dropMid(history []model.ChatMessage, req buildmessage.Request, r *buildmessage.Report) ([]model.ChatMessage, *buildmessage.Report) {
	d, ok := s.compactor().(middleDropper)
	if !ok {
		if r == nil {
			r = &buildmessage.Report{}
		}
		r.Kept = len(history)
		return history, r
	}
	return d.dropMid(history, req, r)
}

// mergeReports 合并压缩诊断与归一化诊断。
func mergeReports(comp *buildmessage.Report, orphan int) *buildmessage.Report {
	if comp == nil {
		comp = &buildmessage.Report{}
	}
	comp.OrphanToolPairsFixed = orphan
	comp.Truncated = comp.Truncated || comp.Dropped > 0 || comp.Compacted > 0 ||
		comp.ToolResultsShrunk > 0 || comp.ToolResultsDeduped > 0
	return comp
}
