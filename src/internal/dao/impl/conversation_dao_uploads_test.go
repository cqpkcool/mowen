package impl

// 清空会话时，会话关联的磁盘附件（数据根 uploads/ 下）必须跟着删，否则那个目录只增不减，
// 堆出一批指向已删会话的孤儿文件。这条链路拆成两层测：
//   1) uploadNamesFromAttachmentJSON —— 从 attachments_json 里把 /uploads/<name> 抽出来，
//      并拒绝 / \ : .. 与一切非 uploads 路径（清场不能越权删 uploads 之外）。
//   2) SessionUploadFiles —— 真库里按会话扫 messages / tasks 的 attachments_json，去重回文件名。
// 物理删除在 worker_query_handler.deleteUploadFiles，路径兜底与这里同源，由 handler 测试覆盖。

import (
	"database/sql"
	"sort"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

func sortedStrings(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func TestUploadNamesFromAttachmentJSON(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"空", "", nil},
		{"非数组", `{"url":"/uploads/up_1.pdf"}`, nil},
		{"单文件", `[{"url":"/uploads/up_1.pdf"}]`, []string{"up_1.pdf"}},
		{"多文件去重", `[{"url":"/uploads/up_1.pdf"},{"url":"/uploads/up_1.pdf"},{"url":"/uploads/up_2.pdf"}]`, []string{"up_1.pdf", "up_2.pdf"}},
		{"图片附件也是上传文件，一并抽", `[{"url":"/uploads/up_x.png","kind":"image"}]`, []string{"up_x.png"}},
		{"非 uploads 路径略过", `[{"url":"/files/raw?path=a/b.pdf"}]`, nil},
		{"外链略过", `[{"url":"https://example.com/a.pdf"}]`, nil},
		{"内联 data: 略过", `[{"url":"data:application/pdf;base64,AAAA"}]`, nil},
		{"目录穿越拒绝", `[{"url":"/uploads/../../secret.pdf"}]`, nil},
		{"带子目录拒绝", `[{"url":"/uploads/sub/up_1.pdf"}]`, nil},
		{"带查询参数仍抽出文件名", `[{"url":"/uploads/up_1.pdf?x=1"}]`, []string{"up_1.pdf"}},
		{"混合：抽到的与略过的各半", `[{"url":"/uploads/up_ok.pdf"},{"url":"/files/up_no.pdf"},{"url":"https://x/y.pdf"}]`, []string{"up_ok.pdf"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := uploadNamesFromAttachmentJSON(c.raw)
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if sortedStrings(got) == nil && c.want == nil {
				return
			}
			if gotStr := sortedStrings(got); sortedStrings(c.want) != nil && gotStr != nil {
				// 仅当两侧都非空才逐元素比，避免 nil 与空切片歧义
			}
			if len(got) != len(c.want) {
				t.Fatalf("%s: 抽到 %d 个，期望 %d 个：%v", c.name, len(got), len(c.want), got)
			}
			gs := sortedStrings(got)
			ws := sortedStrings(c.want)
			for i := range ws {
				if gs[i] != ws[i] {
					t.Fatalf("%s: 第 %d 个不符，期望 %q 实际 %q", c.name, i, ws[i], gs[i])
				}
			}
		})
	}
}

func TestConversationDao_SessionUploadFiles(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"
	const other = "s-other"

	conv.AppendMessage(&services.MessageRow{
		SessionID: sid, Role: "user", Content: "转一下",
		Attachments: `[{"url":"/uploads/up_a.pdf","name":"a.pdf"},{"url":"/uploads/up_a.pdf","name":"a.pdf"},{"url":"/files/up_b.pdf"}]`,
	})
	conv.AppendMessage(&services.MessageRow{
		SessionID: sid, Role: "assistant", Content: "好的",
		Attachments: `[{"url":"/uploads/up_c.pdf","name":"c.pdf"}]`,
	})
	// 另一个会话的附件不能被带进来（需要先播种它的会话父行，否则 AppendMessage 会被跳过）
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec(
			"INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)",
			other, "w-test", "t2", "agent", "active", 0, 1, 1)
		return err
	}); e != nil {
		t.Fatalf("播种 other 会话父行失败: %v", e)
	}
	conv.AppendMessage(&services.MessageRow{
		SessionID: other, Role: "user", Content: "别的",
		Attachments: `[{"url":"/uploads/up_other.pdf"}]`,
	})
	// 没有附件的行不影响
	conv.AppendMessage(&services.MessageRow{SessionID: sid, Role: "user", Content: "纯文本"})

	got := conv.SessionUploadFiles(sid)
	gs := sortedStrings(got)
	want := []string{"up_a.pdf", "up_c.pdf"}
	ws := sortedStrings(want)
	if len(gs) != len(ws) {
		t.Fatalf("SessionUploadFiles 抽到 %v，期望 %v", gs, ws)
	}
	for i := range ws {
		if gs[i] != ws[i] {
			t.Fatalf("文件名不符：期望 %q 实际 %q", ws[i], gs[i])
		}
	}
	// 另一个会话必须零命中
	if gotOther := conv.SessionUploadFiles(other); len(gotOther) != 1 || gotOther[0] != "up_other.pdf" {
		t.Fatalf("其他会话应只抽到 up_other.pdf，实际 %v", gotOther)
	}
}

