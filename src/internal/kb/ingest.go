package kb

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// IngestResult 一次入库的账面。
//
// 每个计数都必须被某个出口真的走到才有意义：这里不记「跳过了多少文件」的话，
// 用户看见 0 条召回只会以为是切块或检索坏了，而真实原因可能是白名单没带上 .doc。
type IngestResult struct {
	KBID       string
	Scanned    int // 扫到的候选文件数（扩展名在白名单内）
	Unchanged  int // 内容哈希没变、本轮不动
	Added      int // 新入库
	Updated    int // 重灌：内容变了，或整库换了向量库地址（这时一篇都算）
	Skipped    int // 超出大小上限
	Failed     int // 解析/嵌入失败
	Pruned     int // 磁盘上已消失，台账与向量一并删掉
	Chunks     int // 本轮实际写入向量库的块数
	DurationMs int64

	// FromServerURL 非空＝本轮做了一次「整库换机」：台账上上次入库的地址与本轮生效地址不同，
	// 于是每篇都重嵌了一遍（内容哈希的增量短路整个绕开）。值就是那个旧地址，
	// 供节点输出把「为什么明明什么都没改，却重嵌了 N 篇」说清楚。
	FromServerURL string
	Errors        []string // 逐篇失败原因，最多 8 条（再多也没人看）
}

// skippedDirs 扫描时整目录跳过的名字。
//
// 按名字而不是按「隐藏目录」一刀切：.git 里的对象文件是二进制、node_modules 有几十万个小文件，
// 而把它们全跳过的理由和跳过隐藏目录并不相同（.vscode 里的 settings.json 就不该进知识库）。
var skippedDirs = map[string]bool{
	".git": true, ".svn": true, ".hg": true,
	"node_modules": true, "vendor": true, "dist": true, "build": true,
	"__pycache__": true, ".idea": true, ".vscode": true,
}

