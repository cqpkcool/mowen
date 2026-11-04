// 这一族围栏钉的是「工作流画布上，输出接口那一下归谁」。
//
// 起因（第 30 轮 N-15）：需求那句「右击那枚输出接口选生成工作流」在有一枚招聘源带着出边时呼不出菜单。
// 根因不在事件代码上，在层叠上：连线只画一棵 svg，z-index 5 压在卡片（z-index 3）之上，
// 而那棵 svg 里除了可见细线还有一条 14px 宽的透明命中带（点它=断开这条连线）。
// 出边的起点正是端口圆心 ⇒ 命中带把 12px 的端口整个盖住，两件事跟着坏：
//
//	① 右击端口的事件落在 path 上、认不出卡片，菜单呼不出来；
//	② 在端口上按下再松开被算成点中了连线，那条连线当场在内存里被点没（界面一句没说，下一次保存就落库）。
//
// 改法照 agentloop 画布那份已经成立的形状：命中层单独一棵 svg 落到卡片之下（z1），可见线与箭头留在 z5。
// 这四条判据就把这几件事钉住：两层真的分了、每样 markup 拼进了对的层、卡片排在两者之间、
// 端口仍是卡片的孩子。数值一律现读不抄：CSS 那一族改的是数字，抄进测试就成了第二本账。
package workflow

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// 三份靶子的仓库内相对路径：渲染画布的前端那一片 + 工作流画布的样式 + agentloop 卡片的样式。
const (
	wfCanvasJSRel  = "src/internal/web/static/split/app.js/16f-workflow.js"
	wfCanvasCSSRel = "src/internal/web/static/split/style.css/23-workflow.css"
	// agentloop 画布的样式：节点卡片那条 .rf-cnode 的 z-index 住在这里，是工作流画布直接复用的那一套。
	alCanvasCSSRel = "src/internal/web/static/split/style.css/06-canvas-committee-reviewer.css"
)

// cssRuleBody 取出选择器那一整条规则的花括号内容（含大括号本身）。sel 不带 " {"。
// 认不出起止就直接判红：这条围栏靠定位说话，静默返回空串就成了空转。
func cssRuleBody(t *testing.T, css string, sel string) string {
	t.Helper()
	i := strings.Index(css, sel+" {")
	if i < 0 {
		t.Fatalf("CSS 里认不出这条规则的选择器：%s", sel)
	}
	j := strings.Index(css[i:], "{")
	k := strings.Index(css[i+j:], "}")
	if k < 0 {
		t.Fatalf("规则 %s 找不到收尾的大括号", sel)
	}
	return css[i+j : i+j+k+1]
}

// cssZIndex 现读一条规则里的 z-index 数值。没有这一格、或值不是数字都判红——
// 「命中层落在卡片之下」这条承诺的全部根据就是这个数。
func cssZIndex(t *testing.T, body string, sel string) int {
	t.Helper()
	m := regexp.MustCompile(`z-index:\s*(-?\d+)`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("规则 %s 里没有 z-index 这一格", sel)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("规则 %s 的 z-index 不是数字：%s", sel, m[1])
	}
	return n
}

