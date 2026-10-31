package impl

import (
	"archive/zip"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/pptxgen"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// TestPptWriteRoundTrip 手写 OOXML 生成的 pptx 必须能被 docproc 读回：
// 放映序、幻灯片张数、每页段落都能复述。读不回来 = 一份「能写不能读」的损坏文件，
// 而简历画布的验收节点正是靠 doc_read 把交付读回来核对——这里读不回来，画布那边就全盲。
func TestPptWriteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "deck.pptx")

	md := "# 张三 · 后端工程师\n" +
		"求职意向：分布式系统\n" +
		"---\n" +
		"## 教育经历\n" +
		"- 某某大学 计算机科学 本科 2018-2022\n" +
		"- GPA 3.8 / 4.0\n" +
		"---\n" +
		"## 工作经历\n" +
		"- 甲公司 高级后端 2022-至今\n" +
		"  - 负责订单系统重构\n" +
		"---\n" +
		"## 技能\n" +
		"- Go / Java\n" +
		"- Kubernetes\n"

	slides := pptxgen.ParseMarkdown(md)
	if len(slides) != 4 {
		t.Fatalf("解析出 %d 张幻灯片，想要 4 张（按 --- 切分）", len(slides))
	}
	if slides[0].Title != "张三 · 后端工程师" {
		t.Fatalf("第一张标题 = %q，想要「张三 · 后端工程师」", slides[0].Title)
	}
	// 第一张没有正文块（标题之后的非标题行被当成正文？这里标题后紧跟求职意向行，应作正文）。
	if len(slides[0].Blocks) != 1 || slides[0].Blocks[0].Kind != pptxgen.KindText {
		t.Fatalf("第一张正文块 = %+v，想要一条 text（求职意向）", slides[0].Blocks)
	}

	if err := pptxgen.Build(out, slides, "张三的简历", pptxgen.Theme{}); err != nil {
		t.Fatalf("pptxgen.Build 失败: %v", err)
	}
	if fi, e := os.Stat(out); e != nil || fi.Size() == 0 {
		t.Fatalf("生成的 pptx 不存在或为空: %v", e)
	}

	res, err := docproc.Default().Read(out, dpi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatalf("docproc 读回 pptx 失败（生成的文件损坏？）: %v", err)
	}
	if res.Meta.Format != "pptx" {
		t.Fatalf("读回格式 = %q，想要 pptx", res.Meta.Format)
	}
	if res.Meta.Slides != 4 {
		t.Fatalf("读回幻灯片数 = %d，想要 4", res.Meta.Slides)
	}
	// 正文里应能复述出关键字段：标题、教育、工作经历、技能。
	for _, want := range []string{"张三", "教育经历", "工作经历", "技能", "分布式系统"} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("读回的 Markdown 缺 %q：\n%s", want, res.Markdown)
		}
	}

	// 包内每个 XML / rels part 都必须是良构 XML：docproc 只读幻灯片，对母版/主题/关系表畸形不敏感，
	// 但 PowerPoint / LibreOffice 对它们严格——一处畸形就会弹「修复」。这里把整包当作最后一道闸。
	validatePPTXWellFormed(t, out)
}

// validatePPTXWellFormed 解包逐一用 xml.Decoder 跑一遍，任何一处不是良构 XML 都报出来。
func validatePPTXWellFormed(t *testing.T, path string) {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开生成的 pptx 失败: %v", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, ".xml") && !strings.HasSuffix(f.Name, ".rels") {
			continue
		}
		rc, e := f.Open()
		if e != nil {
			t.Fatalf("读取 part %s 失败: %v", f.Name, e)
		}
		dec := xml.NewDecoder(rc)
		for {
			_, e := dec.Token()
			if e != nil {
				rc.Close()
				if e == io.EOF {
					break
				}
				t.Fatalf("part %s 不是良构 XML: %v", f.Name, e)
			}
		}
		rc.Close()
	}
}
