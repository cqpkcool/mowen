package handler

// 目录芯片弹层的后端：「打开目录」复用既有 POST /:id/files/open（沙箱内、path 缺省即根），
// 这里只补「切换工作目录」这一颗写端点。
//
// 为什么不直接让前端 PUT /:id {workingDir}：那条是员工编辑弹窗的通用保存口，
// 相对路径会被 ResolveWorkingDir 静默解析到**服务进程**的 cwd 下（不是用户以为的地方），
// 且没有忙闸门 —— 任务在飞时换目录，等于让它这一轮读写跨两个工作区，
// 与检出分支是同一类事故（判据同源，闸门也必须同源）。
// 所以本端点收紧为：只收绝对路径、危险目录按建员同一判据拒绝、目录不存在则当场建出来
// （DirPicker 里可以新建目录，选完回来目录必须还在）、忙时 409。

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

func (h *FileHandler) registerDirRoutes(r *services.Router) {
	for _, p := range PREFIXES {
		r.Post(p+"/:id/workspace/workdir-switch", h.workspaceWorkdirSwitch)
	}
}

// workspaceWorkdirSwitch 把员工的生效工作目录换成一个绝对路径并持久化。
// 回包自己组装（不走 data 那套）：dir 是归一化后的生效目录，前端芯片立刻按它显示；
// name 是它的目录名（芯片文案）；created 说清「这是顺手新建出来的目录」这件事。
func (h *FileHandler) workspaceWorkdirSwitch(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	raw := strings.TrimSpace(c.Body().Str("dir"))
	if raw == "" {
		panic(common.ErrBadRequest("请先选择一个目录。"))
	}
	if !filepath.IsAbs(raw) {
		panic(common.ErrBadRequest("工作目录必须是绝对路径（相对路径会解析到服务进程所在目录，不是你看到的位置）。"))
	}
	if forbidden, why := common.IsForbiddenWorkingDir(raw); forbidden {
		panic(common.ErrBadRequest("该目录不能用作工作区（" + why + "）。"))
	}
	// 换目录与检出分支同闸：在飞轮次的读写会跟着 HEAD 一起换地方。
	// 位置在一切磁盘动作之前 —— 被拒的意图连目录都不该建出来。
	h.rejectWhileBusy(w.ID)
	dir := common.AbsNorm(raw)
	created := false
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		if err != nil && !os.IsNotExist(err) {
			rethrow(err, "读取目录失败: "+dir)
		}
		if e := os.MkdirAll(dir, 0o755); e != nil {
			rethrow(e, "目录不存在且创建失败: "+dir)
		}
		created = true
	}
	w.WorkingDir = dir
	if _, err := h.owner.workers.Update(w); err != nil {
		rethrow(err, "保存工作目录失败")
	}
	// 与编辑弹窗同一收口：不失效缓存的话，下一轮拿到的还是旧目录。
	h.owner.InvalidateWorkerCache(w.ID)
	c.Ok(jsonx.NewObject().Put("dir", dir).Put("name", filepath.Base(dir)).Put("created", created))
	return nil
}
