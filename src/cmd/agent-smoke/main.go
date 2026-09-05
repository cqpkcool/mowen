// Command agent-smoke 冒烟：用临时库 + 临时工作目录跑一轮真实多轮对话，
// 验证「模型 → 工具 → 回喂 → 收敛」链路（对应 Java AgentFactory.main）。
//
// 用法：
//
//	go run ./cmd/agent-smoke [--rootDir <dir>] [--debugLog]
//
// 需要可达的下游 LLM（默认模型来自 model_configs 全局默认，由 DaoFactory 播种）。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	agent "github.com/mowen/mowen-go/src/internal/agent"
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/memory"
	"github.com/mowen/mowen-go/src/internal/tool"
)

// smokeListener 把关键事件打到 stdout（对应 Java 匿名 AgentListener）。
type smokeListener struct {
	out *os.File
}

func (l smokeListener) OnEvent(e agentsvc.AgentEvent) {
	switch e.Name {
	case agentsvc.DELTA:
		fmt.Fprint(l.out, e.Data.Str("text"))
	case agentsvc.REASONING:
		fmt.Fprint(l.out, "\x1b[90m"+e.Data.Str("text")+"\x1b[0m")
	case agentsvc.ROUND:
		fmt.Fprintf(l.out, "\n[round %d/%d]\n", e.Data.Int("round"), e.Data.Int("max"))
	case agentsvc.TOOL_START:
		fmt.Fprintf(l.out, "\n  → 调用 %s %s\n", e.Data.Str("name"), oneLine(fmt.Sprint(e.Data.Get("args"))))
	case agentsvc.TOOL_END:
		fmt.Fprintf(l.out, "  ← %s ok=%v (%dms) %s\n",
			e.Data.Str("name"), e.Data.Bool("ok"), e.Data.Long("durationMs"), oneLine(e.Data.Str("output")))
	case agentsvc.NOTICE:
		fmt.Fprintf(l.out, "\n[notice] %s\n", e.Data.Str("text"))
	case agentsvc.ERROR:
		fmt.Fprintf(l.out, "\n[error] %s\n", e.Data.Str("message"))
	}
}

func (smokeListener) Cancelled() bool { return false }

func oneLine(s string) string {
	t := strings.Join(strings.Fields(s), " ")
	if len(t) > 160 {
		t = t[:160] + "…"
	}
	return t
}

func main() {
	out := os.Stdout
	cfg := config.CreateFromArgs(os.Args[1:])

	tmp, err := os.MkdirTemp("", "mowen-agent-smoke")
	if err != nil {
		fmt.Fprintln(out, "[smoke] 创建临时目录失败: "+err.Error())
		os.Exit(1)
	}
	defer os.RemoveAll(tmp)

	work := filepath.Join(tmp, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		fmt.Fprintln(out, "[smoke] 创建工作目录失败: "+err.Error())
		os.Exit(1)
	}

	dbPath := filepath.Join(tmp, "worker.db")
	f, err := dao.NewFactory(dbPath)
	if err != nil {
		fmt.Fprintln(out, "[smoke] 打开数据库失败: "+err.Error())
		os.Exit(1)
	}
	defer f.Close()

	mem := memory.NewMemoryStore(f.Conversations, f.Sessions)
	tools := tool.Create(cfg, f.Workers, f.ModelConfigs, f.RolePresets)

	a := agent.Create(cfg, f.Conversations, mem, tools)

	createdWorker := &daosvc.Worker{}
	createdWorker.Name = "冒烟助手-" + fmt.Sprint(time.Now().UnixMilli())
	createdWorker.SystemPrompt = "你是本地助手。需要读写文件时必须调用工具，不要凭空编造文件内容。回答简洁。"
	createdWorker.WorkingDir = work
	created, err := f.Workers.Create(createdWorker)
	if err != nil {
		fmt.Fprintln(out, "[smoke] 创建 worker 失败: "+err.Error())
		os.Exit(1)
	}

	sid := common.DefaultSession(created.ID)
	session, err := f.Sessions.Ensure(sid, created.ID, "冒烟会话", "assistant")
	if err != nil {
		fmt.Fprintln(out, "[smoke] 创建会话失败: "+err.Error())
		os.Exit(1)
	}
	if err := f.Workers.UpdateDefaultSession(created.ID, sid); err != nil {
		fmt.Fprintln(out, "[smoke] 回写默认会话失败: "+err.Error())
	}

	// 默认模型（来自全局默认模型配置，与 Java mcs.defaultModel() 对齐）。
	var model config.ModelConfig
	if row, gerr := f.ModelConfigs.GetGlobalDefault(); gerr == nil && row != nil {
		model = row.ToModelConfig()
	} else {
		fmt.Fprintln(out, "[smoke] 未找到全局默认模型配置（DaoFactory 应已播种）："+fmt.Sprint(gerr))
		os.Exit(1)
	}
	model = model.Merge(created.ModelConfigJSON())

	// 验证用覆盖：允许通过环境变量把默认模型指向真实可达的下游 LLM。
	if v := os.Getenv("MOWEN_SMOKE_BASE_URL"); v != "" {
		model.BaseURL = v
	}
	if v := os.Getenv("MOWEN_SMOKE_API_KEY"); v != "" {
		model.APIKey = v
	}
	if v := os.Getenv("MOWEN_SMOKE_MODEL"); v != "" {
		model.Model = v
	}

	fmt.Fprintf(out, "[smoke] worker = %s / %s\n", created.ID, created.Name)
	fmt.Fprintf(out, "[smoke] 工作目录 = %s\n", work)
	fmt.Fprintf(out, "[smoke] 模型 = %s @ %s\n", model.Model, model.BaseURL)
	fmt.Fprintf(out, "[smoke] 最大轮数 = %d\n", cfg.MaxLoopRounds())

	req := &agentsvc.AgentRequest{
		Worker:     created,
		Session:    session,
		Model:      model,
		Mode:       "agent",
		Stream:     true,
		RequestURL: "/smoke/agent",
		HTTPMethod: "SMOKE",
		UserText: "请调用 write_file 工具，在工作目录下创建 note.txt，内容写「mowen agent 冒烟通过」；" +
			"然后调用 read_file 读回该文件，并把读到的内容原样告诉我。",
	}

	t0 := time.Now()
	r := a.Run(req, smokeListener{out: out})
	fmt.Fprintln(out)

	fmt.Fprintf(out, "[smoke] success=%v exit=%s rounds=%d tools=%d tokens=%d %dms\n",
		r.Success, r.ExitCondition, r.Rounds, len(r.ToolsCalled), r.TotalTokens, time.Since(t0).Milliseconds())
	if !r.Success {
		fmt.Fprintln(out, "[smoke] error = "+r.Error)
	}

	note := filepath.Join(work, "note.txt")
	created2 := false
	var noteContent string
	if data, rerr := os.ReadFile(note); rerr == nil {
		created2 = true
		noteContent = strings.TrimSpace(string(data))
	}
	fmt.Fprintf(out, "[smoke] note.txt 已创建 = %v%s\n", created2, map[bool]string{true: " -> " + oneLine(noteContent)}[created2])
	fmt.Fprintf(out, "[smoke] 上下文消息数 = %d, 聊天记录数 = %d\n",
		mem.ContextSize(sid), len(mem.LoadChatLog(sid)))

	ok := r.Success && created2 && len(r.ToolsCalled) > 0
	if ok {
		fmt.Fprintln(out, "[smoke] OK")
	} else {
		fmt.Fprintln(out, "[smoke] 未达预期：模型未按要求调用工具或链路失败")
		os.Exit(1)
	}
}
