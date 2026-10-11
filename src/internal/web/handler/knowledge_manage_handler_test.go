package handler

// 知识库「管理面板」那几条出口的 HTTP 形状（2026-10-10，与截图那一族同批）。
//
// 与 knowledge_handler_test.go 分文件而不是接着往下写：那一份已经 800 行上下，本仓的 1,000 行
// 源文件围栏（web 包 repo_size_fence_test.go）量的是单个文件，接着写就会把两份一起判红。
// 分出去的这一份共用同 package 的夹具（kbSetup/kbRouter/kbReq/kbUploadReq/kbUploadedStub）。
//
// 判据的形状与那份一致，两条都不能少：
//   - 状态码 + 报错文案点名哪一格（「参数没填」与「后面炸了」必须分得开）；
//   - 替身的 calls 计数——只断言状态码时，「400 因为没填 docId」与「400 因为向量库没起」
//     在账面上是同一个绿。
//
// 真 Service 与替身各用一半：预览/文档列表/删除那句提示这三格走**真** Service + 真台账，
// 因为它们的承诺恰好是「滑块拖了就真生效」「onDisk 说的是磁盘此刻」「篇数只有一份出处」——
// 拿替身回显自己给的数，那三条就都变成自证（替身给什么断言就接什么，永远绿）。

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/kb"
)

// kbOtherWorkerID 另一位员工。「别人的库」那一格必须先有这一行：knowledge_bases.worker_id 外键
// 指着 workers，不建行就插不进那条库行——FK 报错会顶掉本来要验的那格（这一坑在 dao 的 T-18 记过）。
const kbOtherWorkerID = "wk-kb-other"

func kbPutOtherWorker(t *testing.T, env *kbEnv) {
	t.Helper()
	if _, err := env.factory.Workers.Create(&daosvc.Worker{ID: kbOtherWorkerID, Name: "隔壁员工"}); err != nil {
		t.Fatalf("建第二位测试员工失败: %v", err)
	}
}

const (
	kbPreviewPath = "/api/ai/workers/" + kbWorkerID + "/knowledge/preview"
	kbSearchPath  = "/api/ai/workers/" + kbWorkerID + "/knowledge/search"
	kbDocsPath    = "/api/ai/workers/" + kbWorkerID + "/knowledge/docs"
	kbChunksPath  = "/api/ai/workers/" + kbWorkerID + "/knowledge/chunks"
	kbUploadPath  = "/api/ai/workers/" + kbWorkerID + "/knowledge/uploads"
)

// kbPutBase 往真台账里写一条属于这位员工的库行，返回它的 id（ownBase 那道归属闸要有真数据可问）。
func kbPutBase(t *testing.T, env *kbEnv, name string) string {
	t.Helper()
	id := kb.BaseID(env.workerID, name)
	if err := env.meta.UpsertBase(context.Background(), &kb.Base{ID: id, WorkerID: env.workerID,
		Name: name, SourcePath: env.dir, Status: kb.BaseStatusReady, DocCount: 1}); err != nil {
		t.Fatalf("写库行失败: %v", err)
	}
	return id
}

// kbPutDoc 往真台账里写一篇，返回它的 id。sourcePath 由调用方给（onDisk 那一列量的就是它）。
func kbPutDoc(t *testing.T, env *kbEnv, kbID, sourcePath string) string {
	t.Helper()
	id := kb.DocID(kbID, sourcePath)
	if err := env.meta.PutDoc(context.Background(), &kb.Doc{ID: id, KBID: kbID, SourcePath: sourcePath,
		SourceName: filepath.Base(sourcePath), ChunkCount: 2, Status: kb.DocStatusOK}); err != nil {
		t.Fatalf("写文档行失败: %v", err)
	}
	return id
}

