package compaction

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件钉的是「判据只有一份实现」这句话本身，而不是判据算得对不对（那在 judge_test.go）。
//
// 为什么要单独钉：judge.go 的注释自称唯一实现，而 text.go 一度手抄了第二份阈值判断
// （`in.Threshold <= 0` / `r.EstBefore > in.Threshold`）、would_grow 也在 pass.go 与 text.go 各一份
// 且一份写 `>` 一份写 `>=`、pass.go 还自己抢先返回 budget_off。手抄不会自己变红——
// 它只会在某次改判据时漏改一处，线上表现是「同一个弹窗里两格读数用两套口径」。
// 所以这里做的是**结构**断言：把手抄回去的形态直接判红。

// 判据形态：水位（est/Est*）或阈值（*threshold*）出现在比较运算的一侧。
var thresholdShapeRE = regexp.MustCompile(`(Est[A-Za-z]*|\best\b|[A-Za-z._]*[Tt]hreshold[A-Za-z.]*)\s*(<=|>=|<|>)`)

// 判据的唯一归属：judge.go 里的 decide（要不要压）与 wouldGrow（压完不得变大）。
const (
	judgeFile   = "judge.go"
	paramsFile  = "params.go"
	growHelper  = "wouldGrow"
	judgeFnName = "decide"
)

// would_grow 形态：压后水位与压前水位相比。
var growShapeRE = regexp.MustCompile(`\bafter\s*(<=|>=|<|>)\s*[A-Za-z._]*[Bb]efore\b`)

// 判据的两个结论字面量：只能由 decide 产出（别处出现就是手抄了一份「要不要压」）。
var judgementLiterals = []string{"BlockedBudgetOff", "BlockedNotDue"}

// shapeExemptions 点名豁免的**阈值比较行**：按形态抓的围栏看不见「这个数是哪家算出来的」，
// 而 rescueClip 的重算循环吃的就是调用方从 decide 那一份传进来的 threshold（与第 1~4 级同一个数），
// 它自己不算阈值、也不回答「要不要压」，所以不是第二份判据。
//
// 豁免只在**那一行真的被正则抓到**时才算被消费（见下面的 hitExemptions 计数）：
//   - 删掉这一条豁免 ⇒ 循环那行照旧变红（豁免不是把围栏关掉）；
//   - 把循环改成别的形状（换变量名让正则抓不到）而不撤豁免 ⇒ 豁免悬空，同样变红。
//     两头都闸住，才不会出现「围栏悄悄失明」。
var shapeExemptions = map[string]string{
	"enforcement.go:for est > threshold {": "保底按 decide 传入的那一个阈值重算读数，不另立判据",
}

