package kb

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/mowen/mowen-go/src/internal/common"
)

// memo 是三个实现类的构造记忆，跨句柄共享**同一份**。
//
// 为什么要单拆这一层：Service 现在有两种句柄——进程级那一份（地址取自 ai.kb.qdrantBaseUrl），
// 以及画布节点上改了向量库地址后由 At() 派生的那一份。三样东西里只有 HTTP 连接池该按地址各一份
// （不同 server 就是不同服务端），另外两样都必须全局唯一：
//   - 嵌入引擎：权重 174MB，派生句柄时再加载一份就是白占一倍的内存；
//   - 本机进程管理器：它管的是「本程序拉起的那个孩子」，一个进程只能有一份账，
//     两处各持一份就会出现「面板停了 A，节点那边以为还在跑」。
type memo struct {
	mu    sync.Mutex
	embed Embedder
	// stores 按「生效地址」memo 向量库：同一地址反复点节点不会攒出第二份连接池，
	// 不同地址各拿各的。Close 必须把这张表里的**全部**关掉——只关第一个就是连接泄漏，
	// 而泄漏的那个地址恰好是某个员工画布上单独指的那台云端实例。
	stores map[string]VectorStore
	local  Local
	// rootCfg 是装配点那一份配置（地址＝ai.kb.qdrantBaseUrl 的现值），只有构造本机进程管理器时用它。
	// 为什么不跟着句柄的 cfg 走：那张面板管的是「本程序拉起的那个孩子」，一个进程只该有一份账；
	// 让某个改了地址的节点句柄先构造它，孩子就会被记在一台别的 server 上（见 Local 的 Owned 口径）。
	rootCfg Config

	// refineModelFn 「PDF 知识点整理用哪个模型」的出处（装配点注入，见 app/impl.go）。
	// 挂在 memo 而不是 Service 上：At() 派生句柄共享同一份 memo，节点换了向量库地址
	// 也不丢这份出处。nil＝本进程没接模型出处，PDF 入库在整理那一步带着人话原因失败。
	refineModelFn RefineModelProvider

	// refineChatOverride 知识点整理的模型客户端测试替身：非 nil 时直接用它，不走 impl.Create。
	// 只有包内测试会写这一格（白盒），生产路径恒为 nil。
	refineChatOverride refineChat
}

// Service 知识库域的服务句柄：持有配置 + 台账 + 共享的构造记忆。
//
// 两个实现类都**懒构造**：EmbeddingGemma 2 的权重有 174MB，而绝大多数 worker 从没点过知识库节点。
// 在装配点就把模型加载进来，等于让每个启动都付一次磁盘读 + 一次 Qdrant 探活，
// 换来的是「节点真被跑时立刻能用」——这个交换在生产里不划算，所以把构造推迟到第一次取用。
// memo 而不是每次新建：模型会话与 HTTP 连接池都贵，一轮画布反复 new 会把内存打满。
type Service struct {
	cfg  Config
	meta Meta
	m    *memo
}

// NewService 组装服务。依赖全部外注（meta 可为 nil＝台账缺失，见 Ready），
// 测试因此能塞替身跑完整条链路，不需要真起 Qdrant、真加载模型。
func NewService(cfg Config, meta Meta) *Service {
	return &Service{cfg: cfg, meta: meta, m: newMemo(cfg)}
}

// NewServiceWithLocal 预置一份本机向量库管理器（测试注入用；生产走 NewService + 懒构造）。
//
// 与 NewKnowledgeHandlerWithFace 同一条理由：要验的只是 HTTP 那层的参数与状态码映射，
// 为此在开发机上真拉一个 86MB 的 qdrant.exe 起来，既慢又会在端口上留下第二个监听者。
func NewServiceWithLocal(cfg Config, meta Meta, local Local) *Service {
	m := newMemo(cfg)
	m.local = local
	return &Service{cfg: cfg, meta: meta, m: m}
}

