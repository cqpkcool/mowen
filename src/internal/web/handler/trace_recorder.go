package handler

import (
	"strconv"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 执行轨迹录制器：把 agent loop 的节点执行过程增量落到 chat_events。
//
// 落库形态（chat_events 三类轨迹行）：
//
//	trace_node    每次节点执行一行：name=执行节点名，guid=执行 guid，status=1 正在执行 / 0 执行完成
//	trace_output  该节点的输出内容：parent_id = 执行该节点的 guid（用户要求「输出消息 parentId 指向执行节点」）
//	trace_edge    条件分支命中：parent_id = 命中分支节点的 guid，content = 已选分支 + 判定理由
//
// 增量语义（不依赖运行结束时的整体落库，中途崩溃/被停止也留痕）：
//   - 节点开始执行即写 status=1 的节点行；
//   - 模型节点的流式产出按节流窗口增量写入其输出子行（status 仍为 1），节点完成时补齐尾段并置 0；
//   - 非模型节点（判定/分支/校验/结束）在完成时一次性写入输出子行。
//
// 轨迹行仅供展示与回看，既有聊天消费方（ListChatLog* / LoadChatLog / 评审上下文）按 role 过滤，
// 不会被这些行污染。
type traceRecorder struct {
	conv       daosvc.IConversationDao
	sid        string
	taskID     string
	flushEvery time.Duration

	mu              sync.Mutex
	runID           string                      // 当前运行的 runId（delta 帧不带 runId，需据此补齐 guid）
	nodes           map[string]*traceNodeRecord // guid -> 本次节点执行记录
	lastGuid        map[string]string           // nodeId -> 最近一次执行的 guid（edge_taken 据此定位源节点）
	lastModelGuid   string                      // 最近进入 running 的模型节点 guid（reasoning 事件据此归属）
	currentToolGuid string                      // 当前正在执行的 tools 节点 guid（TOOL_END 据此归属工具结果）
	currentRound    int                         // 当前执行轮次（ROUND 事件驱动，1 起）；每条轨迹行打上此轮次
}

// traceNodeRecord 一次节点执行的落库状态。
type traceNodeRecord struct {
	rowID         string // trace_node 行 id
	name          string // 执行节点名
	nodeType      string
	buf           strings.Builder // 模型流式产出累积
	flushed       int             // 已落库的长度（节流增量用）
	outRowID      string          // trace_output 子行 id（首次 flush 时创建）
	reasonBuf     strings.Builder // 模型节点思维链（reasoning 事件增量累积）
	reasonFlushed bool            // 思维链是否已落库（done/Finish 时一次性回写）
	lastAt        time.Time
	done          bool
}

// newTraceRecorder 构造录制器；conv 为 nil 时所有写入静默跳过（测试/无持久化场景）。
func newTraceRecorder(conv daosvc.IConversationDao, sid, taskID string) *traceRecorder {
	return &traceRecorder{
		conv:       conv,
		sid:        sid,
		taskID:     taskID,
		flushEvery: 500 * time.Millisecond,
		nodes:      map[string]*traceNodeRecord{},
		lastGuid:   map[string]string{},
	}
}

// nodeExecGuid 一次节点执行的唯一标识：runId:nodeId:step。
// 同一节点在多轮反射循环里会重复执行，step（引擎 execCount）保证各次执行互不覆盖。
func nodeExecGuid(runID, nodeID string, step int) string {
	return runID + ":" + nodeID + ":" + strconv.Itoa(step)
}

// OnEvent 记录一帧 agent 事件（非轨迹类事件直接忽略）。
func (r *traceRecorder) OnEvent(e agentsvc.AgentEvent) {
	if r == nil || r.conv == nil {
		return
	}
	switch e.Name {
	case agentsvc.NODE_RUN:
		r.onNodeRun(e.Data)
	case agentsvc.EDGE_TAKEN:
		r.onEdgeTaken(e.Data)
	case agentsvc.DELTA:
		r.onDelta(e.Data)
	case agentsvc.REASONING:
		r.onReasoning(e.Data)
	case agentsvc.TOOL_END:
		r.onToolEnd(e.Data)
	case agentsvc.ROUND:
		r.onRound(e.Data)
	}
}

// onRound agent loop 每轮模型调用前下发（loop_session.ModelStep 递增 s.round 后发出）。
// 记录当前轮次，随后该轮所有节点执行产生的轨迹行（节点/输出/分支）都打上此 round。
//
// 本方法是**兜底**：node_run 帧自带引擎算好的轮次（见 onNodeRun），比这里靠事件时序推断更准。
// ROUND 帧只用于覆盖非 node_run 驱动的轨迹行（reasoning / tool 结果），以及老引擎不发 round
// 字段时的兼容路径。历史数据里 round 恒为 0 或同一次执行内不一致，刷新侧靠
// web/handler.traceRounds 按「一次执行取最大 round」归位，不依赖这里绝对正确。
func (r *traceRecorder) onRound(d jsonx.Object) {
	if d == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if v := d.Int("round"); v > 0 {
		r.currentRound = v
	}
}

func (r *traceRecorder) onNodeRun(d jsonx.Object) {
	if d == nil {
		return
	}
	nodeID := d.Str("nodeId")
	nodeType := d.Str("nodeType")
	if nodeID == "" || nodeType == "start" || nodeType == "end" {
		return // 规则 R1：[开始]/[结束] 节点不渲染、不入轨迹
	}
	runID := d.Str("runId")
	step := d.Int("step")
	guid := nodeExecGuid(runID, nodeID, step)
	name := d.Str("taskDesc")
	if name == "" {
		name = nodeType
	}
	status := d.Str("status")

	r.mu.Lock()
	defer r.mu.Unlock()
	// 帧内 round 是引擎给出的「本次执行所属轮次」，优先于按事件时序维护的 currentRound：
	// ROUND 帧要等 ModelStep 开头才发，比本节点的 running 帧晚一个模型往返，只信 currentRound
	// 会把节点行打成上一轮的号（同一次执行 节点行=0 / 输出行=1），刷新按轮归位因此错位。
	if v := d.Int("round"); v > r.currentRound {
		r.currentRound = v
	}
	if runID != "" {
		r.runID = runID
	}
	rec := r.nodes[guid]
	if status == "running" {
		if rec != nil {
			return
		}
		// 不变量（与 agent loop 顺序单路径执行语义一致）：任意时刻至多一个节点处于「正在执行」。
		// 新节点开始执行前，先把仍处于 running 的旧节点（done 事件丢失 / 边界未清理 / 中途异常）
		// 置为完成并落库，避免刷新后历史轮次的节点残留「呼吸」动效、与当前执行节点同时高亮。
		// 正常流程里旧节点早已在 done 事件里被置为完成（rec.done=true），此处为安全兜底、无副作用。
		for g, old := range r.nodes {
			if g == guid || old.done {
				continue
			}
			old.done = true
			if old.nodeType == "tools" && r.currentToolGuid == g {
				r.currentToolGuid = ""
			}
			if old.nodeType == "model" && r.lastModelGuid == g {
				r.lastModelGuid = ""
			}
			if old.rowID != "" {
				r.conv.UpdateChatLogRow(old.rowID, daosvc.TraceDone, "")
			}
		}
		// 模型节点进入运行：记录为最近模型节点，后续 reasoning 事件据此归属（与 delta 同口径）。
		if nodeType == "model" {
			r.lastModelGuid = guid
		}
		// tools 节点进入运行：记录为当前工具节点，后续 TOOL_END 事件据此归属工具结果。
		if nodeType == "tools" {
			r.currentToolGuid = guid
		}
		// 节点开始执行：status=1（正在执行）
		rowID := r.conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: r.sid, TaskID: r.taskID, Role: daosvc.RoleTraceNode,
			Name: name, Guid: guid, Status: daosvc.TraceRunning, Round: r.currentRound,
		})
		r.nodes[guid] = &traceNodeRecord{rowID: rowID, name: name, nodeType: nodeType, lastAt: time.Now()}
		r.lastGuid[nodeID] = guid
		return
	}
	if rec == nil {
		// 未观测到 running（事件丢失/中途接管）：补一条已完成节点行，保证输出内容仍有归属。
		rowID := r.conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: r.sid, TaskID: r.taskID, Role: daosvc.RoleTraceNode,
			Name: name, Guid: guid, Status: daosvc.TraceRunning, Round: r.currentRound,
		})
		rec = &traceNodeRecord{rowID: rowID, name: name, nodeType: nodeType, lastAt: time.Now()}
		r.nodes[guid] = rec
		r.lastGuid[nodeID] = guid
	}
	if rec.done {
		return
	}
	rec.done = true

	if nodeType == "model" {
		// 流式产出已随 delta 累积；非流式/无 delta 时回退用事件自带的产出兜底。
		if rec.buf.Len() == 0 {
			if out := d.Str("output"); out != "" {
				rec.buf.WriteString(out)
			}
		}
		r.flushOutputLocked(rec, guid, true)
		// 思维链（reasoning 事件增量累积）随节点完成一次性回写节点行，刷新/切会话据此重建「推理」折叠行。
		r.flushReasoningLocked(rec)
	} else {
		// 非模型节点：tools 节点在 running 期间已随 TOOL_END 累积工具结果到 buf；
		// 节点完成时追加节点自身产出（如有），一次性 flush，避免 reset 冲掉已累积的工具结果。
		if text := nodeOutputText(d); text != "" {
			if rec.buf.Len() > 0 {
				rec.buf.WriteString("\n\n")
			}
			rec.buf.WriteString(text)
		}
		if rec.buf.Len() > 0 {
			r.flushOutputLocked(rec, guid, true)
		}
		// tools 节点完成：解除当前工具节点归属。
		if nodeType == "tools" && r.currentToolGuid == guid {
			r.currentToolGuid = ""
		}
	}
	// 节点执行完成：status=0
	if rec.rowID != "" {
		r.conv.UpdateChatLogRow(rec.rowID, daosvc.TraceDone, "")
	}
}