// TestKnowledgeHandlerPreviewRealKnobsTakeEffect 预览那两枚滑块必须真的换掉尺子（走真 Service，
// 不走替身：替身回显自己给的数字，证不了「拖了生效」）。
//
// 同一段 1,100 字：按 400 字切必须比按配置现值 600 字切出更多块，且每块都不超过上限。
// 这一格红的那两种形状都长得像成功：参数被 cfg 顶掉（滑块是摆设，块数照旧），
// 以及回落拿的是出厂默认而不是 s.cfg（改过 ai.kb.chunkChars 之后预览与入库各切一把）。
func TestKnowledgeHandlerPreviewRealKnobsTakeEffect(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	router := kbRouter(t, env, nil)
	text := strings.Repeat("甲", 1100)

	byCfg := kbReq(t, router, "POST", kbPreviewPath, `{"text":`+strconv.Quote(text)+`}`)
	if byCfg.code != 200 {
		t.Fatalf("状态码 = %d：%s", byCfg.code, byCfg.body)
	}
	by400 := kbReq(t, router, "POST", kbPreviewPath,
		`{"text":`+strconv.Quote(text)+`,"maxChars":300,"overlapChars":0}`)
	if by400.code != 200 {
		t.Fatalf("状态码 = %d：%s", by400.code, by400.body)
	}
	loose, _ := byCfg.data["total"].(float64)
	tight, _ := by400.data["total"].(float64)
	// 出厂那份是 600 字 / 重叠 80（步长 520），1,100 字切 3 块；收到 300 字不留重叠（步长 300）应是 4 块。
	// 两档只差一档就会撞成同一个数（400/0 也切 3 块，第一版就是这么红的），所以这里量的是「变多」。
	if !(tight > loose) {
		t.Fatalf("maxChars 从配置现值收到 300 之后块数没变（%v → %v）：这一枚滑块在预览这一头没生效",
			loose, tight)
	}
	// 每块都不许超过上限：超限那几块不报错，只会在嵌入侧被静默截掉尾巴（见 chunk.go 头部）。
	for i, raw := range by400.data["chunks"].([]any) {
		ch := raw.(map[string]any)
		if ch["chars"].(float64) > 300 {
			t.Errorf("第 %d 块 %v 字，超过 300 的上限", i+1, ch["chars"])
		}
		if ch["idx"].(float64) != float64(i) {
			t.Errorf("第 %d 块的 idx = %v，期望 %d（面板把 idx 当「第几块」显示，序错了就整栏错位）",
				i+1, ch["idx"], i)
		}
	}
	// 不留重叠与留 100 字重叠必须是两笔账：重叠 0 被当成哨兵吞掉时，两次结果逐字相同，
	// 而那枚滑块就是假旋钮（这一格的判据是「字数总和变大」，不是「块数变少」——后者重叠 0 也满足）。
	withOver := kbReq(t, router, "POST", kbPreviewPath,
		`{"text":`+strconv.Quote(text)+`,"maxChars":300,"overlapChars":100}`)
	sum := func(d map[string]any) float64 {
		var s float64
		for _, raw := range d["chunks"].([]any) {
			s += raw.(map[string]any)["chars"].(float64)
		}
		return s
	}
	if a, b := sum(by400.data), sum(withOver.data); !(b > a) {
		t.Errorf("重叠 100 字之后的总字数（%v）没超过重叠 0 的（%v）：重叠那一枚没往下递，或者 0 被当成「没填」", b, a)
	}
}

// TestKnowledgeHandlerPreviewGuards 两格参数守卫：空正文与「填了但不是个数」都报死，
// 且一次都不许走到核心层（revCalls 必须 0）。
//
// 后者为什么不能静默回落成配置现值：那一档的账面是「请求发出去了、滑块没生效」，
// 症状与预览显示 3 块而真入库进来 8 块完全同一族——这一域最贵的从来不是报错，是对不上。
func TestKnowledgeHandlerPreviewGuards(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{}
	router := kbRouter(t, env, f)

	cases := []struct {
		name, body, wantMsg string
	}{
		{"空正文", `{"text":"   "}`, "正文是空的"},
		{"maxChars 不是个数", `{"text":"甲","maxChars":"abc"}`, "maxChars 要填整数"},
		{"overlapChars 不是个数", `{"text":"甲","overlapChars":"many"}`, "overlapChars 要填整数"},
	}
	for _, c := range cases {
		res := kbReq(t, router, "POST", kbPreviewPath, c.body)
		if res.code != 400 {
			t.Errorf("%s：状态码 = %d，期望 400（%s）", c.name, res.code, res.body)
		}
		if !strings.Contains(res.msg(), c.wantMsg) {
			t.Errorf("%s：报错没点名 %q：%q", c.name, c.wantMsg, res.msg())
		}
	}
	if f.revCalls != 0 {
		t.Fatalf("参数不成立时核心层 PreviewChunks 被调了 %d 次，期望 0 次", f.revCalls)
	}

	// 两格都不填＝「这枚旋钮没动」，递给核心层的必须是各自的哨兵（0 / −1），
	// 而不是 0/0：重叠那一头的 0 是合法值「不留重叠」，用 0 当哨兵会把「没填」读成「不留」。
	if res := kbReq(t, router, "POST", kbPreviewPath, `{"text":"甲"}`); res.code != 200 {
		t.Fatalf("只填正文时状态码 = %d：%s", res.code, res.body)
	}
	if f.revCalls != 1 || f.gotMax != 0 || f.gotOverlap != -1 {
		t.Errorf("缺省递给核心层的哨兵不对：calls=%d maxChars=%d overlapChars=%d，期望 1/0/-1",
			f.revCalls, f.gotMax, f.gotOverlap)
	}
}

