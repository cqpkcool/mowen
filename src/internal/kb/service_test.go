package kb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
)

// Service 是知识库域唯一的装配形状：配置 + 两个实现类 + 台账。
// 本文件的判点集中在「 Ready 问齐三处」和「旋钮真的传下去」——
// 前者防的是「节点安静地召回 0 条」（0 条与库里没有相关内容在输出上无法分辨，验收 A4），
// 后者防的是配了 topK/minScore 却永远走默认值那种看起来能调、其实没接线的旋钮。

// newTestService 造一份「嵌入 + 向量库 + 台账」三样齐的服务，实现类走注册表注入替身。
func newTestService(t *testing.T, embedder Embedder, store VectorStore, meta Meta) *Service {
	t.Helper()
	if embedder != nil {
		withEmbedders(t, func(Config) Embedder { return embedder })
	}
	if store != nil {
		withStores(t, func(Config) (VectorStore, error) { return store, nil })
	}
	return NewService(DefaultConfig(), meta)
}

func TestReadyAsksAllThree(t *testing.T) {
	e, st := newFakeEmbedder(8), newFakeStore()
	meta := newTestMeta(t)
	svc := newTestService(t, e, st, meta)
	if ok, why := svc.Ready(); !ok || why != "" {
		t.Errorf("三样齐时 Ready = (%v,%q)，期望 (true,\"\")", ok, why)
	}

	// 台账缺失：这是装配点没接数据库的形状，必须在 Ready 里报出来，
	// 否则入库会在第一次 PutDoc 才炸，而节点输出看起来像「模型坏了」。
	if ok, why := NewService(DefaultConfig(), nil).Ready(); ok || !strings.Contains(why, "台账未装配") {
		t.Errorf("台账为 nil 时 Ready = (%v,%q)", ok, why)
	}

	e.avail = false
	e.why = "模型权重没下载"
	if ok, why := svc.Ready(); ok || !strings.Contains(why, "模型权重没下载") {
		t.Errorf("嵌入不可用时 Ready = (%v,%q)", ok, why)
	}

	e.avail = true
	st.avail = false
	st.why = "Qdrant 没起"
	if ok, why := svc.Ready(); ok || !strings.Contains(why, "Qdrant 没起") {
		t.Errorf("向量库不可用时 Ready = (%v,%q)", ok, why)
	}

	// 两处同时坏：先报嵌入引擎。顺序也要钉住——节点只抄这一句，两句都真时用户看到的
	// 必须是同一条排查路径，不能随实现类探测顺序摆动。
	e.avail = false
	e.why = "模型权重没下载"
	if ok, why := svc.Ready(); ok || !strings.Contains(why, "模型权重没下载") || strings.Contains(why, "Qdrant 没起") {
		t.Errorf("两处同时坏时 Ready = (%v,%q)，期望只报嵌入引擎那句", ok, why)
	}
}

func TestReadyOnNilService(t *testing.T) {
	var svc *Service
	if ok, why := svc.Ready(); ok || why != "知识库服务未装配" {
		t.Errorf("nil 服务 Ready = (%v,%q)", ok, why)
	}
	if got := svc.StatusLine(); got != "知识库：未装配" {
		t.Errorf("nil 服务 StatusLine = %q", got)
	}
	// 注册表的承诺是「Shared() 未装配返回 nil，调用方按不可用处理，不许 panic」——
	// 于是每一个取用面都得自己守住：节点与关停路径拿到的就是这个 nil。
	if e := svc.Embedder(); e.Name() != "disabled" {
		t.Errorf("nil 服务的 Embedder = %s，期望降级实现", e.Name())
	} else if _, why := e.Available(); !strings.Contains(why, "未装配") {
		t.Errorf("nil 服务的嵌入引擎原因 = %q，期望点名「未装配」", why)
	}
	if st := svc.Store(); st.Name() != "unavailable" {
		t.Errorf("nil 服务的 Store = %s，期望降级实现", st.Name())
	}
	if svc.Meta() != nil {
		t.Error("nil 服务报出了台账")
	}
	if svc.Config().DefaultTopK != DefaultConfig().DefaultTopK {
		t.Error("nil 服务的配置读数不是出厂默认（0 值旋钮会让上层以为「没配」）")
	}
	// nil 服务上检索必须报「未装配」而不是 panic。
	if _, err := svc.Search(context.Background(), "kb", "q", 0, 0); !IsUnavailable(err) {
		t.Errorf("nil 服务 Search 错误 = %v，期望「环境未就位」类型", err)
	}
	if err := svc.EnsureCollection(context.Background()); !IsUnavailable(err) {
		t.Errorf("nil 服务 EnsureCollection = %v，期望「环境未就位」", err)
	}
	if err := svc.Close(); err != nil {
		t.Errorf("nil 服务 Close = %v，期望 nil", err)
	}
	if _, _, err := svc.Ingest(context.Background(), "w1", "库", t.TempDir()); !IsUnavailable(err) {
		t.Errorf("nil 服务 Ingest = %v，期望「环境未就位」", err)
	}
}

