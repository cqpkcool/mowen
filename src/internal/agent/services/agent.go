// Package services agent 层契约：一次对话请求的执行入口。
//
// 对应 Java com.mowen.chatroom.agent.services。
package services

import "github.com/mowen/mowen-go/src/internal/client/model"

// Agent 执行一轮对话（可能包含多轮工具调用）。
//
// 不抛异常：任何失败都转成 success=false 的 *ChatResult，并通过 AgentEvent ERROR 事件告知前端。
// 对话主链路必须始终有明确终态。
//
// 单一执行路径（2026-09-12 重构）：内置 Run 主循环（DefaultAgent.runAgentLoop）已彻底删除，
// 所有对话（聊天主链路 / 团队编排 / 手动运行）统一由 agentloop 画布引擎驱动，
// 底层能力只通过 NewLoopSession 暴露。
//
// 这条约束的价值：此前「内置 loop」与「画布 loop」两套实现并存，工具注册/能力配置/运行参数等
// 改动必须同时改两处，漏改一侧就表现为「配置没生效」（如 worker 未勾选的工具仍被全量注册）。
// 现在只剩一条路径，改一处即全局生效。
//
// 配套保障：画布缺失 / 未启用 / 关闭 / 校验不通过时，引擎会自动 seeds 一份内置默认图并置为启用
// （见 loop/services/engine.go 的 ensureRunnableGraph），因此不存在「没有画布就跑不了」的死角。
type Agent interface {
	// NewLoopSession 开启一次「画布可控」的 agent 运行会话，由 worker agent loop 画布引擎按节点逐步驱动。
	// 引擎通过 ModelStep（单轮模型调用）与 ToolStep（执行工具）拼出任意流程——
	// 这正是「每个 worker 按自己的画布流程执行」的落点。
	NewLoopSession(req *AgentRequest, listener AgentListener, sessionID string) (LoopSession, error)
}

// ManualCompactResult 一次「手动压缩」的结果读数：按钮按下去之后如实回答的四件事
// —— 移出几条、还剩几条、停在哪一级、没动手时为什么。
//
// 刻意不复用 compaction.Report：那张表九成的格子是阶梯内部的（clipped/pruned/shrunk/台账格数…），
// 而这里唯一的外部承诺是「messages 表里有多少条不再进上下文」。把内部读数一路递到 HTTP 回包，
// 下一句「面板上想显示 clipped」就会变成第 N 个出处。
type ManualCompactResult struct {
	Before int    `json:"before"`
	Kept   int    `json:"kept"`
	Folded int    `json:"folded"`
	Stage  string `json:"stage,omitempty"`
	// Blocked 没动手的原因（empty_context / budget_off / would_grow / rewrite_only …）。
	// 动手了为空。rewrite_only 是手动这一路特有的：阶梯停在第 1~2 级时一条消息都没省掉，
	// 那种改写不落库，所以「压过了」和「库里少了」是两件事，必须分开说。
	Blocked      string `json:"blocked,omitempty"`
	// EstBefore / EstAfter 是面板那一列（messages_compactions.est_before）的两个时刻：
	// 上一次真提交量出来的那份请求估算 → 这一次按折叠后的上下文重算出来的估算。
	// 两者同一口径（都出自 CompressForSubmit 那条整份请求漏斗），所以能直接相减给读者看。
	//
	// 刻意不是 compaction.Report 的 EstBefore/EstAfter：那一对量的是「引擎动手前后那一份历史」，
	// 不含本轮才会注入的召回块，与面板上那一格不是同一个数 —— 两个数长在一句提示里就是两套货币。
	EstBefore int `json:"estBefore"`
	EstAfter  int `json:"estAfter"`
	// ReadingUpdated 读数行是否已按折叠后的上下文重算并落库。
	//
	// false 的含义很具体：消息确实移出去了，但面板上那一堆数字还是旧的。这件事必须能说出来，
	// 否则「按了没变化」就又变回一次没人认领的静默失败。
	ReadingUpdated bool `json:"readingUpdated"`
	SummaryCalls int    `json:"summaryCalls"`
	// Refused 配对守卫拒写时的那一句（manual_fold_pairing_unverified）：压是压了，
	// 但「哪些行该移出」这份名单没通过对账，于是一条都没写。它必须看得见。
	Refused string `json:"refused,omitempty"`
}

