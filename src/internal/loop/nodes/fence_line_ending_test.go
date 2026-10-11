package nodes

// T-19b：行尾归一 helper 的阳性对照（口径见 agent/impl 同名文件的说明）。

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

	lfSrc, crlfSrc := readNodesSource(t, lfPath), readNodesSource(t, crlfPath)
	if strings.Contains(crlfSrc, "\r") {
		t.Fatal("readNodesSource 出来的正文里还有 \\r：折行尾的那一步被拿掉了")
	}
	if lfSrc != crlfSrc {
		t.Fatal("同一份正文按 LF 与 CRLF 各读一次，结果不同：reader 不再与行尾无关")
	}

	sig := "func probeTarget()"
	lfBody, crlfBody := funcBodyOf(t, lfSrc, sig), funcBodyOf(t, crlfSrc, sig)
	if lfBody != crlfBody {
		t.Fatalf("抽出的函数体不一致：LF=%q CRLF=%q", lfBody, crlfBody)
	}
	if !strings.Contains(lfBody, "\n\t\tprobeUse(v)\n") {
		t.Fatalf("函数体里没抽到那行嵌套调用，语料或定位改了：%q", lfBody)
	}
}
