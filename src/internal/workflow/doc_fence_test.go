// 这一族围栏钉的是「文档里那些必须能现算的数字与次序」。
//
// 为什么归到 workflow 包里：这个模块没有别的机器可读地图，代码文档 §1 那张
// 「文件 | 行数」表就是入口地图，行数是读者跳过去定位那一段的唯一坐标；
// 而它纯手抄——第 24 轮实测就有四格落后（表里 403/212/258/573，盘上 439/283/298/583），
// 其中一格只是被一段注释多两行就过期了。过期没人发现，下一个人就照着旧坐标读旧文件。
package workflow

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// repoRootFromPkg 从包目录（src/internal/workflow）回到仓库根。
// go test 的工作目录就是包目录，所以往上三层；文档与前端都住在仓库根之下，只能这样定位。
func repoRootFromPkg(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal("定位仓库根失败：" + err.Error())
	}
	if _, err := os.Stat(filepath.Join(p, "src")); err != nil {
		t.Fatal("算出来的仓库根不像这个仓库（里面没有 src/）：" + p)
	}
	return p
}

// readRepoFileOrDie 读仓库根下的一份文本，读不到就直接判红。
//
// 口径：这些文件全部在 git 索引里，「读不到」不等于「没有」而是等于靶子没了——
// 围栏不许因为靶子失踪就静默通过（那正是本仓库那条「会 Skip 的测试被缓存回放」的坑）。
func readRepoFileOrDie(t *testing.T, root string, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal("读不到靶子 " + rel + " :: " + err.Error())
	}
	return string(b)
}

// countLines 数一份文本里的 '\n' 个数——这就是全仓库公认的「行数」口径
// （前端那条 1000 行围栏也按这个数）。CRLF 里 '\n' 同样每行一个，所以不必分种类。
func countLines(s string) int {
	return bytes.Count([]byte(s), []byte("\n"))
}

// TestDocFileTableLineCountsAreLive 代码文档 §1 那张表的行数必须与盘上一致。
//
// 契约：表里每一行形如「| `路径` | 数字 | 职责 |」，路径相对仓库根；
// 数字必须等于该文件真实的行数。所有错位一次报全，别报第一条就退。
func TestDocFileTableLineCountsAreLive(t *testing.T) {
	root := repoRootFromPkg(t)
	doc := readRepoFileOrDie(t, root, "docs/workflow/站点工作流生成与回放-代码文档.md")
	checked := 0
	var bad []string
	for _, ln := range strings.Split(doc, "\n") {
		if !strings.HasPrefix(ln, "| `") {
			continue
		}
		cols := strings.Split(ln, "|")
		if len(cols) != 5 {
			continue
		}
		rel := strings.Trim(strings.TrimSpace(cols[1]), "`")
		// 表里点的名只许是仓库内那一族：出现一份不在 src/ 下的路径，要么是有人在表里
		// 加了别的东西，要么是路径写法漂了——两种都得看得见，不许静默少核一行
		// （少核的那一行正是「行数过期」唯一不会被发现的形状）。
		if !strings.HasPrefix(rel, "src/") {
			bad = append(bad, "§1 那张表里有一行点的是 src/ 之外的路径："+rel)
			continue
		}
		want := strings.TrimSpace(cols[2])
		n, err := strconv.Atoi(want)
		if err != nil {
			bad = append(bad, "行数那一格不是数字（"+rel+"）："+want)
			continue
		}
		got := countLines(readRepoFileOrDie(t, root, rel))
		checked++
		if got != n {
			bad = append(bad, rel+"：表里写 "+strconv.Itoa(n)+" 行，盘上是 "+strconv.Itoa(got)+" 行")
		}
	}
	if checked < 6 {
		t.Fatal("这张表只核了 " + strconv.Itoa(checked) + " 行，少于已知的六行——" +
			"多半是表格形状被改了，这条围栏要跟着改而不是空转")
	}
	for _, s := range bad {
		t.Error(s)
	}
	t.Log("逐格核过 " + strconv.Itoa(checked) + " 行的行数")
}

