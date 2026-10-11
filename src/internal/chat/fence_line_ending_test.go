package chat

// T-19b：行尾归一 helper 的阳性对照（口径见 agent/impl 同名文件的说明）。
//
// 本包的 cutter 切到「下一个顶层 func」，而 CRLF 正文里 "\nfunc " 照样命中（\n 前面多了个 \r
// 而已）—— 少折行尾不会 Fatal，只会让正文带着 \r 流进下游的多行 Contains，症状是假红。
// 所以这一格必须喂真 CRLF 文件才咬得动。

import (
	"os"
	"path/filepath"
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

func writeProbePair(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	lfPath := filepath.Join(dir, "probe_lf.go")
	crlfPath := filepath.Join(dir, "probe_crlf.go")
	if err := os.WriteFile(lfPath, []byte(fenceProbeSrc), 0o600); err != nil {
		t.Fatalf("写 LF 夹具失败：%v", err)
	}
	crlf := strings.ReplaceAll(fenceProbeSrc, "\n", "\r\n")
	if err := os.WriteFile(crlfPath, []byte(crlf), 0o600); err != nil {
		t.Fatalf("写 CRLF 夹具失败：%v", err)
	}
	raw, err := os.ReadFile(crlfPath)
	if err != nil || !strings.Contains(string(raw), "\r\n") {
		t.Fatalf("CRLF 夹具没落出 \\r\\n（err=%v）", err)
	}
	return lfPath, crlfPath
}

func TestFenceHelpersAreLineEndingIndependent(t *testing.T) {
	lfPath, crlfPath := writeProbePair(t)

	lfSrc, crlfSrc := fenceSource(t, lfPath), fenceSource(t, crlfPath)
	if strings.Contains(crlfSrc, "\r") {
		t.Fatal("fenceSource 出来的正文里还有 \\r：折行尾的那一步被拿掉了")
	}
	if lfSrc != crlfSrc {
		t.Fatal("同一份正文按 LF 与 CRLF 各读一次，结果不同：reader 不再与行尾无关")
	}

	sig := "func probeTarget()"
	lfBody, crlfBody := funcBody(t, lfSrc, sig), funcBody(t, crlfSrc, sig)
	if lfBody != crlfBody {
		t.Fatalf("抽出的函数体不一致：LF=%q CRLF=%q", lfBody, crlfBody)
	}
	if !strings.Contains(lfBody, "\n\t\tprobeUse(v)\n") {
		t.Fatalf("函数体里没抽到那行嵌套调用，语料或定位改了：%q", lfBody)
	}
	// 本包 cutter 的切点是「下一个顶层 func 之前」：越界会把下一位的正文算进这一位的判据里。
	if strings.Contains(lfBody, "probeAfter") || !strings.HasSuffix(lfBody, "}\n") {
		t.Fatalf("函数体的切点不对（应为下一位之前、自己收尾之后）：%q", lfBody)
	}
}
