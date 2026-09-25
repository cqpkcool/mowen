package handler

import (
	"errors"
	"path/filepath"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// 输入框下方两枚芯片（工作区名 / git 分支）与运行中进度芯片（这一轮到现在的文件改动）的数据来源。
// 两个端点都只读，且都刻意「问不出结果就不给字段值」而不是报错：
// 芯片少显示一次可以接受，显示一个猜出来的目录名或分支名不行。
func (h *FileHandler) registerWorkspace(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/workspace", h.workspaceInfo)
		r.Get(p+"/:id/workspace-diff", h.workspaceDiff)
	}
	h.registerBranchRoutes(r)
	h.registerInitRoutes(r)
	h.registerDirRoutes(r)
	h.registerFileDiffRoute(r)
	h.registerRevertRoutes(r)
}

// dirFor worker 生效工作目录。口径与文件沙箱完全一致（同一个 ResolveWorkerWorkingDir），
// 绝不让前端拿 workingDir 自己拼——空 workingDir 时后端会按 worker 名派生目录，前端拼不出来。
func (h *FileHandler) dirFor(w *daosvc.Worker) string {
	return common.ResolveWorkerWorkingDir(w.WorkingDir, w.Name, h.owner.config.Workspace())
}

// workspaceInfo 工作区目录名 + 当前分支，外加 repo 说清「branch 为空」是哪一种空：
//
//	repo=true  + branch 非空  → 正常画分支芯片；
//	repo=false                → 确定不是 git 仓库，前端画一颗「没有可用的本地分支」的说明芯片；
//	repo=true  + branch 为空  → 是仓库但读不出 HEAD（游离 HEAD 写坏 / 半截 .git），什么都不画。
//
// 第三种是「不知道」，绝不能画成「没有」——所以留空让芯片缺席，而不是给一个看起来像结论的空串。
func (h *FileHandler) workspaceInfo(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	dir := h.dirFor(w)
	branch, isRepo := filesnap.Branch(dir)
	data := jsonx.NewObject()
	data.Put("dir", dir)
	data.Put("name", filepath.Base(dir))
	data.Put("branch", branch)
	data.Put("repo", isRepo)
	// git 与 repo 是两件事，必须分开回：git=false 是「这台机器压根没有 git」，repo=false 是
	// 「有 git、但这个目录不是仓库」。前者整类 git 功能（分支芯片、初始化/管理入口、回退按钮、
	// 逐行 diff）都不画 —— 尤其不能画那颗「没有可用的本地分支」的说明芯片，那句话把归因说错了，
	// 用户会去点「初始化仓库」，而那一步在没有 git 的机器上根本做不成。
	// 判据与 requireGitBin 同源（HasGitBin，不看目录），绝不另立第二套口径。
	data.Put("git", h.owner.fileSnap != nil && h.owner.fileSnap.HasGitBin())
	c.Ok(data)
	return nil
}

// workspaceDiff 在飞轮次「到目前为止改了多少文件」，喂运行中的进度芯片。
//
// 起点是 RunChat 开工时那张影子快照（见 WorkerHandler.snapLive），终点是此刻现拍的一张：
// 与轮次收尾写 files_json 用的是同一对端点、同一个 Diff，所以运行中的数字和事后芯片不会分叉。
// 会话不在飞（没在跑）/ 本机无 git / 快照失败 ⇒ files 给空数组，绝不给一个来路不明的计数。
//
// 捕获走 TryCapture（拿不到锁就报错，不排队）：这一条是 4 秒一次的轮询，要的是「现在大概
// 改了哪些」，而排队意味着等一次全树 `git add -A` —— 表现就是「点了发送、进度数字一动不动」。
// 撞上锁时回**上一次成功算出的那份**（存在 liveSnap.last 那份成对测量里），而不是回空：
// 回空会被前端当成「这轮还没改文件」，数字会闪一下没掉再涨回来。
// 一次都没成功过时（lastPayload 为空）才回空数组，那与「没改动」同形，但那一刻本来就没有任何依据。
func (h *FileHandler) workspaceDiff(c *services.Ctx) error {
	h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	live, running := h.owner.liveSnapOf(sid)
	data := jsonx.NewObject()
	arr := jsonx.NewArray()
	data.Put("active", running)
	data.Put("files", arr)
	if !running || h.owner.fileSnap == nil || !h.owner.fileSnap.Available() {
		c.Ok(data)
		return nil
	}
	to, err := h.owner.fileSnap.TryCapture(live.dir)
	if err != nil {
		if errors.Is(err, filesnap.ErrBusy) {
			if prev := jsonx.ParseArray(live.lastPayload()); prev != nil {
				data.Put("files", prev)
			}
		}
		c.Ok(data)
		return nil
	}
	cs, err := h.owner.fileSnap.Diff(live.dir, live.fromTree, to)
	if err != nil {
		c.Ok(data)
		return nil
	}
	if payload := filesnap.Encode(cs); payload != "" {
		live.putLast(payload, to)
		if parsed := jsonx.ParseArray(payload); parsed != nil {
			data.Put("files", parsed)
		}
	}
	c.Ok(data)
	return nil
}
