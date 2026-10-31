package handler

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/kb"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// WORKER_KB_PREFIX 知识库路由前缀。库按员工寻址：
// 一份库 = (workerId, 库名) 唯一，画布上那颗 knowledge 节点算库 id 用的就是这一对。
var WORKER_KB_PREFIX = "/api/ai/workers"

// knowledgeFace 本 handler 真正用到的那几样。
//
// 为什么不直接收 *kb.Service：装配点在进程启动时才 kb.SetShared，而 handler 的构造发生在
// web 工厂里——把具体类型钉死就得让工厂依赖装配顺序。更实际的一层是测试：
// 要验的只是 HTTP 的参数校验与状态码映射，为此真起 Qdrant、真加载 174MB 模型没有意义，
// 窄接口让替身能走完整条 handler 路径（含两条错误分支的响应体）。
//
// 生产注入的是 *kb.Service，它的方法全部带 nil 接收者守卫（§8.3），所以「服务没装配」
// 这一态不需要 handler 另写一套判断：Ready() 给原因、StatusLine() 给那句「未装配」，
// 两条写侧直接返回 Unavailable ——与真装配了一份但引擎起不来的路径完全同形。
//
// 写侧收的是 IngestAt / IngestUploadChunked 而不是裸 Ingest：画布节点上那格「向量库地址(kbServerUrl)」
// 是**读写两侧共用**的一个旋钮。接口里只留不带地址的那一条，面板灌目录就只能打默认那台，
// 而节点检索打的是覆写那台——症状是零召回，且台账上看不出任何异常。
//
// 读侧三条（PreviewChunks/SearchAt/DocChunks）与逐篇删除同样带 override：一张面板上「灌进哪儿」
// 与「查哪儿」「删哪儿」若是三处各解一遍缺省链，就会出现同一篇文档在界面上看得见、检索召不回。
type knowledgeFace interface {
	Ready() (bool, string)
	StatusLine() string
	Meta() kb.Meta
	// DefaultCorpusDir 源目录那一格留空时该灌哪儿（这个员工的工作目录）。
	// 与画布上那颗 knowledge 节点问的是同一个服务、同一个方法，面板与节点因此不可能各推一份。
	DefaultCorpusDir(workerWorkingDir, workerName string) string
	IngestAt(ctx context.Context, workerID, name, sourcePath, serverURLOverride string) (*kb.Base, *kb.IngestResult, error)
	// UploadPolicy 认哪些扩展名、单篇上限多少字节——面板的 accept 与拦人的那一条必须同值。
	UploadPolicy() (exts []string, maxBytes int64)
	// Config 切块与检索那四枚现值：面板三枚滑块的初值唯一出处（抄一份就是第二个出处，
	// 症状是「改了 ai.kb.chunkChars，滑块还停在 600」，以及预览与入库各按一把尺子）。
	Config() kb.Config
	// PreviewChunks 纯 CPU 切一遍给人看，不落盘、不嵌入、不连向量库。
	PreviewChunks(text string, maxChars, overlapChars int) []kb.Chunk
	// SearchAt 检索测试：寻址只经 At 一处（与写侧同一纪律，否则「面板查 B 台、向量在 A 台」＝零召回）。
	SearchAt(ctx context.Context, kbID, query string, topK int, minScore float64, serverURLOverride string) ([]kb.Hit, error)
	// DocChunks 逐块读回一篇的块正文（面板「文档块」那一格正文的唯一来源，出处是向量库不是台账）。
	DocChunks(ctx context.Context, kbID, docID, serverURLOverride string) ([]kb.Point, error)
	// DeleteDocAt 逐篇删除（先向量后台账，顺序在核心层）。
	DeleteDocAt(ctx context.Context, kbID, docID, serverURLOverride string) (int, error)
	// RefinedKnowledgePoints 读回一篇文档经大模型整理出的知识点全文（管理面板预览用）。
	// 按 docID 查台账取 ContentHash，再读 sidecar 文件 <DataRoot>/kb-refine/<hash>.md；寻址经 At 一处。
	RefinedKnowledgePoints(ctx context.Context, kbID, docID, serverURLOverride string) (string, error)
	// ───────── 块级写侧四条（面板「文档块」那一格的增 / 改 / 删，全部寻址经 At）─────────
	// EnsureManualDoc 取得或新建一条「面板凭空建出来、磁盘上没有源文件」的篇（Doc.Manual 的唯一生产者）。
	// 新增块时若用户填的是新文档标题，就先经这一条拿到 docID，再往它尾部追加块。
	EnsureManualDoc(ctx context.Context, kbID, title, serverURLOverride string) (*kb.Doc, error)
	// AppendChunk 往一篇尾部追加一块（序号＝现有最大值 + 1，不覆盖已有块）。
	AppendChunk(ctx context.Context, kbID, docID, text string, tags []string, serverURLOverride string) (*kb.ChunkReceipt, error)
	// UpdateChunk 按块序号就地编辑一块；返回 reembedded 供面板把「正文改了重嵌 / 只改标签不重嵌」那句说准。
	UpdateChunk(ctx context.Context, kbID, docID string, chunkIdx int, text string, tags []string, serverURLOverride string) (*kb.ChunkReceipt, bool, error)
	// DeleteChunks 删掉一篇里点名的若干块（逐块删除与「删除所选」批量删共用；按 id 精确删，不牵连其余块）。
	DeleteChunks(ctx context.Context, kbID, docID string, idxs []int, serverURLOverride string) (int, error)
	// IngestUploadChunked 上传入库带两枚切块参数：面板「向量化并写入」那一次真正走的那条。
	// 两个哨兵留空时它与 IngestUploadAt 逐字等价（WithChunking 认 0/−1 为「没改」并返回接收者），
	// 所以两条路不需要各注册一份：一个注入点、一套行为。
	IngestUploadChunked(ctx context.Context, workerID, name, sourcePath, serverURLOverride string,
		files []kb.UploadedFile, maxChars, overlapChars int) (*kb.UploadResult, error)
}

// KnowledgeHandler 知识库的 HTTP 出口：状态可读、目录可灌。
//
// 画布上那颗 knowledge 节点只读（检索时顺带懒建库），这里是唯一的「主动写」入口——
// 首跑那种「整目录建索引要几十分钟、卡在画布第一轮里」的体验，靠预先灌好绕开。
type KnowledgeHandler struct {
	owner *WorkerHandler
	face  func() knowledgeFace
}

