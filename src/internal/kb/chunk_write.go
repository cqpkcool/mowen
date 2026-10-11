package kb

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// 块级写侧：面板「文档块」那一格的增 / 改 / 删（含全选批量删）落在这里。
//
// 为什么单独成文件、且必须住在 package kb：块正文的唯一账本是 Qdrant 的 payload（见 meta.go 顶部），
// 而每篇的 chunk_count 与整库的 doc_count/chunk_count 由 refreshBaseCounts（本包私有）现推。
// 写一块 = 改一份向量库点 + 跟着刷两次计数，这两件事都够不着 refreshBaseCounts，
// 放到 handler 那一头就得把它导出、于是「谁在改计数」变成两处货币（面板刷一遍、扫描刷一遍）。
//
// 一条贯穿的口径：**块序号（chunk_idx）是这一篇内稳定的位置键**，编辑与删块都按它定位、
// 绝不重排。所以编辑第 N 块还是第 N 块（确定性 PointID 不变、不牵连邻居），删中间一块也不会把
// 后面的块挪位——挪位会让「刚被别处召回引用的那块」换了 id，而面板上「第 1 块 / 第 2 块」的标号
// 也就失去了意义（这一族最恨的：账面与向量库对不上，且只有人眼看得出来）。

// ChunkReceipt 一次块写操作（新增 / 编辑）之后，面板要用来高亮与就地刷新那一格的最小读数。
// 删完不需要它（删完面板重读整篇列表即可）。
type ChunkReceipt struct {
	DocID     string
	ChunkIdx  int
	PointID   string
	Text      string
	Tags      []string
	UpdatedAt int64
}

