package handler

import (
	"strings"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// attachTraceRows 把执行轨迹行（chat_events 的 trace_node / trace_output / trace_edge）按轮注入到
// 「产生它的那一轮」的 assistant 消息上，字段名 traceRows；并标 round / roundTotal，
// 供前端按轮渲染（与运行期实时轨迹的「第 N / M 轮」分隔对齐）。
//
// 轮次按 traceRounds 推导：优先用轨迹行的 round 列（按「一次节点执行」归组取组内最大值，
// 修掉同一次执行「节点行 N-1 / 输出行 N」的错位），整段 round 全为 0 的历史数据才退回
// 「按执行顺序推导」（assignTraceRounds）。
//
// 之所以不能只靠顺序推导：它假设「入口节点每轮重新执行，其名字重出现即新一轮」，而意图路由
// 画布的入口节点（意图识别）只在第 1 轮跑一次，第 2 轮起从下游节点进入 —— 名字永不重现，
// 整段轨迹被并成一轮，刷新后所有轮次的节点挤进第一条 assistant 之下（用户看到的「刷新后渲染
// 明显不对」）。
//
// 一次 loop 每轮模型调用 = 一条 assistant 消息（loop_session.ModelStep 每轮 AppendAssistant），
// 故切出的第 k 轮轨迹挂到该 task 第 k 条 assistant。
//
// 刷新分页后传进来的 rows 只是**一页**，而这一页的行数有硬天花板（DAO ListHistoryTailPage），
// 一轮的行多到装不进一页时页边界就从中间把它切开。于是「第 k 轮」不再等于「页内该 task 的第 k 条
// assistant」，要平移到本段窗口的第 k-r0+1 条：r0 = 窗口第一条 assistant 全局是第几轮，
// 由 roundBaseAt 按时间锚定算出。整轮都在页内时 r0 恒为 1，归属与对齐整轮时代逐字相同。
// assistant 少于轮次说明最后一轮仍在执行中
// （其 assistant 要等该轮模型调用完成才落库），该轮轨迹行直接舍弃不挂——溢出并入最后一条会让
// 进行中轮次的 running 节点错挂到上一轮消息末尾（刷新后多出灰色「模型思考」）。
//
// 刷新渲染口径（与运行期实时轨迹一致）：同一任务内非正文内容（tool 结果 / notice 等）都收进执行轨迹节点
// 之下，不再作为独立气泡重复渲染。故给这些同任务消息打 bundled 标记（用户消息与每条 assistant 不打——
// 用户提问与每轮 assistant 必须保留可见），前端 renderHistory 据此跳过。
func (h *WorkerHandler) attachTraceRows(sid string, rows []*daosvc.MessageRow, arr jsonx.Array) {
	if sid == "" || len(rows) == 0 {
		return
	}
	traceRows, err := h.conversations.ListTraceRows(sid)
	if err != nil || len(traceRows) == 0 {
		return
	}
	// 每条消息的 taskId，以及每个任务内 assistant 消息的下标序列（按序，第 k 个 = 该 task 第 k 轮）。
	// rows 与 arr 同源同序（arr 由 rows 逐项 ToJSON 构建），下标一一对应。
	msgTask := make([]string, len(rows))
	assistantIdxs := map[string][]int{} // task -> 该任务内 assistant 消息下标（升序）
	for i, r := range rows {
		if i >= arr.Size() {
			continue
		}
		msgTask[i] = r.TaskID
		if r.Role == "assistant" {
			assistantIdxs[r.TaskID] = append(assistantIdxs[r.TaskID], i)
		}
	}
	// 按 task 归组轨迹行（ListTraceRows 已 ORDER BY seq，组内即执行先后）。
	byTask := map[string][]*daosvc.MessageRow{}
	var taskOrder []string
	for _, t := range traceRows {
		if t.TaskID == "" {
			continue
		}
		if _, ok := byTask[t.TaskID]; !ok {
			taskOrder = append(taskOrder, t.TaskID)
		}
		byTask[t.TaskID] = append(byTask[t.TaskID], t)
	}
	hasTrace := map[string]bool{} // task -> 是否带轨迹行（仅这些任务需要 bundled 折叠）
	if len(taskOrder) == 0 {
		// 退化路径：轨迹行缺失 task_id → 全部挂到「最后一条 assistant 所属任务」（单块，无轮次）。
		all := jsonx.NewArray()
		for _, t := range traceRows {
			all.Add(t.ToJSON())
		}
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].Role == "assistant" && rows[i].TaskID != "" {
				idxs := assistantIdxs[rows[i].TaskID]
				if k := idxs[len(idxs)-1]; k < arr.Size() {
					arr.Obj(k).Put("traceRows", all)
				}
				break
			}
		}
		return
	}
	// 逐 task 切轮 → 挂到对应轮的 assistant 消息，并标 round / roundTotal。
	//
	// 切轮前先按 run 切成连续段（splitTraceRuns）：一个 task 可被多次运行共享（杀进程后重跑、
	// 「继续」再启），每次运行的 round 各自从 1 起。整 task 一次性稠密映射会把 run2 的
	// 「第 1 轮」并进 run1 的第 1 轮 —— run2 的轨迹行错挂到 run1 早期消息，而 run2 末轮
	// assistant 收不到任何轨迹行，退化到平铺渲染（「（请求调用工具）」+ 裸工具卡 + 裸推理行，
	// 即「非正文消息没挂在节点下」的根因）。段的 assistant 窗口按时间切：段的建行帧先于该 run
	// 任何 assistant 落库，下一 run 的首行又晚于上一 run 已落库的全部 assistant。
	for _, tid := range taskOrder {
		trs := byTask[tid]
		idxs := assistantIdxs[tid]
		if len(idxs) == 0 {
			continue
		}
		segs := splitTraceRuns(trs)
		targets := map[int]jsonx.Array{}
		targetRound := map[int]int{}
		targetTotal := map[int]int{}
		var targetOrder []int
		pi := 0 // assistant 消费指针：窗口按段时间单调切分，不回头
		for si, seg := range segs {
			next := len(idxs)
			if si+1 < len(segs) && segs[si+1].start > 0 {
				for j := pi; j < len(idxs); j++ {
					if rows[idxs[j]].CreatedAt >= segs[si+1].start {
						next = j
						break
					}
				}
			}
			win := idxs[pi:next]
			pi = next
			rounds := traceRounds(seg.rows) // 段内轮次（与 seg.rows 同序、1 起）
			// r0 = 本段窗口第一条 assistant 在本 run 里的轮号（页从一轮中间切开时 >1）。
			// 窗口为空时不必算：下面每个 k 都 >= len(win)=0，整段照旧全部舍弃。
			r0 := 1
			if len(win) > 0 {
				if base := roundBaseAt(seg.rows, rounds, rows[win[0]].CreatedAt); base > r0 {
					r0 = base
				}
			}
			// 轮次 → 目标 assistant；targetRound 记该消息承载的首轮号。
			// 段内进行中的轮次（k 超出本段窗口）直接舍弃、**不再溢出并入最后一条**：任务的
			// assistant 在 ModelStep 完成模型调用后才落库（AppendAssistant），正在执行的第 N 轮
			// 此刻只有 N-1 条 assistant —— 若并入最后一条，刷新后「正在执行的下一轮 running 节点」
			// 会错挂到上一轮消息末尾（表现为执行工具后多出一个灰色的「模型思考」节点，正是
			// 「刷新数据多出一个模型思考」问题的根因）。舍弃后该轮轨迹随其 assistant 落库自然归位。
			segOrderStart := len(targetOrder)
			total := 0
			for i, t := range seg.rows {
				if rounds[i] > total {
					total = rounds[i]
				}
				k := rounds[i] - r0
				if k < 0 {
					continue // 该轮那条 assistant 在更旧的一页里：由那一页挂，这里挂不上也不该挂
				}
				if k >= len(win) {
					continue // 本段进行中/未落库轮次：舍弃，防错挂上一轮
				}
				ti := win[k]
				a := targets[ti] // 注意：jsonx.Array.Add 是指针接收者，取出后须写回 map
				if a == nil {
					a = jsonx.NewArray()
					targetOrder = append(targetOrder, ti)
					targetRound[ti] = rounds[i]
				}
				a.Add(t.ToJSON())
				targets[ti] = a
			}
			// 分母按「本次运行」计：与运行期实时轨迹的「第 N / M 轮」同口径（run 重启即重新计数）。
			for _, ti := range targetOrder[segOrderStart:] {
				targetTotal[ti] = total
			}
		}
		hasTrace[tid] = true
		for _, ti := range targetOrder {
			if ti >= arr.Size() {
				continue
			}
			obj := arr.Obj(ti)
			obj.Put("traceRows", targets[ti])
			obj.Put("round", targetRound[ti])
			obj.Put("roundTotal", targetTotal[ti])
		}
	}
	// 同任务内非用户、非 assistant 消息（tool 结果 / notice 等）折叠进轨迹节点，不再作为独立气泡重复渲染；
	// 用户消息与每条 assistant（含各轮）保留可见。
	for j := 0; j < len(msgTask) && j < arr.Size(); j++ {
		tid := msgTask[j]
		if tid == "" || !hasTrace[tid] {
			continue
		}
		if rows[j].Role == "user" || rows[j].Role == "assistant" {
			continue
		}
		arr.Obj(j).Put("bundled", true)
	}
}

