package web

// T-19b：行尾归一 helper 的阳性对照（口径见 agent/impl 同名文件的说明）。
//
// 本包与前七个不一样：这里的围栏**绝大多数是正则**（`(?m)^\|\s*GET…` 那类行首/行尾锚点），
// 而不是 Contains。CRLF 对锚点的杀伤是安静的 —— "\r" 会留在行尾，于是 `$` 永远对不上，
// 匹配集变空，而「两边都空」的双向比对恰好**通过**。所以这一格除了逐字节相同，还要单独
// 钉住「同一份正则在不折行尾的正文上就是匹配不到」，否则整格可以在空集上自证。

import (
	"os"
	"path/filepath"
	"regexp"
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

	// lf 本身：折一次就到底，再折是幂等。
	if got := lf(strings.ReplaceAll(fenceProbeSrc, "\n", "\r\n")); got != fenceProbeSrc {
		t.Fatal("lf 没把 CRLF 折成 LF")
	}
	if got := lf(lf(fenceProbeSrc)); got != fenceProbeSrc {
		t.Fatal("lf 不幂等：折过的正文再折一次被改坏了")
	}

	a, b := readGo(t, lfPath), readGo(t, crlfPath)
	if strings.Contains(b, "\r") {
		t.Fatal("readGo 出来的正文里还有 \\r")
	}
	if a != b {
		t.Fatal("readGo：同一份正文按 LF 与 CRLF 各读一次，结果不同")
	}
	c, d := readRepoFile(t, lfPath), readRepoFile(t, crlfPath)
	if strings.Contains(d, "\r") || c != d {
		t.Fatal("readRepoFile（功能地图与方案文档的读盘口）不再与行尾无关")
	}
	// readStatic 走嵌入 FS，喂不进临时文件，只能钉它出来的那份真语料是折过的。
	if s := readStatic(t, "index.html"); strings.Contains(s, "\r") {
		t.Fatal("readStatic 出来的前端正文里还有 \\r")
	}

	// 锚点这一格是正则围栏的承重：不折行尾时 `(?m)…$` 必须匹配不到（匹配集空 ⇒ 双向比对假绿）。
	rx := regexp.MustCompile(`(?m)^\t\tprobeUse\(v\)$`)
	if n := len(rx.FindAllString(a, -1)); n != 1 {
		t.Fatalf("折过行尾的正文上匹配到 %d 次，期望 1：夹具或 lf 改了", n)
	}
	if n := len(rx.FindAllString(strings.ReplaceAll(fenceProbeSrc, "\n", "\r\n"), -1)); n != 0 {
		t.Fatalf("未折行尾的正文上匹配到 %d 次，期望 0：这一格失去对照物，正则围栏的空集风险回来了", n)
	}
}