// TestDocFrontendFenceMarginIsLive 钉文档里那句「N 行，离那条 1000 行围栏还差 M 行」。
//
// 那句是一枚「余量」承诺：16f 那份前端当时 982 行。余量算错（或围栏上限被改）
// 都会让下一位改前端的人按错的余量往里塞，直撞仓库那条体量围栏。
func TestDocFrontendFenceMarginIsLive(t *testing.T) {
	root := repoRootFromPkg(t)
	doc := readRepoFileOrDie(t, root, "docs/workflow/站点工作流生成与回放-代码文档.md")
	re := regexp.MustCompile(`(\d+) 行，离那条 (\d+) 行围栏还差 (\d+) 行`)
	ms := re.FindAllStringSubmatch(doc, -1)
	if len(ms) != 1 {
		t.Fatal("那句余量承诺只找到 " + strconv.Itoa(len(ms)) + " 处（应当恰好一处），围栏没法定位它")
	}
	got := countLines(readRepoFileOrDie(t, root, "src/internal/web/static/split/app.js/16f-workflow.js"))
	cited, _ := strconv.Atoi(ms[0][1])
	limit, _ := strconv.Atoi(ms[0][2])
	margin, _ := strconv.Atoi(ms[0][3])
	if got != cited {
		t.Error("16f 那份前端：文档写 " + strconv.Itoa(cited) + " 行，盘上是 " + strconv.Itoa(got) + " 行")
	}
	if limit-got != margin {
		t.Error("那句余量算错了：上限 " + strconv.Itoa(limit) + " 减真实 " + strconv.Itoa(got) +
			" 应是 " + strconv.Itoa(limit-got) + "，文档写 " + strconv.Itoa(margin))
	}
	// 上限那一格必须与真围栏同值，否则「余量」是照旧上限算的
	fenceSrc := readRepoFileOrDie(t, root, "src/internal/web/repo_size_fence_test.go")
	fr := regexp.MustCompile(`maxFileLines = (\d+)`).FindSubmatch([]byte(fenceSrc))
	if fr == nil {
		t.Fatal("体量围栏里认不出 maxFileLines 那一行，这条对照失效")
	}
	real, _ := strconv.Atoi(string(fr[1]))
	if real != limit {
		t.Error("文档引用的围栏上限是 " + strconv.Itoa(limit) + "，围栏里写的是 " + strconv.Itoa(real))
	}
}

// TestJudgeGateCountIsFiveInBothPlaces 钉「五道闸」这个数与它的次序：
// 函数注释列几条、两份文档就说几条，且文档那五条的次序等于代码里的判定次序。
//
// 第 24 轮加第 2 道闸（模型问答轮次）之后，注释与使用手册都还停留在旧的合并形状——
// 条数与次序是契约不是散文：读注释的人会以为轮次那道闸排在最后，
// 于是一件「只问一次就交答案」的坏法被排到第 4 条去查，查不到。
func TestJudgeGateCountIsFiveInBothPlaces(t *testing.T) {
	src := readRepoFileOrDie(t, ".", "site_flow_gen.go")
	i := strings.Index(src, "// judgeSiteFlowRun")
	j := strings.Index(src, "func judgeSiteFlowRun(")
	if i < 0 || j <= i {
		t.Fatal("认不出 judgeSiteFlowRun 那段注释的起止（这条围栏就靠它定位）")
	}
	block := src[i:j]
	for k := 1; k <= 5; k++ {
		if c := strings.Count(block, "\n//  "+strconv.Itoa(k)+". "); c != 1 {
			t.Error("那段注释的第 " + strconv.Itoa(k) + " 道闸标记出现 " + strconv.Itoa(c) + " 次，应当 1 次")
		}
	}
	if c := strings.Count(block, "\n//  6. "); c != 0 {
		t.Error("那段注释冒出了第 6 道（出现 " + strconv.Itoa(c) + " 次）——要么闸变多，要么编号漂移")
	}
	if !strings.Contains(block, "五道闸") {
		t.Error("那段注释抬头没写「五道闸」")
	}
	// 注释里第 2 道必须是轮次那道（它排在非空序列之前才是代码次序）
	if !strings.Contains(block, "\n//  2. 至少问过两轮模型") {
		t.Error("那段注释的第 2 道不是「至少问过两轮模型」，次序与代码不一致")
	}

	root := repoRootFromPkg(t)
	doc := readRepoFileOrDie(t, root, "docs/workflow/站点工作流生成与回放-代码文档.md")
	if !strings.Contains(doc, "## 4. 生成：五道闸") {
		t.Error("代码文档 §4 的标题没写「五道闸」")
	}
	if !strings.Contains(doc, "`judgeSiteFlowRun` 五道闸") {
		t.Error("代码文档 §1 那张表里，生成那一路还写着旧的闸数")
	}

	man := readRepoFileOrDie(t, root, "docs/workflow/自动投递简历-使用手册.md")
	if !strings.Contains(man, "后台只认这五条") {
		t.Error("使用手册那句「后台只认这N条」不是五条")
	}
	// 次序只在「什么才算已验证」那一块里判：整本手册里这些短语可能在病因表再出现，
	// 拿首次命中当次序会把一块好好的列表读成乱序。
	start := strings.Index(man, "### 什么才算「已验证」")
	if start < 0 {
		t.Fatal("使用手册里认不出「什么才算「已验证」」那一块")
	}
	rest := man[start:]
	end := strings.Index(rest[3:], "\n## ")
	if end < 0 {
		t.Fatal("那一块后面找不到下一个二级标题，块边界没法定")
	}
	body := rest[:end+3]
	names := []string{"至少向模型问过两轮", "最后一句里能读出一份", "每一步的工具名都在本项目注册"}
	prev := -1
	for _, nm := range names {
		c := strings.Count(body, nm)
		if c != 1 {
			t.Error("那一块里「" + nm + "」出现 " + strconv.Itoa(c) + " 次，应当恰好 1 次")
			continue
		}
		at := strings.Index(body, nm)
		if at < prev {
			t.Error("那一块的次序与代码判定次序不一致：" + nm + " 排在了前一条之前")
		}
		prev = at
	}
}

