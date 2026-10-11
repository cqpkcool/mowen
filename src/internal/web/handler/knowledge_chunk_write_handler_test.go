package handler

// 块级写侧三条出口的 HTTP 形状（2026-10-10，与「文档块」那一格按截图重排同批）。
//
// 单独一份文件而不是接着 knowledge_manage_handler_test.go 往下写：那两份都已 650~830 行，
// 本仓的 1,000 行源文件围栏（web 包 repo_size_fence_test.go）量的是单个文件。这一份共用
// 同 package 的夹具（kbSetup/kbRouter/kbReq/kbPutBase/kbPutDoc/kbPutOtherWorker/kbFaceStub）。
//
// 判据形状与那两份一致，两条都不能少：
//   - 状态码 + 报错文案点名哪一格（「参数没填」与「不是你的库」与「环境没起」必须分得开）；
//   - 替身的 calls 计数——只断言状态码时，「400 因为没填 docId」与「400 因为向量库没起」
//     在账面上是同一个绿。calls==0 才证得「参数那道闸真的挡在核心层前面」。
//
// 这四条出口都走替身而不是真 Service：这里量的是 HTTP 那一层的契约（参数怎么收成核心层
// 的哪几个入参、状态码怎么映射、回执怎么投影），真嵌真删那是 kb 包与 qdrant 包各自的用例。

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/kb"
)

// kbAppendReceipt 替身递回的一份「追加成功」回执（面板拿它就地更新那张卡）。
func kbAppendReceipt(docID string, idx int, text string, tags []string) *kb.ChunkReceipt {
	return &kb.ChunkReceipt{DocID: docID, ChunkIdx: idx, PointID: kb.PointID("kb-x", docID, idx),
		Text: text, Tags: tags, UpdatedAt: 1730000000000}
}

// TestChunkWriteAddPassesParamsAndReceipt 追加那一格：正文/标签/归属篇/地址覆写/请求 ctx 五枚
// 必须逐字递进核心层，且回执带 idx/正文字数/标签（缺任一枚面板就接不住刚写下的那块）。
func TestChunkWriteAddPassesParamsAndReceipt(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "追加库")
	docID := kbPutDoc(t, env, baseID, filepath.Join(env.dir, "甲.md"))
	f := &kbFaceStub{meta: env.meta, appendedChunk: kbAppendReceipt(docID, 3, "新块正文", []string{"要点", "外链"})}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "POST", kbChunksPath,
		`{"kbId":"`+baseID+`","docId":"`+docID+`","text":"新块正文","tags":["要点","外链"],"serverUrl":"  `+kbAddrB+`  "}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if f.appendCalls != 1 || f.manualCalls != 0 {
		t.Fatalf("调用数不对：Append %d 次 / EnsureManualDoc %d 次，期望 1/0（给了 docId 就不该新建篇）",
			f.appendCalls, f.manualCalls)
	}
	if f.gotKbID != baseID || f.gotDocID != docID || f.gotAppendText != "新块正文" ||
		strings.Join(f.gotAppendTags, "|") != "要点|外链" || f.gotOverride != kbAddrB {
		t.Errorf("递给核心层的五枚不对：kbId=%q docId=%q text=%q tags=%v override=%q",
			f.gotKbID, f.gotDocID, f.gotAppendText, f.gotAppendTags, f.gotOverride)
	}
	if v := f.gotCtx.Value(kbProbeKey{}); v != "probe" {
		t.Errorf("核心层收到的不是请求那一只 ctx（哨兵 = %v）", v)
	}
	ch, _ := res.data["chunk"].(map[string]any)
	if ch["idx"].(float64) != 3 || ch["text"] != "新块正文" || ch["chars"].(float64) != 4 {
		t.Errorf("回执投影不对：%v", ch)
	}
	if tags, _ := ch["tags"].([]any); len(tags) != 2 || tags[0] != "要点" {
		t.Errorf("回执没带标签（面板勾选/编辑要靠它）：%v", ch["tags"])
	}
}

// TestChunkWriteAddNewDocNameGoesThroughEnsureManualDoc 只给新标题（docName）那一条：
// 先建一条磁盘上没有文件的 manual 篇（Doc.Manual 的唯一生产者），再往它尾部追加，docId 用的是新建那一篇。
//
// 这一格分两种错法：把 docName 当 docId 直接递下去（核心层拿一枚推不出自源路径的 id 去写），
// 以及建了 manual 篇却没把它的 id 换成 AppendChunk 的入参（那块写进了一篇不存在的文档）。
func TestChunkWriteAddNewDocNameGoesThroughEnsureManualDoc(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "手建库")
	newDoc := &kb.Doc{ID: "doc-manual-9", KBID: baseID, SourceName: "使用要点", Manual: true}
	f := &kbFaceStub{meta: env.meta, ensuredDoc: newDoc,
		appendedChunk: kbAppendReceipt(newDoc.ID, 0, "全文", nil)}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "POST", kbChunksPath,
		`{"kbId":"`+baseID+`","docName":"使用要点","text":"全文"}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if f.manualCalls != 1 || f.gotManualTitle != "使用要点" {
		t.Errorf("新建 manual 篇那一步没走到或标题不对：calls=%d title=%q", f.manualCalls, f.gotManualTitle)
	}
	if f.appendCalls != 1 || f.gotDocID != newDoc.ID {
		t.Errorf("追加用的 docId 不是新建那一篇：calls=%d docId=%q，期望 %q",
			f.appendCalls, f.gotDocID, newDoc.ID)
	}
	if f.gotOverride != "" {
		t.Errorf("没填 serverUrl 时覆写应为空串（递 %q 会去改寻址那一台）", f.gotOverride)
	}
}

