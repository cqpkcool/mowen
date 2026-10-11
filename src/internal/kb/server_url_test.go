package kb

// 「一台向量库换到另一台」这一族的判点。
//
// 画布节点上那格「向量库地址(kbServerUrl)」只改寻址，不改别的任何一份装配——
// 于是这一族的两种失效都长在「共享的那三样」与「按地址各一份的那一样」的接缝上：
//   1. 派生第二份句柄时把台账/嵌入引擎/本机进程管理器也各复制一份：同一个人攒出两条账，
//      嵌入侧每次换节点重加载 174MB 权重，本机 qdrant 出现两个孩子。
//   2. 换地址后仍按内容哈希跳过重嵌：向量留在旧那台、检索打新那台，召回 0 条且不报错，
//      而台账那列 server_url 说的是新地址——不一致判据从此结构性失效。
// 两条都不在任何编译期信号上，所以判据只能对着「实例是不是同一个」「段落通道收过几条」量。

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

const (
	addrA = "http://127.0.0.1:6333"
	addrB = "http://10.24.0.7:6333"
)

// newAddressedService 把向量库注册表换成「按地址各一份假库」：同一地址重复取用返回同一个实例，
// 换地址就是另一个实例。这是判「共享三样 + 连接池按地址一份」唯一能落笔的形状。
func newAddressedService(t *testing.T, cfg Config) (*Service, *fakeEmbedder, map[string]*fakeStore, Meta) {
	t.Helper()
	e := newFakeEmbedder(8)
	stores := map[string]*fakeStore{}
	withEmbedders(t, func(Config) Embedder { return e })
	withStores(t, func(c Config) (VectorStore, error) {
		key := c.QdrantBaseURL
		st, ok := stores[key]
		if !ok {
			st = newFakeStore()
			stores[key] = st
		}
		return st, nil
	})
	m := newTestMeta(t)
	return NewService(cfg, m), e, stores, m
}

func getBase(t *testing.T, m Meta, id string) *Base {
	t.Helper()
	b, err := m.GetBase(context.Background(), id)
	if err != nil {
		t.Fatalf("读台账失败: %v", err)
	}
	if b == nil {
		t.Fatalf("台账里没有 %s 这一条", id)
	}
	return b
}

// blankServerURL 把那一列擦回空串，造出「补列之前建的库」那一张账面。
func blankServerURL(t *testing.T, m Meta, id string) {
	t.Helper()
	b := getBase(t, m, id)
	b.ServerURL = ""
	if err := m.UpsertBase(context.Background(), b); err != nil {
		t.Fatalf("擦掉 server_url 失败: %v", err)
	}
	if got := getBase(t, m, id); got.ServerURL != "" {
		t.Fatalf("擦完读回来还是 %q：夹具没铺成功，后面那条判据就是假的", got.ServerURL)
	}
}

// TestServiceAtSharesThreeAndSplitsOne 是那句承诺的正身：换地址只换寻址。
func TestServiceAtSharesThreeAndSplitsOne(t *testing.T) {
	svc, _, stores, _ := newAddressedService(t, DefaultConfig())

	if got := svc.At(""); got != svc {
		t.Error("留空时 At 派生出了第二份句柄：会出现两份同地址的连接池，且两个句柄各持一份配置")
	}
	if got := svc.At("  " + addrA + "  "); got != svc {
		t.Errorf("填了与默认同一个地址（带空格）时 At 派生了新句柄 %p，期望原句柄 %p", got, svc)
	}

	other := svc.At(addrB)
	if other == svc {
		t.Fatal("填了另一台地址却返回原句柄：那一格是假旋钮")
	}
	if other.Meta() != svc.Meta() {
		t.Error("派生句柄另起了一份台账：同一个人会攒出两条账，后灌那次静默剪掉前一批文档")
	}
	if other.Embedder() != svc.Embedder() {
		t.Error("派生句柄另构造了一个嵌入引擎：每次换地址都要重加载一遍权重")
	}
	if other.Local() != svc.Local() {
		t.Error("派生句柄另起了一份本机进程管理器：可管的孩子应当只有一个")
	}
	if other.BaseURL() != addrB || svc.BaseURL() != addrA {
		t.Errorf("生效地址 = (%q,%q)，期望 (%q,%q)——原句柄的地址不许被派生动作改掉",
			other.BaseURL(), svc.BaseURL(), addrB, addrA)
	}
	if a, b := svc.Store(), other.Store(); a == b {
		t.Error("两个地址拿到了同一个向量库实例")
	}
	if st, ok := other.Store().(*fakeStore); !ok || st != stores[addrB] {
		t.Error("另一台地址的向量库不是按那台地址构造出来的那一份")
	}
	// 显式填默认那台地址：不派生第二份句柄。
	if svc.At(addrA) != svc {
		t.Error("At(默认地址) 派生了第二份句柄：内存里出现两个句柄各持一份同地址配置")
	}
	// 派生句柄再换回默认地址：句柄是新的，但连接池必须还是根句柄 memo 里那一份。
	if svc.At(addrB).At(addrA).Store() != svc.Store() {
		t.Error("换回默认地址后拿到了另一份连接池：StoreAt 的键不是「换好之后的地址」")
	}
}