// TestKnowledgeHandlerSearchSeparatesUnsetFromZero 最低相似度那枚滑块的三态收成一条（SearchFloor）。
//
// 留空 → 0（核心层回落配置现值）；拖到最左（0.00）→ kb.SearchAnyScore；填 0.42 → 原样。
// 前两态共用 0 就是假旋钮：用户拖到最左，实际拿到的是配置里那 0.7 的门槛，
// 症状是「资料明明灌进去了，检索测试还是召不回」，而它长得完全像「库里真的没相关内容」。
func TestKnowledgeHandlerSearchSeparatesUnsetFromZero(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "检索测试库")
	f := &kbFaceStub{meta: env.meta, hits: []kb.Hit{
		{Score: 0.91, Payload: kb.Payload{DocID: "d1", SourceName: "甲.md", ChunkIdx: 0, Text: "第一块正文"}}}}
	router := kbRouter(t, env, f)

	cases := []struct {
		name, body string
		wantFloor  float64
		wantTopK   int
	}{
		{"留空用配置", `{"kbId":` + strconv.Quote(baseID) + `,"query":"甲"}`, 0, 0},
		{"拖到最左", `{"kbId":` + strconv.Quote(baseID) + `,"query":"甲","minScore":0}`, kb.SearchAnyScore, 0},
		{"显式填值", `{"kbId":` + strconv.Quote(baseID) + `,"query":"甲","minScore":0.42}`, 0.42, 0},
		{"带上条数", `{"kbId":` + strconv.Quote(baseID) + `,"query":"甲","topK":9,"minScore":0.1}`, 0.1, 9},
	}
	for _, c := range cases {
		res := kbReq(t, router, "POST", kbSearchPath, c.body)
		if res.code != 200 {
			t.Fatalf("%s：状态码 = %d，期望 200（%s）", c.name, res.code, res.body)
		}
		if f.gotFloor != c.wantFloor {
			t.Errorf("%s：递给检索的 minScore = %v，期望 %v", c.name, f.gotFloor, c.wantFloor)
		}
		if f.gotTopK != c.wantTopK {
			t.Errorf("%s：递给检索的 topK = %d，期望 %d", c.name, f.gotTopK, c.wantTopK)
		}
	}
	if f.searchCalls != len(cases) {
		t.Errorf("检索被调 %d 次，期望 %d 次", f.searchCalls, len(cases))
	}
	if v := f.gotCtx.Value(kbProbeKey{}); v != "probe" {
		t.Errorf("核心层收到的不是请求那一只 ctx（哨兵 = %v）", v)
	}
	// 命中要逐条带出处：正文、第几块、哪一篇、分数——缺一枚就只剩「有 N 条」，
	// 而检索测试这一格存在的理由正是让人看见召回的是哪一块。
	last := kbReq(t, router, "POST", kbSearchPath, `{"kbId":`+strconv.Quote(baseID)+`,"query":"甲"}`)
	hit := (last.data["hits"].([]any))[0].(map[string]any)
	if last.data["total"].(float64) != 1 {
		t.Errorf("total 应与命中数同份出处：%v", last.data["total"])
	}
	if hit["text"] != "第一块正文" || hit["docName"] != "甲.md" ||
		hit["idx"].(float64) != 0 || hit["score"].(float64) != 0.91 {
		t.Errorf("命中投影不对：%v", hit)
	}
}