// NewKnowledgeHandler 构造。取服务是延迟查找：工厂可能在 kb.SetShared 之前跑。
func NewKnowledgeHandler(owner *WorkerHandler) *KnowledgeHandler {
	return &KnowledgeHandler{owner: owner, face: func() knowledgeFace { return kb.Shared() }}
}

// NewKnowledgeHandlerWithFace 注入替身（测试用；生产走 NewKnowledgeHandler）。
func NewKnowledgeHandlerWithFace(owner *WorkerHandler, face func() knowledgeFace) *KnowledgeHandler {
	return &KnowledgeHandler{owner: owner, face: face}
}

// Register 注册路由。同一族前缀、多种动法：GET 读账/读篇/读块，POST 灌目录/传文件/预览/检索/新增块，
// PUT 编辑块，DELETE 逐篇删/逐块删。
//
// 建库与首灌是同一次调用（Ingest 里 ensureBase 先落库行）——拆成「先建空库、再入库」
// 会让「建了却从没灌过的库」成为一种可达状态，而它的 DocCount=0 与「灌过但全失败」在读数上一模一样。
//
// 预览与检索测试两条是**只读**：前者不连向量库（纯 CPU 切一遍），后者不写任何东西。
// 加删那一族时它们先于写侧存在，是为了让面板上「先把参数调对，再按写入」成为可能——
// 反过来（只能写完了才知道切成几块）就是把用户按在几十秒一次的嵌入上试参数。
//
// 块级写三条都挂在同一末段 /knowledge/chunks 上、按动词分开（GET 读回、POST 追加、PUT 编辑、DELETE 删）：
// 与 docs 那一末段挂 GET+DELETE 同一形状，不新增末段——多一个末段就多一处 JS↔RouteTable 要对齐的接线。
func (h *KnowledgeHandler) Register(r *services.Router) {
	p := WORKER_KB_PREFIX
	r.Get(p+"/:workerId/knowledge/bases", h.listBases)
	r.Post(p+"/:workerId/knowledge/bases", h.ingestBase)
	r.Post(p+"/:workerId/knowledge/uploads", h.uploadDocs)
	r.Post(p+"/:workerId/knowledge/preview", h.previewChunks)
	r.Post(p+"/:workerId/knowledge/search", h.searchTest)
	r.Get(p+"/:workerId/knowledge/docs", h.listDocs)
	r.Delete(p+"/:workerId/knowledge/docs", h.deleteDoc)
	r.Get(p+"/:workerId/knowledge/media", h.serveMedia)
	r.Get(p+"/:workerId/knowledge/chunks", h.listChunks)
	r.Post(p+"/:workerId/knowledge/chunks", h.addChunk)
	r.Put(p+"/:workerId/knowledge/chunks", h.editChunk)
	r.Delete(p+"/:workerId/knowledge/chunks", h.deleteChunks)
	r.Get(p+"/:workerId/knowledge/refined", h.refinedKnowledgePoints)
}

// listBases 列出本员工名下的库 + 整条链路能否真跑。
//
// ready/reason 与 statusLine 是节点输出里那两行的同源读数（同一个 Service 的 Ready()/StatusLine()），
// 不在这里另拼一份判断：两处清单各写一遍就是「面板说可用、节点报不可用」的由来。
func (h *KnowledgeHandler) listBases(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	f := h.face()
	ok, why := f.Ready()
	out := jsonx.NewObject().Put("ready", ok).Put("reason", why).Put("statusLine", f.StatusLine())
	arr := jsonx.NewArray()
	// meta 为 nil 是真实可达的一态（装配点没接上数据库），此时台账一行都读不到，
	// 但 ready 那半仍然要说——面板得能分清「连不上向量库」和「压根没台账」。
	var bases []*kb.Base
	if meta := f.Meta(); meta != nil {
		list, err := meta.ListBases(c.R.Context(), workerID)
		if err != nil {
			rethrow(err, "列出知识库失败")
		}
		bases = list
		for _, b := range bases {
			arr.Add(baseJSON(b))
		}
	}
	out.Put("bases", arr)
	// 节点绑定读数（2026-10-10 用户裁定「节点有的就用节点配置的数据，不用再在面板上显示切换」）：
	// 面板把那颗 knowledge 节点「数据目录/库名」两格的原话带上，这里推出它运行时会读的那条台账。
	// 推导只住这一处——前端自己按名字猜一遍，相对路径按谁的 cwd 展开、正反斜杠怎么归，
	// 任何一处口径不齐都会绑错库，症状是「面板看着绑上了、节点检索读的是另一条台账」。
	if nb := h.nodeBinding(c, workerID, bases); nb != nil {
		out.Put("node", nb)
	}
	// 上传那一张面板的开面板读数：认哪些扩展名、单篇上限、文件会落到哪一格、源目录留空时是谁。
	// 四样都从服务读而不是前端抄一份——抄了就有第二个出处，症状是「改了 ai.kb.includeExts，
	// 界面上还按旧清单拦人」，以及「面板说落在 A 目录、实际灌进了 B 目录」。
	exts, maxBytes := f.UploadPolicy()
	kc := f.Config()
	out.Put("upload", jsonx.NewObject().
		Put("exts", jsonx.StrArray(exts)).
		Put("maxBytes", maxBytes).
		// mediaMaxBytes 图片/音频/视频那一档上限（与文本不同量级，界面要把两档分开说；
		// 只报文本那一档的症状是用户看着「单篇不超过 2MB」以为视频传不进来）。
		Put("mediaMaxBytes", kc.MaxMediaBytes).
		Put("subDir", kb.UploadDirName).
		Put("defaultSourcePath", h.defaultCorpusDir(workerID)).
		// serverUrl＝全机默认的向量库地址（节点未单独配 kbServerUrl 时用的那一个）。
		// 它和 kbServerUrl 一块递面板，面板才好说清「实际会落到哪台」——前端不自己猜默认值，
		// 否则「面板显示 A、节点检索打 B」那种零召回就没人报得出来。
		Put("serverUrl", kc.QdrantBaseURL))
	// 三枚滑块的初值：与入库/检索读的是同一份 Config，面板不许自己抄字面量。
	// 抄了就有第二个出处，症状有两层——「改了 ai.kb.chunkChars，滑块还停在 600」，
	// 以及预览按抄来的那份切、真入库按配置那份切（账面 vs 实际对不上，本域最贵的那一档）。
	out.Put("chunk", jsonx.NewObject().
		Put("maxChars", kc.ChunkChars).
		Put("overlapChars", kc.ChunkOverlapChars))
	out.Put("search", jsonx.NewObject().
		Put("topK", kc.DefaultTopK).
		Put("minScore", kc.DefaultMinScore))
	c.Ok(out)
	return nil
}

