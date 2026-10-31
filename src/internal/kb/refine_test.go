package kb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// PDF 知识点整理（refine.go）的核心层判点。
//
// 2026-10-22 用户裁定：「如果上传的是 pdf，调用大模型来把 pdf 整理成知识点才入向量库。」
// 这族判点全部住在 package kb 而不是 handler：整理发生在 Ingest 的文本路径上，
// handler 只是透传，行为用例在那里只能验到「参数递下去了」，验不到下面四条口径——
//  ① .pdf 一律先经 LLM 整理，向量库里躺着的是知识点，不是 PDF 文本层的原样正文；
//  ② 整理失败（模型没配 / 调不通 / 没吐知识点）该篇记 failed 且**不**回退成原文入库；
//  ③ 内容哈希没变的 PDF 走增量短路，第二轮不再调一次模型（不重复花钱）；
//  ④ 长文按段整理再拼接，段数封顶时产出里如实注明截断。
//
// 真 PDF 字节给不起：docproc 的 PDF 读取器要真文件，而这里要量的只是「.pdf 走整理」
// 这条分支，所以 Ingest 只认 readTextFn 变量，测试把它换成按扩展名分流的替身。

// fakeRefineChat 整理用的模型替身：记录每次请求，按脚本吐内容，可指定第几次调用失败。
type fakeRefineChat struct {
	reqs   []*model.ChatRequest
	say    []string // 第 i 次调用的返回内容；调用次数超出后重复最后一条
	failAt int      // 第几次调用返回错误（1 起），0＝永不失败
	err    error
}

func (f *fakeRefineChat) Chat(req *model.ChatRequest) (*model.ChatResponse, error) {
	f.reqs = append(f.reqs, req)
	if f.failAt == len(f.reqs) && f.err != nil {
		return nil, f.err
	}
	i := len(f.reqs) - 1
	if i >= len(f.say) {
		i = len(f.say) - 1
	}
	if i < 0 {
		return &model.ChatResponse{}, nil
	}
	return &model.ChatResponse{Content: f.say[i]}, nil
}

// pdfFixture 目录里放一篇 md + 一篇 pdf，readTextFn 按扩展名分流：.pdf 返回假正文，
// 其余走真实现。返回恢复函数与 pdf 的假正文标记。
func pdfFixture(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, dir, "a.md", para("甲", 4))
	writeFile(t, dir, "b.pdf", "%PDF-1.4 fake bytes (never parsed)")
	old := readTextFn
	readTextFn = func(path, ext string) (string, error) {
		if ext == ".pdf" {
			return "原始PDF正文第一段。\n\n原始PDF正文第二段。", nil
		}
		return old(path, ext)
	}
	t.Cleanup(func() { readTextFn = old })
}

func pdfDocID(t *testing.T, m Meta, kbID string) string {
	t.Helper()
	docs, err := m.ListDocs(context.Background(), kbID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if d.SourceName == "b.pdf" {
			return d.ID
		}
	}
	t.Fatal("台账里找不到 b.pdf")
	return ""
}

// 判第 ① 条：.pdf 经 LLM 整理后入库，向量库里只有知识点、没有原文。
func TestIngestPDFRefinesThroughLLM(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	pdfFixture(t, dir)
	svc, _, st, m := newIngestService(t, ingestConfig())
	fc := &fakeRefineChat{say: []string{"- 知识点甲\n- 知识点乙"}}
	svc.m.refineChatOverride = fc

	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("入库失败: %v", err)
	}
	if res.Failed != 0 || res.Added != 2 {
		t.Fatalf("账面不对：failed=%d added=%d（期望 0/2），errors=%v", res.Failed, res.Added, res.Errors)
	}
	docID := pdfDocID(t, m, base.ID)
	pts, err := st.ListByDoc(ctx, base.ID, docID)
	if err != nil || len(pts) == 0 {
		t.Fatalf("b.pdf 应有入库块：n=%d err=%v", len(pts), err)
	}
	for _, p := range pts {
		if strings.Contains(p.Payload.Text, "原始PDF正文") {
			t.Errorf("向量库里出现了 PDF 原样正文（块 %d）——原文不进库这条口径被打破", p.Payload.ChunkIdx)
		}
	}
	joined := ""
	for _, p := range pts {
		joined += p.Payload.Text
	}
	if !strings.Contains(joined, "知识点甲") || !strings.Contains(joined, "知识点乙") {
		t.Errorf("向量库里找不到整理出的知识点：%q", joined)
	}
	// 模型侧：恰好一次调用，系统提示点名「知识点」，用户消息带着原文与文档名。
	if len(fc.reqs) != 1 {
		t.Fatalf("模型调用次数 = %d，期望 1（短文不分段）", len(fc.reqs))
	}
	req := fc.reqs[0]
	if len(req.Messages) != 2 || req.Messages[0].Role != "system" || !strings.Contains(req.Messages[0].Content, "知识点") {
		t.Errorf("系统提示不对：%+v", req.Messages)
	}
	if !strings.Contains(req.Messages[1].Content, "b.pdf") || !strings.Contains(req.Messages[1].Content, "原始PDF正文第一段") {
		t.Errorf("用户消息没带上文档名或原文：%q", req.Messages[1].Content)
	}
	// md 那篇不走整理：它没有任何模型调用可蹭（调用总数已在上面钉成 1）。
}