// TestChunkWriteAddGuardsAndCodes 追加的六类「不是一次正常追加」，每一类 calls 必须 0：
// 没选库、空正文、篇既没挑也没给名（都排在 ownBase 之前或之后各归各档）、库不是这位员工的、
// docId 台账里点名不到、环境没就位。
func TestChunkWriteAddGuardsAndCodes(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "守卫库")
	docID := kbPutDoc(t, env, baseID, filepath.Join(env.dir, "甲.md"))
	f := &kbFaceStub{meta: env.meta, appendedChunk: kbAppendReceipt(docID, 0, "x", nil)}
	router := kbRouter(t, env, f)

	// 空正文排在 ownBase 之前：连台账都不该读（一次越界的读都比多一次写便宜）。
	res := kbReq(t, router, "POST", kbChunksPath, `{"kbId":"`+baseID+`","docId":"`+docID+`","text":"   "}`)
	if res.code != 400 || !strings.Contains(res.msg(), "新增文档块要填正文") {
		t.Errorf("空正文 = (%d,%q)，期望 400 且点名那一格：%s", res.code, res.msg(), res.body)
	}
	// 库没选：报死且一次都不许读台账。
	res = kbReq(t, router, "POST", kbChunksPath, `{"text":"正文"}`)
	if res.code != 400 || !strings.Contains(res.msg(), "要先选定一个知识库") {
		t.Errorf("没填 kbId = (%d,%q)：%s", res.code, res.msg(), res.body)
	}
	// 库是自己的、正文也填了，但既没挑篇也没给新标题：400 点名那一格（那是接线掉了的形状）。
	res = kbReq(t, router, "POST", kbChunksPath, `{"kbId":"`+baseID+`","text":"正文"}`)
	if res.code != 400 || !strings.Contains(res.msg(), "指定归属的文档") {
		t.Errorf("docId/docName 都没给 = (%d,%q)：%s", res.code, res.msg(), res.body)
	}
	// 别人的库：ownBase 挡在 mustDoc/Append 之前 → 403。
	kbPutOtherWorker(t, env)
	theirs := kb.BaseID(kbOtherWorkerID, "他人追加库")
	if err := env.meta.UpsertBase(context.Background(), &kb.Base{ID: theirs, WorkerID: kbOtherWorkerID, Name: "他人追加库"}); err != nil {
		t.Fatalf("写他人库行失败: %v", err)
	}
	res = kbReq(t, router, "POST", kbChunksPath, `{"kbId":"`+theirs+`","docId":"`+docID+`","text":"正文"}`)
	if res.code != 403 {
		t.Errorf("往别人的库追加 = %d，期望 403：%s", res.code, res.body)
	}
	// 台账里点名不到的一篇：404（不是让核心层拿一枚野 docID 往下写）。
	res = kbReq(t, router, "POST", kbChunksPath, `{"kbId":"`+baseID+`","docId":"doc-typo","text":"正文"}`)
	if res.code != 404 || !strings.Contains(res.msg(), "台账里没有这一篇") {
		t.Errorf("删/写给没点名的篇 = (%d,%q)，期望 404：%s", res.code, res.msg(), res.body)
	}
	if f.appendCalls != 0 || f.manualCalls != 0 {
		t.Fatalf("五道参数/归属闸全没过时核心层被调了 Append %d / Ensure %d 次，期望都是 0 次",
			f.appendCalls, f.manualCalls)
	}

	// 环境没就位（Unavail）→ 400 带原因；真 bug → 500，两条不许并成一条。
	g := &kbFaceStub{meta: env.meta, appendErr: kb.Unavailable("本机没起 Qdrant：请按文档启动 6333")}
	router2 := kbRouter(t, env, g)
	res = kbReq(t, router2, "POST", kbChunksPath, `{"kbId":"`+baseID+`","docId":"`+docID+`","text":"正文"}`)
	if res.code != 400 || !strings.Contains(res.msg(), "知识库当前不可用") {
		t.Errorf("环境没就位时追加 = (%d,%q)，期望 400 并带原因：%s", res.code, res.msg(), res.body)
	}
	if g.appendCalls != 1 {
		t.Errorf("错误分支得真的走到核心层：calls=%d", g.appendCalls)
	}
}

