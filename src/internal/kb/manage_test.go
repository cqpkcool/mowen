package kb

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// 管理面板那三格（导入 / 文档块 / 检索测试）用到的服务面判点。
// 承重的一条是「滑块不是假旋钮」：面板上改了的切块参数必须真的走到入库那一次 ChunkText 调用，
// 且预览显示的块数与向量库里落下的点数必须是同一个数——两处各算一遍就是「面板说 1 块、召回来 2 块」。

// chunkProbeText 一段「按 60 字会断块、按 120 字不会断」的正文，用来量两枚滑块的方向。
// 取四段 × 15 字：unitMax=60-10=50 时装三段、装不下第四段 ⇒ 2 块；unitMax=120 时全装下 ⇒ 1 块。
func chunkProbeText() string { return para("甲", 4) }

func TestWithChunkingDerivesOnlyTheChunkKnobs(t *testing.T) {
	var nilSvc *Service
	if got := nilSvc.WithChunking(9, 9); got != nil {
		t.Errorf("未装配句柄派生出了 %v，期望 nil（调用方沿用原有 nil 守卫）", got)
	}
	s := NewService(ingestConfig(), nil)

	// 两枚都留「不改」的哨兵 ⇒ 返回接收者本身，不多造一份句柄（与 At 同一条形状）。
	if got := s.WithChunking(0, -1); got != s {
		t.Error("两枚参数都没改却派生了第二份句柄")
	}
	if got := s.WithChunking(60, 10); got != s {
		t.Error("参数与现值逐项相同却派生了第二份句柄")
	}

	// 重叠 0 是合法值「不留重叠」，所以哨兵是负数：0 必须被当成一次真改动。
	d := s.WithChunking(200, 0)
	if d == s {
		t.Fatal("overlapChars=0 被当成哨兵吞掉了——面板把滑块拉到最左就是不重叠")
	}
	if d.cfg.ChunkChars != 200 || d.cfg.ChunkOverlapChars != 0 {
		t.Errorf("派生句柄的切块参数 = %d/%d，期望 200/0", d.cfg.ChunkChars, d.cfg.ChunkOverlapChars)
	}
	want := s.cfg
	want.ChunkChars, want.ChunkOverlapChars = 200, 0
	if !reflect.DeepEqual(d.cfg, want) {
		t.Errorf("派生句柄除了两枚切块参数还改了别的配置：\n got %+v\nwant %+v", d.cfg, want)
	}
	// 台账、嵌入引擎、连接池、本机进程管理器都必须跟着原句柄走（174MB 权重不重加载）。
	if d.meta != s.meta {
		t.Error("派生句柄换掉了台账")
	}
	if d.m != s.m {
		t.Error("派生句柄另起了一份构造记忆（memo）")
	}

	// 只改一枚时另一枚沿用现值，不能被哨兵以外的默认值顶掉。
	only := s.WithChunking(0, 5)
	if only.cfg.ChunkChars != 60 || only.cfg.ChunkOverlapChars != 5 {
		t.Errorf("只改重叠时的参数 = %d/%d，期望 60/5（另一枚该沿用现值）",
			only.cfg.ChunkChars, only.cfg.ChunkOverlapChars)
	}
}

func TestWithChunkingReachesIngestAndMatchesPreview(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())
	data, err := os.ReadFile(filepath.Join(dir, "a.md"))
	if err != nil {
		t.Fatal(err)
	}

	// 本轮配置（60/10）先量一次基准块数。
	svcA, _, stA, _ := newIngestService(t, ingestConfig())
	baseA, resA, err := svcA.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("基准入库失败: %v", err)
	}
	if resA.Chunks < 2 || stA.pointCount() != resA.Chunks {
		t.Fatalf("基准账面不对：块 %d / 点 %d", resA.Chunks, stA.pointCount())
	}
	if got := len(svcA.PreviewChunks(string(data), 0, -1)); got != resA.Chunks {
		t.Errorf("留空参数的预览 = %d 块，入库实得 %d 块——预览必须回落到句柄配置", got, resA.Chunks)
	}

	// 把滑块往「块更大、不留重叠」那一头推，同一份正文必须真的切成更少的块。
	svcB, _, stB, mB := newIngestService(t, ingestConfig())
	svcC := svcB.WithChunking(120, 0)
	baseC, resC, err := svcC.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("带切块覆盖的入库失败: %v", err)
	}
	if baseC.ID != baseA.ID {
		t.Errorf("覆盖切块参数却换了一条台账（%s vs %s）——只该换怎么切，不该换是哪个库", baseC.ID, baseA.ID)
	}
	if resC.Chunks >= resA.Chunks {
		t.Errorf("滑块是假旋钮：块上限从 60 提到 120、重叠从 10 降到 0，入库块数却是 %d（基准 %d）",
			resC.Chunks, resA.Chunks)
	}
	if stB.pointCount() != resC.Chunks {
		t.Errorf("向量库点数 %d 与本轮写入块数 %d 不符", stB.pointCount(), resC.Chunks)
	}
	// 预览与入库同一把尺子：显式参数与句柄缺省两条回落路径都要等于真落库的数。
	if got := len(svcC.PreviewChunks(string(data), 120, 0)); got != resC.Chunks {
		t.Errorf("显式参数预览 %d 块，入库实得 %d 块", got, resC.Chunks)
	}
	if got := len(svcC.PreviewChunks(string(data), 0, -1)); got != resC.Chunks {
		t.Errorf("派生句柄上的留空预览 %d 块，入库实得 %d 块——面板读的是派生句柄", got, resC.Chunks)
	}
	// 覆盖没漏进台账：库行仍然记着这一次真的灌了几块。
	if b, err := mB.GetBase(ctx, baseC.ID); err != nil {
		t.Fatal(err)
	} else if b.ChunkCount != resC.Chunks {
		t.Errorf("库行 chunk_count = %d，本轮写入 %d", b.ChunkCount, resC.Chunks)
	}
}

