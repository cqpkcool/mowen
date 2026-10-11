package impl

import (
	"database/sql"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件守护 round_traces.compaction_json（v11，评审 D-6）：逐轮视图里「这一轮动没动手」那一格。
//
// 它要守住的不是「有没有这个键」，而是一条分工：本列只存**读数**。前后两份全量住在
// context_compactions，逐节点那格住在 agentloop_node_runs.response_json——把同一份事实抄进第四张表，
// 面板迟早要回答「三个数为什么不一样」。

// roundTraceCompactionCol 直接问库要那一列的内容：绕过实体与 ToJSON，才答得出「落库」而不是「返回」。
func roundTraceCompactionCol(t *testing.T, ds *DataStore, id string) string {
	t.Helper()
	var got string
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT compaction_json FROM round_traces WHERE id=?", id).Scan(&got)
	}); e != nil {
		t.Fatalf("读 round_traces.compaction_json 失败: %v", e)
	}
	return got
}

// TestConversationDao_RoundTraceCompactionRoundTrip 压缩读数必须真的进库、真的读得回来。
func TestConversationDao_RoundTraceCompactionRoundTrip(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"

	reading := `{"submit":{"acted":true,"stage":"prune_tool","estBefore":92000,"estAfter":41000}}`
	conv.AppendRoundTrace(&services.RoundTrace{SessionID: sid, ID: "rt-1", Round: 3, CompactionJSON: reading})

	if got := roundTraceCompactionCol(t, ds, "rt-1"); got != reading {
		t.Fatalf("落库的读数与写入不一致\n写入: %s\n读出: %s", reading, got)
	}
	list, err := conv.ListRoundTraces(sid, "", "", 200)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListRoundTraces 期望 1 行, 实际 %d, err=%v", len(list), err)
	}
	if list[0].CompactionJSON != reading {
		t.Fatalf("实体字段没读回来: %s", list[0].CompactionJSON)
	}
	// 对外要给结构而不是 JSON 字符串：前端把字符串当对象遍历是这张表已经犯过的历史 bug
	// （见 submittedMessages / returnedTokens 那几格的同款注释）。
	obj := list[0].ToJSON()
	sub := obj.Obj("compaction").Obj("submit")
	if sub == nil {
		t.Fatalf("ToJSON 的 compaction 没解析成结构: %s", obj.JSON())
	}
	if sub.Bool("acted") != true || sub.Int("estAfter") != 41000 {
		t.Fatalf("compaction.submit 读数被改坏: %s", sub.JSON())
	}
}

// TestConversationDao_RoundTraceCompactionEmptyIsNoReading 没跑过压缩的那一格必须是空对象，
// 而不是把 null / 空串原样丢给前端：老库升上来时这一列本来就全是空。
func TestConversationDao_RoundTraceCompactionEmptyIsNoReading(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	const sid = "s-test"

	conv.AppendRoundTrace(&services.RoundTrace{SessionID: sid, ID: "rt-2", Round: 1})
	if got := roundTraceCompactionCol(t, ds, "rt-2"); got != "" {
		t.Fatalf("未写读数时库里应留空串，实际 %q", got)
	}
	list, _ := conv.ListRoundTraces(sid, "", "", 200)
	if len(list) != 1 {
		t.Fatalf("期望 1 行，实际 %d", len(list))
	}
	c := list[0].ToJSON().Obj("compaction")
	if c == nil {
		t.Fatalf("空读数应给空对象而不是 null")
	}
	if !c.IsEmpty() {
		t.Fatalf("空读数应是无键的空对象，实际 %s", c.JSON())
	}
}
