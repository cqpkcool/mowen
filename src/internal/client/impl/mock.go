package impl

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// MockModelClient 离线回声客户端：provider=mock 时启用。
//
// 用途是让「建 worker → 发消息 → 落库 → SSE 渲染」这条链路在没有可用模型端点时
// 仍然可被 e2e 覆盖，避免把网络故障误判成功能缺陷。
type MockModelClient struct {
	cfg config.ModelConfig
}

// NewMockModelClient 构造。
func NewMockModelClient(cfg config.ModelConfig) *MockModelClient {
	return &MockModelClient{cfg: cfg}
}

// Kind 供应商标识。
func (c *MockModelClient) Kind() string { return "mock" }

// Model 当前模型名。
func (c *MockModelClient) Model() string {
	if strings.TrimSpace(c.cfg.Model) == "" {
		return "mock"
	}
	return c.cfg.Model
}

// Chat 非流式。
func (c *MockModelClient) Chat(req *model.ChatRequest) (*model.ChatResponse, error) {
	// 模拟超时/网络错误：用于验证 agent 主循环的 EXIT_ERROR 处理
	if os.Getenv("MOWEN_MOCK_ERROR") != "" {
		return nil, fmt.Errorf("mock simulated error: %s", os.Getenv("MOWEN_MOCK_ERROR"))
	}
	if os.Getenv("MOWEN_MOCK_LOOP") != "" {
		return c.loopReply(req), nil
	}
	r := &model.ChatResponse{}
	r.Content = c.reply(req)
	r.FinishReason = "stop"
	r.PromptTokens = 1
	r.CompletionTokens = 1
	r.TotalTokens = 2
	return r, nil
}

// ChatStream 流式（把回声内容切片逐步回调）。
func (c *MockModelClient) ChatStream(req *model.ChatRequest, listener spi.StreamListener) (*model.ChatResponse, error) {
	// 模拟超时/网络错误：用于验证 agent 主循环的 EXIT_ERROR 处理（修复前会静默继续下一轮导致重复内容）
	if os.Getenv("MOWEN_MOCK_ERROR") != "" {
		return nil, fmt.Errorf("mock simulated error: %s", os.Getenv("MOWEN_MOCK_ERROR"))
	}
	r, _ := c.Chat(req)
	if listener != nil {
		// 仅用于 e2e：通过 MOWEN_MOCK_DELAY_MS 注入可控延迟，便于演示「流式进行中断线续连」
		var delay time.Duration
		if v := os.Getenv("MOWEN_MOCK_DELAY_MS"); v != "" {
			if n, e := strconv.ParseInt(v, 10, 64); e == nil {
				delay = time.Duration(n) * time.Millisecond
			}
		}
		for _, piece := range splitPieces(r.Content) {
			if delay > 0 {
				time.Sleep(delay)
			}
			if listener.Cancelled() {
				break
			}
			listener.OnContent(piece)
		}
	}
	return r, nil
}

// ListModels 探活。
func (c *MockModelClient) ListModels() (jsonx.Object, error) {
	item := jsonx.NewObject()
	item.Put("id", c.Model())
	data := jsonx.NewArray()
	data.Add(item)
	o := jsonx.NewObject()
	o.Put("object", "list")
	o.Put("data", data)
	return o, nil
}

func (c *MockModelClient) reply(req *model.ChatRequest) string {
	// 固定回复：让「模型必须回某个形状」的那条链（简历正文抽档案要的是一个 JSON 对象）在离线
	// 套件里真跑一遍。只在进程显式设了它时生效——不设时 mock 照旧回声，其余套件都吃那一条。
	if v := os.Getenv("MOWEN_MOCK_REPLY"); v != "" {
		return v
	}
	last := ""
	if req != nil {
		for _, m := range req.Messages {
			if m.Role == model.RoleUser {
				last = m.Content
			}
		}
	}
	return "[mock] 收到：" + last
}

