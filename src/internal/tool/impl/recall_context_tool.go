package impl

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// recallContextTool 召回工具：把「被截断 / 被 prune / 被压缩掉」的历史工具输出**原文**取回来。
//
// 为什么需要它（根因）：上下文副仓（context_archives）在截断之前存了完整原文（防失忆 C1），
// 但此前唯一的出口是「每轮按用户提问被动注入 [召回记忆]」。于是当**模型**自己发现
// 「我看到的这条结果是残缺的」时，上下文里给它的指引是「用相同参数重新调用该工具」
// ——对 read_file/grep 尚可，对 npm test / git commit / write_file 这类不幂等调用根本不成立：
// 重跑要么改变更态，要么根本复现不出当时的输出。本工具让那段原文变成**可寻址**的，
// 且是纯读取：不会重新执行任何命令。
//
// 寻址键就是模型已经看到的标识：占位符里的 callId、召回块里的「第 N 次工具调用」＝副仓 seq。
type recallContextTool struct {
	*services.BaseTool
	maxTokens    int
	snippetChars int
	maxItems     int
}

// 兜底口径与 ai.context.recallMaxTokens / recallSnippetChars / recallMaxItems 的默认值保持一致。
// ⚠️ 这三枚常量只是「拿不到配置时」的退路，**不是**召回引擎的那三颗默认值：
// 引擎侧（buildmessage.withDefaults）也有一套 6/4000/900，两处同形意味着
// 「本工具把某个字段写成字面量」在默认态与「读了配置」完全一样，编译期与测试期都不出声。
// 第 8 轮实测的就是这个形状：maxItems 曾经写死在 search() 里，面板把它调到 2，
// 被动注入照减、模型主动 query 仍一次拿回 6 条。执法点见 recall_knob_wiring_test.go。
const (
	defaultRecallMaxTokens    = 4000
	defaultRecallSnippetChars = 900
	defaultRecallMaxItems     = 6
	// recallDefaultLines / recallMaxLinesCap 单次默认与最多返回的行数。
	// 封顶是必需的：模型传 max_lines=10^9 配一条 30 万字符的存档，等于把刚省下的窗口再吃回去。
	recallDefaultLines = 400
	recallMaxLinesCap  = 2000
)

// NewRecallContextTool 构造召回工具。cfg 为空（无配置冒烟）时退回与默认配置一致的口径。
func NewRecallContextTool(cfg config.ConfigService) *recallContextTool {
	maxTokens, snippetChars, maxItems := defaultRecallMaxTokens, defaultRecallSnippetChars, defaultRecallMaxItems
	if cfg != nil {
		if v := cfg.ContextRecallMaxTokens(); v > 0 {
			maxTokens = v
		}
		if v := cfg.ContextRecallSnippetChars(); v > 0 {
			snippetChars = v
		}
		if v := cfg.ContextRecallMaxItems(); v > 0 {
			maxItems = v
		}
	}
	return &recallContextTool{
		BaseTool: services.NewBaseTool("recall_context",
			"取回本会话**较早轮次被截断或被清理掉**的那次工具调用的完整原文。"+
				"当上下文里出现「[已清理]」「输出已截断」标记、而你需要那段结果的完整内容时用本工具——"+
				"它是纯读取，**不会重新执行任何命令**（对 npm test / git commit / write_file 这类不可重放的调用尤其重要）。"+
				"寻址三选一：call_id（清理标记里给的 callId）、seq（召回块里标的「第 N 次工具调用」）、query（按关键词检索）。"+
				"原文很长时用 offset_line / max_lines 分段读。",
			true, "context",
			services.Schema(services.Obj(
				"call_id", services.Str("要取回的那次工具调用的 id（[已清理] 标记里给出的 callId）"),
				"seq", services.Num("要取回的是第几次工具调用（召回块里标的「第 N 次工具调用」）"),
				"query", services.Str("按关键词检索历史工具输出（call_id / seq 都没给时用）"),
				"tool_name", services.Str("只看该工具的结果：与 query 组合可收窄范围，单独给则取该工具最近一次"),
				"offset_line", services.Num("从第几行开始返回原文，1 开始，默认 1"),
				"max_lines", services.Num("最多返回多少行，默认 400、上限 2000"),
			))),
		maxTokens: maxTokens, snippetChars: snippetChars, maxItems: maxItems,
	}
}

