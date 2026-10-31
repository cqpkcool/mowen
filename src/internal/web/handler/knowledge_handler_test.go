package handler

// 知识库 HTTP 出口（P5）的行为用例。
//
// 台账那一格用真 *kb.Service + 真 sqlite（schema 已由 dao.NewFactory 迁到 v17），
// 入库那一格用窄接口替身：成功路径需要真起 Qdrant + 真加载 174MB 模型，那验的就不再是
// 「HTTP 形状对不对」。反过来 listBases 刻意用真 Service——面板上那句「能不能用」必须与
// 画布节点报的是同一句话，接替身就等于让这条承诺失去对照。
//
// 一条贯穿的判据：**没走到产品码的格子必须被数出来**（fake.calls），否则
// 「报 400 是因为参数校验、还是因为后面炸了」在断言里分不开。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/chat"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/kb"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// kbFaceStub knowledgeFace 的替身：只记账，不碰模型与向量库。
type kbFaceStub struct {
	ready   bool
	reason  string
	line    string
	meta    kb.Meta
	base    *kb.Base
	res     *kb.IngestResult
	err     error
	calls   int
	gotWid  string
	gotName string
	gotPath string
	gotCtx  context.Context

	// 写侧两条路共用同一组「收到了什么」的读数：第七枚旋钮（向量库地址覆写）在两条上必须都往下递，
	// 各记一份账就会出现「按钮认地址、灌目录不认」。
	gotOverride string
	up          *kb.UploadResult
	upErr       error
	upCalls     int
	gotFiles    []kb.UploadedFile

	exts        []string // UploadPolicy 给什么（面板的 accept 与拦人的那一条）
	maxBytes    int64
	policyCalls int

	corpus      string // DefaultCorpusDir 那格留空时给什么（空串＝这个进程推不出工作目录）
	corpusCalls int
	corpusWd    string
	corpusName  string

	// 管理面板那四条出口各自的「收到了什么」：一枚计数器配一组入参，
	// 因为「参数校验之后才走到核心层」这件事只有 calls 数能说明——状态码本身分不出
	// 「报 400 是因为没填 docId」还是「因为向量库炸了」。
	conf         kb.Config
	preview      []kb.Chunk
	revCalls     int
	gotText      string
	hits         []kb.Hit
	searchCalls  int
	gotQuery     string
	gotTopK      int
	gotFloor     float64
	pts          []kb.Point
	chunkCalls   int
	delN         int
	delErr       error
	deleteCalls  int
	chunkedCalls int
	gotMax       int
	gotOverlap   int
	gotKbID      string
	gotDocID     string

	// 块级写侧四条（EnsureManualDoc/AppendChunk/UpdateChunk/DeleteChunks）各自的账：
	// 一枚计数器 + 一组入参 + 一份可安排的返回值。和读侧同理，「参数校验之后才走到核心层」
	// 只有 calls 数能说明——状态码本身分不出「报 400 是因为没填 idx」还是「因为向量库炸了」。
	manualCalls      int
	gotManualTitle   string
	ensuredDoc       *kb.Doc
	ensureErr        error
	appendCalls      int
	gotAppendText    string
	gotAppendTags    []string
	appendedChunk    *kb.ChunkReceipt
	appendErr        error
	updateCalls      int
	gotUpdateIdx     int
	updatedChunk     *kb.ChunkReceipt
	reembedRet       bool
	updateErr        error
	delChunkCalls    int
	gotIdxs          []int
	delChunkN        int
	delChunkErr      error

	refinedText  string // GetRefinedKnowledgePoints 的返回值（知识点全文）
	refinedErr   error
	refinedCalls int
}

func (f *kbFaceStub) Ready() (bool, string) { return f.ready, f.reason }
func (f *kbFaceStub) StatusLine() string    { return f.line }
func (f *kbFaceStub) Meta() kb.Meta         { return f.meta }
func (f *kbFaceStub) DefaultCorpusDir(workerWorkingDir, workerName string) string {
	f.corpusCalls++
	f.corpusWd, f.corpusName = workerWorkingDir, workerName
	return f.corpus
}
func (f *kbFaceStub) UploadPolicy() (exts []string, maxBytes int64) {
	f.policyCalls++
	return f.exts, f.maxBytes
}
func (f *kbFaceStub) Config() kb.Config { return f.conf }
func (f *kbFaceStub) PreviewChunks(text string, maxChars, overlapChars int) []kb.Chunk {
	f.revCalls++
	f.gotText, f.gotMax, f.gotOverlap = text, maxChars, overlapChars
	return f.preview
}
func (f *kbFaceStub) SearchAt(ctx context.Context, kbID, query string, topK int,
	minScore float64, serverURLOverride string) ([]kb.Hit, error) {
	f.searchCalls++
	f.gotCtx, f.gotKbID, f.gotQuery, f.gotTopK = ctx, kbID, query, topK
	f.gotFloor, f.gotOverride = minScore, serverURLOverride
	return f.hits, f.err
}
func (f *kbFaceStub) DocChunks(ctx context.Context, kbID, docID, serverURLOverride string) ([]kb.Point, error) {
	f.chunkCalls++
	f.gotCtx, f.gotKbID, f.gotDocID, f.gotOverride = ctx, kbID, docID, serverURLOverride
	return f.pts, f.err
}
func (f *kbFaceStub) DeleteDocAt(ctx context.Context, kbID, docID, serverURLOverride string) (int, error) {
	f.deleteCalls++
	f.gotCtx, f.gotKbID, f.gotDocID, f.gotOverride = ctx, kbID, docID, serverURLOverride
	return f.delN, f.delErr
}
func (f *kbFaceStub) EnsureManualDoc(ctx context.Context, kbID, title, serverURLOverride string) (*kb.Doc, error) {
	f.manualCalls++
	f.gotCtx, f.gotKbID, f.gotManualTitle, f.gotOverride = ctx, kbID, title, serverURLOverride
	return f.ensuredDoc, f.ensureErr
}
func (f *kbFaceStub) AppendChunk(ctx context.Context, kbID, docID, text string, tags []string, serverURLOverride string) (*kb.ChunkReceipt, error) {
	f.appendCalls++
	f.gotCtx, f.gotKbID, f.gotDocID, f.gotAppendText, f.gotAppendTags, f.gotOverride = ctx, kbID, docID, text, tags, serverURLOverride
	return f.appendedChunk, f.appendErr
}
func (f *kbFaceStub) UpdateChunk(ctx context.Context, kbID, docID string, idx int, text string, tags []string, serverURLOverride string) (*kb.ChunkReceipt, bool, error) {
	f.updateCalls++
	f.gotCtx, f.gotKbID, f.gotDocID, f.gotUpdateIdx, f.gotAppendText, f.gotAppendTags, f.gotOverride = ctx, kbID, docID, idx, text, tags, serverURLOverride
	return f.updatedChunk, f.reembedRet, f.updateErr
}
func (f *kbFaceStub) DeleteChunks(ctx context.Context, kbID, docID string, idxs []int, serverURLOverride string) (int, error) {
	f.delChunkCalls++
	f.gotCtx, f.gotKbID, f.gotDocID, f.gotIdxs, f.gotOverride = ctx, kbID, docID, idxs, serverURLOverride
	return f.delChunkN, f.delChunkErr
}
func (f *kbFaceStub) RefinedKnowledgePoints(ctx context.Context, kbID, docID, serverURLOverride string) (string, error) {
	f.refinedCalls++
	f.gotCtx, f.gotKbID, f.gotDocID, f.gotOverride = ctx, kbID, docID, serverURLOverride
	return f.refinedText, f.refinedErr
}
func (f *kbFaceStub) IngestAt(ctx context.Context, workerID, name, sourcePath, serverURLOverride string) (*kb.Base, *kb.IngestResult, error) {
	f.calls++
	f.gotWid, f.gotName, f.gotPath, f.gotCtx = workerID, name, sourcePath, ctx
	f.gotOverride = serverURLOverride
	return f.base, f.res, f.err
}