// TestJudgementHasOneSource 扫本包所有非测试文件：阈值比较与 would_grow 比较只允许出现在
// judge.go 的 decide / wouldGrow 两个函数体内，判据的两个结论字面量只允许出现在 judge.go。
//
// 变异对照（每条都必须变红）：
//  1. 把 `if r.EstBefore > in.Threshold {` 抄回 text.go ⇒ 命中阈值形态；
//  2. 把 pass.go 改回 `if after > rep.EstBefore {` ⇒ 命中 would_grow 形态；
//  3. 在 pass.go 里抢先 `rep.Blocked = BlockedBudgetOff` ⇒ 命中字面量归属。
func TestJudgementHasOneSource(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("未能列出本包源文件：err=%v files=%d", err, len(files))
	}
	single, err := ownedLines(judgeFile)
	if err != nil {
		t.Fatalf("读判据归属文件失败: %v", err)
	}
	// 自证（正对照）：归属文件自己那两条必须被同一组正则抓到，
	// 否则「零命中」到底是围栏干净还是正则失灵，无人看得出来。
	if !single.hasThresholdShape || !single.hasGrowShape {
		t.Fatalf("正对照失败：judge.go 的 decide/wouldGrow 未被抓到（阈值=%v 回滚=%v），扫描器已失灵",
			single.hasThresholdShape, single.hasGrowShape)
	}
	var shapeHits, literalHits []string
	hitExemptions := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读 %s 失败: %v", f, err)
		}
		owned := single
		if f != judgeFile {
			owned, err = ownedLines(f)
			if err != nil {
				t.Fatalf("读 %s 失败: %v", f, err)
			}
			owned.hasThresholdShape, owned.hasGrowShape = false, false
		}
		for i, line := range strings.Split(string(src), "\n") {
			if isCommentLine(line) {
				continue
			}
			where := f + ":" + strconv.Itoa(i+1)
			trimmed := strings.TrimSpace(line)
			// 点名豁免只放行 shapeExemptions 里逐字登记的那一行，且只在正则真抓到它时才算被消费。
			if _, ok := shapeExemptions[f+":"+trimmed]; ok && thresholdShapeRE.MatchString(line) {
				hitExemptions[f+":"+trimmed] = true
			} else if shapeOffSource(f, line, owned) {
				shapeHits = append(shapeHits, where+"  "+trimmed)
			}
			if f != judgeFile && f != paramsFile {
				for _, lit := range judgementLiterals {
					if strings.Contains(line, lit) {
						literalHits = append(literalHits, where+"  "+trimmed)
					}
				}
			}
		}
	}
	if len(shapeHits) > 0 {
		t.Fatalf("判据出现了第二份实现（阈值判断只允许在 judge.go 的 decide、回滚底线只允许在 wouldGrow）:\n%s",
			strings.Join(shapeHits, "\n"))
	}
	if len(literalHits) > 0 {
		t.Fatalf("判据结论字面量只能由 decide 产出，别处出现就是手抄:\n%s", strings.Join(literalHits, "\n"))
	}
	// 豁免不能悬空：源文件里那一行没了（删掉了、或换了个正则抓不到的形状），豁免条目也必须一起删。
	// 没有这一条，围栏会在某次改动之后悄悄变成「谁也不保护的豁免 + 零命中」，而账面仍是绿的。
	for key, why := range shapeExemptions {
		if !hitExemptions[key] {
			t.Fatalf("点名豁免 %q 没被消费：源文件里已抓不到这一行，豁免该一起删（登记理由：%s）", key, why)
		}
	}
}

// judgeOwnership 一个文件里被豁免的行（属于 decide / wouldGrow 函数体）+ 是否真的抓到过形态。
type judgeOwnership struct {
	judgeLines        map[string]bool
	growLines         map[string]bool
	hasThresholdShape bool
	hasGrowShape      bool
}

// ownedLines 按「func 名 + 到下一个行首 } 收尾」取出 decide / wouldGrow 的行集合。
func ownedLines(file string) (judgeOwnership, error) {
	out := judgeOwnership{judgeLines: map[string]bool{}, growLines: map[string]bool{}}
	src, err := os.ReadFile(file)
	if err != nil {
		return out, err
	}
	lines := strings.Split(string(src), "\n")
	for i := range lines {
		which := map[string]bool{}
		switch {
		case strings.HasPrefix(lines[i], "func "+judgeFnName+"("):
			which = out.judgeLines
		case strings.HasPrefix(lines[i], "func "+growHelper+"("):
			which = out.growLines
		default:
			continue
		}
		for j := i; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j])
			which[trimmed] = true
			if thresholdShapeRE.MatchString(lines[j]) {
				out.hasThresholdShape = true
			}
			if growShapeRE.MatchString(lines[j]) {
				out.hasGrowShape = true
			}
			if lines[j] == "}" {
				break
			}
		}
	}
	return out, nil
}

