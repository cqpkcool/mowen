package impl

import (
	"database/sql"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/embed"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件守护会话级用量表 messages_compactions（schema v9）的落库口径。
//
// 这张表只有一条规矩值得反复强调：**两组列、两个写口**。
//   - 读数那组每次提交都覆盖，无论有没有压；
//   - 压缩那五列只在真压过时才动，且 compress_count 由 SQL 自增。
//
// 分界一旦被写坏，坏掉的是面板上「这个会话压过几次」这句实话：一次什么都没压的提交
// 若顺手把五列写进去，就会把「压过 3 次」抹成 0。下面的测试因此大多成对——
// 每次改动都同时断言「该变的变了」和「不该变的一个没变」。

// usageRowCount 全表行数（一行一会话是这张表的体积上界，也是覆盖写没退化成流水的证据）。
func usageRowCount(t *testing.T, ds *DataStore) int {
	t.Helper()
	var n int
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM messages_compactions").Scan(&n)
	}); e != nil {
		t.Fatalf("统计用量行失败: %v", e)
	}
	return n
}

// readingsOf 一次「什么都没压」的提交读数：面板五段 + 水位，全是当次算出来的。
func readingsOf(sid string) *services.ContextUsageRow {
	return &services.ContextUsageRow{
		SessionID:    sid,
		WindowTokens: 128000,
		EstBefore:    60000,
		Threshold:    89600,
		SegmentsJSON: `[{"name":"system","tokens":1200},{"name":"tools","tokens":800},{"name":"history","tokens":58000}]`,
		UpdatedAt:    111,
	}
}

// TestConversationDao_ContextUsageRoundTrip 只写读数那一组：新行必须带得出声明的默认值，
// 而不是空串/0 的「半成品」——面板要靠 compress_count=0 与空的 last_stage 显示「自动压缩未触发」。
func TestConversationDao_ContextUsageRoundTrip(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	u := readingsOf("s-test")
	u.Truncated = true
	conv.UpsertContextUsage(u, false)

	got := conv.GetContextUsage("s-test")
	if got == nil {
		t.Fatal("写进一条读数后应读得回来")
	}
	if got.CompressCount != 0 || got.LastStage != "" || got.EstAfter != 0 {
		t.Fatalf("未压过的会话，压缩那几列必须停在声明默认值，got count=%d stage=%q after=%d",
			got.CompressCount, got.LastStage, got.EstAfter)
	}
	if got.BeforeJSON != "{}" || got.AfterJSON != "{}" {
		t.Fatalf("未压过时两份 JSON 留 '{}'（裁定 6），got before=%q after=%q", got.BeforeJSON, got.AfterJSON)
	}
	if got.WindowTokens != 128000 || got.EstBefore != 60000 || got.Threshold != 89600 || !got.Truncated {
		t.Fatalf("读数原样落库才对，got %+v", got)
	}
	if got.UpdatedAt != 111 {
		t.Fatalf("UpdatedAt 由调用方给定时不得被换成 now，got %d", got.UpdatedAt)
	}
	if got.SegmentsJSON != u.SegmentsJSON {
		t.Fatalf("segments_json 必须原样存回（面板按它画五段），got %s", got.SegmentsJSON)
	}
}

// TestConversationDao_ContextUsageTwoCompactionsOneRow 契约测试的正面：连压两次仍只有一行，
// compress_count 累加到 2，两份 JSON 是**最后那一次**的前后（覆盖写，不是流水）。
func TestConversationDao_ContextUsageTwoCompactionsOneRow(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	first := readingsOf("s-test")
	first.LastStage = "clip_tool"
	first.EstAfter = 41000
	first.BeforeJSON = `{"messages":["第一次压前"]}`
	first.AfterJSON = `{"messages":["第一次压后"]}`
	conv.UpsertContextUsage(first, true)

	second := readingsOf("s-test")
	second.WindowTokens = 32000
	second.EstBefore = 30000
	second.Threshold = 22400
	second.LastStage = "summarize_all"
	second.EstAfter = 9000
	second.BeforeJSON = `{"messages":["第二次压前"]}`
	second.AfterJSON = `{"messages":["第二次压后"]}`
	second.UpdatedAt = 222
	conv.UpsertContextUsage(second, true)

	if n := usageRowCount(t, ds); n != 1 {
		t.Fatalf("连压两次必须仍只有 1 行（覆盖写），实际 %d 行", n)
	}
	got := conv.GetContextUsage("s-test")
	if got.CompressCount != 2 {
		t.Fatalf("compress_count 应累加到 2（由 SQL 自增），实际 %d", got.CompressCount)
	}
	if got.BeforeJSON != second.BeforeJSON || got.AfterJSON != second.AfterJSON {
		t.Fatalf("两份 JSON 应是最后那一次的前后，got before=%s after=%s", got.BeforeJSON, got.AfterJSON)
	}
	if got.LastStage != "summarize_all" {
		t.Fatalf("last_stage 应跟到最后那一级，实际 %q", got.LastStage)
	}
	if got.EstAfter >= got.EstBefore {
		t.Fatalf("est_after 必须小于压前读数，got after=%d before=%d", got.EstAfter, got.EstBefore)
	}
	if got.WindowTokens != 32000 || got.Threshold != 22400 {
		t.Fatalf("读数那组应换成第二次那一份，got %+v", got)
	}
}