// onDelta 模型节点的流式产出 → 累积并按节流窗口增量写入其输出子行。
func (r *traceRecorder) onDelta(d jsonx.Object) {
	if d == nil || d.Str("nodeType") != "model" {
		return
	}
	text := d.Str("text")
	if text == "" {
		return
	}
	nodeID := d.Str("nodeId")
	if nodeID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	guid := nodeExecGuid(r.runID, nodeID, d.Int("step"))
	rec := r.nodes[guid]
	if rec == nil || rec.done {
		return // 节点行尚未建立或已结束：丢弃该帧（node_run running 必先于 delta 到达）
	}
	rec.buf.WriteString(text)
	if time.Since(rec.lastAt) < r.flushEvery {
		return
	}
	rec.lastAt = time.Now()
	r.flushOutputLocked(rec, guid, false)
}

// onToolEnd 单个工具调用结束 → 把工具结果追加到当前 tools 节点的 trace_output 子行。
// 一个 tools 节点可能执行多个工具调用，结果按到达顺序拼接；刷新时前端据此重建工具节点内容，
// 与实时渲染中 TOOL_END 挂到「执行工具」节点名下的行为保持一致。
func (r *traceRecorder) onToolEnd(d jsonx.Object) {
	if d == nil || r.conv == nil {
		return
	}
	text := d.Str("output")
	if text == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	guid := r.currentToolGuid
	if guid == "" {
		return
	}
	rec := r.nodes[guid]
	if rec == nil || rec.done {
		return
	}
	if rec.buf.Len() > 0 {
		rec.buf.WriteString("\n\n")
	}
	rec.buf.WriteString(text)
	r.flushOutputLocked(rec, guid, false)
}

