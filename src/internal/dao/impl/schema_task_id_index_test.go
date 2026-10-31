package impl

// B1（第 5 轮）：按 task_id 查/删的那几条语句必须走索引，不许整表扫。
//
// 这两条索引服务的是「删除任务」那条链和轨迹面板：
//   - messages：DELETE ... WHERE task_id=? 与 UploadFilesByTask（删单条任务时收附件物理文件），
//     两条都不带 session_id，已有的 idx_messages_session_id_* 帮不上；
//   - agentloop_runs：ListByTaskID（轨迹面板逐任务取最近一次跑次）与 DeleteRunsByTaskID。
//
// 为什么判「查询计划」而不是判耗时：SQLite 只有单连接（SetMaxOpenConns(1)），一次整表扫把这条
// 连接占住，排在它后面的每一次写一起变慢 —— 坏在界面上是「点了删除任务卡一下」。
// 拿耗时当判据在一台忙起来的机器上会自己变红，也指不出根因；计划里的字样是现算的，直接点名那两条语句。
//
// 反向对照那一格是承重的：没有它，「计划串里出现了那个索引名」可能是空转的判据
// （读错列、空计划、语句拼错都能一路绿）。这里当场摘掉索引再装回来，
// 让同一份读取器读出 SCAN 与 SEARCH 两种结果，才算这条尺子真的在量东西。

import (
	"database/sql"
	"strings"
	"testing"
)

// planDetail 取一条语句的查询计划细节列。
//
// 按「最后一列」取而不是按列序硬编码：EXPLAIN QUERY PLAN 的列数在 SQLite 的不同版本里动过
// （多一个 notused 就会把 detail 读成整数，判据随即变成「永远读不到字样」那种静默失效）。
func planDetail(t *testing.T, ds *DataStore, query string) string {
	t.Helper()
	var out string
	e := ds.Exec(func(db *sql.DB) error {
		rows, err := db.Query("EXPLAIN QUERY PLAN " + query)
		if err != nil {
			return err
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			return err
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		var sb strings.Builder
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				return err
			}
			if s, ok := vals[len(vals)-1].(string); ok {
				sb.WriteString(s + "\n")
			}
		}
		out = sb.String()
		return rows.Err()
	})
	if e != nil {
		t.Fatalf("读查询计划失败（%s）：%v", query, e)
	}
	if out == "" {
		t.Fatalf("查询计划是空的（%s）：这条判据没在读任何东西", query)
	}
	return out
}

// execDDL 在本测试库上跑一句 DDL，失败即判红。
func execDDL(t *testing.T, ds *DataStore, stmt string) {
	t.Helper()
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec(stmt)
		return err
	}); e != nil {
		t.Fatalf("执行 %s 失败：%v", stmt, e)
	}
}

// taskIDStatements 是四条**照抄产品码**的语句形状（把 ? 换成字面量，计划一模一样）。
//
// 为什么照抄：这条判据的价值在于「产品里那条语句走索引」，自己另写一条就变成在测夹具。
var taskIDStatements = []struct {
	name  string
	query string
	index string
	table string
}{
	{"删单条任务时收附件文件名", "SELECT attachments_json FROM messages WHERE task_id='t-x'", "idx_messages_task_id", "messages"},
	{"删除任务：按 task_id 清消息", "DELETE FROM messages WHERE task_id='t-x'", "idx_messages_task_id", "messages"},
	{"轨迹面板：按 task_id 取最近跑次", "SELECT id FROM agentloop_runs WHERE task_id='t-x' ORDER BY started_at DESC", "idx_agentloop_runs_task_id", "agentloop_runs"},
	{"删除任务：按 task_id 清运行记录", "DELETE FROM agentloop_runs WHERE task_id='t-x'", "idx_agentloop_runs_task_id", "agentloop_runs"},
}

// TestTaskIDStatementsUseTheIndex 四条语句的计划里必须点名那两条索引，且必须是 SEARCH 而不是 SCAN。
//
// 字样取“INDEX <名字>”而不是“USING INDEX <名字>”：DELETE 那两条读出来是 USING COVERING INDEX
// （计划的输出列全在这条索引里），把 USING 写死就会漏掉这一族写法。
func TestTaskIDStatementsUseTheIndex(t *testing.T) {
	ds := newConvTestStore(t)
	if len(taskIDStatements) != 4 {
		t.Fatalf("靶子只剩 %d 条：这格的目标是「按 task_id 的那几条」整类，别把它缩回一条", len(taskIDStatements))
	}
	for _, c := range taskIDStatements {
		d := planDetail(t, ds, c.query)
		if !strings.Contains(d, "INDEX "+c.index) {
			t.Errorf("%s 没走 %s：\n%s", c.name, c.index, d)
			continue
		}
		if strings.Contains(d, "SCAN "+c.table) {
			t.Errorf("%s 的计划里同时出现 SCAN %s —— 那条索引没被用上：\n%s", c.name, c.table, d)
		}
	}
}

// TestIndexOfTaskIDIsWhatFlipsThePlan 反向对照：同一份读取器，摘掉索引必须读出整表扫，装回来必须读出走索引。
//
// 少了这一格，上面那条判据可能只是「串里恰好有那个字样」；这一格也顺带钉住
// 「声明==实态」在运行库上成立（新建库真建出了这两条索引，才摘得动）。
func TestIndexOfTaskIDIsWhatFlipsThePlan(t *testing.T) {
	ds := newConvTestStore(t)
	const q = "SELECT attachments_json FROM messages WHERE task_id='t-x'"
	if d := planDetail(t, ds, q); !strings.Contains(d, "USING INDEX idx_messages_task_id") {
		t.Fatalf("出厂形状就该走索引，先别急着做反向对照：\n%s", d)
	}
	execDDL(t, ds, "DROP INDEX idx_messages_task_id")
	// 无论中间判红与否都要装回来：留下的库形状会影响邻居（同一条语句在别的用例里就该走索引）。
	t.Cleanup(func() {
		execDDL(t, ds, "CREATE INDEX IF NOT EXISTS idx_messages_task_id ON messages(task_id)")
	})
	d := planDetail(t, ds, q)
	if strings.Contains(d, "idx_messages_task_id") {
		t.Errorf("索引已经 DROP 了，计划里还点名它：这条尺子在读假东西：\n%s", d)
	}
	if !strings.Contains(d, "SCAN messages") {
		t.Errorf("摘掉索引后计划没退回整表扫（说明上面那格的「走索引」根本不可分辨）：\n%s", d)
	}
	if d2 := planDetail(t, ds, q); strings.Contains(d2, "idx_messages_task_id") {
		t.Errorf("DROP 之后仍看见那条索引名")
	}
}
