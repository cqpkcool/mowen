package handler

import (
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// nodeRunObject 把一条 node_run 序列化成响应对象——**这是本包唯一的出口**。
//
// 为什么要收成一条漏斗：提交消息的来源标注必须每一次都补上，而「每一次」有两个消费端
// （会话时间线的节点树、画布的运行明细）。两处各写一份「ToJSON + 标注」，将来第三个消费端
// 只会抄第一处、漏掉标注，而漏掉的那一处面板上整列都是 unannotated。
// 这条承诺由 TestNodeRunToJSONHasSingleFunnel 静态取证。
func nodeRunObject(nr *loopdao.LoopNodeRun) jsonx.Object {
	if nr == nil {
		return nil
	}
	o := nr.ToJSON()
	annotateNodeRunSources(o)
	return o
}

// annotateNodeRunSources 给 node_run 快照里的提交消息补齐「来源标注」。
//
// 为什么在读取侧补、不在落库侧补：request_json 存的必须是「真发出去的那份请求体」，
// 往里塞一个展示用字段就不再等于请求；而且已经躺在库里的那些历史 node_run 总得有人看得懂。
// 判据本身不住在这里（见 buildmessage.MessageSource），这里只负责把它接到 JSON 快照上。
//
// 已有的 source 一律不动（空串按缺处理）：逐轮追踪那条链路在落库时就按位置判过（input / session /
// loop 三档需要「循环开始于第几条」这个只有运行时才知道的信息），本函数只补位置判不出、
// 靠角色 + 头部就能定案的那部分（系统提示词 / 记忆块 / 压缩块 / 工具结果）。
func annotateNodeRunSources(o jsonx.Object) {
	if o == nil {
		return
	}
	// 两种键名都来自实体序列化（loop/dao entities.go 同时 Put 了 camel 与 snake），
	// 前端两个消费方各读一种，故两种都要补。
	for _, key := range []string{"requestJson", "request_json"} {
		for _, m := range o.Obj(key).Arr("messages").Objects() {
			if m.Str("source") != "" {
				continue
			}
			s := buildmessage.MessageSource(model.ChatMessage{Role: m.Str("role"), Content: m.Str("content")})
			if s != "" {
				m.Put("source", s)
			}
		}
	}
}
