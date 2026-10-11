package handler

import (
	"context"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/kb"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// qdrantLocalFace 本 handler 用到的那五样，形状就是 kb.Local 的整张接口。
//
// 为什么不直接收 *kb.Service：装配点在进程启动时才 kb.SetShared，而 handler 的构造发生在
// web 工厂里——把具体类型钉死就得让工厂依赖装配顺序（与 knowledgeFace 同一条理由）。
// 这里没有再往里收窄：状态、归属、起、停（含面板那枚代停）都得透到界面上，少一条就得由
// handler 自己补一份判断，而「handler 自己判了一份可用性」正是面板与画布节点各说一套的由来。
type qdrantLocalFace interface {
	Status(ctx context.Context) (kb.LocalReading, error)
	Owned() (pid int, ours bool)
	Start(ctx context.Context) (kb.LocalReading, error)
	Stop(ctx context.Context) (kb.LocalReading, error)
	StopAny(ctx context.Context) (kb.LocalReading, error)
	DeleteCollection(ctx context.Context, name string) (kb.LocalReading, error)
	ScrollPoints(ctx context.Context, collection, q string, limit int) ([]kb.PointSample, error)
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
}

// NewQdrantHandler 构造。取管理器是延迟查找：工厂可能跑在 kb.SetShared 之前。
//
// kb.Shared() 返回 nil 时 .Local() 仍然安全（nil 接收者守卫），给的是那句「未装配」的解释器
// （unavailableLocal，不返回 nil），所以「知识域压根没接上」这一态不需要 handler 另写一套判断。
func NewQdrantHandler() *QdrantHandler {
	return &QdrantHandler{local: func() qdrantLocalFace { return kb.Shared().Local() }}
}

// NewQdrantHandlerWithLocal 注入替身（测试用；生产走 NewQdrantHandler）。
//
// 注入的是整张接口而不是某一格：要验的是三枚端点的状态码映射与「不是自己起的不代停」那条闸，
// 替身只填一格会让另一格走到 nil。
func NewQdrantHandlerWithLocal(local func() qdrantLocalFace) *QdrantHandler {
	return &QdrantHandler{local: local}
}

// Register 注册路由：GET 读状态 / 读集合点样例，POST 起 / 停 / 删除集合。
func (h *QdrantHandler) Register(r *services.Router) {
	r.Get("/api/ai/qdrant/status", h.statusRoute)
	r.Post("/api/ai/qdrant/start", h.startRoute)
	r.Post("/api/ai/qdrant/stop", h.stopRoute)
	r.Post("/api/ai/qdrant/collection-delete", h.deleteCollectionRoute)
	r.Get("/api/ai/qdrant/collection-points", h.collectionPointsRoute)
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
	c.Ok(readingJSON(reading))
	return nil
}

// collectionPointsRoute 一个集合的向量点样例（库信息格「点集合名看内容」那一面板的读口）。
//
// 纯读、GET：与 statusRoute 同一档「可以被任意频率打」。名字/过滤词/条数全走查询参数；
// 过滤词是用户现敲的子串（不是语法），空格保留原样交给实现类判空。
// 样例条数前端自选（默认 5、搜索 20），这里只做形状闸：非数字一律按缺省。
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
	samples, err := h.local().ScrollPoints(c.R.Context(), name, q, limit)
	if err != nil {
		if kb.IsUnavailable(err) {
			c.Fail(400, "QDRANT_UNAVAILABLE", "读集合样例失败："+err.Error())
			return nil
		}
		c.Fail(500, "QDRANT_FAILED", "读集合样例失败："+err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	for _, s := range samples {
		arr.Add(jsonx.NewObject().
			Put("id", s.ID).
			Put("sourceName", s.SourceName).
			Put("chunkIdx", s.ChunkIdx).
			Put("text", s.Text).
			Put("media", s.Media))
	}
	c.Ok(jsonx.NewObject().
		Put("name", name).
		Put("samples", arr))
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
	c.Ok(readingJSON(reading))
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
	c.Ok(readingJSON(reading))
	return nil
}

// deleteCollectionRoute 删一个集合（库信息格「删除未使用集合」入口）。
//
// 这是这块面板上 status/start/stop 之外唯一的写动作：只接受名字、只删那一个，绝不碰
// 「知识库在用」的那一个（后端闸在 Local.DeleteCollection——名字等于 ai.kb.collection 时直接拒，
// 前端也根本不画那枚钮）。与三枚原路由同一口径：回包就是动作之后的读数，面板一次往返画对；
// 失败把原话递进 svc-note。动词用 POST 而非 DELETE：这块面板按约定（TestQdrantUnauthorizedFacesStayOut）
// 不许出现 DELETE 动词的注册字面，而 DELETE 在这里也没有语义优势。
func (h *QdrantHandler) deleteCollectionRoute(c *services.Ctx) error {
	name := strings.TrimSpace(c.Body().Str("name"))
	if name == "" {
		c.Fail(400, "QD_COL_NAME_REQUIRED", "集合名为空")
		return nil
	}
	reading, err := h.local().DeleteCollection(c.R.Context(), name)
	if err != nil {
		// 删的是在用的集合、或名字非法：这两条是用户能触到的「拒绝」，给 400 说人话；
		// 其余（连不上、服务端 5xx）才归 500。判据原文就带「不能删除」「非法字符」字样。
		if strings.Contains(err.Error(), "不能删除") || strings.Contains(err.Error(), "非法字符") {
			c.Fail(400, "QD_COL_DELETE_REFUSED", err.Error())
			return nil
		}
		h.fail(c, "删除集合失败", err)
		return nil
	}
	c.Ok(readingJSON(reading))
	return nil
}
// 或把程序放到那个目录里），其余才是 500。与 KnowledgeHandler.ingestBase 同一口径：
// 两类混成一个 500，用户就只能来问人了。
func (h *QdrantHandler) fail(c *services.Ctx, prefix string, err error) {
	if kb.IsUnavailable(err) {
		c.Fail(400, "QDRANT_UNAVAILABLE", prefix+"："+err.Error())
		return
	}
	c.Fail(500, "QDRANT_FAILED", prefix+"："+err.Error())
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