func TestPreviewChunksFallsBackToHandleConfigNotFactoryDefault(t *testing.T) {
	text := chunkProbeText()
	// 出厂默认是 600/80：这段正文按它只有一块。若留空参数回落到 DefaultConfig 而不是句柄配置，
	// 面板就会对着一份 60 字的库显示「1 块」，而入库产出 2 块。
	svcDefault, _, _, _ := newIngestService(t, DefaultConfig())
	if got := len(svcDefault.PreviewChunks(text, 0, -1)); got != 1 {
		t.Fatalf("出厂配置句柄的留空预览 = %d 块，期望 1 块（夹具本身要立得住）", got)
	}
	svcTuned, _, _, _ := newIngestService(t, ingestConfig())
	if got := len(svcTuned.PreviewChunks(text, 0, -1)); got != 2 {
		t.Errorf("调到 60/10 的句柄留空预览 = %d 块，期望 2 块——留空必须回落 s.cfg 而非 DefaultConfig", got)
	}
	// 未装配句柄也不能 panic：它按出厂默认给形状（读数与真装配一份同源）。
	var nilSvc *Service
	if got := len(nilSvc.PreviewChunks(text, 0, -1)); got != 1 {
		t.Errorf("未装配句柄的预览 = %d 块，期望按出厂默认的 1 块", got)
	}
	// 显式参数原样透传给 ChunkText（不掺任何缺省链）。
	if got := len(svcTuned.PreviewChunks(text, 30, 5)); got <= 2 {
		t.Errorf("块上限压到 30 字后预览仍是 %d 块，没变多", got)
	}
}

func TestDeleteDocRefusesEmptyArgs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())
	svc, _, st, m := newIngestService(t, ingestConfig())
	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := m.ListDocs(ctx, base.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := st.callLog()

	// 空 docId 的形状＝整库删除，必须拒；且这是调用方传错参数的程序 bug，
	// 不许被翻译成 Unavailable（节点会把它说成「请启动 Qdrant」，用户照做也修不好）。
	for _, c := range []struct{ kbID, docID string }{{base.ID, ""}, {"", docs[0].ID}, {base.ID, "  "}} {
		_, err := svc.DeleteDoc(ctx, c.kbID, c.docID)
		if err == nil {
			t.Fatalf("kbID=%q docID=%q 空参删除竟然成功了", c.kbID, c.docID)
		}
		if IsUnavailable(err) {
			t.Errorf("空参被报成了「环境没就位」：%v", err)
		}
	}
	if !reflect.DeepEqual(before, st.callLog()) {
		t.Errorf("被拒的空参删除仍在向量库留下调用：%v", st.callLog()[len(before):])
	}
	if l := len(docList(t, m, base.ID)); l != res.Scanned {
		t.Errorf("被拒之后台账篇数变成 %d，期望仍是 %d", l, res.Scanned)
	}
}

