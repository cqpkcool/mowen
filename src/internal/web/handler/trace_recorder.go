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

	// w 把轨迹行的写库挪出 mu、挪出引擎的发布协程（理由见 traceWriter）。
	w *traceWriter

	mu              sync.Mutex
	runID           string                      // 当前运行的 runId（delta 帧不带 runId，需据此补齐 guid）
	nodes           map[string]*traceNodeRecord // guid -> 本次节点执行记录
	lastGuid        map[string]string           // nodeId -> 最近一次执行的 guid（edge_taken 据此定位源节点）
	lastModelGuid   string                      // 最近进入 running 的模型节点 guid（reasoning 事件据此归属）
	currentToolGuid string                      // 当前正在执行的 tools 节点 guid（TOOL_END 据此归属工具结果）
	currentRound    int                         // 当前执行轮次（ROUND 事件驱动，1 起）；每条轨迹行打上此轮次
	// toolStarts callId -> tool_start 帧（name/args）。TOOL_END 帧不带参数原文，
	// 折叠卡要与实时 toolStart 同构（摘要行取 args 预览）就必须配对到起始帧；
	// start→end 同协程顺序到达，配对窗口极短，超量旧条目按插入序淘汰防泄漏。
	toolStarts   map[string]jsonx.Object
	toolStartSeq []string
}

// traceNodeRecord 一次节点执行的落库状态。
type traceNodeRecord struct {
	rowID     string // trace_node 行 id（同样由消费协程回填；提交方全程只递 &rowID，不读它）
	name      string // 执行节点名
	nodeType  string
	buf       strings.Builder // 模型流式产出累积
	outText   string          // 上一次 flush 到 trace_output 行的完整 content（脏判据；见 outContent）
	outRowID  string          // trace_output 子行 id（由消费协程在建行帧里回填，提交方只读指针）
	outQueued bool            // 输出子行的建行帧是否已入队（recorder 侧的唯一判据，不能改看 outRowID）
	// items tools 节点的结构化产出段（每次 tool_end 一枚折叠卡的原料）。
	// 非空 ⇒ trace_output content 以 _tv 信封序列化（见 outContent），刷新侧据此重建与
	// 运行期同构的工具折叠卡；旧纯文本口径保留给其余节点与历史数据。
	items         []jsonx.Object
	reasonBuf     strings.Builder // 模型节点思维链（reasoning 事件增量累积）
	reasonFlushed bool            // 思维链是否已落库（done/Finish 时一次性回写）
	lastAt        time.Time
	done          bool
}

// outContent trace_output 行应承载的完整 content。
// tools 节点带结构化段 ⇒ _tv 信封（实时/刷新共用同一份原料的持久化形态）；否则为累积的纯文本。
func (rec *traceNodeRecord) outContent() string {
	if len(rec.items) > 0 {
		env := jsonx.NewObject()
		env.Put("_tv", 1)
		env.Put("items", jsonx.ObjArray(rec.items))
		return env.JSON()
	}
	return rec.buf.String()
}

// newTraceRecorder 构造录制器；conv 为 nil 时所有写入静默跳过（测试/无持久化场景）。
func newTraceRecorder(conv daosvc.IConversationDao, sid, taskID string) *traceRecorder {
	r := &traceRecorder{
		conv:       conv,
		sid:        sid,
		taskID:     taskID,
		flushEvery: 500 * time.Millisecond,
		nodes:      map[string]*traceNodeRecord{},
		lastGuid:   map[string]string{},
		toolStarts: map[string]jsonx.Object{},
	}
	// apply 里**不能再取 r.mu**（它就是为了让那条锁空出来）。这里只闭包捕获 conv，
	// 不碰 r 的可变状态，所以无竞态。
	r.w = newTraceWriter(traceApplyTo(conv))
	return r
}