func isCommentLine(line string) bool {
	s := strings.TrimSpace(line)
	return strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/*") || strings.HasPrefix(s, "*")
}

// shapeOffSource 判一行是不是「判据形态出现在了它的归属之外」。
// 抽成函数只为了下面那条合成对照能直接打它：整文件扫描的绿看不出判据本身还在不在工作
// （把 `!owned.judgeLines[trimmed]` 改成 `!true` 时，真源码一片干净，而围栏已经瞎了）。
func shapeOffSource(f, line string, owned judgeOwnership) bool {
	trimmed := strings.TrimSpace(line)
	return (thresholdShapeRE.MatchString(line) && !owned.judgeLines[trimmed]) ||
		(growShapeRE.MatchString(line) && !owned.growLines[trimmed])
}

// TestJudgementHasOneSource_NegativeControl 围栏的负向对照：同一行判据形态，出现在 judge.go 的
// decide 里放行、出现在别的文件里必须抓到。这一格是「检测器本身没瞎」的证明——
// 只看真源码零命中的话，任何把判据分支写死的变异都照绿。
func TestJudgementHasOneSource_NegativeControl(t *testing.T) {
	single, err := ownedLines(judgeFile)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", judgeFile, err)
	}
	if len(single.judgeLines) == 0 || len(single.growLines) == 0 {
		t.Fatal("归属行集合是空的：ownedLines 没抓到 decide/wouldGrow，整条围栏已在空转")
	}
	// 取 decide 里真实存在的一条阈值行，原样搬到另一个文件名下 ⇒ 必须被抓到。
	var line string
	for l := range single.judgeLines {
		if thresholdShapeRE.MatchString(l) {
			line = l
			break
		}
	}
	if line == "" {
		t.Fatal("decide 里没有一条被阈值正则抓到的行，正对照早已失灵")
	}
	if shapeOffSource(judgeFile, line, single) {
		t.Fatalf("decide 自己的那行被当成第二份实现了（归属豁免没生效）：%q", line)
	}
	other := judgeOwnership{judgeLines: map[string]bool{}, growLines: map[string]bool{}}
	if !shapeOffSource("text.go", line, other) {
		t.Fatalf("手抄回别的文件却没被抓到：%q ⇒ 检测器已瞎", line)
	}
	// 回滚形态同理：wouldGrow 里那条放行、别处必须抓。
	var growLine string
	for l := range single.growLines {
		if growShapeRE.MatchString(l) {
			growLine = l
			break
		}
	}
	if growLine == "" {
		t.Fatal("wouldGrow 里没有一条被回滚正则抓到的行，正对照早已失灵")
	}
	if shapeOffSource(judgeFile, growLine, single) || !shapeOffSource("pass.go", growLine, other) {
		t.Fatalf("回滚形态的归属判反了：%q", growLine)
	}
}

// TestWouldGrow_BoundaryIsEqual 定义性底线的边界：相等也算没压动（这一级白跑，阶梯继续往下）。
//
// 这条边界是本次收口唯一的语义变更（pass.go 此前写 `>`、text.go 写 `>=`）。
// 变异对照：helper 改成 `after > before` ⇒ 「相等」那一格变红。
func TestWouldGrow_BoundaryIsEqual(t *testing.T) {
	cases := []struct {
		before, after int
		want          bool
	}{
		{100, 99, false},
		{100, 100, true},
		{100, 101, true},
		{0, 0, true}, // 空对空也不算压动：提交一份空结果不如维持原样
	}
	for _, c := range cases {
		if got := wouldGrow(c.before, c.after); got != c.want {
			t.Fatalf("wouldGrow(%d,%d) 应为 %v，实际 %v", c.before, c.after, c.want, got)
		}
	}
}

// TestParamsFromEffectiveRoundTrip 节点回显的那份生效参数能原样还原成判据参数。
//
// 这是「画布上压输入那份数据用的是同一次执行的同一个水位」的全部实现：还原错任何一个字段，
// 输入通道就会按另一个阈值判断（面板上两格对不上，且没有任何报错）。
func TestParamsFromEffectiveRoundTrip(t *testing.T) {
	p := Params{tokenBudget: 4000, charBudget: 16000, triggerPercent: 0.7, headProtect: 5, tailRatio: 20, toolResultMaxChar: 3000}
	got := ParamsFromEffective(p.Effective())
	if got != p {
		t.Fatalf("Effective 还原后与参数快照不等:\n  原 %+v\n  还原 %+v", p, got)
	}
	if decide(got, 2900, ModeAuto) != decide(p, 2900, ModeAuto) {
		t.Fatal("还原出的参数与原判据结论不一致")
	}
}

// textFixture 一次 CompactText 的输入：阈值由参数快照算出（预算 1000 × 0.85 = 850）。
func textFixture(text, mode, out string, called *int) TextInput {
	return TextInput{
		Text:   text,
		Params: Params{tokenBudget: 1000, triggerPercent: 0.85},
		Mode:   mode,
		Compress: func(string) (string, bool, error) {
			if called != nil {
				*called++
			}
			return out, true, nil
		},
	}
}

// TestCompactText_DecisionsFromParams 输入通道那份判据的六种结论，逐格钉住「手抄回去就变红」。
func TestCompactText_DecisionsFromParams(t *testing.T) {
	big := strings.Repeat("a", 4000)  // ASCII ⇒ 1000 token > 阈值 850
	small := strings.Repeat("a", 800) // 200 token < 阈值 850
	cases := []struct {
		name      string
		text      string
		mode      string
		out       string
		wantAct   bool
		wantWould bool
		wantBlock string
		wantCalls int
	}{
		{name: "越线且压小", text: big, mode: ModeAuto, out: "ok", wantAct: true, wantWould: true, wantCalls: 1},
		{name: "未越线不动", text: small, mode: ModeAuto, out: "ok", wantBlock: BlockedNotDue, wantCalls: 0},
		{name: "压完变大回滚", text: big, mode: ModeAuto, out: big + "更长的摘要结果，反而更长了", wantWould: true, wantBlock: BlockedWouldGrow, wantCalls: 1},
		{name: "压完一样长也算白跑", text: big, mode: ModeAuto, out: big, wantWould: true, wantBlock: BlockedWouldGrow, wantCalls: 1},
		{name: "detect 永不动手", text: big, mode: ModeDetect, out: "ok", wantWould: true, wantCalls: 0},
		// force 的语义是「历史这一份明确压一次」，不该顺带把一段没越线的短文本也压掉（白烧一次调用）。
		{name: "force 不越过来压输入", text: small, mode: ModeForce, out: "ok", wantBlock: BlockedNotDue, wantCalls: 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls := 0
			rep, outText := CompactText(textFixture(c.text, c.mode, c.out, &calls))
			if rep == nil {
				t.Fatal("非空输入应产生报告")
			}
			if rep.Acted != c.wantAct {
				t.Fatalf("acted 应为 %v，实际 %v（blocked=%s）", c.wantAct, rep.Acted, rep.Blocked)
			}
			if rep.WouldAct != c.wantWould {
				t.Fatalf("wouldAct 应为 %v，实际 %v", c.wantWould, rep.WouldAct)
			}
			if rep.Blocked != c.wantBlock {
				t.Fatalf("blocked 应为 %q，实际 %q", c.wantBlock, rep.Blocked)
			}
			if calls != c.wantCalls {
				t.Fatalf("模型调用次数应为 %d，实际 %d（不该动手的时候动手就是白烧钱）", c.wantCalls, calls)
			}
			if rep.Threshold != 850 {
				t.Fatalf("阈值应由参数快照算出（1000×0.85），实际 %d", rep.Threshold)
			}
			if !rep.Acted && outText != c.text {
				t.Fatalf("未动手必须原样交回，实际前 40 字 %q", firstRunes(outText, 40))
			}
		})
	}
}

// TestCompactText_BudgetOff 预算没开时绝不能把「threshold=0」当成「全都压」。
func TestCompactText_BudgetOff(t *testing.T) {
	calls := 0
	in := textFixture(strings.Repeat("a", 4000), ModeAuto, "ok", &calls)
	in.Params = Params{}
	rep, out := CompactText(in)
	if rep.Blocked != BlockedBudgetOff || rep.Acted || calls != 0 {
		t.Fatalf("无预算应报 budget_off 且不调模型，实际 blocked=%q acted=%v calls=%d", rep.Blocked, rep.Acted, calls)
	}
	if out == "" {
		t.Fatal("未动手时第二条返回值必须是原文")
	}
	if rep.Threshold != 0 {
		t.Fatalf("无预算时阈值读数应为 0，实际 %d", rep.Threshold)
	}
}

// TestCompactText_ThresholdKnobWired 同一段文本，预算变了 ⇒ 结论必须跟着变。
//
// 这条钉的是「参数真的接到了判据上」：TextInput 若把阈值写死，上面那张表全绿也发现不了。
func TestCompactText_ThresholdKnobWired(t *testing.T) {
	text := strings.Repeat("a", 4000) // 1000 token
	loose := textFixture(text, ModeAuto, "ok", nil)
	loose.Params = Params{tokenBudget: 4000, triggerPercent: 0.85} // 阈值 3400 > 1000
	if rep, _ := CompactText(loose); rep.WouldAct || rep.Blocked != BlockedNotDue {
		t.Fatalf("宽预算下不该动手，实际 wouldAct=%v blocked=%s", rep.WouldAct, rep.Blocked)
	}
	tight := textFixture(text, ModeAuto, "ok", nil)
	tight.Params = Params{tokenBudget: 1000, triggerPercent: 0.5} // 阈值 500 < 1000
	if rep, _ := CompactText(tight); !rep.WouldAct {
		t.Fatalf("紧预算下应动手，实际 blocked=%s", rep.Blocked)
	}
}

// TestCompactText_CompressorWithoutBodyNeverCommits 模型没吐正文 = 与报错同等对待，不提交。
//
// 第二个返回值是 compressTextWithModel 的口径：它返回了兜底串而不是模型正文。若这里当成成功，
// 入口会把一段「谁也没写过」的文本当作压缩结果交回，同时在审计表里记一行 acted=true
// —— 正是「压过了」这句谎话的另一个版本。
func TestCompactText_CompressorWithoutBodyNeverCommits(t *testing.T) {
	big := strings.Repeat("a", 4000) // 1000 token > 阈值 850
	calls := 0
	in := textFixture(big, ModeForce, "ok", &calls)
	in.Compress = func(string) (string, bool, error) {
		calls++
		return "模型没吐正文时的兜底串", false, nil
	}
	rep, out := CompactText(in)
	if rep == nil {
		t.Fatal("越线的那份应产生报告（哪怕没动手）")
	}
	if rep.Acted || rep.Blocked != BlockedBuildFailed {
		t.Fatalf("没拿到正文必须报 build_failed 且不动手，实际 acted=%v blocked=%q", rep.Acted, rep.Blocked)
	}
	if out != big {
		t.Fatalf("未动手时第二条返回值必须是原文，实际前 30 字 %q", firstRunes(out, 30))
	}
}

// TestCompactText_EmptyTextProducesNoReport 本轮没有内容可压时不造报告。
//
// 审计表口径的源头就在这：报告为 nil，节点那一侧就不会落行。若这里造出一份全 0 的报告，
// 每一轮没有投递的模型调用都会在 context_compactions 里占一格「压了 0 → 0」，
// 面板上的压缩次数也随之虚增。
func TestCompactText_EmptyTextProducesNoReport(t *testing.T) {
	calls := 0
	in := textFixture("   \n\t ", ModeForce, "ok", &calls)
	if rep, out := CompactText(in); rep != nil || out != "" {
		t.Fatalf("空白投递不该产生报告、也不该返回任何东西，实际 rep=%+v out=%q", rep, out)
	}
	if calls != 0 {
		t.Fatalf("没有内容却起了摘要调用：%d 次", calls)
	}
}

// TestInputAuditRowTargetComesFromReport 审计行的 target 只有报告一个出处。
//
// scope 那侧也有一格 Target，而它在历史路径上有「空值按 history 处理」的语义。若 InputAuditRow
// 改读 scope，两条路的行就会混在一起（面板与台账再也分不开「压的是投递还是历史」），而在 scope
// 没填的那些调用点上看起来一切正常 —— 与它撞过的那次一样：scope 里塞一份 Target 是写了没人读的第二出处。
func TestInputAuditRowTargetComesFromReport(t *testing.T) {
	rep, _ := CompactText(textFixture(strings.Repeat("a", 4000), ModeForce, "压缩稿", nil))
	if rep == nil {
		t.Fatal("夹具应当产生报告")
	}
	of := AuditOf{Scope: Scope{Target: daosvc.CompactTargetHistory}, SessionID: "s1", Mode: rep.Mode}
	row := InputAuditRow(of, *rep, "原文", "压缩稿")
	if row.Target != daosvc.CompactTargetInput {
		t.Fatalf("input 那一份的审计行 target 变成了 %q：两条路的行分不开了", row.Target)
	}
}

// ---- 判据读数：整份请求口径 ----

// stubBuilder 替掉「压一遍历史」那一步：判据、回滚、记账仍走真实实现，只有「压完剩下什么」是桩。
type stubBuilder struct {
	out []model.ChatMessage
	rpt *buildmessage.Report
}

func (s stubBuilder) BuildContext(buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	return s.out, s.rpt, nil
}

// paramsCfg 用真实配置层造一个 ConfigService（节点覆盖合并后的同一形状）。
func paramsCfg(t *testing.T, budget int, percent float64) config.ConfigService {
	t.Helper()
	patch := jsonx.NewObject().Put("contextTokenBudget", budget).Put("contextCompactTriggerPercent", percent)
	return config.NewMergedConfig(config.NewAiManagementConfig(t.TempDir()), patch)
}

// toolArray 一份工具声明数组（内容刻意够长：截图那 4.8 万字符就是这一维从不进判据的代价）。
func toolArray(desc string) jsonx.Array {
	a := jsonx.NewArray()
	a.Add(jsonx.NewObject().Put("type", "function").Put("function",
		jsonx.NewObject().Put("name", "run").Put("description", desc).Put("parameters", "{}")))
	return a
}

// TestCompactPass_JudgementReadsWholeRequest 判据必须数到 tools 与 system：
// 这条就是截图那一格（真实 76.7K / 判据 47.9K）的显影剂——messages 段一个字节都不变，
// 只把工具声明与系统块挂上去，水位就必须越过阈值。
//
// 变异对照：PassInput 不再带 Tools、或 load 里丢掉某一维 ⇒ 第二条用例从 acted 退回 not_due，本用例变红。
func TestCompactPass_JudgementReadsWholeRequest(t *testing.T) {
	svc := New()
	c := paramsCfg(t, 1000, 0.85) // 阈值 850
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("u", 800))}
	tools := toolArray(strings.Repeat("t", 3200))
	sys := strings.Repeat("s", 400)
	short := []model.ChatMessage{model.UserMessage("摘要后的很短一段")}
	rpt := &buildmessage.Report{Truncated: true, Compacted: 1}

	// 只数 messages（不传 tools/system）：远未达阈值，不动手。
	only := PassInput{State: NewState(c), Cfg: c, Mode: ModeAuto, Messages: &msgs, SessionID: "s-p0-a",
		Build: stubBuilder{out: short, rpt: rpt}}
	repOnly := svc.CompactPass(only)
	if repOnly.WouldAct || repOnly.Blocked != BlockedNotDue {
		t.Fatalf("只数 messages 时不该动手，实际 wouldAct=%v blocked=%s est=%d/%d",
			repOnly.WouldAct, repOnly.Blocked, repOnly.EstBefore, repOnly.Threshold)
	}
	if got := buildmessage.EstimateMessagesTokens(msgs); repOnly.EstBefore != got {
		t.Fatalf("无 tools/system 时读数应等于 messages 段的 %d，实际 %d", got, repOnly.EstBefore)
	}
	// 同一份 messages 只数一次的读数：下面「挂上工具与系统块之后必须更大」用它作对照。
	onlyEst := buildmessage.EstimateMessagesTokens(msgs)

	// 同一份 messages，挂上工具声明与系统块：水位必须越线并动手。
	// 期望值在提交之前算：动手之后 *Messages 会被换成压缩结果，届时再算量的已是另一份历史。
	want := buildmessage.EstimateRequestTokens(buildmessage.RequestLoad{System: sys, Tools: tools, Messages: msgs})
	with := PassInput{State: NewState(c), Cfg: c, Mode: ModeAuto, Messages: &msgs, SessionID: "s-p0-b",
		Tools: tools, SystemPrompt: sys, Build: stubBuilder{out: short, rpt: rpt}}
	rep := svc.CompactPass(with)
	if !rep.WouldAct || !rep.Acted {
		t.Fatalf("整份请求口径下应越线并动手，实际 wouldAct=%v acted=%v blocked=%s est=%d/%d",
			rep.WouldAct, rep.Acted, rep.Blocked, rep.EstBefore, rep.Threshold)
	}
	if rep.EstBefore != want {
		t.Fatalf("压缩前读数应为整份请求的 %d，实际 %d", want, rep.EstBefore)
	}
	if rep.EstBefore <= onlyEst {
		t.Fatalf("读数没数到 tools/system：%d 与只数 messages 的 %d 相同", rep.EstBefore, onlyEst)
	}
}

// TestCompactPass_AfterUsesSameLoadAsBefore 前后两份读数必须是同一个口径（只换 messages 段）：
// 否则「压完有没有变小」会拿两个不同口径的数相比，回滚形同虚设。
func TestCompactPass_AfterUsesSameLoadAsBefore(t *testing.T) {
	svc := New()
	c := paramsCfg(t, 1000, 0.85)
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("u", 8000))} // 2000 > 850
	tools := toolArray(strings.Repeat("t", 1200))
	kept := []model.ChatMessage{model.UserMessage("摘要后的很短一段")}
	in := PassInput{State: NewState(c), Cfg: c, Mode: ModeAuto, Messages: &msgs, SessionID: "s-p0-c",
		Tools: tools, SystemPrompt: "SYS", Build: stubBuilder{out: kept, rpt: &buildmessage.Report{Truncated: true, Compacted: 1}}}
	rep := svc.CompactPass(in)
	if !rep.Acted {
		t.Fatalf("应提交压缩结果，实际 blocked=%s", rep.Blocked)
	}
	want := buildmessage.EstimateRequestTokens(buildmessage.RequestLoad{System: "SYS", Tools: tools, Messages: kept})
	if rep.EstAfter != want {
		t.Fatalf("压缩后读数应含同样的 tools/system 段（%d），实际 %d", want, rep.EstAfter)
	}
}

// TestCompactPass_DetectReportsWholeRequest detect 模式的读数必须与动手时同源，
// 否则「水位面板说该压」与「真跑一遍会不会压」又是两套数（面板与轨迹对不上）。
func TestCompactPass_DetectReportsWholeRequest(t *testing.T) {
	svc := New()
	c := paramsCfg(t, 1000, 0.85)
	msgs := []model.ChatMessage{model.UserMessage(strings.Repeat("u", 800))}
	tools := toolArray(strings.Repeat("t", 3200))
	before := len(msgs)
	det := PassInput{State: NewState(c), Cfg: c, Mode: ModeDetect, Messages: &msgs, SessionID: "s-p0-d",
		Tools: tools, SystemPrompt: strings.Repeat("s", 400)}
	rep := svc.CompactPass(det)
	want := buildmessage.EstimateRequestTokens(buildmessage.RequestLoad{System: det.SystemPrompt, Tools: tools, Messages: msgs})
	if !rep.WouldAct || rep.Acted || rep.EstBefore != want || len(msgs) != before {
		t.Fatalf("detect 应只报整份请求水位且零副作用，实际 wouldAct=%v acted=%v est=%d/%d 条数=%d",
			rep.WouldAct, rep.Acted, rep.EstBefore, want, len(msgs))
	}
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