// TestKnowledgeHandlerSearchGuardsAndCodes 检索那一条的三类「不是一次正常检索」：
// 没选库（400 点名那一格）、库不属于这位员工（403）、环境没就位（400 带原因）。
//
// 归属这道闸必须有：kbId 是从 (workerId, 库名) 推出来的，把地址里的 :workerId 换成自己的
// 而 kbId 仍填别人名下的那一枚，不查就是「列出他人文档的标题与磁盘路径」。
func TestKnowledgeHandlerSearchGuardsAndCodes(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	mine := kbPutBase(t, env, "自己的库")
	kbPutOtherWorker(t, env)
	theirs := kb.BaseID(kbOtherWorkerID, "别人的库")
	if err := env.meta.UpsertBase(context.Background(), &kb.Base{ID: theirs, WorkerID: kbOtherWorkerID,
		Name: "别人的库", SourcePath: `D:/other`}); err != nil {
		t.Fatalf("写他人库行失败: %v", err)
	}

	f := &kbFaceStub{meta: env.meta}
	router := kbRouter(t, env, f)
	// 没选库：空 kbId 不许一路走到检索（那一头会拿空 kb_id 去过滤，回 0 条看着像「库里没相关内容」）。
	res := kbReq(t, router, "POST", kbSearchPath, `{"query":"甲"}`)
	if res.code != 400 || !strings.Contains(res.msg(), "检索要先选定一个知识库") {
		t.Errorf("没填 kbId = (%d,%q)，期望 400 且点名那一格：%s", res.code, res.msg(), res.body)
	}
	res = kbReq(t, router, "POST", kbSearchPath, `{"kbId":"`+mine+`","query":"  "}`)
	if res.code != 400 || !strings.Contains(res.msg(), "检索语句是空的") {
		t.Errorf("空语句 = (%d,%q)，期望 400：%s", res.code, res.msg(), res.body)
	}
	if f.searchCalls != 0 {
		t.Fatalf("两条参数都没成立时检索被调了 %d 次，期望 0 次", f.searchCalls)
	}
	// 别人的库：403，而且一次都不许去打向量库。
	res = kbReq(t, router, "POST", kbSearchPath, `{"kbId":"`+theirs+`","query":"甲"}`)
	if res.code != 403 {
		t.Errorf("查别人的库 = %d，期望 403：%s", res.code, res.body)
	}
	if f.searchCalls != 0 {
		t.Fatalf("归属没过还是去检索了（%d 次）：那道闸形同虚设", f.searchCalls)
	}
	// 台账里根本没有这一枚 id：404（不是 403——「不存在」与「不是你的」在界面上要分开，
	// 前者是面板上那份库刚被删掉，后者是接线掉了或有人越界）。
	res = kbReq(t, router, "POST", kbSearchPath, `{"kbId":"kb-not-exist","query":"甲"}`)
	if res.code != 404 {
		t.Errorf("查不存在的库 = %d，期望 404：%s", res.code, res.body)
	}

	// 环境没就位必须 400 带原因；真 bug 必须 500（两条并成一条就都读不出该做什么）。
	g := &kbFaceStub{meta: env.meta, err: kb.Unavailable("本机没起 Qdrant：请按文档启动 6333")}
	router2 := kbRouter(t, env, g)
	res = kbReq(t, router2, "POST", kbSearchPath, `{"kbId":"`+mine+`","query":"甲"}`)
	if res.code != 400 || !strings.Contains(res.msg(), "知识库当前不可用") {
		t.Errorf("环境没就位 = (%d,%q)，期望 400 并带上那句原因：%s", res.code, res.msg(), res.body)
	}
	h := &kbFaceStub{meta: env.meta, err: context.DeadlineExceeded}
	router3 := kbRouter(t, env, h)
	res = kbReq(t, router3, "POST", kbSearchPath, `{"kbId":"`+mine+`","query":"甲"}`)
	if res.code != 500 || !strings.Contains(res.msg(), "知识库检索测试失败") {
		t.Errorf("真 bug 被并成 400 了？= (%d,%q)", res.code, res.msg())
	}
	if g.searchCalls != 1 || h.searchCalls != 1 {
		t.Errorf("两条错误分支都得真的走到核心层：calls=%d/%d", g.searchCalls, h.searchCalls)
	}
}

// TestKnowledgeHandlerListChunksNeedsBothIDs 逐块读回的两道守卫 + 投影。
//
// 空 docId 在 handler 这一头就报死：核心层同样拒，但那一头的拒绝是普通 error → 500，
// 而「面板漏传一枚参数」本该是 400 那一档（用户看得见的该是「该填的没填」，不是服务端 bug）。
func TestKnowledgeHandlerListChunksNeedsBothIDs(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "文档块库")
	docID := kbPutDoc(t, env, baseID, filepath.Join(env.dir, "甲.md"))
	f := &kbFaceStub{meta: env.meta, pts: []kb.Point{
		{Payload: kb.Payload{DocID: docID, ChunkIdx: 1, Text: "第二块", UpdatedAt: 1730000000000}},
		{Payload: kb.Payload{DocID: docID, ChunkIdx: 0, Text: "第一块正文", UpdatedAt: 1730000000001}}}}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "GET", kbChunksPath+"?kbId="+baseID, "")
	if res.code != 400 || !strings.Contains(res.msg(), "kbId 与 docId") {
		t.Errorf("只带 kbId = (%d,%q)，期望 400 且点名两枚都缺不得：%s", res.code, res.msg(), res.body)
	}
	if f.chunkCalls != 0 {
		t.Fatalf("参数不齐时核心层被调了 %d 次", f.chunkCalls)
	}
	// 台账里点名不到的一篇：404 而不是「200 + 空块表」。后者的形状是「这篇没块」，
	// 而真正的原因是那一行早被下一次扫描剪掉了——两件事必须长得不一样。
	res = kbReq(t, router, "GET", kbChunksPath+"?kbId="+baseID+"&docId=doc-else", "")
	if res.code != 404 || !strings.Contains(res.msg(), "台账里没有这一篇") {
		t.Errorf("查不存在的篇 = (%d,%q)，期望 404：%s", res.code, res.msg(), res.body)
	}
	if f.chunkCalls != 0 {
		t.Fatalf("台账里没有这一篇还是去读向量库了（%d 次）", f.chunkCalls)
	}

	res = kbReq(t, router, "GET", kbChunksPath+"?kbId="+baseID+"&docId="+docID+"&serverUrl="+kbAddrB, "")
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if f.chunkCalls != 1 || f.gotKbID != baseID || f.gotDocID != docID || f.gotOverride != kbAddrB {
		t.Errorf("递给核心层的三枚不对：calls=%d kbId=%q docId=%q override=%q",
			f.chunkCalls, f.gotKbID, f.gotDocID, f.gotOverride)
	}
	// 原序递出：排序是实现类那一头的承诺（本机 Qdrant 的 scroll 回的是点 id 序，ListByDoc 自己排完
	// 才交出来，那条已在 qdrant 包的用例钉住）。handler 再排一遍就是第二个出处——
	// 而且它拿的是 idx 的字符串序时，第 10 块会排到第 2 块前面。
	rows := res.data["chunks"].([]any)
	if len(rows) != 2 {
		t.Fatalf("块数不对：%s", res.body)
	}
	for i, want := range []float64{1, 0} {
		got := rows[i].(map[string]any)["idx"].(float64)
		if got != want {
			t.Fatalf("第 %d 行递回 idx=%v，期望 %v（原序，不许在 HTTP 这一层重排）", i+1, got, want)
		}
	}
	first := rows[1].(map[string]any)
	if first["chars"].(float64) != 5 || first["text"] != "第一块正文" ||
		first["updatedAt"].(float64) != 1730000000001 {
		t.Errorf("块读数不对：%v", first)
	}
}

