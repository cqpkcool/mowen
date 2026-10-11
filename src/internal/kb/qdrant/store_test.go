package qdrant

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// 这一份钉的是五个端点的**请求形状**与**状态码语义**。
//
// 理由和 rest_test.go 同一句：形状错的代价不对称。写歪一个字段，Qdrant 大多不会拒绝，
// 而是按它自己的默认值接住——症状是「召回能用，但过滤没生效」「集合建成了 256 维」
// 「重灌把别人的文档带走了」，每一样都要跑很久才看得出来。
//
// 但这句话漏了另一半，而另一半是 A3 第一次真入库时代偿出来的：**键名**写错时服务端会 400 拒掉
// （payload 索引那一份请求体早期写成 `field`/`data_type`，真机答「missing field `field_name`」）。
// 这一类 httptest 抓不住——夹具是按同一个错写法断言的，两边一起错就一直绿。
// 所以凡是钉请求体键名的格子，都按**整份键集合**比（多余一枚旧键也算红），并且值必须来自实测而不是印象。

const testCollection = "mowen_kb_test"

// newTestStore 造一个指向假服务端的 Store；探测由 rest_test.go 那几格单独管，这里直接记成就绪。
func newTestStore(t *testing.T, f *fakeQdrant, tweak func(*kb.Config)) *Store {
	t.Helper()
	c := kb.Config{QdrantBaseURL: f.url(), Collection: testCollection}
	if tweak != nil {
		tweak(&c)
	}
	r, err := newRest(c.QdrantBaseURL, c.QdrantAPIKey)
	if err != nil {
		t.Fatalf("newRest = %v", err)
	}
	r.ready = true
	return &Store{cfg: c, r: r}
}

func readyzOK(f *fakeQdrant) {
	f.script("GET /readyz", fakeReply{http.StatusOK, `{"title":"qdrant"}`})
}

func collectionGetReply(size int, distance string) fakeReply {
	body := fmt.Sprintf(`{"result":{"config":{"params":{"vectors":{"size":%d,"distance":%q}}}}}`, size, distance)
	return fakeReply{http.StatusOK, body}
}

// realCollectionGetBody 是本机 qdrant 1.19.2 上 `GET /collections/<一个真建过的库>` 的原样回包
// （只删了与判据无关的字段，键路径一字未动）。
//
// 为什么要有这一份而不是只用上面那人写的：夹具曾经写的是 `{"result":{"params":{...}}}`，
// 产品码照同一个错路径解析，两边一起错就一直绿；真服务端答的是 `result.config.params`，
// 于是 Size 安静地读成 0，每次入库都报「库里是 0 维」。**回包形状必须由真回包钉一次**，
// 人写的那份只负责给各格摆状态。
const realCollectionGetBody = `{"status":"ok","result":{"status":"green","indexed_vectors_count":0,"points_count":0,"segments_count":8,"config":{"params":{"vectors":{"size":768,"distance":"Cosine"},"shard_number":1},"hnsw_config":{"m":16,"ef_construct":100,"full_scan_threshold":10000,"max_indexing_threads":0,"on_disk":false}},"payload_schema":{"kb_id":{"data_type":"keyword","points":0}}}}`

// ---- 请求体的取值器（越界即 Fatal：断言不能拿零值假装通过）----

func asMap(t *testing.T, v any, where string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s = %T，期望 JSON 对象（%v）", where, v, v)
	}
	return m
}

func asSlice(t *testing.T, v any, where string) []any {
	t.Helper()
	s, ok := v.([]any)
	if !ok {
		t.Fatalf("%s = %T，期望 JSON 数组（%v）", where, v, v)
	}
	return s
}

func dig(t *testing.T, m map[string]any, keys ...string) any {
	t.Helper()
	var cur any = m
	for i, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("取 %v 时在第 %d 层遇到 %T，路径断了", keys, i, cur)
		}
		cur, ok = mm[k]
		if !ok {
			t.Fatalf("取 %v 时缺字段 %q（这一层是 %v）", keys, k, mm)
		}
	}
	return cur
}

func asFloat(t *testing.T, v any, where string) float64 {
	t.Helper()
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("%s = %T(%v)，期望数字", where, v, v)
	}
	return f
}

func asStr(t *testing.T, v any, where string) string {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s = %T(%v)，期望字符串", where, v, v)
	}
	return s
}

func asBool(t *testing.T, v any, where string) bool {
	t.Helper()
	b, ok := v.(bool)
	if !ok {
		t.Fatalf("%s = %T(%v)，期望布尔", where, v, v)
	}
	return b
}

// filterMust 取 filter.must 数组，顺带证明它只有 key/match 这一种形状。
func filterMust(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw := asSlice(t, dig(t, body, "filter", "must"), "filter.must")
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m := asMap(t, item, "filter.must[i]")
		key := asStr(t, m["key"], "must[i].key")
		match := asMap(t, m["match"], "must[i].match")
		if _, ok := match["value"]; !ok {
			t.Fatalf("must[%s] 的 match 里没有 value：%v（Qdrant 会把它当全量匹配，过滤等于没做）", key, match)
		}
		out = append(out, m)
	}
	return out
}

func mustKeys(t *testing.T, body map[string]any) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, m := range filterMust(t, body) {
		match := asMap(t, m["match"], "match")
		got[asStr(t, m["key"], "key")] = asStr(t, match["value"], "match.value")
	}
	return got
}

