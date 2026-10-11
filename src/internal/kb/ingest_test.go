package kb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// 入库流水线的判点全部对着「静默毁数据」那三条口径（见 Ingest 的注释）：
// ① 同一篇文档先删旧向量再写新的；② 台账落库排在向量之后；③ 对源目录只读。
// 外加验收 A6：同一个目录灌两次，第二次一篇都不该重灌、向量一条都不该翻倍。

// ingestConfig 给一份把切块旋钮调到「两三段就断块」的配置，让流水线在多块路径上跑。
func ingestConfig() Config {
	c := DefaultConfig()
	c.ChunkChars = 60
	c.ChunkOverlapChars = 10
	c.EmbedBatchSize = 3
	return c
}

// newIngestService 造一份「假嵌入 + 假向量库 + 真台账」的服务，返回三份替身供事后核对。
func newIngestService(t *testing.T, cfg Config) (*Service, *fakeEmbedder, *fakeStore, Meta) {
	t.Helper()
	e, st := newFakeEmbedder(8), newFakeStore()
	withEmbedders(t, func(Config) Embedder { return e })
	withStores(t, func(Config) (VectorStore, error) { return st, nil })
	m := newTestMeta(t)
	return NewService(cfg, m), e, st, m
}

func writeFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func para(tag string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		b.WriteString(tag + "第" + strings.Repeat("字", 12) + "段" + string(rune('A'+i)) + "\n\n")
	}
	return b.String()
}

func docByID(t *testing.T, m Meta, kbID, id string) *Doc {
	t.Helper()
	docs, err := m.ListDocs(context.Background(), kbID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if d.ID == id {
			return d
		}
	}
	return nil
}

func TestIngestFirstRunThenIdempotence(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 4))
	writeFile(t, dir, "notes/b.txt", para("乙", 2))
	svc, e, st, m := newIngestService(t, ingestConfig())
	ctx := context.Background()

	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("首次入库失败: %v", err)
	}
	if res.Scanned != 2 || res.Added != 2 || res.Failed != 0 || res.Pruned != 0 {
		t.Errorf("首轮账面 = 扫 %d/新 %d/败 %d/删 %d，期望 2/2/0/0", res.Scanned, res.Added, res.Failed, res.Pruned)
	}
	if res.KBID != base.ID || base.Status != BaseStatusReady || base.DocCount != 2 {
		t.Errorf("库行账面不对：kbid=%s base=%+v", res.KBID, base)
	}
	if res.Chunks == 0 || st.pointCount() != res.Chunks {
		t.Errorf("写入块数 %d 与向量库点数 %d 不符", res.Chunks, st.pointCount())
	}
	if base.SourcePath != filepath.Clean(dir) {
		t.Errorf("源路径没落成绝对清理后的 %q", base.SourcePath)
	}

	// 入库只走 EmbedPassages：走错通道编译照过、单条数值交叉验证也照绿，
	// 只有真实检索指标抓得住，所以这里按「哪个通道收到文本」来判。
	q, p := e.channels()
	if len(q) != 0 {
		t.Errorf("入库期间查询通道收到了 %d 条文本：%v", len(q), q)
	}
	if strings.Join(p, "|") == "" {
		t.Error("入库期间段落通道一条都没收到")
	}
	for _, txt := range p {
		if txt == "" {
			t.Error("嵌入了一段空文本")
		}
	}

	// 台账里两篇都是 ok，且内容哈希与文件对得上（增量判定唯一的基准）。
	for _, rel := range []string{"a.md", filepath.Join("notes", "b.txt")} {
		id := DocID(base.ID, filepath.Join(dir, rel))
		d := docByID(t, m, base.ID, id)
		if d == nil {
			t.Fatalf("台账里没有 %s 这篇", rel)
		}
		data, _ := os.ReadFile(filepath.Join(dir, rel))
		if d.Status != DocStatusOK || d.ContentHash != ContentHash(data) || d.ChunkCount == 0 {
			t.Errorf("%s 台账不对：%+v", rel, *d)
		}
		if d.SourceName != filepath.Base(rel) {
			t.Errorf("source_name = %q，期望 %q", d.SourceName, filepath.Base(rel))
		}
	}
	firstPoints := st.pointCount()
	firstTexts := strings.Join(st.texts(), "\n")
	created := base.CreatedAt

	// 第二轮（A6）：内容没变 → 一篇都不重灌，向量一条不翻倍。
	base2, res2, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("第二轮入库失败: %v", err)
	}
	if res2.Unchanged != 2 || res2.Added != 0 || res2.Updated != 0 || res2.Chunks != 0 {
		t.Errorf("第二轮账面 = 扫 %d/未变 %d/新 %d/改 %d/写块 %d，期望未变 2 且其余为 0",
			res2.Scanned, res2.Unchanged, res2.Added, res2.Updated, res2.Chunks)
	}
	if st.pointCount() != firstPoints {
		t.Errorf("重灌同一个目录后点数从 %d 变成 %d：向量翻倍了", firstPoints, st.pointCount())
	}
	if got := strings.Join(st.texts(), "\n"); got != firstTexts {
		t.Errorf("第二轮改动了指纹内容（块 id 由内容决定，变了就说明重灌走了重建而不是幂等）")
	}
	if base2.ChunkCount != res.Chunks {
		t.Errorf("第二轮的块数读数 = %d，首轮实际写入 %d：未变化的篇必须按台账里的旧块数计进来", base2.ChunkCount, res.Chunks)
	}
	if base2.CreatedAt != created {
		t.Errorf("重复入库把 created_at 从 %d 改成 %d", created, base2.CreatedAt)
	}
}

