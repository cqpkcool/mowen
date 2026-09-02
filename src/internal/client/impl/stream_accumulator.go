package impl

import (
	"errors"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// streamAccumulator 把 SSE 分片累积成一个完整 ChatResponse。
//
// 按 index 累积工具调用（LinkedHashMap 语义 —— 用 callOrder 保序 + calls 映射）。
type streamAccumulator struct {
	listener  spi.StreamListener
	content   strings.Builder
	reasoning strings.Builder
	calls     map[int]*model.ToolCall
	callOrder []int
	finish    string
	usage     jsonx.Object
	// err 记录服务端在流式分片里返回的错误（{"error":{...}}）。
	// 【背景】早期实现在此处直接 panic()，而 readSSE → postJson → ChatStream → withRetry
	// 链路全程无 recover，恐慌一路冒到 chat_session_manager 才被兜住 —— 本可重试的服务端错误
	// 会直接把整轮对话打成 ERROR。改为记录后由 readSSE 以普通 error 返回。
	err error
}

func newStreamAccumulator(listener spi.StreamListener) *streamAccumulator {
	return &streamAccumulator{
		listener: listener,
		calls:    map[int]*model.ToolCall{},
	}
}

// takeErr 取出并清空累积的服务端错误（供 readSSE 在返回前检查）。
func (a *streamAccumulator) takeErr() error {
	e := a.err
	a.err = nil
	return e
}

func (a *streamAccumulator) reset() {
	a.err = nil
	a.content.Reset()
	a.reasoning.Reset()
	a.calls = map[int]*model.ToolCall{}
	a.callOrder = nil
	a.finish = ""
	a.usage = nil
}

func (a *streamAccumulator) cancelled() bool {
	return a.listener.Cancelled()
}

// accept 累积一个 SSE 分片；返回该分片是否携带「真实内容」（文本 / 推理 / 工具调用 delta）。
//
// 仅真实内容会刷新流式空闲计时（内容感知超时），以下分片返回 false、不计入活跃：
//   - keepalive 心跳 / 空 data 行 / 纯 role 分片（如 {"role":"assistant"}）
//   - 仅携带 usage 的统计分片
//   - 只有 finish_reason 而无内容的收尾分片
//
// 这是为了对齐 grok-build 的 last_content_chunk_at 内容感知 idle 超时：
// 模型若只发心跳注释而不吐 token，旧「每行重置 deadline」逻辑会永不超时（假活），
// 改为「只有真实内容才重置」后，超过 idle 无内容即判定超时。
func (a *streamAccumulator) accept(chunk jsonx.Object) bool {
	if chunk == nil {
		return false
	}
	// 已出错则不再累积后续分片，等 readSSE 统一返回
	if a.err != nil {
		return false
	}
	if eo := chunk.Obj("error"); eo != nil {
		msg := eo.Str("message")
		if msg == "" {
			msg = eo.JSON()
		}
		if msg == "" {
			msg = "未知错误"
		}
		a.err = errors.New("模型返回错误：" + msg)
		return false
	}
	if chunk.Obj("usage") != nil {
		a.usage = chunk.Obj("usage")
	}
	choices := chunk.Arr("choices")
	if len(choices) == 0 {
		return false
	}
	c0 := choices.Obj(0)
	fr := c0.Str("finish_reason")
	if fr != "" {
		a.finish = fr
	}
	delta := c0.Obj("delta")
	if delta == nil {
		delta = c0.Obj("message")
	}
	if delta == nil {
		return false
	}
	hasContent := false
	think := firstNonBlank(delta.Str("reasoning_content"), delta.Str("reasoning"))
	if think != "" {
		a.reasoning.WriteString(think)
		a.listener.OnReasoning(think)
		hasContent = true
	}
	text := delta.Str("content")
	if text != "" {
		a.content.WriteString(text)
		a.listener.OnContent(text)
		hasContent = true
	}
	tcs := delta.Arr("tool_calls")
	if tcs != nil && tcs.Size() > 0 {
		a.mergeToolCalls(tcs)
		hasContent = true
	}
	return hasContent
}

// mergeToolCalls 按 index 累积：id / name 取首个非空，arguments 逐片追加。
func (a *streamAccumulator) mergeToolCalls(tcs jsonx.Array) {
	for i := 0; i < tcs.Size(); i++ {
		o := tcs.Obj(i)
		if o == nil {
			continue
		}
		key := i
		if o.Has("index") {
			key = o.Int("index")
		}
		cur, ok := a.calls[key]
		if !ok {
			cur = &model.ToolCall{}
			a.calls[key] = cur
			a.callOrder = append(a.callOrder, key)
		}
		if id := o.Str("id"); id != "" {
			cur.ID = id
		}
		if typ := o.Str("type"); typ != "" {
			cur.Type = typ
		}
		fn := o.Obj("function")
		if fn != nil {
			if name := fn.Str("name"); name != "" {
				cur.Name = name
			}
			if args := fn.Get("arguments"); args != nil {
				s := jsonx.ToString(args)
				if s != "" {
					cur.Arguments = nz(cur.Arguments) + s
				}
			}
		}
		a.listener.OnToolCallDelta(key, *cur)
	}
}

func (a *streamAccumulator) toResponse() *model.ChatResponse {
	r := &model.ChatResponse{}
	r.Content = a.content.String()
	r.Reasoning = a.reasoning.String()
	r.FinishReason = a.finish
	for _, key := range a.callOrder {
		c := a.calls[key]
		if c.ID == "" {
			c.ID = "call_" + itoa(key)
		}
		if c.Name != "" {
			r.ToolCalls = append(r.ToolCalls, *c)
		}
	}
	applyUsage(r, a.usage)
	return r
}

// itoa 整数转字符串（避免与标准库命名冲突）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}
