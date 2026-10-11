package wechat

import (
	"fmt"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// LoopRunner 触发一次 agentloop 运行的契约（由 loop 引擎实现，定义为接口便于测试注入假实现）。
// 仅暴露 adapter 真正用到的 RunForWorker，避免与具体引擎实现耦合。
type LoopRunner interface {
	RunForWorker(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error)
}

// SessionNotify 通知「某会话的消息有变化」的出口，由 web 层注入（发布一条 session_messages 事件）。
//
// 存在的理由：微信触发的运行**没有客户端 SSE 生产者** —— 画布在服务端起跑，跑完也没人告诉浏览器，
// 前端只能等用户手动点 worker 刷新（重新拉历史）才看得到回复。本通知一到，前端就重拉一次该会话历史。
// 为 nil 时为空操作（单测、或未接前端的场景）。
type SessionNotify func(workerID, sessionID string)

// UserPersist 把客户消息落库为会话用户消息的出口，由 web 层注入（AppendUserMessage + SetMessageSource）。
//
// 存在的理由：与前端发消息走**同一条契约 —— 先落库再调模型**。不注入（或返回空串）时回落为
// 旧路径：客户消息内嵌进任务文本喂给模型，会话里没有用户气泡，刷新后只有回复孤零零挂着。
// 返回消息行 id（空串 = 没写进去，调用方据此选择 prompt 形态）。
type UserPersist func(sessionID, text, sourceName string) string

// notifyGap 进度通知的最小间隔。画布一轮要跑多个节点，逐节点推会让前端高频重拉整段历史。
const notifyGap = 1500 * time.Millisecond

// AdapterDeps adapter 的依赖（由 app 装配时注入）。
type AdapterDeps struct {
	Client         Client
	Engine         LoopRunner
	TargetWorkerId string
	Config         Config
	// NotifySession 可选：运行期与收尾时通知前端该会话有变化（见 SessionNotify 的说明）。
	NotifySession SessionNotify
	// PersistUser 可选：触发 run 前把客户消息落库为会话用户消息（见 UserPersist 的说明）。
	PersistUser UserPersist
}

// Adapter 后台轮询器：周期拉取微信 1:1 新消息 → 触发一次 agentloop run（模型在画布内自主发送）。
//
// 设计要点：adapter 只负责「感知新消息 + 触发一轮 run + 去重记账」，不负责发送——
// 发送由画布内模型调用 wechat_send_message 完成（用户已确认模型自主发送）。
type Adapter struct {
	deps AdapterDeps
	cfg  Config
	log  interface {
		Infof(string, ...any)
		Warnf(string, ...any)
	}
	stop       chan struct{}
	mu         sync.Mutex
	sinceTS    int64
	seen       map[string]bool // 已处理消息 id，幂等记账
	lastNotify time.Time       // 上一次会话通知时间（节流用）
}

// StartAdapter 启动后台轮询；返回 *Adapter 便于在进程关闭时调用 Stop。
// deps.Client / Engine 为空时直接返回 nil（不启动）。
func StartAdapter(deps AdapterDeps) *Adapter {
	if deps.Client == nil || deps.Engine == nil {
		return nil
	}
	cfg := deps.Config.withDefaults()
	a := &Adapter{
		deps: deps,
		cfg:  cfg,
		log:  common.LogOf("WeChatAdapter"),
		stop: make(chan struct{}),
		seen: make(map[string]bool),
	}
	go a.loop()
	a.log.Infof("[wechat] 自动回复适配器已启动（worker=%s, 间隔=%dms）", deps.TargetWorkerId, cfg.PollIntervalMs)
	return a
}

// Stop 停止轮询。
func (a *Adapter) Stop() {
	if a == nil || a.stop == nil {
		return
	}
	select {
	case <-a.stop:
		// 已关闭，避免重复 close
	default:
		close(a.stop)
	}
}

func (a *Adapter) loop() {
	ticker := time.NewTicker(time.Duration(a.cfg.PollIntervalMs) * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-a.stop:
			return
		case <-ticker.C:
			a.pollOnce()
		}
	}
}

func (a *Adapter) pollOnce() {
	ready, detail, err := a.deps.Client.Status()
	if err != nil || !ready {
		a.log.Warnf("[wechat] 微信未就绪，跳过本轮: %s (err=%v)", detail, err)
		return
	}
	msgs, err := a.deps.Client.ReadNew(a.getSince())
	if err != nil {
		a.log.Warnf("[wechat] 读取消息失败: %v", err)
		return
	}
	for _, m := range msgs {
		a.advanceSince(m.TS)
		if m.IsGroup {
			continue // 仅处理 1:1
		}
		a.process(m)
	}
}

