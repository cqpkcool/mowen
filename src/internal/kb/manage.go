package kb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 知识库管理面板（文档块 / 导入 / 检索测试三个 Tab）用到的那几样服务面。
//
// 单独成文件而不是塞进 service.go / upload.go：那两份的函数体被跨语言围栏按签名与语句顺序
// 逐行钉着（static_kb_upload_fence_test.go 拿 IngestUploadAt 的 needle 判「A 在 B 之前」），
// 在它们体内加方法等于给在飞的围栏递刀。这里的方法都是既有原语的组合，一条新机制都不引入。

// WithChunking 派生一份「只换切块参数」的服务句柄（共享台账、嵌入引擎与连接池）。
//
// 与 At() 同一套纪律：面板上那两枚滑块（每块最大字数 / 相邻重叠字数）改的是**这一份文档怎么切**，
// 不是再装配一个知识库。留各按哨兵值「不改」——maxChars<=0 保留本句柄的 ChunkChars，
// overlapChars<0 保留 ChunkOverlapChars（重叠 0 是合法值「不留重叠」，所以不能用 0 当哨兵）。
// 两枚都没改就返回接收者本身，不多造一份句柄。
//
// 为什么要真派生而不是在调用方各切一遍：入库走的是 ChunkText(text, s.cfg.ChunkChars, s.cfg.ChunkOverlapChars)，
// 只有把覆盖写进句柄的 cfg，面板灌进去的块数才与预览显示的一致——否则滑块就是「面板上能拖、拖了不生效」的假旋钮。
func (s *Service) WithChunking(maxChars, overlapChars int) *Service {
	if s == nil {
		return nil
	}
	cfg := s.cfg
	if maxChars > 0 {
		cfg.ChunkChars = maxChars
	}
	if overlapChars >= 0 {
		cfg.ChunkOverlapChars = overlapChars
	}
	if cfg.ChunkChars == s.cfg.ChunkChars && cfg.ChunkOverlapChars == s.cfg.ChunkOverlapChars {
		return s
	}
	return &Service{cfg: cfg, meta: s.meta, m: s.m}
}

// PreviewChunks 把一篇正文切成「入库会切成的那些块」，不落库、不连向量库（纯 CPU）。
//
// 缺省回落必须与入库同一条链：入库用 s.cfg.ChunkChars/ChunkOverlapChars（装配点那份，可能已被
// ai.kb.* 改过），所以这里留空时也回落到 s.cfg，而不是 ChunkText 内部的 DefaultConfig——
// 两者一旦不同，预览显示 N 块、真入库产出 M 块，就是这一族最恨的「账面 vs 实际对不上」。
// 传进来的 maxChars/overlapChars 用与 WithChunking 相同的哨兵（<=0 / <0＝用配置现值）。
func (s *Service) PreviewChunks(text string, maxChars, overlapChars int) []Chunk {
	cfg := s.Config()
	if maxChars <= 0 {
		maxChars = cfg.ChunkChars
	}
	if overlapChars < 0 {
		overlapChars = cfg.ChunkOverlapChars
	}
	return ChunkText(text, maxChars, overlapChars)
}