// SetRefineModelProvider 注入「PDF 知识点整理用哪个模型」的出处（装配点调用一次）。
//
// 写进 memo：派生句柄（At()）与根句柄共享同一份 memo，所以这一格全进程只有一份、
// 画布节点上换了向量库地址的句柄也照样拿得到。fn 每次整理时现读——设置页改完全局默认模型，
// 下一次 PDF 入库即走新模型，不需要重启。
func (s *Service) SetRefineModelProvider(fn RefineModelProvider) {
	if s == nil || s.m == nil {
		return
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.refineModelFn = fn
}

func newMemo(rootCfg Config) *memo {
	return &memo{stores: map[string]VectorStore{}, rootCfg: rootCfg}
}

// notAssembled 是 Shared() 返回 nil 时那一句统一的说法。
//
// 为什么每个方法都要认这个 nil 接收者：注册表那句承诺是「未装配返回 nil，调用方不许 panic」，
// 而节点与关停路径都拿得到这个 nil；只要有一个方法没守住，症状就是整进程崩在 Close/Embedder 上，
// 而不是输出里那句「知识库服务未装配」。
const notAssembled = "知识库服务未装配"

// Config 读取生效配置。未装配时给出厂默认（旋钮读数与「真装配一份」时同源，不留 0 值陷阱）。
func (s *Service) Config() Config {
	if s == nil {
		return DefaultConfig()
	}
	return s.cfg
}

// Meta 读取台账（可能为 nil：装配点没接数据库时就是这样，节点须把它当「不可用」报出去）。
func (s *Service) Meta() Meta {
	if s == nil {
		return nil
	}
	return s.meta
}

// At 派生一份「只把向量库地址换成 overrideBaseURL」的服务句柄。
//
// 画布节点上那一格「向量库地址(kbServerUrl)」的落点就在这里：它换的是**寻址**，不是再装配一个
// 知识库——台账（同一个 worker.db）、嵌入引擎（174MB 权重）、本机进程管理器（只有一个可管的孩子）
// 三样都跟着原句柄走，只有 HTTP 连接池按地址各一份。
//
// override 留空＝用全机默认（ai.kb.qdrantBaseUrl），此时**返回接收者本身**：不派生第二份句柄，
// 于是「没填」与「填了同一个地址」在内存形状上完全一致，不会有两个句柄各持一份同地址的连接池。
// 未装配（nil 接收者）也返回 nil，调用方沿用原有的 nil 守卫路径。
func (s *Service) At(overrideBaseURL string) *Service {
	if s == nil {
		return nil
	}
	u := s.cfg.effectiveBaseURL(overrideBaseURL)
	if u == strings.TrimSpace(s.cfg.QdrantBaseURL) {
		return s
	}
	return &Service{cfg: s.cfg.withBaseURL(u), meta: s.meta, m: s.m}
}

// BaseURL 本句柄这一次生效的向量库地址（留空配置时就是空串，语义＝整域关闭）。
// 节点输出与台账记账都读这一处，不在调用方再拼一遍「override 还是默认」。
func (s *Service) BaseURL() string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.cfg.QdrantBaseURL)
}