// traceRunSeg 一段连续同 run 的轨迹行。start = 段首行 CreatedAt，切 assistant 窗口的时间锚。
type traceRunSeg struct {
	key   string
	start int64
	rows  []*daosvc.MessageRow
}

// splitTraceRuns 把一个任务的轨迹行按 runId 切成连续段。
// 单 run（存量数据与绝大多数场景）= 1 段，行为与旧版整段处理完全一致。
// 只按「连续」分组不按 runId 全聚合：chat_events 按 seq 即执行先后，同一 run 的行本就相邻；
// 万一出现交错（异常数据）也只是多切一段，不会把远端时间的行并进来。
func splitTraceRuns(trs []*daosvc.MessageRow) []traceRunSeg {
	var segs []traceRunSeg
	for _, t := range trs {
		key := runOfTraceRow(t)
		if n := len(segs); n > 0 && segs[n-1].key == key {
			segs[n-1].rows = append(segs[n-1].rows, t)
			continue
		}
		segs = append(segs, traceRunSeg{key: key, start: t.CreatedAt, rows: []*daosvc.MessageRow{t}})
	}
	return segs
}

// runOfTraceRow 取轨迹行所属的 runId：执行 guid 形如 runId:nodeId:step，
// 输出子行 = 节点 guid + ":out"、分支子行 = +":edge"，前缀同属一个 run；子行亦可经 parent_id 回溯。
// 无冒号（遗留/异常行）时整串即键：相邻同行者仍归一段，不误拆。
func runOfTraceRow(r *daosvc.MessageRow) string {
	g := r.Guid
	if g == "" {
		g = r.ParentID
	}
	if i := strings.IndexByte(g, ':'); i > 0 {
		return g[:i]
	}
	return g
}