// ingestBase 把一个本机目录灌进库（增量：只重灌内容变了的文档，磁盘上消失的会被剪掉）。
//
// 同步返回：本仓 server 故意没设 WriteTimeout（SSE 要长连接），一次请求跑几分钟不会被打断。
// 期间点第二下会排队跑同一个目录，那一次的产出只是 unchanged 计数——比并发起两条扫描线程
// 去抢同一批向量块便宜。
//
// 两格都可留空，缺省与画布上那颗 knowledge 节点同一套出处（同一个 Service.DefaultCorpusDir +
// 同一个 kb.DefaultBaseName）：面板按默认灌一次，节点那侧读到的就是同一条台账、同一批向量，
// 而不是两份各有一半的账。
func (h *KnowledgeHandler) ingestBase(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	sourcePath, name := h.resolveCorpus(workerID,
		c.Str("sourcePath", "sourcePath", "source_path"), c.Str("name", "name"))
	base, res, err := h.face().IngestAt(c.R.Context(), workerID, name, sourcePath,
		c.Str("serverUrl", "serverUrl", "server_url"))
	if err != nil {
		rethrowKbWrite(err, "知识库入库失败")
	}
	out := jsonx.NewObject().Put("base", baseJSON(base)).Put("ingest", ingestJSON(res))
	c.Ok(out)
	return nil
}

// nodeBinding 推「画布上那颗 knowledge 节点运行时会读哪条台账」。
//
// 面板把节点上「数据目录 / 库名」两格的原话（都可为空）随 GET 带上来，这里走与两个写侧
// 同一条缺省链：目录留空＝这个员工的工作目录，库名留空＝目录本身（kb.DefaultBaseName），
// 再按 kb.BaseID(workerID, 库名) 这把唯一的尺子对出台账行——行在就整行递回（base），
// 不在也把推出来的 (name, sourcePath, baseId) 递回，面板好在「灌一次就有了」与「挑一个库」
// 两种说法里挑对的那句。推不出缺省目录（数据根未接线）给 nil：面板回落到自行挑库那一档。
//
// 为什么宽版不用 resolveCorpus：那条在推不出目录时 panic 报 400——开面板读数不该有那一档，
// 读侧对「推不出」的正确回答是「没有绑定」，不是把面板拒之门外。
func (h *KnowledgeHandler) nodeBinding(c *services.Ctx, workerID string, bases []*kb.Base) jsonx.Object {
	sourcePath := strings.TrimSpace(c.Str("sourcePath"))
	if sourcePath == "" {
		sourcePath = h.defaultCorpusDir(workerID)
	}
	if sourcePath == "" {
		return nil
	}
	name := strings.TrimSpace(c.Str("name"))
	if name == "" {
		name = kb.DefaultBaseName(sourcePath)
	}
	id := kb.BaseID(workerID, name)
	out := jsonx.NewObject().Put("name", name).Put("sourcePath", sourcePath).Put("baseId", id)
	for _, b := range bases {
		if b.ID == id {
			out.Put("base", baseJSON(b))
			break
		}
	}
	return out
}

// kbUploadField 一枚上传文件在 multipart 里的字段名。三处出处（面板 append 的那枚、这里取的那枚、
// 围栏钉的那枚）必须拼出同一个字符串——写错的那一头的形状是「前端确实传了、后端收到零枚」，
// 而零枚那句报错长得像「用户没选文件」，谁也不会去查接线。
const kbUploadField = "files"

// kbUploadBodyMax 一次请求的总量上限。单篇上限是配置旋钮（ai.kb.maxFileBytes）在核心层逐枚判的，
// 这一枚只护住这个进程：没有它，一次「把整个知识库拖进来」的提交会把全部字节同时读进内存。
// 撞上它得到的是「请求体过大」而不是逐枚点名的退回文案，这一档只能由面板在选文件时先拦。
const kbUploadBodyMax = 64 << 20

// uploadDocs 收一批 multipart 文件（外加「正文」那一格粘进来的一份），写进源目录的上传子目录，
// 再走整目录那条增量链。
//
// 为什么落盘再扫，而不是「内存里直接切块入库」：增量、剪枝、台账、先删旧向量再写新的那四条口径
// 全仓只有一份（见 kb/upload.go 头部）。在内存里再实现一遍就是给同一批向量造第二个账本，
// 而这条域最贵的失效形态从来是「面板灌进去的篇数与节点检索到的篇数静默对不上」。
// 于是这一头只做三件事：验参数、把字节交给核心层、把回执投影出去。
//
// 正文粘贴走的是同一枚文件形状（UploadedFile），不是第二条写入链：它落进同一个 kb-uploads/ 子目录，
// 于是「面板里粘一段」与「磁盘上那份」在下一次扫描眼里完全同构——增量、剪枝、重灌那三条口径不用为
// 粘贴再各写一遍，也就不会出现「粘进去的那篇删不掉/扫不到」这种只属于一条路的孤儿形状。
func (h *KnowledgeHandler) uploadDocs(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, kbUploadBodyMax)
	defer func() {
		if c.R.MultipartForm != nil {
			c.R.MultipartForm.RemoveAll()
		}
	}()
	if err := c.R.ParseMultipartForm(kbUploadBodyMax); err != nil {
		panic(common.ErrBadRequest("上传要用 multipart/form-data 且单次总量不超过 " +
			strBytes(kbUploadBodyMax) + "：" + err.Error()))
	}
	hdrs := c.R.MultipartForm.File[kbUploadField]
	pasted := c.R.FormValue("text")
	title := strings.TrimSpace(c.R.FormValue("title"))
	hasPaste := strings.TrimSpace(pasted) != ""
	if len(hdrs) == 0 && !hasPaste {
		panic(common.ErrBadRequest("没有收到任何文件——请在面板里选择至少一个文档，或把内容直接粘进「正文」那一格"))
	}
	// 粘了正文却没标题：文件名由标题推（见 kb.PastedDocName），这一格空着就没法落盘。
	// 与其拿一份目录去接住无名内容（那会是一枚每次都不同的文件名，传一次多一篇），不如报死。
	if hasPaste && title == "" {
		panic(common.ErrBadRequest("粘贴正文要有「文档标题」——那一篇落盘的文件名由它推，标题留空就没法命名"))
	}
	files := make([]kb.UploadedFile, 0, len(hdrs)+1)
	for _, fh := range hdrs {
		src, err := fh.Open()
		if err != nil {
			rethrow(err, "打开上传文件失败")
		}
		data, err := io.ReadAll(src)
		_ = src.Close()
		if err != nil {
			rethrow(err, "读取上传文件失败")
		}
		files = append(files, kb.UploadedFile{Name: fh.Filename, Data: data})
	}
	if hasPaste {
		files = append(files, kb.UploadedFile{Name: kb.PastedDocName(title), Data: []byte(pasted)})
	}
	sourcePath, name := h.resolveCorpus(workerID, c.R.FormValue("sourcePath"), c.R.FormValue("name"))
	res, err := h.face().IngestUploadChunked(c.R.Context(), workerID, name, sourcePath,
		strings.TrimSpace(c.R.FormValue("serverUrl")), files,
		kbFormInt(c.R.FormValue("maxChars"), "maxChars", 0),
		kbFormInt(c.R.FormValue("overlapChars"), "overlapChars", -1))
	if err != nil {
		rethrowKbWrite(err, "知识库上传入库失败")
	}
	out := jsonx.NewObject().
		Put("base", baseJSON(res.Base)).
		Put("ingest", ingestJSON(res.Ingest)).
		Put("written", jsonx.StrArray(res.Written))
	c.Ok(out)
	return nil
}

