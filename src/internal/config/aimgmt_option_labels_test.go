package config

// 档位下拉文案（optionLabels）这一族的判据（2026-10-29）。
//
// 病根是用户实报的那一条：OCR 引擎下拉上写着 local / v6 / windows，没人说明 local 是
// 「PP-OCRv4 → 远程 BYOK → 空结果桩」那条降级链、v6 是「只跑那一本、起不来就报错」。
// 落盘 token 是内部标识，把它当标签画等于没画。
//
// 四条判据各管一种失效长相，前三条现读 fields 表、测试里不抄清单：
//   - 缺文案 / 文案就是 token / 整族一个样 → 面板照旧能用，只是那一档看不懂（本轮暴露的形状）；
//   - emit 那一处断了 → 后端有表、前端拿不到，表现同上且全仓零红；
//   - 孤儿键 → 字段改过名或那一档已删除，那一行永远读不到，缺的那档静默退回 token；
//   - 第四条单独管 OCR 那一族：它是最容易含糊的一族（一档里藏着三条退路），点名到模型名。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// enumFields 现挑出 fields 表里「有下拉档位」的那些格（opts 非空 = 面板上画成 select）。
//
// 六族共用一条判据而不是六条：整类规则写成一条条点名，下一族加进来就没人管了。
func enumFields() []field {
	var out []field
	for _, f := range fields {
		if len(f.opts) > 0 {
			out = append(out, f)
		}
	}
	return out
}

// TestOptionLabelsCoverEveryEnumValue 每一档都必须有一行说人话、且不与同族重复的文案。
func TestOptionLabelsCoverEveryEnumValue(t *testing.T) {
	fams := enumFields()
	if len(fams) == 0 {
		t.Fatal("fields 表里一格 opts 都没有：本判据已与登记表脱节（enum 换了写法要同步这里）")
	}
	for _, f := range fams {
		seen := map[string]string{}
		for _, o := range f.opts {
			label := optionLabels[f.name+"."+o]
			if strings.TrimSpace(label) == "" {
				t.Fatalf("档位 %s.%s 没有面板文案：下拉只会照抄落盘 token %q，用户看不出这一档跑的是哪本模型、哪条流程",
					f.name, o, o)
			}
			if label == o {
				t.Fatalf("档位 %s.%s 的文案就是 token 本身（%q）：这一档等于没解释", f.name, o, o)
			}
			// 整族抄字段名的失败长相：五档下拉每一档长同一张脸，看着像有文案，其实一个字都没区分。
			if label == f.label {
				t.Fatalf("档位 %s.%s 的文案抄了字段名（%q）：与同族其余各档无从区分", f.name, o, label)
			}
			// 「说人话」这条尺子只能量到汉字：只写英文别名或把 token 首字母大写，用户那份疑问一个字都没解。
			if !hasHan(label) {
				t.Fatalf("档位 %s.%s 的文案 %q 里没有中文：面板上这一档仍然要靠猜", f.name, o, label)
			}
			if other, dup := seen[label]; dup {
				t.Fatalf("档位 %s.%s 与 %s 的文案逐字相同（%q）：下拉里两档分不出谁是谁", f.name, other, o, label)
			}
			seen[label] = o
		}
	}
}

// TestOcrTierLabelsNameTheirModelOrFlow OCR 每一档的文案必须点名它真的跑到哪。
//
// 这份「档位 → 文案里必须出现的名字」是整包里唯一按档点名的对照：其余五族的档位名本身就是
// 中文能读懂的动作，而 local / v6 是内部标识——尤其 local，它是一条降级链而不是一本模型，
// 不写清 PP-OCRv4 就正好退回用户报的那个问题。加一档要在这里补一行（与 fields 的 opts 同批改，
// TestOcrEngineOffersEveryTier 已钉那张清单的内容与次序）。
func TestOcrTierLabelsNameTheirModelOrFlow(t *testing.T) {
	for tier, want := range map[string]string{
		"local":   "PP-OCRv4",
		"v6":      "PP-OCRv6",
		"windows": "系统自带",
		"model":   "远程视觉模型",
		"off":     "停用",
	} {
		got := optionLabels["ocrEngine."+tier]
		if !strings.Contains(got, want) {
			t.Fatalf("档位 ocrEngine.%s 的文案是 %q，没点名 %q：这一档跑的是哪本模型/哪条流程，面板上看不见", tier, got, want)
		}
	}
}

// TestOptionLabelsRideTheSchema 文案必须真的进 AllConfig 的 schema，且与 options 键键对齐。
//
// 只钉上面两条就够不着 emit：aimgmt.go 里少写一句 s.Put("optionLabels", …)，
// 表还在全仓绿、面板照旧只有 token。这一条从 HTTP 出口那一份读回来逐档比对。
func TestOptionLabelsRideTheSchema(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	all := c.AllConfig()
	for _, f := range enumFields() {
		row := schemaRow(t, all, f.name)
		if row == nil {
			t.Fatalf("schema 里没有字段 %s：fields 表与 AllConfig 已经不同源", f.name)
		}
		opts := row.StrList("options")
		// 形状也要钉：前端拿的是 JSON，下发的若是**字符串**（比如有人改成 labels.JSON()），
		// 上面每一次取值都照样成功（jsonx 会把字符串再解析回来），而 JS 里 labels[o] 恒为 undefined
		// ⇒ 全仓绿、面板上整族退回 token。
		if _, ok := row.Get("optionLabels").(jsonx.Object); !ok {
			t.Fatalf("字段 %s 的 optionLabels 下发的不是对象（%T）：前端取不到任何键，档位静默退回 token",
				f.name, row.Get("optionLabels"))
		}
		labels := row.Obj("optionLabels")
		if len(opts) == 0 {
			t.Fatalf("字段 %s 的 opts 在 schema 里是空的：档位清单没下发，下拉没有一项可选", f.name)
		}
		if len(labels) != len(opts) {
			t.Fatalf("字段 %s 的 optionLabels 有 %d 项而 options 有 %d 项：两半不同批下发，前端只能靠 || 兜底静默退回 token",
				f.name, len(labels), len(opts))
		}
		for _, o := range opts {
			if got, want := labels.Str(o), optionLabels[f.name+"."+o]; got != want {
				t.Fatalf("字段 %s 档位 %s 下发的是 %q，表里写的是 %q：emit 那一处取错了键或多写了一份", f.name, o, got, want)
			}
		}
	}
}

// TestOptionLabelsHaveNoOrphanKeys 文案表里不许躺着 fields 表已经认不到的键。
func TestOptionLabelsHaveNoOrphanKeys(t *testing.T) {
	known := map[string]bool{}
	for _, f := range fields {
		for _, o := range f.opts {
			known[f.name+"."+o] = true
		}
	}
	for k := range optionLabels {
		if !known[k] {
			t.Fatalf("optionLabels 里有 %q，但没有任何一格 opts 含这一档：字段改过名或那一档已删除，"+
				"这一行永远读不到（不报错，只是缺的那档照旧显示 token）", k)
		}
	}
}

// hasHan 是否含至少一个汉字（CJK 统一表意文字基本区）。
func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}