// TestConversationDao_ContextUsageSkipsNonCompactColumns 反向那半：acted=false（判据说是 would_grow /
// not_due / budget_off）时压缩那五列一个都不动，但读数照写。
//
// 这条就是 P1b 那个「夹具故意让摘要器吐回更长的东西」在落库层的投影——引擎侧算出 acted=false，
// 到这里必须表现为「压过几次这件事没被这次失败的尝试改写」。
func TestConversationDao_ContextUsageSkipsNonCompactColumns(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	before := readingsOf("s-test")
	before.LastStage = "prune_tool"
	before.EstAfter = 12345
	before.BeforeJSON = `{"messages":"压前"}`
	before.AfterJSON = `{"messages":"压后"}`
	conv.UpsertContextUsage(before, true)

	after := readingsOf("s-test")
	after.WindowTokens = 999
	after.EstBefore = 888
	after.Threshold = 777
	after.SegmentsJSON = `[{"name":"history","tokens":888}]`
	after.LastStage = "summarize_all"
	after.EstAfter = 1
	after.BeforeJSON = `{"messages":"不该被写进去"}`
	after.AfterJSON = `{"messages":"不该被写进去"}`
	after.UpdatedAt = 444
	conv.UpsertContextUsage(after, false)

	got := conv.GetContextUsage("s-test")
	if got.CompressCount != 1 {
		t.Fatalf("acted=false 不得自增次数，got %d", got.CompressCount)
	}
	if got.LastStage != "prune_tool" || got.EstAfter != 12345 {
		t.Fatalf("acted=false 不得动 last_stage / est_after，got stage=%q after=%d", got.LastStage, got.EstAfter)
	}
	if got.BeforeJSON != before.BeforeJSON || got.AfterJSON != before.AfterJSON {
		t.Fatalf("acted=false 不得动两份 JSON，got before=%s after=%s", got.BeforeJSON, got.AfterJSON)
	}
	if got.WindowTokens != 999 || got.EstBefore != 888 || got.Threshold != 777 || got.UpdatedAt != 444 {
		t.Fatalf("acted=false 时读数照写，got %+v", got)
	}
}

// TestConversationDao_ContextUsageSentTokensUpdateOnly sent_tokens 只有一个来源：provider 的 promptTokens。
// 它必须在响应侧单列一个写口，且**不补半行**——有真实用量、没有任何水位的那种行没法看。
func TestConversationDao_ContextUsageSentTokensUpdateOnly(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	conv.SetContextUsageSentTokens("s-test", 4321)
	if n := usageRowCount(t, ds); n != 0 {
		t.Fatalf("还没有读数行时不得补出半行，实际 %d 行", n)
	}

	conv.UpsertContextUsage(readingsOf("s-test"), false)
	conv.SetContextUsageSentTokens("s-test", 4321)
	if got := conv.GetContextUsage("s-test"); got == nil || got.SentTokens != 4321 {
		t.Fatalf("已有读数行时应回写真实 promptTokens，got %+v", got)
	}

	// 0 与负数是「这次没报回来」，不是「真实用量归零」：不能把上一轮的好锚点冲掉。
	conv.SetContextUsageSentTokens("s-test", 0)
	if got := conv.GetContextUsage("s-test"); got.SentTokens != 4321 {
		t.Fatalf("tokens<=0 必须跳过，否则判据锚点会被一次坏响应冲掉，got %d", got.SentTokens)
	}
	if n := usageRowCount(t, ds); n != 1 {
		t.Fatalf("回写只 UPDATE，不该多出行，实际 %d 行", n)
	}
}