func TestDeleteDocReportsUnavailableInsteadOfSilentSuccess(t *testing.T) {
	ctx := context.Background()

	t.Run("台账缺失", func(t *testing.T) {
		s := NewService(ingestConfig(), nil)
		_, err := s.DeleteDoc(ctx, "kb-x", "d-x")
		if !IsUnavailable(err) {
			t.Fatalf("台账缺失时删除返回 %v，期望 Unavailable（面板要能分清没台账和没向量库）", err)
		}
	})

	t.Run("向量库不应答", func(t *testing.T) {
		st := newFakeStore()
		st.avail = false
		withStores(t, func(Config) (VectorStore, error) { return st, nil })
		s := NewService(ingestConfig(), newTestMeta(t))
		if err := s.Meta().UpsertBase(ctx, &Base{ID: "kb-x", WorkerID: "w1", Name: "文档库"}); err != nil {
			t.Fatal(err)
		}
		if err := s.Meta().PutDoc(ctx, &Doc{ID: "d-x", KBID: "kb-x", SourcePath: "x.md", Status: DocStatusOK}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteDoc(ctx, "kb-x", "d-x"); !IsUnavailable(err) {
			t.Fatalf("向量库不应答时删除返回 %v，期望 Unavailable", err)
		}
		// 没删成功就不许偷偷动台账，更不能顺手刷新计数。
		if d := docByID(t, s.Meta(), "kb-x", "d-x"); d == nil {
			t.Error("向量库明明没删成功，台账行却没了")
		}
		if b, err := s.Meta().GetBase(ctx, "kb-x"); err != nil {
			t.Fatal(err)
		} else if b.DocCount != 0 {
			t.Errorf("不可用的删除刷新了库行计数：%+v", *b)
		}
		for _, c := range st.callLog() {
			if strings.HasPrefix(c, "delete:") {
				t.Errorf("可用性还没判完就动手删了向量：%s", c)
			}
		}
	})
}

func TestDeleteDocKeepsLedgerWhenVectorDeleteFails(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())

	st := newFakeStore()
	// 包装一层「删除必失败」的向量库：新灌的那篇不会走删除路径，所以入库仍然成功，
	// 只有随后的逐篇删除会撞上它——这正是「先删向量、向量没删成就不许动台账」那条顺序的靶子。
	withStores(t, func(Config) (VectorStore, error) { return deleteFailsStore{st, context.DeadlineExceeded}, nil })
	svc := NewService(ingestConfig(), newTestMeta(t))
	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("入库失败: %v", err)
	}
	docs := docList(t, svc.Meta(), base.ID)
	points := st.pointCount()

	_, err = svc.DeleteDoc(ctx, base.ID, docs[0].ID)
	if err == nil {
		t.Fatal("向量删除失败了，逐篇删除却报成功")
	}
	if d := docByID(t, svc.Meta(), base.ID, docs[0].ID); d == nil {
		t.Error("向量没删成就把台账行删了——下一篇会剩下一批没有出处的孤儿块")
	}
	if st.pointCount() != points {
		t.Errorf("失败这一趟动了点数：%d → %d", points, st.pointCount())
	}
	if b := mustBase(t, svc.Meta(), base.ID); b.ChunkCount != res.Chunks || b.DocCount != 1 {
		t.Errorf("失败这一趟把库行计数也改了：doc=%d chunk=%d", b.DocCount, b.ChunkCount)
	}
}

func TestDeleteDocRemovesOnlyThisDocAndRefreshesCounts(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())
	writeFile(t, dir, "b.md", para("乙", 2))
	svc, _, st, m := newIngestService(t, ingestConfig())
	base, _, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatal(err)
	}
	docs := docList(t, m, base.ID)
	if len(docs) != 2 {
		t.Fatalf("台账应有两篇，实得 %d", len(docs))
	}
	target, kept := docs[0], docs[1]

	// 先把库行的 status/last_error/ingested_at 摆成有辨识度的值：刷新只该重算两列计数，
	// 把这三列跟着写成「ready / 空 / 此刻」就等于用一次删除篡改了入库历史。
	const probeErr = "上次入库失败：探针"
	const probeAt int64 = 1234567
	if err := m.UpdateBaseProgress(ctx, base.ID, BaseStatusError, 99, 999, probeErr, probeAt); err != nil {
		t.Fatal(err)
	}

	n, err := svc.DeleteDoc(ctx, base.ID, target.ID)
	if err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if n != target.ChunkCount || n == 0 {
		t.Errorf("返回的删除块数 = %d，这篇实际 %d 块", n, target.ChunkCount)
	}
	// 向量侧只清这一篇。
	if got := st.pointCount(); got != kept.ChunkCount {
		t.Errorf("删除后点数 = %d，留下的那一篇有 %d 块", got, kept.ChunkCount)
	}
	for _, txt := range st.texts() {
		if strings.HasPrefix(txt, target.ID+"#") {
			t.Errorf("被删那篇的块还留在向量库里：%s", txt)
		}
	}
	// 顺序判据：删这篇的向量这一趟真的发生了（台账行的消失由上面两条一起证）。
	var sawDelete bool
	for _, c := range st.callLog() {
		if c == "delete:"+target.ID {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Errorf("向量库里没有出现针对这篇的删除调用：%v", st.callLog())
	}
	if d := docByID(t, m, base.ID, target.ID); d != nil {
		t.Error("台账行没被删掉")
	}
	if d := docByID(t, m, base.ID, kept.ID); d == nil {
		t.Error("留下的那一篇被一起删掉了")
	}
	b := mustBase(t, m, base.ID)
	if b.DocCount != 1 || b.ChunkCount != kept.ChunkCount {
		t.Errorf("库行计数没按现存台账刷新：doc=%d chunk=%d（期望 1/%d）", b.DocCount, b.ChunkCount, kept.ChunkCount)
	}
	if b.Status != BaseStatusError || b.LastError != probeErr || b.IngestedAt != probeAt {
		t.Errorf("删除把入库历史改写了：status=%s lastError=%q ingestedAt=%d", b.Status, b.LastError, b.IngestedAt)
	}

	// 全删光之后计数归零，而不是停在「上次入库」的数上。
	if _, err := svc.DeleteDoc(ctx, base.ID, kept.ID); err != nil {
		t.Fatal(err)
	}
	if b := mustBase(t, m, base.ID); b.DocCount != 0 || b.ChunkCount != 0 || st.pointCount() != 0 {
		t.Errorf("删光后账面：doc=%d chunk=%d 点=%d，期望全 0", b.DocCount, b.ChunkCount, st.pointCount())
	}
}

