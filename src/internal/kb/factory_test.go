package kb

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// 工厂与注册表的判点全部围绕「降级时那句话怎么说」：知识库最常见的失败是环境没就位，
// 而节点输出里必须看得见**为什么**没就位（纯 Go 构建 / 模型没下载 / Qdrant 没起 / 地址没配），
// 否则「带着空知识库的 RAG」和「知识库里没有相关内容」在用户眼里一模一样。

// withEmbedders 临时替换嵌入引擎注册表，测试结束按原值还原（注册表是进程级的，
// 不还原会污染同包其它用例——包括真的按注册表选型的 Service 用例）。
func withEmbedders(t *testing.T, ctors ...func(Config) Embedder) {
	t.Helper()
	mu.Lock()
	prev := embedCtors
	embedCtors = ctors
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		embedCtors = prev
		mu.Unlock()
	})
}

func withStores(t *testing.T, ctors ...func(Config) (VectorStore, error)) {
	t.Helper()
	mu.Lock()
	prev := storeCtors
	storeCtors = ctors
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		storeCtors = prev
		mu.Unlock()
	})
}

func TestNewEmbedderPicksFirstAvailable(t *testing.T) {
	first := newFakeEmbedder(8)
	first.name = "first"
	second := newFakeEmbedder(8)
	second.name = "second"
	withEmbedders(t, func(Config) Embedder { return first }, func(Config) Embedder { return second })

	if got := NewEmbedder(Config{}); got.Name() != "first" {
		t.Errorf("选中的是 %s，期望先注册且可用的 first（先注册者优先是注册表的口径）", got.Name())
	}

	// 第一个不可用时必须往下走一个，而不是拿着坏的往下跑。
	first.avail = false
	first.why = "模型文件缺失"
	if got := NewEmbedder(Config{}); got.Name() != "second" {
		t.Errorf("首个不可用时选了 %s，期望落到 second", got.Name())
	}

	// 全都不可用 → 降级实现，且把每个候选报上来的原因一次性说全。
	second.avail = false
	second.why = "维度对不上"
	e := NewEmbedder(Config{})
	if _, ok := e.(DisabledEmbedder); !ok {
		t.Fatalf("全不可用时得到 %T，期望 DisabledEmbedder", e)
	}
	ok, why := e.Available()
	if ok {
		t.Error("降级嵌入器报可用")
	}
	for _, want := range []string{"模型文件缺失", "维度对不上", "first", "second"} {
		if !strings.Contains(why, want) {
			t.Errorf("降级原因 %q 里没带上 %q", why, want)
		}
	}
	// 降级器的两条嵌入路径必须报「环境未就位」而不是返回空向量：返回空向量的症状是
	// 画布照常往下生成，等于带着一个空知识库做 RAG。
	if _, err := e.EmbedQueries([]string{"q"}); !IsUnavailable(err) {
		t.Errorf("EmbedQueries 错误 %v 不是「环境未就位」类型", err)
	}
	if _, err := e.EmbedPassages([]string{"p"}); !IsUnavailable(err) {
		t.Errorf("EmbedPassages 错误 %v 不是「环境未就位」类型", err)
	}
}

func TestNewEmbedderWithNothingRegistered(t *testing.T) {
	withEmbedders(t)
	e := NewEmbedder(Config{})
	_, why := e.Available()
	// 注册表为空不是「用户没配好」，而是这份二进制压根没把引擎编译进来（CGO_ENABLED=0）。
	// 那句文案必须点名构建形态，否则用户会去翻配置文件。
	if !strings.Contains(why, "CGO_ENABLED=0") {
		t.Errorf("无注册项时的原因 = %q，期望点名纯 Go 构建", why)
	}

	// 返回 nil 的候选要被跳过（实现类自己决定不参与），且不能把降级文案变成「空原因」。
	withEmbedders(t, func(Config) Embedder { return nil }, func(Config) Embedder { return nil })
	if got := NewEmbedder(Config{}); got.Name() != "disabled" {
		t.Errorf("候选全为 nil 时得到 %s，期望 disabled", got.Name())
	}
}