// TestDefaultCorpusDir 数据目录那一格留空时的缺省＝这个 worker 的工作目录。
//
// 三条「给不出」的出口都必须返回空串：空串在调用方那一头会翻成一句点名缺哪一格的报错，
// 而任何非空的兜底（进程 cwd、数据根本身、某个约定俗成的 docs 夹）都会让整库入库去扫
// 用户从没指过的目录，还把它当成这个员工的语料灌进向量库——那是最贵的静默。
func TestDefaultCorpusDir(t *testing.T) {
	var none *Service
	if got := none.DefaultCorpusDir("", "worker-w1"); got != "" {
		t.Errorf("nil 服务给出 %q，期望空串（Shared() 未装配时调用方拿到的就是这个 nil，不许 panic 也不许给目录）", got)
	}

	// 装配点没递 WorkspaceRoot：哪怕 raw 是一份真实存在的绝对目录也不能采纳——
	// 这一格守的是「推导基准缺失就整条缺省链失效」，排在 raw 分支之前。
	noroot := NewService(DefaultConfig(), newTestMeta(t))
	if got := noroot.DefaultCorpusDir(t.TempDir(), "worker-w1"); got != "" {
		t.Errorf("WorkspaceRoot 未接线时给出 %q，期望空串（缺省链没有基准时不能让入库悄悄退回进程 cwd）", got)
	}

	root := filepath.Join(t.TempDir(), "workspace")
	svc := NewService(Config{WorkspaceRoot: root}, newTestMeta(t))
	if got := svc.DefaultCorpusDir("   ", ""); got != "" {
		t.Errorf("worker 两格都空白时给出 %q，期望空串（拿不到员工时不能把整个工作区当成某人的语料）", got)
	}

	// 只有名字：按默认形状落到数据根工作区之下，且绝不在进程 cwd 之下（那是 #64 那条双货币）。
	tail, ok := common.WorkerDefaultTail(common.WorkerDefaultWorkingDir("worker-w1"))
	if !ok {
		t.Fatalf("夹具里的 worker 名推不出默认形状：%v", common.WorkerDefaultWorkingDir("worker-w1"))
	}
	want := filepath.Join(root, filepath.FromSlash(tail))
	byName := svc.DefaultCorpusDir("", "worker-w1")
	if byName != want {
		t.Errorf("只有名字时缺省目录 = %q，期望 %q", byName, want)
	}
	if !filepath.IsAbs(byName) {
		t.Errorf("缺省目录不是绝对路径：%q", byName)
	}
	if wd, err := os.Getwd(); err == nil && common.IsWithin(wd, byName) {
		t.Errorf("缺省目录落在进程 cwd（%s）之下：%q", wd, byName)
	}
	// 推导顺带把目录建出来（与文件工具同一份 ResolveWorkingDir 行为）。这条副作用正是
	// 「只有写侧（节点执行 / POST 入库）才推导、GET 不推导」的理由，判据得在这儿留下痕迹。
	if fi, err := os.Stat(byName); err != nil || !fi.IsDir() {
		t.Errorf("推出来的缺省目录没在盘上存在：%q err=%v", byName, err)
	}

	// 库里存的那串默认形状（./.mowen/workspace/<拼音>）必须按数据根重解，而不是按 cwd 拼：
	// 这一格与上面那格同值才算「一个 worker 只有一份语料目录」，换个 cwd 就分叉。
	if got := svc.DefaultCorpusDir("./.mowen/workspace/"+tail, "别的名字"); got != want {
		t.Errorf("默认形状工作目录没重解到数据根下：%q，期望 %q", got, want)
	}

	// 显式填过目录时以它为准，名字不参与（否则改员工名字会换掉语料目录）。
	dir := t.TempDir()
	explicit := svc.DefaultCorpusDir(dir, "worker-w1")
	if explicit != filepath.Clean(dir) {
		t.Errorf("显式目录被改名了：%q，期望 %q", explicit, filepath.Clean(dir))
	}
	// 它也不该被挪回工作区之下——那等于给同一份料另起一条账。
	if common.IsWithin(root, explicit) {
		t.Errorf("显式目录被挪进了工作区：%q", explicit)
	}
}