// TestWfCanvasSplitsEdgeHitAndVisibleLayers 连线必须画成两棵 svg，且每样 markup 拼进自己那一层。
//
// 契约：wfRenderCanvas 那段里 <svg class="wf-cv-edges-hit" 与 <svg class="wf-cv-edges" 各恰好一枚；
// 命中带那条 path 拼的是 hitSvg，可见线与箭头拼的是 svg（按「这条追加语句到分号为止」判，
// 不按物理行判——可见线与箭头在源码里就是一句跨两行）。
// 抓住的变异：把命中带挪回可见层那串（端口照旧被盖住）、只建一棵 svg、建了却只拼一棵进 world。
func TestWfCanvasSplitsEdgeHitAndVisibleLayers(t *testing.T) {
	root := repoRootFromPkg(t)
	js := readRepoFileOrDie(t, root, wfCanvasJSRel)
	fn := jsFuncBody(t, js, "wfRenderCanvas")

	if c := strings.Count(fn, `'<svg class="wf-cv-edges-hit"`); c != 1 {
		t.Error("命中层那棵 svg 出现 " + strconv.Itoa(c) + " 次，应当恰好 1 次")
	}
	if c := strings.Count(fn, `'<svg class="wf-cv-edges"`); c != 1 {
		t.Error("可见层那棵 svg 出现 " + strconv.Itoa(c) + " 次，应当恰好 1 次")
	}
	if c := strings.Count(fn, `wf-cv-edges-hit" width`); c != 1 || strings.Count(fn, `wf-cv-edges" width`) != 1 {
		t.Error("两棵 svg 没各自带上 world 的宽高（各自不铺满整个世界层就量不到连线）")
	}

	// 命中带只此一枚，而且必须挂在命中层那串变量上。
	if c := strings.Count(fn, `class="wf-cv-hit"`); c != 1 {
		t.Fatal("命中带 path 画出 " + strconv.Itoa(c) + " 枚，应当 1 枚（这条围栏的按变量归类的根据就没了）")
	}
	hitStmt := strings.Index(fn, `hitSvg += '<path class="wf-cv-hit"`)
	if hitStmt < 0 {
		t.Error("命中带没拼进 hitSvg 那一串——它跑到可见层去了，端口照旧会被那条 14px 命中带盖住")
	}
	visStmt := strings.Index(fn, `svg += '<path class="wf-cv-edge"`)
	if visStmt < 0 {
		t.Error("可见线没拼进 svg 那一串（可见层与命中层没真的分开）")
	}
	if visStmt >= 0 {
		// 这一条追加语句到分号为止：箭头与它是同一句，命中带不许出现在这句里。
		end := strings.Index(fn[visStmt:], ";")
		if end < 0 {
			t.Fatal("可见线那条追加语句找不到收尾的分号，围栏没法判它拼了什么")
		}
		stmt := fn[visStmt : visStmt+end]
		if !strings.Contains(stmt, `class="wf-cv-arrow"`) {
			t.Error("箭头不在可见层那串里（箭头没了，方向就读不出来了）")
		}
		if strings.Contains(stmt, `class="wf-cv-hit"`) {
			t.Error("可见层那串里还拼着命中带——两层没真的分开，端口照旧会被命中带盖住")
		}
	}
	// 两棵都得进 world：只建不用，画布上就什么都没有。
	worldAt := strings.Index(fn, `<div class="wf-cv-world"`)
	if worldAt < 0 {
		t.Fatal("认不出 world 那一层的起点")
	}
	world := fn[worldAt : worldAt+200]
	if !strings.Contains(world, "hitSvg + svg") {
		t.Error("world 那一层没把两棵 svg 都拼进去（命中层或可见层没上屏）")
	}
}

// TestWfCanvasHitLayerSitsBelowCards 层叠次序必须是「命中层 < 卡片 < 可见层」。
//
// 三个数全部现读：命中层与可见层在 style.css/23，卡片的 z-index 在 style.css/06（工作流画布直接复用
// 那一套卡片，本窗没有第二条 .rf-cnode 规则，这条前提也在这里钉住）。
// 命中层若跑到卡片之上，端口圆心那条 14px 命中带就又把那一下抢回去了。
func TestWfCanvasHitLayerSitsBelowCards(t *testing.T) {
	root := repoRootFromPkg(t)
	css := readRepoFileOrDie(t, root, wfCanvasCSSRel)
	al := readRepoFileOrDie(t, root, alCanvasCSSRel)

	hitSel := ".wf-canvas .wf-cv-edges-hit"
	visSel := ".wf-canvas .wf-cv-edges"
	hitBody := cssRuleBody(t, css, hitSel)
	visBody := cssRuleBody(t, css, visSel)
	cardBody := cssRuleBody(t, al, ".rf-cnode")

	hi := cssZIndex(t, hitBody, hitSel)
	vi := cssZIndex(t, visBody, visSel)
	ca := cssZIndex(t, cardBody, ".rf-cnode")
	if !(hi < ca && ca < vi) {
		t.Error("层叠次序错了：命中层 " + strconv.Itoa(hi) + " / 卡片 " + strconv.Itoa(ca) +
			" / 可见层 " + strconv.Itoa(vi) + "，必须是命中层 < 卡片 < 可见层")
	}
	// 卡片那条规则里不许另带 pointer-events，否则卡片整棵子树（含端口）不吃事件，①②两条坏法换个样子回来。
	if strings.Contains(cardBody, "pointer-events") {
		t.Error(".rf-cnode 那条规则里出现了 pointer-events——卡片整棵子树不吃事件，端口右击永远呼不出菜单")
	}
	// 两棵容器都不吃事件，只有命中带那条 path 把事件开回来；写反了就是整块连线盖住整个世界。
	if !strings.Contains(hitBody, "pointer-events: none") || !strings.Contains(visBody, "pointer-events: none") {
		t.Error("两棵连线容器的 pointer-events 不都是 none（容器吃事件会把整块画布的点击都抢走）")
	}
	hitPath := cssRuleBody(t, css, ".wf-canvas .wf-cv-hit")
	if !strings.Contains(hitPath, "pointer-events: stroke") {
		t.Error("命中带那条 path 没开 pointer-events: stroke（「点线断开连线」这个功能就没了）")
	}
	// 这一族在本窗只此一份定义，别处再冒一条就推翻了「卡片只有一条规则」的前提。
	if c := strings.Count(css, ".rf-cnode {"); c != 0 {
		t.Error("23-workflow.css 里另有一条 .rf-cnode 规则（出现 " + strconv.Itoa(c) +
			" 次），上面现读的那个 z-index 就不一定是界面上生效的那一个")
	}
}