// TestChunkWriteEditPassesIdxAndReembedFlag 编辑那一格：idx 逐字递下去（保住「编辑第 N 块还是第 N 块」），
// 正文改（reembedded=true）与只改标签（false）两态各回各的旗子——面板那句提示的唯一事实来源。
func TestChunkWriteEditPassesIdxAndReembedFlag(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "编辑库")
	docID := kbPutDoc(t, env, baseID, filepath.Join(env.dir, "甲.md"))

	f := &kbFaceStub{meta: env.meta, updatedChunk: kbAppendReceipt(docID, 2, "改后正文", []string{"改过"}), reembedRet: true}
	router := kbRouter(t, env, f)
	res := kbReq(t, router, "PUT", kbChunksPath,
		`{"kbId":"`+baseID+`","docId":"`+docID+`","idx":2,"text":"改后正文","tags":["改过"],"serverUrl":"`+kbAddrB+`"}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if f.updateCalls != 1 || f.gotUpdateIdx != 2 || f.gotKbID != baseID || f.gotDocID != docID ||
		f.gotAppendText != "改后正文" || f.gotOverride != kbAddrB {
		t.Errorf("递给核心层的六枚不对：calls=%d idx=%d kbId=%q docId=%q text=%q override=%q",
			f.updateCalls, f.gotUpdateIdx, f.gotKbID, f.gotDocID, f.gotAppendText, f.gotOverride)
	}
	if re, _ := res.data["reembedded"].(bool); !re {
		t.Errorf("正文改了却没回 reembedded=true：%s（面板就会说「不会重新生成向量」）", res.body)
	}
	if v := f.gotCtx.Value(kbProbeKey{}); v != "probe" {
		t.Errorf("核心层收到的不是请求那一只 ctx（哨兵 = %v）", v)
	}

	// 只改标签那一条：核心层回 false，界面须显式说「不会重新生成向量」。
	g := &kbFaceStub{meta: env.meta, updatedChunk: kbAppendReceipt(docID, 2, "改后正文", []string{"标签"}), reembedRet: false}
	router2 := kbRouter(t, env, g)
	res = kbReq(t, router2, "PUT", kbChunksPath,
		`{"kbId":"`+baseID+`","docId":"`+docID+`","idx":2,"text":"改后正文","tags":["标签"]}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if re, _ := res.data["reembedded"].(bool); re {
		t.Errorf("只改标签却回了 reembedded=true：%s（那是白重嵌一遍的账面）", res.body)
	}
}

