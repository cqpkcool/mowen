package web

import (
	"regexp"
	"strings"
	"testing"
)

// TestStaticModelNodeCompactChipOpensConfigTab 节点图标的压缩入口：markup ↔ 单击分派 ↔ CSS ↔ 后端接线四方。
//
// 2026-09-24 裁定把卡片左下角那枚 .rf-ccompact 芯片删掉，入口改到节点图标（单击开「配置」Tab）。
// 每一条失效都是静默的，且都要重新 build 才在 e2e 里看得见：
//   - 旧芯片形状被「顺手补回」→ 屏幕上出现两个入口，而分派只认图标，芯片那枚点了没反应；
//   - 挂指针的判据退回 AL_CONFIG_TAB_TYPES（含 repl）→ repl 图标看着能点，点开配置页里根本没有压缩段；
//   - click 分派与渲染侧的选择器改名不同源 → 单击图标仍选中节点，但停在「基本信息」Tab；
//   - CSS 那两条 .rf-cicon 规则被当死码删掉 → 图标注释里写明了为什么必须单独放行事件
//     （卡片本体在 .rf-cbody{pointer-events:none} 里），删了就等于整个入口消失且无任何报错；
//   - 后端某个调 LLM 的执行器漏接三步走 → 面板填得明白、保存也落库，运行时那一路压根不压。
func TestStaticModelNodeCompactChipOpensConfigTab(t *testing.T) {
	al := jsStripLineComments(readStatic(t, "agentloop.js"))

	// 1) 反向围栏：旧芯片形状一处都不许留（含注释外的代码与 CSS）。
	for _, src := range []struct{ name, body string }{
		{"agentloop.js", al},
		{"style.css", jsStripLineComments(readStatic(t, "style.css"))},
	} {
		for _, dead := range []string{"rf-ccompact", "open-compact"} {
			if i := strings.Index(src.body, dead); i >= 0 {
				t.Fatalf("%s 残留已撤除的压缩芯片形状 %q：%s", src.name, dead, contractSnippet(src.body, i))
			}
		}
	}

	// 2) 渲染侧：指针类只按 AL_COMPACT_TYPES 那 7 类挂，且与悬停标题同一个判据、同一段。
	body := regexp.MustCompile(`(?s)function\s+renderNodes\(\)\s*\{(.*?)\n    \}`).FindStringSubmatch(al)
	if body == nil {
		t.Fatal("未定位到 agentloop.js 的 renderNodes()（改名或换签名需同步本测试）")
	}
	if !strings.Contains(body[1], "var icoCls = 'rf-cicon rf-b-' + esc(n.type);") {
		t.Fatalf("renderNodes 不再产出 .rf-cicon 图标（入口长在哪个元素上？）：%s", contractSnippet(body[1], 0))
	}
	gate := regexp.MustCompile(`(?s)if \(AL_COMPACT_TYPES\.indexOf\(n\.type\) >= 0\) \{(.*?\n        \})`).FindStringSubmatch(body[1])
	if gate == nil {
		t.Fatal("renderNodes 里已无「if (AL_COMPACT_TYPES.indexOf(n.type) >= 0)」那一段：入口判据换宿主了？")
	}
	if !strings.Contains(gate[1], "icoCls += ' rf-cicon-cfg';") {
		t.Fatal("图标入口的指针类不再由 AL_COMPACT_TYPES 挂出（退回 AL_CONFIG_TAB_TYPES 就是给 repl 挂假入口）")
	}
	if !strings.Contains(gate[1], "（单击图标配置本节点）") {
		t.Fatal("压缩悬停标题不再声明「单击图标配置本节点」：入口手法与标题各说各话")
	}
	if n := strings.Count(al, "rf-cicon-cfg"); n != 2 {
		t.Fatalf("rf-cicon-cfg 应恰好出现 2 次（渲染 1 次 + 单击分派 1 次），实际 %d 次 —— 多出来的一方就是私接的第三处", n)
	}

	// 3) 分派侧：单击命中图标 → 落到「配置」Tab；拖动中松手与运行态两道上 guard 都在。
	if !strings.Contains(al, `closest('.rf-cicon-cfg')`) {
		t.Fatal("click 分派的选择器与渲染侧不再同源（改一边就等于单击图标停在基本信息 Tab）")
	}
	if !strings.Contains(al, `alOpenNodeModal(n, null, { tab: 'config' })`) {
		t.Fatal("单击图标不再直达「配置」Tab：压缩段在配置页里，停在别的 Tab 等于没有入口")
	}
	clickDisp := regexp.MustCompile(`(?s)addEventListener\('click', function \(e\) \{(.*?)\n    \}\)`).FindStringSubmatch(al)
	if clickDisp == nil {
		t.Fatal("未定位到 viewport 上的 click 分派（图标入口靠它，改名或换签名需同步本测试）")
	}
	for _, guard := range []string{"if (isRunning()) return;", "if (cv.dragMoved) return;"} {
		if !strings.Contains(clickDisp[1], guard) {
			t.Fatalf("click 分派缺 guard %q：拖完松手会误开弹窗，运行中点开的是改不动的配置", guard)
		}
	}

	// 4) CSS 三条：图标单独放行事件 + 指针 + 悬停高亮，删任一条入口就静默失效。
	css := readStatic(t, "style.css")
	if !strings.Contains(css, ".rf-cnode .rf-cicon { pointer-events: auto; }") {
		t.Fatal("style.css 缺 .rf-cnode .rf-cicon 的 pointer-events: auto：卡片本体是 pointer-events:none，图标不单独放行就点不到")
	}
	cssRule(t, ".rf-cnode .rf-cicon-cfg")
	cssRule(t, ".rf-cnode .rf-cicon-cfg:hover")

	// 5) 成员判据：前端 7 类 ↔ 后端 newNodeCompactionTrace 的执行器。
	//    validate 复用 judge 的执行器（runEval(ctx, "validate")），所以它在 nodes 包里对应 judge.go + validate.go 两处。
	types := jsArrayStrings(t, al, "AL_COMPACT_TYPES")
	want := []string{"e2e", "intent", "judge", "model", "plan", "summarize", "validate"}
	eqSet(t, "压缩入口 AL_COMPACT_TYPES ↔ 裁定批下来的 7 类调 LLM 节点", types, want)
	pkgSrc := readGoPkg(t, "../loop/nodes")
	if n := strings.Count(pkgSrc, "newNodeCompactionTrace(ctx)"); n < 6 {
		t.Fatalf("loop/nodes 里 newNodeCompactionTrace(ctx) 的调用点应覆盖 6 个执行器（judge 那份被 validate 共用），实际 %d 处 —— 少的那类就是假旋钮", n)
	}
	if !strings.Contains(pkgSrc, `e.runEval(ctx, "validate")`) {
		t.Fatal("validate 不再复用 JudgeExecutor.runEval：它拿不到压缩接线，图标点开是空的")
	}
}