// sortedKeys 把一份请求体的顶层键名排好序吐出来，给「键集合必须恰好是这几个」那种判据用。
func sortedKeys(body map[string]any) []string {
	out := make([]string, 0, len(body))
	for k := range body {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- EnsureCollection ----

// TestEnsureCollectionCreatesThenIndexes 404 那支的完整形状：建集合体里的 size 来自嵌入引擎、
// distance 必须是 Cosine（minScore 的口径来自它），随后给 kb_id 建 keyword 索引。
func TestEnsureCollectionCreatesThenIndexes(t *testing.T) {
	f := newFakeQdrant(t)
	f.script("GET /collections/"+testCollection, fakeReply{http.StatusNotFound, `{"status":{"error":"not found"}}`})
	s := newTestStore(t, f, nil)
	mustT(t, "EnsureCollection", s.EnsureCollection(context.Background(), 768))

	gets := f.callsOf("GET /collections/" + testCollection)
	if len(gets) != 1 {
		t.Fatalf("存在性探测发了 %d 次：%v", len(gets), f.allCalls())
	}
	creates := f.callsOf("PUT /collections/" + testCollection)
	if len(creates) != 1 {
		t.Fatalf("建集合请求 %d 次，期望 1：%v", len(creates), f.allCalls())
	}
	body := f.bodyJSON("PUT /collections/"+testCollection, 0)
	vectors := asMap(t, dig(t, body, "vectors"), "vectors")
	if got := asFloat(t, vectors["size"], "vectors.size"); got != 768 {
		t.Errorf("建集合的维度 = %v，期望 768（必须由引擎给出的 dim 决定）", vectors["size"])
	}
	if got := asStr(t, vectors["distance"], "vectors.distance"); !strings.EqualFold(got, "Cosine") {
		t.Errorf("距离度量 = %q，期望 Cosine", got)
	}
	indexes := f.callsOf("PUT /collections/" + testCollection + "/index")
	if len(indexes) != 1 {
		t.Fatalf("kb_id 索引没建：calls=%v", f.allCalls())
	}
	idx := f.bodyJSON("PUT /collections/"+testCollection+"/index", 0)
	// 键名集合按本机 Qdrant 1.19.2 实测的形状钉死，而且带**多余键**的那一半：
	// 早期这里断言的是 idx["field"]/idx["data_type"]——夹具与产品码共享同一个错写法，
	// 真服务端答的是「missing field `field_name`」，单测却一路绿，直到 A3 第一次真入库才炸。
	// 只比对两个值的判据抓不到「加了一枚旧键、新键也在」，所以按整份键集合比。
	if got := sortedKeys(idx); strings.Join(got, ",") != "field_name,field_schema" {
		t.Errorf("索引请求体的键集合 = %v，期望 [field_name,field_schema]（多一枚旧键 `field`/`data_type` 服务端就 400）", got)
	}
	if got := asStr(t, idx["field_name"], "index.field_name"); got != "kb_id" {
		t.Errorf("索引字段 = %q，期望 kb_id（按库过滤是这块的默认查询形状）", got)
	}
	if got := asStr(t, idx["field_schema"], "index.field_schema"); got != "keyword" {
		t.Errorf("索引类型 = %q，期望 keyword", got)
	}
	// 顺序也是契约：索引挂在集合上，先建索引会 404。
	if creates[0].path != "/collections/"+testCollection {
		t.Errorf("建集合路径 = %q", creates[0].path)
	}
}

// TestEnsureCollectionKeepsExistingCollection 已存在且维度对：只补索引，绝不再 PUT 集合。
func TestEnsureCollectionKeepsExistingCollection(t *testing.T) {
	f := newFakeQdrant(t)
	f.script("GET /collections/"+testCollection, collectionGetReply(768, "Cosine"))
	s := newTestStore(t, f, nil)
	mustT(t, "EnsureCollection", s.EnsureCollection(context.Background(), 768))
	if n := f.n("PUT /collections/" + testCollection); n != 0 {
		t.Errorf("已存在的集合被又 PUT 了一次（%d 回）：%v", n, f.allCalls())
	}
	if n := f.n("PUT /collections/" + testCollection + "/index"); n != 1 {
		t.Errorf("索引没补（幂等重建的那一半丢了）：%v", f.allCalls())
	}
}

// TestEnsureCollectionParsesRealQdrantReply 拿**真回包**量这条解析路径（不是拿人写的夹具量）。
//
// 两半都要：768 那一份证「读得出来、维度对得上就不再 PUT 集合」，512 那一份证读出来的数是回包里
// 那个 768 而不是零值——解析路径写错时 Size 会安静地留 0，症状恰好是「库里是 0 维」那句假报错。
func TestEnsureCollectionParsesRealQdrantReply(t *testing.T) {
	t.Run("维度对得上", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /collections/"+testCollection, fakeReply{http.StatusOK, realCollectionGetBody})
		s := newTestStore(t, f, nil)
		mustT(t, "EnsureCollection", s.EnsureCollection(context.Background(), 768))
		if n := f.n("PUT /collections/" + testCollection); n != 0 {
			t.Errorf("真回包被读成维度不符，于是去重建集合了（%d 回）：%v", n, f.allCalls())
		}
	})
	t.Run("维度对不上时报的是回包里那个数", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /collections/"+testCollection, fakeReply{http.StatusOK, realCollectionGetBody})
		s := newTestStore(t, f, nil)
		err := s.EnsureCollection(context.Background(), 512)
		if err == nil {
			t.Fatal("库里 768、引擎 512，必须报错")
		}
		if !strings.Contains(err.Error(), "库里是 768") {
			t.Errorf("报错没读出真维度（解析路径写错时这里会是 0）：%v", err)
		}
	})
	t.Run("回包里读不出维度", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /collections/"+testCollection, fakeReply{http.StatusOK, `{"result":{"params":{"vectors":{"size":768}}}}`})
		s := newTestStore(t, f, nil)
		err := s.EnsureCollection(context.Background(), 768)
		if err == nil || !strings.Contains(err.Error(), "读不出向量维度") {
			t.Errorf("旧形状（少一层 config）必须报「读不出维度」，而不是伪装成 0 维冲突：%v", err)
		}
	})
}

// TestEnsureCollectionRefusesDimAndDistanceMismatch 是 §4.3 明令禁止那条的执行者：
// 维度不符时报错而不是截断/重建。PUT 一次都不许发——那等于把整库向量抹了，而它在 Qdrant 侧不可逆。
func TestEnsureCollectionRefusesDimAndDistanceMismatch(t *testing.T) {
	cases := []struct {
		name         string
		storedDim    int
		storedDist   string
		wantDim      int
		wantContains []string
	}{
		{"库里的维度比引擎小", 256, "Cosine", 768,
			[]string{"256", "768", testCollection, "ai.kb.collection"}},
		{"库里的维度比引擎大", 1024, "Cosine", 768,
			[]string{"1024", "768", testCollection}},
		{"距离度量不是 Cosine", 768, "Euclid", 768,
			[]string{"Euclid", "Cosine", testCollection}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeQdrant(t)
			f.script("GET /collections/"+testCollection, collectionGetReply(c.storedDim, c.storedDist))
			s := newTestStore(t, f, nil)
			err := s.EnsureCollection(context.Background(), c.wantDim)
			if err == nil {
				t.Fatalf("期望报错，实际 nil（calls=%v）", f.allCalls())
			}
			for _, want := range c.wantContains {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("错误文案少了 %q：%v", want, err)
				}
			}
			for _, forbidden := range []string{"PUT /collections/" + testCollection,
				"PUT /collections/" + testCollection + "/index",
				"DELETE /collections/" + testCollection} {
				if n := f.n(forbidden); n != 0 {
					t.Errorf("维度/度量不符时发出了 %s（%d 次）——报错就该只报错：%v", forbidden, n, f.allCalls())
				}
			}
			if kb.IsUnavailable(err) {
				t.Errorf("这是配置/数据形状问题，不该报成「环境未就位」：%v", err)
			}
		})
	}

	t.Run("距离为空串按未知放过", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /collections/"+testCollection, collectionGetReply(768, ""))
		s := newTestStore(t, f, nil)
		// 老版本 Qdrant 的集合信息里可能不带 distance 字段：缺字段不等于度量不符，
		// 拿它报错会让一次正常的存量库升级变成「知识库突然不可用」。
		mustT(t, "EnsureCollection", s.EnsureCollection(context.Background(), 768))
	})
}

