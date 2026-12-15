package web

// 录入密度接线围栏（2026-11-12 用户裁定：「一行录入布局个数需要根据内容长度进行调整，
// 不要都一行布局一个录入框」）。
//
// 三条口径：① 列数与跨度必须**现量内容**（canvas 按控件字量测值 / placeholder / 最长 option），
// 不许退回写死 2 列 3 列；② 文本域 / 组合块 / 语义长键独占整行，窄窗降列；
// ③ 只改排布，控件皮与配色仍由 37 和原基线管，本层一条颜色字号声明都不写。

import (
	"regexp"
	"strings"
	"testing"
)

func TestStatic_FormDensityMeasuresContentWidth(t *testing.T) {
	js := readSplitShard(t, "static/split/app.js/16z-form-align.js")
	for _, needle := range []string{
		"measureCtx.measureText(s)", // 按控件自身字号现量内容宽，不按字符数拍脑袋
		"getComputedStyle(el)",
		"main.value || main.placeholder",
		"main.options[i].textContent", // 下拉按最长档位文案
		"DENSE_MIN_CTRL",              // 窄窗降列
		"DENSE_MAX_COLS",
		"DENSE_LONG_HINT", // URL / Key / 路径 / 提示词按语义放宽
		"cfg-wide",        // 多行长文本整格独占
		"DENSE_SKIP_PARENT",
		"denseKeepC",
		"finishDensity()", // 收尾统一摘失效标记，避免观察器自激
		"density(host, px)",
		"'--fa-cols'",
		"'--fa-span'",
		".fa-dense",
		".fa-wide",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("16z 少了 %s：一行几格会退回「写死列数」或隐藏面板被反压出来", needle)
		}
	}
	// 两列几何只住 35、密度几何只住 38；JS 只写变量与标记。
	if strings.Contains(js, "grid-template-columns") {
		t.Errorf("16z 不该自己写网格列定义：几何统一由 CSS 分片收口")
	}
}

func TestStatic_FormDensityCSSIsLayoutOnly(t *testing.T) {
	css := readSplitShard(t, "static/split/style.css/38-form-density.css")
	for _, needle := range []string{
		"grid-template-columns: repeat(var(--fa-cols, 1), minmax(0, 1fr)) !important",
		"grid-column: span var(--fa-span, 1) !important",
		".fa-wide",
		"grid-column: 1 / -1 !important",
		"display: none !important", // hidden / 面板切换反压
		"column-gap: var(--fa-grid-gap, 14px) !important",
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("38 少了 %s：录入区不会按内容长度分列，或隐藏面板会被显示出来", needle)
		}
	}
	for _, banned := range []string{"color:", "font-size:", "background:", "border:", "border-radius:"} {
		if strings.Contains(css, banned) {
			t.Errorf("38 出现 %s：密度层不许另造一套皮，控件尺寸唯一出处是 37", banned)
		}
	}
}

// 面板 / 子页签切换后必须同步重排一次（2026-11-21 用户报「上下文与工具有重复数据」）。
// 真相是隐藏面板里的录入项没被量过，切换露出后 align 还等 60ms 观察器防抖，
// 于是先按单列画一帧、再跳成多列，看着像同一批字段画了两遍。修法是在切换函数里
// 同步调 faAlignNow。这里逐个函数体核对，漏一个就有一处面板仍在闪单列。
func TestStatic_FormDensityRealignsOnPanelSwitch(t *testing.T) {
	js := readSplitShard(t, "static/split/app.js/02-dialogs-ctx-usage.js")
	if !strings.Contains(js, "function realignVisibleForm()") ||
		!strings.Contains(js, "window.faAlignNow") {
		t.Fatal("02 少了同步重排 helper：切换面板不会再对齐，会闪一帧单列")
	}
	// 逐个抓 function switchXxx(...) { ... } 的简单函数体（到第一个独占一行的 } 为止）。
	bodyRe := regexp.MustCompile(`(?s)function (switch\w+)\([^)]*\) \{(.*?)\n  \}`)
	found := map[string]bool{}
	for _, m := range bodyRe.FindAllStringSubmatch(js, -1) {
		found[m[1]] = strings.Contains(m[2], "realignVisibleForm()")
	}
	for _, name := range []string{
		"switchWorkerCat", "switchGlobalCat", "switchRuntimeSub",
		"switchWorkerRuntimeSub", "switchWorkerCapSub", "switchDefaultsSub",
	} {
		if ok, seen := found[name]; !seen {
			t.Errorf("02 找不到切换函数 %s：面板切换路径变了，需更新本围栏", name)
		} else if !ok {
			t.Errorf("%s 没有同步重排：切到该面板会先闪一帧单列，看着像字段画了两遍", name)
		}
	}
}

// 传了 filterGroup 的面板不再渲染动态分组标题（2026-11-21 用户红框报「重复内容」）。
// 这类面板的 HTML 旁已有 .maint-form-subtitle（更完整的文案）+ tab 名，再渲染一行
// cfg-group-title 就成了三层重复标题。收集端按 input id 取值，删掉标题节点无损。
func TestStatic_FormDensityNoDuplicateGroupTitle(t *testing.T) {
	js := readSplitShard(t, "static/split/app.js/14-model-table-config.js")
	if !strings.Contains(js, "if (!filterGroup) container.appendChild(el('div', 'cfg-group-title', g))") {
		t.Error("14 的 renderConfigFields 无条件渲染 cfg-group-title：单分组面板会与副标题/tab 名形成三层重复标题")
	}
}

// 运行参数四个子面板不再写死 .maint-form-subtitle（2026-11-21 用户红框报「不要框起来的文字」）。
// tab 名已经表明是哪一族参数，面板里再放一行「调度与连接参数 / 对话模式配置 / …」
// 纯属重复；加上已删的动态分组标题，曾叠成三层。worker 弹窗与全局配置两处都要干净。
func TestStatic_FormDensityNoRuntimeSubtitle(t *testing.T) {
	for _, shard := range []string{
		"static/split/index.html/02-modal-worker-model",
		"static/split/index.html/01-head-layout",
	} {
		html := readSplitShard(t, shard)
		// 这四个面板里原本各有一枚副标题 div；逐组核对整段已不含它。
		for _, sub := range []string{"schedule", "chatmode", "context", "guard"} {
			open := strings.Index(html, `class="cap-sub-pane" data-sub="`+sub+`"`)
			if open < 0 {
				open = strings.Index(html, `class="cap-sub-pane active" data-sub="`+sub+`"`)
			}
			if open < 0 {
				t.Errorf("%s 找不到运行参数子面板 %s", shard, sub)
				continue
			}
			end := strings.Index(html[open:], "</div>")
			if end < 0 {
				continue
			}
			block := html[open : open+end]
			if strings.Contains(block, "maint-form-subtitle") {
				t.Errorf("%s 的 %s 面板仍有写死副标题（用户不要框起来那行文字）", shard, sub)
			}
		}
	}
}

func TestStatic_FormDensityShardIsRegistered(t *testing.T) {
	doc := readRepoFile(t, "../../../docs/project-function-map.md")
	for _, needle := range []string{
		"style.css/38-form-density.css",
		// 只钉「§1 有 style.css 片数声明」：具体片数由
		// TestFunctionMapSplitShardsBidirectional 与磁盘双向核对，写死数字会在每次
		// 新增分片时制造一条假红（2026-11-12 新增 39 分片时踩过一次）。
		"style.css/NN-*",
	} {
		if !strings.Contains(doc, needle) {
			t.Errorf("功能地图少了 %s：分片双向核对会红", needle)
		}
	}
}