// TestDeleteDocRemovesSourceFileOnDisk 2026-10-11 用户裁定「删除时需要删除对应向量数据
// 及目录下的文档」：逐篇删除要连盘上那份源文件一起清——否则下一次整目录扫描会把它灌回来，
// 删除等于白删。三处（向量/台账/盘上）同走，留下的那篇一字不动。
func TestDeleteDocRemovesSourceFileOnDisk(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())
	writeFile(t, dir, "b.md", para("乙", 2))
	svc, _, st, m := newIngestService(t, ingestConfig())
	base, _, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatal(err)
	}
	docs := docList(t, m, base.ID)
	if len(docs) != 2 {
		t.Fatalf("台账应有两篇，实得 %d", len(docs))
	}
	target, kept := docs[0], docs[1]

	if _, err := svc.DeleteDoc(ctx, base.ID, target.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if _, err := os.Stat(target.SourcePath); !os.IsNotExist(err) {
		t.Errorf("被删那篇的源文件还在盘上：%s", target.SourcePath)
	}
	if _, err := os.Stat(kept.SourcePath); err != nil {
		t.Errorf("留下的那篇的源文件被动到了：%s", kept.SourcePath)
	}
	// 第二篇同样真删（不是第一篇凑巧落在某个特例里）；向量与文件的账同走，删光后点数归零。
	if _, err := svc.DeleteDoc(ctx, base.ID, kept.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept.SourcePath); !os.IsNotExist(err) {
		t.Errorf("第二篇的源文件还在盘上：%s", kept.SourcePath)
	}
	if st.pointCount() != 0 {
		t.Errorf("两篇删光后点数 = %d，期望 0", st.pointCount())
	}
}

// TestRemoveDocSourceFileGuards 盘上那一步的三道门：目录内才许删、目录外绝不顺手删、
// 空/无法验证包含/目录本身一律不动手。台账值被改坏时这是唯一一道闸。
func TestRemoveDocSourceFileGuards(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	inside := filepath.Join(root, "a.md")
	escaped := filepath.Join(outside, "b.md")
	for _, p := range []string{inside, escaped} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if !removeDocSourceFile(root, inside) {
		t.Error("目录内的源文件没删掉")
	}
	if _, err := os.Stat(inside); !os.IsNotExist(err) {
		t.Error("声称删了但文件还在")
	}
	if removeDocSourceFile(root, escaped) {
		t.Error("目录外的文件被顺着删了——包含门失效")
	}
	if _, err := os.Stat(escaped); err != nil {
		t.Error("目录外的文件失踪了")
	}
	if removeDocSourceFile(root, "") {
		t.Error("空路径不该有任何动作")
	}
	if removeDocSourceFile("", escaped) {
		t.Error("根为空（无法验证包含）时不该动手")
	}
	if removeDocSourceFile(root, root) {
		t.Error("源目录本身不是一篇文档，不该被删")
	}
}

