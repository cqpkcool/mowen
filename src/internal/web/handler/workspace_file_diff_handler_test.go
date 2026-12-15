package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// 改动明细那一行的逐行 diff 端点。这层要钉的不是「git 能不能算 diff」（filesnap 自己钉过了），
// 而是三件事：基准取的是**哪一对**快照、客户端递来的路径能不能逃出沙箱、看不了的时候说哪句话。

// callGET 直调一个只读端点，按 HTTP 层的口径返回（成功取 data，失败取 code/message）。
// 与 callPOST 同一套合流规则：panic(BizError) 不经 recorder，按业务码折算状态码。
func callGET(t *testing.T, fn func(*services.Ctx) error, query string) (int, string, string, jsonx.Object) {
	t.Helper()
	path := "/api/ai/workers/:id/workspace-file-diff"
	r := httptest.NewRequest(http.MethodGet, path+query, nil)
	rec := httptest.NewRecorder()
	c := services.NewCtx(rec, r, path, map[string]string{"id": "w1"})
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

func mustOK(t *testing.T, st int, code, msg string, data jsonx.Object) jsonx.Object {
	t.Helper()
	if st != 200 || code != "" {
		t.Fatalf("该成功，实际 %d %s %s", st, code, msg)
	}
	return data
}

// assistantMsg 取本轮落库的那条 assistant 消息（收据的行 id 就是它的 id）。
func assistantMsg(t *testing.T, conv daosvc.IConversationDao, sid string) *daosvc.MessageRow {
	t.Helper()
	rows, err := conv.ListHistory(sid, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	var last *daosvc.MessageRow
	for _, r := range rows {
		if r.Role == "assistant" {
			last = r
		}
	}
	if last == nil {
		t.Fatal("夹具里应有 assistant 消息")
	}
	return last
}

func diffQuery(sid, mid, rel string) string {
	q := "?sessionId=" + sid + "&path=" + rel
	if mid != "" {
		q += "&messageId=" + mid
	}
	return q
}

// addedLines 数一遍 diff 里的净增行（排除 +++ 头部）。
func addedLines(patch string) int {
	n := 0
	for _, l := range strings.Split(patch, "\n") {
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			n++
		}
	}
	return n
}

func removedLines(patch string) int {
	n := 0
	for _, l := range strings.Split(patch, "\n") {
		if strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---") {
			n++
		}
	}
	return n
}

// mkFile 往工作区写一个文件（连目录一起建）。刻意不叫 write：那名字在别的包里另有其义。
func mkFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestFileDiffByMessageIsExactlyThatRound 轮末收据：基准必须是**那一轮**那一对快照。
//
// 这一格是整条功能的关键，也是最容易做错的形状：如果历史那一条路退化成「拿开工端点 + 现拍」，
// 那么第 1 轮的收据会显示「第 1 轮 + 之后所有轮」的改动，而界面上一切正常 —— 芯片数字对、
// diff 能开、没有报错。所以这里在第一轮收尾之后又往同一个文件写了一行，它必须不出现在 patch 里。
func TestFileDiffByMessageIsExactlyThatRound(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	fh := NewFileHandler(h)
	finish := h.captureWorkspaceBefore("w1", "s1")
	mkFile(t, work, filepath.Join("sub", "a.txt"), "1\n2\n3\n")
	finish()

	msg := assistantMsg(t, h.conversations, "s1")
	if msg.Files == "" || msg.Files == "[]" {
		t.Fatalf("夹具这一轮该有改动清单：%q", msg.Files)
	}
	// 第二轮之后再往同一个文件写：点第一轮的行只该看到第一轮。
	mkFile(t, work, filepath.Join("sub", "a.txt"), "1\n2\n3\n4\n5\n6\n7\n8\n9\n后来写的\n")

	st, code, _, d := callGET(t, fh.workspaceFileDiff, diffQuery("s1", msg.ID, "sub/a.txt"))
	mustOK(t, st, code, "", d)
	patch := d.Str("patch")
	if got := addedLines(patch); got != 3 {
		t.Fatalf("第一轮净增 3 行，实际 patch 里有 %d 行 +%s", got, patch)
	}
	if strings.Contains(patch, "后来写的") {
		t.Fatalf("把之后的改动混进了第一轮的 diff：%s", patch)
	}
	if d.Str("path") != "sub/a.txt" {
		t.Fatalf("回显路径该是沙箱内的相对路径（正斜杠），实际 %q", d.Str("path"))
	}
	if !strings.Contains(patch, "+++ b/sub/a.txt") {
		t.Fatalf("patch 里该带文件头，前端按它定位：\n%s", patch)
	}
	if d.Bool("truncated") {
		t.Fatal("三个文件头不该被截断")
	}
}