// EnsureManualDoc 按库内一个「文档标题」取得或新建一条 manual 台账行，返回那一行。
//
// manual＝磁盘上没有源文件、纯面板建出来的一篇（Doc.Manual 唯一的读者是 prune，见 ingest.go）。
// 这一条是 Manual 那一列的**唯一生产者**：没有它，manual 标记只是 schema 里一列没人写的死字段。
// id 用 DocID(kbID, "manual://"+title)：绝对路径永远不以 "manual://" 开头（Windows 是盘符、
// POSIX 是斜杠），所以这个合成 key 与任何扫描进来的真实文件路径结构上不可能撞车。
// 已存在（同名）则原样返回、把 Manual 补齐后回写，不重置它的块数与创建时间（UpsertBase 之外，
// PutDoc 是 ON CONFLICT 更新，块数留给调用方按向量库现值刷）。
func (s *Service) EnsureManualDoc(ctx context.Context, kbID, title, serverURLOverride string) (*Doc, error) {
	svc := s.At(serverURLOverride)
	if strings.TrimSpace(kbID) == "" {
		return nil, fmt.Errorf("新增文档要先选定一个知识库（kbId 为空）")
	}
	t := strings.TrimSpace(title)
	if t == "" {
		return nil, fmt.Errorf("新增文档要填写标题（留空就把一整篇挂在没有名字的行上）")
	}
	if svc.Meta() == nil {
		return nil, Unavailable("知识库台账未装配（数据库连接缺失），无法新增文档")
	}
	base, err := svc.Meta().GetBase(ctx, kbID)
	if err != nil {
		return nil, err
	}
	if base == nil {
		return nil, Unavailable("知识库里没有这条账（kbId=%s 不在台账中），无法新增文档", kbID)
	}
	docID := DocID(kbID, manualSourceKey(t))
	if old, err := svc.getDocInBase(ctx, kbID, docID); err != nil {
		return nil, err
	} else if old != nil {
		// 同名已存在（多半是上一次新增没写完、或用户又用同名建）：补齐 manual 旗后原样返回。
		// 不覆盖它的块数/哈希/正文——那些是各块自己的账，由增删改块那几条维护。
		if !old.Manual {
			old.Manual = true
			if err := svc.Meta().PutDoc(ctx, old); err != nil {
				return nil, err
			}
		}
		return old, nil
	}
	now := mtimeNow()
	d := &Doc{ID: docID, KBID: kbID, SourcePath: manualSourceKey(t), SourceName: t,
		Status: DocStatusOK, Manual: true, IngestedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := svc.Meta().PutDoc(ctx, d); err != nil {
		return nil, err
	}
	return d, nil
}

// AppendChunk 往一篇已有文档（扫描来的或 manual 的都行）尾部追加一块，返回那一份回执。
//
// 序号取「现有块的最大值 + 1」（空篇从 0 起）而不是 len(blocks)：删过中间一块后 len 会小于最大序号+1，
// 用 len 就会把新块落到一个已存在的 chunk_idx 上、覆盖掉那块（PointID 撞车即覆盖，且不报错）。
// 单块走 EmbedPassages（与整篇入库同一通道，见 service.go 查询/段落分通道那条），
// 建点 → Upsert 一枚 → 按向量库现值刷这篇的 chunk_count → PutDoc → 刷整库计数。
// 只 Upsert 这一枚、不碰其余块：追加不该重嵌整篇。
func (s *Service) AppendChunk(ctx context.Context, kbID, docID, text string, tags []string, serverURLOverride string) (*ChunkReceipt, error) {
	svc := s.At(serverURLOverride)
	if err := svc.checkChunkWrite(kbID, docID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("新增文档块要有正文（空白正文灌进去只是一块召不回的空气）")
	}
	doc, err := svc.mustDocInBase(ctx, kbID, docID)
	if err != nil {
		return nil, err
	}
	pts, err := svc.Store().ListByDoc(ctx, kbID, docID)
	if err != nil {
		return nil, err
	}
	nextIdx := 0
	total := 0
	for _, p := range pts {
		if p.Payload.ChunkIdx >= nextIdx {
			nextIdx = p.Payload.ChunkIdx + 1
		}
		total += utf8.RuneCountInString(p.Payload.Text)
	}
	total += utf8.RuneCountInString(text)
	vec, err := svc.embedOnePassage(ctx, text)
	if err != nil {
		return nil, err
	}
	now := mtimeNow()
	id := PointID(kbID, docID, nextIdx)
	p := Point{ID: id, Vector: vec, Payload: Payload{KBID: kbID, DocID: docID,
		SourcePath: doc.SourcePath, SourceName: doc.SourceName, ChunkIdx: nextIdx,
		Text: text, UpdatedAt: now, Tags: cleanTags(tags)}}
	if err := svc.Store().Upsert(ctx, []Point{p}); err != nil {
		return nil, err
	}
	doc.ChunkCount = len(pts) + 1
	doc.Bytes = int64(total)
	doc.IngestedAt = now
	if err := svc.Meta().PutDoc(ctx, doc); err != nil {
		return nil, err
	}
	_ = svc.refreshBaseCounts(ctx, kbID)
	return &ChunkReceipt{DocID: docID, ChunkIdx: nextIdx, PointID: id, Text: text,
		Tags: p.Payload.Tags, UpdatedAt: now}, nil
}

// UpdateChunk 按块序号就地编辑一块：正文变了就重嵌（仍落回同一枚确定性 PointID，不换号、不牵连邻居），
// 正文没变只换标签就走 SetPointPayload（不动向量）。返回 reembedded 供面板把那句提示说准
// （界面「正文改了＝重新生成向量 / 只改标签＝不会重新生成向量」两分支的唯一事实来源）。
//
// 只 Upsert 这一枚：编辑第 N 块绝不能把整篇重嵌——那会把用户没碰过的那些块的向量也换一遍，
// 而一次整篇重嵌在真机上要等几十秒。
func (s *Service) UpdateChunk(ctx context.Context, kbID, docID string, chunkIdx int,
	text string, tags []string, serverURLOverride string) (*ChunkReceipt, bool, error) {
	svc := s.At(serverURLOverride)
	if err := svc.checkChunkWrite(kbID, docID); err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, false, fmt.Errorf("编辑文档块要有正文（把一块改成空白等于删了它却还留着台账计数）")
	}
	doc, err := svc.mustDocInBase(ctx, kbID, docID)
	if err != nil {
		return nil, false, err
	}
	pts, err := svc.Store().ListByDoc(ctx, kbID, docID)
	if err != nil {
		return nil, false, err
	}
	var prev *Point
	for i := range pts {
		if pts[i].Payload.ChunkIdx == chunkIdx {
			prev = &pts[i]
			break
		}
	}
	if prev == nil {
		return nil, false, Unavailable("这篇文档里没有第 %d 块（多半是它刚被删除，请刷新后重试）", chunkIdx)
	}
	id := PointID(kbID, docID, chunkIdx)
	now := mtimeNow()
	// Media 从上一版带上而不是在这里判：编辑块的正文走的是**文本**通道（embedOnePassage），
	// 一块媒体被手改成文字之后，它的向量确实是文本的了，但那一列记录的「这份内容原本是什么」
	// 是检索侧说清命中的依据，不该由一次编辑悄悄抹掉；反过来由这里重新判一次，
	// 就会出现「把图那块改成文字后仍显示 [图片]」这种账面与向量对不上。
	next := Payload{KBID: kbID, DocID: docID, SourcePath: doc.SourcePath, SourceName: doc.SourceName,
		ChunkIdx: chunkIdx, Text: text, UpdatedAt: now, Tags: cleanTags(tags),
		Media: prev.Payload.Media}
	// 正文逐字相同＝只是贴了标签：走 set-payload、不重嵌。这是界面上那句「只改标签不会重新生成向量」的落点。
	// 媒体块也允许走这一档：标签是人的标注，与向量无关，给一张图贴标签不该被拦。
	if prev.Payload.Text == text {
		if err := svc.Store().SetPointPayload(ctx, kbID, id, next); err != nil {
			return nil, false, err
		}
		_ = svc.refreshBaseCounts(ctx, kbID)
		return &ChunkReceipt{DocID: docID, ChunkIdx: chunkIdx, PointID: id, Text: text,
			Tags: next.Tags, UpdatedAt: now}, false, nil
	}
	// 走到这里＝正文变了、要重嵌。媒体块在这里必须拦下：
	// 它的向量来自图像/波形，而重嵌走的是**文本**通道，改完得到的是一条「按那句标签文案算出来的」
	// 向量——与那份媒体再无关系。不拦的症状不是报错，是「这张图从此搜不到了，而界面显示编辑成功」。
	if prev.Payload.Media != "" {
		return nil, false, fmt.Errorf("第 %d 块是媒体（%s），它的向量由图像/波形算出，不是这段正文；"+
			"当文本编辑会重嵌出一条与那份媒体无关的向量。"+
			"要改描述就重新入库那份文件，只贴标签则原样保存即可", chunkIdx, prev.Payload.Media)
	}
	vec, err := svc.embedOnePassage(ctx, text)
	if err != nil {
		return nil, false, err
	}
	if err := svc.Store().Upsert(ctx, []Point{{ID: id, Vector: vec, Payload: next}}); err != nil {
		return nil, false, err
	}
	// 正文换了就重算这篇的字数账面（bytes）——它是面板上「N 字」的整篇汇总，与逐块 chars 同源。
	total := 0
	for i := range pts {
		if pts[i].Payload.ChunkIdx == chunkIdx {
			total += utf8.RuneCountInString(text)
		} else {
			total += utf8.RuneCountInString(pts[i].Payload.Text)
		}
	}
	doc.Bytes = int64(total)
	doc.IngestedAt = now
	if err := svc.Meta().PutDoc(ctx, doc); err != nil {
		return nil, false, err
	}
	_ = svc.refreshBaseCounts(ctx, kbID)
	return &ChunkReceipt{DocID: docID, ChunkIdx: chunkIdx, PointID: id, Text: text,
		Tags: next.Tags, UpdatedAt: now}, true, nil
}