// IngestUploadChunked 替的是唯一那枚注入点：上传只有这一条路（不带切块参数的那一条已经从
// 窄接口里拿掉了），所以「按钮上那两枚滑块到底递没递下去」在这一头只有一个地方可以说谎。
func (f *kbFaceStub) IngestUploadChunked(ctx context.Context, workerID, name, sourcePath, serverURLOverride string,
	files []kb.UploadedFile, maxChars, overlapChars int) (*kb.UploadResult, error) {
	f.upCalls++
	f.chunkedCalls++
	f.gotWid, f.gotName, f.gotPath, f.gotCtx = workerID, name, sourcePath, ctx
	f.gotOverride, f.gotFiles = serverURLOverride, files
	f.gotMax, f.gotOverlap = maxChars, overlapChars
	return f.up, f.upErr
}

// kbProbeKey 往请求上下文里塞一枚哨兵，用来问「递进 Ingest 的那只 ctx 是不是请求那一只」。
//
// 只判 `gotCtx == nil` 与 `Err() == nil` 都抓不到 `context.Background()`：那只同样非空、同样没取消。
// 而「换成 Background」正是这条链上最安静的退路——一次整目录入库跑十几分钟，用户点了停止，
// 扫描线程却收到不到取消，画布与向量库继续写。
type kbProbeKey struct{}

var _ knowledgeFace = (*kbFaceStub)(nil)

// kbEnv 临时目录 + 临时库 + 一名员工 + 一份真知识台账。
//
// 三件是一套：knowledge_bases 的 worker_id 外键指向 workers，没有员工行就插不进库行。
type kbEnv struct {
	dir      string
	factory  *dao.Factory
	meta     kb.Meta
	workerID string
	wh       *WorkerHandler
}

const kbWorkerID = "wk-kb-http"

func kbSetup(t *testing.T) (*kbEnv, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "mowen-kb-http")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	factory, err := dao.NewFactory(filepath.Join(dir, "mowen.db"))
	if err != nil {
		os.RemoveAll(dir)
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: kbWorkerID, Name: "知识库员工"}); err != nil {
		factory.Close()
		os.RemoveAll(dir)
		t.Fatalf("建测试员工失败: %v", err)
	}
	env := &kbEnv{dir: dir, factory: factory,
		meta:     kb.NewSqliteMeta(factory.DB(), func() int64 { return time.Now().UnixMilli() }),
		workerID: kbWorkerID,
		wh: NewWorkerHandler(&chat.SessionOutputBus{}, cfg.CreateFromArgs([]string{"--rootDir", dir}),
			nil, factory.Workers, nil, nil, nil, nil, nil, nil)}
	return env, func() { factory.Close(); os.RemoveAll(dir) }
}

// kbRouter 把替身接成路由（face 传 nil 时用真 Service，台账取 env.meta）。
func kbRouter(t *testing.T, env *kbEnv, face knowledgeFace) *services.Router {
	t.Helper()
	router := services.NewRouter()
	if face == nil {
		svc := kb.NewService(kb.DefaultConfig(), env.meta)
		NewKnowledgeHandlerWithFace(env.wh, func() knowledgeFace { return svc }).Register(router)
	} else {
		NewKnowledgeHandlerWithFace(env.wh, func() knowledgeFace { return face }).Register(router)
	}
	return router
}

// kbResp 一次请求的原始响应体 + 解析后的包络。
type kbResp struct {
	code int
	body string
	data map[string]any
	env  map[string]any
}

func kbReq(t *testing.T, router *services.Router, method, path, body string) kbResp {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	return kbSend(t, router, r)
}

