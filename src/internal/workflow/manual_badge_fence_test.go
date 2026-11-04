// 这一条围栏钉的是「角标能画出的每一种读数，使用手册 §9 那张对照表都得有一行」。
//
// 为什么按 return 数清点，而不是按「坏读家族」清点：第 27 轮实测角标共八档，
// 而 §9 那张表当时只有五行（未生成／读不出来／步骤读不出来／读数断了／指向待核对），
// 「生成中」「已验证 N 步」「失败」三档只在 §5 的散文里露过一次脸。用户是按那张表查的——
// 表里没有的一档，就等于「界面这么说，但没告诉你该做什么」。
// 手抄的覆盖面一定会落后，所以覆盖面由代码自己报：从 16j 那两枚画角标的函数里
// 抠出每一枚字面量，逐枚回问手册有没有那一行。
package workflow

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// badgeStem 是一枚角标读数在手册里被查到的那截字（去掉拼接用的尾空格）。
type badgeStem struct {
	text  string // 代码里的字面量，逐字
	stem  string // 手册那一格里应当含住的词
	where string // 从哪一处抠出来的（报红时点名定位）
}

// collectBadgeReadings 从 16j 里现取角标能画出的全部读数。
//
// 只认两处赋值：wfPaintFlowBadges 里那两行 b.textContent，与 wfFlowBadgeText 的每一条 return。
// 这两处就是角标上那行字的唯一发射点，别的函数画的是 title／属性窗，不在这条契约里。
func collectBadgeReadings(t *testing.T, js string) []badgeStem {
	t.Helper()
	paint := strings.Index(js, "function wfPaintFlowBadges()")
	title := strings.Index(js, "function wfFlowBadgeTitle")
	if paint < 0 || title <= paint {
		t.Fatal("认不出 wfPaintFlowBadges 与 wfFlowBadgeTitle 的起止，这条围栏没法定位角标那一段")
	}
	span := js[paint:title]
	var out []badgeStem

	// 断读那一档不走 wfFlowBadgeText：它由 wfPaintFlowBadges 直接顶上去，两种断法两处赋值。
	// 认法必须钉在 textContent 那一行上：class 那一行也有一处 `st ? 'bad'`，
	// 只按 `st ? '…'` 找会先撞上它，把样式档当成读数收进清单（第 28 轮实测踩过）。
	stRe := regexp.MustCompile(`b\.textContent = st \? '([^']+)'`)
	if m := stRe.FindStringSubmatch(span); len(m) == 2 {
		out = append(out, badgeStem{m[1], strings.TrimSpace(m[1]), "wfPaintFlowBadges：st ? 那一支"})
	} else {
		t.Error("wfPaintFlowBadges 里认不出 st ? '…' 那一支（本轮读数断了时画的那行字），围栏定位失效")
	}
	asnRe := regexp.MustCompile(`b\.textContent = '([^']+)'`)
	for _, m := range asnRe.FindAllStringSubmatch(span, -1) {
		out = append(out, badgeStem{m[1], strings.TrimSpace(m[1]), "wfPaintFlowBadges：整表读不出来那一支"})
	}

	bt := strings.Index(span, "function wfFlowBadgeText(f) {")
	if bt < 0 {
		t.Fatal("wfPaintFlowBadges 那一段里认不出 wfFlowBadgeText 的函数头")
	}
	end := strings.Index(span[bt:], "\n  }")
	if end < 0 {
		t.Fatal("wfFlowBadgeText 的函数尾认不出来（这条围栏靠两空格缩进的 } 定尾）")
	}
	body := span[bt : bt+end]
	// 每一条 return 都必须回一枚字面量：把机器读数原样画上角标，就是「读数在说谎」那一族。
	retAll := regexp.MustCompile(`\breturn\b`).FindAllStringIndex(body, -1)
	retLit := regexp.MustCompile(`return '([^']*)'`).FindAllStringSubmatch(body, -1)
	if len(retLit)+1 != len(retAll) {
		t.Errorf("wfFlowBadgeText 里有 %d 条 return、只认出 %d 条字面量——"+
			"要么新加了一档没写引号（机器读数不许直接画上角标），要么围栏的认法漂了", len(retAll), len(retLit))
	}
	// 已知的那一枚透漏：库里那一行的 status 被人工写坏时，它是唯一把原词画出去的出口。
	// 数死它，是为了让「改掉了这一档」与「又冒出一档」都会红，而不是静默少一行覆盖。
	if c := strings.Count(body, "return f.status;"); c != 1 {
		t.Errorf("wfFlowBadgeText 里 return f.status; 出现 %d 次（应当恰好 1 次）："+
			"这一枚是坏行的出口，改它要连这条围栏与手册一起改", c)
	}
	for _, m := range retLit {
		out = append(out, badgeStem{m[1], strings.TrimSpace(m[1]), "wfFlowBadgeText：" + m[1]})
	}
	return out
}