// TestConversationDao_ClearSentTokensOnlyThatColumn 手动压缩之后归零 provider 回传：
// 只有 sent_tokens 这一格该动，读数那组与压缩那五列一个都不许多改。
//
// 这一格之所以值得单独写口而不是复用上面那个：那两个 0 的语义正好相反 ——
// SetContextUsageSentTokens(_, 0) 是「这次没报回来，别拿 0 冲掉好锚点」，
// ClearContextUsageSentTokens 是「上下文已经被改过，这个锚点作废」。
// 合成一个方法的话，两条都得靠调用方传对参数，而传错的那一条在面板上都是「数字像真的」。
func TestConversationDao_ClearSentTokensOnlyThatColumn(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	// 没有读数行时不许补出半行（与 Set 同一条规矩）。
	conv.ClearContextUsageSentTokens("s-test")
	if n := usageRowCount(t, ds); n != 0 {
		t.Fatalf("空表上归零不该造出半行，实际 %d 行", n)
	}

	// 一行「压过一次」的完整读数：sent_tokens 之外每一格都留了可核对的值。
	compacted := readingsOf("s-test")
	compacted.LastStage = "drop_mid"
	compacted.EstAfter = 41000
	compacted.BeforeJSON = `{"messages":[]}`
	compacted.AfterJSON = `{"messages":[]}`
	conv.UpsertContextUsage(compacted, true)
	conv.SetContextUsageSentTokens("s-test", 78800)
	// 空 sessionId 必须是彻底的 no-op：它连「归零全部会话」这种形状都不许出现。
	conv.ClearContextUsageSentTokens("")

	before := conv.GetContextUsage("s-test")
	if before == nil || before.SentTokens != 78800 || before.CompressCount != 1 {
		t.Fatalf("前置条件没搭起来（要有真回传 + 压过一次），got %+v", before)
	}

	conv.ClearContextUsageSentTokens("s-test")
	got := conv.GetContextUsage("s-test")
	if got == nil {
		t.Fatal("归零把整行弄丢了")
	}
	if got.SentTokens != 0 {
		t.Fatalf("sent_tokens 应归零，got %d", got.SentTokens)
	}
	// 该变的变了之后，剩下的每一格都得逐条核对是原样。
	if got.WindowTokens != before.WindowTokens || got.EstBefore != before.EstBefore ||
		got.Threshold != before.Threshold || got.SegmentsJSON != before.SegmentsJSON ||
		got.Truncated != before.Truncated {
		t.Fatalf("归零不该动读数那组：before %+v / after %+v", before, got)
	}
	if got.CompressCount != before.CompressCount || got.LastStage != before.LastStage ||
		got.EstAfter != before.EstAfter || got.BeforeJSON != before.BeforeJSON ||
		got.AfterJSON != before.AfterJSON {
		t.Fatalf("归零不该动压缩那五列（「这个会话压过几次」是历史事实）：before %+v / after %+v", before, got)
	}
	// 只归零**这一个**会话：隔壁那一行带自己的真实发送量。
	// 这一格之所以要单独播第二个会话：WHERE 的会话约束被拿掉时，全表都满足「sent_tokens 变成 0」，
	// 只看 s-test 的那一条断言照样绿 —— 病灶（别人的锚点被抹掉）完全量不出来。
	seedFoldSession(t, ds, conv, "s-other", 0)
	other := readingsOf("s-other")
	other.EstBefore = 20000
	conv.UpsertContextUsage(other, false)
	conv.SetContextUsageSentTokens("s-other", 4321)

	conv.ClearContextUsageSentTokens("s-test") // 再按一次，第二次同样不许越界
	if n := usageRowCount(t, ds); n != 2 {
		t.Fatalf("归零只 UPDATE，不该多出行，实际 %d 行", n)
	}
	if o := conv.GetContextUsage("s-other"); o == nil || o.SentTokens != 4321 {
		t.Fatalf("归零越界到别的会话了：隔壁那行的真实发送量应还是 4321，got %+v", o)
	}
}

