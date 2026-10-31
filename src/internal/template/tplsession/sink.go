package tplsession

// sink.go：把 Session 包成 tplimport 那一侧要的 SessionSink（2026-10-27 加会话档案）。
//
// 为什么适配器住在这里而不是 handler 里：接口与 Turn/Usage 那几枚类型都定义在**生产者**那一侧
// （tplimport/sink.go，因为它才知道每一轮交了什么），而「怎么把它们变成盘上的 JSON」是本包的事。
// 放 handler 就等于把存储形状漏到 HTTP 层，handler 只该接一行 Sink(sess)。
//
// 依赖方向因此是 tplsession → tplimport（只用类型，不调它的循环）。反方向一行都不许写：
// tplimport 口径 3 说死「本包一个字节都不落盘」，一旦它 import 回本包，那条口径就名存实亡。

import "github.com/mowen/mowen-go/src/internal/template/tplimport"

// sink 适配器：一层薄薄的字段搬运，没有自己的状态。
type sink struct {
	// s 真正的写入器；nil 安全全在 Session 那侧（见 session.go 文件头），所以这里不判。
	s *Session
}

// Sink 把会话写入器包成 tplimport 要的档案出口。
//
// sess 为 nil 时必须返回**nil 接口**而不是 &sink{nil}：tplimport 里那几处上报判的是
// `sink != nil`（接口等于 nil），递进来一个非 nil 接口包着 nil 指针，判空就整片失效——
// 而本包这些方法虽然各自 nil 安全，那条「档案到底接上没有」在盘上就又看不出来了
// （这正是 tplimport/sink.go 文件头拒绝做 no-op sink 的理由）。
func Sink(sess *Session) tplimport.SessionSink {
	if sess == nil {
		return nil
	}
	return &sink{s: sess}
}

// Turn 一轮往来 ⇒ 档案里的一条 Round。
//
// 逐字段搬而不是把 Turn 内嵌进 Record：Record 是给人读的那份 JSON，它的形状由本包定，
// 不该跟着 tplimport 的一次重构一起漂。
func (k *sink) Turn(t tplimport.Turn) {
	k.s.AppendRound(Round{
		Index: t.Index,
		Phase: t.Phase,
		Role:  t.Role,
		Name:  t.Name,
		Text:  t.Text,
		Usage: Usage{Prompt: t.Usage.Prompt, Completion: t.Usage.Completion, Total: t.Usage.Total},
	})
}

// Artifact 一枚中间产物 ⇒ 会话目录里的一个文件加档案里的一行指针。
//
// 写不下去只当没记下：档案是现场，不是这条循环的依赖——为一枚页面图落不了盘而把用户那份
// 文档报死，比少一枚产物糟得多（同一口径见 Session 各方法里那句 `_ = err`）。
func (k *sink) Artifact(kind, name string, data []byte) {
	_, _ = k.s.WriteArtifact(kind, name, data)
}
