package kb_test

// 判据 A6 的**真服务端**那一半：同一目录跑两次，Qdrant 点数不变、台账不增行；
// 改小一篇后重灌，被删掉的尾部块不再召得回。
//
// 为什么 A6 原来那格（`kb/ingest_test.go` 的 TestIngestFirstRunThenIdempotence）不够：
// 它跑在内存替身向量库上，替身按「点 id 相同就覆盖」实现——那条语义是**我写给替身的**，
// 不是 Qdrant 答给我的。A3 第一次真入库连着抓到四处「夹具与产品码共享同一个假想形状」
// （索引请求体的键名、集合信息少一层 config、upsert 的方法、delete 回包里的 deleted 计数），
// 说明这一族的 httptest 判据结构性地看不见「服务端根本不是那么回事」。
// 幂等与按篇删除恰好只有真服务端能证。
//
// 开闸：`MOWEN_KB_A6=1 go test ./internal/kb -run '^TestA6Real' -v`。
// 闸开着却缺模型/缺 Qdrant ⇒ Fatalf（静默 skip 等于这条判据从未存在）。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	"github.com/mowen/mowen-go/src/internal/kb"
	_ "github.com/mowen/mowen-go/src/internal/kb/gemma"
	_ "github.com/mowen/mowen-go/src/internal/kb/qdrant"
)

const a6EnvGate = "MOWEN_KB_A6"

// a6Para 造一段约 560 字的中文段落，末尾带一枚全库唯一的标记词。
//
// 为什么必须这么长：出厂切块是 600 字（重叠 80 ⇒ 单段上限 520），一段装得下两段就切不出两块，
// 「尾部块被删掉了」这件事在块数上根本看不见。每段恰好独占一块，删段才等于删块。
func a6Para(tag string, i int) string {
	filler := "这一段的正文只是用来把长度推到一块之外的中文说明文字，它不承担检索语义，"
	out := fmt.Sprintf("这是 %s 的第 %d 段，段内有唯一词 %s_tail_%d。", tag, i, tag, i)
	for len([]rune(out)) < 560 {
		out += filler
	}
	return out + "\n\n"
}

func a6Doc(tag string, paras int) string {
	body := "# " + strings.ToUpper(tag) + "\n\n"
	for i := 1; i <= paras; i++ {
		body += a6Para(tag, i)
	}
	return body
}

type a6Env struct {
	svc *kb.Service
	dir string
}

// newA6Env 起一份真链路环境：真模型 + 真 Qdrant + 真 SQLite + 一个放了三篇文档的临时目录。
// 集合名按用途分开，几格之间不会互相踩到点数。
func newA6Env(t *testing.T, suffix string) *a6Env {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatalf("建测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	if _, e := ds.DB().Exec(`INSERT INTO workers(id,name,created_at,updated_at) VALUES('w1','worker-w1',1000,1000)`); e != nil {
		t.Fatalf("建 worker 行失败: %v", e)
	}
	dir := t.TempDir()
	for _, d := range []struct {
		name  string
		paras int
	}{{"a-alpha.md", 3}, {"b-beta.md", 2}, {"c-gamma.md", 2}} {
		if err := os.WriteFile(filepath.Join(dir, d.name), []byte(a6Doc(strings.TrimSuffix(d.name, ".md"), d.paras)), 0o644); err != nil {
			t.Fatalf("写测试文档 %s 失败: %v", d.name, err)
		}
	}
	cfg := kb.DefaultConfig()
	cfg.Collection = fmt.Sprintf("mowen_kb_a6_%s_c%d", suffix, cfg.ChunkChars)
	cfg.DefaultMinScore = 0.01
	svc := kb.NewService(cfg, kb.NewSqliteMeta(ds.DB(), nil))
	t.Cleanup(func() { _ = svc.Close() })
	if ok, why := svc.Ready(); !ok {
		t.Fatalf("开闸了却跑不了真链路：%s", why)
	}
	return &a6Env{svc: svc, dir: dir}
}

func (e *a6Env) mustCount(t *testing.T, kbID string) int {
	t.Helper()
	n, err := e.svc.Store().Count(context.Background(), kbID)
	if err != nil {
		t.Fatalf("点数 = %v", err)
	}
	return n
}