// TestKnowledgeHandlerListDocsReadsRealLedgerAndTellsOnDisk 文档列表走**真**台账 + 真磁盘：
// onDisk 那一列是删除之后那句提示的唯一读数，拿替身回显就证不了它量的是磁盘此刻。
//
// 一篇的 source_path 指向临时目录里真存在的文件，另一篇指向已被删掉的路径。
// 两者在台账上完全一样（status=ok、chunk_count=2），只有这一列分开——它错了，面板就会
// 在「删了就真没了」的那一篇后面挂一句「下次扫描会灌回来」（反之亦然）。
func TestKnowledgeHandlerListDocsReadsRealLedgerAndTellsOnDisk(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "账面库")
	keep := filepath.Join(env.dir, "还在.md")
	gone := filepath.Join(env.dir, "没了.md")
	if err := os.WriteFile(keep, []byte("盘上那份的正文"), 0o644); err != nil {
		t.Fatalf("准备盘上那一篇失败: %v", err)
	}
	kbPutDoc(t, env, baseID, gone)
	kbPutDoc(t, env, baseID, keep)
	router := kbRouter(t, env, nil) // 真 Service + 真台账

	res := kbReq(t, router, "GET", kbDocsPath+"?kbId="+baseID, "")
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	rows, _ := res.data["docs"].([]any)
	if len(rows) != 2 {
		t.Fatalf("docs 应恰好 2 条：%s", res.body)
	}
	byName := map[string]map[string]any{}
	for _, raw := range rows {
		d := raw.(map[string]any)
		byName[d["name"].(string)] = d
	}
	if on, _ := byName["还在.md"]["onDisk"].(bool); !on {
		t.Errorf("盘上真有的那一篇 onDisk = false：%v", byName["还在.md"])
	}
	if on, _ := byName["没了.md"]["onDisk"].(bool); on {
		t.Errorf("盘上已经没有的那一篇 onDisk = true：%v", byName["没了.md"])
	}
	// 篇数与块数只有 base 那一份出处：列表这一头不许再求一遍和（两处货币早晚对不上）。
	if _, ok := res.data["chunks"]; ok {
		t.Errorf("GET docs 又回了一份块数（%v）：库行那两列是唯一出处，面板读 base", res.data["chunks"])
	}
	baseRow, _ := res.data["base"].(map[string]any)
	if baseRow["id"] != baseID || baseRow["workerId"] != env.workerID {
		t.Errorf("base 投影不对：%v", baseRow)
	}
	// 分页字段必须带：缺省 page=1/pageSize=8，总数是 2。
	if res.data["totalDocs"].(float64) != 2 {
		t.Errorf("totalDocs 应=2：%v", res.data["totalDocs"])
	}
	if res.data["page"].(float64) != 1 {
		t.Errorf("page 缺省应=1：%v", res.data["page"])
	}
	if res.data["pageSize"].(float64) != 8 {
		t.Errorf("pageSize 缺省应=8：%v", res.data["pageSize"])
	}

	// 分页过滤也通：pageSize=1 第二页只剩「还在.md」，q 过滤只剩「没」那一条。
	p2 := kbReq(t, router, "GET", kbDocsPath+"?kbId="+baseID+"&page=2&pageSize=1", "")
	if p2Rows, _ := p2.data["docs"].([]any); len(p2Rows) != 1 || p2.data["totalDocs"].(float64) != 2 {
		t.Errorf("page=2&pageSize=1 应只回 1 条且 total=2：%s", p2.body)
	}
	flt := kbReq(t, router, "GET", kbDocsPath+"?kbId="+baseID+"&q=没", "")
	if fltRows, _ := flt.data["docs"].([]any); len(fltRows) != 1 {
		t.Errorf("q=没 应只过滤出 1 条：%s", flt.body)
	}

	// 没有台账 / 别人的库 / 空 kbId 三态各归各的码。
	if got := kbReq(t, router, "GET", kbDocsPath, ""); got.code != 400 {
		t.Errorf("空 kbId = %d，期望 400：%s", got.code, got.body)
	}
	kbPutOtherWorker(t, env)
	theirs := kb.BaseID(kbOtherWorkerID, "他人库")
	if err := env.meta.UpsertBase(context.Background(), &kb.Base{ID: theirs, WorkerID: kbOtherWorkerID, Name: "他人库"}); err != nil {
		t.Fatalf("写他人库行失败: %v", err)
	}
	if got := kbReq(t, router, "GET", kbDocsPath+"?kbId="+theirs, ""); got.code != 403 {
		t.Errorf("查别人的库 = %d，期望 403：%s", got.code, got.body)
	}
}

