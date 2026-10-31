package wordfix

// 本文件钉的是「判定」与「失败隔离」两件事，不碰真 Word：收尾要拉起本机 Office，
// 而判定逻辑（哪些包算脏、什么时候该不做事）在没装 Office 的机器上也得是对的。
// 真 Word 那一段另见 wordfix_windows_test.go（没装 Word 时它自己 skip）。

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// wtZip 现造一个包：parts 是「部件名→内容」，只用来喂判定函数，不要求 Word 认得。
func wtZip(t *testing.T, path string, parts map[string]string) string {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// wtDirtyBody 一段最小的「带脏域」正文：判定只认那个属性，不需要真域结构。
const wtDirtyBody = `<?xml version="1.0"?><w:document xmlns:w="x"><w:body><w:p>` +
	`<w:r><w:fldChar w:fldCharType="begin" w:dirty="true"/></w:r></w:p></w:body></w:document>`

// TestDirtyPartsSeesWholeWordDir 页眉页脚也要算：页码域常常住在 footer 里，
// 只扫 document.xml 会让「页眉页脚那一句弹窗」一直留在交付件上。
func TestDirtyPartsSeesWholeWordDir(t *testing.T) {
	cases := []struct {
		name  string
		parts map[string]string
		want  []string
	}{
		{
			name: "只有正文脏",
			parts: map[string]string{
				"word/document.xml": wtDirtyBody,
				"word/header1.xml":  `<w:hdr/>`,
				"word/styles.xml":   `<w:styles/>`,
			},
			want: []string{"word/document.xml"},
		},
		{
			name: "页脚脏、正文干净",
			parts: map[string]string{
				"word/document.xml": `<w:document/>`,
				"word/footer2.xml":  wtDirtyBody,
			},
			want: []string{"word/footer2.xml"},
		},
		{
			name: "全干净",
			parts: map[string]string{
				"word/document.xml": `<w:document/>`,
				"docProps/core.xml": wtDirtyBody, // 不在 word/ 下：那不是域，扫到它是误报
			},
			want: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := dirtyParts(wtZip(t, filepath.Join(t.TempDir(), "x.docx"), c.parts))
			if err != nil {
				t.Fatalf("判定失败：%v", err)
			}
			if len(got) != len(c.want) {
				t.Fatalf("脏部件=%v，期望 %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("脏部件=%v，期望 %v", got, c.want)
				}
			}
		})
	}
}

// TestFinishSkipsCleanDocument 干净文档不该去拉起 Word：没有脏域就没有那句弹窗可消，
// 白起一次 Office 只换来几秒延迟，极端情况下还会因为文件被占用而报一句假的失败。
func TestFinishSkipsCleanDocument(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "clean.docx")
	if err := docproc.Default().Write("# 只有正文\n\n一句。\n", abs, dpi.WriteOptions{}); err != nil {
		t.Fatalf("落一份没有目录的文档失败：%v", err)
	}
	before := wtRead(t, abs)

	oc := Finish(abs)
	if oc.Applied || oc.Err != nil {
		t.Fatalf("没有脏域却动手了：%+v", oc)
	}
	if !bytes.Equal(before, wtRead(t, abs)) {
		t.Error("文件被改了：这一趟本不该碰它")
	}
}

// TestFinishLeavesFileUntouchedWhenWordFails 失败必须等于什么都没发生。
//
// 这是整条改动的承重线：收尾是「锦上添花」的那一步，它坏了只需退回旧观感（用户点一次「是」），
// 但绝不能交出一份半成品或一份时间戳变了、内容没变、域还脏着的文件。
func TestFinishLeavesFileUntouchedWhenWordFails(t *testing.T) {
	orig := refresh
	t.Cleanup(func() { refresh = orig })

	dir := t.TempDir()
	abs := filepath.Join(dir, "dirty.docx")
	if err := docproc.Default().Write("# 标题甲\n\n[TOC]\n\n## 小节乙\n\n正文。\n", abs, dpi.WriteOptions{}); err != nil {
		t.Fatalf("落一份带目录的文档失败：%v", err)
	}
	before := wtRead(t, abs)

	refresh = func(string) error { return errors.New("模拟：本机没有 Word") }
	oc := Finish(abs)
	if oc.Applied || oc.Err == nil {
		t.Fatalf("Word 失败却没报出来：%+v", oc)
	}
	if !bytes.Equal(before, wtRead(t, abs)) {
		t.Error("Word 失败之后原文件被改了：降级路径交出的不是原来那份文件")
	}
	wtNoTempLeft(t, dir)
}

// TestFinishKeepsOriginalWhenDirtySurvives 「跑通了但没刷新」也算失败。
//
// 这条路真会发生（宏安全策略拦刷新、域被锁定、Word 只把文件另存了一遍）：
// 此时替换原件等于白改一次文件时间，还让人以为收尾成了。判据只能是「脏标记没了」。
func TestFinishKeepsOriginalWhenDirtySurvives(t *testing.T) {
	orig := refresh
	t.Cleanup(func() { refresh = orig })

	dir := t.TempDir()
	abs := filepath.Join(dir, "stubborn.docx")
	if err := docproc.Default().Write("# 标题甲\n\n[TOC]\n\n## 小节乙\n\n正文。\n", abs, dpi.WriteOptions{}); err != nil {
		t.Fatalf("落一份带目录的文档失败：%v", err)
	}
	before := wtRead(t, abs)

	refresh = func(string) error { return nil } // 假装跑完了，文件一个字节没动
	oc := Finish(abs)
	if oc.Applied {
		t.Fatalf("脏域还在却报了成功：%+v", oc)
	}
	if oc.Err != nil {
		t.Fatalf("这不是错误、是「没刷成」：%+v", oc)
	}
	if !bytes.Equal(before, wtRead(t, abs)) {
		t.Error("脏域没清掉却替换了原件")
	}
	wtNoTempLeft(t, dir)
}

// wtRead 读整份文件。
func wtRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// wtNoTempLeft 收尾用的临时副本不许留在工作目录里：它和交付件同名同目录，
// 只差一个后缀，留着迟早有人打开它。
func wtNoTempLeft(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if filepath.Ext(e.Name()) == ".docx" && e.Name() != "dirty.docx" &&
			e.Name() != "stubborn.docx" && e.Name() != "clean.docx" {
			t.Errorf("目录里多出文件 %q：收尾的临时副本没清掉", e.Name())
		}
	}
}
