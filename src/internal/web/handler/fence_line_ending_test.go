package handler

// T-19b：行尾归一 helper 的阳性对照（口径见 agent/impl 同名文件的说明）。
//
// 本包两处边界都要测：fenceSource（读盘 + 折行尾 + 剥整行注释）与 testFuncBody（自己再折一次）。
// 剥注释那一步也走行尾：它按 "\n" 切行，没先折的话每行末尾会留一个 \r，注释是剥干净了、
// 正文却全脏了 —— 所以夹具的 CRLF 那份同时是这一步的对照。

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
	if strings.Contains(lfSrc, "probeNote") {
		t.Fatal("夹具里的注释行没被剥掉：剥注释那一步没生效，本包的禁符号围栏会红在自己的说明上")
	}

	sig := "func probeTarget()"
	lfBody, crlfBody := testFuncBody(t, lfSrc, sig), testFuncBody(t, crlfSrc, sig)
	if lfBody != crlfBody {
		t.Fatalf("抽出的函数体不一致：LF=%q CRLF=%q", lfBody, crlfBody)
	}
	if !strings.Contains(lfBody, "\n\t\tprobeUse(v)\n") {
		t.Fatalf("函数体里没抽到那行嵌套调用，语料或定位改了：%q", lfBody)
	}
	// cutter 自己也必须与行尾无关（它被喂原始 readSelf 结果的用例就在本包）。
	if got, want := testFuncBody(t, strings.ReplaceAll(fenceProbeSrc, "\n", "\r\n"), sig), lfBody; got != want {
		t.Fatalf("testFuncBody 在 CRLF 正文上抽出的函数体带行尾：got=%q want=%q", got, want)
	}
}
