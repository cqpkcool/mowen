package impl

import (
	"database/sql"
	"os"
	"regexp"
	"strings"
	"testing"
)

// 这一组测试钉的是「一次性回填」这四个字：pass_score 现在是引擎真读的旋钮（判定节点与 e2e 的
// 「通过分数线」都写这一列），而回填的 WHERE 条件 `pass_score<>0` 分不清「死字段时代留下的 80」和
// 「用户刚填的 90」——没有守卫时每次重启都会把用户设的阈值清零，且回环行为跟着静默改变。

// alSeedNodeWithPassScore 建一张最小画布并给判定节点写上指定分数线。
// 外键链：agentloop_nodes.worker_id → agentloop_graphs.worker_id，所以先要有 graphs 行。
func alSeedNodeWithPassScore(t *testing.T, ds *DataStore, nodeID string, score int) {
	t.Helper()
	if e := ds.Exec(func(db *sql.DB) error {
		stmts := []string{
			`INSERT OR IGNORE INTO workers(id,name,created_at,updated_at) VALUES('w-ps','w-ps',1,1)`,
			`INSERT OR IGNORE INTO agentloop_graphs(worker_id,updated_at) VALUES('w-ps',1)`,
			`INSERT INTO agentloop_nodes(id,worker_id,type,pass_score,created_at,updated_at)
				VALUES('` + nodeID + `','w-ps','judge',?,1,1)`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s, score); err != nil {
				return err
			}
		}
		return nil
	}); e != nil {
		t.Fatalf("播种 agentloop 节点失败: %v", e)
	}
}

func alPassScoreOf(t *testing.T, ds *DataStore, nodeID string) int {
	t.Helper()
	var got int
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow(`SELECT pass_score FROM agentloop_nodes WHERE id=?`, nodeID).Scan(&got)
	}); e != nil {
		t.Fatalf("读节点 %s 的 pass_score 失败: %v", nodeID, e)
	}
	return got
}

func metaValueOf(t *testing.T, ds *DataStore, key string) (string, bool) {
	t.Helper()
	var v string
	var found bool
	// 找不到记号是**结论**而不是故障，所以 ErrNoRows 必须在闭包里就地吞掉：
	// 让它穿出去会被 translateErr 糊成内部错误，调用方就分不开「没有记号」和「库读坏了」。
	if e := ds.Exec(func(db *sql.DB) error {
		err := db.QueryRow(`SELECT value FROM schema_meta WHERE key=?`, key).Scan(&v)
		if err == sql.ErrNoRows {
			return nil
		}
		found = err == nil
		return err
	}); e != nil {
		t.Fatalf("读 schema_meta[%s] 失败: %v", key, e)
	}
	return v, found
}

func delMeta(t *testing.T, ds *DataStore, key string) {
	t.Helper()
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec(`DELETE FROM schema_meta WHERE key=?`, key)
		return err
	}); e != nil {
		t.Fatalf("删 schema_meta[%s] 失败: %v", key, e)
	}
}

// TestPassScoreBackfillDoesNotRerunOnRestart 用户设的分数线必须活过重启。
// 这一条就是缺陷本体：修复前每次启动都跑 UPDATE，重启一次就归零。
func TestPassScoreBackfillDoesNotRerunOnRestart(t *testing.T) {
	ds := newConvTestStore(t)
	if _, ok := metaValueOf(t, ds, metaLegacyPassScoreZeroed); !ok {
		t.Fatal("新库第一次启动就该落下一次性记号，否则下次启动仍会重跑回填")
	}
	alSeedNodeWithPassScore(t, ds, "n_judge", 90)
	path := ds.DBPath()
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}

	again := openV10Again(t, path)
	if got := alPassScoreOf(t, again, "n_judge"); got != 90 {
		t.Fatalf("重启把用户设的通过分数线清零了（90 → %d）：面板上填了存了，重启就没，回环也跟着不触发", got)
	}
}

// TestPassScoreBackfillZeroesLegacyOnce 老库现场（记号缺失 + 死字段时代的 80）仍然要被清成 0，
// 而且只清一次：第二次启动之后用户再填的值同样得保住。
func TestPassScoreBackfillZeroesLegacyOnce(t *testing.T) {
	ds := newConvTestStore(t)
	alSeedNodeWithPassScore(t, ds, "n_legacy", 80)
	delMeta(t, ds, metaLegacyPassScoreZeroed) // 回到「本改动上线之前那一刻」的库
	path := ds.DBPath()
	if err := ds.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}

	first := openV10Again(t, path)
	if got := alPassScoreOf(t, first, "n_legacy"); got != 0 {
		t.Fatalf("死字段时代留下的 80 该在升级那一刻清成 0（保持升级前『无阈值』行为），实际 %d", got)
	}
	if v, ok := metaValueOf(t, first, metaLegacyPassScoreZeroed); !ok {
		t.Fatal("回填跑完没落记号：下次启动会再清一遍用户设的分数线")
	} else if v != "1" {
		t.Fatalf("记号值该记下清掉了几行（本次 1 行），got %q", v)
	}
	// 升级后用户立刻填一个新值，再重启一次：这一格同时钉「只跑一次」与「第二次启动零操作」。
	if e := first.Exec(func(db *sql.DB) error {
		_, err := db.Exec(`UPDATE agentloop_nodes SET pass_score=75 WHERE id='n_legacy'`)
		return err
	}); e != nil {
		t.Fatalf("改写分数线失败: %v", e)
	}
	p1 := first.DBPath()
	if err := first.Close(); err != nil {
		t.Fatalf("关库失败: %v", err)
	}
	second := openV10Again(t, p1)
	if got := alPassScoreOf(t, second, "n_legacy"); got != 75 {
		t.Fatalf("第二次启动仍重跑了回填（75 → %d）", got)
	}
}

