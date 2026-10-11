package kb

import (
	"context"
	"strings"
	"testing"
)

// 块级写侧（新增 / 编辑 / 删块 + manual 免剪枝）的核心层判点。
//
// handler 那一层只验「参数递下去没有、状态码映射对不对」，这三条口径都住在 package kb，
// 而且都是「账面与向量库对不上、且只有人眼看得出来」那一族最恨的形状，所以只能在这里判：
//  ① 追加取的是「现有块的最大序号 + 1」而不是 len(blocks)——删过中间一块后两者不等，
//     用 len 会把新块落到一个已存在的 chunk_idx 上、PointID 撞车即静默覆盖那块；
//  ② 编辑落回同一枚确定性 PointID（不换号、不牵连邻居），且「正文变了才重嵌、只改标签不重嵌」；
//  ③ 删块按点 id 精确删（DeletePoints），绝不走 DeleteByDoc 那一档（那会把整篇带走）；
//  ④ manual 篇（面板建出来、盘上没文件）整目录扫描时免剪枝，否则用户刚加的块下次扫描静默蒸发；
//  ⑤ 每一次写都跟着 refreshBaseCounts，库行计数与台账现存篇逐块求和是同一个数。

// chunkWriteDoc 灌一篇至少 3 块的文档，返回 (svc, embedder, store, meta, baseID, docID, 块数)。
// 至少要 3 块：删中间那一条（idx=1）后剩 idx{0,2}，才能把「nextIdx=max+1」与「nextIdx=len」分开。
func chunkWriteDoc(t *testing.T) (*Service, *fakeEmbedder, *fakeStore, Meta, string, string, int) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 6))
	svc, e, st, m := newIngestService(t, ingestConfig())
	base, _, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("夹具入库失败: %v", err)
	}
	doc := docList(t, m, base.ID)[0]
	if doc.ChunkCount < 3 {
		t.Fatalf("夹具这篇只有 %d 块，量不出「删中间一块后 max+1≠len」", doc.ChunkCount)
	}
	return svc, e, st, m, base.ID, doc.ID, doc.ChunkCount
}