func TestIngestUpdateDeletesStaleTailBlocks(t *testing.T) {
	dir := t.TempDir()
	long := para("甲", 6)
	p := writeFile(t, dir, "a.md", long)
	svc, _, st, m := newIngestService(t, ingestConfig())
	ctx := context.Background()

	base, res, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	docID := DocID(base.ID, p)
	before := st.pointCount()
	if before < 2 {
		t.Fatalf("夹具没铺出多块：向量库只有 %d 个点", before)
	}
	if res.Added != 1 || res.Chunks != before {
		t.Errorf("首轮账面 = 新 %d/写块 %d，期望 1/%d", res.Added, res.Chunks, before)
	}

	// 同一篇改成很短的内容：块数变少。若只 upsert 不先删，尾部那几块会留在库里继续被召回。
	writeFile(t, dir, "a.md", "很短了。\n\n就一句。\n")
	_, res2, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Updated != 1 || res2.Added != 0 {
		t.Errorf("改动后账面 = 新 %d/改 %d，期望 Updated 1", res2.Added, res2.Updated)
	}
	after := st.pointCount()
	if after >= before {
		t.Errorf("重灌后点数 %d 没少于原来的 %d：旧尾部块还留着", after, before)
	}
	d := docByID(t, m, base.ID, docID)
	if d == nil || d.Status != DocStatusOK || d.ChunkCount != after {
		t.Errorf("台账块数 %v 与向量库 %d 不符", d, after)
	}
	if strings.Contains(strings.Join(st.texts(), "|"), "甲第") {
		t.Error("已删除的旧内容仍在向量库里，还能被召回")
	}

	// 顺序：这篇的 delete 必须排在它自己的 upsert 之前（口径 1）。
	log := st.callLog()
	del, up := -1, -1
	for i, c := range log {
		if c == "delete:"+docID {
			del = i
		}
		if strings.HasPrefix(c, "upsert:") && i > del && del >= 0 {
			up = i
		}
	}
	if del < 0 || up < 0 {
		t.Fatalf("调用序列里没同时看到这篇的删除与写入：%v", log)
	}
}