// onReasoning 模型节点的思维链增量 → 累积到最近进入 running 的模型节点（与 delta 同口径，
// 均按 nodeId/step 定位）。reasoning 在节点完成时一次性回写节点行，不在流式期逐帧落库
// （思维链较长且崩溃概率低，done/Finish 兜底即可；避免对 chat_events 的额外写压力）。
func (r *traceRecorder) onReasoning(d jsonx.Object) {
	if d == nil {
		return
	}
	text := d.Str("text")
	if text == "" {
		return
	}
	nodeID := d.Str("nodeId")
	if nodeID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	guid := nodeExecGuid(r.runID, nodeID, d.Int("step"))
	rec := r.nodes[guid]
	if rec == nil {
		// reasoning 早于对应 node_run running 到达（极少见）：归属到最近模型节点，保证不丢。
		guid = r.lastModelGuid
		if guid == "" {
			return
		}
		rec = r.nodes[guid]
	}
	if rec == nil {
		return
	}
	rec.reasonBuf.WriteString(text)
}

// onEdgeTaken 条件分支命中 → 作为分支节点的输出子行落库（parent_id = 分支节点 guid
func (r *traceRecorder) onEdgeTaken(d jsonx.Object) {
	if d == nil {
		return
	}
	fromNode := d.Str("fromNodeId")
	if fromNode == "" {
		return
	}
	label := d.Str("label")
	if label == "" {
		label = "分支"
	}
	text := "已选分支：" + label
	if reason := d.Str("reason"); reason != "" {
		text += " " + reason
	}
	name := d.Str("fromDesc")

	r.mu.Lock()
	defer r.mu.Unlock()
	guid := r.lastGuid[fromNode]
	if guid == "" {
		// 源节点未观测到执行（异常路径）：按 runId + 节点 id 兜底，保证不丢分支信息。
		runID := d.Str("runId")
		if runID == "" {
			runID = r.runID
		}
		guid = nodeExecGuid(runID, fromNode, 0)
	}
	r.conv.AppendChatLogRow(&daosvc.MessageRow{
		SessionID: r.sid, TaskID: r.taskID, Role: daosvc.RoleTraceEdge,
		Name: name, Guid: guid + ":edge", ParentID: guid,
		Content: text, Status: daosvc.TraceDone, Round: r.currentRound,
	})
}