// Ingest 把一个本机目录灌进知识库（增量：只重灌内容变了的文档）。
//
// 四条口径值得写清楚，它们都是「错了会静默毁数据」的那种：
//  1. 先删旧向量再写新的，且只在**同一篇文档**范围内：块数变少时若只 upsert，
//     尾部那几块会留在向量库里继续被召回——那是已经不存在的内容，谁也查不出它从哪来。
//  2. 台账落库排在向量写入之后：反过来一旦嵌入失败，台账会声称这篇已入库而向量侧什么都没有，
//     下轮增量按哈希判定「无需重灌」，这篇就永久性地空了。
//  3. 磁盘上消失的文件只删台账 + 向量，不删用户目录里的任何东西（本函数对源目录只读）。
//  4. 地址换了＝整库重嵌：内容哈希那条增量短路（见下面 relocate 那句判据）绕开，每篇重灌一遍。
//     否则「向量在 A、检索打 B」会一路静默到召回 0 条——那是这条线最贵的失效形态，
//     一次重嵌的代价（几分钟）远小于它。旧那台上的向量**不**做迁移删除：换地址通常正是因为
//     那台已经不在了（或不再想用），去删它只会把一次入库变成一次跨服务器的批量失败；
//     它留下的就是一个不再被读的集合。
func (s *Service) Ingest(ctx context.Context, workerID, name, sourcePath string) (*Base, *IngestResult, error) {
	if ok, why := s.Ready(); !ok {
		return nil, nil, Unavailable("%s", why)
	}
	abs, err := resolveDir(sourcePath)
	if err != nil {
		return nil, nil, err
	}
	if err := s.EnsureCollection(ctx); err != nil {
		return nil, nil, err
	}

	base, err := s.ensureBase(ctx, workerID, name, abs)
	if err != nil {
		return nil, nil, err
	}
	timeout := time.Duration(s.cfg.ingestTimeoutSec()) * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 换机读数在 ensureBase **之后**取：那一头对「补列之前建的库」会把空值当旧地址盖章，
	// 此时已经不能再用空串去推 relocate（它只会把每一台存量库都拖进整库重嵌）。
	relocate := base.ServerURL != s.BaseURL()
	res := &IngestResult{KBID: base.ID}
	if relocate {
		res.FromServerURL = base.ServerURL
	}
	start := time.Now()
	defer func() { res.DurationMs = time.Since(start).Milliseconds() }()

	known, err := s.Meta().ListDocs(ctx, base.ID)
	if err != nil {
		return base, res, fmt.Errorf("读知识库台账失败: %w", err)
	}
	byID := make(map[string]*Doc, len(known))
	for _, d := range known {
		byID[d.ID] = d
	}

	files, oversize, err := s.scan(ctx, abs)
	if err != nil {
		return base, res, err
	}
	res.Scanned = len(files)
	res.Skipped = oversize

	seen := make(map[string]bool, len(files))
	chunksTotal := 0
	// PDF 知识点整理的模型客户端按整轮懒构造：一份目录里几十枚 PDF 共用一个客户端；
	// 构造失败（模型没配等）也只探一次，之后每篇 PDF 都带着同一句人话原因进台账。
	var refineCLI refineChat
	var refineModel string
	var refineErr error
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		doc := &Doc{ID: DocID(base.ID, f.path), KBID: base.ID, SourcePath: f.path, SourceName: filepath.Base(f.path), Bytes: f.size}
		seen[doc.ID] = true

		// relocate 时这条短路整个不生效：哈希没变只说明**内容**没变，不说明向量在新那台上。
		if prev := byID[doc.ID]; !relocate && prev != nil && prev.Status == DocStatusOK && prev.ContentHash == f.hash {
			res.Unchanged++
			chunksTotal += prev.ChunkCount
			continue
		}

		if kind := MediaKindOf(f.ext); kind != "" {
			n, skipWhy, serr := s.writeMediaDoc(ctx, base.ID, doc, kind, f.ext, f.path, f.hash, byID[doc.ID] != nil)
			if serr != nil {
				s.failDoc(ctx, doc, serr, res)
				continue
			}
			if n == 0 {
				// 媒体抽不出内容（只有音轨的视频、0 字节的图）或本机没装编码器：与「空正文」同态，
				// 记 skipped 而不是 failed——不是这份文件坏了，是这一轮没有可入库的东西。
				// 记成 failed 会把整库状态打成 error，而文本那边其实一篇都没错。
				doc.Status = DocStatusSkipped
				doc.LastError = mediaSkipReason(skipWhy)
				doc.ContentHash = f.hash
				if err := s.Meta().PutDoc(ctx, doc); err != nil {
					return base, res, err
				}
				res.Skipped++
				continue
			}
			res.Chunks += n
			if byID[doc.ID] == nil {
				res.Added++
			} else {
				res.Updated++
			}
			chunksTotal += n
			continue
		}

		text, err := readTextFn(f.path, f.ext)
		if err != nil {
			s.failDoc(ctx, doc, err, res)
			continue
		}
		// 乱码守卫（PDF 专属）：字体解码失败时提出来的是字形编号而不是文字，它「非空」但没有任何
		// 语义——空正文那道口径拦不住它。这两件事一件都不能做：
		// 送大模型整理（模型会把噪声编成读得通却没有事实的段落，比空着更难发现），
		// 或切块入库（向量库里从此躺着一批检索得到却读不懂的块）。
		// 如实记 skipped 并写明根因，让用户知道该换一份带文本层的 PDF，还是该去接 OCR。
		if f.ext == ".pdf" && strings.TrimSpace(text) != "" && spi.TextLooksMangled(text) {
			doc.Status = DocStatusSkipped
			doc.LastError = spi.MangledTextReason
			doc.ContentHash = f.hash
			if err := s.Meta().PutDoc(ctx, doc); err != nil {
				return base, res, err
			}
			res.Skipped++
			continue
		}
		// PDF 一律先经大模型整理成知识点再入库（2026-10-22 用户裁定），原文不直接进向量库。
		// 排在内容哈希增量短路之后：PDF 没变就整篇跳过，LLM 只在内容真的变了的那一轮被调用。
		// 空正文（扫描件）不走这里：整理喂不进图片，空文本沿原有口径记 skipped。
		if f.ext == ".pdf" && strings.TrimSpace(text) != "" {
			if refineCLI == nil && refineErr == nil {
				var mc config.ModelConfig
				refineCLI, mc, refineErr = s.refineClient()
				if refineErr == nil {
					refineModel = mc.Model
				}
			}
			if refineErr != nil {
				s.failDoc(ctx, doc, refineErr, res)
				continue
			}
		refined, rerr := s.refineKnowledgePoints(ctx, refineCLI, refineModel, doc.SourceName, text)
		if rerr != nil {
			s.failDoc(ctx, doc, rerr, res)
			continue
		}
		text = refined
		// 整理结果落盘成 sidecar（<DataRoot>/kb-refine/<hash>.md）：供管理面板直接预览这份「知识点全文」。
		// 文件名用原文哈希 f.hash（此刻 doc.ContentHash 还没写进台账，writeDoc 末尾才会赋），
		// 与面板「按 docID 查台账取 ContentHash → 读 sidecar」用同一把 key。落盘失败不阻断入库：
		// 它只是一份给人预览的副本，丢了只是面板看不到，向量库里那份切块照常存在。
		if werr := s.writeRefined(refined, f.hash); werr != nil {
			log.Warnf("PDF 知识点整理结果落盘失败（不影响入库）：%s：%v", doc.SourceName, werr)
		}
	}
		chunks := ChunkText(text, s.cfg.ChunkChars, s.cfg.ChunkOverlapChars)
		if len(chunks) == 0 {
			// 空正文（图片型 PDF、只有格式的空文档）如实记 skipped：
			// 记成 ok 会让下轮增量以为它已经灌过了。
			doc.Status = DocStatusSkipped
			doc.LastError = "没有可入库的正文（空文档或纯图片）"
			doc.ContentHash = f.hash
			if err := s.Meta().PutDoc(ctx, doc); err != nil {
				return base, res, err
			}
			res.Skipped++
			continue
		}
		n, err := s.writeDoc(ctx, base.ID, doc, chunks, f.hash, byID[doc.ID] != nil)
		if err != nil {
			s.failDoc(ctx, doc, err, res)
			continue
		}
		res.Chunks += n
		if byID[doc.ID] == nil {
			res.Added++
		} else {
			res.Updated++
		}
		chunksTotal += n
	}

	pruned, err := s.prune(ctx, base.ID, seen, byID)
	if err != nil {
		return base, res, err
	}
	res.Pruned = pruned

	docCount := len(seen)
	status := BaseStatusReady
	if res.Failed > 0 {
		status = BaseStatusError
	}
	errText := strings.Join(res.Errors, "；")
	if err := s.Meta().UpdateBaseProgress(ctx, base.ID, status, docCount, chunksTotal, errText, mtimeNow()); err != nil {
		return base, res, err
	}
	base.Status = status
	base.DocCount = docCount
	base.ChunkCount = chunksTotal
	base.LastError = errText
	base.IngestedAt = mtimeNow()
	// 换机成功之后才把地址列改口，且只在「这一轮真的走完了」时：中途失败或超时都留着旧值，
	// 于是下一轮 relocate 依旧为真、继续重嵌，直到整库真在新那台上。
	// 反过来在这里无条件盖章，就是把「台账说 B、向量还在 A」那个窗口永久写进账面——
	// 而画布节点判「要不要重灌」用的正是这一列（nodes.knowledgeEnsureIndexed），写错了它就不响了。
	if relocate && res.Failed == 0 && ctx.Err() == nil {
		if err := s.Meta().SetBaseServerURL(ctx, base.ID, s.BaseURL()); err != nil {
			return base, res, err
		}
		base.ServerURL = s.BaseURL()
	}
	return base, res, nil
}

