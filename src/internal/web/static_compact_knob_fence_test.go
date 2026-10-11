package web

import (
	"regexp"
	"strings"
	"testing"
)

// 一次性评估会话（判定 / 校验 / 意图 / 规划 / 摘要）唯一的压缩动作是 compaction.CompactText，
// 那条通路上只有阈值一条判据、送进去的是**一段文本**而不是一串消息。
// 本文件钉的是「面板上出现的每一个压缩旋钮，在它所标注的那条通路上必须有读取者」——
// 2026-09-23 裁定：面板上留一个代码里没人读的框，就是「填了没反应」的假旋钮。

// craftOnlyKeys 消息数组专属的三格：读取者全在整包历史那一路（pass / compactor / 历史判定），
// CompactText 一个字都不看。
var craftOnlyKeys = []string{"contextHeadProtect", "contextTailRatio", "contextToolResultMaxChars"}

// alCompactFieldKeys 从 AL_COMPACT_FIELDS 抠出 key 名单（对象数组，按 `key: '...'` 取，
// 不用通用字符串抽取——label/单位/占位符都是字符串，混进来会让反向比对假红）。
func alCompactFieldKeys(t *testing.T, src string) []string {
	t.Helper()
	region := regexp.MustCompile(`(?s)var\s+AL_COMPACT_FIELDS\s*=\s*\[(.*?)\n  \];`).FindStringSubmatch(src)
	if region == nil {
		t.Fatal("未定位到 AL_COMPACT_FIELDS 参数表")
	}
	keys := regexp.MustCompile(`key:\s*'([a-zA-Z]+)'`).FindAllStringSubmatch(region[1], -1)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k[1])
	}
	if len(out) < 5 {
		t.Fatalf("只切出 %d 个键，扫描已脱节：%v", len(out), out)
	}
	return out
}

// TestStaticCraftGroupGatedToHistoryTypes 「压缩口径」那一组只许在有会话历史的类型上渲染。
//
// 钉的是**接线形状**：把守卫判据换成恒假、或调用点漏传节点类型，都必须立刻红。
func TestStaticCraftGroupGatedToHistoryTypes(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	body := jsTopFunc(t, al, "function alCompactGroupHTML(cfg, group, title, t) {")
	for _, want := range []string{`group === 'craft'`, "AL_COMPACT_HISTORY_TYPES.indexOf(t)", "return ''"} {
		if !strings.Contains(body, want) {
			t.Fatalf("alCompactGroupHTML 里没了 %q：那三个消息数组专属旋钮又会渲染到五类一次性评估节点上（假旋钮）", want)
		}
	}
	if !reHas(al, `alCompactGroupHTML\(cfg, 'craft', '[^']*', t\)`) {
		t.Fatal("craft 组的调用点没把节点类型传进去：缺实参时守卫读到的永远是 undefined，整组会在所有类型上静默消失")
	}
}

// TestStaticOneShotCopyDisclosesDroppedKnobs 撤下旋钮必须同批在文案上说清为什么。
//
// 只撤不解释，用户的下一个动作是「那我去哪配头部保护」——而答案是「这里配不了，它没有读取者」。
func TestStaticOneShotCopyDisclosesDroppedKnobs(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	section := jsTopFunc(t, al, "function alCompactSectionHTML(cfg, t) {")
	for _, want := range []string{"假旋钮", "没有任何读取者", "头部保护条数", "尾部窗口占比", "工具结果折叠阈值"} {
		if !strings.Contains(section, want) {
			t.Fatalf("一次性评估节点的压缩段文案缺了 %q：撤下整组旋钮必须同批交代原因（否则用户只会以为漏配）", want)
		}
	}
}

// TestStaticCompactFieldKeysHaveReaders 压缩参数表的每一个键，后端都要真的认。
//
// 双向对齐：面板出现后端不认的键 = 假旋钮；后端认、面板没有 = 想调却调不到。
func TestStaticCompactFieldKeysHaveReaders(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	keys := alCompactFieldKeys(t, al)
	cfg := readGo(t, "../loop/nodes/compress_config.go")
	for _, k := range keys {
		if !strings.Contains(cfg, `"`+k+`"`) {
			t.Fatalf("面板键 %s 在后端 compress_config.go 里不存在：那一格填了不会生效", k)
		}
	}
	for _, k := range craftOnlyKeys {
		if !strings.Contains(strings.Join(keys, ","), k) {
			t.Fatalf("参数表里已无 %s：「它只在有历史类型上渲染」那条守卫的前提已失效，请连同 craft 组一起重读这一段", k)
		}
	}
	for _, m := range regexp.MustCompile(`"context[A-Za-z]+"`).FindAllString(cfg, -1) {
		k := strings.Trim(m, `"`)
		if !strings.Contains(strings.Join(keys, ","), k) {
			t.Fatalf("后端认 %s 而面板参数表没有它：那一格在卡片上永远配不到", k)
		}
	}
}

// TestStaticReplLanguageKnobDisclosesItsCondition 「看得见但这一格不保存」的那一格必须自己说清条件。
//
// 保存路径的形状是 `if (o.wholeOutputAsCode && lang) ... else delete o.language;`——文案的条件
// 必须跟着它一起改：只改文案不改保存路径（或反过来）都会让这一格重新变成误导。
func TestStaticReplLanguageKnobDisclosesItsCondition(t *testing.T) {
	al := readStatic(t, "agentloop.js")
	block := jsTypeBlock(t, al, "repl")
	for _, want := range []string{"仅在勾选上一项时保存", "整键删掉"} {
		if !strings.Contains(block, want) {
			t.Fatalf("repl 配置块缺了 %q：语言那一格无条件渲染，条件只写在保存路径里，用户填了会以为已生效", want)
		}
	}
	if !reHas(al, `if \(o\.wholeOutputAsCode && lang\) o\.language = lang; else delete o\.language;`) {
		t.Fatal("保存路径的条件写形变了（不再是 wholeOutputAsCode 决定 language 去留）：上面那段文案的前提随之失效，需同步改")
	}
}
//
// TestStaticTextCompactPathIgnoresCraftKeys 钉住撤组的**理由本身**：文本通道确实不读那三格。
//
// 哪天 CompactText 真开始消费它们（比如按工具结果阈值折进 prompt），这条会红——那时该做的
// 是把整组旋钮还给五类节点，而不是让围栏继续替一句已经不成立的文案背书。
func TestStaticTextCompactPathIgnoresCraftKeys(t *testing.T) {
	text := readGo(t, "../compaction/text.go")
	for _, k := range []string{"HeadProtect", "TailRatio", "ToolResultMaxChars"} {
		if strings.Contains(text, k) {
			t.Fatalf("compaction/text.go 现在读到了 %s：一次性评估节点该重新拿到这一格旋钮（撤组的理由已不成立），同步改 alCompactGroupHTML 的守卫与两处文案", k)
		}
	}
	if !reHas(text, `func\s+CompactText\(`) {
		t.Fatal("定位不到 CompactText：这条围栏已失明（改名等于撤掉守卫）")
	}
}