func (t *recallContextTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	dao := ctx.ConversationDao()
	if dao == nil {
		// 软失败而非 error：副仓不可用不该把这次工具调用判死，模型据此改走「重新调用原工具」即可。
		return "召回不可用：本会话未接持久层，上下文副仓（context_archives）不可读。请改用相同参数重新调用原工具获取。", nil
	}
	sid := ctx.SessionID()
	if strings.TrimSpace(sid) == "" {
		return "召回不可用：当前会话 id 为空，无法定位这些存档属于哪个会话。", nil
	}
	rows, err := dao.ListArchive(sid, 0)
	if err != nil {
		return "读取上下文副仓失败: " + err.Error(), nil
	}
	if len(rows) == 0 {
		return "本会话没有历史存档（ai.context.archiveEnabled 已关闭，或尚无工具输出被截断过）。", nil
	}

	callID := strings.TrimSpace(args.Str("call_id"))
	query := strings.TrimSpace(args.Str("query"))
	toolName := strings.TrimSpace(args.Str("tool_name"))
	seq := args.Int("seq")

	switch {
	case callID != "":
		return t.returnOne(findByCallID(rows, callID), args, "call_id="+callID), nil
	case seq > 0:
		return t.returnOne(findBySeq(rows, seq), args, "seq="+strconv.Itoa(seq)), nil
	case toolName != "" && query == "":
		return t.returnOne(findLatestByTool(rows, toolName), args, "工具 "+toolName+" 的最近一次调用"), nil
	case query != "":
		return t.search(rows, query, toolName), nil
	default:
		return "未指定要召回哪一段。请给 call_id 或 seq（两者都写在被清理标记 / 召回块里），" +
			"或给 query 关键词检索。本会话副仓共 " + strconv.Itoa(len(rows)) + " 条存档。", nil
	}
}

// returnOne 输出一条存档原文（行窗口 + token 预算双重裁剪）。
func (t *recallContextTool) returnOne(row *daosvc.ContextArchiveRow, args jsonx.Object, how string) string {
	if row == nil {
		return "未找到 " + how + " 对应的历史存档。请核对标记里给出的标识，或改用 query 关键词检索。"
	}
	lines := strings.Split(row.Content, "\n")
	total := len(lines)

	from := args.IntOr("offset_line", 1)
	if from < 1 {
		from = 1
	}
	if from > total {
		return row.ToolName + " 的那次输出共 " + strconv.Itoa(total) + " 行，没有第 " +
			strconv.Itoa(from) + " 行。"
	}
	want := args.IntOr("max_lines", recallDefaultLines)
	if want <= 0 {
		want = recallDefaultLines
	}
	want = minInt(want, recallMaxLinesCap)

	to := minInt(from+want-1, total)
	body := t.fitBudget(strings.Join(lines[from-1:to], "\n"), row.ToolName)

	var sb strings.Builder
	sb.WriteString("[历史工具输出原文 · 第 " + strconv.Itoa(row.Seq) + " 次工具调用 · " + row.ToolName + "]\n")
	sb.WriteString("这是**历史**那次调用的存档原文（截断前完整入库），不是本轮新执行的结果。\n")
	sb.WriteString("原始规模：" + strconv.Itoa(row.Size) + " 字符 / " + strconv.Itoa(total) +
		" 行；本次返回第 " + strconv.Itoa(from) + "-" + strconv.Itoa(to) + " 行。")
	if to < total {
		sb.WriteString("（还有 " + strconv.Itoa(total-to) + " 行未返回，用 offset_line=" +
			strconv.Itoa(to+1) + " 继续读）")
	}
	if row.IsError {
		sb.WriteString("\n该次调用含失败信号。")
	}
	if row.ArgsBrief != "" {
		sb.WriteString("\n当时的参数预览：" + row.ArgsBrief)
	}
	sb.WriteString("\n--- 原文 ---\n")
	sb.WriteString(body)
	return sb.String()
}