// ensureBase 登记/更新库行。已存在时保留 created_at 与原有计数（由随后的 progress 刷新）。
//
// server_url 在这一头**只盖章、不改动**：那列说的是「向量此刻在哪台 server 上」，
// 只有整库写完后的那一次 SetBaseServerURL 许它改口（见 Ingest 口径 4）。
func (s *Service) ensureBase(ctx context.Context, workerID, name, absSource string) (*Base, error) {
	id := BaseID(workerID, name)
	now := mtimeNow()
	base := &Base{ID: id, WorkerID: workerID, Name: name, SourcePath: absSource,
		ServerURL: s.BaseURL(), Status: BaseStatusEmpty, CreatedAt: now}
	if old, err := s.Meta().GetBase(ctx, id); err != nil {
		return nil, err
	} else if old != nil {
		base = old
		base.SourcePath = absSource // 目录被挪走是合法操作：以本次入参为准，台账跟着走
		// 空值＝这一列补上之前就已经存在的库：那个年代全机只有一个地址、向量就是往那儿灌的，
		// 于是按「此刻生效的地址」盖章，不整库重嵌（拿空串去推 relocate 会把每一台存量库
		// 都拖进几分钟的重嵌，而没有任何证据说它们的向量不在这里）。
		// 从这一刻起这一列有了真读数，节点上那格地址改没改就都能判了。
		if base.ServerURL == "" {
			base.ServerURL = s.BaseURL()
		}
	}
	if err := s.Meta().UpsertBase(ctx, base); err != nil {
		return nil, err
	}
	return base, nil
}