// TestKnowledgeHandlerDeleteDocTellsTheTruthAfterwards 逐篇删除：先点名台账里那一篇（404 挡在前面），
// 再把「源文件还在盘上、下一次扫描会灌回来」这一枚读数如实递出去。
//
// 裁定是「允许删 + 如实提示」：不拦（拦了就是「点了删除没反应」的第二个静默），
// 也不隐藏（隐藏了用户会以为删掉就永久没了，而下一篇同名文档重灌时他又会愣一次）。
// deleted 的块数取自替身（真删要连向量库），rescanWillRestore 取的却是**真磁盘**——
// 那一句提示承重的是它，替身在这里只能给一个路径。
func TestKnowledgeHandlerDeleteDocTellsTheTruthAfterwards(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "删除测试库")
	keep := filepath.Join(env.dir, "盘上还有.md")
	gone := filepath.Join(env.dir, "盘上没有.md")
	if err := os.WriteFile(keep, []byte("盘上那份的正文"), 0o644); err != nil {
		t.Fatalf("准备盘上那一篇失败: %v", err)
	}
	docKeep := kbPutDoc(t, env, baseID, keep)
	docGone := kbPutDoc(t, env, baseID, gone)

	f := &kbFaceStub{meta: env.meta, delN: 3}
	router := kbRouter(t, env, f)

	// 台账里根本没有的这一篇：404 且一次都不许走到删除。拿一枚拼错的 docId 走到底，
	// 回包会是「删了 0 块 / 200」——那是「点了删除什么也没发生，而界面上看不出区别」。
	res := kbReq(t, router, "DELETE", kbDocsPath, `{"kbId":"`+baseID+`","docId":"doc-typo"}`)
	if res.code != 404 || !strings.Contains(res.msg(), "台账里没有这一篇") {
		t.Errorf("删一枚台账里没有的 = (%d,%q)，期望 404：%s", res.code, res.msg(), res.body)
	}
	if f.deleteCalls != 0 {
		t.Fatalf("点名不到还是删了（%d 次）", f.deleteCalls)
	}
	res = kbReq(t, router, "DELETE", kbDocsPath, `{"kbId":"`+baseID+`"}`)
	if res.code != 400 || !strings.Contains(res.msg(), "kbId 与 docId") {
		t.Errorf("只带 kbId = (%d,%q)，期望 400：%s", res.code, res.msg(), res.body)
	}
	if f.deleteCalls != 0 {
		t.Fatalf("空 docId 走到了删除那一头（%d 次）：那是整库删除的形状", f.deleteCalls)
	}

	res = kbReq(t, router, "DELETE", kbDocsPath,
		`{"kbId":"`+baseID+`","docId":"`+docKeep+`","serverUrl":"  `+kbAddrB+`  "}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if f.deleteCalls != 1 || f.gotKbID != baseID || f.gotDocID != docKeep || f.gotOverride != kbAddrB {
		t.Errorf("递给核心层的三枚不对：calls=%d kbId=%q docId=%q override=%q",
			f.deleteCalls, f.gotKbID, f.gotDocID, f.gotOverride)
	}
	if res.data["deleted"].(float64) != 3 {
		t.Errorf("删掉的块数没递出来：%s", res.body)
	}
	if on, _ := res.data["rescanWillRestore"].(bool); !on {
		t.Errorf("源文件明明还在盘上，rescanWillRestore = %v：%s", on, res.body)
	}
	if res.data["sourcePath"] != keep || res.data["docName"] != "盘上还有.md" {
		t.Errorf("那句提示没点名是哪一篇、哪一份文件：%v", res.data)
	}

	// 另一篇（路径已经没了）：同一格必须是 false，否则面板会对一篇真的删干净了的文档
	// 说一句「下次扫描会灌回来」——那会把人按在磁盘上找一个不存在的文件。
	res = kbReq(t, router, "DELETE", kbDocsPath, `{"kbId":"`+baseID+`","docId":"`+docGone+`"}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if on, _ := res.data["rescanWillRestore"].(bool); on {
		t.Errorf("盘上已经没有的那一篇回了 rescanWillRestore=true：%s", res.body)
	}

	// 删除失败分两类：环境没就位 → 400 带原因；其余 → 500。并成一条就没法自救。
	g := &kbFaceStub{meta: env.meta, delErr: kb.Unavailable("本机没起 Qdrant：请按文档启动 6333")}
	router2 := kbRouter(t, env, g)
	res = kbReq(t, router2, "DELETE", kbDocsPath, `{"kbId":"`+baseID+`","docId":"`+docKeep+`"}`)
	if res.code != 400 || !strings.Contains(res.msg(), "知识库当前不可用") {
		t.Errorf("环境没就位时删除 = (%d,%q)，期望 400：%s", res.code, res.msg(), res.body)
	}
}