// TestEnsureCollectionAcceptsConcurrentCreate 409 = 另一个入库任务刚建好它，目标状态已达成。
//
// 整张表把「哪些状态算目标达成」逐条量一遍：这些码来自不同版本的服务端与不同分支
// （新建 201、acknowledged 202、冲突 409），少认一个就把一次成功的建集合报成失败，
// 而多认一个（把 400 也当前已存在）会让真正写错的请求静默通过。
func TestEnsureCollectionAcceptsConcurrentCreate(t *testing.T) {
	for _, code := range []int{http.StatusOK, http.StatusCreated, http.StatusConflict} {
		t.Run(fmt.Sprint("create-", code), func(t *testing.T) {
			f := newFakeQdrant(t)
			f.script("GET /collections/"+testCollection, fakeReply{http.StatusNotFound, `{}`})
			f.script("PUT /collections/"+testCollection, fakeReply{code, `{"status":{"error":"already exists"}}`})
			s := newTestStore(t, f, nil)
			mustT(t, "EnsureCollection", s.EnsureCollection(context.Background(), 768))
			if n := f.n("PUT /collections/" + testCollection + "/index"); n != 1 {
				t.Errorf("建集合返回 %d 后没接着建索引：%v", code, f.allCalls())
			}
		})
	}
	for _, code := range []int{http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusConflict} {
		t.Run(fmt.Sprint("index-", code), func(t *testing.T) {
			f := newFakeQdrant(t)
			f.script("GET /collections/"+testCollection, collectionGetReply(768, "Cosine"))
			f.script("PUT /collections/"+testCollection+"/index", fakeReply{code, `{}`})
			s := newTestStore(t, f, nil)
			mustT(t, "EnsureCollection", s.EnsureCollection(context.Background(), 768))
		})
	}
}

// TestEnsureCollectionReportsRealFailures 建集合/建索引收到真正的坏状态码时必须报错停下，
// 并且不许继续往下发（在半套集合上建索引，症状是之后每次召回都 404）。
func TestEnsureCollectionReportsRealFailures(t *testing.T) {
	t.Run("建集合 400 报错且不建索引", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /collections/"+testCollection, fakeReply{http.StatusNotFound, `{}`})
		f.script("PUT /collections/"+testCollection, fakeReply{http.StatusBadRequest, `{"status":{"error":"集合名非法"}}`})
		s := newTestStore(t, f, nil)
		err := s.EnsureCollection(context.Background(), 768)
		if err == nil {
			t.Fatal("400 被当成了成功")
		}
		for _, want := range []string{"400", "集合名非法"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("文案少了 %q：%v", want, err)
			}
		}
		if n := f.n("PUT /collections/" + testCollection + "/index"); n != 0 {
			t.Errorf("集合没建起来还去建索引 %d 次：%v", n, f.allCalls())
		}
	})
	t.Run("建索引 403 报错", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /collections/"+testCollection, collectionGetReply(768, "Cosine"))
		f.script("PUT /collections/"+testCollection+"/index", fakeReply{http.StatusForbidden, `{"status":"no perms"}`})
		s := newTestStore(t, f, nil)
		if err := s.EnsureCollection(context.Background(), 768); err == nil {
			t.Fatal("索引 403 被吞了：按库过滤从此没有索引，规模一上来就整体变慢，而没人看得见")
		} else if !strings.Contains(err.Error(), "403") {
			t.Errorf("文案少了状态码：%v", err)
		}
	})
	t.Run("存在性探测本身失败就停下", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /collections/"+testCollection, fakeReply{http.StatusForbidden, `{}`})
		s := newTestStore(t, f, nil)
		if err := s.EnsureCollection(context.Background(), 768); err == nil {
			t.Fatal("403 探测却继续往下走")
		}
		if f.n("PUT /collections/"+testCollection) != 0 {
			t.Errorf("探测失败后还去 PUT：%v", f.allCalls())
		}
	})
}

// TestEnsureCollectionRejectsIllegalArgs 非法维度与非法集合名都必须一个请求都不发。
//
// 集合名是拼进 URL 的：带 '/' 或空格的名字会把路径切歪，打到别的端点上返回 404，
// 而文案会说「集合不存在」——于是人去建集合，真正的原因（名字非法）永远看不见。
func TestEnsureCollectionRejectsIllegalArgs(t *testing.T) {
	for _, dim := range []int{0, -1} {
		f := newFakeQdrant(t)
		s := newTestStore(t, f, nil)
		if err := s.EnsureCollection(context.Background(), dim); err == nil {
			t.Fatalf("dim=%d 期望报错", dim)
		}
		if f.total() != 0 {
			t.Errorf("dim=%d 却发出了请求：%v（维度非法时连探测都不该做）", dim, f.allCalls())
		}
	}
	for _, c := range []struct {
		name        string
		collection  string
		unavailable bool
	}{
		{"集合名为空＝未配置", "", true},
		{"含斜杠", "a/b", false},
		{"含问号", "a?b=1", false},
		{"含空格", "a b", false},
		{"含制表符", "a\tb", false},
		{"含井号", "a#b", false},
		{"含与号", "a&b", false},
	} {
		f := newFakeQdrant(t)
		s := newTestStore(t, f, func(cfg *kb.Config) { cfg.Collection = c.collection })
		err := s.EnsureCollection(context.Background(), 768)
		if err == nil {
			t.Fatalf("集合名 %q 竟然通过了校验", c.collection)
		}
		if got := kb.IsUnavailable(err); got != c.unavailable {
			t.Errorf("集合名 %q 的 IsUnavailable = %v，期望 %v（未配置才是「环境没就位」，非法字符是调用方 bug）",
				c.collection, got, c.unavailable)
		}
		if f.total() != 0 {
			t.Errorf("集合名 %q 被拒之前已经发出了请求：%v", c.collection, f.allCalls())
		}
	}
	t.Run("首尾空白不是非法字符", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script("GET /collections/"+testCollection, collectionGetReply(768, "Cosine"))
		s := newTestStore(t, f, func(cfg *kb.Config) { cfg.Collection = "  " + testCollection + "  " })
		mustT(t, "带空白的集合名", s.EnsureCollection(context.Background(), 768))
	})
}