// 判第 ② 条（模型侧失败）：该篇记 failed，原文与知识点都不进向量库，md 照常入库。
func TestIngestPDFRefineFailureDoesNotIngestRaw(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	pdfFixture(t, dir)
	svc, _, st, m := newIngestService(t, ingestConfig())
	fc := &fakeRefineChat{failAt: 1, err: errors.New("连接超时")}
	svc.m.refineChatOverride = fc

	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("入库主流程不应失败: %v", err)
	}
	if res.Failed != 1 || len(res.Errors) != 1 {
		t.Fatalf("failed=%d errors=%v，期望恰好 1 条", res.Failed, res.Errors)
	}
	if !strings.Contains(res.Errors[0], "b.pdf") || !strings.Contains(res.Errors[0], "连接超时") {
		t.Errorf("失败原因没带上文件名与根因：%q", res.Errors[0])
	}
	docID := pdfDocID(t, m, base.ID)
	if pts, _ := st.ListByDoc(ctx, base.ID, docID); len(pts) != 0 {
		t.Errorf("整理失败的 PDF 不该有任何入库块，实得 %d 块（回退成原文入库了）", len(pts))
	}
	if d := docByID(t, m, base.ID, docID); d == nil || d.Status != DocStatusError {
		t.Errorf("台账状态应为 error：%+v", d)
	}
	// md 那篇不受牵连：失败是逐篇的，不是整轮的。
	if res.Added != 1 {
		t.Errorf("md 应照常入库：added=%d，期望 1", res.Added)
	}
}

// 判第 ② 条（模型没配）：人话原因进台账，绝不静默回退成原文。
func TestIngestPDFWithoutModelFailsWithReason(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	pdfFixture(t, dir)
	svc, _, st, m := newIngestService(t, ingestConfig())
	// 不注入替身也不注入出处：生产里「设置页没配全局默认模型」就是这一格全空。
	svc.m.refineModelFn = nil

	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("入库主流程不应失败: %v", err)
	}
	if res.Failed != 1 {
		t.Fatalf("failed=%d，期望 1", res.Failed)
	}
	if !strings.Contains(res.Errors[0], "全局默认模型") {
		t.Errorf("失败原因应指到「全局默认模型未配置」：%q", res.Errors[0])
	}
	docID := pdfDocID(t, m, base.ID)
	if pts, _ := st.ListByDoc(ctx, base.ID, docID); len(pts) != 0 {
		t.Errorf("没配模型时 PDF 不该有任何入库块，实得 %d 块", len(pts))
	}
}

// mangledPDFText 造一段「字形编号被当字节吐出来」的 PDF 正文。
//
// 形状照实测样本（一份 Type3 子集字体、ToUnicode 没取到的中文简历 PDF）：可读字符里
// 混着控制字符与 C1 区码位，噪声占比约五成。真样本字节进不了单测（docproc 的 PDF 读取器
// 要真文件），但判据只认字符构成，所以造出来的这一段与真样本在判据眼里是同一类。
func mangledPDFText() string {
	var b strings.Builder
	for i := 0; i < 120; i++ {
		switch i % 10 {
		case 0, 1, 2:
			b.WriteRune(rune(0x01 + i%0x1a)) // 控制字符：噪声
		case 3, 4, 5:
			b.WriteRune(rune(0x80 + i%0x20)) // C1 区码位：噪声
		default:
			b.WriteRune(rune('A' + i%26)) // 可读
		}
	}
	return b.String()
}

