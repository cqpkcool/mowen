package impl

// 新版 Excel 另外四形（xlsm / xlt / xltm / xlam）的读侧与改写侧契约。
//
// 这一族不是「换个名字也能开」那么轻：四形与 xlsx 的差别只在 [Content_Types].xml 的声明
// 与多出来那枚部件，而改写侧必须还是字节级 splice 才谈得上「宏原样留着」。
// 如果有人把 .xlsm 的改写接成 excelize 的整包重写，掉的就是 vbaProject.bin，
// 而页面上文字照旧、看着一切正常——那种坏只能打在字节上抓。

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/xuri/excelize/v2"
)

// xlsxShapedFile 把一份现成的 xlsx 换成另一枚扩展名落盘，顺带塞进一枚宏部件。
//
// 部件是直接加进去而不是走 excelize：它写不出真 vbaProject.bin，而这一格要的只是
// 「包里有一枚它自己不认识的二进制部件，改写之后那枚还在、逐字节一样」。
// [Content_Types].xml 不给它写声明也无妨：读侧不看那枚声明（这正是四形共用一台读者的前提）。
func xlsxShapedFile(t *testing.T, src, name string, withVBA bool) string {
	t.Helper()
	dst := filepath.Join(filepath.Dir(src), name)
	zr, err := zip.OpenReader(src)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	out, cerr := os.Create(dst)
	if cerr != nil {
		t.Fatal(cerr)
	}
	defer out.Close()
	zw := zip.NewWriter(out)
	defer zw.Close()

	for _, f := range zr.File {
		rc, oerr := f.Open()
		if oerr != nil {
			t.Fatal(oerr)
		}
		body, rerr := io.ReadAll(rc)
		rc.Close()
		if rerr != nil {
			t.Fatal(rerr)
		}
		w, werr := zw.Create(f.Name)
		if werr != nil {
			t.Fatal(werr)
		}
		if _, werr = w.Write(body); werr != nil {
			t.Fatal(werr)
		}
	}
	if withVBA {
		w, werr := zw.Create("xl/vbaProject.bin")
		if werr != nil {
			t.Fatal(werr)
		}
		if _, werr = w.Write(vbaFakeBytes); werr != nil {
			t.Fatal(werr)
		}
	}
	if cerr := zw.Close(); cerr != nil {
		t.Fatal(cerr)
	}
	return dst
}

// vbaFakeBytes 那枚「宏部件」的内容：必须是可逐字节比对的固定串，
// 否则「改写后还在」会退化成「目录里还有这个文件名」。
var vbaFakeBytes = []byte("FAKE-VBA-PROJECT-BIN-不能是被改写侧重新压缩出来的另一种形状")

// TestXlsxEngineReadsEveryShapedExt 四形都真读得出正文，不是只在能力表上挂个名。
func TestXlsxEngineReadsEveryShapedExt(t *testing.T) {
	src := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "五形同一条读侧"); err != nil {
			t.Fatal(err)
		}
	})
	for _, ext := range []string{"xlsm", "xlt", "xltm", "xlam"} {
		path := xlsxShapedFile(t, src, "book."+ext, ext == "xlsm")
		res := xlsxRead(t, path, spi.ReadOptions{})
		if !strings.Contains(res.Markdown, "五形同一条读侧") {
			t.Errorf(".%s 读出的正文里没有那格值：%s", ext, res.Markdown)
		}
	}
}

// TestXlsxPatchOnMacroWorkbookKeepsVbaPart 改写一份 .xlsm 之后，宏部件必须逐字节还在。
//
// 这一格钉的是「换名字顺手把改写侧接到整包重写上」那一族：excelize 的 SaveAs 只写它认识的部件，
// vbaProject.bin 会整枚消失，而返回的报告、纸上的文字、坐标全都照旧正确。
// 所以判据不许打在返回值上，只能打在包内字节上。
func TestXlsxPatchOnMacroWorkbookKeepsVbaPart(t *testing.T) {
	src := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetCellValue("Sheet1", "A1", "宏工作簿的旧值"); err != nil {
			t.Fatal(err)
		}
	})
	path := xlsxShapedFile(t, src, "book.xlsm", true)

	if _, err := NewXlsxEngine().Patch(path, []spi.Edit{{Anchor: "A1", OldText: "宏工作簿的旧值", NewText: "改后的值"}}); err != nil {
		t.Fatalf("改写 .xlsm 失败：%v", err)
	}
	parts := xlsxAllParts(t, path)
	got, ok := parts["xl/vbaProject.bin"]
	if !ok {
		t.Fatal("改写后 .xlsm 里没有 xl/vbaProject.bin —— 改写侧走成了整包重写，宏已经掉了")
	}
	if string(got) != string(vbaFakeBytes) {
		t.Errorf("宏部件被改写了（%d 字节，期望 %d 字节）：splice 只该动命中那一格", len(got), len(vbaFakeBytes))
	}
	res := xlsxRead(t, path, spi.ReadOptions{})
	if !strings.Contains(res.Markdown, "改后的值") {
		t.Errorf("改写没落到正文上：%s", res.Markdown)
	}
}

// TestXlsxTemplateShapesAreNotWritable 四形各自都不许被新建：理由与 xlsx 同一条，
// 而模板/加载项还多掉一样东西——母版里那些只有 Excel 才补得回来的部件。
//
// 这一格由注册表那侧兜着（factory 只给 read/patch 两档），但错误必须在这里也现一次：
// 有人在引擎上顺手补一句 Write 时，先红的是这一格，而不是用户拿到一份打不开的文件。
func TestXlsxTemplateShapesAreNotWritable(t *testing.T) {
	e := NewXlsxEngine()
	for _, ext := range []spi.Ext{spi.ExtXlsx, spi.ExtXlsm, spi.ExtXlt, spi.ExtXltm, spi.ExtXlam} {
		if e.Supports(spi.CapWrite, ext) {
			t.Errorf(".%s 不该有 write 这一档", ext)
		}
		if !e.Supports(spi.CapRead, ext) || !e.Supports(spi.CapPatch, ext) {
			t.Errorf(".%s 该同时有 read 与 patch", ext)
		}
	}
	if err := e.Write("x", "a.xlsm", spi.WriteOptions{}); !strings.Contains(err.Error(), "不支持") {
		t.Errorf("新建 .xlsm 必须明说不支持，实得 %v", err)
	}
}