// ---- Upsert ----

func testPoints(n int) []kb.Point {
	out := make([]kb.Point, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, kb.Point{
			ID:     fmt.Sprintf("00000000-0000-4000-8000-%012d", i),
			Vector: []float32{float32(i), 0.5, -0.25},
			Payload: kb.Payload{
				KBID: "kb-1", DocID: fmt.Sprintf("d-%d", i/10), SourcePath: `D:\docs\a.md`,
				SourceName: "a.md", ChunkIdx: i, Text: fmt.Sprintf("第 %d 块正文", i), UpdatedAt: int64(1000 + i),
			},
		})
	}
	return out
}

// TestUpsertBatchesAndWireShape 分批上限与点的 wire 形状。
//
// wire 形状里 payload 是**嵌在 "payload" 键下**的：这是 Qdrant upsert 的格式，
// 摊平进顶层会被服务端忽略掉整组业务字段（过滤与取回原文一起失效，且不报错）。
func TestUpsertBatchesAndWireShape(t *testing.T) {
	f := newFakeQdrant(t)
	s := newTestStore(t, f, nil)
	path := "PUT /collections/" + testCollection + "/points?wait=true"
	mustT(t, "Upsert", s.Upsert(context.Background(), testPoints(130)))

	calls := f.callsOf(path)
	if len(calls) != 3 {
		t.Fatalf("130 个点发了 %d 次（期望 ceil(130/%d)=3）：%v", len(calls), upsertBatch, f.allCalls())
	}
	seen := 0
	for i, c := range calls {
		// 每一批都必须是同一条 wait=true 的路径：漏掉 wait 的批次是异步落盘，
		// 函数返回时点还没进索引——下一句 Count 就会读出偏小的数。
		if want := "/collections/" + testCollection + "/points?wait=true"; c.path != want {
			t.Errorf("第 %d 批打到 %q，期望 %q", i, c.path, want)
		}
		items := asSlice(t, dig(t, f.bodyJSON(path, i), "points"), "points")
		want := upsertBatch
		if i == len(calls)-1 {
			want = 130 - upsertBatch*2
		}
		if len(items) != want {
			t.Errorf("第 %d 批 %d 个点，期望 %d", i, len(items), want)
		}
		seen += len(items)
	}
	if seen != 130 {
		t.Errorf("服务端一共收到 %d 个点，期望 130（丢了 %d）", seen, 130-seen)
	}

	first := asMap(t, asSlice(t, dig(t, f.bodyJSON(path, 0), "points"), "points")[0], "points[0]")
	if got := asStr(t, first["id"], "points[0].id"); got != "00000000-0000-4000-8000-000000000000" {
		t.Errorf("点 id = %q（必须是确定性推出的那一枚，重放才幂等）", got)
	}
	vec := asSlice(t, first["vector"], "points[0].vector")
	if len(vec) != 3 || asFloat(t, vec[1], "vector[1]") != 0.5 {
		t.Errorf("向量 = %v，期望原样三条", vec)
	}
	pl := asMap(t, first["payload"], "points[0].payload")
	for key, want := range map[string]any{
		"kb_id": "kb-1", "doc_id": "d-0", "source_path": `D:\docs\a.md`,
		"source_name": "a.md", "text": "第 0 块正文",
	} {
		if got := asStr(t, pl[key], "payload."+key); got != want {
			t.Errorf("payload.%s = %q，期望 %q", key, got, want)
		}
	}
	if got := asFloat(t, pl["chunk_idx"], "payload.chunk_idx"); got != 0 {
		t.Errorf("payload.chunk_idx = %v，期望 0", pl["chunk_idx"])
	}
	if got := asFloat(t, pl["updated_at"], "payload.updated_at"); got != 1000 {
		t.Errorf("payload.updated_at = %v，期望 1000（毫秒同一货币，不能落 0）", pl["updated_at"])
	}
	// 顶层不许多出业务字段：那是「摊平」那种写法留下的第二货币。
	for k := range first {
		switch k {
		case "id", "vector", "payload":
		default:
			t.Errorf("点对象顶层出现了多余字段 %q：%v", k, first)
		}
	}

	if err := s.Upsert(context.Background(), nil); err != nil {
		t.Errorf("空批次 = %v，期望无错（增量那一轮全是未变化时就是这样）", err)
	}
	if f.n(path) != 3 {
		t.Errorf("空批次还发出了写请求：%v", f.allCalls())
	}
}

func TestUpsertReportsServerFailure(t *testing.T) {
	f := newFakeQdrant(t)
	path := "PUT /collections/" + testCollection + "/points?wait=true"
	f.script(path, fakeReply{http.StatusBadRequest, `{"status":{"error":" Wrong dimension "}}`})
	s := newTestStore(t, f, nil)
	err := s.Upsert(context.Background(), testPoints(2))
	if err == nil {
		t.Fatal("400 被吞了")
	}
	for _, want := range []string{"400", "Wrong dimension", "/points?wait=true"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("写失败文案少了 %q：%v", want, err)
		}
	}
	if n := f.n(path); n != 1 {
		t.Errorf("400 重试了 %d 次，期望 1", n)
	}
}

// ---- DeleteByDoc ----

// TestDeleteByDocLocksBothKeys 删除范围必须由 (kb_id, doc_id) 两把键锁死。
//
// 少一层 must 的形态是「过滤退化成只按库」，于是重灌一篇会把整库的点带走，
// 而服务端回的是一句正常的完成确认，谁都不会报错。
//
// 这一格同时管**删前那一次计数**：本机 1.19.2 的 delete 回包没有 deleted 这一列
// （实测 `{"result":{"operation_id":7,"status":"completed"}}`），条数只能数出来。
// 计数若漏掉 doc_id，返回的就是整库条数挂在「这篇删了几条」上——一个看起来能量、
// 其实每次都大得离谱的假读数，所以两次的过滤都要验。
func TestDeleteByDocLocksBothKeys(t *testing.T) {
	f := newFakeQdrant(t)
	countPath := "POST /collections/" + testCollection + "/points/count"
	path := "POST /collections/" + testCollection + "/points/delete?wait=true"
	f.script(countPath, fakeReply{http.StatusOK, `{"result":{"count":3}}`})
	f.script(path, fakeReply{http.StatusOK, `{"result":{"operation_id":7,"status":"completed"}}`})
	s := newTestStore(t, f, nil)
	deleted, err := s.DeleteByDoc(context.Background(), "kb-1", "d-9")
	mustT(t, "DeleteByDoc", err)
	if deleted != 3 {
		t.Errorf("删除条数 = %d，期望 3（删前按同一份过滤数出来的那个数）", deleted)
	}
	m := mustKeys(t, f.bodyJSON(path, 0))
	if len(m) != 2 {
		t.Fatalf("must 只有 %d 条：%v（这篇之外的一切都不许被波及）", len(m), m)
	}
	if m["kb_id"] != "kb-1" || m["doc_id"] != "d-9" {
		t.Errorf("过滤条件 = %v，期望 kb_id=kb-1 且 doc_id=d-9", m)
	}
	cm := mustKeys(t, f.bodyJSON(countPath, 0))
	if cm["kb_id"] != "kb-1" || cm["doc_id"] != "d-9" {
		t.Errorf("删前计数的过滤 = %v，期望与删除同一份两把键（否则报出去的是整库条数）", cm)
	}
}

