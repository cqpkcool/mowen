package kb

import (
	"context"
	"strings"
	"time"
)

// 本机向量库进程的抽象：读状态、拉起、收掉。
//
// 为什么要有这一层而不是让 handler 直接 exec：这一族失败形态全都发生在「点了按钮之后」
// （程序不在盘上、端口被别人占着、起来了但 /readyz 永远不响），而它们都不该以「HTTP 500 +
// 一句 Go 堆栈」收场。核心层把读数定成结构体，实现类只负责把它填对；
// 测试因此能塞一份假 Local 走完整条 handler 路径，不必真在开发机上起一个 86MB 的 qdrant.exe
//（与 VectorStore 同一纪律：见 registry.go 上面对「必须拿假服务端而不是真 qdrant.exe」的说明）。
//
// 依赖方向仍是 实现类 → 核心层：构造器由 kb/qdrant 在自己的 init() 里注册（registry.go 同一形状）。

// CollectionInfo 一个集合的读数。
type CollectionInfo struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	PointsCount int    `json:"pointsCount"`
	// VectorSize 该集合的向量维度；读不出时为 0（回包形状不是本层认的那一种，不是「库里是 0 维」——
	// 那句话在 store.go 里已经害过一次，别再让它从这里说出去）。
	VectorSize int `json:"vectorSize"`
	// Active 是不是 ai.kb.collection 当前配的那一个（面板据此标出「知识库节点用的就是它」）。
	Active bool `json:"active"`
}

// LocalReading 一次状态读的完整结果。字段与面板一一对应，不在前端再拼判断。
type LocalReading struct {
	// BaseURL 生效的向量库地址（ai.kb.qdrantBaseUrl 的现值，面板只读展示）。
	BaseURL string `json:"baseUrl"`
	// ExePath 本机程序路径；ExePresent 是它此刻在不在盘上。
	ExePath    string `json:"exePath"`
	ExePresent bool   `json:"exePresent"`
	// Reachable 那次 /readyz 探到了没有；Reason 是探不到时的人话（含为什么、怎么办）。
	Reachable bool   `json:"reachable"`
	Reason    string `json:"reason"`
	Version   string `json:"version"`
	// Owned 表示「应答这个地址的那一个就是本程序拉起的」。只有 Owned 才允许 Stop：
	// 端口上跑的是谁，靠端口反查进程表判不准（本机口径：判停机用「端口不再应答」而不是进程表），
	// 而误杀一个不是我们的进程，代价是用户别的程序没了。
	Owned       bool   `json:"owned"`
	Pid         int    `json:"pid"`
	StartedAtMs int64  `json:"startedAtMs"`
	ExitReason  string `json:"exitReason"`
	// Collections 集合清单（含当前配置那一个的标记）。地址不通时为 nil，配合 Reason 一起看。
	Collections []CollectionInfo `json:"collections"`
}

// PayloadField 集合里一枚已建索引的 payload 字段（详情面板那张小表的一行）。
//
// 只认这三格是有意的：Qdrant 的 payload_schema 里还带着 per-field 的 hnsw/lookup 配置，
// 那些是给调库的人看的旋钮，不是给这个面板看的读数——多亮一格就多一句要解释的话。
type PayloadField struct {
	Key      string `json:"key"`
	DataType string `json:"dataType"`
	Points   int    `json:"points"`
}

// CollectionDetail 一个集合的完整读数（库信息格「详情」那一面板）。
//
// 与 CollectionInfo 分开是两套代价：清单那一份每多一列，Status 就多 N 次回环请求；
// 这一份只在用户点进那一个集合时才读，所以敢把段数、索引状态、距离度量、字段索引全带上。
type CollectionDetail struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	PointsCount int    `json:"pointsCount"`
	VectorSize  int    `json:"vectorSize"`
	// Distance 距离度量（Cosine / Euclid / Dot / Manhattan）。知识库按 Cosine 打分，
	// 所以界面拿它判「这个集合能不能被本库用」——那句判据住在 store.go EnsureCollection，
	// 这里只把值亮出来，不在第二处重推。
	Distance string `json:"distance"`
	// SegmentsCount / IndexedVectors / OptimizerStatus 直接来自 GET /collections/{name}。
	// 读不出时留零值/空串，界面画「—」：那不等于「库里就是 0 段」。
	SegmentsCount   int            `json:"segmentsCount"`
	IndexedVectors  int            `json:"indexedVectors"`
	OptimizerStatus string         `json:"optimizerStatus"`
	OnDiskPayload   bool           `json:"onDiskPayload"`
	PayloadFields   []PayloadField `json:"payloadFields"`
	// Active 是不是 ai.kb.collection 当前配的那一个（与 CollectionInfo 同一判据、同一来源）。
	Active bool `json:"active"`
}