func TestStatusLine(t *testing.T) {
	e, st := newFakeEmbedder(8), newFakeStore()
	svc := newTestService(t, e, st, newTestMeta(t))
	line := svc.StatusLine()
	for _, want := range []string{"fake-gemma", "可用", "fake-qdrant", "集合=mowen_kb"} {
		if !strings.Contains(line, want) {
			t.Errorf("状态行 %q 里没带上 %q", line, want)
		}
	}

	// 不可用时那句原因必须出现在同一行里（调试面板只抄这一行，不再拼第二遍）。
	st.avail = false
	st.why = "端口不通"
	e.avail = false
	e.why = ""
	line = svc.StatusLine()
	if !strings.Contains(line, "不可用：端口不通") {
		t.Errorf("状态行 %q 没带上向量库的原因", line)
	}
	// 引擎原因是空串时给一个「不可用」而不是「不可用：」。
	if strings.Contains(line, "不可用： ") && !strings.Contains(line, "嵌入=disabled(不可用)") {
		t.Errorf("空原因的状态行形状不对：%q", line)
	}

	// 集合名留空时不该拖一个「集合=」尾巴。
	bare := NewService(Config{}, newTestMeta(t))
	if strings.Contains(bare.StatusLine(), "集合=") {
		t.Errorf("未配集合时状态行仍带集合段：%q", bare.StatusLine())
	}
}

// TestLazyConstruction 判「构造推迟到第一次取用」：模型权重 174MB、HTTP 连接池也贵，
// 绝大多数 worker 从没点过知识库节点，装配就构造等于每次启动白付一次加载。
func TestLazyConstruction(t *testing.T) {
	var embedBuilt, storeBuilt int
	withEmbedders(t, func(Config) Embedder { embedBuilt++; return newFakeEmbedder(8) })
	withStores(t, func(Config) (VectorStore, error) { storeBuilt++; return newFakeStore(), nil })

	svc := NewService(DefaultConfig(), newTestMeta(t))
	if embedBuilt != 0 || storeBuilt != 0 {
		t.Fatalf("NewService 就构造了实现类（嵌入 %d 次、向量库 %d 次），期望懒到第一次取用", embedBuilt, storeBuilt)
	}
	first := svc.Embedder()
	if svc.Embedder() != first || svc.Embedder() != first {
		t.Error("Embedder 每次取用都新建：模型会话与连接池必须复用同一份")
	}
	st := svc.Store()
	if svc.Store() != st {
		t.Error("Store 每次取用都新建")
	}
	if embedBuilt != 1 || storeBuilt != 1 {
		t.Errorf("反复取用后构造次数 = 嵌入 %d、向量库 %d，期望各 1", embedBuilt, storeBuilt)
	}
	if svc.Config().Collection != "mowen_kb" {
		t.Error("Config 读取的不是生效配置")
	}
	if svc.Meta() == nil {
		t.Error("Meta 没把台账递出来")
	}
}