// kbUploadReq 发一次真 multipart 上传。手写边界（而不是拿 http.Request 反推）的理由：
// 字段名与文件名都是客户端给的，这一头要能单独改一枚来验接线（见 fieldOf 那格）。
func kbUploadReq(t *testing.T, router *services.Router, path string, fields map[string]string,
	fileField string, files ...[2]string) kbResp {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("写 multipart 字段失败: %v", err)
		}
	}
	for _, f := range files {
		fw, err := mw.CreateFormFile(fileField, f[0])
		if err != nil {
			t.Fatalf("写 multipart 文件失败: %v", err)
		}
		if _, err := fw.Write([]byte(f[1])); err != nil {
			t.Fatalf("写文件内容失败: %v", err)
		}
	}
	boundary := mw.Boundary()
	if err := mw.Close(); err != nil {
		t.Fatalf("关闭 multipart 失败: %v", err)
	}
	r := httptest.NewRequest("POST", path, &body)
	r.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	return kbSend(t, router, r)
}

func kbSend(t *testing.T, router *services.Router, r *http.Request) kbResp {
	t.Helper()
	// 哨兵随请求上下文进去（见 kbProbeKey）：产品码把 c.R.Context() 换成 context.Background() 时，
	// 这一格会红，而「非空 + 未取消」那两条判据都会放过。
	r = r.WithContext(context.WithValue(r.Context(), kbProbeKey{}, "probe"))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	out := kbResp{code: w.Code, body: w.Body.String()}
	if w.Body.Len() > 0 {
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("响应 JSON 解析失败 code=%d body=%s: %v", out.code, out.body, err)
		}
		out.env = m
		out.data, _ = m["data"].(map[string]any)
	}
	return out
}

func (r kbResp) msg() string { s, _ := r.env["message"].(string); return s }

// TestKnowledgeHandlerListBasesReadsRealLedger GET 必须把真台账里的库读出来，
// 且 ready/reason/statusLine 三者自洽（可用就不该有原因，不可用就必须给原因）。
func TestKnowledgeHandlerListBasesReadsRealLedger(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	base := &kb.Base{ID: kb.BaseID(env.workerID, "产品文档"), WorkerID: env.workerID, Name: "产品文档",
		SourcePath: `D:/docs/product`, Status: kb.BaseStatusReady, DocCount: 3, ChunkCount: 17}
	if err := env.meta.UpsertBase(context.Background(), base); err != nil {
		t.Fatalf("写入知识库台账失败: %v", err)
	}
	router := kbRouter(t, env, nil)

	res := kbReq(t, router, "GET", "/api/ai/workers/"+env.workerID+"/knowledge/bases", "")
	if res.code != 200 {
		t.Fatalf("状态码 = %d，期望 200（body=%s）", res.code, res.body)
	}
	if !strings.Contains(res.data["statusLine"].(string), "嵌入=") {
		t.Errorf("statusLine 没带那三个读数：%v", res.data["statusLine"])
	}
	ready, _ := res.data["ready"].(bool)
	reason, _ := res.data["reason"].(string)
	if ready == (reason != "") {
		t.Errorf("ready 与 reason 不自洽：ready=%v reason=%q——两者必须一真一空", ready, reason)
	}
	bases, ok := res.data["bases"].([]any)
	if !ok || len(bases) != 1 {
		t.Fatalf("bases 应恰好 1 条，实际：%s", res.body)
	}
	row := bases[0].(map[string]any)
	if row["name"] != "产品文档" || row["docCount"] != float64(3) || row["chunkCount"] != float64(17) {
		t.Errorf("台账那一条投影错了（名字/篇数/块数）：%v", row)
	}
	if row["sourcePath"] != `D:/docs/product` {
		t.Errorf("sourcePath 没投影出来（面板要把目录填回输入框）：%v", row)
	}
}

// TestKnowledgeHandlerListBasesWithoutLedgerStillExplains 台账缺失（Meta()==nil）时
// 必须回一条空列表 + 那句「没台账」，而不是把 bases 省掉或 500——面板要能分清
// 「连不上向量库」和「压根没台账」。
func TestKnowledgeHandlerListBasesWithoutLedgerStillExplains(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	router := services.NewRouter()
	// meta 传 nil 就是装配点没接上数据库的那一态。
	svc := kb.NewService(kb.DefaultConfig(), nil)
	NewKnowledgeHandlerWithFace(env.wh, func() knowledgeFace { return svc }).Register(router)

	res := kbReq(t, router, "GET", "/api/ai/workers/"+env.workerID+"/knowledge/bases", "")
	if res.code != 200 {
		t.Fatalf("状态码 = %d，期望 200（台账缺失不是服务端 bug）：%s", res.code, res.body)
	}
	if ready, _ := res.data["ready"].(bool); ready {
		t.Error("没有台账却报 ready=true")
	}
	if reason, _ := res.data["reason"].(string); !strings.Contains(reason, "台账") {
		t.Errorf("reason 没点名台账：%q", reason)
	}
	if bases, ok := res.data["bases"].([]any); !ok || len(bases) != 0 {
		t.Errorf("bases 应是空数组而不是缺键：%s", res.body)
	}
}

// TestKnowledgeHandlerIngestDefaultsWhenBothBlank 两格留空不再是 400：目录回落这个员工的工作目录、
// 库名回落那份目录本身，且递给 Ingest 的必须正是推出来的那一份（画布上那颗同缺省的节点算的是
// 同一个 BaseID，两边各推一份就是两条台账、两批向量）。
//
// 两种「留空」都要走到同一支：整份 body 缺键，以及填了纯空白——后者是面板清空那一格再点保存的形状。
func TestKnowledgeHandlerIngestDefaultsWhenBothBlank(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	workdir := filepath.Join(env.dir, "workspace", "ZHISHIKUYUANGONG")
	f := &kbFaceStub{ready: true, corpus: workdir,
		base: &kb.Base{ID: kb.BaseID(env.workerID, kb.DefaultBaseName(workdir)), WorkerID: env.workerID,
			Name: kb.DefaultBaseName(workdir), SourcePath: workdir, Status: kb.BaseStatusReady},
		res: &kb.IngestResult{KBID: "kb-1"}}
	router := kbRouter(t, env, f)

	for _, body := range []string{`{}`, `{"name":"   ","sourcePath":"  "}`} {
		res := kbReq(t, router, "POST", "/api/ai/workers/"+env.workerID+"/knowledge/bases", body)
		if res.code != 200 {
			t.Fatalf("body=%s 状态码 = %d，期望 200（两格都有缺省，留空不该再判成缺参数）：%s", body, res.code, res.body)
		}
	}
	// 缺省目录问的是员工那一行的两个字段，不是 handler 自己拼的第三套目录。
	if f.corpusCalls != 2 || f.corpusWd != "" || f.corpusName != "知识库员工" {
		t.Fatalf("缺省目录推得不对：calls=%d workingDir=%q name=%q（员工行的 working_dir 是空、name 是「知识库员工」）",
			f.corpusCalls, f.corpusWd, f.corpusName)
	}
	if f.calls != 2 || f.gotPath != workdir || f.gotName != kb.DefaultBaseName(workdir) {
		t.Fatalf("递给 Ingest 的参数不对：calls=%d path=%q name=%q，期望 %q / %q",
			f.calls, f.gotPath, f.gotName, workdir, kb.DefaultBaseName(workdir))
	}
}

