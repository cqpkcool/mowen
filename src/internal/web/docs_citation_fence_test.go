package web

// 代码注释里引用的 docs/*.md 必须能在盘上找到那份文档。
//
// 为什么要有这一条：防失忆那组开关、召回打分、副仓写入红线，其「为什么这样设计」的原文都在
// docs/ 里，代码注释只留一句「详见 docs/某文档」。文档一旦被删或改名，注释不会报错、编译不会
// 失败、既有测试不会红——它只是从此指向一个不存在的地方。而读代码的人照着去找、找不到，就当
// 「这设计没文档」，于是要么放弃理解直接改，要么把承重约束当随意写法改掉。本次实测就有 4 处
// 注释指向一份盘上不存在的设计文档（分析文档里的 P1-2）。
//
// 形状：
//   - 只扫注释（AST 的 Comment 组），不扫字符串字面量——字符串里的 docs 路径多半是运行时数据，
//     该由使用它的测试管；混在一起会抓到一堆「像但不是」的假阳性。
//   - 有下限闸（minDocCitations）：正则失配时引用集合为空，「零条坏引用」是真是假就分不清了。
//   - 有一条「必须失败」的对照用例：检测器自己也可能以同一种方式失灵。
//   - 坏引用走**登记制**而不是「必须全绿」：仓库当前有若干处指向从未提交、或已被在飞批次删除的
//     文档，它们属别的域，本轮不该由记忆域替别人补文档或改注释。登记制的价值在于：新增一条坏
//     引用立刻判红；且**登记表每条都要双向复核**——文档补回来了必须删掉该条（否则围栏对该路径
//     永久失明），引用被改掉了也必须删掉（否则豁免表只会单向膨胀）。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// docRefRe 匹配注释里出现的 docs/<文件名>.md（允许带 ./ 前缀与仓库内更深路径）。
//
// 字符类刻意不含 `*`：注释里讲解形状用的 `docs/*.md` 是通配写法，不是真路径。
// 也刻意不匹配 http(s) 链接：那类引用指向外部，盘上没有对应物，属于本围栏的假阳性（由 isHttpPrefixed 排除）。
var docRefRe = regexp.MustCompile(`(?:\./)?docs/([A-Za-z0-9_\-./]+\.md)`)

// minDocCitations 全仓库至少要认出这么多处文档注释引用。
//
// 低于这个数量级只可能是正则或遍历出了问题，不可能是「大家突然都不引用文档了」。
// 实测当前有 20+ 处，10 是宽裕的下限。
const minDocCitations = 10

// deadDocRefs 已知、暂不由本围栏判红的坏引用（键 = docs 下的相对路径，值 = 为什么不修）。
//
// 下面两个反向核对保证这张表不腐烂：登记的文档重新出现 ⇒ 判红；登记项已无任何引用 ⇒ 判红。
var deadDocRefs = map[string]string{
	"docs/auto-loop-reviewer-requirements.md": "评审域；该路径从未提交（HEAD 无），引用属凭空指针，归评审域处理",
	"docs/buildmessage-algorithm-research.md": "组装域；从未提交，归该域",
	"docs/context-compression-redesign.md":    "压缩域；从未提交，压缩口径的现行出处是 docs/anti-amnesia-recall-design.md",
	"docs/context-usage-display-fix.md":       "上下文用量显示域；从未提交，归该域",
	"docs/e2e-test-node.md":                   "e2e 节点域；HEAD 有、被在飞批次删除，删除是否有意由该批次裁定",
	"docs/frontend-e2e-analysis.md":           "前端分析域；HEAD 有、被在飞批次删除",
	"docs/render-stream-consistency.md":       "渲染一致性域；从未提交，被在飞批次删除",
	"docs/wechat-auto-reply-design.md":        "微信自动回复域；该路径从未提交（HEAD 无、悬空 blob 里也没有），" +
		"注释里那三条设计要点本身就是出处，归该域",
}

// docCitation 一处注释里的文档引用。
type docCitation struct {
	File string // fset 给出的源码路径（遍历用绝对路径）
	Line int
	Doc  string // docs/... 形式（相对仓库根，斜杠分隔）
}

// scanDocCitationsIn 从一个注释集合里切出全部文档引用。
//
// 单独成函数（而不是内联在测试里）正是为了能被对照用例喂进假引用：
// 「检测器自己会不会漏报」只看真仓库是证不了的。
func scanDocCitationsIn(fset *token.FileSet, comments []*ast.CommentGroup) []docCitation {
	var out []docCitation
	for _, cg := range comments {
		for _, c := range cg.List {
			text := strings.TrimLeft(c.Text, "/")
			for _, ix := range docRefRe.FindAllStringSubmatchIndex(text, -1) {
				if isHttpPrefixed(text, ix[0]) {
					continue
				}
				out = append(out, docCitation{
					File: fset.Position(c.Pos()).Filename,
					Line: fset.Position(c.Pos()).Line,
					Doc:  "docs/" + text[ix[2]:ix[3]],
				})
			}
		}
	}
	return out
}