// TestPreviewableMediaPathGates 媒体预览那四道门（2026-10-11 检索命中缩略图；
// 2026-10-11 追加音频/视频直接播放）：manual 篇没有文件、目录外绝不递（任意文件读取的那道闸）、
// 只收图片/音频/视频、盘上真在。判据与删除链 removeDocSourceFile 同源——这两条测试改的是同一份门，谁改门谁改两处测试。
func TestPreviewableMediaPathGates(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	img := filepath.Join(root, "a.png")
	if err := os.WriteFile(img, []byte{0x89, 'P', 'N', 'G'}, 0o644); err != nil {
		t.Fatal(err)
	}

	// 正例：目录内的图片，绝对路径原样递出。
	got, err := PreviewableMediaPath(root, &Doc{SourceName: "a.png", SourcePath: img})
	if err != nil || got != img {
		t.Errorf("目录内的图片应可预览：got=%q err=%v", got, err)
	}

	// 目录外：台账值被改坏时不能把外面的文件递给浏览器。
	if _, err := PreviewableMediaPath(root, &Doc{SourceName: "b.png", SourcePath: filepath.Join(outside, "b.png")}); err == nil {
		t.Error("目录外的文件被放行了——包含门失效")
	}
	// manual 篇（面板手建）没有源文件。
	if _, err := PreviewableMediaPath(root, &Doc{SourceName: "手建", Manual: true, SourcePath: img}); err == nil {
		t.Error("manual 篇被放行了——它磁盘上根本没有那份文件")
	}
	// 音频/视频：与图片一样可预览（命中卡用 <audio>/<video> 播放）。
	audio := filepath.Join(root, "a.mp3")
	if err := os.WriteFile(audio, []byte("ID3"), 0o644); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(root, "a.mp4")
	if err := os.WriteFile(video, []byte("ftyp"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := PreviewableMediaPath(root, &Doc{SourceName: "a.mp3", SourcePath: audio}); err != nil || got != audio {
		t.Errorf("音频应当可预览：got=%q err=%v", got, err)
	}
	if got, err := PreviewableMediaPath(root, &Doc{SourceName: "a.mp4", SourcePath: video}); err != nil || got != video {
		t.Errorf("视频应当可预览：got=%q err=%v", got, err)
	}
	// 非媒体（文本等）没有预览意义。
	if _, err := PreviewableMediaPath(root, &Doc{SourceName: "a.txt", SourcePath: filepath.Join(root, "a.txt")}); err == nil {
		t.Error("非媒体扩展名被放行了")
	}
	// 盘上不在（入库后被人删了）：如实报没有，不给一条 200 的破图/破媒体。
	if _, err := PreviewableMediaPath(root, &Doc{SourceName: "gone.png", SourcePath: filepath.Join(root, "gone.png")}); err == nil {
		t.Error("盘上不存在的文件被放行了")
	}
	// 根取不到：无法验证包含就不递。
	if _, err := PreviewableMediaPath("", &Doc{SourceName: "a.png", SourcePath: img}); err == nil {
		t.Error("根为空（无法验证包含）时被放行了")
	}
	// doc 为 nil：mustDoc 之外的第二道保险。
	if _, err := PreviewableMediaPath(root, nil); err == nil {
		t.Error("nil doc 被放行了")
	}
}

func TestSearchAtAndDeleteDocAtResolveAddressOnlyViaAt(t *testing.T) {
	ctx := context.Background()
	const other = "http://127.0.0.1:16333"
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())

	// 两台 server 各一份内存向量库。只有一张表时这一格会恒绿：寻址打错那台照样查到/删掉同一批点，
	// 而 M11 第一次跑就是这么暴露的（账面记过那一版）。
	onRoot, onOther := newFakeStore(), newFakeStore()
	onRoot.nameStr, onOther.nameStr = "root-qdrant", "other-qdrant"
	e := newFakeEmbedder(8)
	withEmbedders(t, func(Config) Embedder { return e })
	withStores(t, func(c Config) (VectorStore, error) {
		if strings.TrimSpace(c.QdrantBaseURL) == other {
			return onOther, nil
		}
		return onRoot, nil
	})
	svc := NewService(ingestConfig(), newTestMeta(t))
	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if onRoot.pointCount() != res.Chunks || onOther.pointCount() != 0 {
		t.Fatalf("入库那一次的向量没只落在默认那台上：默认 %d 点 / 覆写 %d 点（本轮写入 %d）",
			onRoot.pointCount(), onOther.pointCount(), res.Chunks)
	}
	docs := docList(t, svc.Meta(), base.ID)
	if svc.At("") != svc {
		t.Fatal("地址留空时 At 不该派生第二份句柄，下面的按地址分桶判据就没意义了")
	}

	// 检索测试那一格打覆写那台：这台上一条向量都没有，所以真召回 0 条。
	// 0 条就是「寻址对了」的证据——查默认那台会召回到内容，而那正是「库里明明有、面板说没有」的谎。
	hits, err := svc.SearchAt(ctx, base.ID, "甲文档检索", 3, 0.5, other)
	if err != nil {
		t.Fatalf("带地址覆写的检索失败: %v", err)
	}
	if len(hits) != 0 {
		t.Errorf("覆写那台上召回了 %d 条，这批向量根本不在那台", len(hits))
	}
	req := onOther.searchReqs()
	if len(req) != 1 {
		t.Fatalf("覆写地址的向量库收到 %d 次检索，期望 1 次：%+v", len(req), req)
	}
	if req[0].kbID != base.ID || req[0].topK != 3 || req[0].minScore != 0.5 || req[0].dim != 8 {
		t.Errorf("检索旋钮没传下去：kb=%s topK=%d minScore=%v dim=%d", req[0].kbID, req[0].topK, req[0].minScore, req[0].dim)
	}
	if got := onRoot.searchReqs(); len(got) != 0 {
		t.Errorf("覆写检索打到了默认那台（%d 次）——症状是面板查到 A、节点写的是 B", len(got))
	}
	// 查询走 EmbedQueries 通道（与入库的段落通道分开），否则查询向量与文档向量不同尺。
	if q, _ := e.channels(); len(q) != 1 || q[0] != "甲文档检索" {
		t.Errorf("查询通道收到 %v，期望恰好一条「甲文档检索」", q)
	}

	// 删除侧同一个旋钮：覆写那台上没有这篇，所以删 0 块，且**不許顺手删掉默认那台的点**。
	n, err := svc.DeleteDocAt(ctx, base.ID, docs[0].ID, other)
	if err != nil {
		t.Fatalf("带地址覆写的删除失败: %v", err)
	}
	if n != 0 || onRoot.pointCount() != res.Chunks {
		t.Errorf("覆写地址的删除删掉了 %d 块、默认那台剩 %d 点（应原样 %d）——写侧寻址错一台就是静默毁数据",
			n, onRoot.pointCount(), res.Chunks)
	}
	var sawDelete bool
	for _, c := range onOther.callLog() {
		if c == "delete:"+docs[0].ID {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Errorf("覆写那台没收到针对这篇的删除调用：%v", onOther.callLog())
	}

	// 回到向量真在的那台才删得掉（同一条链只换地址，不换台账）。
	if n, err := svc.DeleteDocAt(ctx, base.ID, docs[0].ID, ""); err != nil || n != res.Chunks {
		t.Fatalf("默认那台上的删除：n=%d err=%v，期望 %d", n, err, res.Chunks)
	}
	if onRoot.pointCount() != 0 {
		t.Errorf("删光之后默认那台还剩 %d 点", onRoot.pointCount())
	}
	// 两个地址各成桶（同地址不攒第二份连接池，不同地址必须各一份）。
	keys := storeKeys(svc)
	want := []string{ingestConfig().QdrantBaseURL, other}
	sort.Strings(keys)
	sort.Strings(want)
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("向量库按地址分桶不对：%v，期望 %v", keys, want)
	}
	if svc.m.stores[other] != VectorStore(onOther) || svc.m.stores[ingestConfig().QdrantBaseURL] != VectorStore(onRoot) {
		t.Error("某个地址的桶用错了实例")
	}
}

func TestIngestUploadChunkedPassesKnobsThroughTheUploadChain(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	files := []UploadedFile{{Name: "笔记.md", Data: []byte(chunkProbeText())}}

	// 未装配（nil 接收者）也必须走「环境没就位」那一条，不能 panic、更不许先落盘。
	var nilSvc *Service
	if _, err := nilSvc.IngestUploadChunked(ctx, "w1", "文档库", dir, "", files, 120, 0); !IsUnavailable(err) {
		t.Errorf("未装配句柄的上传返回 %v，期望 Unavailable", err)
	}

	svc, _, st, _ := newIngestService(t, ingestConfig())
	res, err := svc.IngestUploadChunked(ctx, "w1", "文档库", dir, "", files, 120, 0)
	if err != nil {
		t.Fatalf("带切块参数的上传入库失败: %v", err)
	}
	if len(res.Written) != 1 || res.Written[0] != UploadDirName+"/笔记.md" {
		t.Errorf("落盘位置不对：%v", res.Written)
	}
	if res.Ingest.Added != 1 || res.Base == nil {
		t.Errorf("上传那一篇没被当成新入库：%+v", res.Ingest)
	}
	if want := len(svc.WithChunking(120, 0).PreviewChunks(string(files[0].Data), 0, -1)); res.Ingest.Chunks != want {
		t.Errorf("上传入库块数 %d 与预览 %d 不符", res.Ingest.Chunks, want)
	}
	if st.pointCount() != res.Ingest.Chunks {
		t.Errorf("点数 %d 与写入块数 %d 不符", st.pointCount(), res.Ingest.Chunks)
	}

	// 两枚滑块都留哨兵 ⇒ 句柄就是接收者本身，行为与既有 IngestUploadAt 完全同形。
	svc2, _, st2, _ := newIngestService(t, ingestConfig())
	res2, err := svc2.IngestUploadChunked(ctx, "w1", "文档库", t.TempDir(), "",
		[]UploadedFile{{Name: "b.md", Data: []byte(chunkProbeText())}}, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Ingest.Chunks <= res.Ingest.Chunks {
		t.Errorf("留空参数时应按句柄配置(60/10)切成更多块，实得 %d vs 覆盖后 %d",
			res2.Ingest.Chunks, res.Ingest.Chunks)
	}
	if st2.pointCount() != res2.Ingest.Chunks {
		t.Errorf("留空那一趟点数 %d 与块数 %d 不符", st2.pointCount(), res2.Ingest.Chunks)
	}
}

// TestDocChunksReadsBackOrderedBlocks 面板「文档块」那一格的正文只有一个来源：向量库的 payload。
//
// 两件事一起钉：① 取回的块数与台账记的块数一模一样（少一块就是面板显示「共 2 块」而列了 1 行，
// 而用户会以为入库丢了内容）；② chunk_idx 从 0 连续升序（面板的「第 N 块」直接取下标）。
// 排序本身由 qdrant 包那格按真服务端回包钉（那边按 UUID 序回点），这里钉的是这一头不重排、不丢块。
func TestDocChunksReadsBackOrderedBlocks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())
	writeFile(t, dir, "b.md", para("乙", 2))
	svc, _, st, m := newIngestService(t, ingestConfig())
	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatal(err)
	}
	docs := docList(t, m, base.ID)
	if len(docs) != 2 || res.Chunks == 0 {
		t.Fatalf("夹具不对：台账 %d 篇 / 写入 %d 块", len(docs), res.Chunks)
	}
	var target *Doc
	for _, d := range docs {
		if d.ChunkCount > 1 {
			target = d
		}
	}
	if target == nil {
		t.Fatal("夹具里没有一篇多块文档，这一格量不出顺序")
	}

	pts, err := svc.DocChunks(ctx, base.ID, target.ID, "")
	if err != nil {
		t.Fatalf("DocChunks = %v", err)
	}
	if len(pts) != target.ChunkCount {
		t.Errorf("取回 %d 块，台账说这篇 %d 块（向量库里共 %d 点）", len(pts), target.ChunkCount, st.pointCount())
	}
	for i, p := range pts {
		if p.Payload.ChunkIdx != i {
			t.Errorf("第 %d 行的 chunk_idx = %d，期望与下标一致（面板的块号取自下标）", i, p.Payload.ChunkIdx)
		}
		if strings.TrimSpace(p.Payload.Text) == "" {
			t.Errorf("第 %d 块正文是空的：面板那一格就是空白", i)
		}
		if p.Payload.KBID != base.ID || p.Payload.DocID != target.ID {
			t.Errorf("第 %d 块的归属字段不对：kb=%s doc=%s", i, p.Payload.KBID, p.Payload.DocID)
		}
		if p.Payload.SourceName != target.SourceName {
			t.Errorf("第 %d 块的出处文件名 %q 与台账 %q 分叉", i, p.Payload.SourceName, target.SourceName)
		}
	}
	var sawList bool
	for _, c := range st.callLog() {
		if c == "list:"+target.ID {
			sawList = true
		}
	}
	if !sawList {
		t.Errorf("向量库没收到针对这篇的逐块读取：%v", st.callLog())
	}
	// 只读这一篇：别把同库另一篇的块混进来（面板会在「共 2 块」下面列出 3 行）。
	other := docs[0]
	if other.ID == target.ID {
		other = docs[1]
	}
	for _, p := range pts {
		if p.Payload.DocID == other.ID {
			t.Fatalf("取回了另一篇的块：%+v", p.Payload)
		}
	}
}