// sumChunkCount 把台账里每篇的块数加起来——这是「向量库里应该有多少个点」的唯一账面出处。
func sumChunkCount(docs []*kb.Doc) int {
	n := 0
	for _, d := range docs {
		n += d.ChunkCount
	}
	return n
}

// TestA6RealIngestTwiceKeepsCounts 第二轮必须一个都不动：账面全零、点数与台账行数一字不差。
func TestA6RealIngestTwiceKeepsCounts(t *testing.T) {
	if os.Getenv(a6EnvGate) != "1" {
		t.Skipf("A6 的真服务端那一半要真模型 + 真 Qdrant，只在显式开闸时跑：%s=1 go test ./internal/kb -run '^TestA6Real' -v", a6EnvGate)
	}
	ctx := context.Background()
	e := newA6Env(t, "twice")

	base, first, err := e.svc.Ingest(ctx, "w1", "a6", e.dir)
	if err != nil {
		t.Fatalf("第一轮入库失败: %v", err)
	}
	if first.Added != 3 || first.Failed != 0 || first.Skipped != 0 {
		t.Fatalf("第一轮账面 = added %d / failed %d / skipped %d，期望 3 / 0 / 0",
			first.Added, first.Failed, first.Skipped)
	}
	docs1, err := e.svc.Meta().ListDocs(ctx, base.ID)
	if err != nil {
		t.Fatalf("读台账文档行失败: %v", err)
	}
	points1 := e.mustCount(t, base.ID)
	if points1 == 0 || len(docs1) != 3 {
		t.Fatalf("第一轮就没真写进去：点数 %d、台账 %d 行", points1, len(docs1))
	}
	if points1 != sumChunkCount(docs1) {
		t.Fatalf("点数 %d 与台账块数之和 %d 不符：有一批 upsert 没落到库里", points1, sumChunkCount(docs1))
	}

	base2, second, err := e.svc.Ingest(ctx, "w1", "a6", e.dir)
	if err != nil {
		t.Fatalf("第二轮入库失败: %v", err)
	}
	if base2.ID != base.ID {
		t.Errorf("同一 worker 同名库换了 id（%s → %s）：幂等的根就是它不变", base.ID, base2.ID)
	}
	if second.Added != 0 || second.Updated != 0 || second.Failed != 0 || second.Pruned != 0 {
		t.Errorf("第二轮账面 = added %d / updated %d / failed %d / pruned %d，期望全 0（增量按内容哈希判定无需重灌）",
			second.Added, second.Updated, second.Failed, second.Pruned)
	}
	if second.Unchanged != 3 {
		t.Errorf("第二轮 unchanged = %d，期望 3", second.Unchanged)
	}
	points2 := e.mustCount(t, base.ID)
	if points2 != points1 {
		t.Errorf("第二轮点数从 %d 变成 %d：重灌翻倍＝点 id 不是确定性的，upsert 没覆盖", points1, points2)
	}
	docs2, err := e.svc.Meta().ListDocs(ctx, base.ID)
	if err != nil {
		t.Fatalf("读台账文档行失败: %v", err)
	}
	if len(docs2) != len(docs1) {
		t.Fatalf("文档表从 %d 行增到 %d 行（同一篇被记了两次）", len(docs1), len(docs2))
	}
	for i := range docs2 {
		if docs2[i].ID != docs1[i].ID || docs2[i].ContentHash != docs1[i].ContentHash {
			t.Errorf("第 %d 行的 id/哈希漂了：%s/%s → %s/%s",
				i, docs1[i].ID, docs1[i].ContentHash[:8], docs2[i].ID, docs2[i].ContentHash[:8])
		}
	}
}