// TestKnowledgeHandlerIngestNameFollowsGivenPath 只填目录不填库名时，库名跟着那一份目录走，
// 且一次都不许去问工作目录：去问了就是把用户明说的目录换成他没说的另一份。
func TestKnowledgeHandlerIngestNameFollowsGivenPath(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{ready: true, corpus: filepath.Join(env.dir, "workspace", "SHOULD_NOT_BE_USED"),
		base: &kb.Base{WorkerID: env.workerID, Status: kb.BaseStatusReady}, res: &kb.IngestResult{}}
	router := kbRouter(t, env, f)
	given := filepath.Join(env.dir, "docs")

	res := kbReq(t, router, "POST", "/api/ai/workers/"+env.workerID+"/knowledge/bases",
		`{"sourcePath":`+strconv.Quote(given)+`}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d，期望 200：%s", res.code, res.body)
	}
	if f.corpusCalls != 0 {
		t.Errorf("目录明明填了，还是去问了缺省工作目录 %d 次（那一格只在留空时才该回落）", f.corpusCalls)
	}
	if f.calls != 1 || f.gotPath != given || f.gotName != kb.DefaultBaseName(given) {
		t.Errorf("递给 Ingest 的参数不对：calls=%d path=%q name=%q，期望 %q / %q",
			f.calls, f.gotPath, f.gotName, given, kb.DefaultBaseName(given))
	}
}

// TestKnowledgeHandlerIngestWithoutDerivableDirIs400 推不出工作目录（这个进程没接数据根）时
// 必须报死并点名该去哪一格手工填，且一次都不许走进 Ingest：空串往下递就是拿空路径去扫盘，
// 而 resolveDir 那句「源目录未填写」会把它伪装成「用户自己没填」。
func TestKnowledgeHandlerIngestWithoutDerivableDirIs400(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{ready: true, corpus: ""}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "POST", "/api/ai/workers/"+env.workerID+"/knowledge/bases", `{}`)
	if res.code != 400 {
		t.Fatalf("状态码 = %d，期望 400：%s", res.code, res.body)
	}
	if !strings.Contains(res.msg(), "工作目录也推不出来") {
		t.Errorf("报错没说明是「缺省也推不出来」而不是「没填」：%q", res.msg())
	}
	if !strings.Contains(res.msg(), "kbRootPath") {
		t.Errorf("报错没点名该去哪一格手工填：%q", res.msg())
	}
	if f.calls != 0 {
		t.Fatalf("推不出目录时 Ingest 被调了 %d 次，期望 0 次", f.calls)
	}
}

// TestKnowledgeHandlerIngestSuccessProjectsBaseAndCounts 成功那一格把库行与十字数一起投影，
// 且参数逐字递下去（面板填的目录与库名不能被换成别的），取消句柄必须往下递。
func TestKnowledgeHandlerIngestSuccessProjectsBaseAndCounts(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{
		ready: true, line: "嵌入=onnx(可用) 向量库=qdrant(可用)",
		base: &kb.Base{ID: kb.BaseID(env.workerID, "产品文档"), WorkerID: env.workerID, Name: "产品文档",
			SourcePath: `D:/docs/product`, Status: kb.BaseStatusReady, DocCount: 3, ChunkCount: 17, IngestedAt: 1730000000000},
		res: &kb.IngestResult{KBID: "kb-1", Scanned: 5, Unchanged: 2, Added: 1, Updated: 1,
			Skipped: 1, Failed: 1, Pruned: 1, Chunks: 42, DurationMs: 9876,
			Errors: []string{"a.docx: 解析失败"}},
	}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "POST", "/api/ai/workers/"+env.workerID+"/knowledge/bases",
		`{"name":"产品文档","sourcePath":"D:/docs/product"}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d，期望 200：%s", res.code, res.body)
	}
	if f.calls != 1 || f.gotWid != env.workerID || f.gotName != "产品文档" || f.gotPath != `D:/docs/product` {
		t.Fatalf("递给 Ingest 的参数不对：calls=%d wid=%q name=%q path=%q", f.calls, f.gotWid, f.gotName, f.gotPath)
	}
	if f.gotCtx == nil {
		t.Fatal("Ingest 收到 nil context：取消句柄没往下递（用户点停止就断不掉整目录扫描）")
	}
	if err := f.gotCtx.Err(); err != nil {
		t.Errorf("请求上下文一递进去就是取消态：%v", err)
	}
	if v := f.gotCtx.Value(kbProbeKey{}); v != "probe" {
		t.Errorf("Ingest 收到的不是请求那一只 ctx（哨兵值 = %v）：换成 context.Background() 的话，点停止断不掉整目录扫描", v)
	}
	baseRow, _ := res.data["base"].(map[string]any)
	if baseRow["name"] != "产品文档" || baseRow["chunkCount"] != float64(17) ||
		baseRow["ingestedAt"] != float64(1730000000000) {
		t.Errorf("base 投影不对：%v", baseRow)
	}
	ing, _ := res.data["ingest"].(map[string]any)
	want := map[string]float64{"scanned": 5, "unchanged": 2, "added": 1, "updated": 1,
		"skipped": 1, "failed": 1, "pruned": 1, "chunks": 42, "durationMs": 9876}
	for k, v := range want {
		if got, ok := ing[k].(float64); !ok || got != v {
			t.Errorf("ingest.%s = %v，期望 %v（整包：%s）", k, ing[k], v, res.body)
		}
	}
	errs, _ := ing["errors"].([]any)
	if len(errs) != 1 || errs[0] != "a.docx: 解析失败" {
		t.Errorf("逐篇失败原因没递出来：%v", ing["errors"])
	}
}