// TestDeleteByDocRefusesBlankDocID 空 doc_id 会把过滤条件降成「整库」，所以结构上拒掉。
//
// 这条不是防御想象的输入：DeleteByDoc 是这一族里唯一会**删数据**的方法，而它的调用方
// （ingest 的剪枝与重灌）拿的是台账里的 id。台账读歪一枚、传成空串，代价是整库向量清零，
// 且 SQLite 侧的哈希照旧前进——下一轮增量认为一切正常。
func TestDeleteByDocRefusesBlankDocID(t *testing.T) {
	for _, bad := range []string{"", "  ", "\t"} {
		f := newFakeQdrant(t)
		s := newTestStore(t, f, nil)
		n, err := s.DeleteByDoc(context.Background(), "kb-1", bad)
		if err == nil {
			t.Fatalf("doc_id=%q 竟然通过了", bad)
		}
		if n != 0 {
			t.Errorf("被拒的删除却返回了条数 %d", n)
		}
		if f.total() != 0 {
			t.Errorf("doc_id=%q 的请求已经发出去了：%v", bad, f.allCalls())
		}
		if !strings.Contains(err.Error(), "doc_id") {
			t.Errorf("错误文案没点名 doc_id：%v", err)
		}
	}
}

func TestDeleteByDocKeepsServerError(t *testing.T) {
	f := newFakeQdrant(t)
	path := "POST /collections/" + testCollection + "/points/delete?wait=true"
	f.script(path, fakeReply{http.StatusInternalServerError, `{"status":{"error":"wal 坏了"}}`})
	s := newTestStore(t, f, nil)
	if _, err := s.DeleteByDoc(context.Background(), "kb-1", "d-9"); err == nil {
		t.Fatal("500 被吞了")
	}
	if n := f.n(path); n != maxAttempts {
		t.Errorf("500 请求次数 = %d，期望 %d（删不掉却报成功，会让剪枝以为旧块已经没了）", n, maxAttempts)
	}
}

// TestDeletePointsSendsPointIDsUnderPointsKey 钉死按点删的请求体只有顶层一格 `points`、且值就是那批 id。
//
// 这一格是真机 e2e（块级删那一段）代偿出来的：Qdrant 的 /points/delete 把「显式点 id」那一列认作
// `points`，写成 `ids` 会被服务端当场 400 拒（本机 1.19.2 实测——`{"ids":[..]}`→400、点数纹丝不动；
// `{"points":[..]}`→200、点真被摘走）。为什么必须单钉：DeleteByDoc 走 {"filter":..}、SetPointPayload
// 走 {"points":..,"payload":..}，三条都往 /points 那一族上打，键名彼此看着像同义词，写错的那一支只有
// 真服务端拦得住——fakeStore.DeletePoints 直接吃 []string、压根不过这条 wire，夹具永远拦不住。
// 判据按整份顶层键集合比：只有 `ids`、多出 `ids`、或两把都写，都算红（与本文件开头那句「键名按整份键集合比」同源）。
func TestDeletePointsSendsPointIDsUnderPointsKey(t *testing.T) {
	f := newFakeQdrant(t)
	path := "POST /collections/" + testCollection + "/points/delete?wait=true"
	f.script(path, fakeReply{http.StatusOK, `{"result":{"operation_id":8,"status":"completed"}}`})
	s := newTestStore(t, f, nil)
	ids := []string{"11111111-2222-3333-4444-555555555555", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}
	deleted, err := s.DeletePoints(context.Background(), "kb-1", ids)
	mustT(t, "DeletePoints", err)
	if deleted != len(ids) {
		t.Errorf("返回条数 = %d，期望 %d（计数口径 = 传入的 id 数，与 docstring 那句一致）", deleted, len(ids))
	}
	body := f.bodyJSON(path, 0)
	if ks := strings.Join(sortedKeys(body), ","); ks != "points" {
		t.Fatalf("请求体顶层键集合 = [%s]，期望恰好只有 points（写成 ids 真服务端 400；两把都写也算红）", ks)
	}
	got := asSlice(t, body["points"], "body.points")
	if len(got) != len(ids) {
		t.Fatalf("points 数组长度 = %d，期望 %d：%v", len(got), len(ids), got)
	}
	for i, want := range ids {
		if g := asStr(t, got[i], "points[i]"); g != want {
			t.Errorf("points[%d] = %q，期望 %q（逐块删除点名的就是这几枚 id，错一位会删到别的块）", i, g, want)
		}
	}
}

// ---- Search / Count ----

