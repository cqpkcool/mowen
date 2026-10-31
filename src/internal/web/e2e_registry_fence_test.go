package web

// e2e 套件注册围栏。
//
// 为什么需要：新增一个 e2e/run_<suite>.sh 而忘了登记进 run_all.sh，它照样能手工点名跑、
// 照样绿，但全量回归永远不会碰它 —— 这类「测试存在但从不运行」的失效是静默的，
// 比少写一条测试更糟（它还留下一份「已经验过」的假证据）。反向同理：SUITES 里留着一个
// 已删除的套件名，全量跑到那一格只打一行「找不到脚本」，容易被当成环境噪音略过。
//
// 三处都要齐（run_all.sh 的三个位置各管一件事）：
//   1) SUITES 默认序列 —— 不在这里就不会被跑
//   2) 未知套件白名单分支 —— 不在这里，点名跑它会被当成拼错的套件名直接退出
//   3) 端口账本里的分支（PORTS_USED 或明确「不占端口」）—— 缺了它，上一轮残留的
//      孤儿进程拦不住，本轮会连到旧二进制并报 PASS（最危险的假阳性）

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// standaloneSuites 是「有脚本、但按设计不进默认序列」的名单。每条都必须写清理由；
// 套件并入默认序列后条目要删掉（不删就是死名单）。
var standaloneSuites = map[string]string{
	"e2e_real_product": "自行起静态服务 + 驱动真实 Chrome，不依赖编译好的二进制，故独立运行（脚本头注释同步说明）",
	// 一次性截图辅助：全文零条 check()/note()，只产出一张 caret_compare.png 供人眼对比。
	// 并进默认序列只会多一个「永远绿」的空格（正是本围栏要防的那种假证据），故留单跑。
	// 附带一条别踩的坑：它默认占 8393/8392，与已注册的 model_retry 同口 —— 若要把它转正，先换端口。
	"shot_caret": "零断言的截图脚本（用完即弃），不是回归套件；默认端口还与 model_retry 撞（2026-09-26 考证）",
	// 知识库那一条走的是**真**依赖：CGO_ENABLED=1 编的二进制（纯 Go 那份嵌入引擎按 R1 是降级替身，
	// 正例必红）、本机在应答的 Qdrant、以及 .mowen/models 下 344MB 的 ONNX 权重。
	// 三件任缺其一它自己 exit 2（绝不 skip），于是并进默认序列会让每次全量回归都欠着这三件——
	// 而 run_all 的其它 20 条都只欠一份二进制。缺席时的表现是一格 ERROR 混在真缺陷里，
	// 比"这条从不跑"更难归因，故留单跑；脚本头把三件前置逐条写明了。
	"knowledge_node": "真依赖四件（CGO 二进制 + 本机 Qdrant + 344MB 嵌入权重 + ui 段那台真浏览器）才成立，" +
		"缺件即 exit 2；全量回归只欠二进制，把它并进来会让每轮都欠着另三件（2026-10-09 考证，" +
		"2026-10-10 加 upload/ui 两段时补上浏览器那一件）",
	// Qdrant 管理面板那一条欠的是另外两件：本机那份 qdrant.exe 部署（借 .mowen/qdrant 那一份，
	// 86MB，不在交付包里）与「那个端口此刻没人应答」——后者是硬前置而不是可忽略的环境差异：
	// 用户自己那一份在跑时「只停自己起的」那条归属闸会让 owned 恒 false，正例段那几格永远量不到。
	// 缺任一件脚本自己 exit 2（绝不 skip），所以同样不进默认序列（2026-10-09 考证）。
	"qdrant_admin": "真依赖两件（本机那份 qdrant.exe 部署 + 目标端口此刻空闲）才成立，缺件即 exit 2；" +
		"端口被用户自己那份占着时归属闸会让 owned 恒 false，正例段量不到，故留单跑",
	// PS 设计师画布的真进程验收（起服务 + 假模型 + 真媒体工具 + 独立解码器读盘）。
	// 留单跑的理由不是环境，而是被测对象此刻就是坏的：psd_edit 建出来的图层通道按 RLE 声明却写裸平面，
	// 逐层导出解不开（缺陷 A，2026-10-18 定位，等裁定）。这条按设计是红的，
	// 并进默认序列会让每轮全量都欠着一个未裁的产品缺陷、把红混进别人的批次里。
	// **修完 A 就把它转正**（补 SUITES 默认序列 · 未知套件白名单分支 · 端口账本 8431/8430 那格），并删掉本条——
	// 留着就是本围栏要防的死名单。形状对齐 ui_budget 当年的处置：红着先单跑，修好再进默认顺序。
	"ps_designer": "被测对象此刻按设计是红的（缺陷 A：psd_edit 图层通道没编码，psd_layer_export 解不开、" +
		"导出 0 张），并进默认序列会把这条红混进每轮全量；修完 A 立即转正并删本条（2026-10-18 考证）",
}