func TestSearchUsesQueryChannelAndKnobs(t *testing.T) {
	e, st := newFakeEmbedder(8), newFakeStore()
	for i := 0; i < 10; i++ {
		// 造 10 块，分数按序号递减（0.9, 0.89, ...），topK/minScore 截在哪一眼可见。
		if err := st.Upsert(context.Background(), []Point{{
			ID:     PointID("kb1", "doc1", i),
			Vector: make([]float32, 8),
			Payload: Payload{KBID: "kb1", DocID: "doc1", ChunkIdx: i,
				SourceName: "a.md", Text: "第" + strconv.Itoa(i) + "块"},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := DefaultConfig()
	cfg.DefaultTopK = 3
	cfg.DefaultMinScore = 0.87
	withEmbedders(t, func(Config) Embedder { return e })
	withStores(t, func(Config) (VectorStore, error) { return st, nil })
	svc := NewService(cfg, newTestMeta(t))

	// 0 值＝用全局默认。
	hits, err := svc.Search(context.Background(), "kb1", "查一下", 0, 0)
	if err != nil {
		t.Fatalf("Search 失败: %v", err)
	}
	if len(hits) != 3 {
		t.Errorf("默认 topK 召回 %d 条，期望配置里的 3", len(hits))
	}
	req := st.searchReqs()[0]
	if req.topK != 3 || req.minScore != 0.87 {
		t.Errorf("传给向量库的旋钮 = (%d,%v)，期望 (3,0.87)", req.topK, req.minScore)
	}
	if req.kbID != "kb1" {
		t.Errorf("检索没按 kb_id 过滤（传的是 %q）", req.kbID)
	}
	if req.dim != 8 {
		t.Errorf("传给向量库的向量长度 = %d，期望嵌入引擎的 Dim 8", req.dim)
	}

	// 节点上显式配置优先于全局默认。
	if _, err := svc.Search(context.Background(), "kb1", "查一下", 7, 0.5); err != nil {
		t.Fatal(err)
	}
	if got := st.searchReqs()[1]; got.topK != 7 || got.minScore != 0.5 {
		t.Errorf("显式旋钮 = (%d,%v)，期望 (7,0.5)", got.topK, got.minScore)
	}

	// 查询必须走 EmbedQueries：EmbeddingGemma 2 是 task-steered 模型，两侧前缀不同，
	// 走错通道编译与单条数值都对，只有召回质量会静默变差。
	q, p := e.channels()
	if len(q) != 2 || q[0] != "查一下" {
		t.Errorf("EmbedQueries 收到 %v，期望两次都是那条查询", q)
	}
	if len(p) != 0 {
		t.Errorf("检索走了 EmbedPassages（%v），查询侧必须走 EmbedQueries", p)
	}

	// 空查询不是错误，是「没有可检索的东西」：返回空且不发嵌入请求。
	before := len(st.searchReqs())
	hits, err = svc.Search(context.Background(), "kb1", "   ", 5, 0.1)
	if err != nil || len(hits) != 0 {
		t.Errorf("空查询 = (%d 条, %v)，期望 (0,nil)", len(hits), err)
	}
	if len(st.searchReqs()) != before {
		t.Error("空查询仍然发了一次向量检索")
	}
}

func TestSearchRefusesBadShapesAndUnavailable(t *testing.T) {
	e, st := newFakeEmbedder(8), newFakeStore()
	svc := newTestService(t, e, st, newTestMeta(t))

	// 实现类违约（条数不符）必须报死，不能拿半条向量去检索。
	e.overrideQuery = [][]float32{}
	if _, err := svc.Search(context.Background(), "kb1", "q检索测试", 5, 0.1); err == nil ||
		!strings.Contains(err.Error(), "形状不对") {
		t.Errorf("条数不符时 Search = %v，期望点名「形状不对」", err)
	}
	e.overrideQuery = [][]float32{{1, 2, 3}}
	if _, err := svc.Search(context.Background(), "kb1", "q检索测试", 5, 0.1); err == nil ||
		!strings.Contains(err.Error(), "期望 1×8") {
		t.Errorf("维度不符时 Search = %v，期望报出期望形状 1×8", err)
	}
	if len(st.searchReqs()) != 0 {
		t.Errorf("形状违约的两次检索仍发到了向量库（%d 次请求）", len(st.searchReqs()))
	}

	// 嵌入报错原样往上抛，且不降级成空切片。
	e.failQuery = errors.New("onnx run 崩了")
	if _, err := svc.Search(context.Background(), "kb1", "q检索测试", 5, 0.1); err == nil ||
		!strings.Contains(err.Error(), "onnx") {
		t.Errorf("嵌入失败时 Search = %v", err)
	}
	if _, err := svc.Search(context.Background(), "kb1", "q检索测试", 5, 0.1); IsUnavailable(err) {
		t.Errorf("嵌入引擎的真实故障（%v）被误判成「环境未就位」", err)
	}

	// 链路不可用时必须以「环境未就位」返回，绝不退化成 (0 条, nil)。
	e.avail = false
	e.why = "模型没下载"
	e.failQuery = nil
	hits, err := svc.Search(context.Background(), "kb1", "q检索测试", 5, 0.1)
	if hits != nil || !IsUnavailable(err) {
		t.Errorf("不可用时 Search = (%v,%v)，期望 (nil,环境未就位)", hits, err)
	}

	// 向量库侧报错也原样上抛。
	e.avail = true
	st.searchErr = errors.New("集合不存在")
	if _, err := svc.Search(context.Background(), "kb1", "q检索测试", 5, 0.1); err == nil ||
		!strings.Contains(err.Error(), "集合不存在") {
		t.Errorf("向量库故障时 Search = %v", err)
	}
}

// TestSearchSkipsContentFreeQuery 把「内容过短 / 缺乏语义」的查询（如「你好」）按零召回处理：
// 既不发嵌入也不发向量检索。动机是 embeddinggemma-2 这类 task-steered 模型，对两字、无实质内容的
// 查询（被 query 前缀主导）算出的向量与内容无关，却与多数普通段落余弦虚高到 0.6 上下，
// 若照常检索会把一批无关片段当「相关内容」递给用户，比零召回更误导。
func TestSearchSkipsContentFreeQuery(t *testing.T) {
	e, st := newFakeEmbedder(8), newFakeStore()
	svc := newTestService(t, e, st, newTestMeta(t))
	ctx := context.Background()

	for _, q := range []string{"", "   ", "你好", "hi", "！？"} {
		hits, err := svc.Search(ctx, "kb1", q, 5, 0.1)
		if err != nil || hits != nil {
			t.Fatalf("内容过短查询 %q = (%v,%v)，期望 (nil,nil)", q, hits, err)
		}
		if got := st.searchReqs(); len(got) != 0 {
			t.Errorf("内容过短查询 %q 仍发了 %d 次向量检索", q, len(got))
		}
		if q2, _ := e.channels(); len(q2) != 0 {
			t.Errorf("内容过短查询 %q 仍调了 %d 次嵌入", q, len(q2))
		}
	}

	// 三个以上有效字符才正常检索。
	if _, err := svc.Search(ctx, "kb1", "退款流程", 5, 0.1); err != nil {
		t.Fatalf("正常查询报错: %v", err)
	}
	if q, _ := e.channels(); len(q) != 1 {
		t.Errorf("正常查询应恰好发 1 次嵌入，实得 %d", len(q))
	}
}

func TestEnsureCollectionTakesDimFromEmbedder(t *testing.T) {
	e, st := newFakeEmbedder(768), newFakeStore()
	svc := newTestService(t, e, st, newTestMeta(t))
	if err := svc.EnsureCollection(context.Background()); err != nil {
		t.Fatalf("建集合失败: %v", err)
	}
	// 维度取自嵌入引擎，不是配置项：配了两处就会有一处说谎。
	if got := st.ensureDims; len(got) != 1 || got[0] != 768 {
		t.Errorf("EnsureCollection 收到维度 %v，期望 [768]（取自 Embedder.Dim）", got)
	}

	e.avail = false
	e.why = "纯 Go 构建"
	if err := svc.EnsureCollection(context.Background()); !IsUnavailable(err) {
		t.Errorf("引擎不可用时建集合 = %v，期望「环境未就位」", err)
	}
	if len(st.ensureDims) != 1 {
		t.Errorf("引擎不可用仍然发了一次建集合（%v）", st.ensureDims)
	}

	e.avail = true
	st.ensureErr = errors.New("已存在集合维度为 512")
	if err := svc.EnsureCollection(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "维度") {
		t.Errorf("维度冲突没往上传：%v", err)
	}
}

func TestCloseOnlyClosesWhatWasBuilt(t *testing.T) {
	st := newFakeStore()
	svc := newTestService(t, newFakeEmbedder(8), st, newTestMeta(t))
	if err := svc.Close(); err != nil {
		t.Errorf("从没取用向量库时 Close = %v，期望 nil（没连接可关）", err)
	}
	if st.closeCount != 0 {
		t.Errorf("没取用却关了连接（%d 次）", st.closeCount)
	}
	_ = svc.Store()
	if err := svc.Close(); err != nil || st.closeCount != 1 {
		t.Errorf("Close = (%v,%d 次)", err, st.closeCount)
	}
	st.closeErr = errors.New("连接已断")
	if err := svc.Close(); err == nil {
		t.Error("实现类报错的 Close 被吞掉了")
	}
}