// RebuildShape 清空那一路要的两格：维度与度量。度量解不出来时回落 Cosine——
// 重建出一个跑偏的度量（Euclid 的集合被当成 Cosine 用）比报一句错更糟，
// 而维度解不出来是**不能**回落的：拿一个猜的维度重建会把集合建成一个用不了的形状，
// 所以那一格留给调用方判（<=0 即「读不出来」，实现类据此拒绝清空）。
func (d CollectionDetail) RebuildShape() (int, string) {
	dist := strings.TrimSpace(d.Distance)
	if dist == "" {
		dist = "Cosine"
	}
	return d.VectorSize, dist
}

// ProbeReading 一次「这个地址是不是一个在应答的向量库」的只读探测结果。
//
// 只探两个固定路径（/readyz 与根信息），地址是用户现敲的、路径不是：这一条的全部网络面就是
// 「GET <base>/readyz」，回包里也只取 reachable/version/reason 三格。绝不把本机配置里的
// API key 跟着递出去（见实现类里那一句），也绝不把探到的任何内容写回配置——写配置归节点配置那一格。
type ProbeReading struct {
	BaseURL   string `json:"baseUrl"`
	Reachable bool   `json:"reachable"`
	Version   string `json:"version"`
	Reason    string `json:"reason"`
}

// PointSample 库信息格里「点集合名看一眼内容」的一条样例：只挑人看得懂的那几格，
// 不把整份 payload（含向量侧元数据）原样递给界面——界面上多一个键就多一句要解释的话。
type PointSample struct {
	// ID 向量点 id（UUID 形状）；界面上不作主键展示，只进 title 属性备查。
	ID string `json:"id"`
	// SourceName 这一块所属的篇名（payload.source_name 原值）。
	SourceName string `json:"sourceName"`
	// ChunkIdx 篇内块序号。
	ChunkIdx int `json:"chunkIdx"`
	// Text 块正文（截断到 sampleTextMax，样例不是全文阅读器）。
	Text string `json:"text"`
	// Media 非文本块的模态标记（image / audio / video@30-60）；空串＝普通文本块。
	Media string `json:"media"`
	// PayloadJSON 这一条的**原样** payload，排成多行缩进的一段 JSON 文本（token 一字不改）。
	//
	// 为什么单开一格而不是把字段摊平：这个面板看的是「这台向量库里到底有什么集合」，
	// 里面完全可能躺着别的程序建的、字段形状我们根本不认的集合。上面那五格认的是知识库
	// 自己的 Payload schema，对那样的集合只会画出一片空；而「—」会让人以为库里没数据，
	// 原样那段 JSON 才是实话。代价是多传一份正文，只在点开单条时才用得上。
	PayloadJSON string `json:"payloadJson"`
}

// PointPage 一个集合的向量点**一页**读数（翻页浏览，不再只有前 5 条）。
//
// 三格计数各有各的诚实口径，缺一个界面就只能猜：
//   - Scanned 这一趟真扫过多少个点（含没匹配上过滤词的）；
//   - Truncated 因为撞上扫描上限而提前收队——此时「本页 N 条」不代表「库里只有 N 条」；
//   - NextOffset 是续翻游标，空串＝已经翻到库尾。
type PointPage struct {
	Samples    []PointSample `json:"samples"`
	NextOffset string        `json:"nextOffset"`
	Scanned    int           `json:"scanned"`
	Truncated  bool          `json:"truncated"`
}