// kbFormInt 把 multipart 里那一格收成核心层认的哨兵整数（留空＝这枚旋钮没填，交回 unset 那支）。
//
// 填了却不是个数时报死并点名哪一格，绝不静默回落：那一档的账面形状是「请求发出去了、参数没生效」，
// 症状与面板上那两枚滑块变成摆设完全一样（预览显示 3 块、库里进来 8 块），而这条链最贵的从来
// 不是报错，是这种谁也对不上的对不上。
func kbFormInt(raw, field string, unset int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return unset
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		panic(common.ErrBadRequest(field + " 要填整数（现在收到的是「" + raw + "」）"))
	}
	return n
}

// kbBodyInt 同上，取的是 JSON 请求体那一格：缺键给 unset，键在而值不是个数就报死。
func kbBodyInt(b jsonx.Object, field string, unset int) int {
	if !b.Has(field) {
		return unset
	}
	n, ok := jsonx.TryInt(b.Get(field))
	if !ok {
		panic(common.ErrBadRequest(field + " 要填整数"))
	}
	return n
}

// ───────────────────────── 管理面板那三条只读出口 ─────────────────────────

// previewChunks 把「正文」那一格切成入库会切成的那些块，纯回显：不落盘、不嵌入、不连向量库。
//
// 这一格存在的唯一理由是**试参数**：真写入一次要逐篇嵌入（本机几秒起、几百篇几分钟），
// 而把「每块最大字数」从 500 调到 800 该看到的是块数与每块字数，不是等一次嵌入。
// 尺子必须与写入同一条（Service.PreviewChunks 回落 s.cfg 而不是出厂默认）——预览 1 块、
// 写入 2 块就是这一族最贵的「账面 vs 实际」对不上，见 kb/manage.go 那一层的注释。
func (h *KnowledgeHandler) previewChunks(c *services.Ctx) error {
	// 路由整族按 :workerId 寻址：员工不存在时这里也要 404，而不是让面板对着一份查无此人的账算块。
	h.mustWorkerID(c)
	b := c.Body()
	text := b.Str("text")
	if strings.TrimSpace(text) == "" {
		panic(common.ErrBadRequest("正文是空的——预览切的是「正文」那一格的内容，现在什么都没有"))
	}
	chunks := h.face().PreviewChunks(text,
		kbBodyInt(b, "maxChars", 0), kbBodyInt(b, "overlapChars", -1))
	arr := jsonx.NewArray()
	for _, ch := range chunks {
		arr.Add(jsonx.NewObject().
			Put("idx", ch.Idx).
			Put("chars", utf8.RuneCountInString(ch.Text)).
			Put("text", ch.Text))
	}
	c.Ok(jsonx.NewObject().Put("total", len(chunks)).Put("chunks", arr))
	return nil
}

// searchTest 拿一句自然语言打一次真召回（读侧，不写任何东西）。
//
// topK/minScore 两种留空分开：这格没填→用配置现值，填了 0→显式不设门槛（kb.SearchFloor）。
// 两者共用一个数就是假旋钮——滑块拖到最左反而拿到配置里那 0.7 的门槛，症状是
// 「资料明明灌进去了，检索测试还是召不回」，而它长得完全像「库里真的没相关内容」。
func (h *KnowledgeHandler) searchTest(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	b := c.Body()
	kbID := strings.TrimSpace(b.Str("kbId"))
	if kbID == "" {
		panic(common.ErrBadRequest("检索要先选定一个知识库——请先灌一次文档，或在面板上方挑一份已有的库"))
	}
	if strings.TrimSpace(b.Str("query")) == "" {
		panic(common.ErrBadRequest("检索语句是空的"))
	}
	// 归属这道闸三条读侧共用（见 ownBase）：kbId 是 BaseID(workerId, 库名) 推出来的，
	// 地址上写的 :workerId 换一枚并不会换库——不查就是「列别人名下的篇目与磁盘路径」。
	h.ownBase(c, workerID, kbID)
	hits, err := h.face().SearchAt(c.R.Context(), kbID, b.Str("query"),
		kbBodyInt(b, "topK", 0), kb.SearchFloor(b.Has("minScore"), b.Float("minScore")),
		strings.TrimSpace(b.Str("serverUrl")))
	if err != nil {
		rethrowKbWrite(err, "知识库检索测试失败")
	}
	arr := jsonx.NewArray()
	for _, hit := range hits {
		arr.Add(jsonx.NewObject().
			Put("score", hit.Score).
			Put("idx", hit.Payload.ChunkIdx).
			Put("docId", hit.Payload.DocID).
			Put("docName", hit.Payload.SourceName).
			Put("sourcePath", hit.Payload.SourcePath).
			Put("chars", utf8.RuneCountInString(hit.Payload.Text)).
			// media 空串＝普通文本块。带上它，命中列表才说得清「这是第 30–60 秒那段视频」
			// 而不是一条只有文件名的文本——媒体没有正文，缺了这一列它就只剩一句标签文案。
			Put("media", hit.Payload.Media).
			Put("text", hit.Payload.Text))
	}
	c.Ok(jsonx.NewObject().Put("total", len(hits)).Put("hits", arr))
	return nil
}