// TestConversationDao_ContextUsageFailOpen 本表的 fail-open 口径：会话父行不存在 / 入参残缺
// 一律静默跳过，读不到就返回 nil —— 面板读不到读数时宁可显示「不可用」，不能 500。
func TestConversationDao_ContextUsageFailOpen(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	conv.UpsertContextUsage(&services.ContextUsageRow{SessionID: "s-ghost"}, false)
	conv.UpsertContextUsage(&services.ContextUsageRow{}, false)
	conv.UpsertContextUsage(nil, true)
	if n := usageRowCount(t, ds); n != 0 {
		t.Fatalf("父行不存在或入参残缺应全部静默跳过，实际 %d 行", n)
	}
	if got := conv.GetContextUsage("s-ghost"); got != nil {
		t.Fatalf("无记录应返回 nil，got %+v", got)
	}
	if got := conv.GetContextUsage(""); got != nil {
		t.Fatalf("空会话号应返回 nil，got %+v", got)
	}
	if !ds.hasTable("messages_compactions") {
		t.Fatal("表必须由 schema-unified.sql 声明建出")
	}
}

// TestConversationDao_ClearSessionDropsUsageRow 用量行跟着会话一起清。
// 外键本来带 ON DELETE CASCADE，但 ClearSession 走的是「原地清空会话」而不是删会话——
// 漏在这一列里就等于「会话已清空，面板还挂着上一个上下文的百分比」。
func TestConversationDao_ClearSessionDropsUsageRow(t *testing.T) {
	ds := newConvTestStore(t)
	conv := NewConversationDao(ds)

	conv.UpsertContextUsage(readingsOf("s-test"), false)
	conv.ClearSession("s-test")
	if got := conv.GetContextUsage("s-test"); got != nil {
		t.Fatalf("ClearSession 应连带清掉用量行，got %+v", got)
	}
}