// TestAppendChunkUsesMaxIdxPlusOne 判第 ① 条：删掉中间一块后追加，新块要落在 max+1 而不是 len。
func TestAppendChunkUsesMaxIdxPlusOne(t *testing.T) {
	ctx := context.Background()
	svc, _, st, m, kbID, docID, k := chunkWriteDoc(t)

	// 删掉第 1 块：剩余块序号 {0,2,3,...,k-1}，len=k-1，而 max+1=k——两把尺子在这一格必须分开。
	if n, err := svc.DeleteChunks(ctx, kbID, docID, []int{1}, ""); err != nil || n != 1 {
		t.Fatalf("删中间一块：%d err=%v，期望 1", n, err)
	}
	lastID := PointID(kbID, docID, k-1)
	lastTextBefore := pointText(t, st, lastID)

	_, err := svc.AppendChunk(ctx, kbID, docID, "这是追加到尾部的新块", nil, "")
	if err != nil {
		t.Fatalf("追加块失败: %v", err)
	}

	pts, err := svc.DocChunks(ctx, kbID, docID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != k {
		t.Fatalf("追加后这块应有 %d 块（原 %d 删 1 加 1），实得 %d", k, k, len(pts))
	}
	// 新块序号 = max+1 = k（用 len 会算成 k-1，正好撞在最后那块上）。
	if pts[len(pts)-1].Payload.ChunkIdx != k {
		t.Errorf("追加块落在序号 %d，期望 %d——len 那把尺子会把新块盖到已存在的尾块上", pts[len(pts)-1].Payload.ChunkIdx, k)
	}
	// 且尾块没被覆盖：它的正文还是原来那一份（撞车即覆盖、不报错，正是这一格的靶子）。
	if got := pointText(t, st, lastID); got != lastTextBefore {
		t.Errorf("序号 %d 那块被追加盖掉了：%q → %q（PointID 撞车即静默覆盖，len 之错的直接后果）", k-1, lastTextBefore, got)
	}
	// 台账块数按现存点重数 = k。
	if d := docByID(t, m, kbID, docID); d == nil || d.ChunkCount != k {
		t.Errorf("追加后台账块数不对：%+v，期望 %d", d, k)
	}
	// 库行计数跟着刷：现存篇逐块求和（refreshBaseCounts）。
	if b := mustBase(t, m, kbID); b.ChunkCount != k || b.DocCount != 1 {
		t.Errorf("追加后库行计数 doc=%d chunk=%d，期望 1/%d", b.DocCount, b.ChunkCount, k)
	}
}

// TestAppendChunkSingleEmbedAndReceipt 判「追加只嵌这一枚、走段落通道、回执带清洗过的标签」。
func TestAppendChunkSingleEmbedAndReceipt(t *testing.T) {
	ctx := context.Background()
	svc, e, st, _, kbID, docID, _ := chunkWriteDoc(t)

	_, pBefore := e.channels()
	upBefore := countCall(st, "upsert:")

	rec, err := svc.AppendChunk(ctx, kbID, docID, "带标签的追加块", []string{" 重要 ", "重要", "", "草稿"}, "")
	if err != nil {
		t.Fatalf("追加失败: %v", err)
	}
	_, pAfter := e.channels()
	// 只多嵌这一段（追加不该把整篇重嵌）。
	if len(pAfter)-len(pBefore) != 1 {
		t.Errorf("追加走段落通道多了 %d 段，期望恰好 1（只嵌新加的那一块）", len(pAfter)-len(pBefore))
	}
	// 恰好一次 1 枚的 Upsert。
	if countCall(st, "upsert:")-upBefore != 1 {
		t.Error("追加没有只 Upsert 一枚（多出来的一趟就是在重嵌整篇）")
	}
	// 标签去空白、去重、保序。
	want := []string{"重要", "草稿"}
	if strings.Join(rec.Tags, ",") != strings.Join(want, ",") {
		t.Errorf("回执标签 = %v，期望 %v（去空白/去重/保序）", rec.Tags, want)
	}
	if rec.DocID != docID || rec.PointID != PointID(kbID, docID, rec.ChunkIdx) || rec.Text != "带标签的追加块" {
		t.Errorf("回执字段不对：%+v", rec)
	}
	if rec.UpdatedAt == 0 {
		t.Error("回执没带更新时间")
	}
}

// TestUpdateChunkTextChangeReembedsSameID 判第 ② 条的前半：正文变了 → 重嵌，但仍落回同一枚确定性 id、
// 只嵌这一枚、邻居块的 id 与正文一律不动。
func TestUpdateChunkTextChangeReembedsSameID(t *testing.T) {
	ctx := context.Background()
	svc, e, st, _, kbID, docID, k := chunkWriteDoc(t)

	pts, _ := svc.DocChunks(ctx, kbID, docID, "")
	targetIdx := pts[1].Payload.ChunkIdx
	id := PointID(kbID, docID, targetIdx)
	neighborID := PointID(kbID, docID, pts[2].Payload.ChunkIdx)
	neighborText := pointText(t, st, neighborID)
	_, pBefore := e.channels()

	rec, reembedded, err := svc.UpdateChunk(ctx, kbID, docID, targetIdx, "改过之后的新正文", nil, "")
	if err != nil {
		t.Fatalf("编辑失败: %v", err)
	}
	if !reembedded {
		t.Error("正文变了却没报 reembedded=true（界面那句「重新生成向量」就成了谎）")
	}
	_, pAfter := e.channels()
	if len(pAfter)-len(pBefore) != 1 {
		t.Errorf("编辑重嵌多了 %d 段，期望恰好 1（只嵌这一枚，不该整篇重嵌）", len(pAfter)-len(pBefore))
	}
	if rec.PointID != id {
		t.Errorf("编辑后落到了 %s，期望原 id %s（换号就是「刚被别处召回引用的那块没了」）", rec.PointID, id)
	}
	// 点数不变：同一枚覆盖，不新增。
	if got := st.pointCount(); got != k {
		t.Errorf("编辑后点数 %d，期望仍是 %d（编辑不该长出新点）", got, k)
	}
	if pointText(t, st, id) != "改过之后的新正文" {
		t.Errorf("目标块正文没改成：%q", pointText(t, st, id))
	}
	// 邻居没被牵连：正文、id 都原样。
	if pointText(t, st, neighborID) != neighborText {
		t.Error("编辑把邻居块一起重嵌/挪位了——只该动用户点的那一块")
	}
}

// TestUpdateChunkTagsOnlyNoReembed 判第 ② 条的后半：正文逐字相同、只换标签 → SetPointPayload、
// 不重嵌（reembedded=false），且向量留在原点（Upsert 会连向量一起覆盖，走它就红）。
func TestUpdateChunkTagsOnlyNoReembed(t *testing.T) {
	ctx := context.Background()
	svc, e, st, _, kbID, docID, _ := chunkWriteDoc(t)

	pts, _ := svc.DocChunks(ctx, kbID, docID, "")
	targetIdx := pts[1].Payload.ChunkIdx
	id := PointID(kbID, docID, targetIdx)
	sameText := pts[1].Payload.Text

	_, pBefore := e.channels()
	upBefore := countCall(st, "upsert:")

	rec, reembedded, err := svc.UpdateChunk(ctx, kbID, docID, targetIdx, sameText, []string{"贴个标签"}, "")
	if err != nil {
		t.Fatalf("只改标签失败: %v", err)
	}
	if reembedded {
		t.Error("正文没变却报了 reembedded=true——界面那句「只改标签不会重新生成向量」就成了谎")
	}
	_, pAfter := e.channels()
	if len(pAfter) != len(pBefore) {
		t.Error("只改标签却重嵌了一段（白等一次 ONNX，且向量随贴标签漂移）")
	}
	if countCall(st, "upsert:") != upBefore {
		t.Error("只改标签走了 Upsert（那会连向量一起覆盖，等于偷偷重嵌）")
	}
	if !hasCall(st, "setpayload:"+id) {
		t.Errorf("没走 set-payload 这一条：%v", st.callLog())
	}
	// 正文保留、标签换掉。
	now := pointOf(t, st, id)
	if now.Payload.Text != sameText {
		t.Errorf("只改标签把正文也弄丢了：%q", now.Payload.Text)
	}
	if strings.Join(now.Payload.Tags, ",") != "贴个标签" {
		t.Errorf("标签没落库：%v", now.Payload.Tags)
	}
	if rec.PointID != id {
		t.Errorf("回执 id %s 与原确定性 id %s 不符", rec.PointID, id)
	}
}

// TestDeleteChunksBatchDedupAndPrecise 判第 ③ 条：批量删去重后一次 DeletePoints、返回去重后的块数，
// 只删点名那几块、绝不清整篇。
func TestDeleteChunksBatchDedupAndPrecise(t *testing.T) {
	ctx := context.Background()
	svc, _, st, m, kbID, docID, k := chunkWriteDoc(t)

	// idxs=[1,1,2] 去重成 2 块，一次批量请求（不是循环两次）。
	n, err := svc.DeleteChunks(ctx, kbID, docID, []int{1, 1, 2}, "")
	if err != nil {
		t.Fatalf("批量删失败: %v", err)
	}
	if n != 2 {
		t.Errorf("返回删除块数 %d，期望 2（[1,1,2] 去重后是两块）", n)
	}
	if !hasCall(st, "deletepoints:"+kbID+":2") {
		t.Errorf("删块没按 id 批量删一次：%v", st.callLog())
	}
	// 绝不能出现针对整篇的 DeleteByDoc（那是「删单块却把整篇带走」）。
	for _, c := range st.callLog() {
		if c == "delete:"+docID {
			t.Error("删块走了 DeleteByDoc——整篇被带走了")
		}
	}
	if got := st.pointCount(); got != k-2 {
		t.Errorf("删两块后点数 %d，期望 %d", got, k-2)
	}
	// 邻居块的 id 保留（没挪位）。
	if _, ok := st.pts[PointID(kbID, docID, 0)]; !ok {
		t.Error("第 0 块被连带删掉了")
	}
	// 台账块数与库行按现存点重数。
	if d := docByID(t, m, kbID, docID); d.ChunkCount != k-2 {
		t.Errorf("删后台账块数 %d，期望 %d", d.ChunkCount, k-2)
	}
	if b := mustBase(t, m, kbID); b.ChunkCount != k-2 {
		t.Errorf("删后库行 chunk=%d，期望 %d", b.ChunkCount, k-2)
	}
}

// TestDeleteChunksRefusesEmptyAndNegative 判空清单与负序号在入口就拒，且不发任何向量库调用。
func TestDeleteChunksRefusesEmptyAndNegative(t *testing.T) {
	ctx := context.Background()
	svc, _, st, _, kbID, docID, _ := chunkWriteDoc(t)

	before := len(st.callLog())
	if _, err := svc.DeleteChunks(ctx, kbID, docID, nil, ""); err == nil {
		t.Error("空清单删除竟然成功了（那是「什么都没删」却报成功的假绿形状）")
	} else if IsUnavailable(err) {
		t.Errorf("空清单被报成「环境没就位」：%v", err)
	}
	if _, err := svc.DeleteChunks(ctx, kbID, docID, []int{0, -1}, ""); err == nil {
		t.Error("含负序号的删除竟然成功了（接线掉了的形状）")
	}
	if len(st.callLog()) != before {
		t.Errorf("被拒的删除仍打到了向量库：%v", st.callLog()[before:])
	}
}

// TestChunkWriteGuardsAndUnavailable 三道闸分开说：空参＝接线掉了（普通错误，不是 Unavailable），
// 台账缺失 / 向量库不应答 / 台账没这篇＝环境没就位（Unavailable）。未装配句柄不 panic。
func TestChunkWriteGuardsAndUnavailable(t *testing.T) {
	ctx := context.Background()
	svc, st, _, kbID, docID := svcWithDoc(t)

	// 空 kb / 空 doc：普通错误，且不许被翻成 Unavailable（否则节点会说「去起 Qdrant」误导用户）。
	for _, bad := range [][2]string{{"", docID}, {kbID, ""}, {"  ", docID}} {
		_, err := svc.AppendChunk(ctx, bad[0], bad[1], "正文", nil, "")
		if err == nil || IsUnavailable(err) {
			t.Errorf("空参追加返回 %v，期望非 Unavailable 的普通错误", err)
		}
	}
	// 空正文：也是接线层面的错。
	if _, err := svc.AppendChunk(ctx, kbID, docID, "   ", nil, ""); err == nil || IsUnavailable(err) {
		t.Errorf("空正文追加返回 %v", err)
	}

	// 台账没这篇 → Unavailable（写侧不许落在没有台账指向的孤儿向量上）。
	if _, err := svc.AppendChunk(ctx, kbID, "d-没有这一篇", "正文", nil, ""); !IsUnavailable(err) {
		t.Errorf("往不存在的篇追加返回 %v，期望 Unavailable", err)
	}

	// 向量库不应答 → Unavailable，且不动台账。
	st.avail, st.why = false, "假向量库：没连上"
	if _, err := svc.AppendChunk(ctx, kbID, docID, "新正文", nil, ""); !IsUnavailable(err) {
		t.Errorf("向量库不可用时追加返回 %v，期望 Unavailable", err)
	} else if !strings.Contains(err.Error(), "没连上") {
		t.Errorf("Unavailable 原因没透传：%v", err)
	}
	st.avail = true

	// 台账未装配 → Unavailable（三处写侧同一口径）。
	naked := NewService(ingestConfig(), nil)
	if _, err := naked.AppendChunk(ctx, "kb-x", "d-x", "正文", nil, ""); !IsUnavailable(err) {
		t.Errorf("无台账的追加返回 %v，期望 Unavailable", err)
	}
	if _, _, err := naked.UpdateChunk(ctx, "kb-x", "d-x", 0, "正文", nil, ""); !IsUnavailable(err) {
		t.Errorf("无台账的编辑返回 %v，期望 Unavailable", err)
	}
	if _, err := naked.DeleteChunks(ctx, "kb-x", "d-x", []int{0}, ""); !IsUnavailable(err) {
		t.Errorf("无台账的删块返回 %v，期望 Unavailable", err)
	}

	// 未装配（nil 接收者）不 panic，一律 Unavailable。
	var nilSvc *Service
	if _, err := nilSvc.AppendChunk(ctx, "kb", "d", "正文", nil, ""); !IsUnavailable(err) {
		t.Errorf("nil 句柄追加返回 %v", err)
	}
	if _, err := nilSvc.EnsureManualDoc(ctx, "kb", "标题", ""); !IsUnavailable(err) {
		t.Errorf("nil 句柄建 manual 篇返回 %v", err)
	}
}

// TestEnsureManualDocCreatesAndReusesIdempotent 判 manual 那一列的唯一生产者：按标题建一条 Manual 篇，
// 同名再建原样返回、不翻倍、不重置块数；id 用合成 key（绝对路径永不以 manual:// 开头，结构上不可能撞车）。
func TestEnsureManualDocCreatesAndReusesIdempotent(t *testing.T) {
	ctx := context.Background()
	svc, _, _, m, kbID := svcEmptyBase(t)

	if strings.TrimSpace(kbID) == "" {
		t.Fatal("夹具库行为空")
	}
	// 空 kb / 空标题：普通错误，不是 Unavailable。
	if _, err := svc.EnsureManualDoc(ctx, "", "标题", ""); err == nil || IsUnavailable(err) {
		t.Errorf("空 kb 建 manual 返回 %v", err)
	}
	if _, err := svc.EnsureManualDoc(ctx, kbID, "   ", ""); err == nil || IsUnavailable(err) {
		t.Errorf("空标题建 manual 返回 %v", err)
	}

	d, err := svc.EnsureManualDoc(ctx, kbID, "会议手记", "")
	if err != nil {
		t.Fatalf("建 manual 篇失败: %v", err)
	}
	wantID := DocID(kbID, "manual://会议手记")
	if d.ID != wantID || !d.Manual || d.SourceName != "会议手记" {
		t.Errorf("manual 篇形状不对：%+v", d)
	}
	if d.ChunkCount != 0 {
		t.Errorf("新建 manual 篇块数应为 0，实得 %d", d.ChunkCount)
	}

	// 同名再建：原样返回、台账仍只一篇。
	d2, err := svc.EnsureManualDoc(ctx, kbID, "会议手记", "")
	if err != nil {
		t.Fatal(err)
	}
	if d2.ID != wantID {
		t.Errorf("同名再建换了 id（%s vs %s）", d2.ID, wantID)
	}
	if l := len(docList(t, m, kbID)); l != 1 {
		t.Errorf("同名再建后台账 %d 篇，期望仍是 1", l)
	}

	// 往这篇追加一块（manual 篇块数从 0 起）。
	rec, err := svc.AppendChunk(ctx, kbID, wantID, "手记第一块", nil, "")
	if err != nil {
		t.Fatalf("往 manual 篇追加失败: %v", err)
	}
	if rec.ChunkIdx != 0 {
		t.Errorf("空 manual 篇首块序号 %d，期望 0", rec.ChunkIdx)
	}
	if b := mustBase(t, m, kbID); b.DocCount != 1 || b.ChunkCount != 1 {
		t.Errorf("追加后库行 doc=%d chunk=%d，期望 1/1", b.DocCount, b.ChunkCount)
	}
}

// TestManualDocExemptFromPrune 判第 ④ 条：manual 篇盘上本没文件，整目录再扫一次不能把它剪掉。
// 剪掉的症状是「用户刚加的块，下一次扫描静默蒸发」——账面、向量两侧都无痕。
func TestManualDocExemptFromPrune(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 4))
	svc, _, st, m := newIngestService(t, ingestConfig())
	base, _, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatal(err)
	}

	md, err := svc.EnsureManualDoc(ctx, base.ID, "手记", "")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := svc.AppendChunk(ctx, base.ID, md.ID, "手记里的一块", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	manPoint := rec.PointID

	// 再扫同一个目录：manual 篇不在 seen 里，剪枝必须因 Manual 旗跳过它。
	res, err := resIngest(svc, ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("第二次扫描失败: %v", err)
	}
	if res.Pruned != 0 {
		t.Errorf("第二次扫描剪掉了 %d 篇，期望 0（manual 篇被静默抹掉就是这一格的病）", res.Pruned)
	}
	if d := docByID(t, m, base.ID, md.ID); d == nil || !d.Manual {
		t.Error("扫描后 manual 台账行消失了")
	}
	if _, ok := st.pts[manPoint]; !ok {
		t.Error("扫描后 manual 那一篇的块被从向量库删掉了")
	}
}

