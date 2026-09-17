package nodes

import (
	"encoding/json"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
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

// artifactPath 从工具调用参数里提取被写入文件的绝对路径，供产出清单收集。
// write_file / search_replace 以顶层 "path" 字段给出目标文件；create_files 结构各异，
// 这里只尽力解析顶层 "path"，解析失败返回空（不影响主流程，E2E 仍可经 file:// 兜底）。
func artifactPath(c model.ToolCall) string {
	var m struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(c.Arguments), &m); err != nil {
		return ""
	}
	return strings.TrimSpace(m.Path)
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
	for _, c := range calls {
		if isArtifactTool(c.Name) {
			ctx.MarkArtifactProduced()
			// P0+P1：把写文件类工具实际写入的路径追加进产出清单，
			// 供 E2E 节点把测试对象从「上游输出文本」升级为「真实文件清单」。
			if p := artifactPath(c); p != "" {
				ctx.AppendArtifact(p)
			}
			break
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
	ctx.MarkDone(out)
	return out, "passed", nil
}
