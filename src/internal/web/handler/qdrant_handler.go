package handler

import (
	"context"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/kb"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// qdrantLocalFace 本 handler 用到的那十二样，形状就是 kb.Local 的整张接口。
//
// 为什么不直接收 *kb.Service：装配点在进程启动时才 kb.SetShared，而 handler 的构造发生在
// web 工厂里——把具体类型钉死就得让工厂依赖装配顺序（与 knowledgeFace 同一条理由）。
// 这里没有再往里收窄：状态、归属、起、停（含面板那枚代停）、集合的读与建、点的读与删、
// 以及一次不带副作用的连通性探测，全都得透到界面上；少一条就得由 handler 自己补一份判断，
// 而「handler 自己判了一份可用性」正是面板与画布节点各说一套的由来。
type qdrantLocalFace interface {
	Status(ctx context.Context) (kb.LocalReading, error)
	Owned() (pid int, ours bool)
	Start(ctx context.Context) (kb.LocalReading, error)
	Stop(ctx context.Context) (kb.LocalReading, error)
	StopAny(ctx context.Context) (kb.LocalReading, error)
	DeleteCollection(ctx context.Context, name string) (kb.LocalReading, error)
	CollectionDetail(ctx context.Context, name string) (kb.CollectionDetail, error)
	CreateCollection(ctx context.Context, name string, dim int) (kb.LocalReading, error)
	ClearCollection(ctx context.Context, name string) (kb.LocalReading, error)
	DeletePoints(ctx context.Context, collection string, ids []string) (int, error)
	Probe(ctx context.Context, baseURL string) kb.ProbeReading
	ScrollPoints(ctx context.Context, collection, q string, limit int, offset string) (kb.PointPage, error)
}

// QdrantHandler 本机向量库进程的 HTTP 出口：状态可读、可拉起、可收掉。
//
// 为什么桌面形态必须有这一族：知识库那条链上唯一的外部依赖是那个 qdrant.exe，而交付出去的桌面版
// 名下没有终端 —— 文档里那句「cd .mowen/qdrant && ./qdrant.exe」对一个双击图标的用户等于没说。
// 浏览器自己起不了进程，只能由这个已经跑着的进程代做（与开机自启同一条理由）。
//
// 代做的边界钉死在两条上，都来自本机量到的事实：
//   - **只停自己拉起的那一个**。判据是手里的进程句柄，不是端口反查进程表；应答端口的不是我们时
//     这里直接回一句实话。误停一个不是我们的进程，代价是用户别的程序没了。
//   - **端口已有人应答时绝不拉第二个**。一份 0.0.0.0:6333 在听时，第二个实例仍能把
//     127.0.0.1:6333 抢走并盖住真库，且不报地址冲突。
//
// 两条判据都住在实现类（kb/qdrant 的那份 Local）里，handler 只做 HTTP 语义的翻译：
// 判据在两处各写一遍，表现就是「面板说能停、按下去却停了别人的进程」。
type QdrantHandler struct {
	local func() qdrantLocalFace
	// autoStart 读的是 ai.kb.autoStart 的**现值**，不是读数里的一格。
	//
	// 为什么不并进 LocalReading：那一格的答案住在配置里，而 knobs 的唯一出处就是 kb.Config。
	// 让它再从本机进程管理器穿一遍（管理器确实拿着一份 rootCfg），等于同一件事有两个出处——
	// 于是「面板上那格说开，启动那一路按关走」这种分叉就有了长出来的地方，而 unavailableLocal
	// 那份兜底实现手里根本没有配置，只能恒答「关」，在未装配的那一眼上正好说反。
	autoStart func() bool
}

// NewQdrantHandler 构造。取管理器是延迟查找：工厂可能跑在 kb.SetShared 之前。
//
// kb.Shared() 返回 nil 时 .Local() 仍然安全（nil 接收者守卫），给的是那句「未装配」的解释器
// （unavailableLocal，不返回 nil），所以「知识域压根没接上」这一态不需要 handler 另写一套判断。
// 同一句理由管着 autoStart 那一格：Shared() 为 nil 时 Config() 给的是出厂默认，
// 于是「还没装配」那一眼读到的是旋钮的出厂值，而不是一个凭空的 false。
func NewQdrantHandler() *QdrantHandler {
	return &QdrantHandler{
		local:     func() qdrantLocalFace { return kb.Shared().Local() },
		autoStart: func() bool { return kb.Shared().Config().AutoStart },
	}
}

// NewQdrantHandlerWithLocal 注入替身（测试用；生产走 NewQdrantHandler）。
//
// 注入的是整张接口而不是某一格：要验的是三枚端点的状态码映射与「不是自己起的不代停」那条闸，
// 替身只填一格会让另一格走到 nil。
//
// 旋钮那一路**不**跟着注入走，仍然读 kb.Shared()：要验「这一格来自配置而不是读数」，
// 就得让替身压根没有那一格可给（LocalReading 里确实没有这个字段）。想量「关掉的样子」，
// 在测试里直接换掉那个未导出字段（见 TestQdrantAutoStartRidesEveryReadingResponse）。
func NewQdrantHandlerWithLocal(local func() qdrantLocalFace) *QdrantHandler {
	return &QdrantHandler{
		local:     local,
		autoStart: func() bool { return kb.Shared().Config().AutoStart },
	}
}

// Register 注册路由：GET 读（状态 / 集合详情 / 集合点样例），POST 写（起 / 停 / 建集合 / 清空 /
// 删集合 / 删点）与一次只读探测。
//
// 十条，且 routes.go 那张表必须逐字同步——两处的条数由 TestQdrantEndpointAgreesAcrossJsHandlerAndRouteTable
// 与 TestFunctionMapRoutesMatchRouteTable 各钉一遍。少一行登记的症状不是报错而是「面板点了没反应」
// （404 走到前端的 catch 里，成了一句看不出原因的失败）。
func (h *QdrantHandler) Register(r *services.Router) {
	r.Get("/api/ai/qdrant/status", h.statusRoute)
	r.Post("/api/ai/qdrant/start", h.startRoute)
	r.Post("/api/ai/qdrant/stop", h.stopRoute)
	r.Post("/api/ai/qdrant/collection-delete", h.deleteCollectionRoute)
	r.Get("/api/ai/qdrant/collection-points", h.collectionPointsRoute)
	r.Get("/api/ai/qdrant/collection-detail", h.collectionDetailRoute)
	r.Post("/api/ai/qdrant/collection-create", h.createCollectionRoute)
	r.Post("/api/ai/qdrant/collection-clear", h.clearCollectionRoute)
	r.Post("/api/ai/qdrant/points-delete", h.deletePointsRoute)
	r.Post("/api/ai/qdrant/probe", h.probeRoute)
}

// statusRoute 纯读：菜单展开、面板上那枚「刷新」、以及起/停之后的那一眼都走这里。
//
// 一次都不碰进程表、一次都不写盘——这条路由可以被任意频率打，而 start/stop 不行。
func (h *QdrantHandler) statusRoute(c *services.Ctx) error {
	reading, err := h.local().Status(c.R.Context())
	if err != nil {
		h.fail(c, "状态读取失败", err)
		return nil
	}
	c.Ok(h.statusJSON(reading))
	return nil
}

// collectionPointsRoute 一个集合的向量点样例，按游标分页（库信息格「点集合名看内容」那一面板的读口）。
//
// 纯读、GET：与 statusRoute 同一档「可以被任意频率打」。名字/过滤词/条数全走查询参数；
// 过滤词是用户现敲的子串（不是语法），空格保留原样交给实现类判空。
// 样例条数前端自选（默认 5、搜索 20），这里只做形状闸：非数字一律按缺省。
//
// offset 是上一页回的那枚 nextOffset，留空即从头扫。**不许由前端自己算**（`页码 × 每页条数`）：
// 带过滤词时实现类是「扫够 N 条才停」，命中密度不均，行号与偏移量根本不成比例。
//
// 回包**不**回显 name：查询串里带着它，界面那一格用的是集合表点进来的那一份——与 detailJSON
// 不投 name 同一条理由（一张没人读的键会让「投影键 ↔ 界面读键」那把双向围栏一路绿着）。
func (h *QdrantHandler) collectionPointsRoute(c *services.Ctx) error {
	name := strings.TrimSpace(c.R.URL.Query().Get("name"))
	if name == "" {
		c.Fail(400, "QD_COL_NAME_REQUIRED", "集合名为空")
		return nil
	}
	q := c.R.URL.Query().Get("q")
	limit := 5
	if n, err := strconv.Atoi(strings.TrimSpace(c.R.URL.Query().Get("limit"))); err == nil && n > 0 {
		limit = n
	}
	offset := strings.TrimSpace(c.R.URL.Query().Get("offset"))
	page, err := h.local().ScrollPoints(c.R.Context(), name, q, limit, offset)
	if err != nil {
		h.fail(c, "读集合样例失败", err)
		return nil
	}
	arr := jsonx.NewArray()
	for _, s := range page.Samples {
		arr.Add(jsonx.NewObject().
			Put("id", s.ID).
			Put("sourceName", s.SourceName).
			Put("chunkIdx", s.ChunkIdx).
			Put("text", s.Text).
			Put("media", s.Media).
			Put("payloadJson", s.PayloadJSON))
	}
	c.Ok(jsonx.NewObject().
		Put("samples", arr).
		Put("nextOffset", page.NextOffset).
		Put("scanned", page.Scanned).
		Put("truncated", page.Truncated))
	return nil
}

// startRoute 拉起本机程序并等它就绪。
//
// 同步返回（最坏等到实现类那句超时为止）：面板要的是「按下去之后那一格变成什么」，
// 异步就得再发一次状态读，而中间那次读会撞上「进程在但 /readyz 还不响」的窗口，
// 把一次正常启动画成一次失败。
func (h *QdrantHandler) startRoute(c *services.Ctx) error {
	reading, err := h.local().Start(c.R.Context())
	if err != nil {
		h.fail(c, "启动失败", err)
		return nil
	}
	c.Ok(h.statusJSON(reading))
	return nil
}

// stopRoute 收掉应答这个地址的那一个。
//
// 2026-10-11 用户裁定：面板上那枚「停止」按下去就要真的停——不再按 Owned 先挡一道 409。
// 「该不该动手」的判据整体下沉进实现类 StopAny：自己的孩子用句柄收；不是自己的，netstat 反查
// 在听 PID、tasklist 认映像名是 Qdrant 才代停，认不出/不是如实拒绝。退出路径（kb.Service.Close）
// 走的仍是实现类的 Stop（不是自己的绝不碰），与本路由无关。
func (h *QdrantHandler) stopRoute(c *services.Ctx) error {
	reading, err := h.local().StopAny(c.R.Context())
	if err != nil {
		h.fail(c, "停止失败", err)
		return nil
	}
	c.Ok(h.statusJSON(reading))
	return nil
}

// deleteCollectionRoute 删一个集合（库信息格「删除未使用集合」入口）。
//
// 只接受名字、只删那一个，绝不碰「知识库在用」的那一个（后端闸在 Local.DeleteCollection——
// 名字等于 ai.kb.collection 时直接拒，前端也根本不画那枚钮）。与起停同一口径：回包就是动作之后的
// 读数，面板一次往返画对；失败把原话递进 svc-note。动词用 POST 而非 DELETE：这块面板按约定
// （TestQdrantUnauthorizedFacesStayOut）不许出现 DELETE 动词的注册字面，而 DELETE 在这里也没有语义优势。
//
// 它不再是这块面板上唯一的删除面（2026-10-12 起了建集合/清空/删点三条）：那三条与它的分工是
// 「删一个没人引用的集合」最轻，所以它是唯一不带输入确认的写动作；清空与删点各自在界面上有一道闸。
func (h *QdrantHandler) deleteCollectionRoute(c *services.Ctx) error {
	name := strings.TrimSpace(c.Body().Str("name"))
	if name == "" {
		c.Fail(400, "QD_COL_NAME_REQUIRED", "集合名为空")
		return nil
	}
	reading, err := h.local().DeleteCollection(c.R.Context(), name)
	if err != nil {
		h.fail(c, "删除集合失败", err)
		return nil
	}
	c.Ok(h.statusJSON(reading))
	return nil
}

// collectionDetailRoute 一个集合的完整读数（库信息格「详情」那一面板的读口）。
//
// 纯读、GET，与 statusRoute 同一档「可以被任意频率打」。它**不**并进 status 的回包：
// 那张面板每多一列，Status 就要多 N 次回环（实现类 listCollections 已经是 N+1 了），
// 而详情只在用户点进那一个集合时才有用。
func (h *QdrantHandler) collectionDetailRoute(c *services.Ctx) error {
	name := strings.TrimSpace(c.Q("name"))
	if name == "" {
		c.Fail(400, "QD_COL_NAME_REQUIRED", "集合名为空")
		return nil
	}
	d, err := h.local().CollectionDetail(c.R.Context(), name)
	if err != nil {
		h.fail(c, "读集合详情失败", err)
		return nil
	}
	c.Ok(detailJSON(d))
	return nil
}

// createCollectionRoute 建一个空的向量集合（库信息格「新建集合」那一路的写口）。
//
// 2026-10-12 用户裁定开的面：此前全仓没有任何建集合的界面入口，只能等第一次检索去隐式建。
// 名字与维度的闸都在实现类（Local.CreateCollection）——那两头判据（名字会拼进 REST 路径、
// 维度决定这库能不能被本节点用）归核心层，handler 只翻译 HTTP 语义。
// 动词用 POST：与 collection-delete 同一口径，这块面板按约定不许出现 DELETE 字面。
func (h *QdrantHandler) createCollectionRoute(c *services.Ctx) error {
	name := strings.TrimSpace(c.Body().Str("name"))
	dim := c.Body().Int("dim")
	reading, err := h.local().CreateCollection(c.R.Context(), name, dim)
	if err != nil {
		h.fail(c, "建集合失败", err)
		return nil
	}
	c.Ok(h.statusJSON(reading))
	return nil
}

// clearCollectionRoute 清空一个集合的全部向量点、保留集合本身。
//
// 这一条要「把名字逐字打一遍」才放行，是这块面板上唯一的输入闸，理由要说清：
// 删未使用的集合，最坏结果是删掉一份没人引用的东西；清空**在用**的那一个，打掉的是用户
// 正在检索的整库向量，而它在 Qdrant 侧不可逆。名字对不上时回 400 一句原话，一次请求都不发。
// 这道闸住在 handler 而不是实现类：它是「界面确认够不够」的判断，不是「这个动作安不安全」的
// 领域判断——ClearCollection 将来被命令行或别的出口调用时，那里没有输入框，不该被这道闸挡住。
func (h *QdrantHandler) clearCollectionRoute(c *services.Ctx) error {
	name := strings.TrimSpace(c.Body().Str("name"))
	if name == "" {
		c.Fail(400, "QD_COL_NAME_REQUIRED", "集合名为空")
		return nil
	}
	if strings.TrimSpace(c.Body().Str("confirm")) != name {
		c.Fail(400, "QD_CLEAR_UNCONFIRMED",
			"清空是不可恢复的：请把集合名「"+name+"」逐字打一遍再提交（这不是走形式的确认，这一格真会拦下来）")
		return nil
	}
	reading, err := h.local().ClearCollection(c.R.Context(), name)
	if err != nil {
		h.fail(c, "清空集合失败", err)
		return nil
	}
	c.Ok(h.statusJSON(reading))
	return nil
}

// deletePointsRoute 按点 id 删掉一个集合里的若干条（向量点浏览面板的写口）。
//
// 回包 = 动作之后的整包读数 + 点名的条数：面板删完要立刻把点数改掉，一次往返画对
// （与 start/stop/删集合同一口径）。deleted 报的是**点名的**条数，不是服务端真实落点数——
// Qdrant 的 delete 回包里没有 deleted 那一列（本机 1.19.2 实测，见 store.go DeletePoints），
// 所以这一格不许画成「真删了 N 条」，界面那句写的是「已按点名删除 N 条」。
func (h *QdrantHandler) deletePointsRoute(c *services.Ctx) error {
	name := strings.TrimSpace(c.Body().Str("name"))
	ids := c.Body().StrList("ids")
	if name == "" {
		c.Fail(400, "QD_COL_NAME_REQUIRED", "集合名为空")
		return nil
	}
	deleted, err := h.local().DeletePoints(c.R.Context(), name, ids)
	if err != nil {
		h.fail(c, "删除向量点失败", err)
		return nil
	}
	reading, serr := h.local().Status(c.R.Context())
	if serr != nil {
		h.fail(c, "删完读状态失败", serr)
		return nil
	}
	out := h.statusJSON(reading)
	c.Ok(jsonx.NewObject().PutAll(out).Put("deleted", deleted))
	return nil
}

// probeRoute 只读探一次「这个地址是不是一个在应答的向量库」。
//
// 这一条存在的意义是把「改地址」与「试地址」分开：地址的唯一可写出处仍是节点配置那一格
// （ai.kb.kbServerUrl），面板上这枚钮既不写配置也不建 Store 实例，只回答「填进去会不会通」。
// 实现类那一头还压着三条：不带本机 API key、只打固定路径、一个字都不写。
// 动词用 POST 与 GET 之争在这里没有语义差别——它不改变任何状态，但请求体要带一个地址，
// 而 GET 的查询串会把带端口的地址原样写进访问日志；POST 至少不进 URL。
func (h *QdrantHandler) probeRoute(c *services.Ctx) error {
	base := strings.TrimSpace(c.Body().Str("baseUrl"))
	if base == "" {
		c.Fail(400, "QD_URL_REQUIRED", "地址是空的——先填一个再试")
		return nil
	}
	c.Ok(probeJSON(h.local().Probe(c.R.Context(), base)))
	return nil
}

// fail 把核心层的三种失败翻成三种状态码，各说一句人话。
//
// 顺序是有意的：拒绝要抢在「环境未就位」前面判吗？不——两者互斥，谁先判都一样。
// 真正要紧的是第三档：把「用户点出来的拒绝」混进 500，用户就只能来问人了，
// 而那句话本来就在错误原文里（「集合 X 是知识库当前在用的，不能删除」）。
// 判据走 kb.IsRefusal 这个类型，不再按错误原文的子串认：实现类改个标点就会让 400 静默变 500，
// 而单测里塞的假错误照抄同一个子串，一路绿到真线上。
func (h *QdrantHandler) fail(c *services.Ctx, prefix string, err error) {
	switch {
	case kb.IsRefusal(err):
		c.Fail(400, "QD_REFUSED", err.Error())
	case kb.IsUnavailable(err):
		c.Fail(400, "QDRANT_UNAVAILABLE", prefix+"："+err.Error())
	default:
		c.Fail(500, "QDRANT_FAILED", prefix+"："+err.Error())
	}
}

// detailJSON 集合详情的对外投影，与 readingJSON 里 collections 那几行**分开**。
//
// 不并进 readingJSON 有两个理由：一是那把 key 集合围栏
// （TestQdrantProjectedKeysAndShardReadsAreTheSameSet）按主面板的取值列判等，详情只在用户点进
// 一个集合时才读，混进去会让主面板多带六格永远空着的键；二是 Status 那一条的往返次数会被列数
// 放大（实现类的 listCollections 已经是 N+1）。
//
// 位置有约束：必须定义在 readingJSON **之前**，因为那把围栏是从 readingJSON 的定义行一路切到
// 文件末尾来收键名的。把新的投影写在它后面，等于把新面板的键塞进主面板那张表——症状是围栏红，
// 而不是行为错。
//
// 这里**不**回显 name：请求的查询串里就带着它，界面那一格用的也是集合表里点进来的那一份，
// 投影一枚没人读的键正是这把围栏要抓的形状（「这张表有十格、面板其实只画了九格」）。
// 键名那一张表由 static_qdrant_admin_fence_test.go 拿本片与 02d 的取值双向对账。
func detailJSON(d kb.CollectionDetail) jsonx.Object {
	arr := jsonx.NewArray()
	for _, f := range d.PayloadFields {
		arr.Add(jsonx.NewObject().
			Put("key", f.Key).
			Put("dataType", f.DataType).
			Put("points", f.Points))
	}
	return jsonx.NewObject().
		Put("status", d.Status).
		Put("pointsCount", d.PointsCount).
		Put("vectorSize", d.VectorSize).
		Put("distance", d.Distance).
		Put("segmentsCount", d.SegmentsCount).
		Put("indexedVectors", d.IndexedVectors).
		Put("optimizerStatus", d.OptimizerStatus).
		Put("onDiskPayload", d.OnDiskPayload).
		Put("payloadFields", arr).
		Put("active", d.Active)
}

// probeJSON 连通性探测的对外投影：四格，且只有探测失败时 reason 才有话。
//
// 同样不许并进 readingJSON：探的是**另一个地址**，混进主读数会出现「baseUrl 一格、
// 探的那地址另一格」，面板拿哪个都不对。
func probeJSON(p kb.ProbeReading) jsonx.Object {
	return jsonx.NewObject().
		Put("baseUrl", p.BaseURL).
		Put("reachable", p.Reachable).
		Put("version", p.Version).
		Put("reason", p.Reason)
}

// readingJSON 一次读数的对外投影。
//
// 为什么不直接 c.Ok(reading) 让 encoding/json 去拼：面板那侧的取值是一串裸字符串键名，
// 少一个键不会编译报错，也不会报错——那一格就永远空着。显式列一遍，围栏才能拿这张表点名是哪一格。
func readingJSON(r kb.LocalReading) jsonx.Object {
	arr := jsonx.NewArray()
	for _, col := range r.Collections {
		arr.Add(jsonx.NewObject().
			Put("name", col.Name).
			Put("status", col.Status).
			Put("pointsCount", col.PointsCount).
			Put("vectorSize", col.VectorSize).
			Put("active", col.Active))
	}
	return jsonx.NewObject().
		Put("baseUrl", r.BaseURL).
		Put("exePath", r.ExePath).
		Put("exePresent", r.ExePresent).
		Put("reachable", r.Reachable).
		Put("reason", r.Reason).
		Put("version", r.Version).
		Put("owned", r.Owned).
		Put("pid", r.Pid).
		Put("startedAtMs", r.StartedAtMs).
		Put("exitReason", r.ExitReason).
		Put("collections", arr)
}

// statusJSON 一份读数加上「这台机器上这份向量库，启动时会不会被自动拉起」那一格。
//
// 这一族七个出口（状态 / 起 / 停 / 建集合 / 清空 / 删集合 / 删点）回的都是「动作之后的整包读数」，
// 面板一次往返画对，所以那一格必须跟着**每一包**走，而不是只在 GET 里出现：只在 status 投的话，
// 用户按下「停止」之后那一格就会退回「—」，而配置一个字都没变。
//
// 位置有约束：必须定义在 readingJSON **之后**。那把双向围栏（TestQdrantProjectedKeysAndShardReadsAreTheSameSet）
// 是从 readingJSON 的定义行一路切到文件末尾来收键名的，写在它前面就等于造了一格「回包里有、
// 键表里没有」的读数——围栏红，而行为是对的。
//
// 值取自 h.autoStart（配置现值），不取自 r：LocalReading 里根本没有这一格，这正是「一个出处」的形状。
func (h *QdrantHandler) statusJSON(r kb.LocalReading) jsonx.Object {
	return jsonx.NewObject().PutAll(readingJSON(r)).Put("autoStart", h.autoStart())
}