// fitBudget 把返回正文压进 token 预算。
//
// 裁剪口径**必须**与回喂截断同源（TruncateToolOutput 按工具语义决定保头还是保头+保尾）：
// 召回侧若各写一份，退化的方向几乎必然是纯头部截断，于是「日志尾部才是失败原因」
// 这个已被根治的失效模式会从召回路径重新漏回来。
//
// 字符上限先按 ASCII 口径（4 字/token）从 token 预算换算，再用真实估算迭代收敛——
// CJK 是 1 字≈1 token，一次换算对中文日志偏松，靠循环兜住（最多 4 次，每次减半）。
func (t *recallContextTool) fitBudget(s, toolName string) string {
	mode := buildmessage.ToolTruncateMode(toolName)
	limit := len([]rune(s))
	for limit > 200 && buildmessage.EstimateTokens(buildmessage.TruncateToolOutput(s, limit, mode, 60)) > t.maxTokens {
		limit /= 2
	}
	return buildmessage.TruncateToolOutput(s, limit, mode, 60)
}

// search 按关键词检索副仓，复用软/硬召回引擎；输出与每轮被动注入的 [召回记忆] 同一套文案。
func (t *recallContextTool) search(rows []*daosvc.ContextArchiveRow, query, toolName string) string {
	docs := make([]buildmessage.ArchiveDoc, 0, len(rows))
	for _, r := range rows {
		if toolName != "" && r.ToolName != toolName {
			continue
		}
		docs = append(docs, archiveDoc(r))
	}
	if len(docs) == 0 {
		return "工具 " + toolName + " 在本会话没有历史存档。"
	}
	// visible 传空：模型此刻是**主动**要这段内容，不做「窗口里已有就不再注入」的去重。
	// 三颗旋钮必须**整族**都从构造期读到的配置来（包括条数）：漏掉任意一颗，面板那句
	// 「单次召回……」就只覆盖被动注入那一条出口，而界面上没有任何一处说明这个差别。
	hits := buildmessage.Recall(buildmessage.IndexArchive(docs), query, "", buildmessage.RecallOption{
		MaxItems:     t.maxItems,
		MaxTokens:    t.maxTokens,
		SnippetChars: t.snippetChars,
	})
	if len(hits) == 0 {
		return "按 query 没检索到相关历史输出（共 " + strconv.Itoa(len(docs)) +
			" 条候选）。可改用被清理标记里的 call_id 或召回块里的 seq 精确取回。"
	}
	block, _ := buildmessage.BuildRecallBlock(hits)
	return block
}

// archiveDoc 持久化行 → 召回引擎的文档模型（与 agent 侧 loadArchive 同一映射口径）。
func archiveDoc(r *daosvc.ContextArchiveRow) buildmessage.ArchiveDoc {
	return buildmessage.ArchiveDoc{
		Seq:       r.Seq,
		ToolName:  r.ToolName,
		ArgsBrief: r.ArgsBrief,
		Content:   r.Content,
		Entities:  strings.Fields(r.Entities),
		IsError:   r.IsError,
		Size:      r.Size,
		CreatedAt: r.CreatedAt,
	}
}

func findByCallID(rows []*daosvc.ContextArchiveRow, callID string) *daosvc.ContextArchiveRow {
	for _, r := range rows {
		if r.ToolCallID == callID {
			return r
		}
	}
	return nil
}

func findBySeq(rows []*daosvc.ContextArchiveRow, seq int) *daosvc.ContextArchiveRow {
	for _, r := range rows {
		if r.Seq == seq {
			return r
		}
	}
	return nil
}

// findLatestByTool 该工具**最近**一次调用（按 seq 最大，不依赖 ListArchive 的排序方向）。
func findLatestByTool(rows []*daosvc.ContextArchiveRow, toolName string) *daosvc.ContextArchiveRow {
	var found *daosvc.ContextArchiveRow
	for _, r := range rows {
		if r.ToolName == toolName && (found == nil || r.Seq > found.Seq) {
			found = r
		}
	}
	return found
}