// TestIngestEmbedFailureKeepsLedgerHonest 判口径 2（台账排在向量之后）与其后果：
// 嵌入失败时旧向量必须保留（本轮没成功重灌，上一轮的内容仍然召得回），
// 且台账里的哈希不许前进到新内容——否则下轮增量按哈希判「无需重灌」，这篇就永久性地空了。
func TestIngestEmbedFailureKeepsLedgerHonest(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "a.md", para("甲", 4))
	svc, e, st, m := newIngestService(t, ingestConfig())
	ctx := context.Background()

	base, _, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	docID := DocID(base.ID, p)
	kept := strings.Join(st.texts(), "|")

	e.failPass = errBoom
	writeFile(t, dir, "a.md", para("乙", 5))
	_, res, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatalf("单篇失败不该让整个调用失败: %v", err)
	}
	if res.Failed != 1 || res.Added != 0 || res.Updated != 0 {
		t.Errorf("失败轮账面 = 败 %d/新 %d/改 %d", res.Failed, res.Added, res.Updated)
	}
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "a.md") ||
		!strings.Contains(res.Errors[0], "onnx") {
		t.Errorf("逐篇失败原因不对：%v", res.Errors)
	}
	if got := strings.Join(st.texts(), "|"); got != kept {
		t.Error("嵌入失败却动了指纹内容：旧向量被删掉了，这篇在库里凭空消失")
	}
	d := docByID(t, m, base.ID, docID)
	if d == nil {
		t.Fatal("失败的那篇没进台账")
	}
	if d.Status != DocStatusError || !strings.Contains(d.LastError, "onnx") {
		t.Errorf("失败态没落住：%+v", *d)
	}
	if d.ContentHash == ContentHash(mustRead(t, p)) {
		t.Error("台账把哈希推进到了新内容：下一轮增量会判「无需重灌」，这篇永久性地空了")
	}
	b, _ := m.GetBase(ctx, base.ID)
	if b.Status != BaseStatusError || !strings.Contains(b.LastError, "onnx") {
		t.Errorf("整库状态没跟着失败走：%+v", *b)
	}

	// 恢复后必须真的重灌成功（上一轮没落住新哈希，才会走到这一步）。
	e.failPass = nil
	_, res3, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res3.Updated != 1 || res3.Unchanged != 0 {
		t.Errorf("恢复轮账面 = 改 %d/未变 %d，期望重灌这一篇", res3.Updated, res3.Unchanged)
	}
	if d := docByID(t, m, base.ID, docID); d.Status != DocStatusOK || d.LastError != "" {
		t.Errorf("重灌成功后失败态没清：%+v", *d)
	}
}

// TestIngestUpsertFailureLeavesNoLedgerClaim 判口径 2 的另一半：向量写入失败时台账必须
// 停在失败态。反过来说，如果 PutDoc 排在 Upsert 之前，台账就会声称这篇已入库而向量库里
// 什么都没有——下轮增量按哈希判「无需重灌」，这篇永久性地空了。
// 嵌入失败测的是「还没写到向量库」，这一格测的是「写向量库这一步本身崩了」。
func TestIngestUpsertFailureLeavesNoLedgerClaim(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "a.md", para("甲", 3))
	svc, _, st, m := newIngestService(t, ingestConfig())
	ctx := context.Background()

	st.upsertErr = errBoom
	base, res, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatalf("单篇失败不该让整个调用失败: %v", err)
	}
	if res.Failed != 1 || res.Added != 0 || res.Chunks != 0 {
		t.Errorf("账面 = 败 %d/新 %d/写块 %d，期望 1/0/0", res.Failed, res.Added, res.Chunks)
	}
	d := docByID(t, m, base.ID, DocID(base.ID, p))
	if d == nil {
		t.Fatal("失败的那篇没进台账（失败态也要看得见）")
	}
	if d.Status != DocStatusError || d.ChunkCount != 0 {
		t.Errorf("台账声称了没写入的内容：%+v", *d)
	}
	if d.ContentHash != "" {
		t.Error("哈希推进到了新内容：下一轮增量会判「无需重灌」，这篇永久性地空了")
	}
	if st.pointCount() != 0 {
		t.Errorf("向量库里却有 %d 个点", st.pointCount())
	}

	// 恢复后同一篇必须真的重灌成功（上一轮什么都没落住，才走到这一步）。
	st.upsertErr = nil
	_, res2, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	// 台账行上一轮就建了（失败态），所以这一轮记「改」而不是「新」——两个计数都得对上出处。
	if res2.Updated != 1 || res2.Added != 0 || res2.Chunks == 0 || st.pointCount() != res2.Chunks {
		t.Errorf("恢复轮账面 = 新 %d/改 %d/写块 %d/点数 %d", res2.Added, res2.Updated, res2.Chunks, st.pointCount())
	}
	if d := docByID(t, m, base.ID, DocID(base.ID, p)); d.Status != DocStatusOK || d.LastError != "" {
		t.Errorf("重灌成功后失败态没清：%+v", *d)
	}
}

