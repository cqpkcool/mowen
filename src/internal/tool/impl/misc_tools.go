package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ------------------------------------------------------------ todo_write

type todoWriteTool struct{ *services.BaseTool }

// todoEntry 一条待办。它只是这条工具的临时形状 —— 清单的持久形态是那条 tool_call 消息本身。
type todoEntry struct {
	Title  string
	Status string
	Seq    int
}

// 待办状态。字符串值与 internal/compaction/todo_ledger.go 解析 tool_calls 时认的那三个一致，
// 改了这边就等于改了那边的判据。
const (
	todoPending    = "pending"
	todoInProgress = "in_progress"
	todoCompleted  = "completed"
)

// NewTodoWriteTool 任务清单工具（整表提交语义）。
func NewTodoWriteTool() *todoWriteTool {
	item := services.Obj(
		"type", "object",
		"properties", services.Obj(
			"title", services.Str("任务标题，祈使句，如「修复登录跳转」"),
			"status", services.Obj("type", "string", "description", "任务状态",
				"enum", jsonx.StrArray([]string{"pending", "in_progress", "completed"})),
			"activeForm", services.Str("进行中展示文案，如「正在修复登录跳转」"),
			"description", services.Str("补充说明，可省略"),
		),
		"required", jsonx.StrArray([]string{"title", "status"}),
		"additionalProperties", false,
	)
	return &todoWriteTool{BaseTool: services.NewBaseTool("todo_write",
		"创建或更新当前会话的任务清单。多步骤任务开始前先列出计划，每完成一项就把它标记为 completed 并把下一项标记为 in_progress。"+
			"每次都要提交完整清单（含已完成项），不要只提交变化的部分。",
		false, "plan",
		services.Schema(services.Obj(
			"todos", services.Arr("完整任务清单，按执行顺序排列", item),
		), "todos"))}
}

func (t *todoWriteTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if strings.TrimSpace(ctx.SessionID()) == "" {
		return "", fmt.Errorf("当前上下文不支持任务清单（无会话）")
	}
	arr := args.Arr("todos")
	if arr == nil {
		return "todos 不能为空", nil
	}
	rows := make([]todoEntry, 0)
	seq, done, doing := 0, 0, 0
	for _, o := range arr.Objects() {
		if o == nil {
			continue
		}
		title := o.Str("title")
		if strings.TrimSpace(title) == "" {
			continue
		}
		tr := todoEntry{
			Title:  strings.TrimSpace(title),
			Status: normalizeStatus(o.Str("status")),
		}
		seq++
		tr.Seq = seq
		rows = append(rows, tr)
		switch tr.Status {
		case todoCompleted:
			done++
		case todoInProgress:
			doing++
		}
	}
	// 清单不落库：唯一的存储就是这条工具返回值本身（回喂给模型），
	// 而待办的显示面由 internal/compaction/todo_ledger.go 从 messages.tool_calls 现算。
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("任务清单已更新：共 %d 项，已完成 %d，进行中 %d\n", len(rows), done, doing))
	for _, tr := range rows {
		sb.WriteString(markTodo(tr.Status) + " " + itoa(tr.Seq) + ". " + tr.Title + "\n")
	}
	if doing > 1 {
		sb.WriteString("提示：同一时间只应有一项 in_progress。\n")
	}
	return sb.String(), nil
}

func markTodo(status string) string {
	switch status {
	case todoCompleted:
		return "[x]"
	case todoInProgress:
		return "[>]"
	default:
		return "[ ]"
	}
}

func normalizeStatus(s string) string {
	if s == "" {
		return todoPending
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "completed", "done", "finished":
		return todoCompleted
	case "in_progress", "doing", "active":
		return todoInProgress
	default:
		return todoPending
	}
}

// ------------------------------------------------------------ create_worker

type createWorkerTool struct {
	*services.BaseTool
	cfg          config.ConfigService
	workers      daosvc.IWorkersDao
	modelConfigs daosvc.IModelConfigDao
}

