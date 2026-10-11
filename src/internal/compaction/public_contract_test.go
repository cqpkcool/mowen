package compaction_test

// 本文件是「包外能拿到什么」这一件事的围栏（外部测试包，与白盒用例分层）。
//
// 它要钉的是包注释里那句承诺：「收拢后判据只有一份实现，引用方只能拿到同一个结论」。
// 此前这句话只靠注释守着 —— Decide 是导出的，任何包都能 compaction.Decide(...) 自己拼一份
// 阈值判断，编译通过、测试全绿，第二份判据就这么诞生了。收窄成非导出之后它**编译不过**，
// 而本文件保证这件事不会哪天又被「顺手导出给测试用」改回去。
//
// 两份名单的分工：
//   - exportedSurface 是**穷举**：多一个名字就要在这里登记一次，登记时就得回答「包外真需要它吗」；
//   - forbiddenNames 是判据与审计组装那批**具体名字**：它们曾经导出过，穷举名单挡不住
//     「重新导出但换个名字」，而名字本身是线索（评审 D-9）。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// exportedSurface 包外可见的顶层名字（函数 + 类型），穷举、不多不少。
//
// 口径：const / var 不列（Mode*/Blocked* 那批字面量是**状态词汇**而不是能力面，前端与契约测试
// 按字面量断言，收进名单只会让这份围栏变成「改一个常量也要动两处」）。方法也不列：
// 它们只能经由所属类型拿到，类型在名单里就够了。
var exportedSurface = []string{
	// —— 门面与工厂（唯一的构造入口是 New；factory 那层装配是包内细节） ——
	"Service", "Option", "New", "WithEngine", "WithTokenEstimator",
	// —— 压缩引擎（可扩展点：WithEngine 换进去的实现满足这两个类型） ——
	"Compactor", "DefaultCompactor", "NewDefaultCompactor", "ContextBuilder", "ContextRequest",
	// —— 判据参数：只能从配置或回显的生效参数**还原**，包外造不出第二个出处 ——
	"Params", "ParamsFromConfig", "ParamsFromEffective", "Effective", "State", "NewState",
	// —— 三条执行出口的返回形状 ——
	"Report", "InputReport", "PassInput", "SubmitInput", "TextInput", "NodeConfig", "Scope",
	// —— 画布节点与主链路要用的三个动作/组装口 ——
	"CompactText", "InputAuditRow", "AuditOf", "AuditReporter", "Configurer",
	// —— 旧工具结果修剪（P0-2，与压缩并列的那条「不进上下文」路线） ——
	"PruneToolOutputs", "PruneOption", "PruneReport",
}

// forbiddenNames 判据与审计组装的那批名字：必须由包内独占，以导出形式出现即判红。
//
// 逐个说清「导出了会怎样」，将来有人想导出时能看到代价而不是只看到一个名字：
//   - Decide / Decision / ReasonOf：判据的第二份出处（本包存在的全部理由）；
//   - anchorTo / historyBudget：判据的补正与目标水位，导出了就等于邀请调用方自己算阈值；
//   - InputTextPrompt / CompactNoticeText：提示词与播报措辞是包的输出形状，导出后调用方会开始
//     拼自己的版本，「面板与日志说同一句话」立刻失效；
//   - HistoryAuditRow / WouldGrow：审计行组装与回滚底线，两处都只该在压缩现场被调用。
var forbiddenNames = []string{
	"Decide", "Decision", "ReasonOf", "AnchorTo", "HistoryBudget", "WouldGrow",
	"InputTextPrompt", "CompactNoticeText", "HistoryAuditRow",
	"MustKeepTokens", "VerifySummary", "SummaryVerdict", "ConstraintPatchBlock",
	"DetectRepeatRebuild", "RepeatSignal",
}

// sourceDecls 读出本目录非测试文件里的顶层导出声明名（用 Go 自己的解析器，不靠正则）。
func sourceDecls(t *testing.T) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	fset := token.NewFileSet()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读本包目录失败: %v", err)
	}
	for _, f := range files {
		p := filepath.Join(".", f.Name())
		if f.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			continue
		}
		file, e := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if e != nil {
			t.Fatalf("解析 %s 失败: %v", p, e)
		}
		for _, d := range file.Decls {
			switch decl := d.(type) {
			case *ast.FuncDecl:
				// 方法（有 receiver）不算能力面：只能经由所属类型拿到。
				if decl.Recv != nil || !decl.Name.IsExported() {
					continue
				}
				names[decl.Name.Name] = true
			case *ast.GenDecl:
				if decl.Tok != token.TYPE {
					continue // const / var 是状态词汇，不在本围栏口径内
				}
				for _, spec := range decl.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.IsExported() {
						names[ts.Name.Name] = true
					}
				}
			}
		}
	}
	return names
}