// TestKnowledgeHandlerUnavailableIs400Not500 「环境没就位」必须报 400 并带上那句人话原因，
// 报成 500 就等于把它归给「服务端 bug」，用户看不出该去起 Qdrant。
func TestKnowledgeHandlerUnavailableIs400Not500(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{err: kb.Unavailable("本机没起 Qdrant：请按文档启动 6333")}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "POST", "/api/ai/workers/"+env.workerID+"/knowledge/bases",
		`{"name":"产品文档","sourcePath":"D:/docs/product"}`)
	if res.code != 400 {
		t.Fatalf("状态码 = %d，期望 400：%s", res.code, res.body)
	}
	if !strings.Contains(res.msg(), "知识库当前不可用") || !strings.Contains(res.msg(), "本机没起 Qdrant") {
		t.Errorf("报错文案丢了自救方向：%q", res.msg())
	}
}

// TestKnowledgeHandlerPlainErrorIsInternal 非「环境未就位」的错误必须落到 500（那是 bug），
// 不能被上面那条 400 一起吞掉——两者混成一个状态码，用户就会去重启 Qdrant 修一个真 bug。
func TestKnowledgeHandlerPlainErrorIsInternal(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{err: errors.New("向量库拒绝了写入")}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "POST", "/api/ai/workers/"+env.workerID+"/knowledge/bases",
		`{"name":"产品文档","sourcePath":"D:/docs/product"}`)
	if res.code != 500 {
		t.Fatalf("状态码 = %d，期望 500：%s", res.code, res.body)
	}
	if !strings.Contains(res.msg(), "知识库入库失败") {
		t.Errorf("报错没说明是哪一步失败：%q", res.msg())
	}
}

