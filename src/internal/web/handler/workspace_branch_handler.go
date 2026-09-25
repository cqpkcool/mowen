package handler

// 分支管理弹层的后端：列分支（零 spawn）+ 检出 / 新建（用户点击才 spawn git）。
//
// 与只读芯片的分工（见 workspace_handler.go 与 filesnap/branch.go 的注释）：
//   - GET /workspace 那颗高频芯片继续直读 .git/HEAD，不 spawn —— 这条不变量不许破；
//   - 弹层打开时才问 /workspace/branches：列表本身仍是读 refs + packed-refs，
//     没装 git 的机器照样看得清「有哪些分支、在哪个上」；
//   - 检出 / 新建必须 git 二进制（绝不手写 refs 文件冒充），拿不到 git 时端点如实报
//     GIT_UNAVAILABLE，弹层把操作项禁用并说明原因，而不是演一次「成功」。
//
// 检出会重写工作区文件，所以任务在飞时一律 409 拒绝（判据与状态流的 busy 同源：
// dispatcher.RunningItems + bus.IsProducingAny，别在前端禁了就以为后端不用挡）。

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

func (h *FileHandler) registerBranchRoutes(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/workspace/branches", h.workspaceBranches)
		r.Post(p+"/:id/workspace/checkout", h.workspaceCheckout)
		r.Post(p+"/:id/workspace/branch-create", h.workspaceBranchCreate)
	}
}

// requireGitBin 写操作的前置闸门：fileSnap 未装配或本机没有 git 都算拿不到。
func (h *FileHandler) requireGitBin() *filesnap.Snapshooter {
	s := h.owner.fileSnap
	if s == nil || !s.HasGitBin() {
		panic(common.NewBizError("GIT_UNAVAILABLE", "本机没有可用的 git 二进制，无法执行该操作"))
	}
	return s
}

// workerBusy 该员工此刻是否有在飞轮次（含评审 producing 窗口），口径与状态流同源。
func (h *FileHandler) workerBusy(workerID string) bool {
	if len(h.owner.dispatcher.RunningItems(workerID)) > 0 {
		return true
	}
	return h.owner.bus.IsProducingAny(workerID)
}

// rejectWhileBusy 检出/新建会重写工作区文件，撞上在飞轮次就是「任务读到一半分支变了」。
// 409 的文案要给出路（等跑完再来），不只是拒绝。
func (h *FileHandler) rejectWhileBusy(workerID string) {
	if h.workerBusy(workerID) {
		panic(common.ErrConflict("该员工有任务正在运行，切换分支会改动它正在读写的文件；请等本轮结束或先停止任务。"))
	}
}

// workspaceBranches 本地分支清单 + 当前分支 + git 可得性。
// repo=false 时列表为空是结论不是失败（前端此时应走「初始化仓库」那一支）。
func (h *FileHandler) workspaceBranches(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	dir := h.dirFor(w)
	names, current, isRepo := filesnap.ListBranches(dir)
	arr := jsonx.NewArray()
	for _, n := range names {
		arr.Add(jsonx.NewObject().Put("name", n).Put("current", n == current))
	}
	data := jsonx.NewObject()
	data.Put("repo", isRepo)
	data.Put("git", h.owner.fileSnap != nil && h.owner.fileSnap.HasGitBin())
	data.Put("current", current)
	data.Put("branches", arr)
	data.Put("dir", dir)
	c.Ok(data)
	return nil
}

// workspaceCheckout POST {branch} → 检出该本地分支。
func (h *FileHandler) workspaceCheckout(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	branch := strings.TrimSpace(c.Body().Str("branch"))
	if !validBranchName(branch) {
		panic(common.ErrBadRequest("分支名不合法"))
	}
	h.rejectWhileBusy(w.ID)
	s := h.requireGitBin()
	dir := h.dirFor(w)
	if _, isRepo := filesnap.Branch(dir); !isRepo {
		panic(common.ErrConflict("该工作区还不是 git 仓库，先初始化再切换分支。"))
	}
	if err := s.CheckoutBranch(dir, branch); err != nil {
		c.Fail(409, common.CodeConflict, "检出失败："+err.Error())
		return nil
	}
	after, _ := filesnap.Branch(dir)
	c.Ok(jsonx.NewObject().Put("branch", after))
	return nil
}