// TestSearchBodyShape 召回请求的每个字段都是口径：limit=topK、score_threshold=minScore、
// with_payload=true（节点要把原文拼进提示词）、过滤只按 kb_id。
func TestSearchBodyShape(t *testing.T) {
	f := newFakeQdrant(t)
	path := "POST /collections/" + testCollection + "/points/query"
	f.script(path, fakeReply{http.StatusOK, `{"result":{"points":[
		{"score":0.91,"payload":{"kb_id":"kb-1","doc_id":"d-1","chunk_idx":2,"text":"命中的一批","source_path":"D:\\docs\\a.md","source_name":"a.md","updated_at":123}},
		{"score":0.72,"payload":{"kb_id":"kb-1","doc_id":"d-2","chunk_idx":0,"text":"第二条","source_path":"D:\\docs\\b.md","source_name":"b.md","updated_at":456}}
	]}}`})
	s := newTestStore(t, f, nil)
	hits, err := s.Search(context.Background(), "kb-1", []float32{0.1, 0.2, 0.3}, 7, 0.42)
	mustT(t, "Search", err)
	if len(hits) != 2 {
		t.Fatalf("召回 %d 条，期望 2", len(hits))
	}
	if hits[0].Score != 0.91 || hits[1].Payload.DocID != "d-2" {
		t.Errorf("信封没解对：%+v %+v", hits[0], hits[1])
	}
	if hits[0].Payload.Text != "命中的一批" || hits[0].Payload.ChunkIdx != 2 || hits[0].Payload.UpdatedAt != 123 {
		t.Errorf("正文字段丢了：%+v", hits[0].Payload)
	}

	body := f.bodyJSON(path, 0)
	vec := asSlice(t, body["query"], "query")
	if len(vec) != 3 || asFloat(t, vec[0], "query[0]") != 0.1 {
		t.Errorf("query = %v，期望原样的查询向量", vec)
	}
	if got := asFloat(t, body["limit"], "limit"); got != 7 {
		t.Errorf("limit = %v，期望 7（topK 走的是 limit 这个字段名）", body["limit"])
	}
	if got := asFloat(t, body["score_threshold"], "score_threshold"); got != 0.42 {
		t.Errorf("score_threshold = %v，期望 0.42（minScore 落在这里，别的字段服务端不认）", body["score_threshold"])
	}
	if asBool(t, dig(t, body, "with_payload"), "with_payload") != true {
		t.Error("with_payload 不是 true：召回回来的只有分数，节点拼不出提示词")
	}
	m := mustKeys(t, body)
	if len(m) != 1 || m["kb_id"] != "kb-1" {
		t.Errorf("过滤 = %v，期望只有 kb_id=kb-1（跨库召回会把别人的知识库当上下文）", m)
	}
}

// TestSearchDefaultsAndRefusals topK<=0 回落到 5；空向量直接拒且不发请求
// （发出去会打平全库，返回的是「最靠前的 N 条」这种看起来像结果的东西）。
func TestSearchDefaultsAndRefusals(t *testing.T) {
	f := newFakeQdrant(t)
	path := "POST /collections/" + testCollection + "/points/query"
	s := newTestStore(t, f, nil)
	for _, topK := range []int{0, -3} {
		if _, err := s.Search(context.Background(), "kb-1", []float32{1}, topK, 0); err != nil {
			t.Fatalf("topK=%d = %v", topK, err)
		}
		last := len(f.callsOf(path)) - 1
		body := f.bodyJSON(path, last)
		if got := asFloat(t, body["limit"], "limit"); got != 5 {
			t.Errorf("topK=%d 时 limit = %v，期望默认 5", topK, body["limit"])
		}
		// minScore 传 0 时也要把字段带上：服务端对「缺字段」和「阈值为 0」的处理一致，
		// 但请求体形状一致才让这一族的日志与 e2e 只有一种口径要认。
		if got := asFloat(t, body["score_threshold"], "score_threshold"); got != 0 {
			t.Errorf("minScore=0 时 score_threshold = %v，期望 0（缺字段＝把旋钮的缺席交给服务端猜）", body["score_threshold"])
		}
	}
	for _, empty := range [][]float32{nil, {}} {
		before := f.total()
		if _, err := s.Search(context.Background(), "kb-1", empty, 5, 0.3); err == nil {
			t.Error("空向量竟然成功了")
		}
		if f.total() != before {
			t.Errorf("空向量还是发了请求：%v", f.allCalls()[before:])
		}
	}
	t.Run("集合名非法时不发请求", func(t *testing.T) {
		g := newFakeQdrant(t)
		bad := newTestStore(t, g, func(cfg *kb.Config) { cfg.Collection = "bad/name" })
		if _, err := bad.Search(context.Background(), "kb-1", []float32{1}, 5, 0); err == nil {
			t.Error("非法集合名竟然检索了")
		} else if g.total() != 0 {
			t.Errorf("非法集合名发出了请求：%v", g.allCalls())
		}
	})
}

// TestSearchEmptyResultIsNotAnError 库里没有相关内容是完全正常的情况（判据 A4 的另一半）。
func TestSearchEmptyResultIsNotAnError(t *testing.T) {
	f := newFakeQdrant(t)
	f.script("POST /collections/"+testCollection+"/points/query", fakeReply{http.StatusOK, `{"result":{"points":[]}}`})
	s := newTestStore(t, f, nil)
	hits, err := s.Search(context.Background(), "kb-1", []float32{1}, 5, 0.9)
	mustT(t, "Search", err)
	if len(hits) != 0 {
		t.Fatalf("空库召回 %d 条：%+v", len(hits), hits)
	}
	if hits == nil {
		t.Error("返回 nil 切片：调用方 range 没事，但 len() 之外的判据会把它当「检索失败」")
	}
}

func TestCountUsesFilterAndEstimate(t *testing.T) {
	f := newFakeQdrant(t)
	path := "POST /collections/" + testCollection + "/points/count"
	f.script(path, fakeReply{http.StatusOK, `{"result":{"count":42}}`})
	s := newTestStore(t, f, nil)
	got, err := s.Count(context.Background(), "kb-1")
	mustT(t, "Count", err)
	if got != 42 {
		t.Errorf("Count = %d，期望 42", got)
	}
	body := f.bodyJSON(path, 0)
	if asBool(t, body["exact"], "exact") != false {
		t.Error("exact 不是 false：全库精确计数在几千条的量级上会把一次状态读取拖成秒级")
	}
	if m := mustKeys(t, body); m["kb_id"] != "kb-1" || len(m) != 1 {
		t.Errorf("计数过滤 = %v，期望只按 kb_id（整库计数会让每个库都显示同一堆数）", m)
	}
	if _, err := s.Count(context.Background(), "kb-1"); err != nil {
		t.Errorf("Count 失败：%v", err)
	}
}

// ---- ListByDoc ----

// realScrollPageBody 是本机 qdrant 1.19.2 上 `POST /collections/mowen_kb/points/scroll` 的原样回包
// （取自一篇真文档，只截了 text 的长度，键路径与顺序一字未动；原件在仓库外的
// scratch/kbmgmut/probe_a.json、probe_last.json）。
//
// 为什么必须由真回包钉而不是人写：这一份里三件事都是量出来才看到的——
// ① 点按 **id（UUID）字典序**回来，chunk_idx 是 [3,6] 这种乱序；
// ② 每页都带 next_page_offset（末页才是 null）；
// ③ 只有 with_payload:true 时回的点根本没有 vector 这一列。
// 夹具若按「服务端会按块序返回」写，产品码里那句排序就是死码，单测照绿，
// 面板上的「第 1 块 / 第 2 块」在真机上才是乱的。
const realScrollPageBody = `{"result":{"points":[` +
	`{"id":"00efdcd2-d168-4fd4-bebb-ae0cc54f3963","payload":{"kb_id":"kb-7742433be8786be7","doc_id":"d-7875a32e3e572f50","source_path":"D:\\dev\\kb-uploads\\需求文档.md","source_name":"需求文档.md","chunk_idx":3,"text":"5. 运行中某原子操作连续失败 N 次（默认 3）→ 局部降级重试一次。","updated_at":1759000000}},` +
	`{"id":"01987f04-1a2b-3c4d-5e6f-708090a0b0c0","payload":{"kb_id":"kb-7742433be8786be7","doc_id":"d-7875a32e3e572f50","source_path":"D:\\dev\\kb-uploads\\需求文档.md","source_name":"需求文档.md","chunk_idx":6,"text":"## 4. 流程 步骤一","updated_at":1759000001}}],` +
	`"next_page_offset":"19532d53-3a21-4ab1-bc3f-a4bf0e845a46"}}`

