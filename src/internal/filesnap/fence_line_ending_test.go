package filesnap

// T-19b：行尾归一 helper 的阳性对照（口径见 agent/impl 同名文件的说明）。
//
// 本包没有 reader 型 helper：funcBodyOf 自己折行尾，而它的调用方（TestCaptureEntriesPassTheirOwn
// Deadlines）喂的是 os.ReadFile 的**原始**字节 —— 也就是说这一处是全套围栏里唯一「正文没先归一、
// 全靠 cutter 兜住」的地方，工作树翻成 CRLF 时红不红就只取决于它这一句。

import (
	"strings"
	"testing"
)

const fenceProbeSrc = "package probe\n" +
	"// probeNote 这一行是给剥注释的 reader 用的\n" +
	"\n" +
	"func probeTarget() {\n" +
	"\tif v := probeCall(); v != nil {\n" +
	"\t\tprobeUse(v)\n" +
	"\t}\n" +
	"}\n" +
	"\n" +
	"func probeAfter() {\n" +
	"}\n"

func TestFenceHelpersAreLineEndingIndependent(t *testing.T) {
	sig := "func probeTarget()"
	crlfSrc := strings.ReplaceAll(fenceProbeSrc, "\n", "\r\n")

	lfBody, crlfBody := funcBodyOf(t, fenceProbeSrc, sig), funcBodyOf(t, crlfSrc, sig)
	if lfBody != crlfBody {
		t.Fatalf("同一份正文按 LF 与 CRLF 各切一次，函数体不同：LF=%q CRLF=%q", lfBody, crlfBody)
	}
	if strings.Contains(crlfBody, "\r") {
		t.Fatal("切出来的函数体里还有 \\r：cutter 的折行尾被拿掉了")
	}
	if !strings.Contains(lfBody, "\n\t\tprobeUse(v)\n") {
		t.Fatalf("函数体里没抽到那行嵌套调用，语料或定位改了：%q", lfBody)
	}
}