// TestChunkWriteRejectsBadEmbedShape 判嵌入实现类违约那一档：追加 / 编辑各验一次——
// 单块要么恰好 1 条、且维度等于 Dim，否则报死，绝不拿半条向量去写点（与整篇入库的数值形状校验同一条款）。
func TestChunkWriteRejectsBadEmbedShape(t *testing.T) {
	ctx := context.Background()

	// 条数不符（返了 2 条）。
	svc, e, st, _, kbID, docID, _ := chunkWriteDoc(t)
	pts, _ := svc.DocChunks(ctx, kbID, docID, "")
	targetIdx := pts[0].Payload.ChunkIdx
	e.overridePass = [][]float32{{1, 2, 3, 4, 5, 6, 7, 8}, {1, 2, 3, 4, 5, 6, 7, 8}}
	upBefore := countCall(st, "upsert:")
	if _, err := svc.AppendChunk(ctx, kbID, docID, "新块", nil, ""); err == nil {
		t.Fatal("嵌入返回 2 条却写成功了（半条向量落点就是静默毁数据）")
	} else if IsUnavailable(err) {
		t.Errorf("实现类违约被报成环境没就位：%v", err)
	}
	if countCall(st, "upsert:") != upBefore {
		t.Error("违约的嵌入结果仍被 Upsert 了")
	}

	// 维度不符（1 条但只有 3 维 ≠ Dim=8）。
	e.overridePass = [][]float32{{1, 2, 3}}
	if _, _, err := svc.UpdateChunk(ctx, kbID, docID, targetIdx, "换成正文让它重嵌", nil, ""); err == nil {
		t.Fatal("嵌入维度不符却编辑成功了")
	} else if IsUnavailable(err) {
		t.Errorf("维度违约被报成环境没就位：%v", err)
	}
	if countCall(st, "upsert:") != upBefore {
		t.Error("维度违约的向量仍被写进了库")
	}
}

