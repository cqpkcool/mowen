package impl

// 第 7 轮 P1-B 的整类出声判据：副仓这条漏斗上，**同一个 DAO 动作的两种失败，出声口径必须一致**。
//
// 抓到的形状（落地前它照绿不了，因为本轮之前它真的静默）：
//
//	a.conversationDao.PruneArchiveBefore(...) 在 archiveToolOutput 里失败 ⇒ log.Error 带 sessionId；
//	同一个方法在 enforceArchiveBytes 里失败 ⇒ 直接 return，一行日志都没有。
//
// 后果：体量上限（ai.context.archiveMaxBytes）是每轮在读取漏斗上执法的，它一失败就一直失败的话，
// 那个会话永远超着预算、每轮白挨一条 DELETE，而账面干净。用户看到的是「召回块和用量比设置的还大」，
// 事后没人能从日志里判出是淘汰没跑、跑失败了、还是根本没超预算。
//
// 这条为什么按整类判而不是数条目：点名「loadArchive 里应有 2 条 Warn」是上一轮的写法，
// 它挡不住「新加一个错误分支却不出声」——那正是本轮这两处的来路。所以这里走分支级检查：
// 三个函数里每一个判错误的分支，都必须出声，且出声那一行要带会话标识。

import (
	"regexp"
	"strings"
	"testing"
)

// archiveFunnelFns 点名清单：副仓漏斗上会拿到 DAO 错误的三个方法名。
// 它不是靶子本身——靶子由 archiveDaoFunnelNames 从源码里推出来，这一份只是「应该有哪几个」的账，
// 两边必须逐条对上（下面双向核）。清单自己变短、或源码里多出一个没登记的副仓出口，都会红。
var archiveFunnelFns = []string{"archiveToolOutput", "loadArchive", "enforceArchiveBytes"}

// archiveDaoMethods 副仓 DAO 的方法名：碰到任意一个的方法就算「站在这条漏斗上」。
var archiveDaoMethods = []string{"AppendArchive", "PruneArchiveBefore", "ArchiveStat",
	"ListArchiveAfter", "ListArchive", "DropArchiveSession"}

var agentFuncStart = regexp.MustCompile(`^func \(a \*DefaultAgent\) ([A-Za-z0-9_]+)\(`)

// archiveDaoFunnelNames 从 recall.go 里推出「哪些 DefaultAgent 方法会拿到副仓 DAO 的错误」。
// 按整类推而不是照抄清单：清单是死的，「新加一支副仓出口」才是本族最常发生的形状。
func archiveDaoFunnelNames(t *testing.T, src string) map[string]string {
	t.Helper()
	lines := strings.Split(src, "\n")
	found := map[string]string{}
	for i, ln := range lines {
		m := agentFuncStart.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		// 方法体：到下一个顶层 func 为止（本文件里没有嵌套函数体会越过这条线）。
		body := strings.Builder{}
		for j := i + 1; j < len(lines); j++ {
			if agentFuncStart.MatchString(lines[j]) || strings.HasPrefix(lines[j], "func ") {
				break
			}
			body.WriteString(lines[j])
			body.WriteString("\n")
		}
		text := body.String()
		for _, meth := range archiveDaoMethods {
			if strings.Contains(text, "conversationDao."+meth+"(") {
				found[m[1]] = text
				break
			}
		}
	}
	return found
}

// TestFence_ArchiveFunnelTargetsMatchSource 靶子清单必须由源码推出：双向对上。
func TestFence_ArchiveFunnelTargetsMatchSource(t *testing.T) {
	src := readImplSource(t, "recall.go")
	derived := archiveDaoFunnelNames(t, src)
	if len(derived) < 3 {
		t.Fatalf("从 recall.go 只推出 %d 个副仓出口（下限 3）：定位方式失效了，本围栏在空转", len(derived))
	}
	for _, name := range archiveFunnelFns {
		if _, ok := derived[name]; !ok {
			t.Fatalf("清单里的 %s 在源码里已经不碰副仓 DAO（或改名的方式让定位认不出了）：清单陈旧", name)
		}
	}
	for name := range derived {
		listed := false
		for _, l := range archiveFunnelFns {
			if l == name {
				listed = true
			}
		}
		if !listed {
			t.Fatalf("源码里新出现一个副仓出口 %s 却没进清单：它的失败分支不会受到下面那条整类检查", name)
		}
	}
}