// TestIngestErrorListIsCapped 判那条「最多 8 条」的账面：一库几百篇，全失败时把每条原因
// 都塞进库行的 last_error，那一列会变成谁也读不完的长串，而节点输出抄的就是这一列。
// 计数（Failed）必须记全，只有逐篇原因列表截断。
func TestIngestErrorListIsCapped(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 12; i++ {
		writeFile(t, dir, "f"+strconv.Itoa(i)+".md", para("甲", 2))
	}
	svc, e, _, _ := newIngestService(t, ingestConfig())
	e.failPass = errBoom

	base, res, err := svc.Ingest(context.Background(), "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 12 {
		t.Errorf("失败计数 = %d，期望 12（截断只截原因，不截账）", res.Failed)
	}
	if len(res.Errors) != 8 {
		t.Errorf("逐篇原因 %d 条，期望截到 8：%v", len(res.Errors), res.Errors)
	}
	if base.DocCount != 12 || base.ChunkCount != 0 {
		t.Errorf("全失败时库行账面 = doc %d/chunk %d，期望 12/0", base.DocCount, base.ChunkCount)
	}
	if b, _ := svc.Meta().GetBase(context.Background(), base.ID); b.Status != BaseStatusError ||
		strings.Count(b.LastError, "；") != 7 {
		t.Errorf("库行没带上截断后的原因：%+v", b)
	}
}

func TestIngestSkipsOversizeEmptyAndUnlisted(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "big.md", strings.Repeat("超", 200))
	writeFile(t, dir, "empty.md", "   \n\n\t\n")
	writeFile(t, dir, "good.md", para("甲", 2))
	writeFile(t, dir, "tool.exe", "binary")

	cfg := ingestConfig()
	// 上限卡在 good.md（两段，约 90 字节）与 big.md（600 字节）之间：
	// 只有一篇真被大小闸挡掉，res.Skipped 才是「某个出口走到了」的计数。
	cfg.MaxFileBytes = 200
	svc, _, st, m := newIngestService(t, cfg)
	ctx := context.Background()

	base, res, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	// 三个计数必须各被某个出口真的走到：这里不记「跳过了多少文件」的话，
	// 用户看见 0 条召回只会以为是切块或检索坏了。
	if res.Scanned != 2 || res.Added != 1 || res.Skipped != 2 || res.Failed != 0 {
		t.Errorf("账面 = 扫 %d/新 %d/跳 %d/败 %d，期望 2/1/2/0（超上限与空正文都记跳）",
			res.Scanned, res.Added, res.Skipped, res.Failed)
	}
	if st.pointCount() != res.Chunks || res.Chunks == 0 {
		t.Errorf("写入块数 %d 与点数 %d 不符", res.Chunks, st.pointCount())
	}
	docs, _ := m.ListDocs(ctx, base.ID)
	if len(docs) != 2 {
		t.Fatalf("台账里 %d 篇，期望 2（good.md + empty.md，超上限的那篇压根没扫到）", len(docs))
	}
	var emptySeen *Doc
	for _, d := range docs {
		if strings.Contains(d.SourcePath, "empty.md") {
			emptySeen = d
		}
	}
	if emptySeen == nil || emptySeen.Status != DocStatusSkipped {
		t.Errorf("空正文那篇的状态 = %+v，期望 skipped", emptySeen)
	}
	if base.Status != BaseStatusReady || base.DocCount != 2 {
		t.Errorf("跳过不是失败：整库状态 = %q，期望 %q", base.Status, BaseStatusReady)
	}
	// 空正文第二轮仍然判 skipped（状态不是 ok，增量不会把它当成已入库）。
	_, res2, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Unchanged != 1 || res2.Skipped != 2 {
		t.Errorf("第二轮账面 = 未变 %d/跳 %d，期望 1/2", res2.Unchanged, res2.Skipped)
	}
}