// TestKnowledgeHandlerUploadAcceptsPastedBody 正文粘贴那一份收成一枚文件，走的是同一条写入链。
//
// 三格各管一种失效：
//   - 粘了正文没选文件也能提交（否则「导入文档」那一格就是只能传文件，与截图那条功能不对齐）；
//   - 文件名由标题推、补 .md，标题留空时报死（拿一份目录去接无名内容会每次多一篇）；
//   - 粘贴那一枚排在选中的文件之后，且 written 那一条链照旧逐枚点名（面板「这次写下 N 份」要包含它）。
func TestKnowledgeHandlerUploadAcceptsPastedBody(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := kbUploadedStub("")
	f.corpus = filepath.Join(env.dir, "workspace", "知识库员工")
	router := kbRouter(t, env, f)

	res := kbUploadReq(t, router, kbUploadPath,
		map[string]string{"sourcePath": `D:/docs`, "title": "使用要点", "text": "第一段\n\n第二段"},
		kbUploadField, [2]string{"甲.md", "文件正文"})
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if len(f.gotFiles) != 2 {
		t.Fatalf("递给核心层的文件数 = %d，期望 2（选中的一枚 + 粘贴的一枚）：%+v", len(f.gotFiles), f.gotFiles)
	}
	if f.gotFiles[0].Name != "甲.md" || string(f.gotFiles[0].Data) != "文件正文" {
		t.Errorf("选中的文件排在粘贴之前这条被换掉了：%+v", f.gotFiles)
	}
	if f.gotFiles[1].Name != "使用要点.md" || string(f.gotFiles[1].Data) != "第一段\n\n第二段" {
		t.Errorf("粘贴那一份的文件名或正文不对：%+v", f.gotFiles[1])
	}

	// 只粘正文、一枚文件都没选：这一格必须能提交（那份内容本身就是一篇文档）。
	only := kbUploadedStub("")
	only.corpus = `D:/docs`
	router2 := kbRouter(t, env, only)
	res = kbUploadReq(t, router2, kbUploadPath,
		map[string]string{"sourcePath": `D:/docs`, "title": "只有正文", "text": "全文"}, kbUploadField)
	if res.code != 200 || len(only.gotFiles) != 1 || only.gotFiles[0].Name != "只有正文.md" {
		t.Errorf("只粘正文那一次 = (%d, %v)：%s", res.code, only.gotFiles, res.body)
	}

	// 粘了正文没标题：报死并点名那一格，一次都不许往下走（拿时间戳之类去兜名就是每次多一篇）。
	none := kbUploadedStub("")
	none.corpus = `D:/docs`
	router3 := kbRouter(t, env, none)
	res = kbUploadReq(t, router3, kbUploadPath,
		map[string]string{"sourcePath": `D:/docs`, "text": "没有标题的正文"}, kbUploadField)
	if res.code != 400 || !strings.Contains(res.msg(), "文档标题") {
		t.Errorf("正文没标题 = (%d,%q)，期望 400 且点名那一格：%s", res.code, res.msg(), res.body)
	}
	if none.upCalls != 0 {
		t.Fatalf("标题缺失时核心层被调了 %d 次", none.upCalls)
	}
}

