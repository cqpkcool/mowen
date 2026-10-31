package impl

// tasks 表新增 attachments_json 的 round-trip 判据（v26）。
//
// 为什么这条必须有：附件在**任务行**里存着，而请求是 claim 之后由这一行重建的
// （web/handler.RequestFromTask）。SELECT 漏一列不会报错，只会让 row.AttachmentsJS 恒为空串——
// 于是「用户传了 PDF、模型说读不到」在编译、在单测、在日志里全是绿的。
// 这一条走真库：写进去 → 换一次连接读回来 → 逐字节对比。

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

func newTaskStoreForTest(t *testing.T) (*DataStore, *TaskStore) {
	t.Helper()
	ds, err := NewDataStore(t.TempDir() + "/tasks_attachments.db")
	if err != nil {
		t.Fatalf("NewDataStore 失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	return ds, NewTaskStore(ds)
}

// TestTaskAttachmentsRoundTrip 写入的附件必须能原样读回，且不影响图片那一列。
func TestTaskAttachmentsRoundTrip(t *testing.T) {
	_, ts := newTaskStoreForTest(t)
	atts := `[{"url":"/uploads/up_1.pdf","name":"宋哈娜.pdf","kind":"file","content":"## 第 1 页\n\n高级前端工程师"}]`
	imgs := `[{"url":"/uploads/up_2.png","name":"a.png","mime":"image/png"}]`

	id := ts.Insert("w1", "s1", "读一下这份简历", imgs, atts, "agent")
	if id == "" {
		t.Fatal("Insert 返回空 id")
	}
	row := ts.ClaimOldest("w1", "s1")
	if row == nil {
		t.Fatal("ClaimOldest 读不到刚插入的任务")
	}
	if row.AttachmentsJS != atts {
		t.Fatalf("attachments_json 没读回来：\n  期望 %s\n  实际 %s\n"+
			"（SELECT 漏列就是这种形状：不报错、恒空，附件在跑起来时凭空消失）", atts, row.AttachmentsJS)
	}
	if row.ImagesJS != imgs {
		t.Fatalf("图片列被附件挤掉了：期望 %s，实际 %s", imgs, row.ImagesJS)
	}

	// 空集必须落 "[]" 而不是空串：列上是 NOT NULL DEFAULT '[]'，下游按 JSON 数组解析，
	// 空串会解析出 nil，读的人得判两种「没有」。
	empty := ts.Insert("w1", "s1", "没有附件的一句", "", "", "agent")
	if empty == "" {
		t.Fatal("空附件那条 Insert 失败")
	}
	got := ts.ClaimOldest("w1", "s1")
	if got == nil || got.AttachmentsJS != "[]" {
		t.Fatalf("空附件应存 \"[]\"，实际 %q", func() string {
			if got == nil {
				return "<nil>"
			}
			return got.AttachmentsJS
		}())
	}
}

// TestTaskAttachmentsSurviveReopen 换一次连接（新进程的等价形状）读回来仍要一致。
// 只测同一次构造内的读写会漏掉「补列迁移没跑」这类只在重启后才暴露的形态。
func TestTaskAttachmentsSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/tasks_attachments_reopen.db"
	ds, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("NewDataStore 失败: %v", err)
	}
	atts := `[{"url":"/uploads/up_9.pdf","name":"x.pdf","kind":"file","content":"正文"}]`
	if id := NewTaskStore(ds).Insert("w1", "s1", "看附件", "[]", atts, "agent"); id == "" {
		t.Fatal("Insert 失败")
	}
	_ = ds.Close()

	ds2, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("重开失败: %v", err)
	}
	defer func() { _ = ds2.Close() }()
	row := NewTaskStore(ds2).ClaimOldest("w1", "s1")
	if row == nil || row.AttachmentsJS != atts {
		t.Fatalf("重开后附件丢了：%+v", row)
	}
	if row.Status != services.TaskRunning {
		t.Fatalf("claim 之后状态应为 running，实际 %s", row.Status)
	}
}
