package docbin

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

// TestParseOfARealDoc 拿一份真机 .doc 走完整条链：容器 → FIB → piece → FKP → 样式 → 遍历。
//
// 为什么单列一条：手写夹具能钉住每条判据，但钉不住「这些判据凑在一起能不能读出一份
// Word 2013 真写出来的文件」。这一条靠环境变量指文件，不设就跳过——
// 它不是回归的一部分，是动手改解析器之前的人工探针（跑法见 docs 里那条测试说明）。
func TestParseOfARealDoc(t *testing.T) {
	path := os.Getenv("MOWEN_REAL_DOC")
	if path == "" {
		t.Skip("MOWEN_REAL_DOC 未设置：这一条需要一份真机 .doc")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读不到 %s：%v", path, err)
	}
	doc, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse 失败：%v", err)
	}
	t.Logf("段落 %d 段，样式 %d 条，warning %d 条", len(doc.Paras), len(doc.Styles), len(doc.Warnings))
	for _, w := range doc.Warnings {
		t.Logf("  warning: %s", w)
	}
	for _, s := range doc.Styles {
		t.Logf("  样式 %q type=%s basedOn=%q outline=%d/%v", s.Name, s.Type, s.BasedOn, s.OutlineLvl, s.HasOutline)
	}
	shown := 0
	inTable, withStyle, withBold, withLink := 0, 0, 0, 0
	for _, p := range doc.Paras {
		if p.InTable {
			inTable++
		}
		if p.StyleName != "" {
			withStyle++
		}
		for _, r := range p.Runs {
			if r.Bold {
				withBold++
			}
			if r.Link != "" {
				withLink++
			}
		}
		if shown < 24 {
			shown++
			runFlags := make([]string, 0, len(p.Runs))
			for _, r := range p.Runs {
				f := ""
				if r.Bold {
					f += "b"
				}
				if r.Italic {
					f += "i"
				}
				if r.Underline {
					f += "u"
				}
				if r.Link != "" {
					f += "L"
				}
				runFlags = append(runFlags, "["+f+"]")
			}
			text := []rune(p.Text())
			if len(text) > 60 {
				text = append(text[:60], '…')
			}
			t.Logf("  段%02d 样式=%q 大纲=%d/%v 表格=%v/%v/%v 深度=%d 列表=%d/%d 节末=%v %s %s",
				shown-1, p.StyleName, p.OutlineLvl, p.HasOutline, p.InTable, p.CellMark, p.RowEnd,
				p.Depth, p.ListID, p.ListLevel, p.SectionEnd, strings.Join(runFlags, ""), string(text))
		}
	}
	t.Logf("统计：表格段 %d，带样式名 %d，粗体片段 %d，链接片段 %d", inTable, withStyle, withBold, withLink)
	// 样式名直方图：整篇只有一枚样式名时，两种可能（这份文档真的全用正文写 / istd 索引用错了）
	// 在用户那边是同一个症状——标题全降级成正文。把它打出来才能当场分开这两种。
	nameCount := map[string]int{}
	for _, p := range doc.Paras {
		nameCount[p.StyleName]++
	}
	names := make([]string, 0, len(nameCount))
	for n := range nameCount {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if nameCount[names[i]] != nameCount[names[j]] {
			return nameCount[names[i]] > nameCount[names[j]]
		}
		return names[i] < names[j]
	})
	hist := make([]string, 0, len(names))
	for _, n := range names {
		hist = append(hist, fmt.Sprintf("%q×%d", n, nameCount[n]))
	}
	t.Logf("样式名直方图：%s", strings.Join(hist, " "))
	// 样式名都认出来了、Markdown 里却一条标题都没有——这两件事只能在这里分开数：
	// 有多少标题候选段其实住在表格里（那里没有 # 的形状，只能并进单元格文本）。
	cand, candInTable := 0, 0
	for _, p := range doc.Paras {
		if !strings.Contains(p.StyleName, "标题") && !p.HasOutline {
			continue
		}
		cand++
		if p.InTable {
			candInTable++
		}
	}
	t.Logf("标题候选 %d 段，其中在表格里 %d 段", cand, candInTable)
	// 丢掉的其它控制字符按码点排序打出来：这一分布才是「150 个占位符到底是什么」的答案。
	type kind struct {
		c rune
		n int
	}
	var kinds []kind
	for c, n := range doc.kinds {
		kinds = append(kinds, kind{c, n})
	}
	sort.Slice(kinds, func(i, j int) bool { return kinds[i].n > kinds[j].n })
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		parts = append(parts, fmt.Sprintf("0x%02X×%d", byte(k.c), k.n))
	}
	t.Logf("丢弃的控制字符分布：%s", strings.Join(parts, " "))
	if len(doc.Paras) == 0 {
		t.Error("真机文件读出了零段")
	}
}
