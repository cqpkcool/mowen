package model

import "github.com/mowen/mowen-go/src/internal/jsonx"

// 角色常量（对齐 Java ChatMessage 的 SYSTEM/USER/ASSISTANT/TOOL/NOTICE）。
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
	// RoleNotice 系统提示 / 异常结束信息：展示给用户并记入 chat_events，但不进入模型上下文。
	RoleNotice = "notice"
	// RoleError 异常终止信息（模型调用失败 / 上下文准备失败等）：渲染为红色 error 气泡，
	// 与 RoleNotice 一样仅展示、不进模型上下文；区别在于落库后会被前端以 .tmsg.error 红色样式呈现。
	RoleError = "error"
)

// ChatMessage 模型层值对象：一条对话消息（system / user / assistant / tool / notice）。
type ChatMessage struct {
	Role        string
	Content     string
	Images      []ImageRef
	Attachments []jsonx.Object // 随用户消息上传的通用文件附件（文本类含 content，参照 grok-build <file_contents>）
	Name        string
	ToolCallID  string
	ToolCalls   []ToolCall
	// Reasoning 原生推理思维链。DeepSeek thinking 模式下，若该 assistant 消息触发过工具调用，
	// 必须把本字段原样回传，否则接口报 reasoning_content in the thinking mode must be passed back。
	Reasoning string
	CreatedAt int64
}

// NewChatMessage 构造。
func NewChatMessage(role, content string) ChatMessage {
	return ChatMessage{Role: role, Content: deNil(content)}
}

// System / User / Assistant / Tool 构造器。
func SystemMessage(content string) ChatMessage { return NewChatMessage(RoleSystem, content) }
func UserMessage(content string) ChatMessage   { return NewChatMessage(RoleUser, content) }

// AssistantMessage 构造 assistant 消息（可携带工具调用）。
func AssistantMessage(content string, calls []ToolCall) ChatMessage {
	m := NewChatMessage(RoleAssistant, content)
	if calls != nil {
		m.ToolCalls = append([]ToolCall(nil), calls...)
	}
	return m
}

// ToolMessage 构造 tool 结果消息。
func ToolMessage(toolCallID, name, content string) ChatMessage {
	m := NewChatMessage(RoleTool, content)
	m.ToolCallID = toolCallID
	m.Name = name
	return m
}

func deNil(s string) string {
	if s == "" {
		return ""
	}
	return s
}

// HasToolCalls 是否携带工具调用。
func (m ChatMessage) HasToolCalls() bool {
	return len(m.ToolCalls) > 0
}

// ToAPI 转为 OpenAI 请求体中的消息对象。
func (m ChatMessage) ToAPI(thinking bool) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("role", m.Role)
	if m.Role == RoleTool {
		o.Put("tool_call_id", m.ToolCallID)
		if m.Name != "" {
			o.Put("name", m.Name)
		}
		o.Put("content", m.Content)
		return o
	}
	o.Put("content", m.visionContent())
	if len(m.ToolCalls) > 0 {
		arr := jsonx.NewArray()
		for _, c := range m.ToolCalls {
			arr.Add(c.ToJSON())
		}
		o.Put("tool_calls", arr)
	}
	if m.Name != "" && m.Role != RoleAssistant {
		o.Put("name", m.Name)
	}
	if thinking && m.Role == RoleAssistant && m.Reasoning != "" {
		o.Put("reasoning_content", m.Reasoning)
	}
	return o
}

// ToAPIForRequest 同 ToAPI，按需附带 reasoning_content（仅在 thinking 模式的 assistant 消息）。
func (m ChatMessage) ToAPIForRequest(thinking bool) jsonx.Object {
	return m.ToAPI(thinking)
}

// FileDataKey 附件对象上临时存放 base64 文件数据的键。
//
// 与 ImageRef.DataURL 同一条纪律：只在构造请求的那一瞬存在，绝不落库、绝不进展示 JSON——
// 一份 PDF 的 base64 能把 messages 表与 chat_events 撑大三倍，而它对用户没有任何意义。
const FileDataKey = "fileData"

// visionContent 用户消息带图片或文件时，构造 OpenAI 多模态 content 数组；否则返回纯文本字符串。
//
// 文件块与图片同一条路：模型自己读原文件，而不是我们这边先转一道文字再喂给它。
// 差别是压不压缩——正文折进 Content 会随历史一起被压缩器摘要掉（跑了几轮之后模型手上
// 就没素材了，只能凭记忆重写一份残缺的），而文件块是每次发请求时现挂上去的，不占历史文本。
func (m ChatMessage) visionContent() any {
	text := m.Content
	if m.Role != RoleUser {
		return text
	}
	if len(m.Images) == 0 && !m.hasFileBlock() {
		return text
	}
	parts := jsonx.NewArray()
	t := jsonx.NewObject()
	t.Put("type", "text")
	t.Put("text", text)
	parts.Add(t)
	for _, im := range m.Images {
		u := im.DataURL
		if u == "" {
			u = im.URL
		}
		if u == "" {
			continue
		}
		part := jsonx.NewObject()
		part.Put("type", "image_url")
		iu := jsonx.NewObject()
		iu.Put("url", u)
		part.Put("image_url", iu)
		parts.Add(part)
	}
	for _, at := range m.Attachments {
		if at == nil {
			continue
		}
		fd := at.Str(FileDataKey)
		if fd == "" {
			continue
		}
		name := at.Str("name")
		if name == "" {
			name = at.Str("url")
		}
		part := jsonx.NewObject()
		part.Put("type", "file")
		f := jsonx.NewObject()
		f.Put("filename", name)
		f.Put("file_data", fd)
		part.Put("file", f)
		parts.Add(part)
	}
	return parts
}

// hasFileBlock 是否已有附件备好了文件块数据。
func (m ChatMessage) hasFileBlock() bool {
	for _, at := range m.Attachments {
		if at != nil && at.Str(FileDataKey) != "" {
			return true
		}
	}
	return false
}

// ToJSON 前端展示 / 持久化用：content 始终为文本，图片以独立 images 列表携带（不含 base64 dataUrl）。
func (m ChatMessage) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("role", m.Role)
	o.Put("content", m.Content)
	if len(m.Images) > 0 {
		arr := jsonx.NewArray()
		for _, im := range m.Images {
			arr.Add(im.ToJSON())
		}
		o.Put("images", arr)
	}
	if len(m.Attachments) > 0 {
		arr := jsonx.NewArray()
		for _, att := range m.Attachments {
			// fileData 是发请求前现读盘填的 base64，只属于那一次请求：
			// 留在对象里会随这条消息落进 messages 表与 chat_events（一份 PDF 撑大三倍）。
			if att != nil && att.Str(FileDataKey) != "" {
				att = att.Copy() // Object 是 map，直接 Remove 会连请求里那一份一起抹掉
				att.Remove(FileDataKey)
			}
			arr.Add(att)
		}
		o.Put("attachments", arr)
	}
	if len(m.ToolCalls) > 0 {
		arr := jsonx.NewArray()
		for _, c := range m.ToolCalls {
			arr.Add(c.ToJSON())
		}
		o.Put("tool_calls", arr)
	}
	if m.Name != "" && m.Role != RoleAssistant {
		o.Put("name", m.Name)
	}
	if m.ToolCallID != "" {
		o.Put("toolCallId", m.ToolCallID)
	}
	if m.CreatedAt > 0 {
		o.Put("createdAt", m.CreatedAt)
	}
	if m.Role == RoleAssistant && m.Reasoning != "" {
		o.Put("reasoning_content", m.Reasoning)
	}
	return o
}
