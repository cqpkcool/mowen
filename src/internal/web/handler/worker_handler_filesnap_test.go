package handler

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 聊天钩子的进程内端到端：一轮对话开始时/结束时各拍一张影子快照，中间写下的文件要变成
// messages.files_json。filesnap 自己的单测证明不了「钩子真的接上了」，这一层才是芯片能不能出现的唯一决定点。

// stubWorkerDao 只覆盖 FindByID，其余方法借接口内嵌（本用例只会用到这一个）。
type stubWorkerDao struct {
	daosvc.IWorkersDao
	worker *daosvc.Worker
}

func (s *stubWorkerDao) FindByID(string) (*daosvc.Worker, error) { return s.worker, nil }

// newSnapTestHandler 装配一个只填了本用例所需字段的 handler（同包，可直接构造结构体）。
func newSnapTestHandler(t *testing.T) (*WorkerHandler, string) {
	t.Helper()
	root := t.TempDir()
	ds, err := impl.NewDataStore(filepath.Join(root, "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if e := ds.Exec(func(db *sql.DB) error {
		if _, err := db.Exec("INSERT INTO workers(id,name,created_at,updated_at) VALUES('w1','测试员',1,1)"); err != nil {
			return err
		}
		_, err := db.Exec("INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) " +
			"VALUES('s1','w1','t','agent','active',0,1,1)")
		return err
	}); e != nil {
		t.Fatal(e)
	}
	conv := impl.NewConversationDao(ds)
	conv.AppendMessage(&daosvc.MessageRow{SessionID: "s1", Role: "user", Content: "改点东西"})
	conv.AppendMessage(&daosvc.MessageRow{SessionID: "s1", Role: "assistant", Content: "改好了"})
	h := &WorkerHandler{
		config:        config.NewAiManagementConfig(root),
		conversations: conv,
		fileSnap:      filesnap.New(root),
		workers:       &stubWorkerDao{worker: &daosvc.Worker{ID: "w1", Name: "测试员", WorkingDir: work}},
	}
	return h, work
}

func lastAssistantFiles(t *testing.T, conv daosvc.IConversationDao) string {
	t.Helper()
	rows, err := conv.ListHistory("s1", 10, 0)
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
		t.Fatal("应查到 assistant 消息")
	}
	return last.Files
}

func TestCaptureWorkspaceBeforeRecordsNetChanges(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	// 轮次开始前就存在的文件：不该出现在清单里。
	if err := os.WriteFile(filepath.Join(work, "old.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	finish := h.captureWorkspaceBefore("w1", "s1")
	if err := os.WriteFile(filepath.Join(work, "新文件.md"), []byte("1\n2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	finish()

	raw := lastAssistantFiles(t, h.conversations)
	if raw == "" || raw == "[]" {
		t.Fatalf("本轮写了文件却没记下改动清单：files=%q", raw)
	}
	arr := jsonx.ParseArray(raw)
	if arr.Size() != 1 {
		t.Fatalf("清单应恰好 1 条（轮前的 old.txt 不算）：%s", raw)
	}
	o := arr.Obj(0)
	if o.Str("path") != "新文件.md" {
		t.Fatalf("路径不对：%s", raw)
	}
	if o.Int("additions") != 2 || o.Str("kind") != filesnap.KindAdded {
		t.Fatalf("净改动不对：%s", raw)
	}
	// 前端靠 binary 标记把行数显示成「-」，键名不能漂。
	if o.Has("binary") {
		t.Fatalf("非二进制文件不该带 binary 字段：%s", raw)
	}
}

func TestCaptureWorkspaceBeforeSilentWhenNothingChanged(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	finish := h.captureWorkspaceBefore("w1", "s1")
	finish()
	if got := lastAssistantFiles(t, h.conversations); got != "" && got != "[]" {
		t.Fatalf("一轮没动文件，不该写清单：%q", got)
	}
}

// TestCaptureWorkspaceBeforeDegradesQuietly 本机没有 git 时钩子必须整体静默：不 panic、不写库。
func TestCaptureWorkspaceBeforeDegradesQuietly(t *testing.T) {
	h, work := newSnapTestHandler(t)
	t.Setenv("MOWEN_GIT_BIN", "off")
	h.fileSnap = filesnap.New(t.TempDir())
	if h.fileSnap.Available() {
		t.Fatal("MOWEN_GIT_BIN=off 下不该可用")
	}
	finish := h.captureWorkspaceBefore("w1", "s1")
	if err := os.WriteFile(filepath.Join(work, "x.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	finish()
	if got := lastAssistantFiles(t, h.conversations); got != "" && got != "[]" {
		t.Fatalf("无 git 时不该写清单：%q", got)
	}
}

// TestCaptureWorkspaceBeforeNoWorkerIsQuiet worker 行查不到 → 工作目录无从确定，
// 静默而不是猜一个（猜错会把别的工作区的改动算到这一轮头上）。
//
// 刻意与上面那条分开：t.Setenv 在同名测试内会一直生效，合在一起写第二半会被跳过。
func TestCaptureWorkspaceBeforeNoWorkerIsQuiet(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	h.workers = &stubWorkerDao{}
	h.captureWorkspaceBefore("w-missing", "s1")()
	if got := lastAssistantFiles(t, h.conversations); got != "" && got != "[]" {
		t.Fatalf("worker 取不到时不该写清单：%q", got)
	}
}

// TestCaptureWorkspaceBeforeCreatesMissingWorkdir 钉住「工作目录还不存在的第一轮也有芯片」。
//
// 新建 worker 的第一轮往往就是「把项目建出来」那一轮，正是最需要改动芯片的时刻。这一格能成立
// 靠的是 common.ResolveWorkingDir 里的 MkdirAll（目录不存在 ⇒ 开始快照必失败 ⇒ 整轮不统计）。
// 那条 MkdirAll 一旦被删，本用例即红——它不在本包内，所以只能从钩子这边钉。
func TestCaptureWorkspaceBeforeCreatesMissingWorkdir(t *testing.T) {
	h, work := newSnapTestHandler(t)
	if !h.fileSnap.Available() {
		t.Skip("本机无 git")
	}
	fresh := filepath.Join(work, "sub", "还没建的目录")
	h.workers = &stubWorkerDao{worker: &daosvc.Worker{ID: "w1", Name: "测试员", WorkingDir: fresh}}
	finish := h.captureWorkspaceBefore("w1", "s1")
	if err := os.WriteFile(filepath.Join(fresh, "init.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	finish()

	raw := lastAssistantFiles(t, h.conversations)
	arr := jsonx.ParseArray(raw)
	if arr == nil || arr.Size() != 1 || arr.Obj(0).Str("path") != "init.go" {
		t.Fatalf("工作目录是本轮新建的，改动清单照样该记到：%q", raw)
	}
}

// TestRunChatDefersSnapshotFinish 静态围栏：RunChat 必须用 defer 收尾快照。
// 改成「return 前手动调用」就编译得过去，但 aborted / 报错的早退路径会漏记——
// 那一轮写下的文件是真改了，漏报比不报更糟。
func TestRunChatDefersSnapshotFinish(t *testing.T) {
	b, err := os.ReadFile("worker_handler.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "defer h.captureWorkspaceBefore(") {
		t.Fatal("RunChat 没有 defer 收尾快照：早退路径会漏记工作区改动")
	}
}