// parseRunAll 拆出默认序列、套件白名单分支里的名字、以及端口账本里有分支的名字。
func parseRunAll(t *testing.T, dir string) (defaultSuites []string, whitelisted map[string]bool, branched map[string]bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "run_all.sh"))
	if err != nil {
		t.Fatalf("读 run_all.sh 失败: %v", err)
	}
	whitelisted, branched = map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "SUITES=") {
			defaultSuites = append(defaultSuites,
				strings.Fields(strings.Trim(strings.TrimPrefix(t, "SUITES="), "\""))...)
			continue
		}
		if !strings.Contains(t, ";;") || !strings.Contains(t, ")") {
			continue
		}
		head := strings.TrimSpace(strings.SplitN(t, ")", 2)[0])
		if head == "*" || head == "" || strings.HasPrefix(head, "#") {
			continue
		}
		if strings.Contains(head, "|") { // 一行 case 分支列多个套件名 = 未知套件白名单
			for _, name := range strings.Split(head, "|") {
				whitelisted[strings.TrimSpace(name)] = true
			}
			continue
		}
		branched[head] = true // 端口账本里的单套件分支（可能什么都不设，如 harness_selfcheck）
	}
	return defaultSuites, whitelisted, branched
}

func TestEveryE2eSuiteIsRegisteredInRunAll(t *testing.T) {
	dir := filepath.Join(mustRepoRoot(t), "e2e")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读 e2e 目录失败: %v", err)
	}
	defaultSuites, whitelisted, branched := parseRunAll(t, dir)
	inDefault := map[string]bool{}
	for _, s := range defaultSuites {
		inDefault[s] = true
	}

	found := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "run_") || !strings.HasSuffix(name, ".sh") || name == "run_all.sh" {
			continue
		}
		suite := strings.TrimSuffix(strings.TrimPrefix(name, "run_"), ".sh")
		found++
		if _, ok := standaloneSuites[suite]; ok {
			// 独立套件本来就不经 run_all 调用（自己起服务/自带夹具），三处都不要求
			continue
		}
		missing := []string{}
		if !inDefault[suite] {
			missing = append(missing, "SUITES 默认序列")
		}
		if !whitelisted[suite] {
			missing = append(missing, "未知套件白名单分支")
		}
		if !branched[suite] {
			missing = append(missing, "端口账本分支")
		}
		if len(missing) > 0 {
			t.Errorf("套件 %s 缺注册位：%s（后果见本文件头注释）", suite, strings.Join(missing, " · "))
		}
	}
	// 「一条都没扫到」一定是路径或命名假设坏了，不是仓库真的没有套件
	if found < 10 {
		t.Fatalf("只扫到 %d 个 e2e 套件，明显不对（检查 e2e/run_*.sh 的命名口径）", found)
	}
}

// 默认序列里不许留着没有脚本的名字。
func TestRunAllDefaultSuitesAllHaveScripts(t *testing.T) {
	dir := filepath.Join(mustRepoRoot(t), "e2e")
	defaultSuites, _, _ := parseRunAll(t, dir)
	if len(defaultSuites) < 10 {
		t.Fatalf("只解析出 %d 个默认套件，解析口径坏了", len(defaultSuites))
	}
	for _, s := range defaultSuites {
		if _, err := os.Stat(filepath.Join(dir, "run_"+s+".sh")); err != nil {
			t.Errorf("SUITES 里的 %s 没有对应脚本 run_%s.sh", s, s)
		}
	}
}

// 名单本身也要防腐：条目对应的脚本要是被删了，理由就该跟着一起消失。
func TestStandaloneSuiteAllowlistIsNotDead(t *testing.T) {
	dir := filepath.Join(mustRepoRoot(t), "e2e")
	for suite, reason := range standaloneSuites {
		if _, err := os.Stat(filepath.Join(dir, "run_"+suite+".sh")); err != nil {
			t.Errorf("独立套件名单里的 %s 已没有脚本（理由：%s），条目该删", suite, reason)
		}
		if strings.TrimSpace(reason) == "" {
			t.Errorf("独立套件 %s 没写理由", suite)
		}
	}
}

func mustRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..") // 测试跑在 src/internal/web，向上三级 = 仓库根
	if err != nil {
		t.Fatalf("定位仓库根失败: %v", err)
	}
	return root
}