// writeDoc 嵌入并写入一篇文档，返回写入块数。
//
// updated!=false 时先清掉这篇的旧向量（见 Ingest 口径 1）。
func (s *Service) writeDoc(ctx context.Context, kbID string, doc *Doc, chunks []Chunk, hash string, hadPrev bool) (int, error) {
	e := s.Embedder()
	batch := s.cfg.EmbedBatchSize
	if batch <= 0 {
		batch = DefaultConfig().EmbedBatchSize
	}
	pts := make([]Point, 0, len(chunks))
	for start := 0; start < len(chunks); start += batch {
		end := start + batch
		if end > len(chunks) {
			end = len(chunks)
		}
		texts := make([]string, end-start)
		for i, c := range chunks[start:end] {
			texts[i] = c.Text
		}
		vecs, err := e.EmbedPassages(texts)
		if err != nil {
			return 0, err
		}
		if len(vecs) != len(texts) {
			return 0, fmt.Errorf("嵌入引擎 %s 批量返回条数不符：期望 %d，实得 %d", e.Name(), len(texts), len(vecs))
		}
		for i, c := range chunks[start:end] {
			if len(vecs[i]) != e.Dim() {
				return 0, fmt.Errorf("嵌入引擎 %s 第 %d 块向量维度不符：期望 %d，实得 %d", e.Name(), c.Idx, e.Dim(), len(vecs[i]))
			}
			pts = append(pts, Point{
				ID:     PointID(kbID, doc.ID, c.Idx),
				Vector: vecs[i],
				Payload: Payload{KBID: kbID, DocID: doc.ID, SourcePath: doc.SourcePath,
					SourceName: doc.SourceName, ChunkIdx: c.Idx, Text: c.Text, UpdatedAt: mtimeNow()},
			})
		}
	}
	if hadPrev {
		if _, err := s.Store().DeleteByDoc(ctx, kbID, doc.ID); err != nil {
			return 0, err
		}
	}
	if err := s.Store().Upsert(ctx, pts); err != nil {
		return 0, err
	}
	doc.ContentHash = hash
	doc.ChunkCount = len(pts)
	doc.Status = DocStatusOK
	doc.LastError = ""
	doc.IngestedAt = mtimeNow()
	if err := s.Meta().PutDoc(ctx, doc); err != nil {
		return 0, err
	}
	return len(pts), nil
}

// mediaSkipReason 这一轮没有可入库的媒体内容时写进台账的那句话。
//
// 带上 why（能力缺失时那句人话）而不是一句固定的「没有内容」：
// 用户看见「本机没装多模态编码器」才知道该去装编码器，看见「没有内容」只会怀疑文件坏了。
func mediaSkipReason(why string) string {
	if strings.TrimSpace(why) == "" {
		return "这份媒体本轮没有可入库的内容（可能是抽不出画面/波形）"
	}
	return "这份媒体本轮没有入库：" + why
}

