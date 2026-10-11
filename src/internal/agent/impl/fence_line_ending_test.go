package impl

// T-19b：行尾归一 helper 的阳性对照。
//
// 这些围栏的判据全部写在 LF 字面量上（"\n}\n"、"e.docs, e.indexed…"），而工作树的行尾**不进
// git diff**：本机 core.autocrlf=true，谁用 Windows 编辑器存一次就整文件翻成 CRLF，翻没翻看不出来。
// 归一化因此成了「围栏静默失明」的唯一入口 —— 少了指向 helper 本身的阳性对照，删掉那句
// ReplaceAll 不会有格子变红（整仓 12 条红转绿只是旁证）。
//
// 这一格的做法：同一份正文按 LF 与 CRLF 各落一个临时文件，喂进真的 reader + cutter，
// 断言两边抽出的函数体逐字节相同。把 reader 里的 ReplaceAll 拿掉，这一格当场红。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fenceProbeSrc 一份带注释行、嵌套块和两个顶层函数的最小语料：注释用来打「剥注释」的 reader，
// 第二个 func 用来打「切到下一个顶层 func」的 cutter。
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

// writeProbePair 把同一份正文按 LF / CRLF 各写一个文件，返回两条绝对路径。
func writeProbePair(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	lfPath := filepath.Join(dir, "probe_lf.go")
	crlfPath := filepath.Join(dir, "probe_crlf.go")
	crlf := strings.ReplaceAll(fenceProbeSrc, "\n", "\r\n")
	if err := os.WriteFile(lfPath, []byte(fenceProbeSrc), 0o600); err != nil {
		t.Fatalf("写 LF 夹具失败：%v", err)
	}
	if err := os.WriteFile(crlfPath, []byte(crlf), 0o600); err != nil {
		t.Fatalf("写 CRLF 夹具失败：%v", err)
	}
	// 夹具自己不配合就等于没测：CRLF 那份必须真的带 \r。
	raw, err := os.ReadFile(crlfPath)
	if err != nil || !strings.Contains(string(raw), "\r\n") {
		t.Fatalf("CRLF 夹具没落出 \\r\\n（err=%v）", err)
	}
	return lfPath, crlfPath
}

func TestFenceHelpersAreLineEndingIndependent(t *testing.T) {
	lfPath, crlfPath := writeProbePair(t)

	lfSrc, crlfSrc := readImplSource(t, lfPath), readImplSource(t, crlfPath)
	if strings.Contains(crlfSrc, "\r") {
		t.Fatal("readImplSource 出来的正文里还有 \\r：折行尾的那一步被拿掉了")
	}
	if lfSrc != crlfSrc {
		t.Fatal("同一份正文按 LF 与 CRLF 各读一次，结果不同：reader 不再与行尾无关")
	}

	sig := "func probeTarget()"
	lfBody, crlfBody := implFuncBody(t, lfSrc, sig), implFuncBody(t, crlfSrc, sig)
	if lfBody != crlfBody {
		t.Fatalf("抽出的函数体不一致：LF=%q CRLF=%q", lfBody, crlfBody)
	}
	// 只切出一行 = 这格在空集上自证，必须让多行锚点真的被切进来。
	if !strings.Contains(lfBody, "\n\t\tprobeUse(v)\n") {
		t.Fatalf("函数体里没抽到那行嵌套调用，语料或定位改了：%q", lfBody)
	}
}
