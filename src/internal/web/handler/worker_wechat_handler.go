package handler

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/wechat"
)

// WorkerWechatHandler 微信监听生命周期路由：worker 编辑窗「启动/停止微信监听」按钮的落点。
//
// 语义（用户定稿）：配置在 worker 编辑窗「运行参数」里（worker 覆盖优先、回落全局）；
// 点「启动」才拉起监听，运行配置取**该 worker** 的 merged 配置；targetWorkerId 留空时
// 该 worker 自身即回复目标（启动者 = 承接者）。全进程单监听（微信窗口共享）：
// 在另一个 worker 上点启动会先停掉旧监听再拉起新的。
type WorkerWechatHandler struct {
	owner *WorkerHandler
}

func NewWorkerWechatHandler(owner *WorkerHandler) *WorkerWechatHandler {
	return &WorkerWechatHandler{owner: owner}
}

func (h *WorkerWechatHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Post(p+"/:id/wechat/start", h.start)
		r.Post(p+"/:id/wechat/stop", h.stop)
		r.Get(p+"/:id/wechat/status", h.status)
	}
}

// start 以该 worker 的 merged 微信配置拉起监听。
func (h *WorkerWechatHandler) start(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	if h.owner.wechatMgr == nil {
		c.Fail(503, "WECHAT_NOT_READY", "微信监听未装配")
		return nil
	}
	wc := wechat.ConfigFromService(h.owner.EffectiveConfig(w.ID))
	// 承接 worker 校验：留空回落启动者自身；填了但不存在则直接拒绝（否则每轮轮询都会因
	// 外键约束失败而静默丢弃消息，用户只看到「没回复」）。
	target := wc.TargetWorkerId
	if target == "" {
		target = w.ID
	} else if h.owner.WorkerByID(target) == nil {
		c.Fail(400, "WECHAT_TARGET_NOT_FOUND", "承接回复的 worker 不存在："+target+"（留空即用当前 worker）")
		return nil
	}
	wc.TargetWorkerId = target
	// 与前端发消息同契约（先落库再调模型）：触发 run 前把客户消息落库为会话用户消息，
	// 并标注来源 source=wechat + sourceName=客户昵称，前端据此渲染「微信客户」气泡。
	// 会话行必须先建（EnsureRunSession）：记忆层对「会话行不存在」的消息是跳过不落，
	// 不建的话首条微信消息的用户气泡会静默丢失（引擎 startRun 建会话发生在落库之后）。
	// 返回消息行 id；落库失败返回空串，adapter 回退为消息内嵌任务文本（不丢话）。
	persist := func(sessionID, text, sourceName string) string {
		if h.owner.loopEngine != nil {
			if err := h.owner.loopEngine.EnsureRunSession(sessionID, target); err != nil {
				log.Warn("微信会话行创建失败 session=" + sessionID + " err=" + err.Error())
				return ""
			}
		}
		id := h.owner.AppendUserMessage(sessionID, text, nil, nil)
		if id != "" {
			h.owner.SetMessageSource(id, "wechat", sourceName)
		}
		return id
	}
	if err := h.owner.wechatMgr.Start(w.ID, wc, h.owner.loopEngine, h.owner.notifySessionMessages, persist); err != nil {
		c.Fail(500, "WECHAT_START_FAILED", err.Error())
		return nil
	}
	c.Ok(wechatStatusJSON(h.owner, w.ID))
	return nil
}

// stop 停止监听（幂等：未启动同样返回当前状态）。
func (h *WorkerWechatHandler) stop(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	if h.owner.wechatMgr == nil {
		c.Fail(503, "WECHAT_NOT_READY", "微信监听未装配")
		return nil
	}
	h.owner.wechatMgr.Stop()
	c.Ok(wechatStatusJSON(h.owner, w.ID))
	return nil
}

// status 该 worker 视角的监听状态。
func (h *WorkerWechatHandler) status(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	c.Ok(wechatStatusJSON(h.owner, w.ID))
	return nil
}

// wechatStatusJSON 统一的状态回显：running 全局监听是否在跑；runningOn 监听实际归属的
// worker（可能与请求的 worker 不同——被别的 worker 抢走时前端据此提示）；mine 请求方是否持有。
func wechatStatusJSON(h *WorkerHandler, wid string) jsonx.Object {
	holder, running := "", false
	if h.wechatMgr != nil {
		holder, running = h.wechatMgr.ListenerStatus()
	}
	return jsonx.NewObject().
		Put("workerId", wid).
		Put("running", running).
		Put("runningOn", holder).
		Put("mine", running && holder == wid)
}