// traceApplyTo 生产用的那条落库动作：一帧写入 → 一次 DAO 调用。
// 抽出来是为了让测试能在它前面插一道可控的闸门（见 trace_writer_test.go），
// 而不是自己照抄一遍分支 —— 抄一份就会和这里分叉。
//
// 这里也是整个包里**唯一**直接调 AppendChatLogRow 的地方：建行以前散在四处、且全在
// r.mu 里同步做（见 traceWriter 第 4 条）。挪进来的代价是要按顺序判两件事 ——
// 建行帧自己写回 slot，回填帧执行时才从同一格取行号。
func traceApplyTo(conv daosvc.IConversationDao) func(traceWrite) {
	return func(t traceWrite) {
		if t.insert != nil {
			id := conv.AppendChatLogRow(t.insert)
			if t.slot != nil {
				*t.slot = id
			}
			return
		}
		id := t.rowID
		if t.slot != nil {
			id = *t.slot
		}
		if id == "" {
			return // 建行没落地（会话父行缺失 / 插入失败）：这一帧没有对象，丢掉比写错行好
		}
		if t.reasoning {
			conv.UpdateChatLogRowReasoning(id, t.content)
			return
		}
		conv.UpdateChatLogRow(id, t.status, t.content)
	}
}

// nodeExecGuid 一次节点执行的唯一标识：runId:nodeId:step。
// 同一节点在多轮反射循环里会重复执行，step（引擎 execCount）保证各次执行互不覆盖。
func nodeExecGuid(runID, nodeID string, step int) string {
	return runID + ":" + nodeID + ":" + strconv.Itoa(step)
}

// submitRow 把一行轨迹的更新排进异步写队列。
//
// 轨迹写入只有两个入口（建行 / 更新），这是有意的：混用「同步写 + 排队写」会让同一行的两帧
// 谁后落地变成不确定的事，而 status 只有 1→0 一个方向，反序的表现就是
// 「刷新后节点永远在呼吸」或「尾段内容被空串盖掉」。
//
// 传的是**行号那一格的地址**而不是行号：更新帧被提交时，那一行往往还在队列里没建出来。
// 空槽位由 traceApplyTo 在执行时判掉，等价于旧代码的「rowID=="" 直接丢弃」。
func (r *traceRecorder) submitRow(slot *string, status int, content string) {
	r.w.submit(traceWrite{slot: slot, status: status, content: content})
}

// submitInsert 把一次建行排进同一条队列，行号回填进 slot（不需要后续更新的行传 nil）。
// 顺序由队列保证：建行帧一定排在它自己的回填帧前面。
func (r *traceRecorder) submitInsert(slot *string, row *daosvc.MessageRow) {
	r.w.submit(traceWrite{slot: slot, insert: row})
}

// awaitWrites 等到此刻之前的轨迹写入全部落库。
//
// 给「逐帧写、逐帧读」的测试用：写入改成异步之后，事件返回就等于排了个队，
// 立刻查库会读到上一帧的状态。生产路径不需要它（收尾的 Finish 自带排空，
// 而 DONE 帧那一次历史读发生在 RunChat 返回之后）。
func (r *traceRecorder) awaitWrites() {
	r.w.barrier()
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
	case agentsvc.TOOL_START:
		r.onToolStart(e.Data)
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
			r.submitRow(&old.rowID, daosvc.TraceDone, "")
		}
		// 模型节点进入运行：记录为最近模型节点，后续 reasoning 事件据此归属（与 delta 同口径）。
		if nodeType == "model" {
			r.lastModelGuid = guid
		}
		// tools 节点进入运行：记录为当前工具节点，后续 TOOL_END 事件据此归属工具结果。
		if nodeType == "tools" {
			r.currentToolGuid = guid
		}
		// 节点开始执行：status=1（正在执行）。建行同样进队列 —— 锁里不碰 SQLite。
		rec := &traceNodeRecord{name: name, nodeType: nodeType, lastAt: time.Now()}
		r.submitInsert(&rec.rowID, &daosvc.MessageRow{
			SessionID: r.sid, TaskID: r.taskID, Role: daosvc.RoleTraceNode,
			Name: name, Guid: guid, Status: daosvc.TraceRunning, Round: r.currentRound,
		})
		r.nodes[guid] = rec
		r.lastGuid[nodeID] = guid
		return
	}
	if rec == nil {
		rec = &traceNodeRecord{name: name, nodeType: nodeType, lastAt: time.Now()}
		// 未观测到 running（事件丢失/中途接管）：补一条节点行，保证输出内容仍有归属。
		r.submitInsert(&rec.rowID, &daosvc.MessageRow{
			SessionID: r.sid, TaskID: r.taskID, Role: daosvc.RoleTraceNode,
			Name: name, Guid: guid, Status: daosvc.TraceRunning, Round: r.currentRound,
		})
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
		// 非模型节点：tools 节点在 running 期间已随 TOOL_END 累积结构化段；
		// 节点完成时把节点自身产出（如有）作为 text 段/文本尾段并入，一次性 flush。
		// 判据与旧实现不同：旧版把工具结果拼进自由文本 buf，新版 items 优先，
		// buf 仅服务 items 为空的老形态（如手工回退路径）。
		if text := nodeOutputText(d); text != "" {
			if len(rec.items) > 0 {
				it := jsonx.NewObject()
				it.Put("kind", "text")
				it.Put("text", text)
				rec.items = append(rec.items, it)
			} else {
				if rec.buf.Len() > 0 {
					rec.buf.WriteString("\n\n")
				}
				rec.buf.WriteString(text)
			}
		}
		if rec.outContent() != "" {
			r.flushOutputLocked(rec, guid, true)
		}
		// tools 节点完成：解除当前工具节点归属。
		if nodeType == "tools" && r.currentToolGuid == guid {
			r.currentToolGuid = ""
		}
	}
	// 节点执行完成：status=0
	r.submitRow(&rec.rowID, daosvc.TraceDone, "")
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