func TestTaskStore_SessionUploadFiles(t *testing.T) {
	_, ts := newTaskStoreForTest(t)
	const wid = "w1"
	const sid = "s1"
	const other = "s-other"

	ts.Insert(wid, sid, "读 PDF", "[]", `[{"url":"/uploads/up_task1.pdf","name":"1.pdf"},{"url":"/uploads/up_task1.pdf"}]`, "agent")
	ts.Insert(wid, sid, "再读一份", "[]", `[{"url":"/uploads/up_task2.pdf","name":"2.pdf"}]`, "agent")
	// 别的会话的附件不能进来
	ts.Insert(wid, other, "别的会话", "[]", `[{"url":"/uploads/up_taskX.pdf"}]`, "agent")

	got := ts.SessionUploadFiles(wid, sid)
	gs := sortedStrings(got)
	want := []string{"up_task1.pdf", "up_task2.pdf"}
	if len(gs) != len(want) {
		t.Fatalf("TaskStore.SessionUploadFiles 抽到 %v，期望 %v", gs, want)
	}
	for i := range want {
		if gs[i] != want[i] {
			t.Fatalf("文件名不符：期望 %q 实际 %q", want[i], gs[i])
		}
	}
}

// TestConversationDao_UploadFilesByTask 锁住「删除单条任务时按 task_id 收集消息侧上传文件」：
// 同 task 的多条消息要去重，不同 task 的附件必须隔离，非 uploads 路径仍被 uploadNamesFromAttachmentJSON 过滤掉。
func TestConversationDao_UploadFilesByTask(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-task"
	const taskID = "task-1"
	const otherTask = "task-2"

	// AppendMessage 需要会话父行存在，否则会被跳过（errSkipNoParent）。
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec(
			"INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)",
			sid, "w-test", "t", "agent", "active", 0, 1, 1)
		return err
	}); e != nil {
		t.Fatalf("播种会话父行失败: %v", e)
	}

	conv.AppendMessage(&services.MessageRow{
		SessionID: sid, TaskID: taskID, Role: "user", Content: "带附件",
		Attachments: `[{"url":"/uploads/up_msg1.pdf","name":"1.pdf"},{"url":"/uploads/up_msg1.pdf"},{"url":"/files/up_no.pdf"}]`,
	})
	conv.AppendMessage(&services.MessageRow{
		SessionID: sid, TaskID: taskID, Role: "assistant", Content: "工具落盘",
		Attachments: `[{"url":"/uploads/up_msg2.pdf","name":"2.pdf"}]`,
	})
	// 另一条任务（同一会话）的附件不能带进来
	conv.AppendMessage(&services.MessageRow{
		SessionID: sid, TaskID: otherTask, Role: "user", Content: "别的任务",
		Attachments: `[{"url":"/uploads/up_msgX.pdf"}]`,
	})
	// 无附件的行不影响
	conv.AppendMessage(&services.MessageRow{SessionID: sid, TaskID: taskID, Role: "user", Content: "纯文本"})

	got := conv.UploadFilesByTask(taskID)
	gs := sortedStrings(got)
	want := []string{"up_msg1.pdf", "up_msg2.pdf"}
	if len(gs) != len(want) {
		t.Fatalf("UploadFilesByTask 抽到 %v，期望 %v", gs, want)
	}
	for i := range want {
		if gs[i] != want[i] {
			t.Fatalf("文件名不符：期望 %q 实际 %q", want[i], gs[i])
		}
	}
	// 另一条任务只命中自己的附件
	if gotOther := conv.UploadFilesByTask(otherTask); len(gotOther) != 1 || gotOther[0] != "up_msgX.pdf" {
		t.Fatalf("otherTask 应只抽到 up_msgX.pdf，实际 %v", gotOther)
	}
}

// TestTaskStore_UploadFiles 锁住「删除单条任务时按任务 id 收集任务行自身 attachments_json 里的上传文件」：
// 任务行自带附件引用的物理文件必须跟着删；其它任务行的附件不得混入。
func TestTaskStore_UploadFiles(t *testing.T) {
	_, ts := newTaskStoreForTest(t)
	const wid = "w1"
	const sid = "s1"

	taskID := ts.Insert(wid, sid, "读 PDF", "[]",
		`[{"url":"/uploads/up_row1.pdf","name":"1.pdf"},{"url":"/uploads/up_row1.pdf"},{"url":"/uploads/up_row2.pdf","name":"2.pdf"},{"url":"/files/up_no.pdf"}]`, "agent")
	// 另一条任务（同会话）的附件不能带进来
	ts.Insert(wid, sid, "别的任务", "[]", `[{"url":"/uploads/up_rowX.pdf"}]`, "agent")

	got := ts.UploadFiles(taskID)
	gs := sortedStrings(got)
	want := []string{"up_row1.pdf", "up_row2.pdf"}
	if len(gs) != len(want) {
		t.Fatalf("TaskStore.UploadFiles 抽到 %v，期望 %v", gs, want)
	}
	for i := range want {
		if gs[i] != want[i] {
			t.Fatalf("文件名不符：期望 %q 实际 %q", want[i], gs[i])
		}
	}
}
