package impl

import (
	"database/sql"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件守护 messages.in_context 这一列的**第一条写路径**（2026-10-06 手动压缩）。
//
// 在此之前 in_context 只在插入时被决定（notice/error 落 0，其余落 1），全仓没有任何 UPDATE 碰它。
// 手动压缩是第一个：它把「哪些消息还进模型上下文」变成一个用户可以改的东西。于是三件事第一次
// 需要被钉住，而它们全都是「静默失忆」的形状：
//  1. 只能改到点名的那几条 —— 越界改到别人的行，用户看到的是对话莫名其妙断了；
//  2. 只能改 in_context 这一列 —— 顺手动 content 就等于覆盖原文，那正是自动链路拒绝落库的东西；
//  3. 行必须还在 —— 删了行就没有反手路径，而「压掉但留着」是这次裁定的全部前提。

// seedFoldSession 播一个会话（worker 复用 newConvTestStore 那行 w-test）+ n 条在上下文里的消息。
//
// s-test 由 newConvTestStore 本身播，所以这里只补它缺的那些（s-other 之类）—— 重复插会撞
// worker_sessions 的名称唯一约束，报成「资源名称已存在」。
func seedFoldSession(t *testing.T, ds *DataStore, conv *ConversationDao, sid string, n int) []string {
	t.Helper()
	var have int
	if e := ds.DB().QueryRow("SELECT COUNT(*) FROM worker_sessions WHERE id=?", sid).Scan(&have); e != nil {
		t.Fatalf("查会话 %s 是否存在失败: %v", sid, e)
	}
	if have == 0 {
		if e := ds.Exec(func(db *sql.DB) error {
			_, err := db.Exec(
				"INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)",
				sid, "w-test", "t-"+sid, "agent", "active", 0, 1, 1)
			return err
		}); e != nil {
			t.Fatalf("播种会话 %s 失败: %v", sid, e)
		}
	}
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		id := sid + "-m" + strconv.Itoa(i)
		conv.AppendMessage(&services.MessageRow{
			ID: id, SessionID: sid, Role: "user", Content: "第" + strconv.Itoa(i) + "条",
			InContext: true, CreatedAt: int64(100 + i),
		})
		ids = append(ids, id)
	}
	// AppendMessage 不返回 error（它是给夹具用的窄写口），所以播种是否真的落齐只能问读数。
	// 不拦这一格，后面每条断言的红都会指向 FoldOutOfContext，而病灶在播种。
	if got := conv.CountContext(sid); got != n {
		t.Fatalf("播种 %s 后上下文应是 %d 条，got %d（夹具没落齐，别再往下判）", sid, n, got)
	}
	return ids
}

// TestConversationDao_FoldOutOfContextOnlyTouchesWhatItIsTold 点名三条只改三条，其余照旧在上下文里。
func TestConversationDao_FoldOutOfContextOnlyTouchesWhatItIsTold(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := seedFoldSession(t, ds, conv, "s-test", 5)

	n, err := conv.FoldOutOfContext("s-test", ids[1:4])
	if err != nil {
		t.Fatalf("FoldOutOfContext 失败: %v", err)
	}
	if n != 3 {
		t.Fatalf("应改到 3 条，got %d", n)
	}
	if got := conv.CountContext("s-test"); got != 2 {
		t.Fatalf("仍在上下文里的应是 2 条，got %d", got)
	}
	// 行必须一条都没少：软移出的全部意义就是「模型看不见，人还看得见」。
	if all, _ := conv.ListHistory("s-test", 0, 0); len(all) != 5 {
		t.Fatalf("ListHistory 应仍返回全部 5 条（行不删），got %d", len(all))
	}
}

// TestConversationDao_FoldIsScopedToSession 别的会话里同名的行不许被顺带改掉。
//
// 调用方给的是一份它自己配对出来的 id 清单；配对若出错（拿错会话），session_id 那道约束
// 是最后一格拦得住的东西 —— 所以它必须真的在 SQL 里，而不是「调用方保证」。
func TestConversationDao_FoldIsScopedToSession(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	mine := seedFoldSession(t, ds, conv, "s-test", 3)
	theirs := seedFoldSession(t, ds, conv, "s-other", 3)
	// 故意拿「另一个会话的 id」去压本会话：一条都不该动。
	if n, err := conv.FoldOutOfContext("s-test", theirs); err != nil || n != 0 {
		t.Fatalf("跨会话的 id 清单不该改到任何行，got n=%d err=%v", n, err)
	}
	if got := conv.CountContext("s-other"); got != 3 {
		t.Fatalf("别人的上下文不该被动过，got 剩 %d 条", got)
	}
	// 反向也要成立：拿 s-test 的 id 去压 s-other 同样该是 0。
	if n2, _ := conv.FoldOutOfContext("s-other", mine); n2 != 0 {
		t.Fatalf("拿 s-test 的 id 去压 s-other 应改 0 条，got %d", n2)
	}
	if got := conv.CountContext("s-test"); got != 3 {
		t.Fatalf("s-test 应一条没动，got 剩 %d 条", got)
	}
}