// roundBaseAt 返回「窗口第一条 assistant 是本 run 的第几轮」，即映射要平移的量 r0。
//
// 锚点用时间，因为只有时间能跨过页边界：一条 assistant 在它那轮的模型调用之后才落库，而下一轮
// 的首枚轨迹行又在它之后 —— 于是 a_1 < c_1 <= c_1、 a_2 < c_2 …（a=轮首轨迹行、c=assistant）
// ⇒ 严格早于 win[0] 那条 assistant 的轮数，恰好就是 win[0] 自己的轮号。
//
// 比较刻意用**严格小于**：同一毫秒里更常见的是「上一条 assistant 刚落库、下一轮就开跑」（c_r 与 a_{r+1}
// 同毫秒），用 <= 会把 win[0] 多算一轮，轨迹整体往后串一格。反方向（a_r 与 c_r 同毫秒 = 一轮跑完不足
// 1ms）要求那一轮的模型调用在 1ms 内返回，真机上不成立；测试夹具要覆盖切开的那一页时必须自己写入
// 互不相同的 CreatedAt，别拿 tight loop 里的同一个毫秒值当证据。
// 返回 0（锚点全不早于 win[0]）由调用方兜成 1，即退回对齐整轮时代的归属。
func roundBaseAt(segRows []*daosvc.MessageRow, rounds []int, assistantCreatedAt int64) int {
	seen := map[int]bool{}
	n := 0
	for i, r := range segRows {
		if i >= len(rounds) || seen[rounds[i]] {
			continue // 只认每轮的首枚轨迹行：它就是那一轮的起点时间
		}
		seen[rounds[i]] = true
		if r.CreatedAt > 0 && r.CreatedAt < assistantCreatedAt {
			n++
		}
	}
	return n
}

