package impl

// 功能⑥（会话生命周期）的「写库必须出声」围栏。
//
// 钉的是 TaskStore 这条队列真相源的失败可见性：tasks 表是调度器的单一事实来源，
// 一次被吞掉的写失败会一路走成用户可见的行为 —— 终态没落库的任务以 running 留在表里，
// 下次启动被 ResumeAll 当「被打断的任务」重放，用户看到同一句话又跑一遍；
// PendingCount 静默返回 0 更当场关掉 Submit 的排队上限。
//
// 只钉源码形状而不写行为用例的原因：要复现「Exec 返回错误」得让 SQLite 在持锁的
// 单连接上恰好失败，那种夹具本身就是不确定源。形状判据 + 下面的算子清单能挡住
// 「重构时顺手把错误又丢回下划线」。

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// silentTaskExec 「Exec 的返回值被下划线丢弃」的裸调形状（行首缩进后直接 `_ = d.ds.Exec(`）。
// 守卫写法（`if err := d.ds.Exec(`）不吃进：那正是整改后的形状。
var silentTaskExec = regexp.MustCompile(`(?m)^[ \t]*_ = d\.ds\.Exec\(`)

// taskStoreOps 必须走 d.write 收口的写操作（逐一点名，防止整段删除后围栏空转）。
var taskStoreOps = []string{
	`d.write("setStatus:"`,
	`d.write("MarkUserPersisted"`,
	`d.write("CancelPending"`,
	`d.write("MarkStoppedBySession"`,
	`d.write("MarkStoppedByID"`,
	`d.write("MarkFailed"`,
	`d.write("DeleteBySession"`,
	`d.write("DeleteByWorker"`,
	`d.write("ResetRunningToPending"`,
}

// stripLineComments 剥掉 // 行注释（整行与行尾两种）。
//
// 必须剥：本文件的整改注释里就要提到被禁的形状（「旧实现一律 _ = d.ds.Exec」），
// 不剥的话写清楚为什么这么改的那句话自己就能把围栏打红。
func stripLineComments(src string) string {
	var keep []string
	for _, ln := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		if i := strings.Index(ln, "//"); i >= 0 {
			ln = ln[:i]
		}
		keep = append(keep, ln)
	}
	return strings.Join(keep, "\n")
}

func TestTaskStoreNoSilentExecDiscard(t *testing.T) {
	raw, err := os.ReadFile("task_store.go")
	if err != nil {
		t.Fatal(err)
	}
	code := stripLineComments(string(raw))
	// 空集真闸门：扫描确实落在真代码上（整改后仍应有大量 d.ds.Exec 调用点）。
	if n := strings.Count(code, "d.ds.Exec("); n < 12 {
		t.Fatalf("task_store.go 里只认出 %d 处 d.ds.Exec( 调用，定位方式可能已失效", n)
	}
	if m := silentTaskExec.FindAllString(code, -1); len(m) > 0 {
		t.Fatalf("task_store.go 存在 %d 处丢弃 Exec 错误的裸调（失败与无操作不可分）：%s",
			len(m), strings.Join(m, "\n"))
	}
	for _, op := range taskStoreOps {
		if !strings.Contains(code, op) {
			t.Fatalf("写操作 %s 不再经 d.write 收口：它的失败会重新变成静默", op)
		}
	}
	if !strings.Contains(code, `taskLog.Error("任务写库失败 op="`) {
		t.Fatal("d.write 不再把 Exec 的错误写进日志：收口只剩形式")
	}
}

func TestSilentTaskExecDetectorWorks(t *testing.T) {
	positive := "\t\t_ = d.ds.Exec(func(db *sql.DB) error {\n"
	if got := silentTaskExec.FindAllString(positive, -1); len(got) != 1 {
		t.Fatalf("阳性对照失败：已知裸调认出 %d 处，期望 1", len(got))
	}
	guarded := "\tif err := d.ds.Exec(func(db *sql.DB) error {\n\t\treturn nil\n\t}); err != nil {\n\t\ttaskLog.Error(\"x\")\n\t}\n"
	if got := silentTaskExec.FindAllString(guarded, -1); len(got) != 0 {
		t.Fatalf("阴性对照失败：守卫写法被吃进 %d 处", len(got))
	}
	// 注释里的同形引用必须在剥离后消失，否则围栏会被解释性注释撑成假红。
	commented := "// 旧实现一律 _ = d.ds.Exec(func(db *sql.DB) error {\n"
	if got := silentTaskExec.FindAllString(stripLineComments(commented), -1); len(got) != 0 {
		t.Fatalf("注释剥离失败：剥后仍认出 %d 处", len(got))
	}
}
