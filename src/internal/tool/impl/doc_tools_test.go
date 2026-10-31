package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestDocReadRejectsPdf PDF 不再走 doc_read：扩展名拦截在 mediaResolveInput 之前，
// 回一句引导用 pdf_to_markdown 的提示，而不是把上传目录里的那份 PDF 当工作区文件去找、
// 报「找不到路径」这种与「不支持」无关的错（见 doc_read 2026-10-22 裁定）。
func TestDocReadRejectsPdf(t *testing.T) {
	tool := NewDocReadTool()
	out, err := tool.Execute(jsonx.NewObject().Put("path", "old_resume.pdf"), nil)
	if err != nil {
		t.Fatalf("拒绝 PDF 不该抛错：%v", err)
	}
	if !strings.Contains(out, "pdf_to_markdown") {
		t.Fatalf("PDF 被拒时没把模型引向 pdf_to_markdown：%q", out)
	}
	if !strings.Contains(out, "不支持读取 PDF") {
		t.Fatalf("PDF 被拒提示没说清「doc_read 不支持读 PDF」：%q", out)
	}
	// 只指 pdf_to_markdown 是不够的：那枚工具在按能力收窄的节点上常常没被勾选，
	// 模型被拒一次就再没有出口，而上传附件的正文其实已经在它收到的消息里。
	// 这一条钉的是「拒绝语必须同时给出那条已经在手的出路」。
	if !strings.Contains(out, "<file_contents>") {
		t.Fatalf("PDF 被拒提示没告诉模型「上传附件的正文已内联」：%q", out)
	}
	if !strings.Contains(out, "没有这枚工具") {
		t.Fatalf("PDF 被拒提示没给「pdf_to_markdown 不在本节点工具列表」时的说法：%q", out)
	}
}

// TestDocReadDescriptionDropsPdf 工具规格不得再把 PDF 列为可读取格式
// （旧文案是「docx/pptx/xlsx/pdf/doc」），否则模型照描述挑 doc_read 读 PDF
// —— 这正是 2026-10-22 裁定要去掉的那条路。允许描述里出现「请用 pdf_to_markdown」的引导语。
func TestDocReadDescriptionDropsPdf(t *testing.T) {
	tool := NewDocReadTool()
	spec := strings.ToLower(tool.Spec().String())
	if strings.Contains(spec, "xlsx/pdf") || strings.Contains(spec, "pdf/doc") {
		t.Fatalf("doc_read 规格仍把 PDF 列为可读取格式：%q", tool.Spec().String())
	}
}