// 判乱码守卫：字体解码失败的 PDF（正文非空但全是字形编号）既不送大模型整理，也不切块入库。
//
// 这两件事一件都不能做——送整理会让模型把噪声编成「汉字都对、语义为零」的知识点（看起来像内容，
// 比空着更难发现）；切块入库则让向量库里从此躺着一批检索得到却读不懂的块。
// 顺带钉住：它记 skipped 而不是 failed（不是这份文件坏了，是这一轮取不到字），
// 且 md 那篇不受牵连。
func TestIngestPDFMangledTextSkipsRefine(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "a.md", para("甲", 4))
	writeFile(t, dir, "b.pdf", "%PDF-1.4 fake bytes (never parsed)")
	old := readTextFn
	readTextFn = func(path, ext string) (string, error) {
		if ext == ".pdf" {
			return mangledPDFText(), nil
		}
		return old(path, ext)
	}
	t.Cleanup(func() { readTextFn = old })

	svc, _, st, m := newIngestService(t, ingestConfig())
	fc := &fakeRefineChat{say: []string{"- 知识点甲"}}
	svc.m.refineChatOverride = fc

	base, res, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("入库主流程不应失败: %v", err)
	}
	if len(fc.reqs) != 0 {
		t.Errorf("乱码 PDF 被送进大模型整理了 %d 次——噪声会变成读得通却没有事实的知识点", len(fc.reqs))
	}
	if res.Failed != 0 {
		t.Errorf("乱码不是「这份文件坏了」，不该记 failed：failed=%d errors=%v", res.Failed, res.Errors)
	}
	if res.Skipped != 1 {
		t.Fatalf("skipped=%d，期望 1（只有那篇乱码 PDF）", res.Skipped)
	}
	docID := pdfDocID(t, m, base.ID)
	d := docByID(t, m, base.ID, docID)
	if d == nil || d.Status != DocStatusSkipped {
		t.Fatalf("台账状态应为 skipped：%+v", d)
	}
	if !strings.Contains(d.LastError, spi.MangledTextReason) {
		t.Errorf("台账原因没点名根因（用户据此判断该换带文本层的 PDF 还是该接 OCR）：%q", d.LastError)
	}
	if pts, _ := st.ListByDoc(ctx, base.ID, docID); len(pts) != 0 {
		t.Errorf("乱码 PDF 不该有任何入库块，实得 %d 块", len(pts))
	}
	if res.Added != 1 {
		t.Errorf("md 应照常入库：added=%d，期望 1", res.Added)
	}
}

// 判第 ③ 条：内容哈希没变，第二轮不再调一次模型。
func TestIngestPDFUnchangedSkipsLLM(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	pdfFixture(t, dir)
	svc, _, _, _ := newIngestService(t, ingestConfig())
	fc := &fakeRefineChat{say: []string{"- 知识点甲"}}
	svc.m.refineChatOverride = fc

	if _, _, err := svc.Ingest(ctx, "w1", "文档库", dir); err != nil {
		t.Fatal(err)
	}
	if n := len(fc.reqs); n != 1 {
		t.Fatalf("第一轮模型调用 = %d，期望 1", n)
	}
	if _, res, err := svc.Ingest(ctx, "w1", "文档库", dir); err != nil || res.Unchanged != 2 {
		t.Fatalf("第二轮增量判定不对：unchanged=%d err=%v，期望 2 篇全部 unchanged", res.Unchanged, err)
	}
	if n := len(fc.reqs); n != 1 {
		t.Errorf("第二轮又调了 %d 次模型——哈希短路没盖住整理这一步，PDF 没变也重复花钱", n-1)
	}
}