// traceRounds 给一段轨迹行切轮（返回与入参同序、1 起的轮次）。
//
// 首选 round 列，但**按「一次节点执行」归组取组内最大值**：一次执行 = trace_node 行自身的 guid，
// 其输出/分支子行用 parent_id 指回它。之所以要取最大值而不是逐行照抄，是因为引擎的 running
// node_run 帧先于 ROUND 帧下发（ROUND 在 loop_session.ModelStep 开头才发），录制器按事件顺序打
// round，于是同一次执行的「节点行」拿到上一轮的号、「输出行」才拿到本轮号（实测：任务处理
// 节点行 round=0、其输出行 round=1）。组内取最大即该执行真正所属的轮次；首个模型调用之前的
// 节点（意图识别等）整组都是 0，归入第 1 轮。
//
// round 列全为 0（历史数据，或录制器没收到 ROUND 帧）时退回执行顺序推导 assignTraceRounds。
// 但反过来**不能**无条件只用顺序推导：意图路由画布下它会把整段并成一轮，
// 见 TestAttachTraceRows_IntentRouterRounds。
func traceRounds(rows []*daosvc.MessageRow) []int {
	execKey := func(r *daosvc.MessageRow) string {
		if r.ParentID != "" {
			return r.ParentID
		}
		return r.Guid
	}
	maxRound := map[string]int{}
	for _, r := range rows {
		if k := execKey(r); r.Round > maxRound[k] {
			maxRound[k] = r.Round
		}
	}
	// 首次出现序 → 稠密轮次：round 列理论上可能跳号（中途取消、节点被跳过），而目标 assistant
	// 是按「第 k 轮 = 该任务第 k 条 assistant」定位的，跳号会让轨迹错挂到更晚的消息下。
	dense := map[int]int{}
	out := make([]int, len(rows))
	seen := false
	for i, r := range rows {
		v := maxRound[execKey(r)]
		if v <= 0 {
			v = 1 // 本轮之前的节点（意图识别）：0 归入第 1 轮
		} else {
			seen = true
		}
		if _, ok := dense[v]; !ok {
			dense[v] = len(dense) + 1
		}
		out[i] = dense[v]
	}
	if !seen {
		return assignTraceRounds(rows)
	}
	return out
}

// assignTraceRounds 按执行顺序把一段连续轨迹行切成若干轮，返回与入参同序的轮次（1 起）。
//
// 依据：agent loop 每轮都从「入口节点」重新执行，故轨迹行里「首个 trace_node 的名字」每次
// 重新出现即进入新的一轮；同一节点在同一次执行内的重试复用同一 guid、不产生新 trace_node 行，
// 因此不会把一次执行误切成两轮。（start/end 不入轨迹，故首行必为真实入口节点。）
//
// ⚠️ 只在 round 列全为 0 时兜底用：它假设「入口节点每轮都重跑」，对**意图路由画布不成立** ——
// 意图识别只在第 1 轮执行，第 2 轮起从下游节点进入，于是入口名永不重现，整段轨迹会被并成
// 一轮（表现为刷新后所有轮次的节点挤进第一条 assistant 的一个轨迹块）。
func assignTraceRounds(rows []*daosvc.MessageRow) []int {
	firstName := ""
	for _, t := range rows {
		if t.Role == daosvc.RoleTraceNode && t.Name != "" {
			firstName = t.Name
			break
		}
	}
	out := make([]int, len(rows))
	round := 1
	seenFirst := false
	for i, t := range rows {
		if firstName != "" && t.Role == daosvc.RoleTraceNode && t.Name == firstName {
			if seenFirst {
				round++
			} else {
				seenFirst = true
			}
		}
		out[i] = round
	}
	return out
}
