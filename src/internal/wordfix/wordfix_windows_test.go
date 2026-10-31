//go:build windows

package wordfix

// 真机用例：这份文件唯一的证据链是「本机 Word 真的把那枚域刷成了目录条目」。
// 没装 Word 的机器上它自己 skip——收尾本来就是尽力而为，装不了 Word 不是回归。

import (
	"archive/zip"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc"
)

func TestFinishRefreshesTocWithLocalWord(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "rpt.docx")
	// 两个标题 + 一枚目录：目录刷新之后，两级标题都该在目录里出现一次。
	md := "# 标题甲\n\n[TOC]\n\n## 小节乙\n\n正文一句。\n"
	if err := docproc.Default().Write(md, abs, dpi.WriteOptions{}); err != nil {
		t.Fatalf("落一份带目录的文档失败：%v", err)
	}
	// 正对照：写入侧确实留了脏域。没有它，下面「脏域没了」可能只是因为本来就没有。
	if parts, err := dirtyParts(abs); err != nil || len(parts) == 0 {
		t.Fatalf("写入侧没留脏域（parts=%v err=%v）：这条用例量错了对象", parts, err)
	}

	oc := Finish(abs)
	if oc.Err != nil {
		if strings.Contains(oc.Err.Error(), "Word") {
			t.Skipf("这台机器没有可自动化的 Word：%v", oc.Err)
		}
		t.Fatalf("收尾失败：%v", oc.Err)
	}
	if !oc.Applied {
		t.Fatalf("没做收尾：%+v", oc)
	}

	// ① 脏标记必须没了：它才是那句弹窗的唯一开关。
	if parts, err := dirtyParts(abs); err != nil || len(parts) != 0 {
		t.Fatalf("收尾之后仍有脏域（parts=%v err=%v）：Word 打开时还是会问一句", parts, err)
	}
	doc := wtPartText(t, abs, "word/document.xml")
	// ② 域本身必须还在：被 Word 换成一段静态文字的话，用户再想更新目录就没有入口了。
	if !strings.Contains(doc, `w:fldChar w:fldCharType="begin"`) ||
		!strings.Contains(doc, "TOC") {
		t.Fatal("目录域在收尾之后消失了：交付件里只剩一段死文字")
	}
	// ③ 目录必须成了真条目：标题文字在文件里出现两次（正文一次 + 目录条目一次）。
	//    只查「有目录域」会让「Word 打开了但没刷新」照样绿。
	for _, head := range []string{"标题甲", "小节乙"} {
		if n := strings.Count(doc, head); n < 2 {
			t.Errorf("标题 %q 在正文出现 %d 次：目录里没有它，这一趟等于没刷新", head, n)
		}
	}
	// ④ 收尾后的包我们的读手仍要认：读不了就等于交出一份只有 Word 能开的文件。
	if _, err := wordproc.Default().Measure(abs); err != nil {
		t.Fatalf("收尾之后读侧读不了这份文件：%v", err)
	}
}

// wtPartText 取包里某个部件的文本（缺部件直接 Fatal：那种情况下后面的断言会全部假绿）。
func wtPartText(t *testing.T, path, name string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("包重不开：%v", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	t.Fatalf("包里没有 %s", name)
	return ""
}
