package handler

import (
	"sort"
	"strconv"
	"strings"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// roundTraces 回看某会话（可选 traceId / taskId）的逐轮调用追踪，正序便于前端按轮渲染。
// 同时返回 node_runs（步骤轨迹），前端可直接按节点分组渲染树形结构。
// taskId 视角按任务链过滤：任务行点的明细可能落在子任务（评审修订）上，
// 此处经 tasks.root_task_id 解析到根任务并展开整链（workerId + sessionId + rootTaskId 三维过滤），
// round_traces / node_runs / chat_events 轨迹行三处统一按链过滤，避免子任务视角丢数据。
func (h *WorkerQueryHandler) roundTraces(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	traceID := c.QOr("traceId", c.Q("trace_id"))
	taskID := c.QOr("taskId", c.Q("task_id"))
	// 任务链展开：根任务自身 root 即自身；历史数据 root 为空时 RootTaskID 回退自身。
	chain := []string{}
	if taskID != "" {
		root := h.owner.tasks.RootTaskID(taskID)
		chain = h.owner.tasks.ListChain(root)
		if len(chain) == 0 {
			chain = h.owner.tasks.ChainFromRoot(taskID)
		}
		if len(chain) == 0 {
			chain = []string{taskID}
		}
	}
	limit := c.QInt("limit", 200)
	var list []*daosvc.RoundTrace
	var err error
	if len(chain) > 0 {
		list, err = h.owner.conversations.ListRoundTracesByTasks(sid, traceID, chain, limit)
	} else {
		list, err = h.owner.conversations.ListRoundTraces(sid, traceID, "", limit)
	}
	if err != nil {
		rethrow(err, "列出逐轮追踪失败")
	}
	arr := jsonx.NewArray()
	for _, t := range list {
		arr.Add(t.ToJSON())
	}

	// 同时返回 node_runs（按会话 ID 查询），前端直接用于按节点分组渲染
	var nrs []*loopdao.LoopNodeRun
	// taskByRun：run → 所属任务。agentloop_node_runs 不存 task_id，任务链视角下前端要靠它
	// 把「本任务的最新请求」从整条链里择出来（调试弹窗），否则评审/修订任务的请求会串台。
	taskByRun := map[string]string{}
	if h.owner.loopEngine != nil {
		if len(chain) > 0 {
			// 任务链视角：经 runs.task_id 定位本链各任务的运行，再取其节点运行（按开始时间排序）。
			seenRun := map[string]bool{}
			for _, tid := range chain {
				runs, rerr := h.owner.loopEngine.Runs().ListByTaskID(tid)
				if rerr != nil {
					continue
				}
				for _, r := range runs {
					if r == nil || seenRun[r.ID] {
						continue
					}
					seenRun[r.ID] = true
					taskByRun[r.ID] = tid
					rs, rerr2 := h.owner.loopEngine.NodeRuns().ListByRun(r.ID)
					if rerr2 != nil {
						continue
					}
					nrs = append(nrs, rs...)
				}
			}
			sort.Slice(nrs, func(i, j int) bool {
				if nrs[i].StartedAt != nrs[j].StartedAt {
					return nrs[i].StartedAt < nrs[j].StartedAt
				}
				return nrs[i].ID < nrs[j].ID
			})
		} else {
			nrs, err = h.owner.loopEngine.NodeRuns().ListBySessionID(sid)
		}
	}
	if err != nil {
		// 查询失败不阻塞主流程，nodeRuns 为空数组即可
		nrs = nil
	}

	var nodeRunsArr jsonx.Array
	if len(nrs) > 0 {
		// agent loop 画布引擎已产出结构化 node_runs（含 judge / requestJson / responseJson / 计时等），优先使用
		// 节点名称回填：agentloop_node_runs 只存 nodeId，画布节点名（taskDesc）存在 agentloop_nodes；
		// 节点执行明细标题要求显示节点名而非「xx节点」类型标签，此处按当前画布 join 回填
		// （历史已改名/删除的节点查不到，回退前端类型标签）。
		nameByNode := map[string]string{}
		if h.owner.loopEngine != nil {
			if nodes, nerr := h.owner.loopEngine.Nodes().ListByWorker(w.ID); nerr == nil {
				for _, n := range nodes {
					if n != nil && strings.TrimSpace(n.TaskDesc) != "" {
						nameByNode[n.ID] = strings.TrimSpace(n.TaskDesc)
					}
				}
			}
		}
		nodeRunsArr = jsonx.NewArray()
		for _, nr := range nrs {
			o := nodeRunObject(nr)
			if nm, ok := nameByNode[nr.NodeID]; ok {
				o.Put("name", nm)
			}
			if tid, ok := taskByRun[nr.RunID]; ok {
				o.Put("taskId", tid)
			}
			nodeRunsArr.Add(o)
		}
	} else if traceRows, e := h.traceRowsForChain(sid, chain); e == nil && len(traceRows) > 0 {
		// 内置 loop（画布未启用）不写 agentloop_node_runs，但两类 loop 都会写 chat_events 执行轨迹行
		// （trace_node / trace_output / trace_edge）。据此重建与 renderNodeTree 兼容的 nodeRuns，
		// 使「节点执行明细」对任意会话都统一渲染为节点实例树，而不是退化为旧平铺卡片。
		nodeRunsArr = buildNodeRunsFromTraceRows(traceRows)
		// 轨迹重建的节点树不依赖 round_traces 的「按 model 节点序」映射（两类 loop 的 round_traces 条数与
		// trace_node 条数并不一致），置空避免 model 节点错配提交消息/工具，造成展示错乱。
		arr = jsonx.NewArray()
	}

	result := jsonx.NewObject()
	result.Put("roundTraces", arr)
	result.Put("nodeRuns", nodeRunsArr)
	c.Ok(result)
	return nil
}

// traceRowsForChain 取执行轨迹行：任务链视角按链过滤（root_task_id 展开），整会话视角取全部。
func (h *WorkerQueryHandler) traceRowsForChain(sid string, chain []string) ([]*daosvc.MessageRow, error) {
	if len(chain) > 0 {
		return h.owner.conversations.ListTraceRowsByTasks(sid, chain)
	}
	return h.owner.conversations.ListTraceRows(sid)
}

// flattenTraceOutput 把 tools 节点 _tv 信封的 trace_output content 展开为 modal 可读文本：
// tool 段 → 「工具名（成功/失败）\n结果」，text 段 → 原样；非信封（纯文本/旧数据）原样返回。
// modal 是纯文本视图，不该看到为聊天区折叠卡设计的 JSON。
func flattenTraceOutput(content string) string {
	if content == "" {
		return ""
	}
	env := jsonx.ParseObject(content)
	if env == nil || env.Int("_tv") != 1 {
		return content
	}
	items := env.Arr("items")
	parts := make([]string, 0, items.Size())
	for i := 0; i < items.Size(); i++ {
		it := items.Obj(i)
		switch it.Str("kind") {
		case "tool":
			head := it.Str("name")
			if head == "" {
				head = "tool"
			}
			if it.Has("ok") && !it.Bool("ok") {
				head += "（失败）"
			} else {
				head += "（成功）"
			}
			if out := it.Str("output"); out != "" {
				parts = append(parts, head+"\n"+out)
			} else {
				parts = append(parts, head)
			}
		default:
			if t := it.Str("text"); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

// buildNodeRunsFromTraceRows 从 chat_events 执行轨迹行重建与前端 renderNodeTree 兼容的 nodeRuns 数组。
// 节点类型无法从 guid 解析（内置 loop 的 guid 中段 nodeId 为不透明 id），故按 Name 推断；
// 分支节点以「是否存在 trace_edge 子行」为权威判定。
func buildNodeRunsFromTraceRows(rows []*daosvc.MessageRow) jsonx.Array {
	arr := jsonx.NewArray()
	outputs := map[string][]string{} // 节点 guid -> trace_output 文本片段
	edges := map[string][]string{}   // 分支节点 guid -> trace_edge（已选分支）文本
	for _, r := range rows {
		if r == nil {
			continue
		}
		switch r.Role {
		case daosvc.RoleTraceOutput:
			if r.ParentID != "" {
				if flat := flattenTraceOutput(r.Content); flat != "" {
					outputs[r.ParentID] = append(outputs[r.ParentID], flat)
				}
			}
		case daosvc.RoleTraceEdge:
			if r.ParentID != "" {
				edges[r.ParentID] = append(edges[r.ParentID], r.Content)
			}
		}
	}

	curRound := 0 // 每轮一次模型调用 = 一轮；非模型节点沿用最近一轮的 round
	for _, r := range rows {
		if r == nil || r.Role != daosvc.RoleTraceNode {
			continue
		}
		hasEdge := len(edges[r.Guid]) > 0
		nt := inferTraceNodeType(r.Name, hasEdge)
		if nt == "model" {
			curRound++
		}
		outText := strings.Join(outputs[r.Guid], "\n\n")

		o := jsonx.NewObject()
		o.Put("nodeType", nt)
		// 节点名称：内置 loop 的轨迹行 Name（如「模型思考」「是否调用工具」「执行工具」）
		// 即为该执行节点的可读名称；画布引擎路径由 LoopNodeRun.Name 提供，此处为空则前端回退到类型标签。
		if r.Name != "" {
			o.Put("name", r.Name)
		}
		o.Put("status", traceStatusToNodeRunStatus(r.Status))
		o.Put("round", curRound)
		if outText != "" {
			o.Put("output", outText)
		}
		// 分支节点：路由决策来自 trace_edge（已选分支：<label> <reason>）
		if nt == "branch" && hasEdge {
			o.Put("responseJson", parseBranchDecision(edges[r.Guid][len(edges[r.Guid])-1]))
		}
		// 判定类节点：尝试从产出文本「判定：通过 · 分数 N · 问题…」解析三态
		if (nt == "judge" || nt == "validate" || nt == "e2e") && outText != "" {
			if j := parseJudgeTextToJSON(outText); j != nil {
				o.Put("judge", j)
			}
		}
		arr.Add(o)
	}
	return arr
}

// inferTraceNodeType 由执行轨迹行的 Name 推断节点类型。
// 分支节点以「存在 trace_edge 子行」为最高优先级（"是否调用工具" 等分支名也含「工具」二字，须先于 tools 命中）。
func inferTraceNodeType(name string, hasEdge bool) string {
	if hasEdge {
		return "branch"
	}
	switch {
	case strings.Contains(name, "模型") || strings.Contains(name, "思考"):
		return "model"
	case strings.Contains(name, "执行") && strings.Contains(name, "工具"):
		return "tools"
	case strings.Contains(name, "工具"):
		return "tools"
	case strings.Contains(name, "判断") || strings.Contains(name, "评估") || strings.Contains(name, "验证"):
		return "judge"
	case strings.Contains(name, "结束") || strings.Contains(name, "最终"):
		return "end"
	case strings.Contains(name, "开始"):
		return "start"
	case strings.Contains(name, "调用"):
		return "branch"
	}
	return "model"
}

func traceStatusToNodeRunStatus(s int) string {
	if s == daosvc.TraceRunning {
		return "running"
	}
	return "done"
}

// parseBranchDecision 解析「已选分支：<label> <reason>」为 {label, reason}。
func parseBranchDecision(text string) jsonx.Object {
	o := jsonx.NewObject()
	t := strings.TrimSpace(strings.TrimPrefix(text, "已选分支："))
	if i := strings.IndexAny(t, " \t（("); i >= 0 {
		o.Put("label", strings.TrimSpace(t[:i]))
		o.Put("reason", strings.TrimSpace(t[i:]))
	} else if t != "" {
		o.Put("label", t)
	}
	return o
}

// parseJudgeTextToJSON 解析「判定：通过 · 分数 N · 问题1；问题2」为 {pass, score, issues}。
// 解析失败返回 nil（交由前端按纯文本 output 展示）。
func parseJudgeTextToJSON(text string) jsonx.Object {
	if !strings.HasPrefix(text, "判定：") {
		return nil
	}
	body := strings.TrimPrefix(text, "判定：")
	o := jsonx.NewObject()
	var pass bool
	switch {
	case strings.HasPrefix(body, "通过"):
		pass = true
	case strings.HasPrefix(body, "未通过"):
		pass = false
	default:
		return nil
	}
	o.Put("pass", pass)
	// 分数：定位「分数」后第一个数字段
	if i := strings.Index(body, "分数"); i >= 0 {
		rest := strings.TrimSpace(body[i+len("分数"):])
		fields := strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == '·' || r == '；' || r == ';' })
		for _, f := range fields {
			if n, ok := parseLeadingFloat(f); ok {
				o.Put("score", n)
				break
			}
		}
	}
	// 问题：定位「·」后分号分隔的列表
	if i := strings.Index(body, "·"); i >= 0 {
		var issues []string
		for _, p := range strings.Split(body[i+len("·"):], "；") {
			p = strings.TrimSpace(p)
			if p != "" {
				issues = append(issues, p)
			}
		}
		if len(issues) > 0 {
			a := jsonx.NewArray()
			for _, it := range issues {
				a.Add(it)
			}
			o.Put("issues", a)
		}
	}
	return o
}

func parseLeadingFloat(s string) (float64, bool) {
	var i int
	for i < len(s) && (s[i] == '-' || s[i] == '+' || (s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, false
	}
	return f, true
}