// writeMediaDoc 嵌入并写入一份媒体（图片/音频/视频），返回写入块数；0 = 本轮没有可入库的内容。
//
// 与 writeDoc（文本那条）的三点不同，都是媒体的形状决定的：
//  1. **不切块**：块边界由时间给出（音频/视频每 30 秒一段、图片一整块），
//     文本那套「按字数切、带重叠」在波形与像素上没有意义。
//  2. **逐块嵌**：每段一次 EmbedMedia（编码器一次只吃一份媒体），不能像文本那样凑批；
//     代价是长视频慢，收益是每段的向量只由那一段决定，命中时能指到秒。
//  3. 嵌入器不支持媒体时返回 0 而不是错误：那是「本机没这能力」，不是这份文件坏了——
//     归类成 failed 会把整库状态打成 error，而文本那一半其实一篇都没错。
func (s *Service) writeMediaDoc(ctx context.Context, kbID string, doc *Doc, kind MediaKind, ext, path, hash string, hadPrev bool) (int, string, error) {
	me, why := s.mediaEmbedderWithReason()
	if me == nil {
		// 能力缺失：交给调用方记 skipped（原因写 why）。不是这份文件坏了，不该打成 failed。
		return 0, why, nil
	}
	chunks, err := prepareMedia(ctx, path, ext)
	if err != nil {
		return 0, "", err
	}
	if len(chunks) == 0 {
		return 0, "", nil
	}
	pts := make([]Point, 0, len(chunks))
	for _, c := range chunks {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		vec, verr := me.EmbedMedia(c.Input)
		if verr != nil {
			return 0, "", verr
		}
		dim := s.Embedder().Dim()
		if len(vec) != dim {
			return 0, "", fmt.Errorf("媒体嵌入返回维度不符：期望 %d，实得 %d", dim, len(vec))
		}
		pts = append(pts, Point{
			ID:     PointID(kbID, doc.ID, c.Idx),
			Vector: vec,
			Payload: Payload{KBID: kbID, DocID: doc.ID, SourcePath: doc.SourcePath,
				SourceName: doc.SourceName, ChunkIdx: c.Idx,
				Text:      MediaChunkLabel(kind, doc.SourceName, c.Start, c.End),
				Media:     mediaTag(kind, c.Start, c.End),
				UpdatedAt: mtimeNow()},
		})
	}
	if hadPrev {
		if _, err := s.Store().DeleteByDoc(ctx, kbID, doc.ID); err != nil {
			return 0, "", err
		}
	}
	if err := s.Store().Upsert(ctx, pts); err != nil {
		return 0, "", err
	}
	doc.ContentHash = hash
	doc.ChunkCount = len(pts)
	doc.Status = DocStatusOK
	doc.LastError = ""
	doc.IngestedAt = mtimeNow()
	if err := s.Meta().PutDoc(ctx, doc); err != nil {
		return 0, "", err
	}
	return len(pts), "", nil
}

// mediaTag 一块媒体的模态标记：图片恒为 "image"，音视频带时间范围（秒）。
func mediaTag(kind MediaKind, start, end int) string {
	if kind == MediaKindImage {
		return string(kind)
	}
	return fmt.Sprintf("%s@%d-%d", kind, start, end)
}

// failDoc 记一篇失败并把它从「已完成」里摘掉。
//
// 旧向量在这里**保留**：本轮没成功重灌，但上一轮的内容仍然召得回。
// 删掉它等于「一次解析失败就把这篇从知识库里抹了」，而失败原因可能只是那一分钟模型 OOM。
func (s *Service) failDoc(ctx context.Context, doc *Doc, err error, res *IngestResult) {
	doc.Status = DocStatusError
	doc.LastError = err.Error()
	res.Failed++
	if len(res.Errors) < 8 {
		res.Errors = append(res.Errors, doc.SourceName+": "+err.Error())
	}
	_ = s.Meta().PutDoc(ctx, doc)
}

