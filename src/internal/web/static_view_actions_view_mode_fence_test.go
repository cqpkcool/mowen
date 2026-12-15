package web

// 三形首页标签式预览「视图族」的静态围栏（⑫，2026-11-07）。
//
// 这一族从主围栏片 static_view_actions_fence_test.go 里搬出来单独成片：
// 主片已经贴着体量围栏那 1000 行的天花板，而视图族这几条核对（回执点名、
// 两张表是唯一出处、落点双向、浏览真让位、母版不借用浏览）只增不减。
// 分片同包，ovBetween / ovSet / ovSorted / ovThemeEntry 这些助手沿用主片那一份。

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestViewActionsViewModesNameTheirOwnMode 视图族三枚钮（⑫，2026-11-07）。
//
// 旧形状是 ovView 三枚共用一句「已切换到该视图模式（可再点一次还原）」：
// 那一句念不出用户按的是哪一式（Word 的大纲视图与 PPT 的幻灯片母版回执一模一样），
// 而 xlsx 的「分页预览／页面布局」映射到 ov-view-outline／ov-view-normal，
// 这两式在 33-view-actions.css 里根本没有落到 .xv- 那一层的规则——屏上一个像素没动，
// 回执却报成功。和批次 60 那批（十条版式、数字格式）同族，只是这一族此前漏网。
//
// 五组核对：
//
//	① ovView 必须按「这一式在这一形」点名，且拿的是按钮 label（用户看得见的那个词）；
//	  泛化模板与「还原为页面视图」那句旧文案判死。
//	② 名字表／效果表是两份唯一出处，三式清单走 Object.keys，硬编码那份判死。
//	③ 落点双向核对：某一形在这一式的两张表里授权过 ⇔ 33 片里真有 .cls .kind- 的规则。
//	  单看 CSS 或单看表都会假绿：表多一格＝报成功而屏上没东西，表少一格＝画得出却说没有落点。
//	④ 母版两枚走只读回执，不许借用「幻灯片浏览」那一屏（念出去的功能名须与按的那枚一致）。
//	⑤ e2e 那条判据三形各一条、数到三才算齐（改名/删一条＝判据缺腿）。
func TestViewActionsViewModesNameTheirOwnMode(t *testing.T) {
	dispatch := readRepoFile(t, ovDispatchShard)
	css := readRepoFile(t, ovCSSShard)
	e2e := readRepoFile(t, filepath.Join(repoRootOf(t), "e2e/verify_view_actions.js"))

	view := ovBetween(t, dispatch, "function ovView(", "\n  }\n")
	// ① 回执点名本式，且落不到那形要走诚实拒绝。
	for _, need := range []string{"ovViewDrawn(cls, kind)", "OV_VIEW_NAMES[cls][kind]",
		"OV_VIEW_EFFECT[cls][kind]", "上没有可显示的落点", "屏上未改动）', true)"} {
		if !strings.Contains(view, need) {
			t.Errorf("16r 的 ovView 缺 %q：这一式的回执会念不出用户按的是哪一枚", need)
		}
	}
	if !strings.Contains(dispatch, "function ovView(panel, kind, cls, label)") {
		t.Error("16r 的 ovView 没接按钮 label：拒绝时会念类名而不是用户看得见的那个词")
	}
	if !strings.Contains(dispatch, "ovView(panel, kind, arg, label)") {
		t.Error("16r 的分派没把按钮 label 递给 ovView：xlsx 那两枚拒绝时会念类名而不是用户看到的词")
	}
	for _, banned := range []string{"已切换到该视图模式", "已还原为页面视图"} {
		if strings.Contains(view, banned) {
			t.Errorf("16r 的 ovView 又出现 %q：三枚视图钮会重新共用一句模板（标识与功能不符那族）", banned)
		}
	}

	// ② 两张表逐式点名，清单走 Object.keys（手抄那份改名字必漏改）。
	names := ovBetween(t, dispatch, "var OV_VIEW_NAMES = {", "\n  };")
	effects := ovBetween(t, dispatch, "var OV_VIEW_EFFECT = {", "\n  };")
	for _, cls := range []string{"ov-view-reading", "ov-view-outline", "ov-view-normal"} {
		for _, src := range []struct {
			what string
			body string
		}{{"名字表", names}, {"效果表", effects}} {
			if !strings.Contains(src.body, "'"+cls+"'") {
				t.Errorf("16r 的 %s（OV_VIEW_*）缺 %s：这一式要么念不出名字，要么说不出屏上改了啥", src.what, cls)
			}
		}
	}
	if !strings.Contains(dispatch, "Object.keys(OV_VIEW_NAMES)") {
		t.Error("16r 没走 Object.keys(OV_VIEW_NAMES)：三式清单又抄了第二份")
	}
	if strings.Contains(view, "'ov-view-reading', 'ov-view-outline'") {
		t.Error("16r 的 ovView 里又写死了一份三式清单：加一式会漏互斥那一行")
	}

	// ③ 落点双向核对（逐形、逐式）。
	for _, cls := range ovSorted(ovSet(reOvViewClass, names, 1)) {
		nameEntry := ovThemeEntry(t, names, cls)
		effEntry := ovThemeEntry(t, effects, cls)
		for _, kind := range []string{"dv", "pv", "xv"} {
			granted := strings.Contains(nameEntry, kind+": '") && strings.Contains(effEntry, kind+": '")
			drawn := strings.Contains(css, "."+cls+" ."+kind+"-")
			if granted && !drawn {
				t.Errorf("%s 授权给 %s 形，但 33-view-actions.css 里没有 .%s .%s- 的落点：点了屏上没东西",
					cls, kind, cls, kind)
			}
			if drawn && !granted {
				t.Errorf("CSS 画得出 %s 在 %s 形的落点，两张表却没登记：这一式会谎报「没有可显示的落点」", cls, kind)
			}
		}
	}

	// ③′ 幻灯片浏览在 PPT 上的落点必须是「大画布让位」：旧形状那条只把一栏的 display
	//     从 block 改成 flex（.pv-body .pv-thumb-pane），屏上看不出任何「浏览」的样子。
	if !strings.Contains(css, ".ov-view-outline .pv-workspace { display: none; }") {
		t.Error("33-view-actions.css 缺 .ov-view-outline .pv-workspace 那条：浏览不让位，按了等于没按")
	}
	if strings.Contains(css, ".ov-view-outline .pv-body .pv-thumb-pane") {
		t.Error("33-view-actions.css 又出现旧的那条 .pv-body .pv-thumb-pane：浏览只把两栏摊开一点")
	}

	// ④ 母版两枚不许借用「幻灯片浏览」那一屏：那是另一件事，念出去的功能名和用户按的那枚不同。
	tab := ovBetween(t, dispatch, "var OV_TAB_MAP = {", "\n  };")
	specs := readRepoFile(t, ovSpecsShard)
	for _, need := range []string{"'幻灯片母版': ['note'", "'讲义母版': ['note'"} {
		if !strings.Contains(tab, need) {
			t.Errorf("16r 的 OV_TAB_MAP 缺 %q：母版那两枚会重新借用浏览那一屏（标识与功能不符）", need)
		}
	}
	if strings.Contains(tab, "'幻灯片母版': ['view'") {
		t.Error("16r 的「幻灯片母版」又走 view 族：预览读者拿不到母版版式，只能给只读回执")
	}
	if !strings.Contains(specs, "master: ['note'") {
		t.Error("16q 外壳那枚 master 又走 view 族：同上，它会念「已切到幻灯片浏览」")
	}

	// ⑤ e2e 判据名钉住：三形各一条，数到三才算齐。只查「有没有」的话，
	//    改掉其中一条、剩两条撑着同一个前缀，围栏照绿（台账 N10 实测存活过）。
	if n := strings.Count(e2e, "'T8 视图三枚各自点名自己那屏的真改动"); n != 3 {
		t.Errorf("e2e 的 T8 判据应三形各一条（现 %d 条）：改名或删掉一条，视图族的语义判据就缺腿", n)
	}
}
