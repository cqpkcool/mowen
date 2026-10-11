package app

// 文本围栏的行尾对照（口径同 internal/chat 与 internal/agent/impl 的同名文件）。
//
// 为什么这一格值得单独存在：本包两条判据都靠「切出一个多行块再 Contains」，
// 而切点字面里带 \n。工作树是 CRLF（实测 777 份 .go 里 696 份带 \r\n，2026-10-07 量的），
// 于是 strings.Index 找不到切点。2026-10-07 的真红就是这一形：
// `TestAutostartWritesOnlyOnExplicitAction` 报「动作分派块缺 case "enable"」等四条，
// 而 autostart_cli.go 里那四条**一字不差都在**——红来自 body 被切成头三个字节。
// 少折行尾不会 Fatal，只会让判据切到空，症状是假红或假绿，两种都比报错难发现。

import (
	"os"
	"strings"
	"testing"
)

// fenceText 是本包文本围栏**唯一**的折行尾处：两个 reader（`mustReadAppFile`、
// `desktop_pack_fence_test.go` 的 readMustLF）都调它，下游的切块与 Contains 一律只看 LF。
// 别在 helper 里再折一次——两处都折的那份保护变异测试杀不掉。
//
// 为什么必须有这一步：本仓库的工作树是 CRLF（实测 777 份 .go 里 696 份带 \r\n，2026-10-07 量的），
// 而带 \n 的锚点字面在 CRLF 正文里**根本找不到**（那一行是 "\t}\r\n"）。真红发生过一次：
// TestAutostartWritesOnlyOnExplicitAction 报「动作分派块缺 case "enable"」等四条，
// 而 autostart_cli.go 里那四条一字不差都在 —— strings.Index 回 -1，块被切成头三个字节。
// 症状是假红而不是报错，所以下面这一格拿真 CRLF 文件对着量。
func fenceText(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// 喂真源文件的两份行尾，要求切块结果**逐字相同且非空**；再钉「夹具确实是 CRLF」这一条前置，
// 否则这个对照会在某台机器上退化成自己比自己。
//
// 两条腿都必须走 mustReadAppFile：折行尾的那一步住在那里（fenceText 是唯一出处），
// 拿掉它 ⇒ CRLF 那条腿切出空块 ⇒ 这一格红。
func TestFenceHelpersAreLineEndingIndependent(t *testing.T) {
	raw, err := os.ReadFile("autostart_cli.go")
	if err != nil {
		t.Fatalf("读 autostart_cli.go 失败：%v", err)
	}
	lf := fenceText(string(raw))
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	if !strings.Contains(crlf, "\r\n") {
		t.Fatal("CRLF 夹具里落不出 \\r\\n，这一格退化成恒真")
	}
	// 前置：拿掉归一化的朴素切法在这份 CRLF 夹具上确实切不出东西（这才说明本对照咬得动）。
	if strings.Index(crlf, "\n\t}\n") >= 0 {
		t.Fatal("这份夹具里居然找到了 \\n\\t}\\n —— 它不是 CRLF，本对照失去意义")
	}
	dir := t.TempDir()
	lfPath, crlfPath := dir+"/probe_lf.go", dir+"/probe_crlf.go"
	if err := os.WriteFile(lfPath, []byte(lf), 0o600); err != nil {
		t.Fatalf("写 LF 夹具失败：%v", err)
	}
	if err := os.WriteFile(crlfPath, []byte(crlf), 0o600); err != nil {
		t.Fatalf("写 CRLF 夹具失败：%v", err)
	}

	blockLF, blockCRLF := autostartSwitchBlock(mustReadAppFile(t, lfPath)),
		autostartSwitchBlock(mustReadAppFile(t, crlfPath))
	if blockLF == "" || blockCRLF == "" {
		t.Fatalf("切块结果为空（LF=%v CRLF=%v）：reader 不再折行尾，本包所有带 \\n 的锚点都会静默不匹配",
			blockLF != "", blockCRLF != "")
	}
	if blockLF != blockCRLF {
		t.Fatalf("同一份正文按 LF 与 CRLF 各切一次结果不同：切块 helper 不再与行尾无关\nLF=%d 行 CRLF=%d 行",
			strings.Count(blockLF, "\n"), strings.Count(blockCRLF, "\n"))
	}
	// 切出来的必须是「整块」而不是前几行：四条片段一条都不能少。
	for _, frag := range []string{`case "enable":`, "autostart.Enable(target, entry)", `case "disable":`, "autostart.Disable(target, entry)"} {
		if !strings.Contains(blockCRLF, frag) {
			t.Errorf("CRLF 那份切出的块里没有 %s（切点被行尾打穿了）", frag)
		}
	}
	if !strings.HasSuffix(blockLF, "\n\t}\n") {
		t.Errorf("切出的块应当正好以那一个 switch 的收尾花括号结束，实得尾部 %q", tail(blockLF))
	}
}

func tail(s string) string {
	if len(s) > 12 {
		return s[len(s)-12:]
	}
	return s
}