// listChunks 逐块读回一篇的块正文（面板「文档块」那一格）。
//
// 正文只从向量库读，不从 SQLite 读（台账里根本没有那一列，见 kb/meta.go 头部）。
// 空 docId 在 handler 这一头就报 400：核心层同样拒，但那一头的拒绝是普通 error → 500，
// 而「面板漏传一枚参数」本该是 400 那一档（用户看得见的该是「该填的没填」，不是服务端 bug）。
func (h *KnowledgeHandler) listChunks(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	kbID := strings.TrimSpace(c.Str("kbId"))
	docID := strings.TrimSpace(c.Str("docId"))
	if kbID == "" || docID == "" {
		panic(common.ErrBadRequest("逐块读取要同时带 kbId 与 docId（docId 留空就是把整库扫进内存）"))
	}
	h.ownBase(c, workerID, kbID)
	h.mustDoc(c, kbID, docID)
	pts, err := h.face().DocChunks(c.R.Context(), kbID, docID,
		strings.TrimSpace(c.Str("serverUrl")))
	if err != nil {
		rethrowKbWrite(err, "读取文档块失败")
	}
	arr := jsonx.NewArray()
	for _, p := range pts {
		arr.Add(chunkJSON(p.Payload))
	}
	c.Ok(jsonx.NewObject().Put("total", len(pts)).Put("chunks", arr))
	return nil
}

// refinedKnowledgePoints 读回一篇文档经大模型整理出的知识点全文（管理面板预览用）。
//
// 只读：查台账取 ContentHash、再读 <DataRoot>/kb-refine/<hash>.md 那份 sidecar。它不连向量库、不嵌、不写。
// 归属那两道闸（ownBase + mustDoc）与逐篇删除同一套：不查就是「读别人名下的篇目与整理结果」。
func (h *KnowledgeHandler) refinedKnowledgePoints(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	kbID := strings.TrimSpace(c.Str("kbId"))
	docID := strings.TrimSpace(c.Str("docId"))
	if kbID == "" || docID == "" {
		panic(common.ErrBadRequest("读取知识点要同时带 kbId 与 docId（docId 留空就是「读整库的知识点」）"))
	}
	h.ownBase(c, workerID, kbID)
	h.mustDoc(c, kbID, docID)
	text, err := h.face().RefinedKnowledgePoints(c.R.Context(), kbID, docID,
		strings.TrimSpace(c.Str("serverUrl")))
	if err != nil {
		rethrowKbWrite(err, "读取知识点整理结果失败")
	}
	c.Ok(jsonx.NewObject().Put("text", text))
	return nil
}

// listDocs 一个库的文档列表（左侧那一栏）。回包只给台账现值 + 每条「还在盘上吗」。
//
// 篇数与块数不在这里另算一遍：库行那两列由核心层删除后刷新（refreshBaseCounts），面板读 base，
// 这里再求一个和就是同一份账的两个出处——「列表 7 篇、顶部写着 8 篇」那一档就是这么来的。
//
// 2026-10-11 用户裁定左侧文档列表加分页：page/pageSize 缺省时回落 1/8，
// 老调用（不带参数）自动拿到第一页；q 按 source_name LIKE 过滤。
func (h *KnowledgeHandler) listDocs(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	kbID := strings.TrimSpace(c.Str("kbId"))
	if kbID == "" {
		panic(common.ErrBadRequest("读取文档列表要先选定一个知识库"))
	}
	base := h.ownBase(c, workerID, kbID)
	page := 1
	if v := c.Q("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			page = n
		}
	}
	pageSize := 8
	if v := c.Q("pageSize"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			pageSize = n
		}
	}
	if pageSize > 200 {
		pageSize = 200
	}
	offset := (page - 1) * pageSize
	q := strings.TrimSpace(c.Str("q"))
	docs, total, err := h.face().Meta().ListDocsPaged(c.R.Context(), kbID, offset, pageSize, q)
	if err != nil {
		rethrow(err, "列出文档失败")
	}
	arr := jsonx.NewArray()
	for _, d := range docs {
		arr.Add(docJSON(d))
	}
	c.Ok(jsonx.NewObject().
		Put("base", baseJSON(base)).
		Put("docs", arr).
		Put("totalDocs", total).
		Put("page", page).
		Put("pageSize", pageSize))
	return nil
}

// deleteDoc 删掉一篇：先删它的向量块，再删台账行，最后删盘上那份源文件（顺序在核心层，与入库对称；
// 2026-10-11 用户裁定「删除时需要删除对应向量数据及目录下的文档」——文件那步归核心层，含门在 manage.go）。
//
// 删之前先在台账里点名这一篇（mustDoc）：拿一枚拼错的 docId 走到底，回包会是「删了 0 块 / 200」，
// 那是「点了删除什么也没发生，而界面上看不出区别」——本域最恨的正是这一档。
//
// 删完仍如实带一句 rescanWillRestore（判据不动，还是 kb.DocOnDisk 那一枚）：源文件此刻还在盘上
// （多半是删除被占用/权限挡了）⇒ 下一次整目录扫描会把这一篇灌回来。fileDeleted 说的是
// 「这一趟真把盘上那份也清掉了」，由删前删后各判一次 DocOnDisk 得出——不信任核心层的返回值，
// 两条链同源同判据。
// 库行的新计数不在这里回：面板删完紧接着要重画左侧那一栏，那一次 GET docs 读的就是刷新后的行。
func (h *KnowledgeHandler) deleteDoc(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	kbID := strings.TrimSpace(c.Str("kbId"))
	docID := strings.TrimSpace(c.Str("docId"))
	if kbID == "" || docID == "" {
		panic(common.ErrBadRequest("删除要同时带 kbId 与 docId（docId 留空等于整库删除的形状）"))
	}
	h.ownBase(c, workerID, kbID)
	doc := h.mustDoc(c, kbID, docID)
	wasOnDisk := kb.DocOnDisk(doc.SourcePath)
	deleted, err := h.face().DeleteDocAt(c.R.Context(), kbID, docID,
		strings.TrimSpace(c.Str("serverUrl")))
	if err != nil {
		rethrowKbWrite(err, "删除文档失败")
	}
	c.Ok(jsonx.NewObject().
		Put("deleted", deleted).
		Put("docName", doc.SourceName).
		Put("sourcePath", doc.SourcePath).
		Put("fileDeleted", wasOnDisk && !kb.DocOnDisk(doc.SourcePath)).
		Put("rescanWillRestore", kb.DocOnDisk(doc.SourcePath)))
	return nil
}