// prune 删掉磁盘上已消失的文档（台账 + 向量）。
func (s *Service) prune(ctx context.Context, kbID string, seen map[string]bool, byID map[string]*Doc) (int, error) {
	n := 0
	for id := range byID {
		if seen[id] {
			continue
		}
		// manual 篇是面板「新增文档块」建出来的、磁盘上本来就没有文件——不能按「文件消失」剪掉，
		// 否则用户刚加的块下一次整目录扫描就被静默抹掉（见 Doc.Manual 与 schema 的 manual 列）。
		if byID[id].Manual {
			continue
		}
		if _, err := s.Store().DeleteByDoc(ctx, kbID, id); err != nil {
			return n, err
		}
		if err := s.Meta().DeleteDoc(ctx, id); err != nil {
			return n, err
		}
		// 磁盘上这份已消失的文档，它那份 PDF 整理「知识点全文」副本也没有存在的理由——一并清掉。
		removeRefinedSidecar(s, byID[id].ContentHash)
		n++
	}
	return n, nil
}

type foundFile struct {
	path string
	ext  string
	size int64
	hash string
}

// scan 走目录，返回白名单内的文件（含内容哈希）与「因超过大小上限被跳过」的个数。
//
// 哈希在这里就顺着读文件算掉：反正增量判定与解析都要这份字节，分两趟读会多一次 2MB 的 IO，
// 还可能读到中途被改过的文件（两次读之间它变了），哈希与正文就对不上了。
func (s *Service) scan(ctx context.Context, root string) ([]foundFile, int, error) {
	allow := map[string]bool{}
	for _, ext := range s.cfg.IncludeExts {
		if e := normExt(ext); e != "" {
			allow[e] = true
		}
	}
	var out []foundFile
	oversize := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			// 单个条目读不了（权限、坏软链）不中止整轮：记下来继续走，
			// 否则一个不可读的目录就让整个知识库灌不进去。
			return nil
		}
		if d.IsDir() {
			if path != root && skippedDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if !allow[ext] {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return nil
		}
		// 媒体走另一档上限（见 Config.MaxMediaBytes）：拿 2MB 的文本上限卡视频，
		// 症状不是「视频太大」而是白名单里躺着一批永远扫不进来的文件。
		limit := s.cfg.MaxFileBytes
		if IsMediaExt(ext) && s.cfg.MaxMediaBytes > 0 {
			limit = s.cfg.MaxMediaBytes
		}
		if limit <= 0 {
			limit = DefaultConfig().MaxFileBytes
		}
		if info.Size() > limit {
			oversize++
			return nil
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return nil
		}
		out = append(out, foundFile{path: path, ext: ext, size: info.Size(), hash: ContentHash(data)})
		return nil
	})
	if err != nil {
		return nil, oversize, fmt.Errorf("扫描目录失败 %s: %w", root, err)
	}
	// 稳定序：同一目录两次入库的处理顺序必须一致，否则「失败的前 8 条」每次不一样，
	// 用户复现不了，日志也对不上。
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, oversize, nil
}

// readTextFn readText 的接缝：Ingest 只认这个变量，包内测试换掉它就能在不造真 PDF 字节的前提下
// 量「.pdf 走知识点整理」这条分支（docproc 的 PDF 读取器要真文件，测试替身给不起）。
var readTextFn = readText

// readText 取一篇文档的正文。纯文本直接读，其余格式走 docproc（它产结构化 Markdown，不是扁平串）。
func readText(path, ext string) (string, error) {
	switch ext {
	case ".txt", ".md", ".markdown", ".csv", ".json", ".yaml", ".yml", ".log":
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	res, err := docproc.Default().Read(path, spi.ReadOptions{})
	if err != nil {
		return "", fmt.Errorf("文档解析失败: %w", err)
	}
	return res.Markdown, nil
}

// resolveDir 把源路径规范化成绝对路径并确认它是个目录。
func resolveDir(sourcePath string) (string, error) {
	p := strings.TrimSpace(sourcePath)
	if p == "" {
		return "", fmt.Errorf("知识库源目录未填写")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("知识库源目录路径无法解析: %s", p)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("知识库源目录读不到: %s（%v）", abs, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("知识库源目录不是目录: %s", abs)
	}
	return filepath.Clean(abs), nil
}

func mtimeNow() int64 { return time.Now().UnixMilli() }
