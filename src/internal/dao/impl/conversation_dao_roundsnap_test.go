package impl

// 任务级回退的取数格：ListRoundSnaps 只把「真有基准快照」的轮次交给回退层。
//
// 承重判据是「snap_from 为空的轮次必须整条消失」：那种轮次是快照失败留下的（本机没 git、
// 开工前快照超时），清单照样写在 files_json 上。若它混进候选集，调用方会拿它当基准去
// filesnap.PlanRestore —— 传空 tree 要么报错、要么（更糟）被当成「基准里什么都没有」，
// 把用户本来就有的文件全删了。所以这一格要打在「有清单、无快照」那条上，不是只测有快照时读得出。

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// seedRound 复刻生产那一轮的写法：追加 assistant 行 → 把清单与两张 tree 挂到最后一条。
func seedRound(t *testing.T, conv *ConversationDao, sid, taskID, filesJSON, from, to string) {
	t.Helper()
	conv.AppendMessage(&services.MessageRow{
		SessionID: sid, TaskID: taskID, Role: "assistant", Content: "回复", Files: filesJSON,
	})
	if !conv.UpdateLastAssistantRound(sid, filesJSON, from, to) {
		t.Fatalf("UpdateLastAssistantRound 没更新到行（sid=%s）", sid)
	}
}

func TestListRoundSnapsSkipsRoundsWithoutBaseline(t *testing.T) {
	ds := newConvTestStore(t) // 已含 w-test / s-test(active)
	conv := NewConversationDao(ds)

	seedSession(t, ds, "s-other", "w-test", "active")

	// 三轮里有两轮不该出现：快照失败的（from 空）、别的会话的。
	seedRound(t, conv, "s-test", "t1", `[{"path":"a.go"}]`, "", "to1")
	seedRound(t, conv, "s-test", "t2", `[{"path":"b.go"}]`, "from2", "to2")
	seedRound(t, conv, "s-test", "t3", `[{"path":"c.go"}]`, "from3", "to3")
	seedRound(t, conv, "s-other", "t9", `[{"path":"z.go"}]`, "from9", "to9")

	got := conv.ListRoundSnaps("s-test")
	if len(got) != 2 {
		t.Fatalf("应只拿到本会话那两轮，实际=%d %+v", len(got), got)
	}
	if got[0].TaskID != "t2" || got[1].TaskID != "t3" {
		t.Fatalf("顺序必须按 seq 升序（回退基准取的是链里最早那轮）：%s,%s", got[0].TaskID, got[1].TaskID)
	}
	if got[0].SnapFrom != "from2" || got[0].FilesJSON != `[{"path":"b.go"}]` {
		t.Fatalf("基准或清单没带回来：%+v", got[0])
	}
	if got[0].MessageID == "" || got[0].Seq == 0 {
		t.Fatalf("消息 id 与 seq 是回退弹窗定位那一轮用的，不能为空：%+v", got[0])
	}
	if n := len(conv.ListRoundSnaps("")); n != 0 {
		t.Fatalf("空会话 id 必须直接给空，不能全表扫，实际=%d", n)
	}
	if n := len(conv.ListRoundSnaps("s-nope")); n != 0 {
		t.Fatalf("不存在的会话要给空切片，实际=%d", n)
	}
}