// isHttpPrefixed 判断匹配点是否落在一个 URL 里（其前方最近的 "://" 与它之间没有空白）。
//
// 定长回溯窗口是错的：`https://example.com/docs/x.md` 里 "://" 距 `docs/` 有 13 个字符，
// 窗口取 8 就会把外部链接当成本地引用、把围栏刷红。反向找「最近的 ://」+「中间无空白」
// 才是这条规则本来的意思——同一个 token 内才是 URL。
func isHttpPrefixed(text string, at int) bool {
	i := strings.LastIndex(text[:at], "://")
	if i < 0 {
		return false
	}
	return !strings.ContainsAny(text[i:at], " \t")
}

// collectDocCitations 遍历 src 下全部 .go，收集注释里的文档引用。
func collectDocCitations(t *testing.T, root string) []docCitation {
	t.Helper()
	var refs []docCitation
	fset := token.NewFileSet()
	err := filepath.WalkDir(filepath.Join(root, "src"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 个别目录不可读不该让整道围栏失明
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if perr != nil {
			return nil // 语法错误由编译与其它测试负责，本围栏只管注释
		}
		refs = append(refs, scanDocCitationsIn(fset, f.Comments)...)
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 src 失败：%v", err)
	}
	return refs
}

// TestCodeDocCitationsResolveToRealFiles 未登记的坏引用一律判红；登记表本身不得陈旧。
func TestCodeDocCitationsResolveToRealFiles(t *testing.T) {
	root := repoRootOf(t)
	refs := collectDocCitations(t, root)

	// 正对照：一个都没认出来 = 围栏失明，不等于「全部通过」。
	if len(refs) < minDocCitations {
		t.Fatalf("只认出 %d 处 docs/*.md 注释引用（下限 %d）——正则或遍历失效，本围栏当前判定不了任何事",
			len(refs), minDocCitations)
	}

	present := map[string]bool{}
	unregistered := map[string][]string{}
	exemptSeen := map[string]bool{}
	for _, r := range refs {
		if _, ok := present[r.Doc]; !ok {
			present[r.Doc] = statFile(filepath.Join(root, filepath.FromSlash(r.Doc))) == nil
		}
		if present[r.Doc] {
			continue
		}
		rel, _ := filepath.Rel(root, r.File)
		key := filepath.ToSlash(rel) + ":" + strconv.Itoa(r.Line)
		if _, exempt := deadDocRefs[r.Doc]; exempt {
			exemptSeen[r.Doc] = true
			continue
		}
		unregistered[r.Doc] = append(unregistered[r.Doc], key)
	}

	if len(unregistered) > 0 {
		var b strings.Builder
		b.WriteString("代码注释引用了盘上不存在的文档，且不在豁免登记表里：\n")
		for _, doc := range dcSortedKeys(unregistered) {
			b.WriteString("  缺失 " + doc + "\n    被引用于: " + strings.Join(unregistered[doc], ", ") + "\n")
		}
		b.WriteString("处置二选一：把那份文档补回 docs/，或改掉这些注释指向真正存在的出处。")
		t.Fatal(b.String())
	}

	// 反向核对 1：登记的文档如今已在盘上 ⇒ 该条必须删（否则围栏对该路径永久失明）。
	var revived []string
	for doc := range deadDocRefs {
		if present[doc] {
			revived = append(revived, doc)
		}
	}
	if len(revived) > 0 {
		sort.Strings(revived)
		t.Fatalf("豁免登记表里有 %d 条指向的文档如今已在盘上，请删掉这些登记：%v", len(revived), revived)
	}

	// 反向核对 2：登记项已无任何注释引用 ⇒ 也必须删（引用改掉了，豁免留着就是单向膨胀）。
	var orphaned []string
	for doc := range deadDocRefs {
		if !exemptSeen[doc] {
			orphaned = append(orphaned, doc)
		}
	}
	if len(orphaned) > 0 {
		sort.Strings(orphaned)
		t.Fatalf("豁免登记表里有 %d 条已无任何注释引用（登记该跟着引用一起消失）：%v", len(orphaned), orphaned)
	}
	t.Logf("引用 %d 处；未登记的坏引用 0；豁免命中 %d 条", len(refs), len(exemptSeen))
}

// TestMemoryDomainDocsAreNotExempt 记忆域必须真绿，不许挂豁免。
//
// 豁免表解决的是「别人的域我不该替他们补文档」；它不能顺手把本轮要根治的 P1-2 一起豁免掉。
// 这一条把「记忆域的出处文档存在」单独钉死，即使整表的豁免范围日后被扩大也守得住。
//
// 名单在 2026-10-07 少了一枚（那份 memory-system 的**优化计划**文档，与 analysis 那份同批丢失：
// 从未提交，被在飞批次的清理删掉后 git 对象库里捞不到任何副本——HEAD、stash、`git fsck --unreachable` 三处都查过）。
// 少它的理由不是「它不重要」，而是它有一份实质差别让「钉它的存在」失去意义：
// **没有任何代码注释引用它**（引用它的只有另一份文档），所以它一失踪就既满足不了「存在」、也触发不了「被引用」，
// 留下这一格只会得到一条永远修不掉的恒红——而本围栏的牙从来在「被代码引用的文档不许豁免」那一句上。
// 它的裁定口径已并入 analysis 那份第十四节每一行的「卡在哪」那一格。
func TestMemoryDomainDocsAreNotExempt(t *testing.T) {
	root := repoRootOf(t)
	for _, doc := range []string{
		"docs/anti-amnesia-recall-design.md",
		"docs/memory-system-analysis.md",
	} {
		if _, ok := deadDocRefs[doc]; ok {
			t.Fatalf("%s 被放进了豁免表——记忆域的文档失踪正是本轮要修的 P1-2，不许豁免", doc)
		}
		if err := statFile(filepath.Join(root, filepath.FromSlash(doc))); err != nil {
			t.Fatalf("%s 必须存在于盘上（它被记忆域代码注释引用）：%v", doc, err)
		}
	}
	// 引用侧也要有量：至少 3 处注释指向那份设计文档（少于则说明引用被改掉而没人核对）。
	n := 0
	for _, r := range collectDocCitations(t, root) {
		if r.Doc == "docs/anti-amnesia-recall-design.md" {
			n++
		}
	}
	if n < 3 {
		t.Fatalf("指向 anti-amnesia-recall-design.md 的注释引用只剩 %d 处（应有 ≥4）"+
			"——引用被改掉而文档没人核对，与本围栏要防的是同一类病", n)
	}
}

// TestDocCitationDetectorRejectsDeadRef 对照用例：喂一条不存在的引用，检测器必须认出来。
//
// 没有这一条，上面那个测试可能只是「什么都没扫到」而已。
func TestDocCitationDetectorRejectsDeadRef(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "probe.go", `package probe

// 详见 docs/this-doc-does-not-exist-8f2a1c.md
func probe() {}
`, parser.ParseComments)
	if err != nil {
		t.Fatalf("构造探针文件失败：%v", err)
	}
	refs := scanDocCitationsIn(fset, f.Comments)
	if len(refs) != 1 {
		t.Fatalf("探针引用未被识别（认出 %d 处）——检测器失明，整张绿表都不可信", len(refs))
	}
	if refs[0].Doc != "docs/this-doc-does-not-exist-8f2a1c.md" {
		t.Fatalf("探针引用解析出的路径不对：%q", refs[0].Doc)
	}
	root := repoRootOf(t)
	if err := statFile(filepath.Join(root, filepath.FromSlash(refs[0].Doc))); err == nil {
		t.Fatalf("探针指向的文档居然存在，对照用例失去意义")
	}

	// 反向对照：真实存在的那份必须被判为「存在」，否则缺失清单本身可能是假红。
	if err := statFile(filepath.Join(root, "docs", "anti-amnesia-recall-design.md")); err != nil {
		t.Fatalf("docs/anti-amnesia-recall-design.md 应在盘上（它是 4 处注释的指向目标）：%v", err)
	}

	// URL 不该被当成本地文档引用（否则围栏会被外部链接刷红）。
	fset2 := token.NewFileSet()
	f2, err := parser.ParseFile(fset2, "probe2.go", `package probe

// 参考 https://example.com/docs/some-external.md 的写法
func probe2() {}
`, parser.ParseComments)
	if err != nil {
		t.Fatalf("构造 URL 探针失败：%v", err)
	}
	if got := scanDocCitationsIn(fset2, f2.Comments); len(got) != 0 {
		t.Fatalf("把外部链接当成了本地文档引用：%v", got)
	}
}

func statFile(p string) error {
	if _, err := os.Stat(p); err != nil {
		return err
	}
	return nil
}

// dcSortedKeys 让失败信息定序输出（否则同一份文档的缺失列表每次跑顺序不同，diff 不出问题）。
func dcSortedKeys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