// Finish 本轮运行收尾：补齐所有节点的尾段产出，并把仍处于「正在执行」的节点行置为完成。
// 未走 Finish 就中断的进程（崩溃）会留下 status=1 的行 —— 这正是「正在执行」标记的价值。
func (r *traceRecorder) Finish() {
	if r == nil || r.conv == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for guid, rec := range r.nodes {
		if !rec.done {
			if rec.nodeType == "model" {
				r.flushOutputLocked(rec, guid, true)
			} else if rec.buf.Len() > 0 {
				r.flushOutputLocked(rec, guid, true)
			}
			// 思维链（模型节点）随收尾一并回写，防中断丢痕。
			r.flushReasoningLocked(rec)
			rec.done = true
		}
		if rec.rowID != "" {
			r.conv.UpdateChatLogRow(rec.rowID, daosvc.TraceDone, "")
		}
	}
}

// flushReasoningLocked 把模型节点的思维链累积回写到 trace_node 行（节点完成 / Finish 时一次性写）。
// 调用方须持有 r.mu。
func (r *traceRecorder) flushReasoningLocked(rec *traceNodeRecord) {
	if rec == nil || rec.rowID == "" {
		return
	}
	if rec.reasonFlushed {
		return
	}
	rs := rec.reasonBuf.String()
	if rs == "" {
		return
	}
	if r.conv.UpdateChatLogRowReasoning(rec.rowID, rs) {
		rec.reasonFlushed = true
	}
}

// flushOutputLocked 把节点累积产出写入其 trace_output 子行（首次创建，之后增量更新）。
// final=true 时以 status=0 收尾；否则保持 status=1（正在执行）。调用方须持有 r.mu。
func (r *traceRecorder) flushOutputLocked(rec *traceNodeRecord, guid string, final bool) {
	text := rec.buf.String()
	if len(text) == rec.flushed {
		// 无新增产出：仅在收尾时把子行状态置为完成
		if rec.outRowID != "" && final {
			r.conv.UpdateChatLogRow(rec.outRowID, daosvc.TraceDone, "")
		}
		return
	}
	status := daosvc.TraceRunning
	if final {
		status = daosvc.TraceDone
	}
	rec.flushed = len(text)
	if rec.outRowID == "" {
		rec.outRowID = r.conv.AppendChatLogRow(&daosvc.MessageRow{
			SessionID: r.sid, TaskID: r.taskID, Role: daosvc.RoleTraceOutput,
			Name: rec.name, Guid: guid + ":out", ParentID: guid,
			Content: text, Status: status, Round: r.currentRound,
		})
		return
	}
	r.conv.UpdateChatLogRow(rec.outRowID, status, text)
}

// nodeOutputText 非模型节点的输出内容：决定类节点以「判定结果」开头，其后接节点产出；
// 无产出与判定时回退错误原因 / 结束节点提示，避免决定节点展开后空无一物。
func nodeOutputText(d jsonx.Object) string {
	var parts []string
	if j := judgeText(d.Str("judge")); j != "" {
		parts = append(parts, j)
	}
	if out := d.Str("output"); out != "" {
		parts = append(parts, out)
	}
	if len(parts) == 0 {
		if em := d.Str("errorMsg"); em != "" {
			parts = append(parts, "原因："+em)
		} else if d.Str("nodeType") == "end" {
			parts = append(parts, "已生成最终回复")
		}
	}
	return strings.Join(parts, "\n\n")
}

// judgeText 判定 JSON → 单行展示文本（与前端 fmtJudge 口径一致）：
// 「判定：通过 · 分数 92 · 问题1；问题2」。解析失败返回空串。
//
// 意图分流节点的判定通道里放的是分类标签（`{"intent":"…","raw":…}`，压根没有 pass 字段），
// 必须先看 intent：否则 `j.Bool("pass")` 取缺失字段得 false，每个意图节点都被印成「判定：未通过」，
// 而它实际 Pass=true 且路由正常命中——用户据此以为分类失败，是纯粹的显示造假。
// 两侧字面量由 web/static_contract_test.go 锁定一致。
func judgeText(judgeJSON string) string {
	if judgeJSON == "" {
		return ""
	}
	j := jsonx.ParseObject(judgeJSON)
	if j == nil {
		return ""
	}
	if label, ok := j.Get("intent").(string); ok {
		if strings.TrimSpace(label) == "" {
			return "意图未识别（走默认走向）"
		}
		return "识别意图：" + label
	}
	s := "判定：" + map[bool]string{true: "通过", false: "未通过"}[j.Bool("pass")]
	if sc, ok := j.Get("score").(float64); ok {
		s += " · 分数 " + strconv.FormatFloat(sc, 'f', -1, 64)
	}
	if issues := j.StrList("issues"); len(issues) > 0 {
		s += " · " + strings.Join(issues, "；")
	}
	return s
}
