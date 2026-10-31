package impl

// pdf_to_markdown 的判据：function calling 版本的 PDF→Markdown。
//
// 钉三件事：
//  ① 分段口径——每 5 页一段送模型，段与段按页序合并（少一段或并错序，
//     模型拿到的就是缺页 / 乱页的文档，而它看不出来）；
//  ② 附件 id 解析——越界 id 必须被拒（uploads 目录在工作区之外，这道闸是唯一防线）；
//  ③ 退路——没有模型 / 扫描件 / 非 PDF 都回**可读的说明**而不是抛错，
//     模型要能据此告诉用户「现在做不了，为什么」。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// writeToolPDF 造一份 n 页、每页一段文本流的 PDF（与 web/handler 的夹具同形：
// xref 偏移必须逐字节算准，现造而不放二进制样本）。
func writeToolPDF(t *testing.T, name string, streams ...string) string {
	t.Helper()
	n := len(streams)
	pageBase := 3 + n
	var objs []string
	kids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		kids = append(kids, fmt.Sprintf("%d 0 R", 3+i))
	}
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>")
	objs = append(objs, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	for i := 0; i < n; i++ {
		objs = append(objs, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R "+
				"/Resources << /Font << /F1 %d 0 R >> >> >>", pageBase+i, pageBase+n))
	}
	for _, s := range streams {
		objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s), s))
	}
	objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs)+1)
	for i, o := range objs {
		offsets[i+1] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", len(objs)+1)
	b.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func toolPDFTextStream(s string) string {
	return "BT /F1 12 Tf 72 720 Td (" + strings.ReplaceAll(s, ")", "\\)") + ") Tj ET"
}

// stubPDFChat 记录每次 Chat 的 user 消息，按段号回一段固定 Markdown。
type stubPDFChat struct {
	reqs []string
	fail bool
}

func (s *stubPDFChat) Chat(req *model.ChatRequest) (*model.ChatResponse, error) {
	if s.fail {
		return nil, fmt.Errorf("模型不可用")
	}
	if len(req.Messages) < 2 {
		return nil, fmt.Errorf("请求消息数不对：%d", len(req.Messages))
	}
	s.reqs = append(s.reqs, req.Messages[len(req.Messages)-1].Content)
	return &model.ChatResponse{Content: "段" + fmt.Sprint(len(s.reqs)) + "的Markdown"}, nil
}

// withStubPDFClient 临时替换客户端解析器，返回桩与恢复函数。
func withStubPDFClient(t *testing.T, stub *stubPDFChat) {
	t.Helper()
	old := pdfMDClientResolver
	pdfMDClientResolver = func(_ daosvc.IModelConfigDao) pdfMDChat { return stub }
	t.Cleanup(func() { pdfMDClientResolver = old })
}

// newUploadsCtx 造一个挂上 uploads 目录的工具上下文。
func newUploadsCtx(t *testing.T, uploadsDir string) *services.ToolContext {
	t.Helper()
	ctx := services.Of(t.TempDir())
	ctx.SetUploadsDir(uploadsDir)
	return ctx
}

// TestPdfToMarkdownChunksEveryFivePages 12 页必须切成 5+5+2 三段，
// 每段带对的页界标（【第 N 页】），合并按段序。
func TestPdfToMarkdownChunksEveryFivePages(t *testing.T) {
	streams := make([]string, 12)
	for i := range streams {
		streams[i] = toolPDFTextStream(fmt.Sprintf("第%d页正文", i+1))
	}
	abs := writeToolPDF(t, "twelve.pdf", streams...)

	stub := &stubPDFChat{}
	withStubPDFClient(t, stub)

	tool := NewPdfToMarkdownTool(nil)
	out, err := tool.Execute(jsonx.NewObject().Put("attachment_id", filepath.Base(abs)), newUploadsCtx(t, filepath.Dir(abs)))
	if err != nil {
		t.Fatalf("Execute 失败: %v", err)
	}
	if n := len(stub.reqs); n != 3 {
		t.Fatalf("12 页应按 5 页一段切成 3 段，实际 %d 段", n)
	}
	for i, want := range []string{"第 1–5 页", "第 6–10 页", "第 11–12 页"} {
		if !strings.Contains(stub.reqs[i], want) {
			t.Fatalf("第 %d 段缺页界标 %q：\n%s", i+1, want, stub.reqs[i])
		}
	}
	if !strings.Contains(stub.reqs[0], "【第 1 页】") || !strings.Contains(stub.reqs[0], "【第 5 页】") {
		t.Fatalf("第一段缺首页/末页标记：\n%s", stub.reqs[0])
	}
	if strings.Contains(stub.reqs[0], "【第 6 页】") {
		t.Fatalf("第一段越界收了第 6 页：\n%s", stub.reqs[0])
	}
	// 合并按段序，段间空行
	if out != "段1的Markdown\n\n段2的Markdown\n\n段3的Markdown" {
		t.Fatalf("合并结果不对：%q", out)
	}
}

// TestPdfToMarkdownScannedPDFHasNoTextLayer 整份没有文本层（扫描件）：
// 回可读说明而不是抛错——模型要能告诉用户「这是扫描件，先 OCR」。
func TestPdfToMarkdownScannedPDFHasNoTextLayer(t *testing.T) {
	abs := writeToolPDF(t, "scanned.pdf", "", "")
	withStubPDFClient(t, &stubPDFChat{})

	tool := NewPdfToMarkdownTool(nil)
	out, err := tool.Execute(jsonx.NewObject().Put("attachment_id", filepath.Base(abs)), newUploadsCtx(t, filepath.Dir(abs)))
	if err != nil {
		t.Fatalf("扫描件不该以错误收场: %v", err)
	}
	if !strings.Contains(out, "没有可提取的文本层") || !strings.Contains(out, "OCR") {
		t.Fatalf("扫描件提示缺关键信息：%q", out)
	}
}

// TestPdfToMarkdownPartialScannedKeepsMarker 一段里混着扫描页时，
// 空页必须留给模型一行「[第 N 页没有文本层]」，而不是悄悄消失。
func TestPdfToMarkdownPartialScannedKeepsMarker(t *testing.T) {
	abs := writeToolPDF(t, "mixed.pdf", toolPDFTextStream("有字的一页"), "")
	stub := &stubPDFChat{}
	withStubPDFClient(t, stub)

	tool := NewPdfToMarkdownTool(nil)
	if _, err := tool.Execute(jsonx.NewObject().Put("attachment_id", filepath.Base(abs)), newUploadsCtx(t, filepath.Dir(abs))); err != nil {
		t.Fatalf("Execute 失败: %v", err)
	}
	if len(stub.reqs) != 1 {
		t.Fatalf("该只有一段，实际 %d", len(stub.reqs))
	}
	if !strings.Contains(stub.reqs[0], "[第 2 页没有文本层]") {
		t.Fatalf("扫描页标记丢了：\n%s", stub.reqs[0])
	}
}

// TestPdfToMarkdownTraversalIDRejected 附件 id 越界（../、分隔符、空）一律拒绝：
// uploads 在工作区之外，这是唯一防线。
func TestPdfToMarkdownTraversalIDRejected(t *testing.T) {
	abs := writeToolPDF(t, "ok.pdf", toolPDFTextStream("正文"))
	ctx := newUploadsCtx(t, filepath.Dir(abs))
	tool := NewPdfToMarkdownTool(nil)
	for _, bad := range []string{"../ok.pdf", "a/b.pdf", "..", "sub/dir/x.pdf"} {
		_, err := tool.Execute(jsonx.NewObject().Put("attachment_id", bad), ctx)
		if err == nil {
			t.Fatalf("越界 id %q 未被拒绝", bad)
		}
	}
	// 空 id 走的是「缺参提示」分支（工具层友好提示，非错误）；ResolveUpload 本身对空 id 的拒绝由
	// TestResolveUploadGuards 单独钉。
	// 正常 id 仍应放行（换到 uploads 目录下的真名）
	dst := filepath.Join(filepath.Dir(abs), "up_good.pdf")
	if err := os.Rename(abs, dst); err != nil {
		t.Fatal(err)
	}
	withStubPDFClient(t, &stubPDFChat{})
	if _, err := tool.Execute(jsonx.NewObject().Put("attachment_id", "up_good.pdf"), ctx); err != nil {
		t.Fatalf("正常 id 被误伤: %v", err)
	}
}

// TestPdfToMarkdownNoArgsGivesHint 既没 attachment_id 也没 path：
// 回调用示范，模型才知道该传什么。
func TestPdfToMarkdownNoArgsGivesHint(t *testing.T) {
	tool := NewPdfToMarkdownTool(nil)
	out, err := tool.Execute(jsonx.NewObject(), newUploadsCtx(t, t.TempDir()))
	if err != nil {
		t.Fatalf("缺参不该抛错: %v", err)
	}
	if !strings.Contains(out, "attachment_id") {
		t.Fatalf("缺参提示没说清要传什么：%q", out)
	}
}

// TestPdfToMarkdownNoModelFriendly 模型不可用（未配置 / 环境闸门关）：
// 回可读说明，模型据此告知用户去配模型，而不是甩一句「工具内部错误」。
func TestPdfToMarkdownNoModelFriendly(t *testing.T) {
	abs := writeToolPDF(t, "ok.pdf", toolPDFTextStream("正文"))
	old := pdfMDClientResolver
	pdfMDClientResolver = func(_ daosvc.IModelConfigDao) pdfMDChat { return nil }
	t.Cleanup(func() { pdfMDClientResolver = old })

	tool := NewPdfToMarkdownTool(nil)
	out, err := tool.Execute(jsonx.NewObject().Put("attachment_id", filepath.Base(abs)), newUploadsCtx(t, filepath.Dir(abs)))
	if err != nil {
		t.Fatalf("无模型不该抛错: %v", err)
	}
	if !strings.Contains(out, "模型未配置或未启用") {
		t.Fatalf("无模型提示不对：%q", out)
	}
}

// TestPdfToMarkdownNonPDFRejected 非 PDF 扩展名直接回绝，不白跑一趟模型。
func TestPdfToMarkdownNonPDFRejected(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "up_x.txt"), []byte("不是 PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	stub := &stubPDFChat{}
	withStubPDFClient(t, stub)
	tool := NewPdfToMarkdownTool(nil)
	out, err := tool.Execute(jsonx.NewObject().Put("attachment_id", "up_x.txt"), newUploadsCtx(t, dir))
	if err != nil {
		t.Fatalf("非 PDF 不该抛错: %v", err)
	}
	if !strings.Contains(out, "只支持 PDF") {
		t.Fatalf("非 PDF 提示不对：%q", out)
	}
	if len(stub.reqs) != 0 {
		t.Fatalf("非 PDF 不该调模型，实际调了 %d 次", len(stub.reqs))
	}
}

// TestPdfToMarkdownWorkspacePathFallback 工作区内的 PDF 走 path 参数
// （与 pdf_page_count 等工具同口径），attachment_id 与 path 两条路都通。
func TestPdfToMarkdownWorkspacePathFallback(t *testing.T) {
	wd := t.TempDir()
	abs := writeToolPDF(t, "ws.pdf", toolPDFTextStream("工作区正文"))
	dst := filepath.Join(wd, "ws.pdf")
	if err := os.Rename(abs, dst); err != nil {
		t.Fatal(err)
	}
	stub := &stubPDFChat{}
	withStubPDFClient(t, stub)
	tool := NewPdfToMarkdownTool(nil)
	out, err := tool.Execute(jsonx.NewObject().Put("path", "ws.pdf"), services.Of(wd))
	if err != nil {
		t.Fatalf("path 路失败: %v", err)
	}
	if !strings.Contains(out, "Markdown") {
		t.Fatalf("path 路输出不对：%q", out)
	}
}

// TestPdfToMarkdownChunkFailureSurfaces 任一段失败即整体失败：
// 半份 Markdown 比没有正文更危险（缺的后半段会被当成不存在）。
func TestPdfToMarkdownChunkFailureSurfaces(t *testing.T) {
	streams := make([]string, 7)
	for i := range streams {
		streams[i] = toolPDFTextStream(fmt.Sprintf("第%d页", i+1))
	}
	abs := writeToolPDF(t, "seven.pdf", streams...)
	withStubPDFClient(t, &stubPDFChat{fail: true})
	tool := NewPdfToMarkdownTool(nil)
	_, err := tool.Execute(jsonx.NewObject().Put("attachment_id", filepath.Base(abs)), newUploadsCtx(t, filepath.Dir(abs)))
	if err == nil {
		t.Fatal("模型整段失败却返回了成功")
	}
	if !strings.Contains(err.Error(), "转写失败") {
		t.Fatalf("错误信息没说是哪段失败：%v", err)
	}
}

// TestPdfMDLLMClientNilDaoAndGate 解析器的两道闸：nil DAO 与环境闸门。
func TestPdfMDLLMClientNilDaoAndGate(t *testing.T) {
	if c := pdfMDLLMClient(nil); c != nil {
		t.Fatal("nil DAO 该回 nil")
	}
	t.Setenv("MOWEN_PDF_MD_LLM", "0")
	if c := pdfMDLLMClient(nil); c != nil {
		t.Fatal("闸门关着该回 nil")
	}
}

// TestResolveUploadGuards uploads 解析：空目录一律回错；放行后路径必须落在目录内。
func TestResolveUploadGuards(t *testing.T) {
	ctx := services.Of(t.TempDir())
	if _, err := ctx.ResolveUpload("up_x.pdf"); err == nil {
		t.Fatal("未设 uploads 目录时应回错")
	}
	dir := t.TempDir()
	ctx.SetUploadsDir(dir)
	got, err := ctx.ResolveUpload("up_x.pdf")
	if err != nil {
		t.Fatalf("正常 id 被拒: %v", err)
	}
	if got != filepath.Join(dir, "up_x.pdf") {
		t.Fatalf("解析路径不对：%q", got)
	}
	for _, bad := range []string{"../x.pdf", "a/b.pdf", "..", ""} {
		if _, err := ctx.ResolveUpload(bad); err == nil {
			t.Fatalf("越界 id %q 未被拒绝", bad)
		}
	}
}
