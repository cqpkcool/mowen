package handler

// 任务级回退：把某个任务（连同它派生的子任务）动过的那些文件，换回**该任务开工之前**的样子。
//
// 基准取的是影子快照那一轮开工时的 tree（messages.snap_from），不是用户仓库里的任何提交：
//   · 用户没建过仓库也能回退，回退也不会往他的历史里塞提交；
//   · 范围只有清单点名的那些路径，任务之后用户自己动的别的文件一个字节都不碰。
//
// 处置（写回 / 删除）由 filesnap.PlanRestore 拿那张 tree 裁决，这里不参与判断 —— 本文件只负责
// 「哪一个任务、哪一条链、哪些路径、现在能不能动手」。
//
// 六道闸门按这个顺序过，顺序本身就是判据：
//  1. worker 归属（mustWorker）           → 404
//  2. sessionId + taskId 齐备              → 400
//  3. 任务确实属于该 worker + 该会话        → 404（taskId 是客户端给的，不能信）
//  4. 本机有 git 二进制                    → GIT_UNAVAILABLE（前端据此已经把按钮藏了，这一道
//     是给直连 API 的人留的：绝不用「成功」糊过去）
//  5. 该员工没有在飞轮次                   → 409（回退会重写工作区文件，与检出分支同一条判据）
//  6. 这条链真有开工快照，且基准读得出来    → 404
//
// GET（预览）与 POST（执行）走同一套 prep、同一次 PlanRestore：预览说「写回 3 个、删除 1 个」
// 而执行时变成别的数字，比直接报错更糟。POST 不接收客户端回传的清单 —— 那等于让用户点一下
// 按钮就能删任意工作区文件。

import (
	"errors"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

func (h *FileHandler) registerRevertRoutes(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/workspace/task-revert-plan", h.workspaceTaskRevertPlan)
		r.Post(p+"/:id/workspace/task-revert", h.workspaceTaskRevert)
	}
}

// revertPrep 过完六道闸门的产物：影子快照器、工作目录、文件沙箱上下文、回退依据。
type revertPrep struct {
	snap  *filesnap.Snapshooter
	dir   string
	ctx   *tsvc.ToolContext
	basis revertBasis
}

// revertBasis 一条任务链的回退依据。
type revertBasis struct {
	rounds []daosvc.RoundSnap // 该链里有基准快照的轮次，按 seq 升序
	paths  []string           // 各轮清单的并集，按首次出现的顺序（预览与执行同一个序）
	later  map[string]bool    // 路径 → 本链之后还有别的任务动过它（回退会连带抹掉那部分）
}

// baseline 回退到的那张 tree = 链里最早那一轮的开工快照。
func (b revertBasis) baseline() string {
	if len(b.rounds) == 0 {
		return ""
	}
	return b.rounds[0].SnapFrom
}

// noSnapshotWhy 第 6 闸门的前半句：这条链没有可用的开工快照。
//
// 三种成因（当时没装 git / 开工前快照失败 / 这一批任务跑在功能上线之前）对用户是同一条出路：
// 回退不了。所以并成一句，而不是给三个猜测性的分支。
const noSnapshotWhy = "这个任务没有留下开工快照（本机当时没有可用的 git，或快照在开工前就失败了），回退找不到基准。"

// treeGoneWhy 第 6 闸门的后半句：基准哈希还在，影子库里那份对象已经读不出来了。
const treeGoneWhy = "基准快照已经读不出来了（影子库被清理过，或工作目录后来换过），回退没有可比对的基准。"

// prepTaskRevert 依次过闸门，拒的就是 panic（与同族端点一致：BizError 由框架折算状态码）。
func (h *FileHandler) prepTaskRevert(c *services.Ctx) revertPrep {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	taskID := c.Str("taskId", "task_id")
	if isBlank(sid) || isBlank(taskID) {
		panic(common.ErrBadRequest("缺少 sessionId 或 taskId，不知道要回退哪个任务。"))
	}
	// 归属：只认「该 worker + 该会话」名下那条任务（与产物 / 明细同一口径）。
	var found bool
	for _, t := range h.owner.tasks.ListBySession(w.ID, sid) {
		if t.ID == taskID {
			found = true
			break
		}
	}
	if !found {
		panic(common.ErrNotFound("任务不存在"))
	}
	s := h.requireGitBin()
	h.rejectWhileBusy(w.ID)

	// 整条链一起算：派生的子任务是同一条链上的下游，「回退这次任务」要连它们动过的那几轮一起回，
	// 否则回退根任务只改了第一遍的文件，用户看到的是「点了没反应」。
	chain := map[string]bool{taskID: true}
	for _, id := range h.revertChain(taskID) {
		chain[id] = true
	}
	dir := h.dirFor(w)
	b, why := h.basisOf(sid, chain)
	if why != "" {
		panic(common.ErrNotFound(why))
	}
	return revertPrep{snap: s, dir: dir, ctx: h.fileCtxFor(w), basis: b}
}