// TestFileDiffLiveUsesCurrentSnapshot 运行中：只带 sessionId，终点就是此刻现拍那一张，
// 与芯片上那个 +A −M 同一对端点 ⇒ 点开的行数加起来必然等于芯片的数字。
func TestFileDiffLiveUsesCurrentSnapshot(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	fh := NewFileHandler(h)
	finish := h.captureWorkspaceBefore("w1", "s1")
	mkFile(t, work, "b.txt", "x\ny\n")

	st, code, _, d := callGET(t, fh.workspaceFileDiff, diffQuery("s1", "", "b.txt"))
	mustOK(t, st, code, "", d)
	if got := addedLines(d.Str("patch")); got != 2 {
		t.Fatalf("运行中该看到刚写的 2 行，实际 %d：\n%s", got, d.Str("patch"))
	}
	// 收尾后在飞登记消失：这时只剩收据那一条路（messageId），没有「拿开工快照对现拍」的兜底。
	finish()
	st2, code2, msg2, _ := callGET(t, fh.workspaceFileDiff, diffQuery("s1", "", "b.txt"))
	if st2 == 200 {
		t.Fatal("轮次已收尾，只带 sessionId 不该还能读到 diff")
	}
	if code2 != "NOT_FOUND" || !strings.Contains(msg2, "快照") {
		t.Fatalf("收尾后该回「这一轮没记下来」这一类话，实际 %s %s", code2, msg2)
	}
}