// TestKnowledgeRoutesRegisteredInProductionFactory 生产装配点必须真的注册这两条路由。
//
// 为什么这一格只能静态判、而且必须有：RouteTable 那份对照（web.TestRouteTableSync）用的是
// 测试自己拼的 nil 装配，不是 factory.Create。于是「factory.go 里那行 Register 被删掉」在盘上的
// 症状是两条路由上线即 404、面板那颗按钮一按就报错，而全部账面照绿——正是 routes.go 头部写明的
// 那类故障（「前端调了而后端没注册的接口不会在编译期 / 启动期报错，只会在点击时静默 404」），
// 只是漏点从 handler 的 Register 换成了装配点。
func TestKnowledgeRoutesRegisteredInProductionFactory(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "factory.go"))
	if err != nil {
		t.Fatalf("读装配点失败：%v", err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	want := "\thandler.NewKnowledgeHandler(workerHandler).Register(router)\n"
	if n := strings.Count(src, want); n != 1 {
		t.Fatalf("装配点里那句知识库注册命中 %d 次（要恰好 1 次）：%s", n, want)
	}
}

// TestKnowledgeHandlerUnknownWorkerIs404OnAllFaces 三条路由的参数名都是 :workerId。
// 写成 mustWorker（它读 :id）时任何 workerId 都查不到，症状正是这一格。
func TestKnowledgeHandlerUnknownWorkerIs404OnAllFaces(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{ready: true}
	router := kbRouter(t, env, f)

	for _, m := range []string{"GET", "POST"} {
		res := kbReq(t, router, m, "/api/ai/workers/wk-not-exist/knowledge/bases", `{"name":"n","sourcePath":"D:/docs"}`)
		if res.code != 404 {
			t.Errorf("%s 状态码 = %d，期望 404：%s", m, res.code, res.body)
		}
	}
	res := kbUploadReq(t, router, "/api/ai/workers/wk-not-exist/knowledge/uploads",
		map[string]string{"sourcePath": "D:/docs"}, kbUploadField, [2]string{"甲.md", "正文"})
	if res.code != 404 {
		t.Errorf("上传那条状态码 = %d，期望 404：%s", res.code, res.body)
	}
	if f.calls != 0 || f.upCalls != 0 {
		t.Fatalf("员工不存在时写侧被调了 Ingest %d 次 / Upload %d 次，期望都是 0 次", f.calls, f.upCalls)
	}
}

// ───────────────────────── 上传入库那一条出口 ─────────────────────────

// kbUploadedStub 一份「核心层收下了一批文件并灌完」的回执替身。
func kbUploadedStub(addr string) *kbFaceStub {
	return &kbFaceStub{ready: true, line: "嵌入=onnx(可用) 向量库=qdrant(可用)",
		up: &kb.UploadResult{
			Base: &kb.Base{ID: "kb-9", WorkerID: kbWorkerID, Name: "产品文档",
				SourcePath: `D:/docs`, ServerURL: addr, Status: kb.BaseStatusReady,
				DocCount: 2, ChunkCount: 8},
			Ingest:  &kb.IngestResult{KBID: "kb-9", Scanned: 2, Added: 2, Chunks: 8, DurationMs: 1200},
			Written: []string{kb.UploadDirName + "/甲.md", kb.UploadDirName + "/乙.txt"},
		}}
}

const kbAddrB = "http://10.24.0.7:6333"

// TestKnowledgeHandlerUploadPassesFilesAndReceipt 成功那一格的三条判点各管一种失效：
// 字节逐枚对上（读错 part／只读了第一枚在状态码上看不出来）、覆写地址一路递下去
// （面板灌 A 台、节点检索 B 台 = 零召回）、取消句柄是真的那一只（长入库点停止断不掉）。
func TestKnowledgeHandlerUploadPassesFilesAndReceipt(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := kbUploadedStub(kbAddrB)
	router := kbRouter(t, env, f)

	res := kbUploadReq(t, router, "/api/ai/workers/"+env.workerID+"/knowledge/uploads",
		map[string]string{"name": "产品文档", "sourcePath": `D:/docs`, "serverUrl": "  " + kbAddrB + "  "},
		kbUploadField, [2]string{"甲.md", "第一篇正文"}, [2]string{"乙.txt", "第二篇正文"})
	if res.code != 200 {
		t.Fatalf("状态码 = %d，期望 200：%s", res.code, res.body)
	}
	if f.upCalls != 1 || f.calls != 0 {
		t.Fatalf("写侧调用数不对：Upload %d 次 / Ingest %d 次，期望 1/0", f.upCalls, f.calls)
	}
	if f.gotWid != env.workerID || f.gotName != "产品文档" || f.gotPath != `D:/docs` {
		t.Errorf("递给核心层的参数不对：wid=%q name=%q path=%q", f.gotWid, f.gotName, f.gotPath)
	}
	if f.gotOverride != kbAddrB {
		t.Errorf("地址覆写 = %q，期望清理后的 %q（不递就是「面板灌默认那台、节点检索覆写那台」）", f.gotOverride, kbAddrB)
	}
	if len(f.gotFiles) != 2 ||
		string(f.gotFiles[0].Data) != "第一篇正文" || f.gotFiles[0].Name != "甲.md" ||
		string(f.gotFiles[1].Data) != "第二篇正文" || f.gotFiles[1].Name != "乙.txt" {
		t.Errorf("递给核心层的文件不对：%+v", f.gotFiles)
	}
	if v := f.gotCtx.Value(kbProbeKey{}); v != "probe" {
		t.Errorf("核心层收到的不是请求那一只 ctx（哨兵 = %v）", v)
	}
	if f.corpusCalls != 0 {
		t.Errorf("目录填了还是去问了缺省 %d 次", f.corpusCalls)
	}
	baseRow, _ := res.data["base"].(map[string]any)
	if baseRow["serverUrl"] != kbAddrB {
		t.Errorf("回执没带上向量落在哪台（base=%v）：换机之后面板与节点各说一套就无从对照", baseRow)
	}
	ing, _ := res.data["ingest"].(map[string]any)
	if ing["added"] != float64(2) || ing["chunks"] != float64(8) {
		t.Errorf("回执里的入库计数不对：%v", ing)
	}
	written, _ := res.data["written"].([]any)
	if len(written) != 2 || written[0] != kb.UploadDirName+"/甲.md" {
		t.Errorf("落盘逐枚点名没递出去（面板要靠它告诉用户文件放进了哪儿）：%s", res.body)
	}
}

// TestKnowledgeHandlerUploadBlankFieldsUseSameDefaultsAsIngest 上传那一格的两个留空必须走
// 与灌目录**同一条**缺省链：两处各推一份就是同一个员工名下两条台账、两批向量。
func TestKnowledgeHandlerUploadBlankFieldsUseSameDefaultsAsIngest(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	workdir := filepath.Join(env.dir, "workspace", "知识库员工")
	f := kbUploadedStub("")
	f.corpus = workdir
	router := kbRouter(t, env, f)

	res := kbUploadReq(t, router, "/api/ai/workers/"+env.workerID+"/knowledge/uploads",
		map[string]string{"name": "  ", "sourcePath": " "}, kbUploadField, [2]string{"甲.md", "正文"})
	if res.code != 200 {
		t.Fatalf("状态码 = %d，期望 200（两格都有缺省）：%s", res.code, res.body)
	}
	if f.corpusCalls != 1 || f.corpusWd != "" || f.corpusName != "知识库员工" {
		t.Fatalf("缺省目录没问员工那一行：calls=%d wd=%q name=%q", f.corpusCalls, f.corpusWd, f.corpusName)
	}
	if f.gotPath != workdir || f.gotName != kb.DefaultBaseName(workdir) {
		t.Errorf("留空时递给核心层的不是推出来的那一份：path=%q name=%q", f.gotPath, f.gotName)
	}
	if f.gotOverride != "" {
		t.Errorf("没填地址时覆写 = %q，期望空串（空＝用全机默认，由 At 那一处判）", f.gotOverride)
	}

	// 推不出缺省目录＝这个进程没接数据根。必须报死并点名去哪一格填，一次都不许往下走。
	g := kbUploadedStub("")
	g.corpus = ""
	router2 := kbRouter(t, env, g)
	res2 := kbUploadReq(t, router2, "/api/ai/workers/"+env.workerID+"/knowledge/uploads",
		nil, kbUploadField, [2]string{"甲.md", "正文"})
	if res2.code != 400 {
		t.Fatalf("状态码 = %d，期望 400：%s", res2.code, res2.body)
	}
	if !strings.Contains(res2.msg(), "工作目录也推不出来") || !strings.Contains(res2.msg(), "kbRootPath") {
		t.Errorf("报错没说明是缺省推不出来、也没点名该去哪一格：%q", res2.msg())
	}
	if g.upCalls != 0 {
		t.Fatalf("推不出目录时核心层还是被调了 %d 次", g.upCalls)
	}
}

// TestKnowledgeHandlerUploadEmptyBatchIs400 两种「一份都没收到」的形状都要报死且不往下走：
// 只带了文本字段的那一格，以及字段名写错（前端 append 的名字与这里取的名字不同源时，
// 症状正是「用户确实选了三个文件、后端当没选」，而它离成功只差一句文案）。
func TestKnowledgeHandlerUploadEmptyBatchIs400(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := kbUploadedStub("")
	router := kbRouter(t, env, f)
	path := "/api/ai/workers/" + env.workerID + "/knowledge/uploads"

	res := kbUploadReq(t, router, path, map[string]string{"name": "n"}, kbUploadField)
	if res.code != 400 || !strings.Contains(res.msg(), "没有收到任何文件") {
		t.Errorf("空批次 = (%d,%q)，期望 400 且点名没收到文件：%s", res.code, res.msg(), res.body)
	}
	if f.upCalls != 0 {
		t.Fatalf("空批次时核心层被调了 %d 次", f.upCalls)
	}

	wrong := kbUploadReq(t, router, path, nil, "file", [2]string{"甲.md", "正文"})
	if wrong.code != 400 || !strings.Contains(wrong.msg(), "没有收到任何文件") {
		t.Errorf("字段名不匹配时 = (%d,%q)，期望同样报死而不是当成空批次往下走", wrong.code, wrong.msg())
	}
	if f.upCalls != 0 {
		t.Fatalf("字段名写错却被收下（核心层被调 %d 次）：kbUploadField 与面板那头的 append 不同源", f.upCalls)
	}

	// 不是 multipart 的请求（比如面板拿 JSON 打这条）也要报死，不能让 ParseMultipartForm 的
	// 那句变成 500——用户看得见的该是「这个入口只收文件」。
	jsonRes := kbReq(t, router, "POST", path, `{"name":"n"}`)
	if jsonRes.code != 400 {
		t.Errorf("JSON 打上传那条 = %d，期望 400：%s", jsonRes.code, jsonRes.body)
	}
	if !strings.Contains(jsonRes.msg(), "multipart") {
		t.Errorf("报错没说明这一头只收 multipart：%q", jsonRes.msg())
	}
}

// TestKnowledgeHandlerUploadStatusCodes 三类错误三个码，一格都不能并：
// 退回（用户改文件）、不可用（用户起服务）、其余（真 bug）。
func TestKnowledgeHandlerUploadStatusCodes(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	path := "/api/ai/workers/" + env.workerID + "/knowledge/uploads"

	cases := []struct {
		name     string
		err      error
		wantCode int
		wantMsg  []string
		denyMsg  string
	}{
		{"整批退回", kb.RejectedUpload("这批文件里有 2 枚不能入库，已整批退回（一份都没有写盘）：「旧.doc」"),
			400, []string{"2 枚", "旧.doc"}, "知识库当前不可用"},
		{"环境未就位", kb.Unavailable("本机没起 Qdrant：请按文档启动 6333"),
			400, []string{"知识库当前不可用", "本机没起 Qdrant"}, ""},
		{"真 bug", errors.New("向量库拒绝了写入"),
			500, []string{"知识库上传入库失败"}, ""},
	}
	for _, c := range cases {
		f := kbUploadedStub("")
		f.up, f.upErr = nil, c.err
		router := kbRouter(t, env, f)
		res := kbUploadReq(t, router, path, map[string]string{"sourcePath": `D:/docs`},
			kbUploadField, [2]string{"甲.md", "正文"})
		if res.code != c.wantCode {
			t.Errorf("%s：状态码 = %d，期望 %d（%s）", c.name, res.code, c.wantCode, res.body)
		}
		for _, want := range c.wantMsg {
			if !strings.Contains(res.msg(), want) {
				t.Errorf("%s：报错丢了 %q：%q", c.name, want, res.msg())
			}
		}
		if c.denyMsg != "" && strings.Contains(res.msg(), c.denyMsg) {
			t.Errorf("%s：报错被并成了另一类（含 %q）：%q", c.name, c.denyMsg, res.msg())
		}
		if f.upCalls != 1 {
			t.Errorf("%s：核心层调用数 = %d，期望 1（参数校验之后才走到）", c.name, f.upCalls)
		}
	}
}

// TestKnowledgeHandlerIngestCarriesServerURLOverride 灌目录那条也得认第七枚旋钮，且键名两种写法通吃。
// 这一格存在的理由与上传那条同：面板与节点各认一台 server 时，唯一的表现是零召回。
func TestKnowledgeHandlerIngestCarriesServerURLOverride(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := kbUploadedStub("")
	f.base = &kb.Base{ID: "kb-9", WorkerID: env.workerID, Name: "产品文档", SourcePath: `D:/docs`}
	f.res = &kb.IngestResult{KBID: "kb-9"}
	router := kbRouter(t, env, f)
	path := "/api/ai/workers/" + env.workerID + "/knowledge/bases"

	for _, body := range []string{
		`{"sourcePath":"D:/docs","serverUrl":"` + kbAddrB + `"}`,
		`{"sourcePath":"D:/docs","server_url":"` + kbAddrB + `"}`,
	} {
		res := kbReq(t, router, "POST", path, body)
		if res.code != 200 {
			t.Fatalf("body=%s 状态码 = %d：%s", body, res.code, res.body)
		}
		if f.gotOverride != kbAddrB {
			t.Errorf("body=%s 递下去的覆写 = %q，期望 %q", body, f.gotOverride, kbAddrB)
		}
	}
	if f.upCalls != 0 {
		t.Errorf("灌目录那条走到了上传出口（%d 次）：两条写侧走岔了", f.upCalls)
	}

	// 一格都不填时递空串（＝用全机默认），而不是把某个猜测的地址递下去。
	f2 := kbUploadedStub("")
	f2.base = &kb.Base{ID: "kb-9", WorkerID: env.workerID, SourcePath: `D:/docs`}
	f2.res = &kb.IngestResult{}
	router2 := kbRouter(t, env, f2)
	if res := kbReq(t, router2, "POST", path, `{"sourcePath":"D:/docs"}`); res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if f2.gotOverride != "" {
		t.Errorf("没填地址时递了 %q，期望空串", f2.gotOverride)
	}
}

// TestKnowledgeHandlerListBasesProjectsUploadPolicy 开面板那一次读数：accept 清单、单篇上限、
// 文件会落到哪一格、目录留空时是谁。四样都从服务读——面板抄一份就是第二个出处。
func TestKnowledgeHandlerListBasesProjectsUploadPolicy(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	workdir := filepath.Join(env.dir, "workspace", "知识库员工")
	f := &kbFaceStub{ready: true, corpus: workdir, exts: []string{".md", ".pdf"}, maxBytes: 4096, conf: kb.Config{QdrantBaseURL: kbAddrB}}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "GET", "/api/ai/workers/"+env.workerID+"/knowledge/bases", "")
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	up, _ := res.data["upload"].(map[string]any)
	if up == nil {
		t.Fatalf("GET 没带上传口径，面板只能自己抄一份出厂清单：%s", res.body)
	}
	exts, _ := up["exts"].([]any)
	if len(exts) != 2 || exts[0] != ".md" || exts[1] != ".pdf" {
		t.Errorf("exts = %v，期望原样递出服务那份", up["exts"])
	}
	if up["maxBytes"] != float64(4096) {
		t.Errorf("maxBytes = %v，期望 4096（面板选文件时靠它先拦，不然要等一次往返才知道被退回）", up["maxBytes"])
	}
	if up["subDir"] != kb.UploadDirName {
		t.Errorf("subDir = %v，期望 %q（文件落在哪儿必须与核心层同源）", up["subDir"], kb.UploadDirName)
	}
	if up["defaultSourcePath"] != workdir {
		t.Errorf("defaultSourcePath = %v，期望 %q", up["defaultSourcePath"], workdir)
	}
	// 向量库地址默认值是「库信息」Tab 的来源之一：节点没单独配 kbServerUrl 时面板就显示它。
	if up["serverUrl"] != kbAddrB {
		t.Errorf("upload.serverUrl = %v，期望全机默认 %q（前端据此显示「未单独配置，使用全机默认」）", up["serverUrl"], kbAddrB)
	}
	if f.policyCalls != 1 {
		t.Errorf("UploadPolicy 被问了 %d 次，期望 1 次", f.policyCalls)
	}
}