// svcWithDoc 灌一篇多块文档，返回句柄与库/篇 id（连同 store 供可用性切换）。
func svcWithDoc(t *testing.T) (*Service, *fakeStore, *fakeEmbedder, string, string) {
	t.Helper()
	svc, e, st, _, kbID, docID, _ := chunkWriteDoc(t)
	return svc, st, e, kbID, docID
}

// svcEmptyBase 造一份只有一条空库行（没有任何篇）的服务，供 EnsureManualDoc 用。
func svcEmptyBase(t *testing.T) (*Service, *fakeStore, *fakeEmbedder, Meta, string) {
	t.Helper()
	e, st := newFakeEmbedder(8), newFakeStore()
	withEmbedders(t, func(Config) Embedder { return e })
	withStores(t, func(Config) (VectorStore, error) { return st, nil })
	m := newTestMeta(t)
	svc := NewService(ingestConfig(), m)
	ctx := context.Background()
	if err := svc.Meta().UpsertBase(ctx, &Base{ID: "kb-manual", WorkerID: "w1", Name: "文档库"}); err != nil {
		t.Fatal(err)
	}
	return svc, st, e, m, "kb-manual"
}

// resIngest 只跑 Ingest 并回结构（第二次扫描只看 Pruned）。
func resIngest(svc *Service, ctx context.Context, worker, name, dir string) (*IngestResult, error) {
	_, res, err := svc.Ingest(ctx, worker, name, dir)
	return res, err
}

// pointText 读回向量库里某一枚点的正文（点不存在返回空串，调用方据此判「被删/被覆盖」）。
func pointText(t *testing.T, st *fakeStore, id string) string {
	t.Helper()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.pts[id].Payload.Text
}

func pointOf(t *testing.T, st *fakeStore, id string) Point {
	t.Helper()
	st.mu.Lock()
	defer st.mu.Unlock()
	p, ok := st.pts[id]
	if !ok {
		t.Fatalf("向量库里没有点 %s", id)
	}
	return p
}

// countCall 数调用日志里以 prefix 开头的条数。
func countCall(st *fakeStore, prefix string) int {
	n := 0
	for _, c := range st.callLog() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func hasCall(st *fakeStore, exact string) bool {
	for _, c := range st.callLog() {
		if c == exact {
			return true
		}
	}
	return false
}