// workspaceBranchCreate POST {branch} → 新建并切过去（与参照产品「新建分支」同语义：
// 建完不切的话用户下一步还是要切，不如一步到位）。
func (h *FileHandler) workspaceBranchCreate(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	branch := strings.TrimSpace(c.Body().Str("branch"))
	if !validBranchName(branch) {
		panic(common.ErrBadRequest("分支名不合法：需以字母或数字开头，可用 / . _ -，不能含空格与 ~^:?*[\\ 等保留字符"))
	}
	h.rejectWhileBusy(w.ID)
	s := h.requireGitBin()
	dir := h.dirFor(w)
	if _, isRepo := filesnap.Branch(dir); !isRepo {
		panic(common.ErrConflict("该工作区还不是 git 仓库，先初始化再新建分支。"))
	}
	names, _, _ := filesnap.ListBranches(dir)
	// 零提交（unborn）闸门：实测本机 git 2.39 在 unborn HEAD 上 `checkout -b` 会**成功**
	// —— 但它只把 HEAD 挪到一条不存在的 ref 上（refs/heads 里根本没有落盘，git 2.39 实测）。
	// 后果两条：防重复的清单在这时候永远是空的（同名连建两次都「成功」）；回包报的分支名
	// 和弹层清单对不上（列表侧判据是 refs，「仓库还没有提交」回路会继续挂着）。
	// 与其留一个看不见也删不掉的分支，不如挡死并给出路（弹层里就有补首次提交的按钮）。
	if len(names) == 0 {
		panic(common.ErrConflict("仓库还没有任何提交：此时新建的分支不会真实存在（git 只会挪动 unborn HEAD）。请在分支弹层点「补齐首次提交」后再新建分支。"))
	}
	for _, n := range names {
		if n == branch {
			panic(common.ErrConflict("分支 " + branch + " 已存在"))
		}
	}
	if err := s.CreateBranch(dir, branch); err != nil {
		c.Fail(409, common.CodeConflict, "新建分支失败："+err.Error())
		return nil
	}
	after, _ := filesnap.Branch(dir)
	c.Ok(jsonx.NewObject().Put("branch", after))
	return nil
}

// validBranchName git 分支名的保守前置校验（真正的裁判仍是 git 本身，这里只为把
// 明显的坏输入挡在 spawn 之前、并给出比 stderr 更可读的报错）：
//   - 首字符必须字母/数字（挡掉以 '-' 开头被当成 git 选项的参数注入面）；
//   - 允许字母数字与 . _ - /；
//   - 禁止 ".."（git 的 ref 格式在任何位置都不接受连续点）、连续斜杠、以 . 或 ".lock" 结尾、空段；
//   - 禁 `HEAD`：git 自己拒**创建**它（实测 2.39），但检出的存在性预检查的是磁盘 refs 清单 ——
//     外来的 refs/heads/HEAD（手工拷库/别的工具）会放预检过关，而 `checkout HEAD` 按保留符号
//     解析：原地不动、exit 0，调用方把「一步没走」报成检出成功，正是 pathspec 丢改动那族的假成功。
func validBranchName(s string) bool {
	if s == "" || len(s) > 200 {
		return false
	}
	if s == "HEAD" {
		return false
	}
	if strings.Contains(s, "..") {
		return false
	}
	first := s[0]
	if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z' || first >= '0' && first <= '9') {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
		case ch == '.' || ch == '_' || ch == '-':
		case ch == '/':
			if i+1 >= len(s) || s[i+1] == '/' {
				return false
			}
			if s[i+1] == '.' {
				return false
			}
		default:
			return false
		}
	}
	if strings.HasSuffix(s, ".") || strings.HasSuffix(s, ".lock") {
		return false
	}
	return true
}