// TestServiceCloseClosesEveryAddress Store 按地址 memo 之后 Close 必须遍历全表：
// 只关根句柄那一个的话，节点上改过地址的那一轮留下的连接就永久泄漏在进程里。
func TestServiceCloseClosesEveryAddress(t *testing.T) {
	svc, _, stores, _ := newAddressedService(t, DefaultConfig())
	_ = svc.Store()
	_ = svc.At(addrB).Store()
	_ = svc.At("http://10.24.0.9:6333").Store()

	if err := svc.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if len(stores) != 3 {
		t.Fatalf("只构造了 %d 份向量库，期望 3（三枚不同地址）", len(stores))
	}
	for url, st := range stores {
		if st.closeCount != 1 {
			t.Errorf("%s 那一份的连接被关了 %d 次，期望恰好 1 次", url, st.closeCount)
		}
	}
}

// TestIngestRelocatesWholeBase 换地址那一次必须整库重嵌，并把台账那一列改口。
//
// 「重嵌真的发生」判的是嵌入通道与两台库各自的点数，不判 IngestResult 里的计数——
// 计数是产品码自己填的，只有外部量能证它没撒谎。
func TestIngestRelocatesWholeBase(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 4))
	writeFile(t, dir, "notes/b.txt", para("乙", 2))
	svc, e, stores, m := newAddressedService(t, ingestConfig())
	ctx := context.Background()

	base, res, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.FromServerURL != "" {
		t.Errorf("首轮就把空台账地址当成「从某台换过来」：%q", res.FromServerURL)
	}
	if got := getBase(t, m, base.ID).ServerURL; got != addrA {
		t.Errorf("首轮之后库行 server_url = %q，期望 %q", got, addrA)
	}
	_, passFirst := e.channels()

	svcB := svc.At(addrB)
	_, res2, err := svcB.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatalf("换机入库失败: %v", err)
	}
	if res2.FromServerURL != addrA {
		t.Errorf("换机读数 = %q，期望旧地址 %q（节点输出要靠它说清「为什么什么都没改却重嵌了」）",
			res2.FromServerURL, addrA)
	}
	if res2.Unchanged != 0 || res2.Updated != 2 {
		t.Errorf("换机那轮账面 = 未变 %d/重灌 %d，期望 0/2（内容哈希的增量短路没绕开）",
			res2.Unchanged, res2.Updated)
	}
	if got := stores[addrB].pointCount(); got == 0 || got != stores[addrA].pointCount() {
		t.Errorf("新那台点数 %d，旧那台 %d：换机之后两边该一样多", got, stores[addrA].pointCount())
	}
	// 旧那台**不**做迁移删除：去删一台可能已经不存在的服务器，只会把一次入库变成一批失败。
	if stores[addrA].pointCount() == 0 {
		t.Error("旧那台的向量被删了：本层承诺只写新那台、不动旧那台")
	}
	if got := getBase(t, m, base.ID).ServerURL; got != addrB {
		t.Errorf("整库写完之后台账 server_url = %q，期望 %q", got, addrB)
	}
	_, passAfter := e.channels()
	if len(passAfter) <= len(passFirst) {
		t.Errorf("段落通道从 %d 条只变成 %d 条：换机那轮没有真的把每篇重嵌一遍", len(passFirst), len(passAfter))
	}

	// 第三轮换回默认地址：又是一次换机，旧读数指的是上一轮那台。
	_, res3, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res3.FromServerURL != addrB {
		t.Errorf("换回默认那台的读数 = %q，期望 %q", res3.FromServerURL, addrB)
	}
	if got := getBase(t, m, base.ID).ServerURL; got != addrA {
		t.Errorf("换回来之后台账 = %q，期望 %q", got, addrA)
	}
}