func TestIngestPrunesVanishedFilesAndStaysReadOnly(t *testing.T) {
	dir := t.TempDir()
	keep := writeFile(t, dir, "keep.md", para("甲", 2))
	gone := writeFile(t, dir, "gone.md", para("乙", 2))
	svc, _, st, m := newIngestService(t, ingestConfig())
	ctx := context.Background()

	base, _, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	_, res, err := svc.Ingest(ctx, "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Pruned != 1 || res.Scanned != 1 {
		t.Errorf("账面 = 扫 %d/删 %d，期望 1/1", res.Scanned, res.Pruned)
	}
	if d := docByID(t, m, base.ID, DocID(base.ID, gone)); d != nil {
		t.Error("磁盘上没了的那篇台账行还在")
	}
	if strings.Contains(strings.Join(st.texts(), "|"), "乙第") {
		t.Error("磁盘上没了的那篇向量还召得回（那是已经不存在的内容）")
	}
	b, _ := m.GetBase(ctx, base.ID)
	if b.DocCount != 1 || b.ChunkCount != st.pointCount() {
		t.Errorf("剪枝后库行计数没跟上：doc=%d chunk=%d 库里 %d", b.DocCount, b.ChunkCount, st.pointCount())
	}
	// 对源目录只读：留下的那篇一个字节都没动，消失的那篇也没被「恢复」出来。
	if got := string(mustRead(t, keep)); !strings.HasPrefix(got, "甲第") {
		t.Errorf("入库过程改了源文件内容：%q", got[:min(20, len(got))])
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("被删的源文件回来了（%v）：入库对源目录只读，既不该写也不该造", err)
	}
}

// TestIngestExtWhitelistIsNormalizedEndToEnd 从整条链路判扩展名形状：
// 白名单里少一个点（配成 "md"）的症状是整目录扫到 0 篇、账面全绿、召回恒空——
// 只有真按白名单扫一次才抓得住。
func TestIngestExtWhitelistIsNormalizedEndToEnd(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 2))
	writeFile(t, dir, "b.txt", para("乙", 1))
	writeFile(t, dir, "c.log", "跳过我")
	writeFile(t, dir, "node_modules/dep.md", "依赖里的不该进知识库")
	writeFile(t, dir, ".git/object.md", "版本库对象不该进知识库")

	cfg := ingestConfig()
	cfg.IncludeExts = []string{"md", ".TXT", " .exe"}
	svc, _, _, _ := newIngestService(t, cfg)
	base, res, err := svc.Ingest(context.Background(), "w1", "库", dir)
	if err != nil {
		t.Fatal(err)
	}
	// tool 用的 .exe 也在清单里（无点 + 大写写法），但 .log 不在：它必须被挡在白名单外。
	if res.Scanned != 2 || res.Added != 2 {
		t.Errorf("账面 = 扫 %d/新 %d，期望只收 a.md 与 b.txt（点前缀与大小写都该认，node_modules/.git 整目录跳过，c.log 不在白名单）",
			res.Scanned, res.Added)
	}
	docs, _ := svc.Meta().ListDocs(context.Background(), base.ID)
	for _, d := range docs {
		if strings.Contains(d.SourcePath, "node_modules") || strings.Contains(d.SourcePath, ".git") {
			t.Errorf("跳过的目录里那篇还是进了台账：%s", d.SourcePath)
		}
	}
}

