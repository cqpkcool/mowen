// 画布「打开时那一眼」的缩放围栏。
//
// 判据为什么住在静态而不是行为用例里：这条承诺的观测面是**人打开画布看到的那一格比例**，
// 纯函数拿不到视口尺寸（fitView 读 getBoundingClientRect + cv.scale + applyTransform，
// 三样都在闭包里），浏览器那一路本仓没有 agentloop 画布的 e2e 套件。
// 而这一格恰好是 2026-10-19 用户报的那条：默认打开是 166%，卡片上的中文被放大到发虚，
// 右下角的读数跟着说谎。修法是一行上限，漂回 RF_CV_MAX 只需要一次「统一常量」的重构。
package web

import (
	"regexp"
	"strings"
	"testing"
)

// jsCodeOnly 剥掉前端源码里的注释（整行的 `//` 与 `/* */` 段），只留代码。
//
// 这一族必须剥：fitView 里那句「上限刻意是 1 而不是 RF_CV_MAX」的说明与它要判的对象同形，
// 不剥的话「不许再指回 RF_CV_MAX」这条反向判据会在解释自己为什么成立的那段注释上恒红。
// 同族口径本仓已立多次（static_branch_contract_test.go、static_user_memory_contract_test.go）。
var jsBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

func jsCodeOnly(t *testing.T, src string) string {
	t.Helper()
	src = jsBlockComment.ReplaceAllString(src, "")
	var kept []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		kept = append(kept, line)
	}
	out := strings.Join(kept, "\n")
	if !strings.Contains(out, "function fitView(") {
		t.Fatalf("剥注释把 fitView 一起剥掉了（读法已经不对，本文件的判据全会静默失真）")
	}
	return out
}

// jsAgentloopFn 抽出 agentloop.js 里那一枚**四层缩进**的函数体（fitView / zoomBy 这类住在画布闭包里的）。
//
// 现成的 jsFnRange 收到 `\n  }` 为止，套在这种嵌套函数上会把后面的兄弟函数一起吞进来，
// 「这个函数里没有 RF_CV_MAX」那条判据当场失真，所以按它自己的收口（`\n    }`）切。
func jsAgentloopFn(t *testing.T, src, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)function\s+` + regexp.QuoteMeta(name) + `\(.*?\n    \}`)
	body := re.FindString(src)
	if body == "" {
		t.Fatalf("前端未定位到函数 %s（改名或换缩进需同步本围栏）", name)
	}
	return body
}

// TestCanvasFitViewNeverUpscales 打开画布/自动布局/按 F 复位这三条入口共用 fitView，
// 它的上限必须是 1（只缩不放），而手动放大那一条的上限必须仍是 RF_CV_MAX。
//
// 两个方向各自钉一次，是因为「顺手把两边统一成一个常量」正好是这一族最可能的死法：
//   - fitView 上限漂回 RF_CV_MAX ⇒ 节点少、视口大时算出 1.66 倍，出厂画布每次打开都比实际大六成；
//   - zoomBy 的上限被一起 clamp 成 1 ⇒ 用户自己点放大没反应，那句「要看清就自己点放大」变成谎话。
func TestCanvasFitViewNeverUpscales(t *testing.T) {
	js := jsCodeOnly(t, readStatic(t, "agentloop.js"))

	fit := jsAgentloopFn(t, js, "fitView")
	if !strings.Contains(fit, "Math.min(1, s)") {
		t.Fatal("fitView 里那句「上限是 1」不见了：打开画布会按视口把内容放大（用户 2026-10-19 报的 166% 就是这个）")
	}
	if !strings.Contains(fit, "Math.max(0.3,") {
		t.Fatal("fitView 的下限不见了：节点铺得很开时算出的比例能把卡片压成一像素宽的条")
	}
	if strings.Contains(fit, "RF_CV_MAX") {
		t.Fatal("fitView 又把上限指回 RF_CV_MAX（2.0）：这一格刻意不用那个常量，它管的是手动放大的顶")
	}

	zoom := jsAgentloopFn(t, js, "zoomBy")
	if !strings.Contains(zoom, "RF_CV_MAX") {
		t.Fatal("手动放大那一条的上限也被 clamp 了：「要看清就自己点放大」这句退路从此不成立")
	}
}