// toolCallKey 工具调用配对键：id 优先，缺 id 退名字（与前端 toolStart/toolEnd 的 pendingToolCards 键一致）。
func toolCallKey(d jsonx.Object) string {
	if id := d.Str("id"); id != "" {
		return id
	}
	return d.Str("name")
}

// onToolStart 缓存 tool_start 帧（callId → name/args），供 TOOL_END 组装结构化段。
// TOOL_END 帧不带参数原文，而折叠卡摘要要与实时 toolStart 同构（args 预览）必须有起始帧——
// 不落库配对信息的代价就是刷新侧卡片只能退化成纯文本堆（旧 D1 分歧的根因）。
func (r *traceRecorder) onToolStart(d jsonx.Object) {
	if d == nil || r.conv == nil {
		return
	}
	key := toolCallKey(d)
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, seen := r.toolStarts[key]; !seen {
		r.toolStartSeq = append(r.toolStartSeq, key)
	}
	r.toolStarts[key] = d.Copy()
	// 有界防泄漏：end 帧丢失（取消/异常）时条目没人消费，按插入序淘汰最旧。
	for len(r.toolStartSeq) > 64 {
		delete(r.toolStarts, r.toolStartSeq[0])
		r.toolStartSeq = r.toolStartSeq[1:]
	}
}

// onToolEnd 单个工具调用结束 → 向当前 tools 节点追加一枚结构化段并增量落库。
// 一个 tools 节点可能执行多个工具调用，段按到达顺序排列；刷新时前端据此逐段重建折叠卡，
// 与实时渲染中 TOOL_END 挂到「执行工具」节点名下的行为同构（名字/参数/成败/耗时都在段里）。
func (r *traceRecorder) onToolEnd(d jsonx.Object) {
	if d == nil || r.conv == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := toolCallKey(d)
	var start jsonx.Object
	if key != "" {
		start = r.toolStarts[key]
		delete(r.toolStarts, key)
	}
	guid := r.currentToolGuid
	if guid == "" {
		return // 非画布 / 无工具节点在跑：纯聊天的 tool 结果消息自会落展示副本
	}
	rec := r.nodes[guid]
	if rec == nil || rec.done {
		return
	}
	name := d.Str("name")
	if name == "" && start != nil {
		name = start.Str("name")
	}
	it := jsonx.NewObject()
	it.Put("kind", "tool")
	it.Put("name", name)
	if start != nil {
		it.Put("args", start.Str("args"))
	}
	// ok 只在帧里真的存在时才写：live 判据是 d.ok===false 才失败（缺字段=成功），
	// 段里塞一个伪造的 false 会让老帧形（不带 ok）的卡片在刷新后变红。
	if d.Has("ok") {
		it.Put("ok", d.Bool("ok"))
	}
	it.Put("ms", d.Long("durationMs"))
	it.Put("output", d.Str("output"))
	rec.items = append(rec.items, it)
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
	// 边行建出来就是完成态，之后没有任何回填 ⇒ 不需要行号槽位。
	r.submitInsert(nil, &daosvc.MessageRow{
		SessionID: r.sid, TaskID: r.taskID, Role: daosvc.RoleTraceEdge,
		Name: name, Guid: guid + ":edge", ParentID: guid,
		Content: text, Status: daosvc.TraceDone, Round: r.currentRound,
	})
}