func TestIngestRefusesBadSourceAndUnreadyChain(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 1))
	ctx := context.Background()
	e, st := newFakeEmbedder(8), newFakeStore()
	withEmbedders(t, func(Config) Embedder { return e })
	withStores(t, func(Config) (VectorStore, error) { return st, nil })
	m := newTestMeta(t)
	svc := NewService(ingestConfig(), m)

	if _, _, err := svc.Ingest(ctx, "w1", "库", filepath.Join(dir, "没这个目录")); err == nil ||
		!strings.Contains(err.Error(), "读不到") {
		t.Errorf("目录不存在时 = %v，期望点名「读不到」", err)
	}
	if _, _, err := svc.Ingest(ctx, "w1", "库", filepath.Join(dir, "a.md")); err == nil ||
		!strings.Contains(err.Error(), "不是目录") {
		t.Errorf("指到文件时 = %v", err)
	}
	if _, _, err := svc.Ingest(ctx, "w1", "库", "   "); err == nil ||
		!strings.Contains(err.Error(), "未填写") {
		t.Errorf("空路径时 = %v", err)
	}

	// 建集合失败（Qdrant 没起）必须排在写库行之前：否则台账里留下一行 status=empty 的库，
	// 用户以为「建好了、只是还没灌」。
	st.ensureErr = Unavailable("本机没起 Qdrant")
	if _, _, err := svc.Ingest(ctx, "w1", "库", dir); !IsUnavailable(err) {
		t.Errorf("建集合失败时 = %v，期望「环境未就位」", err)
	}
	if bases, _ := m.ListBases(ctx, "w1"); len(bases) != 0 {
		t.Errorf("链路还没通就写了 %d 行库台账", len(bases))
	}
	st.ensureErr = nil

	// 台账缺失时整条链路在 Ready 就拦住，不碰实现类。
	if _, _, err := NewService(ingestConfig(), nil).Ingest(ctx, "w1", "库", dir); err == nil ||
		!strings.Contains(err.Error(), "台账未装配") {
		t.Errorf("台账缺失时 = %v", err)
	}
}

func TestIngestSameNameDifferentWorkerAreSeparateBases(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 2))
	svc, _, st, m := newIngestService(t, ingestConfig())
	ctx := context.Background()

	b1, _, err := svc.Ingest(ctx, "w1", "共享库名", dir)
	if err != nil {
		t.Fatal(err)
	}
	b2, _, err := svc.Ingest(ctx, "w2", "共享库名", dir)
	if err != nil {
		t.Fatal(err)
	}
	if b1.ID == b2.ID {
		t.Fatal("两个 worker 的同名库撞成了同一个 id：彼此的文档与向量会互相顶掉")
	}
	n1, _ := st.Count(ctx, b1.ID)
	n2, _ := st.Count(ctx, b2.ID)
	if n1 == 0 || n1+n2 != st.pointCount() {
		t.Errorf("同名库没有各占一份向量：kb1 %d 块、kb2 %d 块、库里共 %d 点", n1, n2, st.pointCount())
	}
	// 库被挪到另一个目录是合法操作：台账跟着走，旧目录那批文档整体剪枝。
	dir2 := t.TempDir()
	writeFile(t, dir2, "only.md", para("丙", 1))
	_, res, err := svc.Ingest(ctx, "w1", "共享库名", dir2)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Pruned != 1 {
		t.Errorf("换目录后账面 = 新 %d/删 %d，期望 1/1（旧目录那篇必须被剪掉）", res.Added, res.Pruned)
	}
	if got, _ := m.GetBase(ctx, b1.ID); got.SourcePath != filepath.Clean(dir2) {
		t.Errorf("库行源路径没跟着改成新目录：%q", got.SourcePath)
	}
}

// errBoom 模拟模型侧的真实故障（OOM / ONNX 崩），它与「环境未就位」必须是两类错误：
// 前者是 bug、要报出来让人查，后者要在输出里教用户怎么装。
var errBoom = errors.New("onnx run 崩了：out of memory")

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
