package web

// 配置面板「下拉档位显示中文文案而不是落盘 token」这条跨语言缝的围栏（2026-10-29）。
//
// 文案的权威在 config 包的 optionLabels（aimgmt_fields.go），emit 在 aimgmt.go 的 schema 那一段，
// 读取在 renderConfigFields 的 select/enum 分支。三段里任何一段断掉都不报错：面板照旧渲染、
// 照旧能选能存，只是那一档又变回看不懂的 local / v6 / windows（用户 2026-10-29 实报的形状）。
//
// 分层：文案**内容**的判据在 config 包（aimgmt_option_labels_test.go），本文件只管跨语言的缝——
// 前端只许读 schema 下发的键、且不许再自备第二张对照表（旧表只喂得起一族，是这次的病根）。

import (
	"strings"
	"testing"
)

// TestStaticConfigEnumLabelsComeFromSchema 下拉的标签只来自后端 optionLabels。
func TestStaticConfigEnumLabelsComeFromSchema(t *testing.T) {
	js := readStatic(t, "app.js")
	render := jsFnRange(t, js, "renderConfigFields")

	i := strings.Index(render, "f.type === 'select' || f.type === 'enum'")
	if i < 0 {
		t.Fatal("renderConfigFields 里定位不到 select/enum 那一支（改名或拆分支要同步本围栏）")
	}
	// 只截那一支：别的分支里也有 op.textContent，让它替下拉过关就是假绿。
	seg := render[i:]
	if j := strings.Index(seg, "} else if"); j > 0 {
		seg = seg[:j]
	}
	for _, want := range []string{"var labels = f.optionLabels || {};", "op.textContent = labels[o] || o;"} {
		if !strings.Contains(seg, want) {
			t.Fatalf("下拉那一支不再含 %q：文案来源断了，档位退回显示落盘 token", want)
		}
	}
	// 反向：前端不许再藏一张私有对照表。旧那张 modeLabels 只覆盖 defaultMode 一族，
	// 其余五族（含 OCR 引擎五档）一路显示 token 到现在——第二张表必然只喂得起一部分。
	if strings.Contains(render, "modeLabels") {
		t.Fatal("renderConfigFields 里还留着 modeLabels：档位文案必须单点来自后端 optionLabels")
	}

	// 跨语言同名：后端 emit 的键改了名而前端没跟，编译、测试、日志全都不响，
	// 只有面板上那一档悄悄退回 token。
	back := readGo(t, "../config/aimgmt.go")
	if !strings.Contains(back, `s.Put("optionLabels", labels)`) {
		t.Fatal(`config/aimgmt.go 不再 s.Put("optionLabels", labels)：schema 里没有文案，前端读到的永远是 undefined`)
	}
	if !strings.Contains(back, `s.Put("options", jsonx.StrArray(f.opts))`) {
		t.Fatal(`config/aimgmt.go 不再 s.Put("options", …)：档位清单没下发，下拉里一项都没有`)
	}
}