// containsAny 函数体里是否出现了这几种守卫写法中的任一种。
func containsAny(body string, idioms []string) bool {
	for _, idiom := range idioms {
		if strings.Contains(body, idiom) {
			return true
		}
	}
	return false
}

// readDatasource 读迁移主文件的源码原文（本包的静态围栏都用它，不依赖工作目录）。
func readDatasource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("datasource.go")
	if err != nil {
		t.Fatalf("读 datasource.go 失败: %v", err)
	}
	return string(b)
}

// goFuncBodyAt 从签名起始下标切出一个顶层方法的原文，收尾认**顶格的 `}`**。
// 只用于本包那几颗迁移函数：它们的嵌套大括号都在行内缩进。CRLF 无关：`\r\n}` 里照样含 `\n}`。
func goFuncBodyAt(t *testing.T, src string, i int) string {
	t.Helper()
	end := strings.Index(src[i:], "\n}")
	if end < 0 {
		t.Fatalf("从偏移 %d 起没切出收尾大括号（签名行没顶格？）", i)
	}
	return src[i : i+end+2]
}

// goFuncBody 按名字切方法原文；找不到就直接判红，免得围栏因改名而静默脱节。
func goFuncBody(t *testing.T, src, fn string) string {
	t.Helper()
	i := strings.Index(src, "func (ds *DataStore) "+fn+"(")
	if i < 0 {
		t.Fatalf("datasource.go 里找不到 %s（改名或删除后登记册没跟上）", fn)
	}
	return goFuncBodyAt(t, src, i)
}

// startupDataRewrites 是「启动时会改存量数据」的登记册：键 = datasource.go 里的方法名，
// 值 = 这条凭什么不会重跑的守卫写法（函数体里必须真找得到）。
//
// 四条各自的守卫生效原因：
//   - backfillTaskRootID —— `WHERE root_task_id=''`，填过的行不再命中（自然幂等）；
//   - backfillChatEventSeq —— 只在还存在 seq<=0 的旧行时才整批重编号；
//   - backfillAgentLoopPassScore —— schema_meta 记号，**只跑一次**（这一列的自然幂等条件不存在：
//     用户填的分数线就是非零值，所以只能靠记号封口，见本文件前两条测试）；
//   - settleStaleTraceRunning —— 每次启动都扫是对的，因为 status=1 只可能由「已被杀掉的在飞运行」
//     写下，正常路径由录制器状态机收尾，扫过之后不再命中。
var startupDataRewrites = map[string][]string{
	"backfillTaskRootID":         {"root_task_id=''"},
	"backfillChatEventSeq":       {"seq<=0"},
	"backfillAgentLoopPassScore": {"hasMeta("},
	"settleStaleTraceRunning":    {"status=1"},
}

// updateTableRe 只认真正的表更新：`UPDATE <小写表名> SET`。
// schema_meta 那两处 `DO UPDATE SET value=...`（大写 SET 顶不上表名的位置）不会被它抓进来。
var updateTableRe = regexp.MustCompile(`UPDATE\s+([a-z_][a-z0-9_]*)\s+SET\b`)

// TestStartupDataRewritesAreGuarded 整类闸门：新增一条「启动时 UPDATE 存量数据」却没有守卫的迁移，
// 第一步就得在编译之外被拦下。
//
// 为什么按整类查而不是逐个 pin 语句：这一类缺陷的形状是「WHERE 条件在用户写入的正常数据上重新成立」，
// 新加一条回填时最容易忘的就是这个（backfillAgentLoopPassScore 就是这么漏的，它每次重启把用户设的
// 通过分数线清零）。所以这里判的是**集合相等**：扫出来的和登记过的一条都不能差。
func TestStartupDataRewritesAreGuarded(t *testing.T) {
	src := readDatasource(t)
	scanned := map[string]bool{}
	sigRe := regexp.MustCompile(`(?m)^func \(ds \*DataStore\) (\w+)\(`)
	for _, loc := range sigRe.FindAllStringSubmatchIndex(src, -1) {
		name := src[loc[2]:loc[3]]
		if updateTableRe.MatchString(goFuncBodyAt(t, src, loc[0])) {
			scanned[name] = true
		}
	}
	if len(scanned) < 4 {
		t.Fatalf("只扫到 %d 个会改存量数据的方法，扫描本身不可信（登记过 %d 个）", len(scanned), len(startupDataRewrites))
	}
	for name := range scanned {
		if _, ok := startupDataRewrites[name]; !ok {
			t.Fatalf("%s 在启动时 UPDATE 存量数据却没登记守卫写法：要么给它加『只跑一次』的条件并登记，要么在这里写清凭什么每次跑都对", name)
		}
	}
	for name, idioms := range startupDataRewrites {
		body := goFuncBody(t, src, name)
		if !scanned[name] {
			t.Fatalf("登记册里的 %s 现在函数体里找不到 `UPDATE <表> SET`：要么改名/删掉了，要么 SQL 写法变了，登记册要同步", name)
		}
		if !containsAny(body, idioms) {
			t.Fatalf("%s 的函数体里找不到守卫写法 %v（这条回填会重跑，或在用户数据上重新命中）", name, idioms)
		}
	}
}