// Local 本机向量库进程管理器。三个动作方法都返回**动作之后**的读数，
// 于是面板点完一次只需一次往返就能把自己画对（读一遍再读一遍会读到中间态）。
type Local interface {
	// Status 读一次当前状态（含一次 /readyz 探测，绝不返回缓存的「上次是不是就绪」）。
	Status(ctx context.Context) (LocalReading, error)
	// Owned 报告「应答这个地址的那一个是不是本进程拉起的」，并顺带给 pid（没拉起过时是 0）。
	// 单列一条是因为退出路径与面板要问的是两件事：cleanup 只管「是我的就收掉」（Stop 幂等、
	// 不是自己的静默返回），面板却必须把「为什么这一下没动」说给用户听——那句话说在 handler 里，
	// 而它得先问得出这一句。
	Owned() (pid int, ours bool)
	// Start 拉起本机程序并等它就绪。已经就绪时返回错误（不重复拉起，见实现类那句端口告警）。
	Start(ctx context.Context) (LocalReading, error)
	// Stop 收掉本程序拉起的那一个；不是我们起的静默不动（判「该不该报错」是调用方的事，见 Owned）。
	// 幂等：没起过时是空操作。**退出路径（Service.Close）专用**：关程序不许顺手带走用户自己起的库。
	Stop(ctx context.Context) (LocalReading, error)
	// StopAny 面板「停止」那一枚（2026-10-11 用户裁定：按下去就要真的停）。自己的孩子照 Stop 收；
	// 不是自己的，先反查端口上在听的进程、认映像名是 Qdrant 才代停——认不出/不是就如实拒绝，
	// 绝不盲杀。与 Stop 分成两个动词，正是因为退出路径要的是「不是自己的绝不碰」，
	// 而面板要的是「点得动」；两条纪律各走各的动词，判据（手里有句柄／映像名闸）各只有一份。
	StopAny(ctx context.Context) (LocalReading, error)
	// DeleteCollection 删一个**未在使用中**的集合（库信息格「删除未使用集合」入口的唯一动作面）。
	// 正在被知识库用的那一个（ai.kb.collection）不允许删——那会直接打掉在线检索的向量库。
	// 返回动作之后的读数，面板一次往返就能把自己画对（与 Status/Start/Stop 同一口径）。
	DeleteCollection(ctx context.Context, name string) (LocalReading, error)
	// CollectionDetail 一个集合的完整读数（段数/索引状态/度量/字段索引）。
	// 与 Status 里那张清单分开是有意的：清单每多一列，Status 就多 N 次回环；这一份只在用户
	// 点进那一个集合时才读。名字非法或集合不存在时给错误（不存在＝「可能刚被删掉」那句人话）。
	CollectionDetail(ctx context.Context, name string) (CollectionDetail, error)
	// CreateCollection 建一个空的向量集合（指定名字与维度，度量固定 Cosine）。
	// 三道闸：名字非法直接拒；dim 非正数直接拒；**与知识库当前在用的那一个同名**也拒——
	// 那不是「建一个」而是「拿别人的库撞一次」，成功时 Qdrant 回 409、失败时可能已经改了它的配置。
	// 返回动作之后的读数（新集合会立刻出现在集合表里）。
	CreateCollection(ctx context.Context, name string, dim int) (LocalReading, error)
	// ClearCollection 清空一个集合的**全部向量点**、保留集合本身（维度/度量/字段索引原样留着）。
	// 与 DeleteCollection 的区别就是这一格：清空后节点还能继续往同一个库里灌，
	// 删掉则在用的那一个会把在线检索打掉，所以在用的集合两条路都闸死。
	// 实现类先记下维度与度量再重建——重建出来的必须与清掉前是同一个形状。
	ClearCollection(ctx context.Context, name string) (LocalReading, error)
	// DeletePoints 按点 id 精确删掉一个集合里的若干条（向量点浏览面板的写口），返回点名的条数。
	// 空 ids 拒绝：那是「什么都没删」却报成功的假绿形状。
	// 注意 wire 上那一格叫 points 不叫 ids（本机 1.19.2 实测，见 store.go DeletePoints）。
	DeletePoints(ctx context.Context, collection string, ids []string) (int, error)
	// Probe 只读探一次「这个地址到底是不是一个在应答的向量库」。面文与 Status 同一档：
	// 它可以被任意频率打，一次都不写盘、不起进程、不改配置。
	//
	// 为什么收成一句人话而不是 error：这一条的**全部产出**就是「通 / 不通 + 为什么」，
	// 把它做成 error 会让 handler 多出一条永远不会走到的 500 分支。
	Probe(ctx context.Context, baseURL string) ProbeReading
	// ScrollPoints 取一个集合里的一**页**向量点样例（库信息格「点集合名看内容」的唯一读口）。
	// q 非空时按块正文/篇名/文档 id 的子串过滤（大小写不敏感），扫到凑满 limit 或扫完全库为止；
	// 扫描量有上限兜底（实现类常量），绝不为几条样例把整库拖进一次请求。
	// offset 是上一次回包里的 NextOffset，空串＝从头翻起。
	ScrollPoints(ctx context.Context, collection, q string, limit int, offset string) (PointPage, error)
}

// CheckCollectionName 集合名的那道闸，全仓唯一出处。
//
// 为什么要收成一枚函数而不是各处内联 ContainsAny：名字要拼进 REST 路径里，含 '/'、'?'、'#'
// 会把这一发打到别处去（不是「报错」，是打到另一个端点上）。这类判据一旦有两份，
// 表现就是「列表那行点得开、删却删不掉」这种只对一半的闸。
//
// 控制字符单独扫一遍，不并进那张标点表：'\n'、'\r' 都是空格类，TrimSpace 与 ContainsAny(" ")
// 都抓不住它们，而换行在 HTTP 这一层是**请求头注入**的形状。指望 stdlib 在建请求时拒掉它不算闸
// ——那一发已经离开本机了，只是没到目的地。
//
// 两枚引号一起闸，理由不在 REST 那一层而在界面上：集合名要挂进面板的 data-* 属性里，
// 而前端那句 esc 只处理 & < >，双引号会原样撑破 attribute（2026-10-12 起了「新建集合」这一格
// 手填入口气之后，这条不再是理论——用户能敲出来的东西必须过这道闸）。
func CheckCollectionName(name string) error {
	if strings.TrimSpace(name) == "" {
		return Refusal("集合名为空")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return Refusal("向量库集合名含非法字符: %q（只能用字母、数字、下划线与短横）", name)
		}
	}
	if strings.ContainsAny(name, "/?#& \t\"'") {
		return Refusal("向量库集合名含非法字符: %q（只能用字母、数字、下划线与短横）", name)
	}
	return nil
}