// TestDocChunksRoutesOnlyViaAt 与 SearchAt/DeleteDocAt 同一条寻址纪律：地址覆写只经 At() 一处生效。
// 覆写那台上根本没这批向量，所以必须读回 0 块——读到默认那台的块就是「面板显示的正文与那台库无关」。
func TestDocChunksRoutesOnlyViaAt(t *testing.T) {
	ctx := context.Background()
	const other = "http://127.0.0.1:16333"
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())
	onRoot, onOther := newFakeStore(), newFakeStore()
	withEmbedders(t, func(Config) Embedder { return newFakeEmbedder(8) })
	withStores(t, func(c Config) (VectorStore, error) {
		if strings.TrimSpace(c.QdrantBaseURL) == other {
			return onOther, nil
		}
		return onRoot, nil
	})
	svc := NewService(ingestConfig(), newTestMeta(t))
	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatal(err)
	}
	doc := docList(t, svc.Meta(), base.ID)[0]

	pts, err := svc.DocChunks(ctx, base.ID, doc.ID, other)
	if err != nil {
		t.Fatalf("带地址覆写的逐块读取失败: %v", err)
	}
	if len(pts) != 0 {
		t.Errorf("覆写那台上读回了 %d 块，这批向量根本不在那台", len(pts))
	}
	var sawOnOther, sawOnRoot int
	for _, c := range onOther.callLog() {
		if c == "list:"+doc.ID {
			sawOnOther++
		}
	}
	for _, c := range onRoot.callLog() {
		if strings.HasPrefix(c, "list:") {
			sawOnRoot++
		}
	}
	if sawOnOther != 1 || sawOnRoot != 0 {
		t.Errorf("逐块读取打错了台：覆写 %d 次 / 默认 %d 次（期望 1/0，本轮向量在默认那台共 %d 点）",
			sawOnOther, sawOnRoot, res.Chunks)
	}
	// 回到向量真在的那台才读得到内容。
	if pts, err := svc.DocChunks(ctx, base.ID, doc.ID, ""); err != nil || len(pts) != doc.ChunkCount {
		t.Errorf("默认那台上的逐块读取：%d 块 err=%v，期望 %d 块", len(pts), err, doc.ChunkCount)
	}
}

