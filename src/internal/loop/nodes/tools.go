package nodes

import (
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// ToolsExecutor 工具节点：执行上一 model 节点产出的工具调用。
// stop=true 表示工具执行触发停滞/取消，应终止本轮 loop。
type ToolsExecutor struct{}

func (e *ToolsExecutor) Type() string { return loopdao.LoopNodeTools }

// isArtifactTool 判断工具是否属于「会产出可测产物」的类（写文件 / 浏览器自动化）。
// 用于 R-18·A 闸门：本轮出现此类工具调用，才认为有可测产物，否则 e2e 节点零成本跳过。
func isArtifactTool(name string) bool {
	if name == "write_file" || name == "create_files" || name == "search_replace" {
		return true
	}
	return strings.HasPrefix(name, "browser_")
}

// artifactPathKeys 路径类参数的别名表（由具体到宽泛），须与 tool/impl/file_tools.go 的 pathKeys 同口径：
// 工具层按这张表接受参数名，产出清单只认其中一个就会把真实写入的文件漏出清单——
// write_file / search_replace 的实际参数名是 file_path，此前只认顶层 "path" 导致清单恒空。
// 契约测试 TestArtifactPathKeysMatchToolAliasTable 从两处源码派生比对，加工具层别名不会静默漂移。
var artifactPathKeys = []string{"target_file", "file_path", "filePath", "filename", "file_name", "path", "target", "name", "file"}

// artifactArrayKeys 批量类工具（create_files）可能写出的「路径数组」参数名，
// 与 tool/impl/create_dirs_files_tool.go 的 pathArgKeys 里数组语义的那部分对齐
// （标量语义的 path / file_path / target_file… 由 artifactPathKeys 覆盖）。
var artifactArrayKeys = []string{
	"paths", "path_list", "targets", "items", "entries", "target_paths",
	"files", "dirs", "directories", "folders",
}

// cleanArtifactPath 归一化模型写出的路径：去首尾空白与包裹引号、去掉 file:// 前缀。
// 刻意不做绝对化：工作区根目录由 agent 层的配置解析决定，nodes 层拿不到，凭进程 cwd 拼接会更错。
// 相对路径由 E2E 提示词按「相对工作区」口径呈现。
func cleanArtifactPath(s string) string {
	p := strings.TrimSpace(s)
	p = strings.Trim(p, `"`)
	p = strings.TrimPrefix(p, "file://")
	return strings.TrimSpace(p)
}

// pickArtifactPath 按别名表从参数对象里取首个非空路径。
func pickArtifactPath(args jsonx.Object) string {
	for _, k := range artifactPathKeys {
		if !args.Has(k) {
			continue
		}
		if v := cleanArtifactPath(args.Str(k)); v != "" {
			return v
		}
	}
	return ""
}

// artifactPaths 从工具调用参数里提取被写入 / 被创建的文件路径，供产出清单收集。
// 返回该次调用涉及的所有路径（create_files 一次可建多个文件）；解析不出路径返回 nil
// （不影响主流程，E2E 仍可经 file:// 兜底）。
func artifactPaths(c model.ToolCall) []string {
	args := jsonx.ParseObject(c.Arguments)
	if args.IsEmpty() {
		return nil
	}
	var out []string
	// ① 批量参数：数组项既可是路径字符串，也可是 {path:...} 对象。
	for _, k := range artifactArrayKeys {
		if !args.Has(k) {
			continue
		}
		for _, it := range args.Arr(k) {
			out = append(out, artifactPathOfItem(it))
		}
	}
	if len(out) > 0 {
		return out
	}
	// ② 单值参数（write_file / search_replace）。
	if p := pickArtifactPath(args); p != "" {
		return []string{p}
	}
	return nil
}

// artifactPathOfItem 把路径数组里的一个元素转成路径字符串。
func artifactPathOfItem(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		s := strings.TrimSpace(t)
		if strings.HasPrefix(s, "{") {
			if o := jsonx.ParseObject(s); !o.IsEmpty() {
				return pickArtifactPath(o)
			}
		}
		return cleanArtifactPath(s)
	case map[string]any:
		return pickArtifactPath(jsonx.Object(t))
	default:
		return ""
	}
}