// TestIngestKeepsLedgerAddressOnPartialFailure 是「台账只在整库真落进新那台之后才改口」的正身。
//
// 中途失败就改口的后果：下一轮 relocate 判据不再成立，那篇失败文档永久留在旧那台上，
// 而检索打的是新那台——静默少资料，且没有任何一处理由会再响。
func TestIngestKeepsLedgerAddressOnPartialFailure(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 4))
	svc, e, stores, m := newAddressedService(t, ingestConfig())
	ctx := context.Background()

	base, _, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	svcB := svc.At(addrB)

	e.failPass = errBoom
	_, res, err := svcB.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatalf("单篇失败不该让整次调用失败: %v", err)
	}
	if res.Failed == 0 {
		t.Fatal("这一轮本该有失败篇，否则判不到「失败时不改口」那一支")
	}
	if got := getBase(t, m, base.ID).ServerURL; got != addrA {
		t.Errorf("有失败篇时台账改口成了 %q，期望留着 %q", got, addrA)
	}

	// 修好后必须**再**换一次机：上一轮没改口，这一轮 relocate 依旧成立。
	e.failPass = nil
	_, res2, err := svcB.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res2.FromServerURL != addrA {
		t.Errorf("第二轮没把它当换机（读数 %q）：上一轮的失败被台账盖掉了", res2.FromServerURL)
	}
	if res2.Failed != 0 {
		t.Fatalf("第二轮仍有失败篇：%v", res2.Errors)
	}
	if got := getBase(t, m, base.ID).ServerURL; got != addrB {
		t.Errorf("第二轮成功后台账 = %q，期望 %q", got, addrB)
	}
	if stores[addrB].pointCount() == 0 {
		t.Error("整库重嵌没真的往新那台写")
	}
}

// TestIngestStampsLegacyBlankAddress 补列之前建的库：那一列是空串。
//
// 两种错法方向相反，都要拦：把它当「向量在别处」＝每一台存量库都被拖进几分钟的整库重嵌；
// 完全不管它＝这一列永远空着，节点上那格地址改了也没人判得出来（不一致判据结构性失效）。
func TestIngestStampsLegacyBlankAddress(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 4))
	svc, e, stores, m := newAddressedService(t, ingestConfig())
	ctx := context.Background()

	base, _, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	blankServerURL(t, m, base.ID)
	before := stores[addrA].pointCount()
	_, passBefore := e.channels()

	_, res, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.FromServerURL != "" || res.Unchanged != 1 || res.Updated != 0 {
		t.Errorf("空地址那轮账面 = 换机读数 %q/未变 %d/重灌 %d，期望 \"\"/1/0（不该整库重嵌）",
			res.FromServerURL, res.Unchanged, res.Updated)
	}
	if _, passAfter := e.channels(); len(passAfter) != len(passBefore) {
		t.Errorf("段落通道从 %d 条变成 %d 条：为了填一列空值重嵌了整库", len(passBefore), len(passAfter))
	}
	if stores[addrA].pointCount() != before {
		t.Errorf("点数从 %d 变成 %d", before, stores[addrA].pointCount())
	}
	// 这一轮之后那一列有了真读数，改地址从此判得出来。
	if got := getBase(t, m, base.ID).ServerURL; got != addrA {
		t.Errorf("空值盖章后的台账 = %q，期望 %q", got, addrA)
	}
	// 盖完章之后再把地址换掉，这一轮就该判成换机了。
	_, res2, err := svc.At(addrB).Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res2.FromServerURL != addrA {
		t.Errorf("盖章之后再换机的读数 = %q，期望 %q", res2.FromServerURL, addrA)
	}
}

// TestDerivedHandleKeepsCollectionAndBaseID 换地址不动集合名与台账主键的推导。
//
// 这两样一旦跟着地址走，同一份目录在两台服务器之间会各有一条账、各一套集合，
// 而剪枝只认「我这份目录」——第二次的行为等价于静默抹数据。
func TestDerivedHandleKeepsCollectionAndBaseID(t *testing.T) {
	svc, _, _, _ := newAddressedService(t, DefaultConfig())
	other := svc.At(addrB)
	if svc.Config().Collection != other.Config().Collection {
		t.Errorf("集合名跟着地址换了：(%q,%q)", svc.Config().Collection, other.Config().Collection)
	}
	if svc.Config().QdrantBaseURL == other.Config().QdrantBaseURL {
		t.Error("派生句柄的配置里地址没换：StoreAt 之外的路径（集合维度校验）就还在打旧那台")
	}
	// 嵌入维度不跟着换：换一台地址就换一种向量是彻底的错。
	if svc.Embedder().Dim() != other.Embedder().Dim() {
		t.Error("派生句柄的嵌入引擎维度与原句柄不同")
	}
}