// ───────────────── 知识点整理预览那条读口（GET /knowledge/refined） ─────────────────

// TestKnowledgeHandlerRefinedPassesThroughAndGuards 五条判点各管一种失效：
// ① kbId/docId/serverUrl 三格都被递到核心层（覆写没递下去就是「面板查 B 台的知识点、A 台的块」）；
// ② 回包 text 原样递出（截断/包装会让用户以为整理结果只有那么长）；
// ③ 缺 docId 一律 400，且核心层一次没被调（`docId` 留空是「读整库」的形状，不能在面板上成为可达状态）；
// ④ 台账里没有这一篇 / 不属于本员工 → 404 / 403，核心层同样一次没被调；
// ⑤ 非 PDF（没有 sidecar）回 text:"" 且仍是 200——预览是副本，缺失不是故障。
func TestKnowledgeHandlerRefinedPassesThroughAndGuards(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	base := &kb.Base{ID: kb.BaseID(env.workerID, "产品文档"), WorkerID: env.workerID, Name: "产品文档",
		SourcePath: `D:/docs/product`, Status: kb.BaseStatusReady}
	if err := env.meta.UpsertBase(context.Background(), base); err != nil {
		t.Fatalf("写入库行失败: %v", err)
	}
	doc := &kb.Doc{ID: "doc-pdf", KBID: base.ID, SourcePath: `D:/docs/product/b.pdf`,
		SourceName: "b.pdf", ContentHash: "h-1", Status: kb.DocStatusOK}
	if err := env.meta.PutDoc(context.Background(), doc); err != nil {
		t.Fatalf("写入文档行失败: %v", err)
	}
	want := "- 知识点甲\n- 知识点乙"
	f := &kbFaceStub{ready: true, meta: env.meta, refinedText: want}
	router := kbRouter(t, env, f)
	p := "/api/ai/workers/" + env.workerID + "/knowledge/refined"

	// ① ② 正常那一格：三格入参 + 原文递出。
	res := kbReq(t, router, "GET", p+"?kbId="+base.ID+"&docId=doc-pdf&serverUrl="+kbAddrB, "")
	if res.code != 200 {
		t.Fatalf("状态码 = %d，期望 200：%s", res.code, res.body)
	}
	if f.refinedCalls != 1 {
		t.Fatalf("核心层被调 %d 次，期望 1", f.refinedCalls)
	}
	if f.gotKbID != base.ID || f.gotDocID != "doc-pdf" || f.gotOverride != kbAddrB {
		t.Errorf("递下去的参数不对：kbId=%q docId=%q override=%q", f.gotKbID, f.gotDocID, f.gotOverride)
	}
	if got, _ := res.data["text"].(string); got != want {
		t.Errorf("回包 text = %q，期望 %q", got, want)
	}

	// ③ 缺 docId：400 且没有调核心层（多调一次就等于「空 docId 也去读了一遍」）。
	f.refinedCalls, f.refinedErr = 0, nil
	if res := kbReq(t, router, "GET", p+"?kbId="+base.ID, ""); res.code != 400 {
		t.Errorf("缺 docId 状态码 = %d，期望 400：%s", res.code, res.body)
	}
	if f.refinedCalls != 0 {
		t.Errorf("缺 docId 时核心层仍被调了 %d 次", f.refinedCalls)
	}

	// ④ 点名不到这一篇：404，核心层不调。
	if res := kbReq(t, router, "GET", p+"?kbId="+base.ID+"&docId=doc-nope", ""); res.code != 404 {
		t.Errorf("点名不到的状态码 = %d，期望 404：%s", res.code, res.body)
	}
	if f.refinedCalls != 0 {
		t.Errorf("点名不到时核心层仍被调了 %d 次", f.refinedCalls)
	}

	// ⑤ 没有整理结果（非 PDF / 整理失败）：200 + 空串，不是错误。
	f.refinedText = ""
	if res := kbReq(t, router, "GET", p+"?kbId="+base.ID+"&docId=doc-pdf", ""); res.code != 200 {
		t.Errorf("无整理结果状态码 = %d，期望 200：%s", res.code, res.body)
	} else if got, _ := res.data["text"].(string); got != "" {
		t.Errorf("无整理结果应回空串，实得 %q", got)
	}
}