func (e *ToolsExecutor) Execute(ctx *NodeContext) (string, string, error) {
	calls := ctx.LastToolCallsVal()
	if len(calls) == 0 {
		out := ctx.LastOutputVal()
		ctx.MarkDone(out)
		return out, "passed", nil
	}

	// R-18·A：先扫描工具调用，若含「写文件 / 浏览器」类工具则置位产物标志，
	// 供 e2e 节点判断本轮是否有可测产物（无产物→零成本跳过 E2E，如 hello）。
	// 注意不 break：一轮里可以并行产出多个文件（首页 + 样式 + 脚本），清单必须收全，
	// 否则 E2E 只会测到第一个文件。AppendArtifact 自身按路径去重。
	for _, c := range calls {
		if !isArtifactTool(c.Name) {
			continue
		}
		ctx.MarkArtifactProduced()
		// P0+P1：把写文件类工具实际写入的路径追加进产出清单，
		// 供 E2E 节点把测试对象从「上游输出文本」升级为「真实文件清单」。
		for _, p := range artifactPaths(c) {
			ctx.AppendArtifact(p)
		}
	}

	// 注入本节点配置覆盖（workSystemPrompt/workModel/workMode/workConfig），
	// 使工具执行阶段沿用该 tools 节点的模式/工具策略（而非上一节点的覆盖）。
	ctx.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))

	// 详细日志：记录工具节点提交执行的工具调用。
	logToolsSubmit(ctx.Node, ctx.Run, calls)
	stop, reason, err := ctx.LS.ToolStep(calls)
	// 详细日志：记录工具执行结果（stop=true 表示停滞/取消，终止本轮 loop；reason 为具体终止原因）。
	logToolsReturn(ctx.Node, ctx.Run, stop, reason, err)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if stop {
		// 工具护栏（重复调用/停滞/取消）触发的停止：属「正常终止」而非运行错误。
		// 以 stopped 收尾，让引擎把整轮 loop 标记为 aborted（带具体原因），避免一次工具护栏
		// 把整个 agent loop 判死（status=error）。模型已经收到护栏的反馈消息，可自行调整。
		ctx.MarkStopped(toolStopCause(reason))
		return "", "stopped", nil
	}

	out := ctx.LastOutputVal()
	// M2：把「模型这一轮真正看到的工具观察」写回数据通道，覆盖上游那句模型自述。
	// 工具结果此前只进会话历史（模型下一轮看得到），lastOutput 却从不被本节点更新，
	// 于是挂在工具下游的 [观察摘要] 只拿到「我先把文件写下来」这类短句，短到够不上压缩阈值，节点空转。
	// 口径同 repl.go：lastOutput 供 UI / output 规则 / 摘要输入；进模型上下文的那一份在会话历史里，
	// 这里不 Inject，避免同一条观察被喂两次。
	if obs := clip(toolObservations(ctx.LS), toolObsMaxChars); obs != "" {
		out = obs
	}
	// 工具观察回读日志：这是模型下一轮真正看到的东西，也是「工具到底报了成功还是失败」的唯一日志出口。
	// 此前它只进会话历史，日志里只有 [tools←返回] 完成 —— 工具悄悄返回「发送失败: …」时，
	// 从日志完全看不出，排查只能靠猜。
	traceLog.Infof("[tools←观察] worker=%s run=%s node=%s(%s) %s",
		ctx.Run.WorkerID, ctx.Run.ID, ctx.Node.ID, ctx.Node.Type, preview(out, previewText))
	ctx.SetLastOutput(out)
	ctx.MarkDone(out)
	return out, "passed", nil
}

// toolObsMaxChars 工具观察写回 lastOutput 的总长上界（rune）。
// 单条观察在 agent 层已按 toolOutputLimit 截断，这里只兜「一轮并行多个工具」的总量：
// 上界过大会把 node_run 行和下游摘要输入推到数万字符，过小则丢掉多个工具的结果。
const toolObsMaxChars = 8000

// toolObservations 读取最近一次 ToolStep 回喂给模型的工具观察原文。
// 走 agentsvc.ToolObservationReader 能力探测（接口声明在 agent/services，生产实现侧有编译期断言）：
// 探测不到（测试桩）时返回空串，调用方回落到旧口径（透传上游输出），零破坏。
func toolObservations(ls agentsvc.LoopSession) string {
	r, ok := ls.(agentsvc.ToolObservationReader)
	if !ok {
		return ""
	}
	return r.LastToolObservations()
}