// TestChunkWriteEditGuardsAndCodes 编辑的六类不成立：kbId/docId 不齐、idx 缺失/为负/非整数、空正文，
// 全过不了参数闸（calls 必须 0）；归属两道（403/404）与「这篇没有第 N 块」（核心层 Unavailable→400）各归各档。
func TestChunkWriteEditGuardsAndCodes(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "编辑守卫库")
	docID := kbPutDoc(t, env, baseID, filepath.Join(env.dir, "甲.md"))
	f := &kbFaceStub{meta: env.meta, updatedChunk: kbAppendReceipt(docID, 0, "x", nil), reembedRet: true}
	router := kbRouter(t, env, f)

	cases := []struct{ name, body, wantMsg string }{
		{"缺 kbId", `{"docId":"` + docID + `","idx":0,"text":"正文"}`, "同时带 kbId 与 docId"},
		{"缺 docId", `{"kbId":"` + baseID + `","idx":0,"text":"正文"}`, "同时带 kbId 与 docId"},
		{"idx 缺失", `{"kbId":"` + baseID + `","docId":"` + docID + `","text":"正文"}`, "指定块序号 idx"},
		{"idx 为负", `{"kbId":"` + baseID + `","docId":"` + docID + `","idx":-1,"text":"正文"}`, "非负整数"},
		{"idx 非整数", `{"kbId":"` + baseID + `","docId":"` + docID + `","idx":"abc","text":"正文"}`, "非负整数"},
		{"空正文", `{"kbId":"` + baseID + `","docId":"` + docID + `","idx":1,"text":"  "}`, "编辑文档块要填正文"},
	}
	for _, c := range cases {
		res := kbReq(t, router, "PUT", kbChunksPath, c.body)
		if res.code != 400 || !strings.Contains(res.msg(), c.wantMsg) {
			t.Errorf("%s = (%d,%q)，期望 400 且点名 %q：%s", c.name, res.code, res.msg(), c.wantMsg, res.body)
		}
	}
	if f.updateCalls != 0 {
		t.Fatalf("六条参数都没成立时核心层 Update 被调了 %d 次，期望 0 次", f.updateCalls)
	}
	// 别人的库 403（ownBase 挡在 Update 前）；台账没这篇 404。
	kbPutOtherWorker(t, env)
	theirs := kb.BaseID(kbOtherWorkerID, "他人编辑库")
	if err := env.meta.UpsertBase(context.Background(), &kb.Base{ID: theirs, WorkerID: kbOtherWorkerID, Name: "他人编辑库"}); err != nil {
		t.Fatalf("写他人库行失败: %v", err)
	}
	if res := kbReq(t, router, "PUT", kbChunksPath,
		`{"kbId":"`+theirs+`","docId":"`+docID+`","idx":0,"text":"正文"}`); res.code != 403 {
		t.Errorf("改别人库里的块 = %d，期望 403：%s", res.code, res.body)
	}
	if res := kbReq(t, router, "PUT", kbChunksPath,
		`{"kbId":"`+baseID+`","docId":"doc-none","idx":0,"text":"正文"}`); res.code != 404 {
		t.Errorf("改台账里点名不到的篇 = %d，期望 404：%s", res.code, res.body)
	}
	if f.updateCalls != 0 {
		t.Fatalf("归属没过还是去改了（%d 次）", f.updateCalls)
	}
	// 「这篇没有第 N 块」在核心层是 Unavailable → 400（不是 500）。
	g := &kbFaceStub{meta: env.meta, updateErr: kb.Unavailable("这篇没有第 9 块")}
	router2 := kbRouter(t, env, g)
	res := kbReq(t, router2, "PUT", kbChunksPath,
		`{"kbId":"`+baseID+`","docId":"`+docID+`","idx":9,"text":"正文"}`)
	if res.code != 400 || !strings.Contains(res.msg(), "知识库当前不可用") {
		t.Errorf("越界块序号 = (%d,%q)，期望 400：%s", res.code, res.msg(), res.body)
	}
}

// TestChunkWriteDeletePassesIdxsAndBatch 删块：单块与「删除所选」批量共用一条出口，idxs 逐枚原序递下去，
// deleted 的块数取自核心层（真删要连向量库）。全选删两枚时 calls 仍是 1（批量不是循环单删，否则删一半失败=半删状态）。
func TestChunkWriteDeletePassesIdxsAndBatch(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "删块库")
	docID := kbPutDoc(t, env, baseID, filepath.Join(env.dir, "甲.md"))
	f := &kbFaceStub{meta: env.meta, delChunkN: 2}
	router := kbRouter(t, env, f)

	res := kbReq(t, router, "DELETE", kbChunksPath,
		`{"kbId":"`+baseID+`","docId":"`+docID+`","idxs":[1,3],"serverUrl":"`+kbAddrB+`"}`)
	if res.code != 200 {
		t.Fatalf("状态码 = %d：%s", res.code, res.body)
	}
	if f.delChunkCalls != 1 {
		t.Fatalf("批量删被拆成了 %d 次单删调用，期望 1 次", f.delChunkCalls)
	}
	if len(f.gotIdxs) != 2 || f.gotIdxs[0] != 1 || f.gotIdxs[1] != 3 {
		t.Errorf("idxs 没原序递下去：%v，期望 [1 3]", f.gotIdxs)
	}
	if f.gotKbID != baseID || f.gotDocID != docID || f.gotOverride != kbAddrB {
		t.Errorf("递给核心层的三枚不对：kbId=%q docId=%q override=%q", f.gotKbID, f.gotDocID, f.gotOverride)
	}
	if res.data["deleted"].(float64) != 2 {
		t.Errorf("删掉的块数没递出来：%s", res.body)
	}
	if v := f.gotCtx.Value(kbProbeKey{}); v != "probe" {
		t.Errorf("核心层收到的不是请求那一只 ctx（哨兵 = %v）", v)
	}
}