// Finish 本轮运行收尾：补齐所有节点的尾段产出，并把仍处于「正在执行」的节点行置为完成。
// 未走 Finish 就中断的进程（崩溃）会留下 status=1 的行 —— 这正是「正在执行」标记的价值。
//
// 调用方必须 `defer` 它（见 worker_handler.RunChat）：RunChat 一旦从中间 return 或 panic 逃出，
// 没排空的队列会连同那条还在跑的写库协程一起永久留着。
func (r *traceRecorder) Finish() {
	if r == nil || r.conv == nil {
		return
	}
	r.finishLocked()
	// 排空之后才允许 RunChat 返回：本函数一返回，调用方链路上还有一串**读**这个会话的地方
	// （SSE 泵停帧后的 loadHistory 对账、chat_handler 收尾补发 DONE 时的 historyJson、
	// 任务终态与明细面板）。收尾的写还在队列里，那些读出的就是缺尾段的轨迹。
	//
	// 注意：引擎自己在 run 收尾时发的那一帧 DONE 读得比这里早（总线的订阅者是内联调用的，
	// 那一刻还在 RunForWorker 里面），所以它带出去的 history 本来就是尽力而为 ——
	// safeHistory 的注释里写明由「泵停之后的 loadHistory() 兜底对账」。这条屏障管的
	// 是 RunChat 之后的那一批读，不是那一帧。
	// 必须在锁外等：等的这段时间里消费协程要写 SQLite，占着 mu 只是把无谓的等待
	// 加在每一行写入前面。
	r.w.finish()
}

// finishLocked 补齐所有节点的尾段与状态。拆出来只为了让 Finish 能在锁外排空队列。
func (r *traceRecorder) finishLocked() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for guid, rec := range r.nodes {
		if !rec.done {
			if rec.nodeType == "model" {
				r.flushOutputLocked(rec, guid, true)
			} else if rec.outContent() != "" {
				r.flushOutputLocked(rec, guid, true)
			}
			// 思维链（模型节点）随收尾一并回写，防中断丢痕。
			r.flushReasoningLocked(rec)
			rec.done = true
		}
		r.submitRow(&rec.rowID, daosvc.TraceDone, "")
	}
}

// flushReasoningLocked 把模型节点的思维链累积回写到 trace_node 行（节点完成 / Finish 时一次性写）。
// 调用方须持有 r.mu。
func (r *traceRecorder) flushReasoningLocked(rec *traceNodeRecord) {
	if rec == nil {
		return
	}
	if rec.reasonFlushed {
		return
	}
	rs := rec.reasonBuf.String()
	if rs == "" {
		return
	}
	r.w.submit(traceWrite{slot: &rec.rowID, content: rs, reasoning: true})
	rec.reasonFlushed = true
}

// flushOutputLocked 把节点累积产出写入其 trace_output 子行（首次创建，之后增量更新）。
// content 取 rec.outContent()：tools 节点带结构化段时为 _tv 信封，其余为纯文本。
// final=true 时以 status=0 收尾；否则保持 status=1（正在执行）。调用方须持有 r.mu。
func (r *traceRecorder) flushOutputLocked(rec *traceNodeRecord, guid string, final bool) {
	text := rec.outContent()
	if text == rec.outText {
		// 无新增产出：仅在收尾时把子行状态置为完成。没建过行就 Nothing to do ——
		// 空槽位的帧虽然会被 apply 判掉，但没必要为它排一次队。
		if final && rec.outQueued {
			r.submitRow(&rec.outRowID, daosvc.TraceDone, "")
		}
		return
	}
	status := daosvc.TraceRunning
	if final {
		status = daosvc.TraceDone
	}
	rec.outText = text
	if !rec.outQueued {
		// 判据是 outQueued 而不是 outRowID：建行已异步，行号要到消费协程执行时才存在。
		// 读那一格既是数据竞争，也必然读到空串 ⇒ 每帧都重新建一行。
		rec.outQueued = true
		r.submitInsert(&rec.outRowID, &daosvc.MessageRow{
			SessionID: r.sid, TaskID: r.taskID, Role: daosvc.RoleTraceOutput,
			Name: rec.name, Guid: guid + ":out", ParentID: guid,
			Content: text, Status: status, Round: r.currentRound,
		})
		return
	}
	r.submitRow(&rec.outRowID, status, text)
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