// DeleteDoc 删掉一篇文档：先删它的向量块，再删台账行，最后删掉目录下那份源文件，返回删掉的块数。
//
// 顺序与入库对称（先向量后台账）：反过来若先删台账、向量删除失败，这篇在向量库里还剩一批
// 「没有台账指向」的孤儿块，会被召回却对不出出处——正是增量链一路在消灭的形态。向量删成功后
// 台账才动，中途失败则整篇还在、可原样重试。
//
// 2026-10-11 用户裁定（面板截图批注「删除时需要删除对应向量数据及目录下的文档」）：
// 盘上那份源文件也归这次删除管——否则下一次整目录扫描会把这一篇原样灌回来，删除等于白删。
// 文件那步排在台账之后（三处里最末）：前两处成账后再动盘；它自己失败不连坐这次删除
// （返回值仍是成功的块数，盘上还剩什么由 DocOnDisk 如实说话——handler 的 rescanWillRestore
// 沿用同一枚判据，删除链上没有第二个「在不在」的出处）。能不能删由 removeDocSourceFile 把门。
func (s *Service) DeleteDoc(ctx context.Context, kbID, docID string) (int, error) {
	if strings.TrimSpace(kbID) == "" || strings.TrimSpace(docID) == "" {
		return 0, fmt.Errorf("删除被拒：kbId 与 docId 都不能为空（空 docId 等于整库删除的形状）")
	}
	if s.meta == nil {
		return 0, Unavailable("知识库台账未装配（数据库连接缺失），无法删除文档")
	}
	if ok, why := s.Store().Available(); !ok {
		return 0, Unavailable("%s", why)
	}
	// 盘上那一步要先拿到两样东西：这一篇的源路径（台账现值）与库源目录（包含判据的根）。
	// 都在动手删之前取——台账行删掉之后就问不到了。
	doc, root := s.deleteTarget(ctx, kbID, docID)
	n, err := s.Store().DeleteByDoc(ctx, kbID, docID)
	if err != nil {
		return 0, err
	}
	if err := s.Meta().DeleteDoc(ctx, docID); err != nil {
		return n, err
	}
	// 连同这份 PDF 整理出来的「知识点全文」副本一起清掉（sidecar 按原文哈希命名），否则磁盘上
	// 永远留着一份指不到任何文档的孤儿文件。失败静默：主删除已经成账，预览副本丢了不致命。
	// doc 可能为 nil（deleteTarget 在台账里点名不到这一篇时返回 nil，删除照走）——那一步与下面
	// 盘上那步同一口径判空，不能直接取字段。
	if doc != nil {
		removeRefinedSidecar(s, doc.ContentHash)
	}
	// 删完把库行的篇数/块数按台账现值刷一遍：不刷的话库行还停在「上次入库」的计数上，
	// 面板顶部的「共 N 块」与下面的列表就会当场对不上。
	_ = s.refreshBaseCounts(ctx, kbID)
	// manual 篇磁盘上没有源文件（Doc.Manual 的唯一读者本是扫描剪枝，这里同口径豁免）。
	if doc != nil && !doc.Manual {
		removeDocSourceFile(root, doc.SourcePath)
	}
	return n, nil
}

// deleteTarget 删除前点名这一篇：台账行（拿 SourcePath）与库行的源目录（包含判据的根，绝对化）。
// 两者任取不到都返回 nil/空——删除照走（向量与台账不缺这两样），只是盘上那步没有目标或无法验证。
func (s *Service) deleteTarget(ctx context.Context, kbID, docID string) (*Doc, string) {
	var doc *Doc
	if docs, err := s.Meta().ListDocs(ctx, kbID); err == nil {
		for _, d := range docs {
			if d.ID == docID {
				doc = d
				break
			}
		}
	}
	var root string
	if base, err := s.Meta().GetBase(ctx, kbID); err == nil && base != nil {
		if p := strings.TrimSpace(base.SourcePath); p != "" {
			if abs, err := filepath.Abs(p); err == nil {
				root = abs
			}
		}
	}
	return doc, root
}