// Embedder 取嵌入引擎（首次调用时才构造）。永不返回 nil。
func (s *Service) Embedder() Embedder {
	if s == nil {
		return DisabledEmbedder{Reason: notAssembled}
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.m.embed == nil {
		s.m.embed = NewEmbedder(s.cfg)
	}
	return s.m.embed
}

// Store 取本句柄生效地址上的向量库（首次调用时才构造）。永不返回 nil。
func (s *Service) Store() VectorStore {
	return s.StoreAt("")
}

// StoreAt 取指向 overrideBaseURL 的向量库；override 留空＝本句柄的生效地址。
//
// 键取的是**换好之后的地址**，所以同一地址在两个句柄上（root 与 At(u)）拿到的是同一个实现类实例。
func (s *Service) StoreAt(overrideBaseURL string) VectorStore {
	if s == nil {
		return UnavailableStore{Reason: notAssembled}
	}
	u := s.cfg.effectiveBaseURL(overrideBaseURL)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if st, ok := s.m.stores[u]; ok {
		return st
	}
	if s.m.stores == nil {
		s.m.stores = map[string]VectorStore{}
	}
	st := NewStore(s.cfg.withBaseURL(u))
	s.m.stores[u] = st
	return st
}

// Local 取本机向量库管理器（首次调用时才构造）。永不返回 nil。
//
// 与 Embedder()/Store() 同一套懒构造：构造它要 stat 一次 86MB 的程序、拼一份 HTTP 客户端。
// 有两条路会真的构造它：打开那张面板（读状态那次），以及启动时的自动拉起（ai.kb.autoStart，
// 见 autostart.go——那条路先过三条闸，闸拦住时连这里都不进）。除这两条之外的进程仍然一次都不构造，
// 尤其不因为「装配了知识库服务」就构造：那等于把探活摊回启动。
// 未装配时返回的是 unavailableLocal（只会解释为什么不行），不是 nil：调用方拿到 nil 就得自己判，
// 而「handler 自己判了一份可用性」正是面板与节点各说一套的由来。
func (s *Service) Local() Local {
	if s == nil {
		return unavailableLocal{why: notAssembled}
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.m.local == nil {
		// 用 rootCfg 而不是句柄自己的 cfg：见 memo.rootCfg 那段——孩子只有一本账，
		// 它必须记在装配点那台 server 上，不能因为某个节点改了地址就跟着换。
		s.m.local = newLocal(s.m.rootCfg)
	}
	return s.m.local
}

// Ready 报告整条链路能否真跑，并给出人话原因。
//
// 三处都得问：嵌入引擎、向量库、台账。少问一处，症状都是「节点安静地召回 0 条」——
// 而 0 条与「知识库里确实没有相关内容」在输出上一模一样，用户无从分辨（验收判据 A4）。
func (s *Service) Ready() (bool, string) {
	if s == nil {
		return false, notAssembled
	}
	if s.meta == nil {
		return false, "知识库台账未装配（数据库连接缺失），无法记录与检索文档"
	}
	if ok, why := s.Embedder().Available(); !ok {
		return false, why
	}
	if ok, why := s.Store().Available(); !ok {
		return false, why
	}
	return true, ""
}

// StatusLine 一行状态摘要，供节点输出与调试面板直接抄（不要再拼第二遍）。
func (s *Service) StatusLine() string {
	if s == nil {
		return "知识库：未装配"
	}
	e := s.Embedder()
	st := s.Store()
	okE, whyE := e.Available()
	okS, whyS := st.Available()
	line := fmt.Sprintf("嵌入=%s(%s) 向量库=%s(%s)", e.Name(), mark(okE, whyE), st.Name(), mark(okS, whyS))
	if s.cfg.Collection != "" {
		line += fmt.Sprintf(" 集合=%s", s.cfg.Collection)
	}
	return line
}

func mark(ok bool, why string) string {
	if ok {
		return "可用"
	}
	if strings.TrimSpace(why) == "" {
		return "不可用"
	}
	return "不可用：" + why
}

// DefaultCorpusDir 给出「这格留空时该灌哪个目录」：这个 worker 的工作目录。
//
// 与文件工具同一套货币（同一个 ResolveWorkerWorkingDir + 同一个 config.Workspace() 兜底），
// 于是「知识库节点默认扫的目录」与「这个员工写文件落在哪」是同一个地方——
// 另起一份缺省目录（进程 cwd、数据根、某个约定俗成的 docs 夹）就是第四套目录货币。
//
// 给不出时返回空串，调用方必须报错而不是拿空串继续：空路径在 resolveDir 那一头报的是
// 「源目录未填写」，而那句话会让用户以为是自己没填，真实原因是这个进程没接数据根。
// 两条留空分别是：装配点没递 WorkspaceRoot（cfg.WorkspaceRoot 空）、拿不到 worker（两个入参都空）。
func (s *Service) DefaultCorpusDir(workerWorkingDir, workerName string) string {
	if s == nil {
		return ""
	}
	root := strings.TrimSpace(s.cfg.WorkspaceRoot)
	if root == "" || (strings.TrimSpace(workerWorkingDir) == "" && strings.TrimSpace(workerName) == "") {
		return ""
	}
	return common.ResolveWorkerWorkingDir(workerWorkingDir, workerName, root)
}

// Search 一次语义召回：查询走 EmbedQueries（与入库的 EmbedPassages 分通道），再按 kb_id 过滤。
//
// topK/minScore 传 0 表示「用全局默认」；节点上显式配置的值优先。
// minScore 传 SearchAnyScore 是第三种「显式不设门槛」（面板滑块拖到最左），与「留空用配置」分开——
// 两者共用 0 的话那一档就成了假旋钮，见 manage.go 的 SearchAnyScore。
// 返回空切片不是错误——但「引擎不可用」必须以 Unavailable 错误返回，绝不能退化成空切片。
func (s *Service) Search(ctx context.Context, kbID, query string, topK int, minScore float64) ([]Hit, error) {
	if ok, why := s.Ready(); !ok {
		return nil, Unavailable("%s", why)
	}
	if strings.TrimSpace(query) == "" {
		return nil, nil
	}
	// 过短 / 缺乏语义内容的查询按零召回处理（与空查询同态）：节点落「未召回到任何片段」告知，
	// 面板显 0 条。动机见 meaningfulRunes——「你好」这类两字、无实质内容的查询在嵌入模型里
	// 几乎无可锚定的语义，向量塌向「通用质心」，与任意普通段落的余弦都会虚高到 0.6 上下，
	// 若照常检索就会把一批无关片段当「相关内容」递给用户，比零召回更误导。
	if meaningfulRunes(query) < 3 {
		return nil, nil
	}
	if topK <= 0 {
		topK = s.cfg.DefaultTopK
	}
	if minScore == SearchAnyScore {
		minScore = 0
	} else if minScore <= 0 {
		minScore = s.cfg.DefaultMinScore
	}
	e := s.Embedder()
	vecs, err := e.EmbedQueries([]string{query})
	if err != nil {
		return nil, err
	}
	if len(vecs) != 1 || len(vecs[0]) != e.Dim() {
		// 数值形状不对＝实现类违约，必须报死而不是拿半条向量去检索。
		return nil, fmt.Errorf("嵌入引擎 %s 返回的向量形状不对：期望 1×%d，实得 %d×%d",
			e.Name(), e.Dim(), len(vecs), dimOfFirst(vecs))
	}
	return s.Store().Search(ctx, kbID, vecs[0], topK, minScore)
}

// EnsureCollection 幂等建集合（维度取自嵌入引擎，不是配置项）。
func (s *Service) EnsureCollection(ctx context.Context) error {
	e := s.Embedder()
	if ok, why := e.Available(); !ok {
		return Unavailable("%s", why)
	}
	return s.Store().EnsureCollection(ctx, e.Dim())
}

// Close 释放向量库连接，并收掉**本程序拉起**的那个本机向量库进程。
// 实现类都是降级替身时也是安全的，未装配时是空操作。
//
// 为什么收尾要管进程：这张面板按下「启动」之后，那个子进程就是本进程的孩子。孩子跟着父亲走
// 是这块的口径（与 #90A~#93 那一族「谁起谁收尸」同源）——不收回来的话，用户退出应用后
// 机器上会留一个没人知道的 6333 监听者，而下一个进程的面板只能报「不是本程序起的、不代停」。
// 外部自己起的那一个不在此列：Stop 只认 owned，退出路径同样不会去动它。
//
// 排在哪：调用点在 app 的 cleanup 里、紧挨 kbSvc.Close() 本行，先关连接池再结束服务端，
// 顺序与启动相反。这里不另起 goroutine：cleanup 是同步跑的，甩出去就等于回到「没人知道它何时收完」。
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.m.mu.Lock()
	stores := make([]VectorStore, 0, len(s.m.stores))
	for _, st := range s.m.stores {
		stores = append(stores, st)
	}
	local := s.m.local
	s.m.mu.Unlock()
	var err error
	// 每一个构造过的地址都要关：节点上那格覆盖出来的第二、第三台 server 也是本进程的连接池，
	// 只关装配点那一个就是泄漏（而且泄漏的恰好是「只有某一张画布用过」的那一台）。
	for _, st := range stores {
		if st == nil {
			continue
		}
		if e := st.Close(); e != nil && err == nil {
			err = e
		}
	}
	if local != nil {
		// 只在真构造过管理器时才问它要不要停。构造过有两条路：打开过那张面板，
		// 或者启动那一次自动拉起走完了 ai.kb.autostart 的三条闸（见 autostart.go）。
		// 两条都还没动手的进程，这里连一次 exec 都不该碰——旋钮关掉时更是整段跳过，
		// 因为那条路上连管理器都没构造过（AutoStartLocal 在闸外就返回了）。
		ctx, cancel := context.WithTimeout(context.Background(), localReapWait)
		defer cancel()
		if _, e := local.Stop(ctx); e != nil && err == nil {
			err = e
		}
	}
	return err
}

func dimOfFirst(vecs [][]float32) int {
	if len(vecs) == 0 {
		return 0
	}
	return len(vecs[0])
}

// meaningfulRunes 统计查询里真正有语义的字符数：去空白、标点、符号，只计字母与数字。
//
// 阈值取 3：embeddinggemma-2 是 task-steered 模型，检索侧会拼上 query 前缀（"task: search result | query: "），
// 一个两字、无实质内容的查询（如「你好」）被前缀主导，算出的向量与内容无关、却与多数普通段落
// 余弦虚高到 0.6 上下——这种命中比零召回更误导用户。少于 3 个有效字符即视为「不足以做语义检索」，
// 直接按零召回处理。计数器只认 Letter/Number，所以中文两字（你好/退款）也落进这一档，符合语义检索的区分度要求。
func meaningfulRunes(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			n++
		}
	}
	return n
}