// TestChunkWriteDeleteGuardsAndCodes 删块的五类不成立：kbId/docId 不齐、idxs 缺失/空数组/含负值/含非整数，
// 都在 handler 报死（calls 必须 0）——把「接线掉了」读成「用户什么都没选」会把真因盖住。归属两档另测。
func TestChunkWriteDeleteGuardsAndCodes(t *testing.T) {
	env, cleanup := kbSetup(t)
	defer cleanup()
	baseID := kbPutBase(t, env, "删块守卫库")
	docID := kbPutDoc(t, env, baseID, filepath.Join(env.dir, "甲.md"))
	f := &kbFaceStub{meta: env.meta, delChunkN: 1}
	router := kbRouter(t, env, f)

	cases := []struct{ name, body, wantMsg string }{
		{"缺 docId", `{"kbId":"` + baseID + `","idxs":[0]}`, "同时带 kbId 与 docId"},
		{"缺 kbId", `{"docId":"` + docID + `","idxs":[0]}`, "同时带 kbId 与 docId"},
		{"idxs 缺失", `{"kbId":"` + baseID + `","docId":"` + docID + `"}`, "给出块序号列表 idxs"},
		{"idxs 空数组", `{"kbId":"` + baseID + `","docId":"` + docID + `","idxs":[]}`, "给出块序号列表 idxs"},
		{"idxs 含负值", `{"kbId":"` + baseID + `","docId":"` + docID + `","idxs":[0,-2]}`, "给出块序号列表 idxs"},
		{"idxs 含非整数", `{"kbId":"` + baseID + `","docId":"` + docID + `","idxs":[0,"x"]}`, "给出块序号列表 idxs"},
	}
	for _, c := range cases {
		res := kbReq(t, router, "DELETE", kbChunksPath, c.body)
		if res.code != 400 || !strings.Contains(res.msg(), c.wantMsg) {
			t.Errorf("%s = (%d,%q)，期望 400 且点名 %q：%s", c.name, res.code, res.msg(), c.wantMsg, res.body)
		}
	}
	if f.delChunkCalls != 0 {
		t.Fatalf("六条参数都没成立时核心层 DeleteChunks 被调了 %d 次，期望 0 次", f.delChunkCalls)
	}
	// 别人的库 403、点名不到的篇 404，都挡在 DeleteChunks 之前。
	kbPutOtherWorker(t, env)
	theirs := kb.BaseID(kbOtherWorkerID, "他人删块库")
	if err := env.meta.UpsertBase(context.Background(), &kb.Base{ID: theirs, WorkerID: kbOtherWorkerID, Name: "他人删块库"}); err != nil {
		t.Fatalf("写他人库行失败: %v", err)
	}
	if res := kbReq(t, router, "DELETE", kbChunksPath,
		`{"kbId":"`+theirs+`","docId":"`+docID+`","idxs":[0]}`); res.code != 403 {
		t.Errorf("删别人库里的块 = %d，期望 403：%s", res.code, res.body)
	}
	if res := kbReq(t, router, "DELETE", kbChunksPath,
		`{"kbId":"`+baseID+`","docId":"doc-none","idxs":[0]}`); res.code != 404 {
		t.Errorf("删台账里点名不到的篇 = %d，期望 404：%s", res.code, res.body)
	}
	if f.delChunkCalls != 0 {
		t.Fatalf("归属没过还是去删了（%d 次）", f.delChunkCalls)
	}
}