// removeDocSourceFile 删掉一篇的盘上源文件（2026-10-11 用户裁定随逐篇删除一起走）。
//
// 三道门，一道都不少：
//   1. 路径必须落在库源目录之内（Rel 判含，且不是目录本身）——台账值被改坏时不能顺着
//      删到目录外的别的文件；根取不到（无法验证包含）一律不删；
//   2. manual 篇由调用方豁免（DeleteDoc 里判 doc.Manual）——它们是面板「新增文档块」
//      建出来的，磁盘上没有源文件；
//   3. 只删普通文件（os.Stat 的 IsDir 拦一道）。
// 失败一律静默返回 false：向量与台账已经成账，这里报错只会把一次成功的删除说成失败；
// 盘上还剩什么由 DocOnDisk（与扫描侧同一个判据）如实说话，面板那句 rescanWillRestore 照旧亮。
func removeDocSourceFile(root, sourcePath string) bool {
	p := strings.TrimSpace(sourcePath)
	if p == "" || root == "" {
		return false
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	st, err := os.Stat(abs)
	if err != nil || st.IsDir() {
		return false
	}
	return os.Remove(abs) == nil
}

// PreviewableMediaPath 算出一篇文档「能不能、以哪条绝对路径」给浏览器做媒体预览
// （2026-10-11 用户裁定：检索测试命中图片时，卡片右端要出缩略图、点击可放大；
//  2026-10-11 追加：音频/视频命中也走同一条地址，用 <audio>/<video> 直接播放）。
//
// 四道门与删除链 removeDocSourceFile 同源（一份判据两处用，不许各解各的）：
//   1. manual 篇没有源文件（面板「新增文档块」建出来的）——没有可预览的东西；
//   2. 路径必须落在库源目录之内（Rel 判含，且不是目录本身）——台账值被改坏时
//      不能顺着把目录外的任意文件递给浏览器（那是任意文件读取）；
//   3. 扩展名必须是图片/音频/视频（文本与其他类型没有预览意义）；
//   4. 盘上得真是一枚普通文件（入库后被人删了/挪了，如实报没有）。
// 根取不到（base.SourcePath 空）同样拒——无法验证包含就不递，宁可不预览。
// 错误全部带人话原话：handler 原样递给面板，不给「预览失败」这种空话。
func PreviewableMediaPath(root string, doc *Doc) (string, error) {
	if doc == nil {
		return "", fmt.Errorf("台账里没有这一篇，无法预览")
	}
	if doc.Manual {
		return "", fmt.Errorf("「%s」是面板手工建的篇，磁盘上没有源文件可预览", doc.SourceName)
	}
	p := strings.TrimSpace(doc.SourcePath)
	if p == "" {
		return "", fmt.Errorf("这一篇没有登记源文件路径，无法预览")
	}
	r := strings.TrimSpace(root)
	if r == "" {
		return "", fmt.Errorf("这个库没有登记源目录，无法验证文件位置，拒绝预览")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("源文件路径无法解析：%s", p)
	}
	rootAbs, err := filepath.Abs(r)
	if err != nil {
		return "", fmt.Errorf("库源目录无法解析：%s", r)
	}
	rel, err := filepath.Rel(rootAbs, abs)
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("源文件不在库源目录之内，拒绝预览：%s", doc.SourceName)
	}
	// 图片/音频/视频三种模态才给预览；其余扩展名（包括文本）没有预览意义。
	kind := MediaKindOf(filepath.Ext(abs))
	if kind != MediaKindImage && kind != MediaKindAudio && kind != MediaKindVideo {
		return "", fmt.Errorf("只支持图片、音频、视频预览：%s", doc.SourceName)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("源文件已不在盘上（可能被移动或删除）：%s", doc.SourceName)
	}
	if st.IsDir() {
		return "", fmt.Errorf("登记的源路径是一枚目录，无法预览")
	}
	return abs, nil
}

// removeRefinedSidecar 删掉一篇文档对应的知识点整理 sidecar（<DataRoot>/kb-refine/<hash>.md）。
//
// 与 DeleteDoc / prune 同一条删除链：删文档时这份「给人预览用的整理全文副本」一并清掉，否则磁盘上
// 永远留着一份指不到任何文档的孤儿文件。数据根取不到（无 DataRoot）或哈希为空时静默跳过——
// 那一篇本来就没落过 sidecar。sidecar 按**原文**哈希命名，两份内容相同的 PDF 会共用同一份；
// 这里只做「删文档就清掉它的副本」，不去跨文档判引用计数（整理结果是可重建的预览副本，
// 极端情况下另一篇同内容 PDF 的预览要等它下次重灌才回来，不影响主链路）。
func removeRefinedSidecar(s *Service, hash string) {
	if s == nil || strings.TrimSpace(hash) == "" || strings.TrimSpace(s.cfg.DataRoot) == "" {
		return
	}
	_ = os.Remove(refinedPath(s.cfg.DataRoot, hash))
}

// refreshBaseCounts 用台账现存文档重算库行的 doc_count/chunk_count，其余列（status/last_error/
// ingested_at/server_url）原样保留——UpdateBaseProgress 会整列覆盖，所以先读回再回写。
// 库行不存在时静默返回（没什么可刷的；调用方刚删的这篇本来就可能属于一个已被删掉的库）。
func (s *Service) refreshBaseCounts(ctx context.Context, kbID string) error {
	base, err := s.Meta().GetBase(ctx, kbID)
	if err != nil || base == nil {
		return err
	}
	docs, err := s.Meta().ListDocs(ctx, kbID)
	if err != nil {
		return err
	}
	chunks := 0
	for _, d := range docs {
		chunks += d.ChunkCount
	}
	return s.Meta().UpdateBaseProgress(ctx, kbID, base.Status, len(docs), chunks, base.LastError, base.IngestedAt)
}

// SearchAt 带「向量库地址覆写」的检索：寻址只经 At() 一处生效（与写侧同一条纪律）。
// 面板检索必须打这篇向量真正落在的那台，否则就是「列表面板灌进 A 台、这里查 B 台」的零召回。
func (s *Service) SearchAt(ctx context.Context, kbID, query string, topK int, minScore float64, serverURLOverride string) ([]Hit, error) {
	return s.At(serverURLOverride).Search(ctx, kbID, query, topK, minScore)
}

