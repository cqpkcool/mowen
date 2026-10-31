package handler

// 任务级回退端点。这层要钉的不是「git 能不能写回文件」（filesnap 自己钉过了），而是四件事：
// 哪一条链算这次任务、哪些路径进候选集、六道闸门按什么顺序拒、预览与落盘是不是同一份账。
//
// 夹具全部走真实的 captureWorkspaceBefore：影子快照、files_json、snap_from 都由那一轮真跑出来。
// 手搓 JSON 塞进库里只能证明解析器自洽，证明不了「点这个按钮真的把磁盘换回去了」。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// callRevert 直调回退端点：GET 传 "?a=b"，POST 传 JSON 正文。
func callRevert(t *testing.T, fn func(*services.Ctx) error, method, pathTmpl, payload string) (int, string, string, jsonx.Object) {
	t.Helper()
	var req *http.Request
	if method == http.MethodGet {
		req = httptest.NewRequest(method, pathTmpl+payload, nil)
	} else {
		req = httptest.NewRequest(method, pathTmpl, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	c := services.NewCtx(rec, req, pathTmpl, map[string]string{"id": "w1"})
	var raw string
	func() {
		defer func() {
			if p := recover(); p != nil {
				be, ok := p.(*common.BizError)
				if !ok {
					t.Fatalf("端点 panic 了非 BizError 的值：%#v", p)
				}
				b, _ := json.Marshal(map[string]any{"ok": false, "code": be.Code, "message": be.Msg})
				raw = string(b)
			}
		}()
		if err := fn(c); err != nil {
			t.Fatalf("handler 不该返回 err：%v", err)
		}
		raw = rec.Body.String()
	}()
	var env struct {
		OK      bool           `json:"ok"`
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if e := json.Unmarshal([]byte(raw), &env); e != nil {
		t.Fatalf("响应不是 JSON：%s", raw)
	}
	status := rec.Code
	if !env.OK && rec.Code == 200 {
		status = common.HTTPStatus(env.Code)
	}
	if env.Data == nil {
		env.Data = map[string]any{}
	}
	return status, env.Code, env.Message, jsonx.Object(env.Data)
}

// revertRound 复刻生产一轮：先落 assistant 行（带 task_id），再开工快照 → 改文件 → 收尾。
// 顺序不能换：captureWorkspaceBefore 的收尾函数写的是「会话最后一条 assistant 消息」。
func revertRound(t *testing.T, h *WorkerHandler, taskID string, mutate func()) {
	t.Helper()
	h.conversations.AppendMessage(&daosvc.MessageRow{
		SessionID: "s1", TaskID: taskID, Role: "assistant", Content: "改好了",
	})
	finish := h.captureWorkspaceBefore("w1", "s1")
	mutate()
	finish()
}

// revertFixture 一条链：根任务动过 keep.txt（改）与 new.txt（新建），修订子任务又改了 keep.txt。
// 另有一趟无关任务动了 other.txt —— 它必须不在回退范围里。
func revertFixture(t *testing.T) (*FileHandler, *WorkerHandler, string, string, string) {
	t.Helper()
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	root := h.tasks.Insert("w1", "s1", "写点东西", "", "[]", "agent")
	child := h.tasks.InsertChild("w1", "s1", "按反馈再改一版", "", "[]", "agent", root, "user", "")

	mkFile(t, work, "keep.txt", "原始内容\n")
	revertRound(t, h, root, func() {
		mkFile(t, work, "keep.txt", "第一遍\n")
		mkFile(t, work, "new.txt", "新建的\n")
	})
	// 链外任务夹在两环之间动过 new.txt：它 seq 比链里最晚那一轮**小**，所以不算「之后被动过」。
	// 这一格专门用来咬「maxSeq 算反」那种写法——少了它，later 的判据怎么错都看不出来。
	pre := h.tasks.Insert("w1", "s1", "夹在中间的另一件事", "", "[]", "agent")
	revertRound(t, h, pre, func() {
		mkFile(t, work, "new.txt", "别的任务先改的\n")
	})
	revertRound(t, h, child, func() {
		mkFile(t, work, "keep.txt", "修订之后\n")
	})
	// 之后另一个任务又碰了 keep.txt：预览要把它标出来（回退会连带抹掉那一步）。
	other := h.tasks.Insert("w1", "s1", "另一件事", "", "[]", "agent")
	revertRound(t, h, other, func() {
		mkFile(t, work, "keep.txt", "别的任务改的\n")
		mkFile(t, work, "other.txt", "与本任务无关\n")
	})
	return NewFileHandler(h), h, work, root, other
}

func planRows(d jsonx.Object) []jsonx.Object {
	return d.Arr("files").Objects()
}

func rowOf(t *testing.T, d jsonx.Object, rel string) jsonx.Object {
	t.Helper()
	for _, o := range planRows(d) {
		if o.Str("path") == rel {
			return o
		}
	}
	t.Fatalf("预览里没有 %s：%s", rel, d.JSON())
	return nil
}

func planQuery(sid, tid string) string {
	return "?sessionId=" + sid + "&taskId=" + tid
}

func planBody(sid, tid string) string {
	return `{"sessionId":"` + sid + `","taskId":"` + tid + `"}`
}

// TestRevertPlanSpansChainAndStaysScoped 预览取整条链的并集，且只含这条链动过的路径。
func TestRevertPlanSpansChainAndStaysScoped(t *testing.T) {
	fh, _, work, root, _ := revertFixture(t)

	st, code, msg, d := callRevert(t, fh.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", root))
	mustOK(t, st, code, msg, d)
	if d.Int("restoreCount") != 1 || d.Int("deleteCount") != 1 {
		t.Fatalf("该是「写回 keep.txt、删除 new.txt」，实际 %s", d.JSON())
	}
	if got := rowOf(t, d, "keep.txt").Str("action"); got != string(filesnap.ActionRestore) {
		t.Fatalf("基准里有 keep.txt，处置应为 restore，实际 %q", got)
	}
	if got := rowOf(t, d, "new.txt").Str("action"); got != string(filesnap.ActionDelete) {
		t.Fatalf("基准里没有 new.txt，处置应为 delete，实际 %q", got)
	}
	// 无关文件既不能进清单、也不能被删。
	for _, o := range planRows(d) {
		if o.Str("path") == "other.txt" {
			t.Fatalf("别的任务新建的文件进了候选集：%s", d.JSON())
		}
	}
	if !existsIn(work, "other.txt") {
		t.Fatal("别的任务新建的文件不该被动")
	}
	if !rowOf(t, d, "keep.txt").Bool("laterTouched") {
		t.Fatal("keep.txt 在本链之后又被别的任务改过，预览必须标出来（否则用户以为只是回到自己那一版）")
	}
	if rowOf(t, d, "new.txt").Bool("laterTouched") {
		t.Fatal("new.txt 只被链**之前**那一轮碰过，不该标成「之后被动过」")
	}
	if d.Str("baseline") == "" {
		t.Fatal("回包要带基准哈希，前端据此说明「回到哪一版」")
	}
}

// TestRevertFromChildTaskIsSameWhole 从子任务那一行点回退，与从根任务点的是同一份账：
// 只回修订那一轮的话，用户看到的是一个「回到中间态」的假结果。
func TestRevertFromChildTaskIsSameWhole(t *testing.T) {
	fh, _, _, root, _ := revertFixture(t)
	// 子任务 id 直接从链里取（夹具建的 child 不在返回值里，按链查一次）。
	ids := fh.owner.tasks.ListChain(root)
	var child string
	for _, id := range ids {
		if id != root {
			child = id
		}
	}
	if child == "" {
		t.Fatalf("夹具该有根 + 修订两环，实际 %v", ids)
	}
	_, _, _, a := callRevert(t, fh.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", root))
	_, _, _, b := callRevert(t, fh.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", child))
	if a.JSON() != b.JSON() {
		t.Fatalf("同一链两个入口的预览不一致：\n根=%s\n子=%s", a.JSON(), b.JSON())
	}
}

// TestRevertExecutesRestoresBaselineBytes 执行后磁盘上必须逐字节等于开工之前那一份。
//
// 这一格是整个功能的唯一承诺。预览漂亮而盘上没变（或变成中间态）都算失败。
func TestRevertExecutesRestoresBaselineBytes(t *testing.T) {
	fh, _, work, root, _ := revertFixture(t)

	st, code, msg, d := callRevert(t, fh.workspaceTaskRevert, http.MethodPost,
		"/api/ai/workers/:id/workspace/task-revert", planBody("s1", root))
	mustOK(t, st, code, msg, d)
	if got := readWork(t, work, "keep.txt"); got != "原始内容\n" {
		t.Fatalf("keep.txt 没回到开工前：%q", got)
	}
	if existsIn(work, "new.txt") {
		t.Fatal("任务新建的 new.txt 必须被删掉")
	}
	if !existsIn(work, "other.txt") {
		t.Fatal("无关文件被牵连删除")
	}
	if n := len(d.Arr("restored").Objects()); n != 1 {
		t.Fatalf("restored 账上该只有 keep.txt，实际 %d：%s", n, d.JSON())
	}
	if n := len(d.Arr("deleted").Objects()); n != 1 {
		t.Fatalf("deleted 账上该只有 new.txt，实际 %d：%s", n, d.JSON())
	}
	// 回执与预览同一形状：同一批路径、同样的处置。
	if d.Int("restoreCount") != 1 || d.Int("deleteCount") != 1 {
		t.Fatalf("回执汇总与预览不一致：%s", d.JSON())
	}
}

// TestRevertNeverTrustsClientFileList POST 只认服务端重算出来的清单。
// 客户端多塞一个 files 数组（哪怕形状与预览一模一样）必须一个字节都不影响。
func TestRevertNeverTrustsClientFileList(t *testing.T) {
	fh, _, work, root, _ := revertFixture(t)
	mkFile(t, work, "untouched.txt", "别删我\n")

	body := `{"sessionId":"s1","taskId":"` + root +
		`","files":[{"path":"untouched.txt","action":"delete"}]}`
	st, code, msg, _ := callRevert(t, fh.workspaceTaskRevert, http.MethodPost,
		"/api/ai/workers/:id/workspace/task-revert", body)
	mustOK(t, st, code, msg, jsonx.NewObject())
	if !existsIn(work, "untouched.txt") {
		t.Fatal("客户端回传的文件清单被执行了")
	}
}

// TestRevertGateOrder 闸门顺序：越靠「这台机器根本做不了」的判断越先给，
// 归属排在它之前（不给无关任务泄露「这台机器有没有装 git」）。
func TestRevertGateOrder(t *testing.T) {
	fh, h, work, root, _ := revertFixture(t)
	// 先确认这一条链本来是能回退的（否则下面每一条红都可能来自夹具）。
	if st, _, _, _ := callRevert(t, fh.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", root)); st != 200 {
		t.Fatalf("夹具基线就该能预览，实际 %d", st)
	}

	// 1) 任务不属于这个会话 → 404，且发生在 git 判断之前。
	t.Setenv("MOWEN_GIT_BIN", "off")
	fh2 := NewFileHandler(h)
	fh2.owner.fileSnap = filesnap.New(t.TempDir())
	if fh2.owner.fileSnap.HasGitBin() {
		t.Fatal("MOWEN_GIT_BIN=off 下不该还有 git 二进制")
	}
	if st, _, msg, _ := callRevert(t, fh2.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", "根本没有这个任务")); st != 404 ||
		!strings.Contains(msg, "任务不存在") {
		// 只判 404 不够：没有快照也是 404，两句必须分得开（前一句是「你查的东西不对」）。
		t.Fatalf("陌生 taskId 该先撞归属闸门(404 任务不存在)，实际 %d %q", st, msg)
	}
	// 2) 归属过了才轮到 git 不可用。
	st, code, _, _ := callRevert(t, fh2.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", root))
	if code != "GIT_UNAVAILABLE" {
		t.Fatalf("无 git 该回 GIT_UNAVAILABLE，实际 %d %s %s", st, code, "响应无 message")
	}
	if st == 200 {
		t.Fatal("无 git 绝不能演一次成功")
	}
	_ = work
}

// TestRevertBusyIsConflictNotSilent 有在飞轮次时 409：回退会重写任务正在读写的文件。
// 判据接线用真的（bus），所以这里制造一个 producing 窗口而不是给 workerBusy 开后门。
func TestRevertBusyIsConflictNotSilent(t *testing.T) {
	fh, h, _, root, _ := revertFixture(t)
	if !h.bus.StartProducing("w1", "s1") {
		t.Fatal("夹具没能进入生产窗口")
	}
	defer h.bus.EndProducing("w1", "s1")

	st, code, msg, _ := callRevert(t, fh.workspaceTaskRevert, http.MethodPost,
		"/api/ai/workers/:id/workspace/task-revert", planBody("s1", root))
	if st != 409 || code != common.CodeConflict {
		t.Fatalf("在飞时该 409，实际 %d %s %s", st, code, msg)
	}
	if !strings.Contains(msg, "正在运行") {
		t.Fatalf("409 要给出路（等本轮结束），实际 %q", msg)
	}
}

// TestRevertWithoutBaselineSnapshotSaysSo 那一轮压根没快照（当时无 git）：404 并说清是没基准，
// 而不是「回退成功、0 个文件」——后者会被读成「这个任务什么都没改」。
func TestRevertWithoutBaselineSnapshotSaysSo(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git") // 无 git 时这条链压根建不起快照，测的就不是这一格了
	}
	fh := NewFileHandler(h)
	root := h.tasks.Insert("w1", "s1", "写点东西", "", "[]", "agent")
	// 有 git 才建得起链，但快照要走「失败」那一支：直接把清单写进库、snap_from 留空。
	h.conversations.AppendMessage(&daosvc.MessageRow{SessionID: "s1", TaskID: root, Role: "assistant", Content: "好"})
	if !h.conversations.UpdateLastAssistantRound("s1", `[{"path":"x.txt","kind":"added"}]`, "", "") {
		t.Fatal("夹具没挂上清单")
	}
	mkFile(t, work, "x.txt", "1\n")

	st, code, msg, _ := callRevert(t, fh.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", root))
	if st == 200 || code != "NOT_FOUND" {
		t.Fatalf("没有基准必须 404，实际 %d %s %s", st, code, msg)
	}
	if !strings.Contains(msg, "快照") {
		t.Fatalf("要说清是「没有快照」，实际 %q", msg)
	}
	if !existsIn(work, "x.txt") {
		t.Fatal("拒绝的那一条绝不能动盘")
	}
}

// TestRevertTreeGoneIsNotFound 基准哈希在库、对象不在（影子库被清 / 换过工作目录）：
// 404 且那句是「读不出来」，不能与「没有快照」混成一句 —— 两句的出路不同。
func TestRevertTreeGoneIsNotFound(t *testing.T) {
	fh, h, _, root, _ := revertFixture(t)
	h.fileSnap = filesnap.New(t.TempDir()) // 换一台空影子库
	if !h.fileSnap.HasGitBin() {
		t.Skip("本机无 git")
	}
	st, code, msg, _ := callRevert(t, fh.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", root))
	if st == 200 || code != "NOT_FOUND" {
		t.Fatalf("读不出基准该 404，实际 %d %s %s", st, code, msg)
	}
	if !strings.Contains(msg, "读不出来") {
		t.Fatalf("该说「基准读不出来」而不是「没有快照」，实际 %q", msg)
	}
}

// TestRevertEscapingPathIsSkippedNotWritten 清单里混进一个越界路径（库里已有的坏数据）：
// 预览与执行必须同判据 —— 弹窗里那一行就标着不动，而不是「预览列它、执行不写它」。
//
// 两条判据是分层的：`..` 这类形状由 filesnap.normalizeSnapPath 挡（它自己的单测覆盖），
// handler 里那一道 ctx.Resolve 挡的是「形状合法但真实位置出界」（工作区内一个指向外面的符号链接），
// 顺带保证预览那一份账与执行用的是同一套沙箱结论。
//
// 造法：拿链上已有的有效基准哈希，另起一轮把 files_json 写成 `../outside.txt`。
// 走 UpdateLastAssistantRound 而不是手改 SQL —— 那正是生产写这一列的唯一入口，
// 用它造出来的形状才是真会出现的形状。
func TestRevertEscapingPathIsSkippedNotWritten(t *testing.T) {
	fh, h, work, root, _ := revertFixture(t)
	_, from, _, ok := h.conversations.MessageSnap(lastAssistantMsg(t, h, root).ID)
	if !ok || from == "" {
		t.Fatal("夹具第一轮该有基准快照")
	}
	h.conversations.AppendMessage(&daosvc.MessageRow{
		SessionID: "s1", TaskID: root, Role: "assistant", Content: "坏数据那一轮",
	})
	if !h.conversations.UpdateLastAssistantRound("s1",
		`[{"path":"../outside.txt","kind":"added"}]`, from, from) {
		t.Fatal("越界清单没挂上")
	}
	outside := filepath.Join(work, "..", "outside.txt")

	st, code, msg, d := callRevert(t, fh.workspaceTaskRevert, http.MethodPost,
		"/api/ai/workers/:id/workspace/task-revert", planBody("s1", root))
	mustOK(t, st, code, msg, d)
	var row jsonx.Object
	for _, o := range planRows(d) {
		if strings.Contains(o.Str("path"), "outside.txt") {
			row = o
		}
	}
	if row == nil {
		t.Fatalf("越界路径也要出现在账上（标成不动），实际 %s", d.JSON())
	}
	if row.Str("action") != "" || row.Str("reason") == "" {
		t.Fatalf("这一行该是「不动 + 说明原因」，实际 %s", row.JSON())
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("越界路径被写了")
	}
}

// lastAssistantMsg 该任务名下最后一条 assistant 消息（它的 id 就是那一轮收据的行 id）。
func lastAssistantMsg(t *testing.T, h *WorkerHandler, taskID string) *daosvc.MessageRow {
	t.Helper()
	rows, err := h.conversations.ListHistory("s1", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	var last *daosvc.MessageRow
	for _, r := range rows {
		if r.Role == "assistant" && r.TaskID == taskID {
			last = r
		}
	}
	if last == nil {
		t.Fatalf("夹具里没有 task=%s 的 assistant 消息", taskID)
	}
	return last
}

// TestRevertEmptyPathListIsNotFakeSuccess 有基准、却一个路径都没有（清单里的 path 全是空白）：
// 必须是「没有可回退的东西」这一句，而不是把空候选集交给 filesnap —— 那要么报一句来路不明的
// 「基准读不出来」，要么（更糟）执行成「什么都没做，回退成功」。
func TestRevertEmptyPathListIsNotFakeSuccess(t *testing.T) {
	fh, h, _, root, _ := revertFixture(t)
	_, from, _, ok := h.conversations.MessageSnap(lastAssistantMsg(t, h, root).ID)
	if !ok || from == "" {
		t.Fatal("夹具第一轮该有基准快照")
	}
	// 另起一个任务，它那一轮有基准快照、清单里却只有空白路径（老数据/写坏的清单）。
	solo := h.tasks.Insert("w1", "s1", "只有空清单的这一件", "", "[]", "agent")
	h.conversations.AppendMessage(&daosvc.MessageRow{
		SessionID: "s1", TaskID: solo, Role: "assistant", Content: "好",
	})
	if !h.conversations.UpdateLastAssistantRound("s1", `[{"path":"  ","kind":"modified"}]`, from, from) {
		t.Fatal("夹具没挂上空清单")
	}
	st, code, msg, _ := callRevert(t, fh.workspaceTaskRevertPlan, http.MethodGet,
		"/api/ai/workers/:id/workspace/task-revert-plan", planQuery("s1", solo))
	if st == 200 || code != "NOT_FOUND" {
		t.Fatalf("空候选集必须拒掉，实际 %d %s %s", st, code, msg)
	}
	if strings.Contains(msg, "读不出来") {
		t.Fatalf("别把空清单报成「基准读不出来」，那是另一件事实：%q", msg)
	}
}

// TestSessionTasksCanRevertFollowsChain 任务列表每一行的 canRevert：判据是「这条链有没有基准快照」，
// 不是「这一行自己跑过没有」。
//
// 为什么必须按链根算：回退子任务与回退根任务是同一份账（TestRevertFromChildTaskIsSameWhole），
// 那么「压根没跑过的那个子任务」也必须能点 —— 它点下去回退的是整条链。若这里按行自身的轮次判，
// 界面上就会出现「同一链两行，一行有按钮、一行没有」，而两行的效果本来就该相同。
// 反过来，一轮压根没快照的任务必须 false，否则按钮点开永远是那句 404。
func TestSessionTasksCanRevertFollowsChain(t *testing.T) {
	_, h, work, root, _ := revertFixture(t)
	// 链上再加一环：它自己压根没跑过（没有 assistant 轮次），但所属链有基准。
	never := h.tasks.InsertChild("w1", "s1", "还没轮到我了", "", "[]", "agent", root, "user", "")
	// 与链无关的两行：有轮次但没基准 / 有基准但清单里一个有效路径都没有。
	blank := h.tasks.Insert("w1", "s1", "这一件当时没装 git", "", "[]", "agent")
	h.conversations.AppendMessage(&daosvc.MessageRow{SessionID: "s1", TaskID: blank, Role: "assistant", Content: "好"})
	if !h.conversations.UpdateLastAssistantRound("s1", `[{"path":"keep.txt"}]`, "", "") {
		t.Fatal("夹具没挂上「无基准」那一轮")
	}
	_, from, _, ok := h.conversations.MessageSnap(lastAssistantMsg(t, h, root).ID)
	if !ok || from == "" {
		t.Fatal("夹具第一轮该有基准快照")
	}
	empty := h.tasks.Insert("w1", "s1", "有快照但清单是空的", "", "[]", "agent")
	h.conversations.AppendMessage(&daosvc.MessageRow{SessionID: "s1", TaskID: empty, Role: "assistant", Content: "好"})
	if !h.conversations.UpdateLastAssistantRound("s1", `[{"path":"  ","kind":"modified"}]`, from, from) {
		t.Fatal("夹具没挂上空清单那一轮")
	}

	router := services.NewRouter()
	NewWorkerQueryHandler(h).register(router)
	st, resp := doReq(t, router, "GET", "/api/ai/workers/w1/session-tasks?sessionId=s1", "")
	if st != 200 || resp["ok"] != true {
		t.Fatalf("列表端点该 200，实际 %d %v", st, resp)
	}
	list, _ := resp["data"].([]any)
	if len(list) == 0 {
		t.Fatal("夹具里的任务一条都没回")
	}
	want := map[string]bool{root: true, never: true, blank: false, empty: false}
	got := map[string]any{}
	for _, v := range list {
		row, _ := v.(map[string]any)
		id, _ := row["id"].(string)
		got[id] = row["canRevert"]
	}
	for id, expect := range want {
		if got[id] != expect {
			t.Fatalf("任务 %s 的 canRevert 该是 %v，实际 %v（整包 %v）", id, expect, got[id], got)
		}
	}
	// 这一行的另一半：canRevert 与 git 无关。上面四行是在「本机有 git」的夹具里判出来的，
	// 无 git 时快照本来就不存在，所以 false 来自数据而不是来自探测 —— 前端据此把整类按钮藏起来。
	_ = work
}

// TestSessionTaskRowsSingleProducer 静态围栏：任务列表的两个出口（REST 与 SSE 推送）必须共用一份构造。
//
// 为什么这条只能钉形状、单测钉不住：SSE 那一份会**覆盖**前端已经渲染的列表，所以只要它自己再拼
// 一遍行，新加的字段（这一批是 canRevert）就在「跑完一轮不刷新」时消失。两个出口各自的用例都会绿，
// 漏的那个只有人手点出来 —— 正是要防的那一类。
func TestSessionTaskRowsSingleProducer(t *testing.T) {
	sse := testFuncBody(t, readSelf(t, "status_stream_handler.go"),
		"func (h *StatusStreamHandler) buildSessionTasksPayload(")
	if !strings.Contains(sse, "sessionTaskRows(") {
		t.Fatal("SSE 推送不再走共用构造：它覆盖渲染，之后每加一个字段都会在这一面丢掉")
	}
	if strings.Contains(sse, "TaskIDsWithOutput(") {
		t.Fatal("SSE 那一份又自己拼了一遍任务行（两个生产者）")
	}
	rows := testFuncBody(t, readSelf(t, "worker_query_tasks.go"),
		"func (h *WorkerHandler) sessionTaskRows(")
	for _, want := range []string{`obj.Put("canRevert"`, "revertible[revertRootOf(t)]", "attachFailReason("} {
		if !strings.Contains(rows, want) {
			t.Fatalf("共用构造里少了 %s：这一面少了，两个出口的列表就不是一份东西", want)
		}
	}
}

func existsIn(work, rel string) bool {
	_, err := os.Lstat(filepath.Join(work, filepath.FromSlash(rel)))
	return err == nil
}

func readWork(t *testing.T, work, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(work, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	return string(b)
}
