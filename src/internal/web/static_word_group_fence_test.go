package web

// Word 族「独立分类」这条链的同源围栏。
//
// 一个分组的真身只有一个字符串：Go 侧写进 BaseTool 的 group，/api/tools 原样下发，
// 三处面板各自按 group 折叠列族、再查一张中文标签表。链上任一处掉一拍都不会报错：
//   - 只改 Go → 面板把裸键 word_proc 当分类名印出来，用户看到的是英文黑话；
//   - 只改前端标签表 → Go 侧那四枚还挂在 doc_proc，新那一格永远画不出来；
//   - 拆组时把 doc_read 一起搬走 → 分类名开始撒谎（它还读 xlsx/pptx/pdf）。
//
// 所以本文件把三件事钉在同一份注册表现状上：独立成组的**成员清单**、三张表**都有中文标签且同值**、
// 以及一条只准变短的棘轮（新增一族忘了写标签就红）。

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tool"
	toolimpl "github.com/mowen/mowen-go/src/internal/tool/impl"
)

// wordGroupMembers 该住进 Word 那一组的工具，判据是**写侧只吃 .docx**。
//
// doc_write 虽然由 Markdown 生成，产出只有 .docx；word_* 三枚同一口径。
var wordGroupMembers = []string{"doc_write", "word_apply_template", "word_edit", "word_format", "word_typeset"}

// docGroupMembers 留在多格式那一组（doc_proc）的工具。
//
// doc_read 读 word/excel/ppt/doc、doc_patch 定点改写 docx/pptx/xlsx，
// 把它们标成「Word」会让用户在面板里按分类找 xlsx 时找不到。
var docGroupMembers = []string{"doc_read", "doc_patch"}

// docGroupName 被拆的那一方的组名，写死是判据的一部分：
// Word 四枚搬走后它必须还剩这两枚，而不是整格消失（整格消失＝前端那条标签白写）。
const docGroupName = "doc_proc"

// labelTables 三处按分组列族的面板，以及各自标签表的定位锚点。
//
// app.js 里有两份表（能力页的 capGroupLabel 与模型表配置的 GROUP_LABELS），所以是三份不是一份；
// 只补一处就是「同一个分组在两个面板上一个叫『Word 排版』、一个叫『word_proc』」。
var labelTables = []struct {
	asset  string
	anchor string
	who    string
}{
	{"agentloop.js", "var TOOL_GROUP_LABELS = {", "画布节点的工具白名单"},
	{"app.js", "function capGroupLabel(", "能力页"},
	{"app.js", "var GROUP_LABELS = {", "模型表配置的可用工具"},
}

// legacyUnlabeledGroups 三张表各自**已知的**缺标签分组（本次改动范围外：那是别的族的显示名，
// 动它们等于替别人改文案，所以先登记、只准变短）。
var legacyUnlabeledGroups = map[string][]string{
	"画布节点的工具白名单": {"context", "media_doc", "media_image", "media_video", "nuphus", "nuphus_browser", "nuphus_desktop", "test", "uia"},
	"能力页":        {"context", "test", "uia"},
	"模型表配置的可用工具": {"nuphus", "test", "uia"},
}

// fenceGroupOfName 从生产注册表取一枚工具的分组。
//
// 用 tool.CreateDefault() 而不是另造夹具：分组是出厂形状，桩会把自己那套假分组当成事实。
func fenceGroupOfName(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tl := range tool.CreateDefault().List() {
		out[tl.Name()] = tl.Group()
	}
	// 正对照：注册表空了或改名口径变了，下面的循环会全部落空并静默通过。
	if len(out) < 90 {
		t.Fatalf("正对照失败：注册表只认出 %d 枚工具", len(out))
	}
	return out
}

// jsBalancedBody 取 from 起第一个花括号对的正文（按引号状态跳过字符串里的括号）。
func jsBalancedBody(t *testing.T, src, anchor string) string {
	t.Helper()
	at := strings.Index(src, anchor)
	if at < 0 {
		t.Fatalf("前端标签表的锚点没了：%s（写法换了就要同步本围栏，否则会静默少认一整张表）", anchor)
	}
	open := strings.IndexByte(src[at:], '{')
	if open < 0 {
		t.Fatalf("锚点 %s 后面没有花括号", anchor)
	}
	body := src[at+open:]
	var depth int
	var inStr byte
	for i := 0; i < len(body); i++ {
		c := body[i]
		if inStr != 0 {
			if c == inStr {
				inStr = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			inStr = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return body[1:i]
			}
		}
	}
	t.Fatalf("锚点 %s 的花括号没闭合", anchor)
	return ""
}

// jsMapEntry 一条「键: '值'」。键必须裸写（这三张表都这么写），带引号的键不吃。
var jsMapEntry = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*:\s*'([^']*)'`)

// labelEntries 一张标签表的「分组 → 中文标签」，并做正反对照。
//
// 正对照读 core：三张表都有它，读不到就说明解析器拿到的不是那张表，
// 那时下面所有「缺标签」都会变成假绿。
func labelEntries(t *testing.T, src, anchor string) map[string]string {
	t.Helper()
	body := jsBalancedBody(t, src, anchor)
	out := map[string]string{}
	for _, m := range jsMapEntry.FindAllStringSubmatch(body, -1) {
		out[m[1]] = m[2]
	}
	if len(out) < 10 {
		t.Fatalf("正对照失败：%s 只认出 %d 条分组标签", anchor, len(out))
	}
	if _, ok := out["core"]; !ok {
		t.Fatalf("正对照失败：%s 里没有 core 这一条，读到的不是那张表", anchor)
	}
	return out
}