// DeleteChunks 删掉一篇里点名的若干块（面板逐块删除与「删除所选」批量删共用这一条）。
//
// 按 PointID(kbID,docID,idx) 现推 id 走 DeletePoints（不是 DeleteByDoc：那会把整篇带走）。
// 删完按向量库现值重数这篇还剩几块、刷 bytes，再 PutDoc + 刷整库计数。
// 空 idxs 在入口就拒（那是「什么都没删」却报成功的假绿形状，与实现类那条同条款）；
// idxs 里含负数一并拒（块序号非负，出现负值就是接线掉了）。
func (s *Service) DeleteChunks(ctx context.Context, kbID, docID string, idxs []int, serverURLOverride string) (int, error) {
	svc := s.At(serverURLOverride)
	if err := svc.checkChunkWrite(kbID, docID); err != nil {
		return 0, err
	}
	if len(idxs) == 0 {
		return 0, fmt.Errorf("删除文档块至少要点名一块（空清单不该报成「删了 0 块的成功」）")
	}
	seen := make(map[int]bool, len(idxs))
	ids := make([]string, 0, len(idxs))
	for _, idx := range idxs {
		if idx < 0 {
			return 0, fmt.Errorf("删除文档块收到非法序号 %d（块序号从 0 起，负值说明接线掉了）", idx)
		}
		if seen[idx] {
			continue
		}
		seen[idx] = true
		ids = append(ids, PointID(kbID, docID, idx))
	}
	doc, err := svc.mustDocInBase(ctx, kbID, docID)
	if err != nil {
		return 0, err
	}
	if _, err := svc.Store().DeletePoints(ctx, kbID, ids); err != nil {
		return 0, err
	}
	pts, err := svc.Store().ListByDoc(ctx, kbID, docID)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, p := range pts {
		total += utf8.RuneCountInString(p.Payload.Text)
	}
	doc.ChunkCount = len(pts)
	doc.Bytes = int64(total)
	if err := svc.Meta().PutDoc(ctx, doc); err != nil {
		return 0, err
	}
	_ = svc.refreshBaseCounts(ctx, kbID)
	return len(ids), nil
}

