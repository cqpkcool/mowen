package web

// 线性流水线执行缝的桥接回归：请求必须原样重放（除第 1 步入口文本），工具失败必须喊出来。

import (
	"context"
	"strings"
	"testing"

	bgsvc "github.com/mowen/mowen-go/src/internal/bg/services"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

const pipelineRequestWithTools = `{
  "model":"fake-llm",
  "messages":[
    {"role":"system","content":"你是助手"},
    {"role":"user","content":"原任务：整理本周周报"},
    {"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"list_dir","arguments":"{\"path\":\".\"}"}}]},
    {"role":"tool","tool_call_id":"c1","name":"list_dir","content":"a.md\nb.md"},
    {"role":"user","content":"接着写"}
  ],
  "tools":[{"type":"function","function":{"name":"list_dir","description":"列目录"}}],
  "tool_choice":"auto",
  "temperature":0.2,
  "max_tokens":2048,
  "stream":false
}`

// 只替换第一条 user（＝流水线第 1 步入口）；其余消息、工具返回、参数一字不改；
// tools / tool_choice 整体丢掉，模型这一轮不许再返回 tool_calls 重新思考。
func TestPipelineChatRequest_ReplaysOriginalAndDropsTools(t *testing.T) {
	req, err := pipelineChatRequest(pipelineRequestWithTools, "新需求：整理上周周报")
	if err != nil {
		t.Fatal(err)
	}
	if got := req.ToJSON(); got.Has("tools") || got.Has("tool_choice") ||
		got.Has("parallel_tool_calls") {
		t.Fatalf("重放请求不许带工具声明，实得 %s", got.JSON())
	}
	if req.Stream || req.Thinking {
		t.Fatalf("流水线只做一次完整生成：stream=%v thinking=%v", req.Stream, req.Thinking)
	}
	if req.Model != "fake-llm" || req.Temperature != 0.2 || req.MaxTokens != 2048 {
		t.Fatalf("模型 / 温度 / token 上限被改写了：%+v", req)
	}
	if len(req.Messages) != 5 {
		t.Fatalf("消息条数被改了：%d", len(req.Messages))
	}
	if req.Messages[0].Content != "你是助手" {
		t.Fatal("系统提示词被改写了")
	}
	if req.Messages[1].Content != "新需求：整理上周周报" {
		t.Fatalf("第一条 user 没换成入口文本：%q", req.Messages[1].Content)
	}
	if req.Messages[4].Content != "接着写" {
		t.Fatalf("第二条 user 也被动了：%q", req.Messages[4].Content)
	}
	if req.Messages[3].Role != clientmodel.RoleTool ||
		req.Messages[3].ToolCallID != "c1" || req.Messages[3].Content != "a.md\nb.md" {
		t.Fatalf("上次工具返回没按原文重放：%+v", req.Messages[3])
	}
	if len(req.Messages[2].ToolCalls) != 1 || req.Messages[2].ToolCalls[0].Name != "list_dir" {
		t.Fatalf("上次 assistant 的工具调用没按原文重放：%+v", req.Messages[2])
	}
}

func TestPipelineChatRequest_RefusesToInventAPrompt(t *testing.T) {
	if _, err := pipelineChatRequest("", "新需求"); err == nil {
		t.Fatal("没有实发 request 时必须报错，不能凭空拼一份提示词")
	}
	if _, err := pipelineChatRequest(`{"model":"x","messages":[]}`, "新需求"); err == nil {
		t.Fatal("空 messages 时必须报错")
	}
}

func TestPipelineChatRequest_KeepsNewInputWhenNoUserMessage(t *testing.T) {
	raw := `{"model":"x","messages":[{"role":"system","content":"只答一句话"}]}`
	req, err := pipelineChatRequest(raw, "新需求")
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 2 || req.Messages[1].Content != "新需求" {
		t.Fatalf("没有 user 消息时新需求不许静默丢掉：%+v", req.Messages)
	}
	if req.Messages[0].Content != "只答一句话" {
		t.Fatal("原有 system 消息不许被动")
	}
}

// 工具步骤：固化参数原样交到注册表；Ok=false 必须还原成 error，不许 swallowed。
func TestWorkflowPipelineExecutor_InvokeToolPassesArgsAndReportsFailure(t *testing.T) {
	reg := &replayRegistry{ok: true, out: "a.md\nb.md"}
	e := newWorkflowPipelineExecutor(reg, &replayCfg{ws: t.TempDir()}, nil, nil)
	out, err := e.InvokeTool(context.Background(), "w1", "list_dir",
		map[string]string{"path": "."})
	if err != nil || out != "a.md\nb.md" {
		t.Fatalf("直调工具失败：%q / %v", out, err)
	}
	if len(reg.calls) != 1 || reg.calls[0].name != "list_dir" ||
		reg.calls[0].args.Str("path") != "." {
		t.Fatalf("固化参数没原样递过去：%+v", reg.calls)
	}

	bad := &replayRegistry{failAt: 1, ok: true, out: "工具炸了"}
	e2 := newWorkflowPipelineExecutor(bad, &replayCfg{ws: t.TempDir()}, nil, nil)
	if _, err := e2.InvokeTool(context.Background(), "w1", "list_dir", nil); err == nil ||
		!strings.Contains(err.Error(), "工具炸了") {
		t.Fatalf("注册表报了失败却没还原成 error：%v", err)
	}
}

// bgProbeRegistry 只量一件事：工具拿到的 ToolContext 里有没有后台任务存储与会话 id。
type bgProbeRegistry struct {
	tsvc.ToolRegistry
	invoked   bool
	bg        bgsvc.IBackgroundStore
	sessionID string
}

func (r *bgProbeRegistry) Invoke(name string, _ jsonx.Object,
	ctx *tsvc.ToolContext) tsvc.ToolResult {
	r.invoked = true
	r.bg = ctx.Bg()
	r.sessionID = ctx.SessionID()
	return tsvc.NewToolResult(name, true, "ok", 1)
}

// stubBgStore 只用来验「注入的那一份被递到了工具」，不真起后台子进程。
type stubBgStore struct{ bgsvc.IBackgroundStore }

// 回归（2026-11-08 真机）：流水线直调工具时 ToolContext 的第 5 参传了 nil，
// 固化轨迹里凡带 run_terminal_cmd 的一步，回放必报「后台任务系统未初始化，无法执行命令」。
func TestWorkflowPipelineExecutor_InvokeToolProvidesBackgroundStore(t *testing.T) {
	fake := &stubBgStore{}
	reg := &bgProbeRegistry{}
	e := newWorkflowPipelineExecutor(reg, &replayCfg{ws: t.TempDir()}, nil, nil)
	e.background = fake
	if _, err := e.InvokeTool(context.Background(), "w1", "run_terminal_cmd",
		map[string]string{"command": "echo ok"}); err != nil {
		t.Fatal(err)
	}
	if !reg.invoked || reg.bg != fake {
		t.Fatalf("注入的后台任务存储没递到工具：invoked=%v bg=%v", reg.invoked, reg.bg != nil)
	}
	if reg.sessionID != "wf-pipeline-w1" {
		t.Fatalf("流水线轮次该有稳定会话 id，实得 %q", reg.sessionID)
	}

	// 没显式注入时也必须退化到进程级单例，不许再留 nil。
	def := &bgProbeRegistry{}
	e2 := newWorkflowPipelineExecutor(def, &replayCfg{ws: t.TempDir()}, nil, nil)
	if _, err := e2.InvokeTool(context.Background(), "w1", "run_terminal_cmd", nil); err != nil {
		t.Fatal(err)
	}
	if !def.invoked || def.bg == nil {
		t.Fatal("默认装配下工具仍然拿不到后台任务系统")
	}
}

// 回归（2026-11-08 真机：「搜索 java 的动作没有执行」）：终端工具把非零退出码、
// 超时终止、后台托管都吞成 Ok=true，流水线一路判成功，浏览器里其实什么都没发生。
func TestWorkflowPipelineExecutor_InvokeToolRejectsUnsuccessfulTerminal(t *testing.T) {
	cases := []struct {
		name, out, want string
	}{
		{"run_terminal_cmd", "$ agent-browser --session job51 open https://www.51job.com/\n" +
			"(cwd=D:\\work, exit=1, 84ms)\n'agent-browser' 不是内部或外部命令", "exit=1"},
		{"func_terminal_exec", "(cwd=D:\\work, exit=0, 120000ms)\n[超时 120s，进程已被终止]", "超时"},
		{"run_terminal_cmd", "(cwd=D:\\work, exit=0, 9ms)\n[已被终止]", "已被终止"},
		{"run_terminal_cmd", "[后台任务已启动] task_id=bg-1\n命令: echo ok", "后台任务"},
	}
	for _, c := range cases {
		reg := &replayRegistry{ok: true, out: c.out}
		e := newWorkflowPipelineExecutor(reg, &replayCfg{ws: t.TempDir()}, nil, nil)
		if _, err := e.InvokeTool(context.Background(), "w1", c.name,
			map[string]string{"command": "echo ok"}); err == nil ||
			!strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s / %q 该判失败：%v", c.name, c.want, err)
		}
	}

	// 真的跑成了的那一步必须放行，不能把成功误杀。
	okOut := "$ echo ok\n(cwd=D:\\work, exit=0, 3ms)\nok"
	reg := &replayRegistry{ok: true, out: okOut}
	e := newWorkflowPipelineExecutor(reg, &replayCfg{ws: t.TempDir()}, nil, nil)
	if _, err := e.InvokeTool(context.Background(), "w1", "run_terminal_cmd",
		map[string]string{"command": "echo ok"}); err != nil {
		t.Fatalf("exit=0 不该误判失败：%v", err)
	}
	// 非终端工具即使输出里带了 exit=1 的字样，也不归这段验真管。
	reg2 := &replayRegistry{ok: true, out: "exit=1 只是一段文本"}
	e2 := newWorkflowPipelineExecutor(reg2, &replayCfg{ws: t.TempDir()}, nil, nil)
	if _, err := e2.InvokeTool(context.Background(), "w1", "read_file", nil); err != nil {
		t.Fatalf("非终端工具被误伤：%v", err)
	}
}

// 多模态 content 数组只取文本块，不把 base64 数据当正文塞回消息。
func TestPipelineContent_TextBlocksOnly(t *testing.T) {
	a := jsonx.NewArray()
	a.Add(jsonx.NewObject().Put("type", "text").Put("text", "第一段"))
	a.Add(jsonx.NewObject().Put("type", "image_url").Put("image_url",
		jsonx.NewObject().Put("url", "data:image/png;base64,AAAA")))
	a.Add(jsonx.NewObject().Put("type", "text").Put("text", "第二段"))
	if got := pipelineContent(a); got != "第一段\n第二段" {
		t.Fatalf("实得 %q", got)
	}
}