// TestFileDiffShowsDeletedFileContent 删掉的文件：预览窗体永远打不开它（磁盘上已经没有这份内容），
// diff 是用户能看到「删掉了什么」的唯一出口。裁定里点名要换掉预览，这一格就是换的理由。
func TestFileDiffShowsDeletedFileContent(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	fh := NewFileHandler(h)
	mkFile(t, work, "gone.txt", "留着\n删掉了\n")
	finish := h.captureWorkspaceBefore("w1", "s1")
	if err := os.Remove(filepath.Join(work, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	finish()
	msg := assistantMsg(t, h.conversations, "s1")
	if kind := kindOf(t, msg.Files, "gone.txt"); kind != filesnap.KindDeleted {
		t.Fatalf("夹具该记成 deleted，实际 %q", kind)
	}
	st, code, _, d := callGET(t, fh.workspaceFileDiff, diffQuery("s1", msg.ID, "gone.txt"))
	mustOK(t, st, code, "", d)
	patch := d.Str("patch")
	if !strings.Contains(patch, "-删掉了") || removedLines(patch) != 2 {
		t.Fatalf("删除该显示成整份内容被减掉：\n%s", patch)
	}
}

func kindOf(t *testing.T, filesJSON, rel string) string {
	t.Helper()
	arr := jsonx.ParseArray(filesJSON)
	if arr == nil {
		t.Fatalf("清单解析不出来：%q", filesJSON)
	}
	for i := 0; i < arr.Size(); i++ {
		if o := arr.Obj(i); o.Str("path") == rel {
			return o.Str("kind")
		}
	}
	t.Fatalf("清单里没有 %s：%s", rel, filesJSON)
	return ""
}

// TestFileDiffRejectsForeignMessage messageId 是客户端递来的字符串：只认它就能读到别的会话
// 那一轮的内容。这里把消息自带的 session_id 与参数比对，两者不一致一律按「看不了」处理。
func TestFileDiffRejectsForeignMessage(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	fh := NewFileHandler(h)
	finish := h.captureWorkspaceBefore("w1", "s1")
	mkFile(t, work, "c.txt", "1\n")
	finish()
	msg := assistantMsg(t, h.conversations, "s1")

	st, code, _, _ := callGET(t, fh.workspaceFileDiff, diffQuery("别的会话", msg.ID, "c.txt"))
	if st == 200 || code != "NOT_FOUND" {
		t.Fatalf("消息不属于这个会话时必须拒掉，实际 %d %s", st, code)
	}
	// 不存在的 messageId 同样拒：绝不回一份「看起来是空的 diff」，那与「这个文件没改」同形。
	st2, code2, _, d2 := callGET(t, fh.workspaceFileDiff, diffQuery("s1", "没有这条消息", "c.txt"))
	if st2 == 200 || code2 != "NOT_FOUND" {
		t.Fatalf("查不到快照不该回空 diff，实际 %d %s %s", st2, code2, d2.JSON())
	}
	// 同一会话、但那一轮压根没记快照（没拍成）：也走同一句话。
	st3, _, msg3, _ := callGET(t, fh.workspaceFileDiff, diffQuery("s1", msg.SessionID, "c.txt"))
	if st3 == 200 || !strings.Contains(msg3, "快照") {
		t.Fatalf("把 session id 当 message id 传，该按「没记下来」拒：\n%d %s", st3, msg3)
	}
}

// TestFileDiffPathStaysInsideSandbox 路径先过工具层沙箱再进 git：逃出工作区的一律 400，
// 而且 400 发生在拍快照 / 起 git 之前。以 - 开头那一条由下一层（filesnap.Patch）挡，
// 本用例只钉住「它不会伪装成一份正常的空 diff」。
func TestFileDiffPathStaysInsideSandbox(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	fh := NewFileHandler(h)
	// 三种写法都是「跳出工作区」：相对 ..、URL 编码的 ../、以及直接给一个工作区之外的绝对路径。
	// 绝对路径按本机口径现算，不写死 /etc/passwd —— 在 Windows 上那是个**相对**路径，
	// 会被解析进工作区内，钉它等于钉错东西。
	outside := url.QueryEscape(filepath.Join(work, "..", "outside.txt"))
	for _, bad := range []string{"../outside.txt", "..%2Foutside.txt", outside} {
		st, code, _, _ := callGET(t, fh.workspaceFileDiff, "?sessionId=s1&path="+bad)
		if st != 400 || code != "BAD_REQUEST" {
			t.Fatalf("路径 %q 该被沙箱挡在 400，实际 %d %s", bad, st, code)
		}
	}
	// 缺 path / 缺 sessionId：同为 400，且都不该走到 git。
	if st, _, msg, _ := callGET(t, fh.workspaceFileDiff, "?sessionId=s1"); st != 400 {
		t.Fatalf("缺 path 该 400，实际 %d %s", st, msg)
	}
	if st, _, msg, _ := callGET(t, fh.workspaceFileDiff, "?path=a.txt"); st != 400 {
		t.Fatalf("缺 sessionId 该 400（否则不知道该比哪一轮），实际 %d %s", st, msg)
	}
	// 以 - 开头的路径能被沙箱正常解析（它确实在工作区内），挡它的是下一层的 Patch：
	// 那里绝不让这个字符串落到 git 的参数位上。在飞一格就够——它证明 handler 没有
	// 把「git 拒收」当成「这个文件那一轮没改」回一个 200 空 patch。
	finish := h.captureWorkspaceBefore("w1", "s1")
	mkFile(t, work, "e.txt", "1\n")
	st, _, _, d := callGET(t, fh.workspaceFileDiff, "?sessionId=s1&path=-p")
	if st == 200 {
		t.Fatalf("-p 这类路径不该回 200：%s", d.JSON())
	}
	finish()
}

// TestFileDiffWithoutGitSaysSo 本机没 git：给一句「量不出逐行差异」而不是空 diff。
// 空 diff 会被前端画成「这个文件那一轮没改」，而芯片上明明挂着它。
func TestFileDiffWithoutGitSaysSo(t *testing.T) {
	h, work := newSnapTestHandler(t)
	t.Setenv("MOWEN_GIT_BIN", "off")
	h.fileSnap = filesnap.New(t.TempDir())
	if h.fileSnap.Available() {
		t.Fatal("MOWEN_GIT_BIN=off 下不该可用")
	}
	mkFile(t, work, "x.txt", "x\n")
	st, code, msg, _ := callGET(t, NewFileHandler(h).workspaceFileDiff, diffQuery("s1", "m1", "x.txt"))
	if st == 200 || !strings.Contains(msg, "git") {
		t.Fatalf("无 git 该说清是 git 的问题，实际 %d %s %s", st, code, msg)
	}
}

// TestFileDiffMissingTreePairIsNotSilent 影子库里没有那两张 tree（快照目录换过 / 被清过）：
// 报错转 404 并带上「读不出来」，而不是回一个空 patch 装作「这文件没改」。
func TestFileDiffMissingTreePairIsNotSilent(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	finish := h.captureWorkspaceBefore("w1", "s1")
	mkFile(t, work, "d.txt", "1\n")
	finish()
	msg := assistantMsg(t, h.conversations, "s1")
	sid, from, to, ok := h.conversations.MessageSnap(msg.ID)
	if !ok || sid != "s1" || from == "" || to == "" {
		t.Fatalf("本轮该记下成对快照：%q %q %q %v", sid, from, to, ok)
	}
	// 换一台影子库：tree 哈希还在消息里，对象却查不到了。
	h.fileSnap = filesnap.New(t.TempDir())
	st, code, patchMsg, d := callGET(t, NewFileHandler(h).workspaceFileDiff, diffQuery("s1", msg.ID, "d.txt"))
	if st == 200 || code != "NOT_FOUND" {
		t.Fatalf("读不到 tree 该 404，实际 %d %s %s", st, code, patchMsg)
	}
	if d.Str("patch") != "" {
		t.Fatal("失败响应不该带 patch 字段")
	}
}

// TestFileDiffNeverBlocksOnCapture 静态围栏：这一条是**点击**触发的同步请求，
// 所以它绝不能去抢那把全树锁 —— 撞上一轮收尾的 60 秒 git add 时，用户看到的就是「点了没反应」。
// 在飞那一条必须走 TryCapture，且撞锁时回成对缓存里的 tree。
func TestFileDiffNeverBlocksOnCapture(t *testing.T) {
	src := readSelf(t, "workspace_file_diff_handler.go")
	body := testFuncBody(t, src, "func (h *FileHandler) roundTrees(")
	if !strings.Contains(body, "TryCapture(") {
		t.Fatal("roundTrees 用了会排队的 Capture：一次点击可能等一整轮全树 git add")
	}
	if strings.Contains(body, "fileSnap.Capture(") {
		t.Fatal("roundTrees 里出现了排队版 Capture")
	}
	for _, want := range []string{"filesnap.ErrBusy", "lastMeasure()", "live.fromTree"} {
		if !strings.Contains(body, want) {
			t.Fatalf("roundTrees 少了 %s：撞锁时 diff 的终点与芯片数字会来自不同次测量", want)
		}
	}
}