const scrollPath = "POST /collections/" + testCollection + "/points/scroll"

// TestListByDocScrollShapeAndPaging 请求形状 + 翻页货币：第一页不带 offset，第二页的 offset
// 必须正是上一页回包里的 next_page_offset；两页的点拼成一份完整清单。
//
// 键集合按整份比（多余一枚也算红）：scroll 端上「limit」「offset」写错名字时服务端不报错，
// 而是按默认值接住——默认页大小比 128 小得多，于是面板拿到一篇「只有前几块」的短清单，
// 而删除侧按台账的块数报「删了 N 块」，两边数不上。
func TestListByDocScrollShapeAndPaging(t *testing.T) {
	f := newFakeQdrant(t)
	page2 := `{"result":{"points":[
		{"id":"da88feda-1004-4805-a3bd-0f0511ea2d99","payload":{"kb_id":"kb-1","doc_id":"d-9","chunk_idx":37,"text":"最后一页的块","updated_at":2}}
	],"next_page_offset":null}}`
	f.script(scrollPath, fakeReply{http.StatusOK, realScrollPageBody}, fakeReply{http.StatusOK, page2})
	s := newTestStore(t, f, nil)
	pts, err := s.ListByDoc(context.Background(), "kb-1", "d-9")
	mustT(t, "ListByDoc", err)
	if len(pts) != 3 {
		t.Fatalf("取回 %d 块，期望 3（两页拼起来）：%+v", len(pts), pts)
	}
	if n := f.n(scrollPath); n != 2 {
		t.Errorf("发了 %d 次 scroll，期望 2（末页 next_page_offset 是 null，必须在那儿停）", n)
	}
	first := f.bodyJSON(scrollPath, 0)
	if got := sortedKeys(first); strings.Join(got, ",") != "filter,limit,with_payload" {
		t.Errorf("第一页请求体的顶层键 = %v，期望恰好 filter,limit,with_payload（多一枚旧键服务端会静默按默认值走）", got)
	}
	if _, ok := first["offset"]; ok {
		t.Errorf("第一页就带了 offset：%v（把上一页的游标带进第一页会跳过开头的块）", first["offset"])
	}
	if m := mustKeys(t, first); len(m) != 2 || m["kb_id"] != "kb-1" || m["doc_id"] != "d-9" {
		t.Errorf("过滤 = %v，期望 kb_id=kb-1 且 doc_id=d-9（少 doc_id 就是整库扫描的形状）", m)
	}
	if got := asFloat(t, first["limit"], "limit"); got != scrollPage {
		t.Errorf("limit = %v，期望 %d（与翻页上限一起决定这篇最多能读回多少块）", got, scrollPage)
	}
	if asBool(t, first["with_payload"], "with_payload") != true {
		t.Error("with_payload 不是 true：回来的只有 id，面板那一格正文就是空的")
	}
	second := f.bodyJSON(scrollPath, 1)
	if got := asStr(t, second["offset"], "offset"); got != "19532d53-3a21-4ab1-bc3f-a4bf0e845a46" {
		t.Errorf("第二页的 offset = %q，期望上一页回包里的 next_page_offset（拿错游标就是一直翻第一页）", got)
	}
}

// TestListByDocSortsByChunkIdxAndCarriesNoVector 真服务端按 UUID 回点（见 realScrollPageBody 的注释），
// 所以 [2,0,1] 这种乱序必须由实现类自己排成块序；面板的「第 1 块」拿的是数组下标，
// 不排就是把它显示成第 3 块。
//
// 「不取回向量」那一半由上面那格的请求体键集合钉（body 里只有 filter/limit/with_payload，
// 没有 with_vector）——这里不再断言 Point.Vector 为空，因为实现类从来没解析过那一列，
// 一条杀不掉的断言只是账面装饰。
func TestListByDocSortsByChunkIdxAndCarriesNoVector(t *testing.T) {
	f := newFakeQdrant(t)
	// 三页故意按倒序的 chunk_idx 回，且点 id 用另一种形状（无符号整数），验证两条都吃得下。
	f.script(scrollPath,
		fakeReply{http.StatusOK, `{"result":{"points":[{"id":7,"vector":[0.1,0.2],"payload":{"kb_id":"kb-1","doc_id":"d-9","chunk_idx":2,"text":"第 3 块"}}],"next_page_offset":"o1"}}`},
		fakeReply{http.StatusOK, `{"result":{"points":[{"id":3,"payload":{"kb_id":"kb-1","doc_id":"d-9","chunk_idx":0,"text":"第 1 块"}}],"next_page_offset":"o2"}}`},
		fakeReply{http.StatusOK, `{"result":{"points":[{"id":5,"payload":{"kb_id":"kb-1","doc_id":"d-9","chunk_idx":1,"text":"第 2 块"}}],"next_page_offset":null}}`})
	s := newTestStore(t, f, nil)
	pts, err := s.ListByDoc(context.Background(), "kb-1", "d-9")
	mustT(t, "ListByDoc", err)
	if len(pts) != 3 {
		t.Fatalf("取回 %d 块：%+v", len(pts), pts)
	}
	var idx []int
	var text []string
	for _, p := range pts {
		idx = append(idx, p.Payload.ChunkIdx)
		text = append(text, p.Payload.Text)
	}
	if idx[0] != 0 || idx[1] != 1 || idx[2] != 2 {
		t.Errorf("块序 = %v，期望 [0,1,2]（服务端按 UUID 回点，排序是实现类的责任）", idx)
	}
	if text[0] != "第 1 块" || text[2] != "第 3 块" {
		t.Errorf("正文跟着乱序了：%v（面板的块号取自下标，就会张冠李戴）", text)
	}
	if pts[0].ID != "3" || pts[1].ID != "5" {
		t.Errorf("整数点 id 没收成字符串：%q %q（别的写手建的同名集合用的就是整数 id）", pts[0].ID, pts[1].ID)
	}
}