// ManualCompactor 可选能力：把一个会话的历史现在压一次，并把被折掉的那几条软移出上下文
// （in_context 1→0，行不删）。生产路径上只有 *DefaultAgent 实现。
//
// 与 NodeTaggingSession 同一手法：靠类型断言发现，不进 Agent 主接口 —— 那个接口现在只有一个方法，
// 加进去会逼所有测试桩长出一个假实现，而「桩没实现」在这里是有害的（按钮会静默变成不可用）。
// 所以调用方发现不了这个能力时必须明确报错，而不是当成「压完了」。
type ManualCompactor interface {
	CompactSessionNow(req *AgentRequest) (*ManualCompactResult, error)
}

// ManualRestoreResult 一次「放回上下文」的结果读数。
//
// 与 ManualCompactResult 分家而不是共用一套字段：那一份的 Folded/Before 说的是「压掉了多少」，
// 共用会让 JSON key 在两个方向上表示相反的事，前端拿到一个数字要反过来猜它是谁。
// EstBefore / ReadingUpdated 两条的口径与上面那份**逐字相同**（同一对列、同一条重算漏斗），
// 所以两个按钮的回包能摆在一起读。
type ManualRestoreResult struct {
	// Requested 点名要放回几条。它可能大于 Restored：其中有些行本来就在上下文里，
	// 或者属于别的会话（RestoreIntoContext 带 session_id 圈定，改不到就是改不到）。
	Requested int `json:"requested"`
	Restored  int `json:"restored"`
	// Kept 放回之后进入模型上下文的条数（CountContext 现读，不是「之前 + 改到」算出来的）。
	Kept int `json:"kept"`
	// Blocked 一条都没改到的原因（nothing_to_restore = 这个会话没有已移出的行；
	// already_in_context = 点名的那些行本来就都在上下文里）。动手了为空。
	Blocked        string `json:"blocked,omitempty"`
	EstBefore      int    `json:"estBefore"`
	EstAfter       int    `json:"estAfter"`
	ReadingUpdated bool   `json:"readingUpdated"`
}

// ManualRestorer 可选能力：把某个会话里被软移出上下文的行放回（in_context 0→1，行本来就没删）。
//
// 发现方式与 ManualCompactor 同一手法（类型断言，不进 Agent 主接口），调用方发现不了要明确报错。
// ids 为空表示「放回这个会话当前全部已移出的行」，不是「什么都不做」——那一条只在 HTTP 层
// 与前端「全部恢复」那个按钮之间约定，DAO 那层的空清单仍然是 0 条。
type ManualRestorer interface {
	RestoreContextRows(req *AgentRequest, ids []string) (*ManualRestoreResult, error)
}

// ContextMsgResult 一次「上下文消息管理」操作（编辑原文 / 新增 / 点名移出 / 彻底删除）的结果读数。
//
// 与 ManualRestoreResult 分家而不是复用：那一格的 Restored 说的是「in_context 翻回 1」，
// 这里的 Changed 可能来自一次 UPDATE（编辑）或一次 INSERT（新增）或一次 DELETE（硬删）——
// 共用会让同一个 JSON key 在四个方向上表示四种动作，前端拿到数字要反过来猜它是谁。
// EstBefore / EstAfter / ReadingUpdated 三条的口径与压缩族**逐字相同**：都出自
// refreshManualReading 那同一条漏斗（提交侧 CompressForSubmit 的 ModeDetect + sent_tokens 归零），
// 所以这族按钮的回包能与手动压缩 / 放回的回包摆在一起读。
type ContextMsgResult struct {
	// Changed 本次真正改到（增 / 删 / 改）的 messages 行数。0 = 什么都没发生，Blocked 必非空。
	Changed int `json:"changed"`
	// Kept 操作之后进入模型上下文的条数。
	Kept int `json:"kept"`
	// Blocked 没动手的原因（row_not_in_context / row_not_found / bad_role / add_failed / nothing_to_trim）。动手了为空。
	Blocked        string `json:"blocked,omitempty"`
	EstBefore      int    `json:"estBefore"`
	EstAfter       int    `json:"estAfter"`
	ReadingUpdated bool   `json:"readingUpdated"`
}