// revertChain 该任务所在链的全部任务 id（含自身）。
//
// 与产物 / 明细同一条取法：先按 root 拉整链，拉不到再沿 parent 往下走（历史数据 root_task_id 未回填）。
func (h *FileHandler) revertChain(taskID string) []string {
	if root := h.owner.tasks.RootTaskID(taskID); root != "" {
		if ids := h.owner.tasks.ListChain(root); len(ids) > 0 {
			return append([]string{taskID}, ids...)
		}
	}
	if ids := h.owner.tasks.ChainFromRoot(taskID); len(ids) > 0 {
		return append([]string{taskID}, ids...)
	}
	return []string{taskID}
}

// basisOf 从该会话的全部轮次里挑出这条链的依据：基准、路径并集、「本链之后被动过」的标记。
//
// 一次 ListRoundSnaps 读全会话，不在循环里查库：这一条会被任务列表每一行间接用到。
func (h *FileHandler) basisOf(sid string, chain map[string]bool) (revertBasis, string) {
	b := revertBasis{later: map[string]bool{}}
	all := h.owner.conversations.ListRoundSnaps(sid)
	seen := map[string]bool{}
	maxSeq := 0
	for _, r := range all {
		if !chain[r.TaskID] {
			continue
		}
		b.rounds = append(b.rounds, r)
		if r.Seq > maxSeq {
			maxSeq = r.Seq
		}
		for _, p := range roundFilePaths(r.FilesJSON) {
			if seen[p] {
				continue
			}
			seen[p] = true
			b.paths = append(b.paths, p)
		}
	}
	// 只判 paths 一处就够：rounds 为空时 paths 必为空（路径只可能来自 rounds），
	// 先前置一条 `len(rounds)==0` 是永远不会单独命中的死分支 —— 变异测试证实了这一点。
	if len(b.paths) == 0 {
		// 两种来路同一句话：这条链压根没有带快照的轮次（当时无 git / 快照失败），
		// 或有快照但一个路径都没记下来。执行下去就是「什么都没做、报回退成功」，那是假结论。
		return b, noSnapshotWhy
	}
	for _, r := range all {
		if chain[r.TaskID] || r.Seq <= maxSeq {
			continue
		}
		for _, p := range roundFilePaths(r.FilesJSON) {
			b.later[p] = true
		}
	}
	return b, ""
}