// errBranchOpen 只认「判错误」那一句：`if err != nil {`、`if e != nil {`、
// `if _, err := f(); err != nil {` 三种开口形状，别的 if 不吃。
var errBranchOpen = regexp.MustCompile(`^if .*(\berr\b|\be\b).*!= *nil.*\{$`)

// TestFence_EveryArchiveFailureBranchSpeaks 每个错误分支都得出声，并说清是哪个会话。
func TestFence_EveryArchiveFailureBranchSpeaks(t *testing.T) {
	src := readImplSource(t, "recall.go")
	derived := archiveDaoFunnelNames(t, src)
	checked := 0
	for _, name := range archiveFunnelFns {
		body := derived[name]
		lines := strings.Split(body, "\n")
		for i, ln := range lines {
			trimmed := strings.TrimSpace(ln)
			if !errBranchOpen.MatchString(trimmed) {
				continue
			}
			checked++
			span := archiveBranchLines(lines, i)
			if !strings.Contains(span, "log.Warn(") && !strings.Contains(span, "log.Error(") {
				t.Fatalf("%s 第 %d 行的错误分支不出声：%s\n"+
					"副仓的失败会就此变成账面无痕的静默失效（本轮抓到的正是这一形）", name, i+1, trimmed)
			}
			if !strings.Contains(span, "session") || !(strings.Contains(span, "sessionID") || strings.Contains(span, "SessionID")) {
				t.Fatalf("%s 的错误分支出声了，但那一行里没有会话标识：%s\n"+
					"「某处副仓失败」答不了「哪个会话失败」，事后无从归因（第 6 轮判断 13）", name, trimmed)
			}
		}
	}
	// 下限闸：一个分支都没认出来＝这把尺子在空转，「零违规」从此无从判真假。
	if checked < 3 {
		t.Fatalf("只认出 %d 个错误分支（下限 3）：开口形状变了，本围栏已空转", checked)
	}
}

// archiveBranchLines 从第 i 行起按大括号配平取出那一个分支的文本（含开口行本身）。
func archiveBranchLines(lines []string, i int) string {
	depth := 0
	var out []string
	for j := i; j < len(lines); j++ {
		depth += strings.Count(lines[j], "{") - strings.Count(lines[j], "}")
		out = append(out, lines[j])
		if j > i && depth <= 0 {
			break
		}
	}
	return strings.Join(out, "\n")
}

// TestFence_EveryArchiveFailureBranchSpeaksCatchesSynthetic 对照：这条检测器自己杀得掉吗。
// 少了这一格，上面那条的「零违规」有可能只是扫描器瞎了。
func TestFence_EveryArchiveFailureBranchSpeaksCatchesSynthetic(t *testing.T) {
	silent := []string{
		"\tif err := f(); err != nil {",
		"\t\treturn",
		"\t}",
	}
	if archiveBranchLines(silent, 0) == "" {
		t.Fatal("对照用例切不出分支体")
	}
	if strings.Contains(archiveBranchLines(silent, 0), "log.") {
		t.Fatal("对照用例本该是「不出声」那一形，切出来的文本里却有日志")
	}

	// 出声但不带会话 id：另一种失败形状（日志写了，事后仍然归因不了）。
	noWho := []string{
		"\tif err := f(); err != nil {",
		"\t\tlog.Error(\"副仓淘汰失败\")",
		"\t\treturn",
		"\t}",
	}
	span := archiveBranchLines(noWho, 0)
	if !strings.Contains(span, "log.Error(") {
		t.Fatalf("对照用例切丢了日志行：%s", span)
	}
	if strings.Contains(span, "session") {
		t.Fatal("对照用例本该缺会话标识，切出来的文本里却有")
	}

	// 嵌套一层的分支：配平不认死板的两行形状。
	nested := []string{
		"\tif err := f(); err != nil {",
		"\t\tif retry() {",
		"\t\t\tlog.Warn(\"副仓淘汰重试 session=\" + sessionID)",
		"\t\t}",
		"\t\treturn",
		"\t}",
		"\tuseCache()",
	}
	span3 := archiveBranchLines(nested, 0)
	if strings.Contains(span3, "useCache()") {
		t.Fatalf("分支切多吃了兄弟语句：%s", span3)
	}
	if !strings.Contains(span3, "session=") {
		t.Fatalf("分支切少吃了嵌套那一行：%s", span3)
	}
}