// 判第 ④ 条：长文分段整理拼接；段数封顶时如实注明截断。
func TestRefineLongTextSegmentsAndCap(t *testing.T) {
	ctx := context.Background()
	// 每段 6 字 + 空行，拼出 3 个自然段：segRunes=10 时按段落边界切成 3 段。
	text := strings.Repeat("内容甲乙。\n\n", 3)
	fc := &fakeRefineChat{say: []string{"- 一", "- 二", "- 三"}}
	got, err := refineTextWithLimits(ctx, fc, "m", "文档.pdf", text, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(fc.reqs) != 3 {
		t.Fatalf("模型调用 = %d 次，期望 3（每段一次）", len(fc.reqs))
	}
	if want := "- 一\n\n- 二\n\n- 三"; got != want {
		t.Errorf("拼接结果 = %q，期望 %q（各段产出以空行相连）", got, want)
	}
	for i, req := range fc.reqs {
		if !strings.Contains(req.Messages[1].Content, fmt.Sprintf("第 %d/3 段", i+1)) {
			t.Errorf("第 %d 次调用的用户消息没标段序：%q", i+1, req.Messages[1].Content)
		}
	}

	// 封顶：maxSegs=2 时只整理前 2 段，产出尾部注明截断。
	fc2 := &fakeRefineChat{say: []string{"- 一", "- 二"}}
	got2, err := refineTextWithLimits(ctx, fc2, "m", "文档.pdf", text, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(fc2.reqs) != 2 {
		t.Fatalf("封顶后模型调用 = %d 次，期望 2", len(fc2.reqs))
	}
	if !strings.Contains(got2, "仅整理了前 2 段") {
		t.Errorf("封顶产出没注明截断：%q", got2)
	}
}

// 分段函数本身：优先段落边界、找不到就硬切、绝不原地打转。
func TestSplitRefineSegments(t *testing.T) {
	// 有空行：在边界断开。
	segs := splitRefineSegments("AAAAAA\n\nBBBBBB\n\nCCCCCC", 10)
	if len(segs) != 3 || segs[0] != "AAAAAA" || segs[1] != "BBBBBB" || segs[2] != "CCCCCC" {
		t.Errorf("段落边界切分不对：%q", segs)
	}
	// 无空行：硬切，每段长度受控且拼回去等于原文。
	long := strings.Repeat("字", 25)
	segs2 := splitRefineSegments(long, 10)
	if len(segs2) != 3 {
		t.Fatalf("硬切段数 = %d，期望 3", len(segs2))
	}
	if got := strings.Join(segs2, ""); got != long {
		t.Errorf("硬切丢字：拼回 = %d 字，原文 25 字", len([]rune(got)))
	}
	// 短文不分段。
	if s := splitRefineSegments("短文", 10); len(s) != 1 || s[0] != "短文" {
		t.Errorf("短文不该分段：%q", s)
	}
	// 空文本返回 nil（调用方据此走空正文口径）。
	if s := splitRefineSegments("  \n ", 10); s != nil {
		t.Errorf("空文本应返回 nil：%q", s)
	}
}

// ───────────────── 整理结果 sidecar（面板「知识点整理」预览的正文来源） ─────────────────
//
// 2026-10-22：整理出的知识点全文要能在「导入文档」面板里直接看，所以它落盘成
// <DataRoot>/kb-refine/<原文内容哈希>.md。这一族判点钉三件事——
//  ① 入库成功那一篇的整理全文真的落了盘，且「按 docID 查台账取 hash → 读文件」能读到同一份；
//  ② 删掉这一篇时那份副本一并清（否则磁盘上永远躺着指不到任何文档的孤儿）；
//  ③ 没有 sidecar（非 PDF / 整理没跑 / 文件被清）时预览回空串而不是报错。
//
// 为什么要走真文件：这条链的三个断点（写入时的 hash 用错、读取时查台账查错、删除时漏清）
// 在内存替身上各绿各的，只有真把文件写出来再按 docID 读回，才能量到「写的那把 key 与读的那把 key 是同一把」。

// sidecarIngest 跑一次「一篇 md + 一篇 pdf」的入库，返回服务、库行、pdf 的 docID 与配置（含 DataRoot）。
func sidecarIngest(t *testing.T) (*Service, string, string, Config, string) {
	t.Helper()
	dir := t.TempDir()
	pdfFixture(t, dir)
	cfg := ingestConfig()
	cfg.DataRoot = t.TempDir()
	svc, _, _, m := newIngestService(t, cfg)
	svc.m.refineChatOverride = &fakeRefineChat{say: []string{"- 知识点甲\n- 知识点乙"}}
	base, _, err := svc.Ingest(context.Background(), "w1", "文档库", dir)
	if err != nil {
		t.Fatalf("入库失败: %v", err)
	}
	docID := pdfDocID(t, m, base.ID)
	doc := docByID(t, m, base.ID, docID)
	if doc == nil || doc.ContentHash == "" {
		t.Fatalf("入库后台账里应有这篇 pdf 的内容哈希：%+v", doc)
	}
	return svc, base.ID, docID, cfg, doc.ContentHash
}

// 判第 ① 条：整理全文真落了盘，且面板读口按 docID 读到的是同一份。
func TestIngestPDFWritesRefinedSidecar(t *testing.T) {
	svc, kbID, docID, cfg, hash := sidecarIngest(t)
	path := refinedPath(cfg.DataRoot, hash)
	// 文件名必须是**原文**内容哈希：与台账那一列同一个 key，读侧才指得到。
	if !strings.HasSuffix(path, string(os.PathSeparator)+hash+".md") {
		t.Fatalf("sidecar 文件名不是 <原文哈希>.md：%s", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("整理结果没落盘（%s）：%v", path, err)
	}
	if !strings.Contains(string(b), "知识点甲") || !strings.Contains(string(b), "知识点乙") {
		t.Errorf("落盘内容不是整理结果：%q", string(b))
	}
	// 面板读口：只给 docID（哈希由它自己查台账取），回来的是同一份。
	got, err := svc.RefinedKnowledgePoints(context.Background(), kbID, docID, "")
	if err != nil {
		t.Fatalf("读知识点报错: %v", err)
	}
	if got != string(b) {
		t.Errorf("读口与落盘不是同一份：读口 %d 字、文件 %d 字", len(got), len(b))
	}
	// md 那篇不该有 sidecar：整理只在 PDF 分支上发生。
	docs, _ := svc.Meta().ListDocs(context.Background(), kbID)
	for _, d := range docs {
		if d.SourceName == "a.md" && d.ContentHash != "" {
			if _, err := os.Stat(refinedPath(cfg.DataRoot, d.ContentHash)); err == nil {
				t.Errorf("md 那篇也落了一份整理结果（非 PDF 不该走整理）：%s", d.SourceName)
			}
		}
	}
}

// 判第 ② 条：删掉这一篇，那份副本一并清掉。
func TestRefinedSidecarRemovedWithDoc(t *testing.T) {
	svc, kbID, docID, cfg, hash := sidecarIngest(t)
	path := refinedPath(cfg.DataRoot, hash)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("前置失败：sidecar 应已落盘（%s）：%v", path, err)
	}
	if _, err := svc.DeleteDoc(context.Background(), kbID, docID); err != nil {
		t.Fatalf("删除文档失败: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("删除文档后 sidecar 还在（孤儿文件）：%v", err)
	}
	// 删完再读预览：台账里已没有这一篇 → 空串 + 无错（不是「读取失败」）。
	got, err := svc.RefinedKnowledgePoints(context.Background(), kbID, docID, "")
	if err != nil {
		t.Fatalf("删除后读预览不该报错: %v", err)
	}
	if got != "" {
		t.Errorf("删除后仍读到 %d 字知识点", len(got))
	}
}

// 判第 ③ 条：没有 sidecar 的三种情形都回空串（不报错），以及写侧的两道入参闸。
func TestRefinedKnowledgePointsEmptyAndWriteGuards(t *testing.T) {
	ctx := context.Background()
	cfg := ingestConfig()
	cfg.DataRoot = t.TempDir()
	svc, _, _, _ := newIngestService(t, cfg)

	// 台账里根本没有这一篇。
	if got, err := svc.RefinedKnowledgePoints(ctx, "kb-x", "doc-nope", ""); err != nil || got != "" {
		t.Errorf("查不到这篇应回空串且无错：got=%q err=%v", got, err)
	}
	// 缺参：空 kbId / docId 是「读整库」的形状，必须拒。
	if _, err := svc.RefinedKnowledgePoints(ctx, "", "doc-1", ""); err == nil {
		t.Error("空 kbId 应报错")
	}
	if _, err := svc.RefinedKnowledgePoints(ctx, "kb-1", "", ""); err == nil {
		t.Error("空 docId 应报错")
	}
	// 写侧两道闸：哈希为空、数据根为空都写不进去（也不能静默写到一个叫 .md 的文件里）。
	if err := svc.writeRefined("正文", ""); err == nil {
		t.Error("空哈希应拒绝落盘")
	}
	noRoot := ingestConfig()
	noRoot.DataRoot = ""
	svcNoRoot, _, _, _ := newIngestService(t, noRoot)
	if err := svcNoRoot.writeRefined("正文", "abc"); err == nil {
		t.Error("无数据根应拒绝落盘")
	}
	// 读侧同口径：空哈希直接回空串（不去拼一个叫 .md 的路径）。
	if got, err := svc.ReadRefined(""); err != nil || got != "" {
		t.Errorf("空哈希读回应为空串且无错：got=%q err=%v", got, err)
	}
}