// TestDocChunksRefusesEmptyArgsAndReportsUnavailable 两种「读不到」必须分开说。
//
// 空参是接线掉了（handler 那一头 docId 没传），结构上拒掉且不发请求；
// 环境没就位必须报 Unavailable 而不是空清单——后者在面板上会长成「这篇还没灌进去」，
// 而真原因是向量库没起，用户会去重灌而不是去起库。
func TestDocChunksRefusesEmptyArgsAndReportsUnavailable(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", chunkProbeText())
	svc, _, st, m := newIngestService(t, ingestConfig())
	base, _, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatal(err)
	}
	doc := docList(t, m, base.ID)[0]
	before := len(st.callLog())

	for _, bad := range [][2]string{{"", doc.ID}, {base.ID, ""}, {base.ID, "  "}, {" ", " "}} {
		pts, err := svc.DocChunks(ctx, bad[0], bad[1], "")
		if err == nil {
			t.Errorf("kb=%q doc=%q 竟然读回了 %d 块", bad[0], bad[1], len(pts))
			continue
		}
		if IsUnavailable(err) {
			t.Errorf("kb=%q doc=%q 报成了「环境没就位」：%v（空参是接线掉了，要说清是哪个字段）", bad[0], bad[1], err)
		}
		if !strings.Contains(err.Error(), "docId") && !strings.Contains(err.Error(), "kbId") {
			t.Errorf("错误文案没点名是哪个字段空了：%v", err)
		}
	}
	if len(st.callLog()) != before {
		t.Errorf("空参的读取仍发到了向量库：%v", st.callLog()[before:])
	}

	st.avail, st.why = false, "假向量库：没连上"
	if _, err := svc.DocChunks(ctx, base.ID, doc.ID, ""); !IsUnavailable(err) {
		t.Errorf("向量库不可用时返回 %v，期望 Unavailable（面板要显示「库没就位」而不是「没有块」）", err)
	} else if !strings.Contains(err.Error(), "没连上") {
		t.Errorf("Unavailable 的原因没透传：%v", err)
	}

	// 未装配句柄不 panic，也报成环境没就位（与 SearchAt/DeleteDocAt 同一口径）。
	var nilSvc *Service
	if _, err := nilSvc.DocChunks(ctx, "kb", "doc", ""); !IsUnavailable(err) {
		t.Errorf("未装配句柄的逐块读取返回 %v，期望 Unavailable", err)
	}
}