// roundFilePaths 解析 files_json 里的路径（`[{path,kind,additions,deletions}]`）。
// 解析不出来回空：宁缺毋滥，绝不猜路径 —— 猜出来的路径会被真的删掉。
func roundFilePaths(filesJSON string) []string {
	arr := jsonx.ParseArray(filesJSON)
	if arr == nil {
		return nil
	}
	out := make([]string, 0, arr.Size())
	for i := 0; i < arr.Size(); i++ {
		o := arr.Obj(i)
		if o == nil {
			continue
		}
		if p := strings.TrimSpace(o.Str("path")); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// plan 拿基准 tree 定处置，再把每一条过一遍工具层沙箱。
//
// 为什么沙箱要补在这里而不是只在执行时挡：预览必须与执行同判据。只让 Restore 阶段拒越界的话，
// 弹窗会说「写回 ../outside.txt」而实际什么都没写 —— 那是一份骗人的清单。
// 判据用 ctx.Resolve（文件面板写入用的就是它），不另立第二套口径。
func (p revertPrep) plan() ([]filesnap.RestorePlan, int64, error) {
	plans, total, err := p.snap.PlanRestore(p.dir, p.basis.baseline(), p.basis.paths)
	if err != nil {
		return nil, total, err
	}
	for i := range plans {
		pl := &plans[i]
		if pl.Action == "" {
			continue
		}
		if _, rerr := p.ctx.Resolve(pl.Path); rerr != nil {
			pl.Reason = rerr.Error()
			pl.Action = ""
			pl.Blob = ""
			total -= pl.Size
			pl.Size = 0
		}
	}
	return plans, total, nil
}

// workspaceTaskRevertPlan GET ?sessionId=&taskId= → 回退前的预览（一个字节都不写）。
func (h *FileHandler) workspaceTaskRevertPlan(c *services.Ctx) error {
	p := h.prepTaskRevert(c)
	plans, total, err := p.plan()
	if err != nil {
		revertPlanError(err)
		return nil
	}
	c.Ok(revertPlanJSON(p.basis, plans, total))
	return nil
}

// workspaceTaskRevert POST {sessionId,taskId} → 真的落盘。
//
// 执行侧重新算一遍 plan，不接收客户端回传的清单（见文件头）。两次请求之间基准换过（用户又跑了
// 新任务、或影子库被清）时 PlanRestore 会失败并回 404，而不是照着旧预览硬写。
func (h *FileHandler) workspaceTaskRevert(c *services.Ctx) error {
	p := h.prepTaskRevert(c)
	plans, total, err := p.plan()
	if err != nil {
		revertPlanError(err)
		return nil
	}
	rep, err := p.snap.Restore(p.dir, plans, p.ctx.Resolve)
	if err != nil {
		// 整批作废的那一种（cat-file 起不来 / 读到一半断流 / 管道到点不再吐字节）：这时可能已写了
		// 几个文件，所以不回一份「部分成功」的账，只回这一句 —— 半份账比没账更容易让人做错决定。
		panic(common.ErrConflict("回退中途失败，未完成的文件不会继续写：" + err.Error()))
	}
	data := revertPlanJSON(p.basis, plans, total)
	data.Put("restored", pathsJSON(rep.Restored))
	data.Put("deleted", pathsJSON(rep.Deleted))
	data.Put("absent", pathsJSON(rep.Absent))
	sk := jsonx.NewArray()
	for _, s := range rep.Skipped {
		sk.Add(jsonx.NewObject().Put("path", s.Path).Put("why", s.Why))
	}
	data.Put("skipped", sk)
	fail := jsonx.NewObject()
	for path, why := range rep.Failed {
		fail.Put(path, why)
	}
	data.Put("failed", fail)
	c.Ok(data)
	return nil
}

// pathsJSON 一组路径画成与预览同形的行（只有 path 字段），前端一套渲染代码两边共用。
func pathsJSON(ps []string) jsonx.Array {
	arr := jsonx.NewArray()
	for _, p := range ps {
		arr.Add(jsonx.NewObject().Put("path", p))
	}
	return arr
}

// revertPlanJSON 预览载荷：处置逐行 + 汇总数字。弹窗与执行回执共用一份形状，
// 这样「执行完把那几行勾掉」不需要前端再拼一次字段名。
func revertPlanJSON(b revertBasis, plans []filesnap.RestorePlan, total int64) jsonx.Object {
	rows := jsonx.NewArray()
	var restores, deletes, skips int
	for _, p := range plans {
		o := jsonx.NewObject()
		o.Put("path", p.Path)
		o.Put("action", string(p.Action))
		o.Put("size", p.Size)
		o.Put("reason", p.Reason)
		o.Put("laterTouched", b.later[p.Path])
		switch {
		case p.Reason != "":
			skips++
		case p.Action == filesnap.ActionRestore:
			restores++
		case p.Action == filesnap.ActionDelete:
			deletes++
		}
		rows.Add(o)
	}
	data := jsonx.NewObject()
	data.Put("files", rows)
	data.Put("restoreCount", restores)
	data.Put("deleteCount", deletes)
	data.Put("skipCount", skips)
	data.Put("totalBytes", total)
	data.Put("baseline", b.baseline())
	if len(b.rounds) > 0 {
		data.Put("baselineMessageId", b.rounds[0].MessageID)
	}
	return data
}

// revertPlanError 把 filesnap 的失败折算成给用户的答复。两种情况一律不回 200 ——
// 「什么都没做」和「做完了」在界面上必须分得开。
//
// 这里刻意**不**重复判 git：本机有没有 git 的唯一判据长在 requireGitBin（第 4 闸门），
// 两处各判一次就会出现「同一件事两个码」，而变异测试证明第二处永远不会被走到。
func revertPlanError(err error) {
	if errors.Is(err, filesnap.ErrTreeGone) {
		panic(common.ErrNotFound(treeGoneWhy))
	}
	// 上界那一条（「要写回的正文共 N MB，先清掉大文件再回退」）本来就是说给人听的，照原文回；
	// 文案由 filesnap 自己钉住（TestPlanRestoreSizeGate），这里只负责给它一个 HTTP 形状。
	panic(common.ErrBadRequest(err.Error()))
}
