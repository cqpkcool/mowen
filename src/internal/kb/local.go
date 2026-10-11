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
	// ScrollPoints 取一个集合里**前 limit 条**向量点样例（库信息格「点集合名看内容」的唯一读口）。
	// q 非空时按块正文/篇名/文档 id 的子串过滤（大小写不敏感），扫到凑满 limit 或扫完全库为止；
	// 扫描量有上限兜底（实现类常量），绝不为几条样例把整库拖进一次请求。
	ScrollPoints(ctx context.Context, collection, q string, limit int) ([]PointSample, error)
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

func (u unavailableLocal) ScrollPoints(context.Context, string, string, int) ([]PointSample, error) {
	return nil, Unavailable("%s", u.why)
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