func (a *Adapter) process(m Message) {
	a.mu.Lock()
	if a.seen[m.ID] {
		a.mu.Unlock()
		return
	}
	a.seen[m.ID] = true
	a.mu.Unlock()

	workerID := strings.TrimSpace(a.deps.TargetWorkerId)
	if workerID == "" {
		a.log.Warnf("[wechat] 未配置 ai.wechat.targetWorkerId，无法触发回复（peer=%s）", m.PeerID)
		return
	}

	// 按客户隔离会话，使模型有连续上下文
	sessionID := "wechat-" + m.PeerID
	hist := a.historyFor(m.PeerID)
	// 与前端发消息同契约：先把客户消息落库为会话用户消息（前端重拉历史即可看到用户气泡），
	// 再触发画布运行。落库结果决定 prompt 形态：写进去了就不在任务文本里重复这句话，
	// 只告诉模型「消息即上一条用户消息」；没写进去（未注入/失败）才回退为内嵌，保住不丢话。
	persisted := false
	if a.deps.PersistUser != nil {
		persisted = a.deps.PersistUser(sessionID, m.Content, m.PeerName) != ""
	}
	userText := a.buildPrompt(m, hist, persisted)

	// 画布每跑完一个节点都会经过 Publish：转发成「会话有变化」的节流通知，
	// 前端于是在整轮跑完之前就能陆续看到轨迹与回复，而不是等最后一次性出现。
	run, err := a.deps.Engine.RunForWorker(workerID, userText, sessionID, loopsvc.RunOptions{
		Stream:  false,
		Publish: func(agentsvc.AgentEvent) { a.notifySession(workerID, sessionID, false) },
	})
	// 收尾必推一次（忽略节流）：最后一个节点的产出是在它返回之后才落库的，
	// 只靠节点事件会漏掉最后一帧，正好把「回复」这一帧漏掉。
	a.notifySession(workerID, sessionID, true)
	if err != nil {
		a.log.Warnf("[wechat] 触发画布运行失败（peer=%s）: %v", m.PeerID, err)
		return
	}
	a.log.Infof("[wechat] 已为 %s(%s) 触发自动回复（run=%s）", m.PeerName, m.PeerID, runIDOf(run))
}

// notifySession 通知前端「该会话有新内容」；force=false 时按 notifyGap 节流。
// 未注入 NotifySession 时为空操作。
func (a *Adapter) notifySession(workerID, sessionID string, force bool) {
	if a.deps.NotifySession == nil {
		return
	}
	a.mu.Lock()
	if !force && time.Since(a.lastNotify) < notifyGap {
		a.mu.Unlock()
		return
	}
	a.lastNotify = time.Now()
	a.mu.Unlock()
	a.deps.NotifySession(workerID, sessionID)
}

// historyFor 取该客户的近期上下文（供模型记忆），失败返回 nil 不阻断。
func (a *Adapter) historyFor(peerID string) []Message {
	hist, err := a.deps.Client.History(peerID, a.cfg.MaxHistory)
	if err != nil {
		return nil
	}
	return hist
}

// buildPrompt 把客户消息 + 上下文拼成喂给模型的 userText；显式给出 peer_id 供模型回填发送。
// persisted=true 表示客户消息已作为上一条用户消息落库（任务文本不重复它，模型从会话历史读）；
// false 表示落库不可用，回退为旧形态把消息内嵌进任务文本。
func (a *Adapter) buildPrompt(m Message, hist []Message, persisted bool) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[微信客户 %s（peer_id: %s）发来新消息]\n", m.PeerName, m.PeerID))
	if len(hist) > 0 {
		sb.WriteString("— 近期上下文 —\n")
		for _, h := range hist {
			role := "客户"
			if strings.HasPrefix(h.ID, "sent-") {
				role = "我方"
			}
			sb.WriteString(fmt.Sprintf("%s: %s\n", role, h.Content))
		}
	}
	if persisted {
		sb.WriteString("客户这条最新消息已作为**上一条用户消息**写入本会话（见会话历史），此处不再重复。\n")
	} else {
		sb.WriteString(fmt.Sprintf("客户: %s\n", m.Content))
	}
	sb.WriteString(fmt.Sprintf("请据此起草回复，并通过 wechat_send_message 工具（peer_id=%s）发送给该客户。", m.PeerID))
	return sb.String()
}

func (a *Adapter) getSince() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sinceTS
}

func (a *Adapter) advanceSince(ts int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ts > a.sinceTS {
		a.sinceTS = ts
	}
}

func runIDOf(run *loopdao.LoopRun) string {
	if run == nil {
		return "<nil>"
	}
	return run.ID
}