// TestPublicSurfaceIsExactlyTheDeclaredSet 包外可见的顶层名字必须与名单严格一致：多一个、少一个都红。
//
// 两个方向都要钉：多一个意味着能力面在无人要求时膨胀（正是本轮收窄要打掉的东西），
// 少一个意味着有人在包外还在用的入口被删了——那不该由这次改动顺手决定。
func TestPublicSurfaceIsExactlyTheDeclaredSet(t *testing.T) {
	got := sourceDecls(t)
	want := map[string]bool{}
	for _, n := range exportedSurface {
		want[n] = true
	}
	var extra, missing []string
	for n := range got {
		if !want[n] {
			extra = append(extra, n)
		}
	}
	for _, n := range exportedSurface {
		if !got[n] {
			missing = append(missing, n)
		}
	}
	sort.Strings(extra)
	sort.Strings(missing)
	if len(extra) > 0 {
		t.Errorf("能力面多出的名字（要导出请先回答「包外谁需要它」）: %v", extra)
	}
	if len(missing) > 0 {
		t.Errorf("名单里承诺却已不存在的名字: %v", missing)
	}
}

// TestJudgementSymbolsStayUnexported 判据与审计组装那批名字不得以导出形式存在。
func TestJudgementSymbolsStayUnexported(t *testing.T) {
	got := sourceDecls(t)
	var hit []string
	for _, n := range forbiddenNames {
		if got[n] {
			hit = append(hit, n)
		}
	}
	if len(hit) > 0 {
		t.Fatalf("判据/措辞/审计组装被重新导出了（包外一旦能拿到，就能拼出第二份口径，而编译与测试都不会拦）: %v", hit)
	}
}

// TestPublicSurfaceIsUsableFromOutside 名单不只是「源码里长这样」，还必须真能在包外拼出一条可用链路。
//
// 这一手是编译期断言：把 New → ParamsFromConfig → CompactText → PruneToolOutputs → CompactPass
// 串一遍，任何一环改名、换签名或掉出包外可见面，本文件直接编译不过。
// 只扫名字的围栏会放过「导出着但签名已经用不了」这一类坏法，而它在面板上的表现是那条路静默不生效。
func TestPublicSurfaceIsUsableFromOutside(t *testing.T) {
	var svc *compaction.Service = compaction.New()
	if svc == nil {
		t.Fatal("门面构造返回 nil")
	}
	c := config.NewMergedConfig(config.NewAiManagementConfig(t.TempDir()),
		jsonx.NewObject().Put("contextTokenBudget", 1000).Put("contextCompactTriggerPercent", 0.5))
	p := compaction.ParamsFromConfig(c)
	// 判据参数的两个还原入口必须都在：节点覆盖链路带回的是 Effective 而不是 Config。
	eff := p.Effective()
	if fromEff := compaction.ParamsFromEffective(eff); fromEff.TokenBudget() != p.TokenBudget() {
		t.Fatalf("两条还原路径算出两个预算（%d vs %d）= 面板与节点各按一套判据", fromEff.TokenBudget(), p.TokenBudget())
	}
	big := strings.Repeat("上游观察。", 300)
	rep, got := compaction.CompactText(compaction.TextInput{
		Text:   big,
		Params: p,
		Mode:   compaction.ModeDetect,
		Compress: func(string) (string, bool, error) {
			t.Error("detect 不该调用摘要器")
			return "", false, nil
		},
	})
	if rep == nil || !rep.WouldAct || rep.Acted || got != big {
		t.Fatalf("detect 应只报水位且原样交回：%+v", rep)
	}
	if rep.Threshold != 500 || rep.ThresholdSource != "contextBudget" {
		t.Fatalf("包外拿到的读数必须自带会话口径算出的阈值与其出处：threshold=%d source=%q", rep.Threshold, rep.ThresholdSource)
	}
	// 修剪那条「不进上下文」的并列路线同样要在包外可用（会话侧每轮都调它）。
	hist := []model.ChatMessage{model.ToolMessage("c1", "read_file", strings.Repeat("旧结果", 4000))}
	out, pr := compaction.PruneToolOutputs(hist, compaction.PruneOption{ProtectRecentTurns: 2, MinChars: 200, MinGainTokens: 50})
	if len(out) != len(hist) {
		t.Fatalf("修剪不得改变条数（它只换内容）：%d → %d", len(hist), len(out))
	}
	if pr.Pruned < 0 {
		t.Fatal("PruneReport 形状变了")
	}
	// 会话侧出口：PassInput 的构造面必须仍能让调用方把现场交进来。
	msgs := []model.ChatMessage{model.UserMessage("一句话")}
	r := svc.CompactPass(compaction.PassInput{
		State: compaction.NewState(c), Cfg: c, Mode: compaction.ModeAuto,
		Messages: &msgs, SessionID: "s-contract", SystemPrompt: "SYS",
		Tools: jsonx.NewArray(), Model: buildmessage.ModelSpec{Model: "gpt"},
	})
	if r.Acted || r.Mode != compaction.ModeAuto {
		t.Fatalf("包外构造的一次判定形状不对：%+v", r)
	}
	// 审计行组装：节点那侧只有 InputReport，行由包内组装，target 必须自带。
	row := compaction.InputAuditRow(compaction.AuditOf{
		Scope:     compaction.Scope{RunID: "run", NodeID: "node"},
		SessionID: "s-contract",
	}, *rep, big, big)
	if row == nil || row.Target != "input" || row.RunID != "run" {
		t.Fatalf("审计行组装的归属/目标形状变了：%+v", row)
	}
}