// TestKnowledgeHandlerUploadCarriesChunkKnobs 上传那两枚滑块必须真的递到核心层（走唯一那枚注入点）。
//
// 「重叠 0」这一档单独钉：它既是一个合法值（不留重叠），又是缺省时该递的哨兵 −1 的反面。
// 面板留空 → 递 −1（用配置现值）；面板拖到 0 → 递 0（真不留重叠）。两者混成一个就是假旋钮。
// 而填了却不是个数时报死（静默回落成配置现值，症状与滑块变成摆设同一族）。
func TestKnowledgeHandlerUploadCarriesChunkKnobs(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := kbUploadedStub("")
	f.corpus = `D:/docs`
	router := kbRouter(t, env, f)

	res := kbUploadReq(t, router, kbUploadPath,
		map[string]string{"sourcePath": `D:/docs`, "maxChars": "500", "overlapChars": "0"},
		kbUploadField, [2]string{"甲.md", "正文"})
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if f.gotMax != 500 || f.gotOverlap != 0 {
		t.Errorf("滑块没递下去：maxChars=%d overlapChars=%d，期望 500/0（重叠 0 被当成「没填」就是假旋钮）",
			f.gotMax, f.gotOverlap)
	}
	// 唯一注入点：面板这一头只该走带参数的那一条，不带参数的那一条已经从窄接口删掉了。
	if f.upCalls != 1 || f.chunkedCalls != 1 {
		t.Errorf("调用计数不对：upCalls=%d chunkedCalls=%d，期望 1/1（两条都走等于第二个注入点）",
			f.upCalls, f.chunkedCalls)
	}

	// 两格都不填：递给各自的哨兵（0 / −1），核心层那一头就沿用配置现值。
	g := kbUploadedStub("")
	g.corpus = `D:/docs`
	router2 := kbRouter(t, env, g)
	if res := kbUploadReq(t, router2, kbUploadPath, map[string]string{"sourcePath": `D:/docs`},
		kbUploadField, [2]string{"甲.md", "正文"}); res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if g.gotMax != 0 || g.gotOverlap != -1 {
		t.Errorf("留空递的哨兵不对：maxChars=%d overlapChars=%d，期望 0/-1", g.gotMax, g.gotOverlap)
	}

	// 不是个数：报死并点名哪一格，一次都不许往下走。
	h := kbUploadedStub("")
	h.corpus = `D:/docs`
	router3 := kbRouter(t, env, h)
	res = kbUploadReq(t, router3, kbUploadPath,
		map[string]string{"sourcePath": `D:/docs`, "maxChars": "五百"}, kbUploadField,
		[2]string{"甲.md", "正文"})
	if res.code != 400 || !strings.Contains(res.msg(), "maxChars 要填整数") {
		t.Errorf("滑块填了「五百」= (%d,%q)，期望 400 并点名那一格：%s", res.code, res.msg(), res.body)
	}
	if h.upCalls != 0 {
		t.Fatalf("参数不成立时核心层被调了 %d 次", h.upCalls)
	}
}

// TestKnowledgeHandlerListBasesSeedsTheSliders 开面板那一次读数：三枚滑块的初值取自那份 Config，
// 面板不许抄字面量（抄了就是第二个出处，症状是「改了 ai.kb.chunkChars，滑块还停在 600」）。
func TestKnowledgeHandlerListBasesSeedsTheSliders(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{ready: true, corpus: `D:/docs`, meta: env.meta,
		conf: kb.Config{ChunkChars: 512, ChunkOverlapChars: 64, DefaultTopK: 7, DefaultMinScore: 0.42}}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "GET", "/api/ai/workers/"+env.workerID+"/knowledge/bases", "")
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	chunk, _ := res.data["chunk"].(map[string]any)
	if chunk == nil || chunk["maxChars"] != float64(512) || chunk["overlapChars"] != float64(64) {
		t.Fatalf("chunk 那一份读数不对：%s", res.body)
	}
	search, _ := res.data["search"].(map[string]any)
	if search == nil || search["topK"] != float64(7) || search["minScore"] != 0.42 {
		t.Fatalf("search 那一份读数不对：%s", res.body)
	}
	// 上面那一份 upload 不能被这份新读数挤掉：四枚口径是另一格面板（导入）在读的。
	up, _ := res.data["upload"].(map[string]any)
	if up == nil || up["subDir"] != kb.UploadDirName || up["defaultSourcePath"] != `D:/docs` {
		t.Errorf("upload 那一份读数缺了：%s", res.body)
	}
}

// TestKnowledgeManageRoutesUnknownWorkerIs404OnAllFaces 五条新出口沿用同一条 :workerId 校验。
//
// 写成 mustWorker（它读 :id）时任何 workerId 都查不到，症状是恒 404——那一条已经被既有的
// 三条打过，这里补的是「新加的那几枚也没各写一套」。
func TestKnowledgeManageRoutesUnknownWorkerIs404OnAllFaces(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	f := &kbFaceStub{ready: true, meta: env.meta}
	router := kbRouter(t, env, f)
	bad := "wk-not-exist"

	calls := []struct{ method, path, body string }{
		{"POST", "/api/ai/workers/" + bad + "/knowledge/preview", `{"text":"甲"}`},
		{"POST", "/api/ai/workers/" + bad + "/knowledge/search", `{"kbId":"kb-1","query":"甲"}`},
		{"GET", "/api/ai/workers/" + bad + "/knowledge/docs?kbId=kb-1", ""},
		{"DELETE", "/api/ai/workers/" + bad + "/knowledge/docs", `{"kbId":"kb-1","docId":"d-1"}`},
		{"GET", "/api/ai/workers/" + bad + "/knowledge/chunks?kbId=kb-1&docId=d-1", ""},
	}
	for _, c := range calls {
		res := kbReq(t, router, c.method, c.path, c.body)
		if res.code != 404 {
			t.Errorf("%s %s = %d，期望 404：%s", c.method, c.path, res.code, res.body)
		}
	}
	if f.searchCalls != 0 || f.revCalls != 0 || f.chunkCalls != 0 || f.deleteCalls != 0 {
		t.Fatalf("员工不存在时核心层还是被调了：search %d / preview %d / chunks %d / delete %d",
			f.searchCalls, f.revCalls, f.chunkCalls, f.deleteCalls)
	}
}
