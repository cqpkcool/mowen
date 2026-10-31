package handler

// 功能⑥（会话生命周期）的「清理与判据必须出声 / 判不掉就不删」围栏。
//
// 钉的是删除路径上的两类静默：
//   - ①「失败与无匹配行」写成一个条件（`; derr == nil && n > 0`）—— 级联删除失败时零日志，
//     任务行已消失而 agentloop run 留在库里指向不存在的 task_id；
//   - ②「读不出来」被当成「读到了空」——sessionTaskRows 的 hasOutput 读失败时必须表现为缺键，
//     下发 false 等于把整会话历史交给一次读失败（前端按 false 挑「空壳任务」并级联删消息）。
//
// 只钉源码形状：真去构造「SQLite 在一次读里恰好失败」的夹具会引入不确定的红。

import (
	"regexp"
	"strings"
	"testing"
)

// conflatedDeleteErr 「删失败」与「没得删」共用一个条件的形状。
//
// 只认删除/保护性读用的变量名（derr/rerr），不认泛用的 err：像
// `FindByTask(t.ID); err == nil && x != nil` 那种「可选字段没有就不显示」的写法，
// 判成破坏性形状会把一条正常写法钉红，围栏第二天就被删。
var conflatedDeleteErr = regexp.MustCompile(`; (derr|rerr) == nil && `)

func TestSessionDeletePathsDoNotConflateErrorWithEmpty(t *testing.T) {
	for _, name := range []string{"worker_query_tasks.go", "worker_query_handler.go"} {
		code := withoutComments(strings.ReplaceAll(readSelf(t, name), "\r\n", "\n"))
		if m := conflatedDeleteErr.FindAllString(code, -1); len(m) > 0 {
			t.Fatalf("%s 有 %d 处把错误和「结果为空」写进同一个条件（%s）：删除失败会零日志，"+
				"保护性判据读失败会直接放行删除", name, len(m), strings.Join(m, " / "))
		}
	}
}

// TestSessionTaskRowsOmitHasOutputWhenUnread hasOutput 的「读不出来」必须表现为**缺键**。
//
// 前端 deleteNonRunningSessionTasks 按 `t.hasOutput === false` 挑「空壳任务」删除，并连带级联删
// messages/chat_events；下发 false 等于把整会话历史交给一次读失败，缺键才是它约定的保守口径。
func TestSessionTaskRowsOmitHasOutputWhenUnread(t *testing.T) {
	body := withoutComments(topLevelFuncs(t, readSelf(t, "worker_query_tasks.go"))["sessionTaskRows"])
	if body == "" {
		t.Fatal("没定位到 sessionTaskRows 的函数体：本围栏需要更新")
	}
	put := strings.Index(body, `obj.Put("hasOutput"`)
	guard := strings.Index(body, "if withOutput != nil {")
	if put < 0 {
		t.Fatal("sessionTaskRows 不再下发 hasOutput：前端的空壳任务判据失去出处")
	}
	if guard < 0 || guard > put {
		t.Fatalf("hasOutput 的下发没有被「withOutput != nil」守住（guard=%d put=%d）："+
			"读失败会退化成「所有任务都无产出」，前端据此删掉真实历史", guard, put)
	}
}

func TestConflatedDeleteErrDetectorWorks(t *testing.T) {
	positive := "\t\tif n, derr := h.owner.loopEngine.DeleteRunsByTaskID(taskId); derr == nil && n > 0 {\n"
	if got := conflatedDeleteErr.FindAllString(positive, -1); len(got) != 1 {
		t.Fatalf("阳性对照失败：已知混写认出 %d 处，期望 1", len(got))
	}
	negative := "\t\tif n, derr := h.owner.loopEngine.DeleteRunsByTaskID(taskId); derr != nil {\n\t\t\tlog.Error(\"x\")\n\t\t} else if n > 0 {\n\t\t\tlog.Info(\"y\")\n\t\t}\n"
	if got := conflatedDeleteErr.FindAllString(negative, -1); len(got) != 0 {
		t.Fatalf("阴性对照失败：分叉写法被吃进 %d 处", len(got))
	}
	commented := "// 原先写成 `; derr == nil && n > 0` 是把失败当成没得删\n"
	if got := conflatedDeleteErr.FindAllString(withoutComments(commented), -1); len(got) != 0 {
		t.Fatalf("注释剥离失败：剥后仍认出 %d 处", len(got))
	}
}