// checkChunkWrite 块级写侧共用的三道前置闸：参数非空、台账已装配、向量库此刻可用。
// 三处任一缺失都归「环境未就位」那一档（Unavailable → handler 报 400），而不是 500——
// 与 DeleteDoc 同一口径：用户看得见该做的是「去起 Qdrant」，不是「等我们修 bug」。
func (s *Service) checkChunkWrite(kbID, docID string) error {
	if strings.TrimSpace(kbID) == "" || strings.TrimSpace(docID) == "" {
		return fmt.Errorf("块级写入被拒：kbId 与 docId 都不能为空")
	}
	if s.Meta() == nil {
		return Unavailable("知识库台账未装配（数据库连接缺失），无法写入文档块")
	}
	if ok, why := s.Store().Available(); !ok {
		return Unavailable("%s", why)
	}
	return nil
}

// embedOnePassage 嵌入单块正文，并验实现类没违约（条数≠1 或维度≠Dim 一律报死，
// 不拿半条向量去写点——与 writeDoc / Search 的数值形状校验同一条款）。
func (s *Service) embedOnePassage(ctx context.Context, text string) ([]float32, error) {
	e := s.Embedder()
	if ok, why := e.Available(); !ok {
		return nil, Unavailable("%s", why)
	}
	vecs, err := e.EmbedPassages([]string{text})
	if err != nil {
		return nil, err
	}
	if len(vecs) != 1 || len(vecs[0]) != e.Dim() {
		return nil, fmt.Errorf("嵌入引擎 %s 单块返回形状不对：期望 1×%d，实得 %d×%d",
			e.Name(), e.Dim(), len(vecs), dimOfFirst(vecs))
	}
	return vecs[0], nil
}

// getDocInBase 在一篇库内按 docID 找台账行，找不到返回 (nil,nil)（ListDocs 已按 kb_id 过滤，
// 所以命中必属于这个库——跨库的同 id 天然读不到）。
func (s *Service) getDocInBase(ctx context.Context, kbID, docID string) (*Doc, error) {
	docs, err := s.Meta().ListDocs(ctx, kbID)
	if err != nil {
		return nil, err
	}
	for _, d := range docs {
		if d.ID == docID {
			return d, nil
		}
	}
	return nil, nil
}

// mustDocInBase 取这篇的台账行，取不到就报「这篇不在库里」——写侧必须落在一条真实台账上，
// 否则会写出一批没有台账指向的孤儿向量块（召回得到、对不出出处，正是增量链在消灭的形态）。
func (s *Service) mustDocInBase(ctx context.Context, kbID, docID string) (*Doc, error) {
	d, err := s.getDocInBase(ctx, kbID, docID)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, Unavailable("台账里没有这篇文档（docId=%s 不在 kbId=%s 名下），无法写入它的块", docID, kbID)
	}
	return d, nil
}

// cleanTags 把面板递来的一组标签收成去空白、去重、保序的一份；全空则返回 nil（落库写成 null，
// 读回也是 nil——与扫描来的正常篇一致，不留一个空字符串标签当假读数）。
func cleanTags(in []string) []string {
	var out []string
	seen := make(map[string]bool, len(in))
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// manualSourceKey manual 篇的合成 source_path 前缀；绝对路径永不以它开头（见 EnsureManualDoc）。
func manualSourceKey(title string) string {
	return "manual://" + strings.TrimSpace(title)
}