// migrateV9 的夹具：在同一个库上跑「建表 → 塞旧数据 → 关 → 重开（迁移）」。
//
// 老快照表由本夹具**自己建**：它自 v12 起不再由 schema-unified.sql 声明（v9 接管完就被 DROP），
// 而 v9 要面对的恰恰是「库里真有这张老表」——所以自己建才是这件事的忠实形状。
// 新表 messages_compactions 仍由 ensureSchema 建出：塞数据时它已经在、只是空着。
func seedLegacyCompression(t *testing.T, ds *DataStore) {
	t.Helper()
	e := ds.Exec(func(db *sql.DB) error {
		if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS compression_snapshots (
			session_id TEXT PRIMARY KEY, compressed INTEGER NOT NULL DEFAULT 0,
			count INTEGER NOT NULL DEFAULT 0, last_dropped INTEGER NOT NULL DEFAULT 0,
			last_shrunk INTEGER NOT NULL DEFAULT 0, last_compacted INTEGER NOT NULL DEFAULT 0,
			last_estimated_chars INTEGER NOT NULL DEFAULT 0, last_budget_chars INTEGER NOT NULL DEFAULT 0,
			last_compressed_at INTEGER NOT NULL DEFAULT 0)`); err != nil {
			return err
		}
		if _, err := db.Exec(`INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at)
			VALUES('s-audit','w-test','t','agent','active',0,1,1)`); err != nil {
			return err
		}
		// 老快照：一个已被删掉的会话（s-gone）留着孤儿行，老表没外键所以线上真有这种数据。
		if _, err := db.Exec(`INSERT INTO compression_snapshots(session_id,compressed,count,last_dropped,last_shrunk,last_compacted,last_estimated_chars,last_budget_chars,last_compressed_at)
			VALUES('s-test',1,3,5,2,1,1234,5678,999),('s-gone',1,7,0,0,0,1,1,1)`); err != nil {
			return err
		}
		// 逐条审计：s-test 两张表都有（验证「快照是权威，不与审计求和」），s-audit 只在审计里
		// （补漏路径），acted=0 那条不计入次数。
		if _, err := db.Exec(`INSERT INTO context_compactions(id,session_id,acted,created_at)
			VALUES('cmp-1','s-audit',1,100),('cmp-2','s-audit',1,200),('cmp-3','s-audit',0,300),
			      ('cmp-4','s-test',1,400),('cmp-5','s-test',1,500)`); err != nil {
			return err
		}
		return nil
	})
	if e != nil {
		t.Fatalf("播种旧表数据失败: %v", e)
	}
}

// TestMigrateV9_TakeoverAndBackfill 两步搬迁各自的口径：快照是权威（原样接管），
// 逐条审计只补快照没覆盖的会话，孤儿会话一律不搬。
func TestMigrateV9_TakeoverAndBackfill(t *testing.T) {
	ds := newConvTestStore(t)
	path := ds.DBPath()
	seedLegacyCompression(t, ds)
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}

	reopened, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("重开（跑迁移）失败: %v", err)
	}
	defer reopened.Close()
	conv := NewConversationDao(reopened)

	got := conv.GetContextUsage("s-test")
	if got == nil {
		t.Fatal("s-test 有快照行，迁移后应读得到用量行")
	}
	// s-test 在逐条审计里另有 2 条 acted：那只是同一段时间的详单，不是第二个计数源。
	// 两边相加就等于让面板上的次数随「审计表留了多久的详单」而漂移。
	if got.CompressCount != 3 {
		t.Fatalf("累计次数只能有一个出处（快照是权威，逐条审计只补它没覆盖的会话），got %d", got.CompressCount)
	}
	if got.EstAfter != 1234 || got.Threshold != 5678 || got.UpdatedAt != 999 {
		t.Fatalf("快照应原样接管（累计次数是会话整个生命周期的数，清零等于骗用户压缩不发生了），got %+v", got)
	}
	if got.LastStage != "" || got.BeforeJSON != "{}" || got.AfterJSON != "{}" {
		t.Fatalf("逐条审计的前后两份是老形状，不得搬进新表，got %+v", got)
	}

	audit := conv.GetContextUsage("s-audit")
	if audit == nil {
		t.Fatal("只出现在逐条审计里的会话也该补上，否则面板对它一句都说不出来")
	}
	if audit.CompressCount != 2 {
		t.Fatalf("累计次数只数 acted=1 的那两条，got %d", audit.CompressCount)
	}
	if audit.UpdatedAt != 300 {
		t.Fatalf("updated_at 取最后一次审计时间，got %d", audit.UpdatedAt)
	}
	if ghost := conv.GetContextUsage("s-gone"); ghost != nil {
		t.Fatalf("会话已删的孤儿快照行不该搬进带级联外键的新表，got %+v", ghost)
	}
	if n := usageRowCount(t, reopened); n != 2 {
		t.Fatalf("应正好搬出 2 行（s-test + s-audit），实际 %d 行", n)
	}
	// v12 收尾：接管完成之后老表必须消失。这条断言同时是「v12 排在 v9 之后」的守门——
	// 顺序一旦被调换，上面那两行根本搬不出来，两处都会红，而不是留下一个安静的半坏状态。
	for _, gone := range []string{"compression_snapshots", "todos"} {
		if reopened.hasTable(gone) {
			t.Errorf("v12 之后老表 %s 仍在库里", gone)
		}
	}
}

// TestMigrateV9_IdempotentAndNeverClobbersRealReadings 幂等 + 不干扰真实读数：
// 迁移值只填「还没有行」的会话。否则第 N 次启动会把用户真实提交写进去的水位换成搬迁值——
// 面板读数会随重启次数漂移，这类 bug 查起来最费劲。
func TestMigrateV9_IdempotentAndNeverClobbersRealReadings(t *testing.T) {
	ds := newConvTestStore(t)
	path := ds.DBPath()
	seedLegacyCompression(t, ds)
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}

	first, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("第一次迁移启动失败: %v", err)
	}
	conv1 := NewConversationDao(first)
	// 真实提交把读数那组换成新的，并回写 provider 的 promptTokens。
	real := readingsOf("s-test")
	real.WindowTokens = 200000
	real.EstBefore = 5000
	real.Threshold = 140000
	real.UpdatedAt = 777
	conv1.UpsertContextUsage(real, false)
	conv1.SetContextUsageSentTokens("s-test", 4711)
	if err := first.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}

	second, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("第二次启动失败: %v", err)
	}
	defer second.Close()

	got := NewConversationDao(second).GetContextUsage("s-test")
	if got.WindowTokens != 200000 || got.EstBefore != 5000 || got.Threshold != 140000 || got.UpdatedAt != 777 {
		t.Fatalf("重复启动不得覆盖真实读数，got %+v", got)
	}
	if got.SentTokens != 4711 {
		t.Fatalf("真实 promptTokens 不能被搬迁值冲掉，got %d", got.SentTokens)
	}
	if got.CompressCount != 3 || got.EstAfter != 1234 {
		t.Fatalf("搬迁来的压缩历史要留着（这一次真压过 3 次），got %+v", got)
	}
	if n := usageRowCount(t, second); n != 2 {
		t.Fatalf("第二次启动应零写入，实际 %d 行", n)
	}
}

// ── 声明级围栏 ────────────────────────────────────────────────────────

// declaredColumnsOf 从 .sql 声明里切出一张表的列清单（与 ensureSchema 读同一份字符串）。
//
// 不用 pragma_table_info：那条断言的是「建出来的库」，而裁定钉的是「声明写了什么」——
// 两者由 schema_v5_contract_test 保证相等，这里要的是能直接指着 .sql 说话的那一头。
// 注意 splitStatements 会把整条语句并成一行，所以按「( 或逗号 + 标识符 + 类型」来切，不能按行切。
func declaredColumnsOf(t *testing.T, table string) []string {
	t.Helper()
	isTable := regexp.MustCompile(`^CREATE TABLE IF NOT EXISTS ` + table + `\b`)
	isColumn := regexp.MustCompile(`(?:^|[,(])\s*([a-z_][a-z0-9_]*)\s+(?:TEXT|INTEGER|REAL)\b`)
	var cols []string
	for _, stmt := range splitStatements(embed.SchemaSQL) {
		if !isTable.MatchString(stmt) {
			continue
		}
		for _, m := range isColumn.FindAllStringSubmatch(stmt, -1) {
			cols = append(cols, m[1])
		}
	}
	if len(cols) == 0 {
		t.Fatalf("声明里找不到表 %s 的列", table)
	}
	sort.Strings(cols)
	return cols
}

// usageDeclaredColumns 面板上看得见什么就存什么，一共 13 列，多一列都算越界。
var usageDeclaredColumns = []string{
	"after_json", "before_json", "compress_count", "est_after", "est_before", "last_stage",
	"segments_json", "sent_tokens", "session_id", "threshold", "truncated", "updated_at",
	"window_tokens",
}

// TestMessagesCompactions_DeclaredColumnsAreExactlyPanelReadings 裁定 5 的围栏：
// 画布坐标四列与老快照六列一律不得出现在这张表上。
//
// 为什么用白名单而不是只列黑名单：将来有人「顺手补全」一个没见过的新列时，黑名单会放过它，
// 而这张表的列只应该来自面板——超出面板的列必然与 agentloop_node_runs / round_traces 漂移。
func TestMessagesCompactions_DeclaredColumnsAreExactlyPanelReadings(t *testing.T) {
	got := declaredColumnsOf(t, "messages_compactions")
	want := append([]string{}, usageDeclaredColumns...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("messages_compactions 的列必须正好是面板读数那 13 列\n实际=%v\n期望=%v", got, want)
	}

	for _, forbidden := range []string{
		"run_id", "node_id", "node_run_id", "round",
		"compressed", "last_dropped", "last_shrunk", "last_compacted",
		"last_estimated_chars", "last_budget_chars",
	} {
		if containsString(got, forbidden) {
			t.Errorf("列 %s 不得出现在 messages_compactions：本表一会话一行，答不了「哪一次」，"+
				"归属在 agentloop_node_runs 里已是持久化的事实（裁定 5）", forbidden)
		}
	}

	// 一张一会话一行的表，主键就是全部查询条件：给它建二级索引只会拖慢每次覆盖写。
	if n := regexp.MustCompile(`CREATE INDEX IF NOT EXISTS \w+ ON messages_compactions`).
		FindStringSubmatch(embed.SchemaSQL); n != nil {
		t.Fatalf("不得为 messages_compactions 建二级索引，实际有 %s", n[0])
	}
}

func containsString(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

// TestContextUsageRow_JSONKeysAreStable 面板的 wire 形状由 json tag 决定：改 tag 就是改接口。
// 这一条与前端 02-dialogs-ctx-usage.js 的读取处配对（前端只改 split 分片，见项目记忆）。
func TestContextUsageRow_JSONKeysAreStable(t *testing.T) {
	b, err := json.Marshal(services.ContextUsageRow{SessionID: "s", LastStage: "clip_tool"})
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var m map[string]any
	if e := json.Unmarshal(b, &m); e != nil {
		t.Fatalf("行不是合法 JSON 对象: %v", e)
	}
	for _, key := range []string{
		"sessionId", "compressCount", "lastStage", "sentTokens", "windowTokens",
		"estBefore", "estAfter", "threshold", "segmentsJson", "beforeJson", "afterJson",
		"truncated", "updatedAt",
	} {
		if _, ok := m[key]; !ok {
			t.Errorf("字段 %s 的 json tag 丢了或改名了（面板读的就是这个名字）", key)
		}
	}
}
