package handler

import (
	"errors"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// 改动明细那一条：芯片上「N 个文件已修改 +A −M」只说改了多少，点开其中一行要看的是
// **那一轮**这个文件改了哪几行。注册进 registerWorkspace，与分支/初始化/目录同族。
func (h *FileHandler) registerFileDiffRoute(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/workspace-file-diff", h.workspaceFileDiff)
	}
}

// workspaceFileDiff 一个文件在某一轮里的 unified diff。
//
// 两条取端点对（开工 tree / 收尾 tree）的路，对应界面上那两个入口：
//   - 带 messageId（轮末收据那一份）→ 读 messages.snap_from / snap_to，看到的是**那一轮**的差异。
//     这是唯一正确的历史口径：只拿开工端点对现拍，会把之后每一轮的写入都混进来，
//     而「第 3 轮的收据点开显示到第 8 轮为止的改动」看起来完全像是功能正常。
//   - 只带 sessionId（运行中进度条那一份）→ 开工端点用在飞登记里的那张，收尾端点现拍一次。
//
// sessionId 两条路都必须给：messageId 是客户端递来的字符串，光凭它就能读到别的会话那一轮的
// 内容。这里不靠「worker 归属」判，而是把消息自带的 session_id 与参数比对 —— 与 workspace-diff
// 用同一个 sessionId 键，两处不会一个严一个松。
func (h *FileHandler) workspaceFileDiff(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	// 路径先过沙箱：Resolve 挡工作区之外与符号链接逃逸，Rel 出来的才是进 git 的那一份。
	// 绝不把客户端原样给的字符串当 pathspec —— 那会有「以 - 开头被当成 git 选项」这一类形状。
	abs, err := ctx.Resolve(c.Require("path", "path"))
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	relPath := ctx.Rel(abs)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if sid == "" {
		panic(common.ErrBadRequest("缺少 sessionId，不知道要比哪一轮。"))
	}
	if h.owner.fileSnap == nil || !h.owner.fileSnap.Available() {
		panic(common.ErrNotFound("本机没有可用的 git，量不出逐行差异。"))
	}
	from, to, dir, why := h.roundTrees(c, sid, w)
	if why != "" {
		panic(common.ErrNotFound(why))
	}
	patch, truncated, perr := h.owner.fileSnap.Patch(dir, from, to, relPath)
	if perr != nil {
		// 两张 tree 有一张不在对象库里（影子库被清过 / 那一轮的目录后来换过）：
		// 这仍然是「看不了」，不是「没改动」，所以给同一句话而不是空 diff。
		panic(common.ErrNotFound("那一轮的改动快照已经读不出来了（影子库被清理过，或工作目录后来换过）。"))
	}
	data := jsonx.NewObject()
	data.Put("path", relPath)
	data.Put("patch", patch)
	data.Put("truncated", truncated)
	c.Ok(data)
	return nil
}

// snapMissingWhy 三种「这一轮看不了」的共同答复：快照没记下来、消息不属于这个会话、
// 会话根本不在飞。对用户的答复本来就该是同一句，多给一层区分只会变成猜。
const snapMissingWhy = "这一轮的改动快照没记下来（本机当时没有 git，或快照在开工前就失败了），看不了逐行差异。"

// roundTrees 定位某一轮的两张影子快照，连同该轮量的是哪个目录。返回的 why 非空就是要拒绝，
// 且那句话直接给用户看。
//
// 在飞那一条用 live.dir 而不是当场按 worker 重算：芯片上那个 +A −M 就是拿 live.dir 量的，
// 两处必须同一个目录，否则会出现「数字来自 A 目录、diff 来自 B 目录」。
func (h *FileHandler) roundTrees(c *services.Ctx, sid string, w *daosvc.Worker) (string, string, string, string) {
	if mid := c.Q("messageId"); mid != "" {
		msgSid, from, to, ok := h.owner.conversations.MessageSnap(mid)
		if !ok || msgSid != sid {
			return "", "", "", snapMissingWhy
		}
		return from, to, h.dirFor(w), ""
	}
	live, running := h.owner.liveSnapOf(sid)
	if !running {
		return "", "", "", snapMissingWhy
	}
	to, err := h.owner.fileSnap.TryCapture(live.dir)
	if err != nil {
		// 锁忙：回上一次**成对**测量里的那张 tree，与芯片上那份数字同源，
		// 不会出现「数字是第 5 次轮询、diff 是第 6 次」。一次都没成功过才拒绝。
		if errors.Is(err, filesnap.ErrBusy) {
			if m := live.lastMeasure(); m != nil && m.toTree != "" {
				return live.fromTree, m.toTree, live.dir, ""
			}
		}
		return "", "", "", "工作区正在测量改动，稍等一下再点。"
	}
	return live.fromTree, to, live.dir, ""
}