// TestDisabledEmbedderReasonIsSingleSource 判降级文案只有一个出处：Available 报的那句
// 与嵌入调用返回的那句必须逐字相同——两处各写一遍迟早漂移，而节点上「状态」与「报错」
// 对不上时用户没有任何判据。
func TestDisabledEmbedderReasonIsSingleSource(t *testing.T) {
	e := DisabledEmbedder{Reason: "Qdrant 没起"}
	ok, why := e.Available()
	if ok || why != "Qdrant 没起" {
		t.Errorf("Available = (%v,%q)", ok, why)
	}
	_, err := e.EmbedQueries([]string{"x"})
	if err == nil || err.Error() != why {
		t.Errorf("嵌入报错 %v 与 Available 的 %q 不是同一句", err, why)
	}

	// 空白原因回落那句兜底文案（Reason 留空是「压根没原因」的形状，比如工厂被直接 new 出来）。
	blank := DisabledEmbedder{Reason: "   "}
	if _, why := blank.Available(); !strings.Contains(why, "没有可用的嵌入引擎") {
		t.Errorf("空白原因时 Available = %q", why)
	}
	if e := (DisabledEmbedder{}); e.Dim() != 0 || e.MaxTokens() != 0 || e.Name() != "disabled" {
		t.Errorf("降级嵌入器的常量面不对：dim=%d maxTokens=%d name=%s", e.Dim(), e.MaxTokens(), e.Name())
	}
}

func TestNewStoreEmptyURLClosesTheDomain(t *testing.T) {
	called := 0
	withStores(t, func(Config) (VectorStore, error) {
		called++
		return newFakeStore(), nil
	})
	s := NewStore(Config{QdrantBaseURL: ""})
	if called != 0 {
		t.Errorf("地址为空仍然构造了 %d 个候选实现类，期望短路（否则会对着空 URL 发探测请求）", called)
	}
	if _, ok := s.(UnavailableStore); !ok {
		t.Fatalf("空地址得到 %T", s)
	}
	_, why := s.Available()
	if !strings.Contains(why, "ai.kb.qdrantBaseUrl") {
		t.Errorf("空地址的降级原因 %q 没点名配置项，用户无从自救", why)
	}
}

// TestNewStorePicksFirstConstructed 2026-10-11 改纪律后的选型语义：
// 构造成功就返回真实现（哪怕此刻不可用——可用性是运行时状态，由 Available() 现问，
// 不许在装配时烤死；Service 按地址缓存，装配时「暂时连不上」会变成永久降级桩）。
// 降级桩只留给「全部候选都构造失败」的场合，原因一次性报全。
func TestNewStorePicksFirstConstructed(t *testing.T) {
	down := newFakeStore()
	down.nameStr = "qdrant-a"
	down.avail = false
	down.why = "连接被拒"
	withStores(t,
		func(Config) (VectorStore, error) { return down, nil },
		func(Config) (VectorStore, error) { return nil, errors.New("集合名非法") })
	if got := NewStore(Config{QdrantBaseURL: "http://127.0.0.1:6333"}); got.Name() != "qdrant-a" {
		t.Errorf("选中的是 %s，期望第一个构造成功的真实现（不可用≠淘汰）", got.Name())
	}

	// 全部构造失败：降级桩把每一条构造错误都报出来。
	withStores(t,
		func(Config) (VectorStore, error) { return nil, errors.New("集合名非法") },
		// 空消息的 error：实现类没给原因（构造失败时 error 也可能没文案）。
		// 清洗不掉它的话，那句人话会变成「集合名非法；；版本不匹配」——中间那枚空段谁也没法查。
		func(Config) (VectorStore, error) { return nil, errors.New("   ") },
		func(Config) (VectorStore, error) { return nil, errors.New("版本不匹配") })
	s := NewStore(Config{QdrantBaseURL: "http://127.0.0.1:6333"})
	u, ok := s.(UnavailableStore)
	if !ok {
		t.Fatalf("全部构造失败时得到 %T，期望降级桩", s)
	}
	_, why := u.Available()
	// 构造返回的 error 也算进候选原因，不往上抛：调用方要的是输出里那句话，不是 500。
	for _, want := range []string{"集合名非法", "版本不匹配"} {
		if !strings.Contains(why, want) {
			t.Errorf("降级原因 %q 漏了 %q", why, want)
		}
	}
	// 逐段验，而不是只找「；；」：清洗漏掉的那段是空白串，两个分号之间隔着空格，
	// 「；；」这种找法恰好放过它（而节点上那行输出就是「集合名非法；   ；版本不匹配」）。
	for _, seg := range strings.Split(why, "；") {
		if strings.TrimSpace(seg) == "" {
			t.Errorf("降级原因里留下了空段：%q（分段：%q）", why, strings.Split(why, "；"))
		}
	}
}