// TestSearchFloorAndSentinel 滑块拖到最左那一档必须真的不设门槛。
//
// 这一族的形状是「缺席＝用配置现值，显式 0＝不设门槛」，两者在核心里本来就不同（0 一直是哨兵），
// 所以面板那一条链需要一个第三种值把「用户确实填了 0」递进去。判据两半：
// SearchFloor 的映射表（present 来自键在不在，不是值是不是零），以及哨兵在 Search 里落成 0、
// 而**不会**把 -1 发给向量库（Qdrant 的 score_threshold 收到负数就是全量丢弃，症状是恒零召回）。
func TestSearchFloorAndSentinel(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		present bool
		v       float64
		want    float64
	}{
		{false, 0, 0},              // 没填：0 就是核心里的「用配置现值」
		{false, 0.5, 0},            // 键不在时值也不作数（handler 递的是零值）
		{true, 0, SearchAnyScore},  // 滑块拖到最左：显式不设门槛
		{true, -3, SearchAnyScore}, // 负门槛没有语义，一并归到那一档
		{true, 0.42, 0.42},         // 正常值原样透传
		{true, 1, 1},               // 上限也原样（1.0 = 只收完全同向的那一条）
	} {
		if got := SearchFloor(c.present, c.v); got != c.want {
			t.Errorf("SearchFloor(%v,%v) = %v，期望 %v", c.present, c.v, got, c.want)
		}
	}

	cfg := ingestConfig()
	cfg.DefaultMinScore = 0.87
	svc, _, st, _ := newIngestService(t, cfg)
	if _, err := svc.Search(ctx, "kb-1", "甲文档检索", 3, SearchFloor(false, 0)); err != nil {
		t.Fatalf("未填那一趟: %v", err)
	}
	if got := st.searchReqs()[0].minScore; got != 0.87 {
		t.Errorf("未填门槛时发给向量库的 minScore = %v，期望配置现值 0.87", got)
	}
	if _, err := svc.Search(ctx, "kb-1", "甲文档检索", 3, SearchFloor(true, 0)); err != nil {
		t.Fatalf("显式 0 那一趟: %v", err)
	}
	if got := st.searchReqs()[1].minScore; got != 0 {
		t.Errorf("滑块拖到最左后发给向量库的 minScore = %v，期望 0（哨兵没被翻译掉，面板就是「拖到最左反而召不回」）", got)
	}
	if _, err := svc.Search(ctx, "kb-1", "甲文档检索", 3, SearchAnyScore); err != nil {
		t.Fatalf("直接给哨兵: %v", err)
	}
	for i, r := range st.searchReqs() {
		if r.minScore < 0 {
			t.Errorf("第 %d 趟把负数门槛发给了向量库：%v（Qdrant 会把全部结果滤掉）", i+1, r.minScore)
		}
	}
	if got := st.searchReqs()[2].topK; got != 3 {
		t.Errorf("topK = %d，期望 3（返回条数那枚滑块与门槛共用这一次调用）", got)
	}
}

// TestDocOnDisk 面板那句「源文件还在盘上，下次扫描会把它重新灌回来」的唯一判据。
//
// 与扫描侧同一个判据（在不在，不是内容变没变），且目录不算文件：台账里存歪成目录时
// 报「会被扫回来」是误导，报「删了就没了」同样是误导，所以两种都归 false。
func TestDocOnDisk(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "a.md", "正文")
	if !DocOnDisk(p) {
		t.Error("盘上真有的文件被判成没了")
	}
	if DocOnDisk(dir) {
		t.Error("目录被判成还在盘上的源文件")
	}
	if DocOnDisk(filepath.Join(dir, "nope.md")) {
		t.Error("不存在的路径被判成在盘上")
	}
	for _, blank := range []string{"", "  ", "\t"} {
		if DocOnDisk(blank) {
			t.Errorf("空路径 %q 被判成在盘上（台账里这类行来自上传入库之外的写手）", blank)
		}
	}
	if DocOnDisk("  "+p+"  ") != true {
		t.Error("带空白的路径没被 trim：面板会说「已不在盘上」而它明明在")
	}
	os.Remove(p)
	if DocOnDisk(p) {
		t.Error("删掉之后仍判在盘上")
	}
}

// deleteFailsStore 只在 DeleteByDoc 上失败的向量库替身（其余原样转给内层 fakeStore）。
type deleteFailsStore struct {
	*fakeStore
	err error
}

func (s deleteFailsStore) DeleteByDoc(ctx context.Context, kbID, docID string) (int, error) {
	return 0, s.err
}

func docList(t *testing.T, m Meta, kbID string) []*Doc {
	t.Helper()
	docs, err := m.ListDocs(context.Background(), kbID)
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

func mustBase(t *testing.T, m Meta, kbID string) *Base {
	t.Helper()
	b, err := m.GetBase(context.Background(), kbID)
	if err != nil || b == nil {
		t.Fatalf("读回库行失败：%v (%v)", err, b)
	}
	return b
}

func storeKeys(s *Service) []string {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	var out []string
	for k := range s.m.stores {
		out = append(out, k)
	}
	return out
}