// TestNilServiceAt 未装配那一条链上每个方法都得守 nil 接收者（见 service.go 的 notAssembled）。
func TestNilServiceAt(t *testing.T) {
	var nilSvc *Service
	if nilSvc.At(addrB) != nil {
		t.Error("nil 句柄的 At 返回了非 nil：调用方的 nil 守卫路径会被绕开")
	}
	if nilSvc.BaseURL() != "" {
		t.Error("nil 句柄的 BaseURL 不是空串")
	}
	st := nilSvc.StoreAt(addrB)
	if ok, why := st.Available(); ok || !strings.Contains(why, "未装配") {
		t.Errorf("nil 句柄的 StoreAt 没解释为什么不行：(%v,%q)", ok, why)
	}
	if err := nilSvc.Close(); err != nil {
		t.Errorf("nil 句柄的 Close = %v，期望 nil", err)
	}
}

// TestEffectiveBaseURLTrimAndFallback 缺省链的唯一出处：留空回落、两边都清理、原配置不被改。
func TestEffectiveBaseURLTrimAndFallback(t *testing.T) {
	c := DefaultConfig()
	if got := c.effectiveBaseURL(""); got != addrA {
		t.Errorf("留空回落成 %q，期望配置里的 %q", got, addrA)
	}
	if got := c.effectiveBaseURL("  http://x:1/  "); got != "http://x:1/" {
		t.Errorf("override 没清理：%q", got)
	}
	if c.withBaseURL(addrB).QdrantBaseURL != addrB {
		t.Error("withBaseURL 没换掉地址")
	}
	if c.QdrantBaseURL != addrA {
		t.Errorf("withBaseURL 改动了原配置（值接收者应当是副本）：%q", c.QdrantBaseURL)
	}
}

// TestSetBaseServerURLMovesOnlyThatColumn 定点改口那一列，别的一律不动。
func TestSetBaseServerURLMovesOnlyThatColumn(t *testing.T) {
	m := newTestMeta(t)
	ctx := context.Background()
	if err := m.UpsertBase(ctx, &Base{ID: "kb1", WorkerID: "w1", Name: "库",
		SourcePath: "/docs", Status: BaseStatusReady, ServerURL: addrA,
		DocCount: 3, ChunkCount: 9, IngestedAt: 5000}); err != nil {
		t.Fatal(err)
	}
	if err := m.SetBaseServerURL(ctx, "kb1", "  "+addrB+"  "); err != nil {
		t.Fatalf("改口失败: %v", err)
	}
	got, err := m.GetBase(ctx, "kb1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ServerURL != addrB {
		t.Errorf("server_url = %q，期望清理后的 %q", got.ServerURL, addrB)
	}
	// 那一行其余读数照旧：这一列说的是「向量在哪台」，改它不该动「什么时候灌完」「几篇几块」。
	if got.Status != BaseStatusReady || got.DocCount != 3 || got.ChunkCount != 9 || got.IngestedAt != 5000 {
		t.Errorf("改一列时把别的数据动了：%+v", *got)
	}
	if err := m.SetBaseServerURL(ctx, "", addrA); err == nil {
		t.Error("空 id 改地址没被拒")
	}
	// 不存在的库：不报错，也不凭空造一行（与 UpdateBaseProgress 同一口径）。
	if err := m.SetBaseServerURL(ctx, "kb-none", addrB); err != nil {
		t.Errorf("改一个不存在的库 = %v", err)
	}
	if n := countRows(t, m, "kb-none"); n != 0 {
		t.Errorf("改地址凭空造了 %d 行", n)
	}
}

// TestServerURLColumnIsDeclared 这一列必须有建表出处：只加 Go 结构体字段而不改 .sql 的话，
// 存量库靠 ensureColumn 补上，而新建的库里根本没有这一列——UpsertBase 死在 no such column 上。
func TestServerURLColumnIsDeclared(t *testing.T) {
	ddl := strings.Join(kbStatements(t), "\n")
	if !regexp.MustCompile(`(?m)\n\s*server_url\s+TEXT\s+NOT\s+NULL\s+DEFAULT\s+''`).MatchString(ddl) {
		t.Error("knowledge_bases 的建表语句里没有 server_url TEXT NOT NULL DEFAULT '' 这一列")
	}
}
