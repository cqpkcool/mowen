package web

import (
	"os"
	"regexp"
	"sort"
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

	// 2) 渲染侧：指针类只按 AL_COMPACT_TYPES 那一串挂，且与悬停标题同一个判据、同一段。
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
	// 取窗必须**按宿主点名**：整本拼接后的静态资源里，「全文第一个 addEventListener('click', function (e) {」
	// 会被更早的分片抢走（01 片 Word 模板那枚清除按钮的监听就排在 03 之前），抓错宿主时报的是「缺 guard」，
	// 看着像产品把守卫丢了——那是一条会把人引到错文件上的红。
	clickDisp := regexp.MustCompile(`(?s)viewport\.addEventListener\('click', function \(e\) \{(.*?)\n    \}\)`).FindStringSubmatch(al)
	if clickDisp == nil {
		t.Fatal("未定位到 viewport 上的 click 分派（图标入口靠它，改名或换签名需同步本测试）")
	}
	// 锚点落对了没有要自己证明：这一段里必须真有图标那一路的分派。将来若又冒出第二处 viewport 的
	// click 监听，这里会红着说「抓错块」，而不是把别人的监听当宿主、再冤一句「guard 没了」。
	if !strings.Contains(clickDisp[1], "closest('.rf-cicon-cfg')") {
		t.Fatalf("viewport 的 click 分派里没有 .rf-cicon-cfg 那一路（抓错了块，或入口已换宿主）：\n%s", clickDisp[1])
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

	// 5) 成员判据：前端 AL_COMPACT_TYPES ⇔ 后端「执行器真接了压缩接线」的那几类。
	//    这一串从后端源码现推，测试里不留第二份手抄名字：手抄那份在本次改动里就陈旧过
	//    （约束节点进了前端名单、后端也接好了线，7 类清单没跟着长 ⇒ 把一条真改动读成「前端私挂了一类」）。
	types := jsArrayStrings(t, al, "AL_COMPACT_TYPES")
	pkgSrc := readGoPkg(t, "../loop/nodes")
	want := compactWiredNodeTypes(t, "../loop/nodes")
	// validate 是唯一没有自己那份接线的一类，它成立的理由在这里当场证明而不是当已知用：
	// 它复用 judge 的执行器，复用一旦断掉图标点开就是空的——那时该给它自己接线，而不是把它从清单里删掉。
	if !strings.Contains(pkgSrc, `e.runEval(ctx, "validate")`) {
		t.Fatal("validate 不再复用 JudgeExecutor.runEval：它拿不到压缩接线，图标点开是空的")
	}
	want = append(want, "validate")
	sort.Strings(want)
	eqSet(t, "压缩入口 AL_COMPACT_TYPES ⇔ 后端接了压缩接线的节点类型", types, want)
}

// compactWiredNodeTypes 从后端源码现推「哪几类节点的执行器真的接了压缩接线」。
// 逐个非测试文件找 `tr := newNodeCompactionTrace(ctx)` 这一手（定义那份与文档注释里的缩进示例都不算），
// 命中就把它 Type() 返回的 loopdao 常量换成真实节点键收进清单；常量表同样从 loop/dao 源码读，
// 所以这条链上没有一环是手抄的。
func compactWiredNodeTypes(t *testing.T, dir string) []string {
	t.Helper()
	keys := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^[ 	]*(LoopNode\w+)[ 	]*=[ 	]*"([^"]+)"`).FindAllStringSubmatch(readGoPkg(t, "../loop/dao"), -1) {
		keys[m[1]] = m[2]
	}
	if len(keys) == 0 {
		t.Fatal("loop/dao 里抽不出 LoopNode* 常量表：节点键的出处换了？")
	}
	callRe := regexp.MustCompile(`(?m)^[ 	]*tr := newNodeCompactionTrace\(ctx\)$`)
	typeRe := regexp.MustCompile(`(?s)func \(\w+ \*?[A-Z]\w*\) Type\(\) string \{[ 	]*return loopdao\.(LoopNode\w+)`)
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取目录 %s 失败：%v", dir, err)
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src := readGo(t, dir+"/"+e.Name())
		if !callRe.MatchString(src) {
			continue
		}
		m := typeRe.FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("%s 接了压缩接线却抽不出 Type() 返回的节点键（签名换了？同步本测试）", e.Name())
		}
		key, ok := keys[m[1]]
		if !ok {
			t.Fatalf("%s 返回的常量 %s 不在 loop/dao 的 LoopNode* 表里", e.Name(), m[1])
		}
		out = append(out, key)
	}
	if len(out) < 7 {
		t.Fatalf("后端接了压缩接线的执行器只剩 %d 类（既有下限 7）：少的那类在面板上就是假旋钮", len(out))
	}
	sort.Strings(out)
	return out
}