// manualSection9Rows 抠出 §9 那张表的内容行第一格（跳过表头与分隔行）。
func manualSection9Rows(t *testing.T, man string) []string {
	t.Helper()
	start := strings.Index(man, "## 9. ")
	if start < 0 {
		t.Fatal("使用手册里认不出「## 9. 」那一节")
	}
	rest := man[start:]
	nn := strings.Index(rest[3:], "\n## ")
	if nn < 0 {
		t.Fatal("§9 之后找不到下一个二级标题，那一节的边界没法定")
	}
	var rows []string
	for _, ln := range strings.Split(rest[:nn+3], "\n") {
		if !strings.HasPrefix(ln, "| ") {
			continue
		}
		cols := strings.Split(ln, "|")
		if len(cols) < 3 {
			continue
		}
		c1 := strings.TrimSpace(cols[1])
		if c1 == "" || strings.HasPrefix(c1, "---") || strings.Contains(c1, "界面上的原话") {
			continue
		}
		rows = append(rows, c1)
	}
	// 形状闸：这张表已知三十来行。行数塌了小一半，说明整张表被改了形状（比如第一格并进了
	// 别的列），那时光按「含住那截字」判会一片假绿——少核的那一行正是漏覆盖不会被发现的形状。
	if len(rows) < 25 {
		t.Fatalf("§9 那张表只认出 %d 行内容（已知不少于 25 行），表格形状多半被改了，本围栏要跟着改而不是空转", len(rows))
	}
	return rows
}

// TestEveryBadgeReadingHasAManualRow 角标每一档读数都要在使用手册 §9 有一行。
func TestEveryBadgeReadingHasAManualRow(t *testing.T) {
	root := repoRootFromPkg(t)
	js := readRepoFileOrDie(t, root, "src/internal/web/static/split/app.js/16j-workflow-siteflow.js")
	man := readRepoFileOrDie(t, root, "docs/workflow/自动投递简历-使用手册.md")

	readings := collectBadgeReadings(t, js)
	rows := manualSection9Rows(t, man)

	// 覆盖面必须含住这七档：少任何一档说明代码被删了一枝，或围栏的认法漂了。
	want := []string{"未生成", "步骤读不出来", "指向待核对", "生成中", "已验证", "失败", "读数断了", "读不出来"}
	got := map[string]bool{}
	for _, r := range readings {
		got[r.stem] = true
	}
	for _, w := range want {
		if !got[w] {
			t.Error("角标现取出的读数里少了「" + w + "」——代码那一枝没了，或这条围栏的认法漂了")
		}
	}

	miss := 0
	for _, r := range readings {
		// 覆盖只认「这一行讲的就是角标那一档」：那一格必须同时点名句「角标」与引号里的读数原文
		// （「已验证 9 步」这类带数字尾巴的按前缀对上）。
		// 只按「整格含住那截字」判会假绿——第 28 轮实测：病因行「…不能算已验证」
		// 与「启动 Chrome 失败（…）」都含住了那两档的字，可它们讲的不是角标。
		found := false
		for _, cell := range rows {
			if strings.Contains(cell, "角标") && strings.Contains(cell, "「"+r.stem) {
				found = true
				break
			}
		}
		if !found {
			miss++
			t.Error("角标那一档「" + r.text + "」（" + r.where + "）在使用手册 §9 那张表里没有讲它的一行——" +
				"用户看到这行字不知道该做什么")
		}
	}
	t.Log("逐档核过 " + strconv.Itoa(len(readings)) + " 枚角标读数对 §9 的 " + strconv.Itoa(len(rows)) +
		" 行，漏 " + strconv.Itoa(miss) + " 档")
}