// TestWfCanvasPaintEdgesLooksUpEachLayerByDataEid 重画连线要按 data-eid 各找各的层。
//
// 旧写法拿 nextElementSibling 串三件（命中带、可见线、箭头），那是同一棵 svg 里的邻居关系；
// 拆成两棵之后这串会静默认不出可见线——拖卡片时连线就跟不上端口。可见性：不报错，只是不动。
func TestWfCanvasPaintEdgesLooksUpEachLayerByDataEid(t *testing.T) {
	root := repoRootFromPkg(t)
	js := readRepoFileOrDie(t, root, wfCanvasJSRel)
	fn := jsFuncBody(t, js, "wfPaintEdges")

	for _, need := range []string{
		"'.wf-cv-edges-hit .wf-cv-hit'",
		"'.wf-cv-edges .wf-cv-edge'",
		"'.wf-cv-edges .wf-cv-arrow'",
	} {
		if !strings.Contains(fn, need) {
			t.Error("重画连线时没在各自的层里现找 " + need)
		}
	}
	if c := strings.Count(fn, "nextElementSibling"); c != 0 {
		t.Error("wfPaintEdges 里还有 " + strconv.Itoa(c) +
			" 处 nextElementSibling（两件不再同棵，那种认法会把可见线认成 undefined）")
	}
	// data-eid 是这一族唯一的对应关系：三件都得带上，否则现找找不到那一条边。
	build := jsFuncBody(t, js, "wfRenderCanvas")
	if c := strings.Count(build, `data-eid="' + esc(e.id) + '"`); c != 3 {
		t.Error("一条边画上 data-eid 的次数是 " + strconv.Itoa(c) + "，应当 3 次（命中带、可见线、箭头各一枚）")
	}
}

// TestWfCanvasPortIsInsideCard 端口必须仍画在卡片那棵子树里。
//
// 「卡片 z3 夹在两棵连线层之间」这条判据的根据是：端口是卡片的孩子，跟着卡片那棵子树一起排在 z3。
// 哪天把端口挪出去独立一层，这条层叠围栏的根据就没了，要跟着改而不是留着空转。
func TestWfCanvasPortIsInsideCard(t *testing.T) {
	root := repoRootFromPkg(t)
	js := readRepoFileOrDie(t, root, wfCanvasJSRel)
	build := jsFuncBody(t, js, "wfRenderCanvas")

	cn := strings.Count(build, `class="rf-cport rf-in"`)
	cf := strings.Count(build, `class="rf-cport rf-out"`)
	if cn != 1 || cf != 1 {
		t.Fatal("画布里认不出那对端口（入 " + strconv.Itoa(cn) + " / 出 " + strconv.Itoa(cf) + "，各应 1 次）")
	}
	cardAt := strings.Index(build, `'<div class="rf-cnode`)
	if cardAt < 0 {
		t.Fatal("认不出卡片那串 html 的起点")
	}
	// 卡片那一串到自己收尾的 </div> 结束（起点之后第一个）：两枚端口必须落在这段范围内，
	// 且端口要排在移除钮之前——把端口挪到 `'</div>' + '<div class="rf-cport …"></div>';` 那种
	// 「尾巴挂在卡片外」的写法上，只数 `</div>';` 会被那行的最后一个引号包进来（漏判），
	// 所以这里按 端口 < 移除钮 < 卡片收尾 的次序判，三者缺一即红。
	cardEnd := strings.Index(build[cardAt:], "</div>';")
	if cardEnd < 0 {
		t.Fatal("认不出卡片那一串的收尾（这条围栏判「端口在不在卡片里」就没法定右边界）")
	}
	btnAt := strings.Index(build, `class="wf-cnode-x"`)
	if btnAt < 0 {
		t.Fatal("认不出卡片上那枚移除钮（端口与它的次序是这条判据的另一半）")
	}
	inAt := strings.Index(build, `class="rf-cport rf-in"`)
	outAt := strings.Index(build, `class="rf-cport rf-out"`)
	for _, p := range []struct {
		name string
		at   int
	}{{"入端口", inAt}, {"出端口", outAt}} {
		if p.at <= cardAt || p.at >= cardAt+cardEnd {
			t.Error(p.name + "没画在卡片那一串的范围内（它得是卡片的孩子，才跟着卡片那棵子树排在两层连线之间）")
		}
		if p.at >= btnAt {
			t.Error(p.name + "排在移除钮之后（那是「挂到卡片外面去」的写法：独立一层的端口不再跟着卡片排 z3，端口又被命中带盖住）")
		}
	}
	if btnAt >= cardAt+cardEnd {
		t.Error("移除钮跑到卡片那一串外面了——上面那条「端口在卡片内」的边界跟着失效，本围栏的根据没了")
	}
}