// TestManualWorkerCellShapesComeFromTheProduct 使用手册里关于「由哪个员工去跑」那一格的每一句话，
// 必须是 16j 当头发射的形状（第 31 轮 N-17）。
//
// 为什么要有这一条：N-17 之前手册 §1 教用户的正是产品那句谎——「下拉显示（没有可选员工…）就是还没有」。
// 盘上其实有员工，只是那一列还没被读到（填候选的那一句当时只挂在「打开某条工作流」之后）。
// 前端修完，这句话若还留在手册里，等于把同一枚谎交回用户手上：他会把一个还在读（或读断）的界面
// 当成「一名员工也没有」，跑去新建员工。手册是被用户照着做的，它引的每一档都得能对着产品现算。
//
// 抽取口径刻意不用中文 needle：字面选项与状态行原话都从 16j 的结构里现抽，改文案会两边一起动；
// 而那句被禁的旧谎只有一处出处——internal/web 那条围栏的原始字符串，这里从它抽，不手抄第二份。
func TestManualWorkerCellShapesComeFromTheProduct(t *testing.T) {
	root := repoRootFromPkg(t)
	man := readRepoFileOrDie(t, root, "docs/workflow/自动投递简历-使用手册.md")
	site := readRepoFileOrDie(t, root, "src/internal/web/static/split/app.js/16j-workflow-siteflow.js")
	fence := readRepoFileOrDie(t, root, "src/internal/web/static_workflow_worker_coldstart_test.go")

	// ① 抄写口里那两枚字面选项（「还在读」与「真没有」）：手册必须逐枚引到。
	//    其余两档是 `wfBootWorkerOpts(wsel)`（真清单、读断都抄绑定行当日的原文），不在此列。
	i := strings.Index(site, "function wfBootWorkerCopy() {")
	j := strings.Index(site[i:], "\n  }\n")
	if i < 0 || j < 0 {
		t.Fatal("找不到 wfBootWorkerCopy 的函数体，这一族的靶子没了")
	}
	lits := regexp.MustCompile(`<option value="">([^<]+)</option>`).FindAllStringSubmatch(site[i:i+j], -1)
	if len(lits) != 2 {
		t.Fatalf("抄写口里抽出 %d 枚字面选项（应为 2：还在读 / 真没有），形状变了", len(lits))
	}
	for _, ms := range lits {
		if !strings.Contains(man, ms[1]) {
			t.Error("使用手册没有讲这一档界面话：「" + ms[1] + "」——用户会把它当成另一种意思")
		}
	}

	// ② 确定键拦下时说的那句原话。
	g := strings.Index(site, "if (!wfBootVal('#wfBtWorker'))")
	if g < 0 {
		t.Fatal("找不到那条提交闸，手册里关于「没选员工」的话就没了对照对象")
	}
	m2 := regexp.MustCompile(`wfBootStatus\(st, '([^']+)'`).FindStringSubmatch(site[g : g+520])
	if m2 == nil {
		t.Fatal("提交闸里认不出那句状态行原话")
	}
	if !strings.Contains(man, m2[1]) {
		t.Error("使用手册没引确定键那句原话：「" + m2[1] + "」")
	}

	// ③ 那句谎：唯一出处是 internal/web 围栏里的原始字符串，手册里一处都不许出现。
	lie := regexp.MustCompile("`'<option value=\"\">([^`]*)`").FindStringSubmatch(fence)
	if lie == nil {
		t.Fatal("认不出 internal/web 围栏里被禁的那句话，这条对照失效")
	}
	if n := strings.Count(man, lie[1]); n != 0 {
		t.Error("使用手册里还引着那句谎（命中 " + strconv.Itoa(n) + " 处）：「" + lie[1] +
			"」——它会教用户把「还没读到」当成「一名也没有」")
	}
}