// RegisterLocalCtor 供实现类在 init() 时注册（先注册者优先，与 RegisterStore 同口径）。
func RegisterLocalCtor(ctor func(Config) Local) {
	mu.Lock()
	defer mu.Unlock()
	localCtors = append(localCtors, ctor)
}

func registeredLocalCtors() []func(Config) Local {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]func(Config) Local, len(localCtors))
	copy(out, localCtors)
	return out
}

// unavailableLocal 是一个「只会解释为什么不行」的兜底实现。
//
// 为什么需要它而不是让 Service.Local() 返回 nil：这条链上的每个出口都通向一句界面文案，
// 少一个实现就意味着 handler 要自己判 nil——而「handler 自己判了一份可用性」正是
// 面板与节点各说一套的由来（见 knowledge_handler.go 顶上那段注释）。
type unavailableLocal struct{ why string }

func (u unavailableLocal) Status(context.Context) (LocalReading, error) {
	return LocalReading{Reason: u.why}, nil
}

func (u unavailableLocal) Owned() (int, bool) { return 0, false }

func (u unavailableLocal) Start(context.Context) (LocalReading, error) {
	return LocalReading{Reason: u.why}, Unavailable("%s", u.why)
}

func (u unavailableLocal) Stop(context.Context) (LocalReading, error) {
	return LocalReading{Reason: u.why}, nil
}

func (u unavailableLocal) StopAny(context.Context) (LocalReading, error) {
	return LocalReading{Reason: u.why}, nil
}

func (u unavailableLocal) DeleteCollection(context.Context, string) (LocalReading, error) {
	return LocalReading{Reason: u.why}, Unavailable("%s", u.why)
}

func (u unavailableLocal) CollectionDetail(context.Context, string) (CollectionDetail, error) {
	return CollectionDetail{}, Unavailable("%s", u.why)
}

func (u unavailableLocal) CreateCollection(context.Context, string, int) (LocalReading, error) {
	return LocalReading{Reason: u.why}, Unavailable("%s", u.why)
}

func (u unavailableLocal) ClearCollection(context.Context, string) (LocalReading, error) {
	return LocalReading{Reason: u.why}, Unavailable("%s", u.why)
}

func (u unavailableLocal) DeletePoints(context.Context, string, []string) (int, error) {
	return 0, Unavailable("%s", u.why)
}

func (u unavailableLocal) ScrollPoints(context.Context, string, string, int, string) (PointPage, error) {
	return PointPage{}, Unavailable("%s", u.why)
}

func (u unavailableLocal) Probe(context.Context, string) ProbeReading {
	return ProbeReading{Reason: u.why}
}

// localReapWait 退出路径上等子进程真正结束的上限。
//
// 为什么要有上限而不是无限等：这一段跑在 app 的 cleanup 里，等久了就是用户眼里的「退出很慢」
// （#91 那条同源教训：卡死的外部进程不该挡在 SQLite 句柄归还前面）。杀一个不响应 SIGKILL
// 语义的东西本来也没有第二种收法，到点就带着读数走。
const localReapWait = 5 * time.Second

// newLocal 按注册表选型：第一个能给出可用实现的构造器胜出，全都没有时降级成解释器。
//
// 数据根没接线时**不**去构造实现类：那一头的 exe 路径会拼成一个悬空的 `qdrant/qdrant.exe`
// （相对当前工作目录），而当前工作目录在交付出去的桌面形态里是安装目录——
// 那句「找不到本机 Qdrant 程序」就会指到一个跟这份安装毫无关系的地方。
func newLocal(c Config) Local {
	if strings.TrimSpace(c.DataRoot) == "" {
		return unavailableLocal{why: "本机向量库管理器未装配：这个进程没接上数据根，推不出 qdrant.exe 该在哪儿"}
	}
	for _, ctor := range registeredLocalCtors() {
		if l := ctor(c); l != nil {
			return l
		}
	}
	return unavailableLocal{why: "本机向量库管理器未装配（没有注册过 kb.Local 实现类）"}
}