// TestConversationDao_FoldIsIdempotentAndKeepsContent 重复点第二次改到 0 条，且 content 一字未动。
//
// 第二次那格断言的是**读数**：面板上「这次移出了几条」必须如实是 0，而不是把同一批数两遍。
func TestConversationDao_FoldIsIdempotentAndKeepsContent(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := seedFoldSession(t, ds, conv, "s-test", 3)
	if _, err := conv.FoldOutOfContext("s-test", ids[:2]); err != nil {
		t.Fatalf("第一次折叠失败: %v", err)
	}
	n, err := conv.FoldOutOfContext("s-test", ids[:2])
	if err != nil {
		t.Fatalf("第二次折叠失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("重复折叠同一批应改到 0 条，got %d", n)
	}
	all, _ := conv.ListHistory("s-test", 0, 0)
	for _, r := range all {
		if want := "第" + strings.TrimPrefix(r.ID, "s-test-m") + "条"; r.Content != want {
			t.Fatalf("软移出不许改 content：%s 的正文成了 %q（应为 %q）", r.ID, r.Content, want)
		}
	}
}

// TestConversationDao_FoldEmptyInputsAreNoops 空清单 / 空会话都不该改到任何行。
func TestConversationDao_FoldEmptyInputsAreNoops(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := seedFoldSession(t, ds, conv, "s-test", 2)
	for _, c := range []struct {
		sid string
		in  []string
	}{{"", ids}, {"s-test", nil}, {"s-test", []string{}}} {
		n, err := conv.FoldOutOfContext(c.sid, c.in)
		if err != nil {
			t.Fatalf("sid=%q ids=%v 不该报错: %v", c.sid, c.in, err)
		}
		if n != 0 {
			t.Fatalf("sid=%q ids=%v 应改 0 条，got %d", c.sid, c.in, n)
		}
	}
	if got := conv.CountContext("s-test"); got != 2 {
		t.Fatalf("空输入之后上下文应原样是 2 条，got %d", got)
	}
}

// TestConversationDao_FoldChunksUnderParamLimit 一条 IN 子句的变量数有上限，所以实现是分片的。
//
// 把 foldChunk 调大过 SQLite 上限，本用例会以「Exec 报错」的形式红；
// 把它调成 1 则退化成 N 次单行 UPDATE —— 那仍然全改到，所以这一格钉的是**上限**，
// 分片正确性由上面几条的条数断言负责。
func TestConversationDao_FoldChunksUnderParamLimit(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)
	ids := seedFoldSession(t, ds, conv, "s-test", foldChunk+7)
	n, err := conv.FoldOutOfContext("s-test", ids)
	if err != nil {
		t.Fatalf("跨分片折叠失败: %v", err)
	}
	if n != foldChunk+7 {
		t.Fatalf("应改到 %d 条，got %d", foldChunk+7, n)
	}
	if got := conv.CountContext("s-test"); got != 0 {
		t.Fatalf("全部移出后上下文应是 0 条，got %d", got)
	}
}

// TestConversationDao_FoldSQLShape 钉住那条 UPDATE 的语义本身，而不只钉行为。
//
// 行为用例挡得住「改错行」，挡不住「有人把 in_context=1 那个条件删掉」—— 删掉之后幂等那格
// 照样绿（第二次改的还是同一批，只是 RowsAffected 从 0 变成 2 才被抓住，而那格确实抓了），
// 但「把 content 也顺手改了」这一刀在行为用例里只体现为正文断言；两条一起才闭合。
func TestConversationDao_FoldSQLShape(t *testing.T) {
	src, err := os.ReadFile("conversation_dao_message.go")
	if err != nil {
		t.Fatalf("读取 conversation_dao_message.go 失败: %v", err)
	}
	raw := string(src)
	const sig = "func (d *ConversationDao) FoldOutOfContext("
	at := strings.Index(raw, sig)
	if at < 0 {
		t.Fatal("conversation_dao_message.go 里找不到 FoldOutOfContext：本围栏的锚点要同步")
	}
	body := raw[at:]
	// 函数体切到第一个「行首的 }」为止：围栏只看这一个函数，不看隔壁。
	nl := strings.Index(body, "\n")
	if end := strings.Index(body[nl:], "\n}"); end > 0 {
		body = body[:nl+end]
	}
	for _, want := range []string{"SET in_context=0", "session_id=?", "in_context=1", "id IN ("} {
		if !strings.Contains(body, want) {
			t.Fatalf("FoldOutOfContext 的 SQL 缺 %q：这一列的写口必须只改 in_context、只按会话圈定、只点名行", want)
		}
	}
	// Go 的 RE2 不支持负向预查，所以逐处点名 SET 的右值，而不是拿正则排除。
	for _, seg := range regexp.MustCompile(`SET\s+(\S+)`).FindAllStringSubmatch(body, -1) {
		if seg[1] != "in_context=0" {
			t.Fatalf("FoldOutOfContext 的 UPDATE 赋值给了 %q：软移出不许改 in_context 以外的列", seg[1])
		}
	}
	if strings.Contains(body, "DELETE") {
		t.Fatal("FoldOutOfContext 里出现 DELETE：软移出的前提就是行不删")
	}
}