// SearchAnyScore 是「这一趟显式不设相似度下限」的哨兵值，由 Search 认。
//
// 为什么需要单独一枚哨兵而不是直接用 0：核心里 0 的语义一直是「没填，用配置现值 DefaultMinScore」
// （画布节点上那格留空就走这条）。而面板的「最低相似度」滑块**能拖到 0.00**，那一档说的是
// 「一条都不滤」。两件事共用一个数就是假旋钮——用户把滑块拉到最左，实际拿到的却是 0.7 的门槛，
// 症状是「明明灌进去了，检索测试还是召不回」。
const SearchAnyScore = -1

// SearchFloor 把「这格有没有填、填的是几」收成 Search 认的那一枚。
//
// present 来自请求体里那一枚键在不在（jsonx 的 Has），不是「值是不是零」——
// 用后者判就会把用户显式拖到 0 的那一档读成没填。
// v<=0 时（滑块最左）换成 SearchAnyScore；负数一并归到那一档，因为门槛没有负数语义。
func SearchFloor(present bool, v float64) float64 {
	if !present {
		return 0
	}
	if v <= 0 {
		return SearchAnyScore
	}
	return v
}

// DocChunks 逐块读回一篇的块正文（面板「文档块」那一格正文的唯一来源）。
//
// 只经向量库读、不去 SQLite 找：块正文全仓只有一份，落在 Qdrant 的 payload 里（见 meta.go 顶部）。
// 台账那边补一列 text 就是第二个账本，症状是「面板显示的块正文与节点召回的块正文不是同一份」。
func (s *Service) DocChunks(ctx context.Context, kbID, docID, serverURLOverride string) ([]Point, error) {
	svc := s.At(serverURLOverride)
	if strings.TrimSpace(kbID) == "" || strings.TrimSpace(docID) == "" {
		return nil, fmt.Errorf("逐块读取被拒：kbId 与 docId 都不能为空")
	}
	if ok, why := svc.Store().Available(); !ok {
		return nil, Unavailable("%s", why)
	}
	return svc.Store().ListByDoc(ctx, kbID, docID)
}

// PastedDocName 把面板「文档标题」那一格收成一份文件的文件名：没写扩展名时补 .md。
//
// 这里刻意**不做净化**——SafeUploadName 是全仓唯一那一道（见 upload.go 头部），在这一头再净化一遍
// 就有两套判据，而后一处会静默覆盖前一处的判断。标题里真带了路径、或撞上 Windows 保留设备名时，
// 走的是同一条路：planUploads 那一头整批退回并点名是哪一枚、为什么。一处判、一处报。
//
// 扩展名交给白名单判（同一份 ai.kb.includeExts）：用户把 .md 从清单里去掉时，粘贴那一份应该
// 被明确退回，而不是在这里悄悄换成一个「肯定收」的扩展名——后者就是第二个出处。
func PastedDocName(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return ""
	}
	if filepath.Ext(t) == "" {
		return t + ".md"
	}
	return t
}

// DocOnDisk 台账里记着的那条路径此刻在不在磁盘上。
//
// 判「下次扫描会不会把它灌回来」用的就是这一枚（与扫描侧同一个判据：文件在不在，不是内容变没变）。
// 放核心层而不是让 handler 自己 os.Stat：两条「读盘」的链一旦各有判据，
// 就会出现面板说「还在盘上」而扫描侧认它没了。
func DocOnDisk(sourcePath string) bool {
	p := strings.TrimSpace(sourcePath)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// DeleteDocAt 带地址覆写的逐篇删除（与 SearchAt 同一寻址纪律）。
func (s *Service) DeleteDocAt(ctx context.Context, kbID, docID, serverURLOverride string) (int, error) {
	return s.At(serverURLOverride).DeleteDoc(ctx, kbID, docID)
}

// IngestUploadChunked 上传入库的「带切块参数」版本：把面板两枚滑块经 WithChunking 派生的句柄
// 交给既有那条 IngestUploadAt 链（落盘 + 整目录增量都不变，只是这次切块按覆盖后的参数）。
// 增量语义下覆盖只作用到本轮真被重灌的那几篇（新上传的、内容变了的），没变的篇目沿用旧向量——
// 这正是「改滑块只影响这一批新灌的」该有的形状，不会把整库悄悄重嵌。
func (s *Service) IngestUploadChunked(ctx context.Context, workerID, name, sourcePath, serverURLOverride string,
	files []UploadedFile, maxChars, overlapChars int) (*UploadResult, error) {
	return s.WithChunking(maxChars, overlapChars).IngestUploadAt(ctx, workerID, name, sourcePath, serverURLOverride, files)
}