// TestListByDocRefusesBlankDocID 与 DeleteByDoc 同一条款：空 doc_id 在 scroll 端就是整库扫描，
// 而且它不报错——返回的是「库里最靠前的那些块」，看起来完全像一篇文档的正文。
func TestListByDocRefusesBlankDocID(t *testing.T) {
	for _, bad := range []string{"", "  ", "\t"} {
		f := newFakeQdrant(t)
		s := newTestStore(t, f, nil)
		pts, err := s.ListByDoc(context.Background(), "kb-1", bad)
		if err == nil {
			t.Fatalf("doc_id=%q 竟然通过了，还取回 %d 块", bad, len(pts))
		}
		if !strings.Contains(err.Error(), "doc_id") {
			t.Errorf("错误文案没点名 doc_id：%v", err)
		}
		if f.total() != 0 {
			t.Errorf("doc_id=%q 的请求已发出：%v", bad, f.allCalls())
		}
	}
}

// TestListByDocPageCapAndServerError 两种「清单不完整」的形态都必须报死，不许返回短清单：
// ① 一直给游标（翻到上限）——返回短清单的话面板会显示「共 2 块」而库里其实有几百块；
// ② 服务端答 404——按空清单返回就是「这篇没灌进去」，而真原因是集合名/地址不对。
func TestListByDocPageCapAndServerError(t *testing.T) {
	t.Run("翻页到上限时报错而非短清单", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script(scrollPath, fakeReply{http.StatusOK,
			`{"result":{"points":[{"id":"a","payload":{"kb_id":"kb-1","doc_id":"d-9","chunk_idx":0,"text":"一块"}}],"next_page_offset":"never-ends"}}`})
		s := newTestStore(t, f, nil)
		_, err := s.ListByDoc(context.Background(), "kb-1", "d-9")
		if err == nil {
			t.Fatal("翻到上限却成功了")
		}
		if !strings.Contains(err.Error(), "chunkChars") {
			t.Errorf("文案没给出自救方向（调大切块上限或拆文档）：%v", err)
		}
		if n := f.n(scrollPath); n != scrollMaxPages {
			t.Errorf("发了 %d 次，期望正好 %d 次后停", n, scrollMaxPages)
		}
	})
	t.Run("404 原样报错", func(t *testing.T) {
		f := newFakeQdrant(t)
		f.script(scrollPath, fakeReply{http.StatusNotFound, `{"status":{"error":"Not found: Collection ` + testCollection + `"}}`})
		s := newTestStore(t, f, nil)
		if _, err := s.ListByDoc(context.Background(), "kb-1", "d-9"); err == nil {
			t.Fatal("404 被吞成了空清单：面板会说「这篇还没灌进去」，真原因是集合不存在")
		}
	})
	t.Run("非法集合名不发请求", func(t *testing.T) {
		g := newFakeQdrant(t)
		bad := newTestStore(t, g, func(cfg *kb.Config) { cfg.Collection = "bad name" })
		if _, err := bad.ListByDoc(context.Background(), "kb-1", "d-9"); err == nil {
			t.Error("非法集合名竟然读回了块")
		} else if g.total() != 0 {
			t.Errorf("非法集合名发出了请求：%v", g.allCalls())
		}
	})
}

// ---- 构造与关停 ----

// TestNewProbesReadyz New 会就地探一次；Available() 则**每次现问**——2026-10-11 真机踩坑：
// 旧实现读构造期缓存，应用启动时 Qdrant 没起，从此「库信息」现问答运行中、「文档块」却永远
// 报端口没人听（Store 按地址缓存，第一次用的时刻恰好就是没起的那一刻）。
func TestNewProbesReadyz(t *testing.T) {
	f := newFakeQdrant(t)
	readyzOK(f)
	s, err := New(kb.Config{QdrantBaseURL: f.url(), Collection: testCollection})
	mustT(t, "New", err)
	if s.Name() != "qdrant" {
		t.Errorf("Name = %q", s.Name())
	}
	ok, why := s.Available()
	if !ok || why != "" {
		t.Fatalf("Available = (%v,%q)，期望就绪（readyz 200）", ok, why)
	}
	// 1 次构造期探测 + 1 次 Available 现问：缓存语义（0 或常驻）都不许回来。
	if n := f.n("GET /readyz"); n != 2 {
		t.Errorf("构造+Available 共发了 %d 次 /readyz，期望 2（构造探一次，Available 每次现问）", n)
	}

	// 回归钉子：构造时没就绪、后来起了——现问必须翻身，不许拿构造期的旧答案把闸永远关着。
	late := newFakeQdrant(t)
	late.script("GET /readyz", fakeReply{http.StatusServiceUnavailable, `{"status":"starting"}`})
	sLate, err := New(kb.Config{QdrantBaseURL: late.url(), Collection: testCollection})
	mustT(t, "New（未就绪）", err)
	if ok, why := sLate.Available(); ok || !strings.Contains(why, "503") {
		t.Errorf("未就绪的实例报成了 (%v,%q)，期望 false + 带状态码的原因", ok, why)
	}
	readyzOK(late)
	if ok, why := sLate.Available(); !ok || why != "" {
		t.Errorf("Qdrant 起来之后 Available 仍报 (%v,%q)——构造期缓存在说谎（2026-10-11 回归）", ok, why)
	}
	// 反向同理：探通过之后再停，现问必须如实翻 false。
	late.script("GET /readyz", fakeReply{http.StatusServiceUnavailable, `{"status":"stopping"}`})
	if ok, _ := sLate.Available(); ok {
		t.Error("Qdrant 停了之后 Available 仍报可用——另一个方向的缓存说谎")
	}

	if _, err := New(kb.Config{Collection: testCollection}); err == nil ||
		!strings.Contains(err.Error(), "ai.kb.qdrantBaseUrl") {
		t.Errorf("空地址 = %v，期望点名配置项（工厂据此把整域关掉并把原因报出去）", err)
	}
	if _, err := New(kb.Config{QdrantBaseURL: "127.0.0.1:6333"}); err == nil {
		t.Error("缺协议头的地址竟然构造成功")
	}
}

func TestCloseIsIdempotentAndKeepsInterfacePromise(t *testing.T) {
	f := newFakeQdrant(t)
	s := newTestStore(t, f, nil)
	var store kb.VectorStore = s
	mustT(t, "Close", store.Close())
	mustT(t, "Close 第二次", store.Close())
	if f.total() != 0 {
		t.Errorf("关停发出了网络请求：%v", f.allCalls())
	}
}