// TestA6RealReingestDropsStaleTail 改小一篇（删掉尾部两段）后重灌：
// 旧尾部必须从向量库里消失——只 upsert 不先删，尾块会继续被召回，那是已经不存在的内容。
//
// 这一格同时是 DeleteByDoc 那一份请求形状的真机验收：删的范围由 (kb_id, doc_id) 两把键锁死，
// 删错了别的篇目会在这里露出来（整库点数对不上 + 别篇的唯一词召不回）。
func TestA6RealReingestDropsStaleTail(t *testing.T) {
	if os.Getenv(a6EnvGate) != "1" {
		t.Skipf("A6 的真服务端那一半要真模型 + 真 Qdrant，只在显式开闸时跑：%s=1 go test ./internal/kb -run '^TestA6Real' -v", a6EnvGate)
	}
	ctx := context.Background()
	e := newA6Env(t, "stale")

	base, _, err := e.svc.Ingest(ctx, "w1", "a6", e.dir)
	if err != nil {
		t.Fatalf("第一轮入库失败: %v", err)
	}
	points1 := e.mustCount(t, base.ID)
	if points1 < 7 {
		t.Fatalf("第一轮点数 %d 少于预期（三篇各 3/2/2 段，段段独占一块）", points1)
	}
	if hits := e.search(t, base.ID, "唯一词 a-alpha_tail_3"); !containsMarker(hits, "a-alpha_tail_3") {
		t.Fatalf("删之前那一段本来就召不回，这一格量不到「删了尾块」：top5=%s", markerList(hits))
	}

	alpha := filepath.Join(e.dir, "a-alpha.md")
	if err := os.WriteFile(alpha, []byte(a6Doc("a-alpha", 1)), 0o644); err != nil {
		t.Fatalf("改小文档失败: %v", err)
	}
	_, res, err := e.svc.Ingest(ctx, "w1", "a6", e.dir)
	if err != nil {
		t.Fatalf("第二轮入库失败: %v", err)
	}
	if res.Updated != 1 || res.Unchanged != 2 {
		t.Errorf("第二轮账面 = updated %d / unchanged %d，期望 1 / 2", res.Updated, res.Unchanged)
	}
	points2 := e.mustCount(t, base.ID)
	docs2, err := e.svc.Meta().ListDocs(ctx, base.ID)
	if err != nil {
		t.Fatalf("读台账文档行失败: %v", err)
	}
	if want := sumChunkCount(docs2); points2 != want {
		t.Errorf("重灌后点数 %d 与台账块数之和 %d 不符——差值就是留在库里的陈旧尾块", points2, want)
	}
	if points2 >= points1 {
		t.Errorf("删了两段，点数却没少（%d → %d）：按篇删除没真删掉", points1, points2)
	}
	if hits := e.search(t, base.ID, "唯一词 a-alpha_tail_3 在哪一段"); containsMarker(hits, "a-alpha_tail_3") {
		t.Errorf("已不存在的尾块仍被召回：%s（重灌只覆盖不删除，尾部会永久留在库里）", markerList(hits))
	}
	// 别篇不许被波及：删的是这一篇，另外两篇的唯一词照旧召得回。
	for _, marker := range []string{"b-beta_tail_2", "c-gamma_tail_2"} {
		if hits := e.search(t, base.ID, "唯一词 "+marker); !containsMarker(hits, marker) {
			t.Errorf("改动 a-alpha 之后，%s 召不回了（top5=%s）——删除范围没锁到这一篇",
				marker, markerList(hits))
		}
	}
}

func (e *a6Env) search(t *testing.T, kbID, query string) []kb.Hit {
	t.Helper()
	hits, err := e.svc.Search(context.Background(), kbID, query, 5, 0)
	if err != nil {
		t.Fatalf("检索 %q 失败: %v", query, err)
	}
	return hits
}

// containsMarker 判断召回里是否有某块的正文真的带着这枚唯一词（比对的是落库的 payload.text，
// 不是分数——分数只说明它排第几，说明不了它是不是那一段）。
func containsMarker(hits []kb.Hit, marker string) bool {
	for _, h := range hits {
		if strings.Contains(h.Payload.Text, marker) {
			return true
		}
	}
	return false
}

func markerList(hits []kb.Hit) string {
	parts := make([]string, 0, len(hits))
	for _, h := range hits {
		parts = append(parts, fmt.Sprintf("%s:%.3f", h.Payload.SourceName, h.Score))
	}
	return strings.Join(parts, ", ")
}
