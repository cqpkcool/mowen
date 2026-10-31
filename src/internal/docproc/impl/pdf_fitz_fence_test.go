package impl

import (
	"os"
	"strings"
	"testing"
)

// MuPDF 那一档的装配围栏。
//
// 为什么这几条只能钉源码字面而不是跑出来：这一族失效全是「构建期」的——
// 构建标签写错，症状是纯 Go 构建编不过（或反过来 Windows 链接不过），
// 单测在当下的构建配置里跑得绿绿的，只有换一台机器/换一个开关才炸。
// 而这两处正是那种「看起来能改、改了就出事」的形状：
//   - 两档读者的先后：换一下顺序，MuPDF 就永远轮不到，中文 PDF 回到全乱码；
//   - cgo/非 cgo 孪生文件：少一个，关掉 CGO 的构建直接编不过本包。

func readSourceHere(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读源码 %s 失败（本测试按包目录相对路径取文件）: %v", name, err)
	}
	return string(b)
}

// 两档顺序：MuPDF 先试，ledongthuc 兜底。
func TestPDFReadTriesMuPDFBeforeNativeFallback(t *testing.T) {
	src := readSourceHere(t, "pdf.go")
	iMuPDF := strings.Index(src, "readPDFPagesViaMuPDF")
	iNative := strings.Index(src, "readPDFPagesNative")
	if iMuPDF < 0 {
		t.Fatal("pdf.go 里找不到 MuPDF 那一档的调用：这一档被摘掉了，中文 PDF 会退回全乱码")
	}
	if iNative < 0 {
		t.Fatal("pdf.go 里找不到 ledongthuc 回退那一档：MuPDF 打不开的 PDF 会整份读不出来")
	}
	if iMuPDF > iNative {
		t.Errorf("回退那一档排在了 MuPDF 前面（%d > %d）：MuPDF 永远轮不到，等于没接", iNative, iMuPDF)
	}
}

// cgo / 非 cgo 孪生文件：两个 build 标签必须互补，且都定义同一个函数。
func TestPDFMuPDFReaderHasBuildTagTwins(t *testing.T) {
	const wantFn = "func readPDFPagesViaMuPDF("
	cgo := readSourceHere(t, "pdf_fitz.go")
	nocgo := readSourceHere(t, "pdf_fitz_nocgo.go")

	if !strings.HasPrefix(cgo, "//go:build cgo && !nocgo") {
		t.Errorf("pdf_fitz.go 的构建标签不对，首行为 %q", firstLine(cgo))
	}
	if !strings.HasPrefix(nocgo, "//go:build !cgo || nocgo") {
		t.Errorf("pdf_fitz_nocgo.go 的构建标签不对，首行为 %q", firstLine(nocgo))
	}
	if !strings.Contains(cgo, wantFn) {
		t.Error("pdf_fitz.go 里没有 readPDFPagesViaMuPDF 的定义")
	}
	if !strings.Contains(nocgo, wantFn) {
		t.Error("pdf_fitz_nocgo.go 里没有同名定义：关掉 CGO 的构建会编不过本包")
	}
	// 非 cgo 那一档必须返回 ok=false——它若返回 true 却不给页，Read 会拿到一份空正文还以为读成了。
	if !strings.Contains(nocgo, "return nil, 0, false") {
		t.Error("非 cgo 那一档必须返回 ok=false 让位给回退，不能直接返回空结果")
	}
}

// Windows+MinGW 缺的那个 setjmp 符号由随包的 .S 补，它不能是靠某个构建脚本记得带 LDFLAGS。
//
// 这一条真正要防的回归是「有人把它改成 C 函数转发」：那样能编过、正常 PDF 也读得出来，
// 但坏 PDF 会把整个进程打挂（setjmp 必须直接由将被 longjmp 回到的那一帧调用，
// 包一层函数后跳进的是已销毁的栈帧）。这种失效在开发机上不会现形——只有用户传一份
// 损坏的 PDF 才炸，所以只能钉源码形状。
func TestPDFMuPDFSetjmpStubShipsWithPackage(t *testing.T) {
	// 只判代码本体：这份 .S 的注释里正写着「不能写成 C 包装函数」的反例，
	// 那段说明里自然含有被禁的字样，不剥注释会误报。
	src := stripBlockComments(readSourceHere(t, "pdf_fitz_setjmp_windows.S"))
	if !strings.Contains(src, "__intrinsic_setjmpex") {
		t.Error("pdf_fitz_setjmp_windows.S 里没有补 __intrinsic_setjmpex：Windows+MinGW 会报 undefined reference")
	}
	// 必须是尾跳转（不新建栈帧），等价于链接器的 --defsym 别名。
	if !strings.Contains(src, "jmp") {
		t.Error("补符号那一处必须是 jmp 尾跳转：改成 call/包装函数会让坏 PDF 崩进程")
	}
	// 反向钉：不许退回成 C 包装函数转发。
	for _, banned := range []string{"return _setjmp", "_setjmp(_Buf, _Frame)"} {
		if strings.Contains(src, banned) {
			t.Errorf("补符号那一处又退回了 C 包装函数转发（%q）：setjmp 会保存包装函数的帧，longjmp 跳回已销毁的栈帧 → 坏 PDF 崩进程", banned)
		}
	}
	// 大写 .S 才会交给 C 编译器；小写 .s 会被当成 Plan 9 汇编，整段不生效。
	if _, err := os.Stat("pdf_fitz_setjmp_windows.S"); err != nil {
		t.Error("缺少 pdf_fitz_setjmp_windows.S（必须是大写 .S）")
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// stripBlockComments 去掉 /* ... */ 块注释，只留代码本体。
// 汇编/C 源文件头往往用注释写「为什么不能写成某某形状」，那段说明里含有被禁的字样。
func stripBlockComments(s string) string {
	for {
		i := strings.Index(s, "/*")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i+2:], "*/")
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+2+j+2:]
	}
}