// loopReply e2e 护栏验证：脚本化返回工具调用，让 agent 主循环触发护栏。
//   - repeat：每次都返回完全相同的调用（同指纹）→ 触发重复打转护栏 loop_detected。
//   - stagnate：每次返回不同参数（异指纹）但目标工具恒定返回相同结果 → 触发停滞护栏 stagnation。
//   - text：不返回任何工具调用，每轮返回**完全相同的 content**、但 reasoning 每轮不同
//     → 复现「纯文本空转」（历史 bug：联合签名含 reasoning 导致 streak 永远归零而漏检）。
func (c *MockModelClient) loopReply(req *model.ChatRequest) *model.ChatResponse {
	round := countToolMessages(req)
	r := &model.ChatResponse{}
	r.FinishReason = "stop"
	r.PromptTokens = 1
	r.CompletionTokens = 1
	r.TotalTokens = 2
	// role:<名字>：function calling 端到端脚本 —— 第 1 轮（上下文尚无 tool 结果）返回
	// create_role_preset 工具调用；第 2 轮（引擎已执行工具并回喂结果）返回确认文本。
	// 用于验证「LLM 吐 tool_calls → 画布引擎 ToolStep → 注册表执行 → 落库 role_presets」全链路。
	if script, ok := strings.CutPrefix(os.Getenv("MOWEN_MOCK_LOOP"), "role:"); ok && script != "" {
		if round == 0 {
			args, _ := json.Marshal(map[string]string{"name": script})
			r.ToolCalls = append(r.ToolCalls, model.ToolCall{
				ID: "call_role_1", Name: "create_role_preset", Arguments: string(args),
			})
			r.FinishReason = "tool_calls"
			return r
		}
		r.Content = "[mock] 已通过 create_role_preset 创建角色：" + script
		return r
	}
	if os.Getenv("MOWEN_MOCK_LOOP") == "text" {
		// content 恒定（空转本体），reasoning 每轮变化（干扰项）。
		// finish_reason=length 让主循环判定「被截断需续写」而继续下一轮，
		// 从而复现「无工具调用 + content 逐轮完全相同」的多轮空转。
		r.Content = "推理：用户要求用 HTML 模拟太阳系，我需要先创建页面骨架，再加行星轨道动画。"
		r.Reasoning = "第 " + strconv.Itoa(countAssistantMessages(req)+1) + " 次思考：继续推进（时间戳 " +
			strconv.FormatInt(time.Now().UnixNano(), 10) + "）"
		r.FinishReason = "length"
		return r
	}
	if round >= 8 {
		r.Content = "[mock] 已停止自旋"
		return r
	}
	tc := model.ToolCall{ID: "call_" + strconv.Itoa(round), Name: "mock_echo"}
	loop := os.Getenv("MOWEN_MOCK_LOOP")
	if loop == "repeat" {
		tc.Arguments = `{"k":"v"}` // 同指纹 → loop_detected
	} else {
		tc.Arguments = `{"n":` + strconv.Itoa(round+1) + `}` // 异指纹同输出 → stagnation
	}
	r.ToolCalls = append(r.ToolCalls, tc)
	r.FinishReason = "tool_calls"
	return r
}

// countAssistantMessages 统计上下文里 assistant 消息数，用于纯文本空转模式的轮次编号。
func countAssistantMessages(req *model.ChatRequest) int {
	n := 0
	if req != nil {
		for _, m := range req.Messages {
			if m.Role == model.RoleAssistant {
				n++
			}
		}
	}
	return n
}

// countToolMessages 统计上下文里已存在的 tool 消息数，作为「已执行轮数」的近似。
func countToolMessages(req *model.ChatRequest) int {
	n := 0
	if req != nil {
		for _, m := range req.Messages {
			if m.Role == model.RoleTool {
				n++
			}
		}
	}
	return n
}

func splitPieces(s string) []string {
	size := 8
	if len(s) == 0 {
		return []string{""}
	}
	n := (len(s) + size - 1) / size
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = s[i*size : minInt(len(s), (i+1)*size)]
	}
	return out
}