// NewCreateWorkerTool 让 AI 自主创建 worker 的工具。
func NewCreateWorkerTool(cfg config.ConfigService, workers daosvc.IWorkersDao, modelConfigs daosvc.IModelConfigDao) *createWorkerTool {
	modelConfigProp := services.Obj("type", "object",
		"description", "可选。覆盖该 worker 的默认模型配置，例如 "+
			`{"provider":"openai","model":"gpt-4o","baseUrl":"https://...","apiKey":"..."}；`+
			"留空则复制全局默认模型配置的完整独立副本。")
	return &createWorkerTool{
		BaseTool: services.NewBaseTool("create_worker",
			"创建一个新的 worker（智能体 / 助手 / 员工），用来专职接管某一领域或角色的任务。\n"+
				"【何时调用】当用户明确要求「创建一个 / 新建一个 / 增加一个」worker、智能体、助手、agent 或员工，"+
				"并给出角色方向（例如：Java 开发工程师、前端 / HTML+JS 开发、数据分析师、运维助手）时，就调用本工具。\n"+
				"【如何填写】\n"+
				"· name：由你自行拟定一个简短、唯一的英文标识（建议小写+下划线，如 java_dev、frontend_dev、data_analyst），同一服务内不可重复；\n"+
				"· role：一句话中文角色名（如「Java 后端开发工程师」「前端开发工程师」）；\n"+
				"· systemPrompt：重要——请为这个新 worker 撰写完整、具体的中文系统提示词，讲清它的目标、负责的任务类型、"+
				"工作方式、能力边界、语气与约束；写得越清晰该 worker 越称职，不要留空或只放占位符；\n"+
				"· workingDir / modelConfig / enabled 均为可选。\n"+
				"· modelConfig 未提供时，会自动复制全局默认模型配置（provider/model/baseUrl/apiKey/temperature/maxTokens 等）作为该 worker 的独立副本；"+
				"若只想覆盖某几个字段，可只传那几个字段，其余字段仍从默认配置复制。\n"+
				"【结果】创建成功后返回新 worker 的 id 与名称，它会立即出现在左侧 worker 列表中，用户切到它即可直接对话；"+
				"请顺便告诉用户已为其创建好该 worker。",
			false, "worker",
			services.Schema(services.Obj(
				"name", services.Str("worker 的唯一名称/标识，由你拟定：建议简短英文+下划线（如 java_dev、frontend_dev、data_analyst），"+
					"同一服务内不可重复，将作为该 worker 的 key。"),
				"role", services.Str("一句话中文角色定位，例如「Java 后端开发工程师」「前端开发工程师」「数据分析师」（可选，但强烈建议填写以帮助用户识别）。"),
				"systemPrompt", services.Str("该 worker 的系统提示词（强烈建议填写且尽量具体）：用中文描述它的目标、"+
					"负责的职责与任务类型、工作方式、能力边界、语气与约束。这是决定该 worker 是否称职的关键，请勿留空。"),
				"workingDir", services.Str("工作目录：相对路径按服务根目录解析，绝对路径直接使用（可选）。"),
				"modelConfig", modelConfigProp,
				"enabled", services.Bool("是否启用，默认 true（可选）。"),
			), "name")),
		cfg:          cfg,
		workers:      workers,
		modelConfigs: modelConfigs,
	}
}