// TestStaticWordToolGroupIsIndependent Word 族必须真的独立成一组，成员恰好是被点名的四枚。
func TestStaticWordToolGroupIsIndependent(t *testing.T) {
	groups := fenceGroupOfName(t)
	for _, name := range wordGroupMembers {
		if g := groups[name]; g != toolimpl.WordToolGroup {
			t.Errorf("%s 得住进 Word 那一格（%q），实际分组=%q", name, toolimpl.WordToolGroup, g)
		}
	}
	for _, name := range docGroupMembers {
		if g := groups[name]; g != docGroupName {
			t.Errorf("%s 是多格式工具，得留在 %q，实际分组=%q（搬进 Word 那格会让分类名撒谎）", name, docGroupName, g)
		}
	}
	// 反向一格：Word 那组里不许混进第五枚——「整组只有这四枚」才是承诺。
	var got []string
	for _, name := range fmSortedKeys(toBoolKeys(groups)) {
		if groups[name] == toolimpl.WordToolGroup {
			got = append(got, name)
		}
	}
	if strings.Join(got, ",") != strings.Join(wordGroupMembers, ",") {
		t.Errorf("Word 那一格的成员（按名排序）应为 %v，实际 %v", wordGroupMembers, got)
	}
	if toolimpl.WordToolGroup == "" || toolimpl.WordToolGroup == docGroupName {
		t.Fatalf("Word 组名与既有分组撞车或与空串同值：%q", toolimpl.WordToolGroup)
	}
}

// TestStaticWordGroupHasChineseLabelInEveryPanel 新组与被拆剩那组在三张表里都得有中文标签，
// 且三处同值——一处叫「Word 排版」、另一处露裸键，就是同一族在两个面板上长两个名字。
func TestStaticWordGroupHasChineseLabelInEveryPanel(t *testing.T) {
	// 三处面板是本围栏的全部靶子：加了第四处（新面板也按分组列族）就要同批进清单，
	// 否则那条面板露裸键而本文件全绿。
	if len(labelTables) != fenceTableCount {
		t.Fatalf("正对照失败：按分组列族的面板应为 %d 处，清单里是 %d 处", fenceTableCount, len(labelTables))
	}
	wanted := []string{toolimpl.WordToolGroup, docGroupName}
	across := map[string]map[string]string{}
	for _, tbl := range labelTables {
		entries := labelEntries(t, readStatic(t, tbl.asset), tbl.anchor)
		across[tbl.who] = entries
		for _, g := range wanted {
			label, ok := entries[g]
			if !ok {
				t.Errorf("%s 的分组标签表里没有 %q：那一格会把英文裸键当分类名印出来", tbl.who, g)
				continue
			}
			if label == g {
				t.Errorf("%s 的 %q 标签就是组名本身（%q），等于没翻译", tbl.who, g, label)
			} else if !hasHan(label) {
				t.Errorf("%s 的 %q 标签「%s」不含汉字，与其它分类的口径不一致", tbl.who, g, label)
			}
		}
	}
	for _, g := range wanted {
		var seen []string
		for _, tbl := range labelTables {
			seen = append(seen, across[tbl.who][g])
		}
		if seen[0] == "" {
			continue // 缺标签上面已经点过名，这里不比空串
		}
		for i := 1; i < len(seen); i++ {
			if seen[i] != seen[0] {
				t.Errorf("分组 %q 的中文标签三处必须同值，实际按表序=%v", g, seen)
				break
			}
		}
	}
}

// TestStaticToolGroupLabelRatchet 棘轮：注册表里出现的每一组，在三张表里要么有标签、要么在遗留清单里。
//
// 判据是「缺标签的组 ⊆ 遗留清单」，所以谁把 uia/media_* 补齐了只会让它更宽、不必同步改这里；
// 而新加一族忘了补标签会直接红——那正是 doc_proc 这些年的样子（裸键印在面板上）。
func TestStaticToolGroupLabelRatchet(t *testing.T) {
	groups := map[string]bool{}
	for _, g := range fenceGroupOfName(t) {
		if g != "" {
			groups[g] = true
		}
	}
	if len(groups) < 10 {
		t.Fatalf("正对照失败：注册表只有 %d 个分组", len(groups))
	}
	for _, tbl := range labelTables {
		entries := labelEntries(t, readStatic(t, tbl.asset), tbl.anchor)
		allowed := map[string]bool{}
		for _, g := range legacyUnlabeledGroups[tbl.who] {
			allowed[g] = true
		}
		var offenders []string
		for _, g := range fmSortedKeys(groups) {
			if _, ok := entries[g]; !ok && !allowed[g] {
				offenders = append(offenders, g)
			}
		}
		if len(offenders) > 0 {
			t.Errorf("%s 的标签表缺分组 %v：新增一族必须同批补中文标签（补齐后把它从 legacyUnlabeledGroups 删掉）",
				tbl.who, offenders)
		}
	}
}

// toBoolKeys 把「名 → 组」摊平成集合，借 fmSortedKeys 拿到稳定遍历顺序（map 迭代随机）。
func toBoolKeys(m map[string]string) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

// hasHan 是否含汉字（这些标签只需要汉字，假名/谚文不出现在其中）。
func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// fenceTableCount 三处面板的条数，两个用例共用的正对照。
const fenceTableCount = 3
