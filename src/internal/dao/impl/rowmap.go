package impl

import (
	"database/sql"

	"github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// scanRow 把一行扫描为列名→值的映射，便于兼容可能因迁移而缺失的列。
// 手动按列扫描，避免依赖高版本 Go 才有的 Rows.MapScan。
func scanRow(rows *sql.Rows) (map[string]any, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	n := len(cols)
	raw := make([]any, n)
	ptrs := make([]any, n)
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	if err = rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	m := make(map[string]any, n)
	for i, c := range cols {
		// 统一把 []byte 归约为 string（TEXT 列在部分驱动下以 []byte 返回）
		if b, ok := raw[i].([]byte); ok {
			m[c] = string(b)
		} else {
			m[c] = raw[i]
		}
	}
	return m, nil
}

// str 取字符串；缺列或 NULL 返回空串（对齐 Java RowMappers.safe）。
func str(m map[string]any, col string) string {
	v, ok := m[col]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return jsonx.ToString(v)
}

// intv 取 int；缺列或不可解析返回 0。
func intv(m map[string]any, col string) int {
	v, ok := m[col]
	if !ok || v == nil {
		return 0
	}
	n, ok := jsonx.TryInt(v)
	if !ok {
		return 0
	}
	return n
}

// int64v 取 int64；缺列或不可解析返回 0。
func int64v(m map[string]any, col string) int64 {
	v, ok := m[col]
	if !ok || v == nil {
		return 0
	}
	n, ok := jsonx.TryLong(v)
	if !ok {
		return 0
	}
	return n
}

// floatv 取 float64；缺列或不可解析返回 0。
func floatv(m map[string]any, col string) float64 {
	v, ok := m[col]
	if !ok || v == nil {
		return 0
	}
	f, ok := jsonx.TryFloat(v)
	if !ok {
		return 0
	}
	return f
}

// boolv 取布尔（0/1、true/false、yes/no）；缺列返回 false。
func boolv(m map[string]any, col string) bool {
	v, ok := m[col]
	if !ok || v == nil {
		return false
	}
	b, ok := jsonx.TryBool(v)
	if !ok {
		return false
	}
	return b
}

// mapWorker workers 行 → 实体。
func mapWorker(rows *sql.Rows) (*services.Worker, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	w := &services.Worker{}
	w.ID = str(m, "id")
	w.Name = str(m, "name")
	w.Role = str(m, "role")
	w.SystemPrompt = str(m, "system_prompt")
	w.ModelConfig = str(m, "model_config")
	w.ConfigDir = str(m, "config_dir")
	w.WorkingDir = str(m, "working_dir")
	w.Mode = str(m, "mode")
	w.MemoryConfig = str(m, "memory_config")
	w.DefaultSessionID = str(m, "default_session_id")
	cfg := str(m, "config")
	w.Config = cfg
	if w.Config == "" {
		w.Config = "{}"
	}
	w.UserMemory = str(m, "user_memory")
	w.ClientConfig = str(m, "client_config")
	w.CreatedAt = int64v(m, "created_at")
	w.UpdatedAt = int64v(m, "updated_at")
	return w, nil
}

// mapSession worker_sessions 行 → 实体。
func mapSession(rows *sql.Rows) (*services.WorkerSession, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	s := &services.WorkerSession{}
	s.ID = str(m, "id")
	s.WorkerID = str(m, "worker_id")
	s.Title = str(m, "title")
	s.Mode = str(m, "mode")
	s.Status = str(m, "status")
	s.MessageCount = intv(m, "message_count")
	s.CreatedAt = int64v(m, "created_at")
	s.UpdatedAt = int64v(m, "updated_at")
	return s, nil
}

// mapMessage messages 行 → 实体。
func mapMessage(rows *sql.Rows) (*services.MessageRow, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	msg := &services.MessageRow{}
	msg.ID = str(m, "id")
	msg.SessionID = str(m, "session_id")
	// task_id：messageCols 里 SELECT 了该列，但早期版本漏了映射，导致入库后读回的 TaskID 恒为空串，
	// 前端消息与任务的关联关系整体断裂（ToJSON 永不输出 taskId）。
	msg.TaskID = str(m, "task_id")
	msg.Role = str(m, "role")
	// source / source_name：与 task_id 同类的漏映射问题——messageCols 里 SELECT 了这两列，
	// 不映射的话「我发的 / 评审员 XXX 发的」在读回时全部丢失，需求 8.2 的角色区分形同虚设。
	msg.Source = str(m, "source")
	msg.SourceName = str(m, "source_name")
	msg.Content = str(m, "content")
	msg.Images = str(m, "images")
	msg.Attachments = str(m, "attachments")
	msg.ToolCalls = str(m, "tool_calls")
	msg.ToolCallID = str(m, "tool_call_id")
	msg.Name = str(m, "name")
	msg.Reasoning = str(m, "reasoning")
	msg.Trace = str(m, "trace")
	msg.Tokens = intv(m, "tokens")
	msg.InContext = boolv(m, "in_context")
	msg.Seq = intv(m, "seq")
	msg.CreatedAt = int64v(m, "created_at")
	return msg, nil
}

// mapChatLogRow chat_log 行 → 实体（含执行轨迹行字段：节点名 / 执行 guid / 父 guid / 状态）。
func mapChatLogRow(rows *sql.Rows) (*services.MessageRow, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	msg := &services.MessageRow{}
	msg.ID = str(m, "id")
	msg.SessionID = str(m, "session_id")
	msg.TaskID = str(m, "task_id")
	msg.Role = str(m, "role")
	msg.Content = str(m, "content")
	msg.Name = str(m, "name")
	msg.Guid = str(m, "guid")
	msg.ParentID = str(m, "parent_id")
	msg.Status = intv(m, "status")
	msg.Reasoning = str(m, "reasoning")
	msg.Seq = intv(m, "seq")
	msg.Round = intv(m, "round")
	msg.CreatedAt = int64v(m, "created_at")
	return msg, nil
}

// mapTodo todos 行 → 实体。
func mapTodo(rows *sql.Rows) (*services.TodoRow, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	t := &services.TodoRow{}
	t.ID = str(m, "id")
	t.SessionID = str(m, "session_id")
	t.Title = str(m, "title")
	t.Description = str(m, "description")
	t.Status = str(m, "status")
	t.ActiveForm = str(m, "active_form")
	t.Metadata = str(m, "metadata")
	if t.Metadata == "" {
		t.Metadata = "{}"
	}
	t.Seq = intv(m, "seq")
	t.CreatedAt = int64v(m, "created_at")
	t.UpdatedAt = int64v(m, "updated_at")
	return t, nil
}


// mapSampling sampling 行 → 实体。
func mapSampling(rows *sql.Rows) (*services.SamplingLog, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	s := &services.SamplingLog{}
	s.ID = str(m, "id")
	s.SessionID = str(m, "session_id")
	s.Seq = intv(m, "seq")
	s.CreatedAt = int64v(m, "created_at")
	s.Provider = str(m, "provider")
	s.Model = str(m, "model")
	s.BaseURL = str(m, "base_url")
	s.Kind = str(m, "kind")
	s.PromptTokens = intv(m, "prompt_tokens")
	s.CompletionTokens = intv(m, "completion_tokens")
	s.TotalTokens = intv(m, "total_tokens")
	s.FirstTokenMs = int64v(m, "first_token_ms")
	s.LatencyMs = int64v(m, "latency_ms")
	s.FinishReason = str(m, "finish_reason")
	s.Success = boolv(m, "success")
	s.Error = str(m, "error")
	s.Request = str(m, "request")
	s.Response = str(m, "response")
	return s, nil
}

// mapRoundTrace round_trace 行 → 实体。
func mapRoundTrace(rows *sql.Rows) (*services.RoundTrace, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	t := &services.RoundTrace{}
	t.ID = str(m, "id")
	t.SessionID = str(m, "session_id")
	t.TraceID = str(m, "trace_id")
	t.TaskID = str(m, "task_id")
	t.Round = intv(m, "round")
	t.Seq = intv(m, "seq")
	t.SubmittedMessages = str(m, "submitted_messages")
	t.SubmittedConfig = str(m, "submitted_config")
	t.SubmittedTools = str(m, "submitted_tools")
	if t.SubmittedTools == "" {
		t.SubmittedTools = "[]"
	}
	t.ReturnedContent = str(m, "returned_content")
	t.ReturnedReasoning = str(m, "returned_reasoning")
	t.ReturnedToolCalls = str(m, "returned_tool_calls")
	if t.ReturnedToolCalls == "" {
		t.ReturnedToolCalls = "[]"
	}
	t.ReturnedFinishReason = str(m, "returned_finish_reason")
	t.ReturnedTokens = str(m, "returned_tokens")
	t.LoopDetected = boolv(m, "loop_detected")
	t.LoopStreak = intv(m, "loop_streak")
	t.LoopPrevContent = str(m, "loop_prev_content")
	t.LoopCurContent = str(m, "loop_cur_content")
	t.ToolsExecuted = str(m, "tools_executed")
	if t.ToolsExecuted == "" {
		t.ToolsExecuted = "[]"
	}
	t.DurationMs = int64v(m, "duration_ms")
	t.CreatedAt = int64v(m, "created_at")
	return t, nil
}

// mapRolePreset role_presets 行 → 实体。
func mapRolePreset(rows *sql.Rows) (*services.RolePreset, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	p := &services.RolePreset{}
	p.ID = str(m, "id")
	p.Name = str(m, "name")
	p.Role = str(m, "role")
	p.SystemPrompt = str(m, "system_prompt")
	p.Mode = str(m, "mode")
	p.SortOrder = intv(m, "sort_order")
	p.BuiltIn = boolv(m, "built_in")
	p.CreatedAt = int64v(m, "created_at")
	return p, nil
}

// mapModelConfig model_configs 行 → 实体。
func mapModelConfig(rows *sql.Rows) (*services.ModelConfigRow, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	r := &services.ModelConfigRow{}
	r.ID = str(m, "id")
	r.Name = str(m, "name")
	r.Provider = str(m, "provider")
	if r.Provider == "" {
		r.Provider = "openai"
	}
	r.Model = str(m, "model")
	r.BaseURL = str(m, "base_url")
	r.APIKey = str(m, "api_key")
	r.Temperature = floatv(m, "temperature")
	r.MaxTokens = intv(m, "max_tokens")
	r.TimeoutMs = intv(m, "timeout_ms")
	r.ConnectTimeoutMs = intv(m, "connect_timeout_ms")
	r.MaxRetries = intv(m, "max_retries")
	r.Thinking = boolv(m, "thinking")
	r.ImageURLEnabled = boolv(m, "image_url_enabled")
	r.ReasoningEffort = str(m, "reasoning_effort")
	r.BuiltIn = boolv(m, "built_in")
	r.SortOrder = intv(m, "sort_order")
	r.CreatedAt = int64v(m, "created_at")
	return r, nil
}

// mapGlobalDefault global_default_model 行 → 实体。
func mapGlobalDefault(rows *sql.Rows) (*services.GlobalDefaultModelRow, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	r := &services.GlobalDefaultModelRow{}
	r.ID = str(m, "id")
	r.Provider = str(m, "provider")
	if r.Provider == "" {
		r.Provider = "openai"
	}
	r.Model = str(m, "model")
	r.BaseURL = str(m, "base_url")
	r.APIKey = str(m, "api_key")
	r.Temperature = floatv(m, "temperature")
	r.MaxTokens = intv(m, "max_tokens")
	r.TimeoutMs = intv(m, "timeout_ms")
	r.ConnectTimeoutMs = intv(m, "connect_timeout_ms")
	r.MaxRetries = intv(m, "max_retries")
	r.Thinking = boolv(m, "thinking")
	r.ImageURLEnabled = boolv(m, "image_url_enabled")
	r.ReasoningEffort = str(m, "reasoning_effort")
	return r, nil
}