// serveMedia 把一篇的盘上源文件递给浏览器（GET /knowledge/media?kbId=&docId=）。
//
// 读者是检索测试的命中卡：媒体命中没有正文可看（正文那一行只是一句「[图片/音频/视频] 文件名」），
// 卡片右端要出预览——图片可放大，音频/视频可直接播放——<img>/<audio>/<video> 得有一个
// 能取到媒体本体的地址，这一条就是它。
// 归属闸（ownBase+mustDoc）与四道内容门（manual 豁免 / 库源目录包含 / 只收图片音频视频 / 盘上真在）
// 全在核心层 PreviewableMediaPath 一处：删除链 removeDocSourceFile 与这里共用同一套判据，
// 两处各解一遍早晚漂成「删得掉的预览不了」。
//
// 回的不是 JSON 信封而是文件字节（http.ServeContent：按扩展名给 Content-Type、支持 Range——
// 图片、音频、视频预览都吃这一套）。Cache-Control: no-store：源文件可被重灌/删除，
// 盘上现状变了，界面不许还端着上一轮的缓存。
func (h *KnowledgeHandler) serveMedia(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	kbID := strings.TrimSpace(c.Str("kbId"))
	docID := strings.TrimSpace(c.Str("docId"))
	if kbID == "" || docID == "" {
		panic(common.ErrBadRequest("取媒体预览要同时带 kbId 与 docId"))
	}
	base := h.ownBase(c, workerID, kbID)
	doc := h.mustDoc(c, kbID, docID)
	path, err := kb.PreviewableMediaPath(base.SourcePath, doc)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	f, err := os.Open(path)
	if err != nil {
		panic(common.ErrNotFound("源文件打不开：" + filepath.Base(path)))
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		panic(common.ErrNotFound("源文件读不到元数据：" + filepath.Base(path)))
	}
	c.W.Header().Set("Cache-Control", "no-store")
	http.ServeContent(c.W, c.R, filepath.Base(path), st.ModTime(), f)
	return nil
}

// ───────────────────────── 块级写侧三条出口（新增 / 编辑 / 删块） ─────────────────────────

// addChunk 往一篇文档追加一块（POST /knowledge/chunks）。
//
// 归属这一族与读侧同三道闸：ownBase 认库、存在才继续；给了 docId 就 mustDoc 点名这一篇；
// 只给了新标题（docName）就先 EnsureManualDoc 建一条磁盘上没有文件的 manual 篇（Doc.Manual 的唯一生产者），
// 再往它尾部追加。两者都没给报 400——那是面板接线掉了的形状，绝不能拿一份「谁也不是」的 docID 往下写。
// 空正文在 handler 就报 400（核心层同样拒，但那一头是普通 error→500；「该填的没填」本该是 400）。
func (h *KnowledgeHandler) addChunk(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	b := c.Body()
	kbID := strings.TrimSpace(b.Str("kbId"))
	if kbID == "" {
		panic(common.ErrBadRequest("新增文档块要先选定一个知识库"))
	}
	if strings.TrimSpace(b.Str("text")) == "" {
		panic(common.ErrBadRequest("新增文档块要填正文（空白正文灌进去只是一块召不回的空气）"))
	}
	h.ownBase(c, workerID, kbID)
	docID := strings.TrimSpace(b.Str("docId"))
	docName := strings.TrimSpace(b.Str("docName"))
	if docID == "" && docName == "" {
		panic(common.ErrBadRequest("新增文档块要指定归属的文档——挑一篇已有文档，或给它一个新标题由面板新建"))
	}
	ctx := c.R.Context()
	override := strings.TrimSpace(b.Str("serverUrl"))
	if docID == "" {
		doc, err := h.face().EnsureManualDoc(ctx, kbID, docName, override)
		if err != nil {
			rethrowKbWrite(err, "新增文档失败")
		}
		docID = doc.ID
	} else {
		h.mustDoc(c, kbID, docID)
	}
	rec, err := h.face().AppendChunk(ctx, kbID, docID, b.Str("text"), b.StrList("tags"), override)
	if err != nil {
		rethrowKbWrite(err, "新增文档块失败")
	}
	c.Ok(jsonx.NewObject().Put("chunk", receiptJSON(rec)))
	return nil
}

// editChunk 按块序号就地编辑一块（PUT /knowledge/chunks）。
//
// reembedded 回包给面板：正文变了＝重嵌（true）、只改标签＝不重嵌（false），界面上那句提示的唯一事实来源。
// idx 缺失/为负/非整数一律 400（那是接线那一档）；核心层里「这篇没有第 N 块」是 Unavailable→400，
// 「环境没就位」也是 400，两者都与人话文案走 rethrowKbWrite。
func (h *KnowledgeHandler) editChunk(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	b := c.Body()
	kbID := strings.TrimSpace(b.Str("kbId"))
	docID := strings.TrimSpace(b.Str("docId"))
	if kbID == "" || docID == "" {
		panic(common.ErrBadRequest("编辑文档块要同时带 kbId 与 docId"))
	}
	if !b.Has("idx") {
		panic(common.ErrBadRequest("编辑文档块要指定块序号 idx"))
	}
	idx, ok := jsonx.TryInt(b.Get("idx"))
	if !ok || idx < 0 {
		panic(common.ErrBadRequest("块序号 idx 要是非负整数"))
	}
	if strings.TrimSpace(b.Str("text")) == "" {
		panic(common.ErrBadRequest("编辑文档块要填正文——要清空请改用删除，别留一块什么都没有却占着计数"))
	}
	h.ownBase(c, workerID, kbID)
	h.mustDoc(c, kbID, docID)
	rec, reembedded, err := h.face().UpdateChunk(c.R.Context(), kbID, docID, idx,
		b.Str("text"), b.StrList("tags"), strings.TrimSpace(b.Str("serverUrl")))
	if err != nil {
		rethrowKbWrite(err, "编辑文档块失败")
	}
	out := jsonx.NewObject().Put("reembedded", reembedded)
	if rec != nil {
		out.Put("chunk", receiptJSON(rec))
	}
	c.Ok(out)
	return nil
}