func (t *createWorkerTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if args == nil || args.IsEmpty() {
		return "参数不能为空", nil
	}
	name := args.Str("name")
	if common.IsBlank(name) {
		return "", fmt.Errorf("name 不能为空，请先想好这个新worker的唯一名称")
	}
	w := &daosvc.Worker{}
	w.Name = strings.TrimSpace(name)
	w.Role = common.FirstNonBlank(args.Str("role"), "assistant")
	w.SystemPrompt = common.Nz(args.Str("systemPrompt"))
	mode := "assistant"
	if t.cfg != nil {
		mode = t.cfg.DefaultMode()
	}
	w.Mode = mode
	// 工作目录未显式提供时，默认 ./.mowen/workspace/<worker名拼音大写字母>，并自动创建。
	wd := args.Str("workingDir")
	if common.IsBlank(wd) {
		wd = common.WorkerDefaultWorkingDir(w.Name)
	}
	w.WorkingDir = wd
	w.ConfigDir = common.Nz(args.Str("configDir"))
	// modelConfig：以全局默认模型配置为基座，叠加工具调用显式传入的字段，形成独立副本落库。
	// 这样通过 create_worker 创建的 worker 与前端正则「新建 worker」行为一致：未个性化字段自动从默认配置复制。
	modelBase := t.resolveModelConfigBase()
	modelIn := jsonx.ToObject(args.Get("modelConfig"))
	if modelIn == nil {
		modelIn = jsonx.NewObject()
	}
	w.ModelConfig = mergeWorkerModelConfig(modelBase, modelIn).JSON()
	// 不写 MemoryConfig：workers.memory_config_json 全仓没有读者（见 docs/memory-system-analysis.md P0-2）。
	// 曾经这里读一个 schema 根本没声明的 memoryConfig 参数并落库、返回成功，
	// 于是「模型写了、存下了、永远不生效」——比直接报错更糟，因为它撒谎。
	// worker 级记忆开关请走 config_json（ai.context.* 的 worker 覆盖），那是 resolveContextConfig 真正读的那一列。
	// 默认工具白名单：与系统内置管理 worker 的默认工具一致（用户指定），
	// 与前端新建 worker 的 DEFAULT_TOOL_SELECTION（app.js）保持一致。
	// 使模型经 create_worker 创建的角色与前端新建 worker 行为一致：
	// 只注册默认工具（视频7 + 管理2 + 命令行4 + nuphus2），而非全部工具。
	defaultToolSelection := []string{
		"video_compress", "video_extract_audio", "video_extract_frames", "video_info",
		"video_to_gif", "video_cut", "audio_convert",
		"create_role_preset", "create_worker",
		"run_terminal_cmd", "get_task_output", "kill_task", "list_tasks",
		"image_ocr", "semantic_search",
	}
	toolsCfg := jsonx.NewObject().Put("enabled", true)
	arr := jsonx.NewArray()
	for _, n := range defaultToolSelection {
		arr.Add(n)
	}
	toolsCfg.Put("selected", arr)
	cfgObj := jsonx.ParseObject(w.Config)
	if cfgObj == nil {
		cfgObj = jsonx.NewObject()
	}
	cfgObj.Put("tools", toolsCfg)
	w.Config = cfgObj.JSON()

	// 自动创建工作目录（默认 ./.mowen/workspace/<拼音> 或显式指定），不存在则建。
	if !common.IsBlank(w.WorkingDir) {
		fallback := ""
		if t.cfg != nil {
			fallback = t.cfg.Workspace()
		}
		common.ResolveWorkingDir(w.WorkingDir, fallback)
	}
	created, err := t.workers.Create(w)
	if err != nil {
		if common.ErrCode(err) == common.CodeDuplicateName {
			return "", fmt.Errorf("创建失败：已存在同名worker「%s」，请换一个唯一名称。", strings.TrimSpace(name))
		}
		return "", fmt.Errorf("创建失败：%s", err)
	}
	return "已创建worker「" + created.Name + "」（id=" + created.ID + "，模式=" + created.Mode +
		"）。可用 chat 接口 POST /api/ai/workers/" + created.ID + "/sessions 新建会话后让它接管任务。", nil
}

// resolveModelConfigBase 计算新建 worker 的模型配置基座：优先取 model_defaults 全量快照，
// 未配置时回退到 DefaultModelConfig() 的内置默认值。
func (t *createWorkerTool) resolveModelConfigBase() jsonx.Object {
	if t.modelConfigs != nil {
		if g, err := t.modelConfigs.GetGlobalDefault(); err == nil && g != nil {
			return g.ToModelConfig().ToJSON()
		}
	}
	return config.DefaultModelConfig().ToJSON()
}

// mergeWorkerModelConfig 将 override 叠加到 base 上；apiKey 在 override 未显式提供有效值时保留 base
// （前端/工具调用无法回传明文 key 时，「留空不修改」即应保留原值，避免独立化后密钥丢失）。
func mergeWorkerModelConfig(base, override jsonx.Object) jsonx.Object {
	if override == nil || len(override) == 0 {
		if base == nil {
			return jsonx.NewObject()
		}
		return base.Copy()
	}
	if base == nil {
		base = jsonx.NewObject()
	}
	out := base.Copy()
	out.PutAll(override)
	av := override.Get("apiKey")
	if av == nil {
		if ev := base.Get("apiKey"); ev != nil {
			out.Put("apiKey", ev)
		}
	} else if s, ok := av.(string); ok && s == "" {
		if ev := base.Get("apiKey"); ev != nil {
			out.Put("apiKey", ev)
		}
	}
	return out
}

// ------------------------------------------------------------ mock_echo（仅 e2e 护栏验证）

type mockEchoTool struct{ *services.BaseTool }

// Echo 恒定输出，便于 e2e 断言「连续相同结果」。
const Echo = "MOCK_ECHO_OK"

// NewMockEchoTool 测试专用回声工具（仅在 -Dmowen.mock.loop 等价开关下注册）。
func NewMockEchoTool() *mockEchoTool {
	return &mockEchoTool{BaseTool: services.NewBaseTool("mock_echo",
		"测试专用回声工具：忽略参数，恒定返回 \""+Echo+"\"。",
		false, "test", services.Schema(services.Obj()))}
}

func (t *mockEchoTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return Echo, nil
}