// TestUnavailableStoreEveryMethodRefuses 逐个方法判「不静默成功」：
// 只要有一处返回 (0,nil) 或 (nil,nil)，入库流水线就会以为这篇已经灌好了，
// 台账声称完成而向量库里什么都没有——那是永久性空库，下轮增量还判不出要重灌。
func TestUnavailableStoreEveryMethodRefuses(t *testing.T) {
	ctx := context.Background()
	s := UnavailableStore{Reason: "本机没装 Qdrant"}
	if ok, why := s.Available(); ok || why != "本机没装 Qdrant" {
		t.Errorf("Available = (%v,%q)", ok, why)
	}
	if err := s.EnsureCollection(ctx, 768); !IsUnavailable(err) {
		t.Errorf("EnsureCollection 错误 %v 不是「环境未就位」", err)
	}
	if err := s.Upsert(ctx, []Point{{ID: "x"}}); !IsUnavailable(err) {
		t.Errorf("Upsert 错误 %v 不是「环境未就位」", err)
	}
	if n, err := s.DeleteByDoc(ctx, "kb", "doc"); !IsUnavailable(err) || n != 0 {
		t.Errorf("DeleteByDoc = (%d,%v)", n, err)
	}
	if hits, err := s.Search(ctx, "kb", []float32{1}, 5, 0.3); !IsUnavailable(err) || hits != nil {
		t.Errorf("Search = (%v,%v)", hits, err)
	}
	if n, err := s.Count(ctx, "kb"); !IsUnavailable(err) || n != 0 {
		t.Errorf("Count = (%d,%v)", n, err)
	}
	// Close 是唯一允许成功的方法：没建过连接，关掉它不该报错。
	if err := s.Close(); err != nil {
		t.Errorf("Close = %v，期望 nil", err)
	}
	if _, why := (UnavailableStore{}).Available(); why != "向量库未配置" {
		t.Errorf("空白原因时 Available = %q", why)
	}
}

// TestRegisteredListsAreCopies 注册表读出的是副本：调用方（含测试）改副本不能动到选型顺序。
func TestRegisteredListsAreCopies(t *testing.T) {
	withEmbedders(t, func(Config) Embedder { return newFakeEmbedder(4) })
	withStores(t, func(Config) (VectorStore, error) { return newFakeStore(), nil })

	ec := registeredEmbedders()
	ec[0] = func(Config) Embedder { return DisabledEmbedder{} }
	if got := NewEmbedder(Config{}); got.Name() != "fake-gemma" {
		t.Errorf("改动 registeredEmbedders 的副本影响了注册表（选出 %s）", got.Name())
	}

	sc := registeredStores()
	sc[0] = func(Config) (VectorStore, error) { return nil, errors.New("副本") }
	if got := NewStore(Config{QdrantBaseURL: "http://x"}); got.Name() != "fake-qdrant" {
		t.Errorf("改动 registeredStores 的副本影响了注册表（选出 %s）", got.Name())
	}
}

// TestSetSharedAndRestore 判测试注入口的两条：换上去要生效，还原必须回到**替换前**那一份
// （不是回到 nil，也不是回到替换后那份）——还原错了会污染同进程后续用例的选型。
func TestSetSharedAndRestore(t *testing.T) {
	before := Shared()
	svc := NewService(DefaultConfig(), nil)
	restore := ReplaceSharedForTest(svc)
	if Shared() != svc {
		t.Fatal("ReplaceSharedForTest 没换掉进程级服务")
	}
	inner := NewService(DefaultConfig(), nil)
	SetShared(inner)
	if Shared() != inner {
		t.Error("SetShared 没生效")
	}
	restore()
	if Shared() != before {
		t.Errorf("还原后 Shared 不是替换前那一份（%v vs %v）", Shared(), before)
	}
}