// deleteChunks 删掉一篇里点名的若干块（DELETE /knowledge/chunks，逐块删除与「删除所选」批量删共用）。
//
// idxs 从 JSON 请求体收（数组塞不进查询串，api 会给 DELETE 也带上 body）。空列表、含负值、非整数都在
// handler 报 400——那是接线那一档；核心层的 DeleteChunks 也拒空/拒负（同一条条款两头顶着，少一头就是
// 「删 0 块也报成功」或「拿负序号去撞一个不存在的点」）。docId 先 mustDoc 点名，形状与逐篇删除一致。
func (h *KnowledgeHandler) deleteChunks(c *services.Ctx) error {
	workerID := h.mustWorkerID(c)
	b := c.Body()
	kbID := strings.TrimSpace(b.Str("kbId"))
	docID := strings.TrimSpace(b.Str("docId"))
	if kbID == "" || docID == "" {
		panic(common.ErrBadRequest("删除文档块要同时带 kbId 与 docId"))
	}
	idxs, ok := bodyIntList(b, "idxs")
	if !ok {
		panic(common.ErrBadRequest("删除文档块要给出块序号列表 idxs（至少一枚非负整数）"))
	}
	h.ownBase(c, workerID, kbID)
	h.mustDoc(c, kbID, docID)
	deleted, err := h.face().DeleteChunks(c.R.Context(), kbID, docID, idxs,
		strings.TrimSpace(b.Str("serverUrl")))
	if err != nil {
		rethrowKbWrite(err, "删除文档块失败")
	}
	c.Ok(jsonx.NewObject().Put("deleted", deleted))
	return nil
}