// ContextMessageManager 可选能力：对某个会话**当前在上下文里的消息行**做逐条管理——
// 编辑原文、新增一条自定义消息、点名软移出、彻底删除、整表去首尾空白，并在动了上下文之后同批重算读数。
//
// 它与压缩 / 放回那两条能力共用两条铁律，实现必须照抄不许另起炉灶：
//  1. 只要在落库层面改了上下文的组成，就必须走 refreshManualReading 同一条漏斗换读数——
//     只改行不动面板，就是「按了没反应」的假按钮（2026-10-06 裁定点名的形状）；
//  2. 范围永远按 (session_id, in_context=1) 圈定——已移出的行归 ManualRestorer 那族管，
//     两族各管各的清单。
//
// 发现方式与 ManualCompactor 同一手法（类型断言，不进 Agent 主接口）。
type ContextMessageManager interface {
	// EditContextMessage 编辑某条在上下文里的消息原文（tokens 按新原文重算）。
	EditContextMessage(req *AgentRequest, id, content string) (*ContextMsgResult, error)
	// AddContextMessage 新增一条自定义消息（role ∈ user/assistant/system），不产生聊天气泡展示行。
	AddContextMessage(req *AgentRequest, role, content string) (*ContextMsgResult, error)
	// RemoveContextRows 把点名的那几条软移出上下文（in_context 1→0，行不删，可在压缩前后对比里放回）。
	RemoveContextRows(req *AgentRequest, ids []string) (*ContextMsgResult, error)
	// DeleteContextRows 彻底删除点名的那些在上下文里的消息行（真 DELETE，界面侧负责二次确认）。
	// 单条与多选共用这一个方法：多的那几条不是新语义，只是同一件事做 N 次。
	DeleteContextRows(req *AgentRequest, ids []string) (*ContextMsgResult, error)
	// TrimContextMessages 把这个会话当前在上下文里的每一行正文**首尾**空白（空格 / 制表 / 空行）去掉。
	// 不点名：判据是「trim 前后不相等」一条，与界面侧那枚「去首尾空白」的可用态同一把尺。
	// 整行都是空白的不在这一族手里 —— 那是「清空空正文」那枚要删的东西，去空它只会留下一条空行。
	TrimContextMessages(req *AgentRequest) (*ContextMsgResult, error)
}

// LoopSession 一次画布可控的 agent 运行会话。由 worker agent loop 引擎创建并按画布节点逐步驱动。
//
// 约定：
//   - ModelStep 调用模型一次并落库 assistant，返回响应（可能携带工具调用）；userText 非空时先追加为用户消息。
//   - ToolStep 执行给定工具调用并落库结果；返回 (stop, reason, err)：stop=true 表示应终止本轮
//     （停滞/取消），reason 为终止原因常量（EXIT_*，见 chat_result.go），供上层日志判定中断原因。
//   - 引擎用 ModelStep 返回的 tool calls 决定向 tools 节点还是 end 节点路由，从而把「模型↔工具」循环交给画布。
type LoopSession interface {
	// ModelStep 单轮模型调用（不执行工具）。userText 非空时先作为用户消息追加进会话。
	ModelStep(userText string) (*model.ChatResponse, error)
	// ToolStep 执行给定工具调用（通常来自上一次 ModelStep 的响应），落库工具结果。
	// 返回 (stop, reason, err)：stop=true 表示应终止本轮（停滞/取消）；reason 为终止原因常量
	// （EXIT_LOOP_DETECTED / EXIT_STAGNATION / EXIT_CANCELLED / ""），供上层日志判定中断原因。
	ToolStep(calls []model.ToolCall) (stop bool, reason string, err error)
	// SessionID 底层会话 id。
	SessionID() string
	// Close 释放资源（客户端、工具上下文等）。
	Close()
}

// NodeTaggingSession 可选能力：会话能感知「当前正在执行的画布节点」，
// 从而把流式 delta / reasoning 帧打上 nodeType/nodeId/step 标签，供前端把模型输出归位到对应轨迹节点。
// step 为该节点本次执行的轮次（引擎 execCount），同一节点多次执行时 step 不同 —— 前端据此按
// 「节点ID + 执行轮数」唯一定位本次产出，避免多轮反射循环里产出错挂到别的轮次。
// 仅 loopSessionState 实现；测试桩未实现时类型断言失败、自动跳过打标（行为不变）。
type NodeTaggingSession interface {
	SetCurNode(nodeID, nodeType string, step int)
	ClearCurNode()
}