// bodyIntList 从请求体里那一格收一组非负整数（用于 idxs）。缺键、空数组、含非整数或负值一律判不通过，
// 由调用方报 400：把「接线掉了」读成「用户什么都没选」会把真因盖住。
func bodyIntList(b jsonx.Object, field string) ([]int, bool) {
	a := b.Arr(field)
	if a == nil || a.Size() == 0 {
		return nil, false
	}
	out := make([]int, 0, a.Size())
	for i := 0; i < a.Size(); i++ {
		n, ok := jsonx.TryInt(a[i])
		if !ok || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// receiptJSON 一次块写操作回执的投影。与 chunkJSON 同一份形状（面板拿回执就地更新那一张卡，
// 不需要为了刷新正文再发一次 GET），两处各写一套就会出现「读回的块有 tags、写回的块没 tags」这种分叉。
func receiptJSON(rec *kb.ChunkReceipt) jsonx.Object {
	return chunkJSON(kb.Payload{DocID: rec.DocID, ChunkIdx: rec.ChunkIdx,
		Text: rec.Text, Tags: rec.Tags, UpdatedAt: rec.UpdatedAt})
}

// ownBase 按 kbId 读库行，并确认它属于地址上那位员工。
//
// 三条读侧与块级写侧共用这一道闸。不查归属的形状：kbId 是从 (workerId, 库名) 推出来的，
// 把地址里的 :workerId 换成自己的、kbId 仍填别人名下的那一枚，就能列出他人文档的标题与磁盘路径。
// 台账没装配是真实可达的一态（装配点没接数据库），那一态报 400 并说清是哪一头——
// 报 500 会让人去重启服务器，而该做的是接上数据根。
func (h *KnowledgeHandler) ownBase(c *services.Ctx, workerID, kbID string) *kb.Base {
	meta := h.face().Meta()
	if meta == nil {
		panic(common.ErrBadRequest("知识库台账未装配（数据库连接缺失），读不到库行"))
	}
	base, err := meta.GetBase(c.R.Context(), kbID)
	if err != nil {
		rethrow(err, "读知识库台账失败")
	}
	if base == nil {
		panic(common.ErrNotFound("台账里没有这个知识库：" + kbID))
	}
	if base.WorkerID != workerID {
		panic(common.ErrForbidden("知识库 " + base.Name + " 不属于这个员工"))
	}
	return base
}

// mustDoc 在台账里点名一篇（找不到给 404，而不是让调用方拿一枚空指针往下走）。
func (h *KnowledgeHandler) mustDoc(c *services.Ctx, kbID, docID string) *kb.Doc {
	docs, err := h.face().Meta().ListDocs(c.R.Context(), kbID)
	if err != nil {
		rethrow(err, "列出文档失败")
	}
	for _, d := range docs {
		if d.ID == docID {
			return d
		}
	}
	panic(common.ErrNotFound("台账里没有这一篇：" + docID + "（也许刚被下一次扫描剪掉，请点刷新）"))
}

// rethrowKbWrite 两条写侧共用的状态码映射（一处一套就是「同一个错在两个按钮上给出两种码」）：
//   - 「环境没就位」→ 400 并带上那句人话原因：报成 500 等于把它归给服务端 bug，
//     用户看不出该去起 Qdrant / 换 CGO 版二进制（核心层用 ErrNotAvailable 一个类型把两类隔开）。
//   - 「这批文件里有不收的」→ 400 原话递出：那是用户能自己改好再传一次的一档，
//     包成 500 就等于告诉人家「传不上去是服务器的错」。
//   - 其余 → 500（真 bug 不许被上面两条一起吞掉）。
func rethrowKbWrite(err error, fallback string) {
	switch {
	case err == nil:
		return
	case kb.IsUnavailable(err):
		panic(common.ErrBadRequest("知识库当前不可用：" + err.Error()))
	case kb.IsRejectedUpload(err):
		panic(common.ErrBadRequest(err.Error()))
	}
	rethrow(err, fallback)
}

// resolveCorpus 把面板给的（可能留空的）两格收成写侧那对参数。两个写侧共用同一条缺省链：
// 一处推、一处不推就会出现「按钮灌进 A 目录、节点读的是 B 目录」，而台账上看不出任何异常。
//
// 推不出缺省目录时报死并点名该去哪一格手工填，一次都不许往下走：空串递进核心层会被
// resolveDir 那句「知识库源目录未填写」接住，那等于把「这个进程没接数据根」伪装成「用户自己没填」。
func (h *KnowledgeHandler) resolveCorpus(workerID, rawPath, rawName string) (string, string) {
	sourcePath := strings.TrimSpace(rawPath)
	if sourcePath == "" {
		sourcePath = h.defaultCorpusDir(workerID)
	}
	if sourcePath == "" {
		// 走到这里只有两种成因：这个进程没接数据根（装配点没递 WorkspaceRoot），或员工行读不出。
		// 后者在本函数开头就被 404 拦掉了，所以这句只说前者。
		panic(common.ErrBadRequest("知识库源目录留空，而这个员工的工作目录也推不出来（数据根未接线）——" +
			"请在面板「数据目录(kbRootPath)」那一格里手工填一个本机目录"))
	}
	name := strings.TrimSpace(rawName)
	if name == "" {
		name = kb.DefaultBaseName(sourcePath)
	}
	return sourcePath, name
}

// strBytes 把字节数念成 MB（一句以内，不带小数点尾巴）。
func strBytes(n int64) string {
	return strconv.FormatInt(n>>20, 10) + "MB"
}

// defaultCorpusDir 源目录留空时该灌哪儿：这个员工的工作目录，缺省口径与节点、与文件工具同源。
// 拿不到员工或装配点没递数据根时给空串，由调用方报 400——不能让 Ingest 拿空路径去扫盘。
func (h *KnowledgeHandler) defaultCorpusDir(workerID string) string {
	w := h.owner.WorkerByID(workerID)
	if w == nil {
		return ""
	}
	return h.face().DefaultCorpusDir(w.WorkingDir, w.Name)
}

// mustWorkerID 校验 worker 存在并返回其 id。
//
// 不用 WorkerHandler.mustWorker：它读的是 :id，本族路由的参数名是 :workerId，
// 拿错参数名会让任何 workerId 都查不到、恒报 404。
func (h *KnowledgeHandler) mustWorkerID(c *services.Ctx) string {
	id := c.Param("workerId")
	if w := h.owner.WorkerByID(id); w == nil {
		panic(common.ErrNotFound("worker 不存在: " + id))
	}
	return id
}

// baseJSON 库行的对外投影。字段名与 knowledge_bases 的列对齐，前端直接抄无需再翻。
//
// serverUrl 那一列必须递出去：它是「向量此刻落在哪台上」的唯一读数。面板上灌一次、节点上检索一次，
// 两边都只看得见篇数与块数时，「打的是另一台 server」这种零召回就没有任何对得上的地方。
func baseJSON(b *kb.Base) jsonx.Object {
	return jsonx.NewObject().
		Put("id", b.ID).
		Put("workerId", b.WorkerID).
		Put("name", b.Name).
		Put("sourcePath", b.SourcePath).
		Put("serverUrl", b.ServerURL).
		Put("status", b.Status).
		Put("docCount", b.DocCount).
		Put("chunkCount", b.ChunkCount).
		Put("lastError", b.LastError).
		Put("ingestedAt", b.IngestedAt)
}

// ingestJSON 本次入库的计数明细。errors 是逐篇失败原因（核心层最多留 8 条）。
func ingestJSON(r *kb.IngestResult) jsonx.Object {
	return jsonx.NewObject().
		Put("scanned", r.Scanned).
		Put("unchanged", r.Unchanged).
		Put("added", r.Added).
		Put("updated", r.Updated).
		Put("skipped", r.Skipped).
		Put("failed", r.Failed).
		Put("pruned", r.Pruned).
		Put("chunks", r.Chunks).
		Put("durationMs", r.DurationMs).
		Put("errors", r.Errors)
}

// docJSON 台账里一篇的对外投影。
//
// onDisk 那一列是删除之后那句提示的唯一读数（kb.DocOnDisk 与扫描侧同一个判据：文件在不在，
// 不是内容变没变）。判据放在核心层而不是这里现算 os.Stat：两条「读盘」的链各有判据时，
// 面板会说「还在盘上、下次会灌回来」，而扫描侧根本不认它。
func docJSON(d *kb.Doc) jsonx.Object {
	return jsonx.NewObject().
		Put("id", d.ID).
		Put("kbId", d.KBID).
		Put("name", d.SourceName).
		Put("ext", filepath.Ext(d.SourceName)).
		Put("sourcePath", d.SourcePath).
		Put("chunkCount", d.ChunkCount).
		Put("bytes", d.Bytes).
		Put("status", d.Status).
		Put("lastError", d.LastError).
		Put("ingestedAt", d.IngestedAt).
		Put("onDisk", kb.DocOnDisk(d.SourcePath)).
		Put("manual", d.Manual)
}

// chunkJSON 一块的对外投影（面板「文档块」那一格每张卡的读数）。
//
// idx 是这篇内的稳定位置键（编辑/删除都按它定位，见 kb/chunk_write.go 顶部）——勾选批量删、
// 打开编辑抽屉都靠它，所以它必须逐块递出而不是让前端按数组下标自己数（删过中间一块后下标与 idx 会分叉）。
// tags 取自向量库 payload 那一列（nil 解成空数组，界面按空处理，不留 undefined 的假读数）。
func chunkJSON(p kb.Payload) jsonx.Object {
	return jsonx.NewObject().
		Put("idx", p.ChunkIdx).
		Put("chars", utf8.RuneCountInString(p.Text)).
		Put("text", p.Text).
		Put("updatedAt", p.UpdatedAt).
		// media：这一块是图片/音频/视频时给出模态与时间范围（"video@30-60"），文本块为空串。
		// 面板那一格要按它决定「能不能编辑正文」——媒体块的向量不是由 Text 推出来的，
		// 让用户当成文本去改，改完重嵌就得到一条「按标签文案算出来的」向量，与原媒体毫无关系。
		Put("media", p.Media).
		Put("tags", jsonx.StrArray(p.Tags))
}
