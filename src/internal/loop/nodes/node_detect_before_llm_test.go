package nodes

// 本文件钉要求③：节点必须在**调用本轮那次 LLM 之前**完成「要不要压这份输入」的检测，
// 并且把检测结论留在能被事后看见的地方（node_run.response_json 的 compaction 键）。
//
// 为什么这条值得单独钉：检测与动手是两个可以各自接错的口子。model.go 里那三步
// （attach 口径 → injectAtOnce → TakeInject → ModelStep）只要 injectAtOnce 排到 TakeInject 之后，
// 模型就会读到原文，而审计表里仍记着一行「压过了」——所有只断言「函数被调用过」的用例全绿。
// 这里的断言因此全是**次序与产物**：动手前有几条 prompt、模型收到哪一份、事后那一格长什么样。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/compaction"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// runModelWith 用给定 workConfig 跑一次 model 节点，返回会话桩与 compaction 那格读数。
func runModelWith(t *testing.T, workCfg string, script []string, eff compaction.Effective, injectText string) (*compactLS, jsonx.Object) {
	t.Helper()
	ctx, ls := compressCtx(t, workCfg, script, eff)
	ctx.Inject(injectText)
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	resp := jsonx.ParseObject(ctx.NodeRun.ResponseJSON)
	if resp == nil {
		t.Fatalf("node_run.response_json 不是对象：%q", ctx.NodeRun.ResponseJSON)
	}
	return ls, resp
}

// TestModelNodeDetectsBeforeCallingLLM detect 模式：只问不动手，但结论必须在模型调用之前就已经产出。
//
// 三条一起看才成立：
//  1. 桩只被调用一次，且那一次就是本轮真实调用（摘要器一次都没烧 ⇒ 检测不花钱）；
//  2. 模型收到的仍是整份原文（detect 永不改数据）；
//  3. 落库的读数里 wouldAct=true、阈值来自会话回显的那份口径（= 检测确实算了这道题，不是没跑）。
func TestModelNodeDetectsBeforeCallingLLM(t *testing.T) {
	original := longInject()
	ls, resp := runModelWith(t, `{"compressMode":"detect"}`, []string{"收到，开始改造"}, smallBudget(), original)

	if len(ls.prompts) != 1 {
		t.Fatalf("detect 不该烧摘要器调用，模型应只被调用一次，实际 %d：%q", len(ls.prompts), ls.prompts)
	}
	if !strings.Contains(ls.prompts[0], original) {
		t.Fatalf("detect 模式下模型应收到原文，实际：%q", ls.prompts[0])
	}
	in := resp.Obj("compaction").Obj("input")
	if in == nil {
		t.Fatalf("detect 的读数没落进 node_run.response_json：%s", resp.JSON())
	}
	if !in.Bool("wouldAct") {
		t.Fatalf("这份输入明显越过阈值，检测却答「不用压」（假绿：读数根本没算）：%s", in.JSON())
	}
	if in.Bool("acted") {
		t.Fatalf("detect 绝不该 acted=true：%s", in.JSON())
	}
	if in.Int("threshold") != 500 {
		t.Fatalf("阈值应是会话回显口径算出的 1000×0.5=500，got %d", in.Int("threshold"))
	}
	if in.Str("target") != daosvc.CompactTargetInput {
		t.Fatalf("读数与审计行的 target 必须同源（前端按它区分压的是哪份数据）：%s", in.JSON())
	}
	// 阈值那一格的出处必须随读数一起落库：这份读数说的是「整包还没满」，
	// 而不是「这份投递只占水位 1.6%」——没有这一格，事后翻明细的人只能靠猜，而猜错的方向是「不用管」。
	if in.Str("thresholdSource") != "contextBudget" {
		t.Fatalf("thresholdSource 要明写阈值来自整包预算 × 触发比例，got %q", in.Str("thresholdSource"))
	}
	// 检测也要留一行审计：acted=0 + 这份水位就是「看清了但没动手」的现场，与历史那侧同口径。
	if len(ls.audits) != 1 || ls.audits[0].Acted {
		t.Fatalf("detect 应落一条未动手的审计行，实际 %+v", ls.audits)
	}
}

// TestModelNodeCarriesReadingWhenNothingIsCompacted 未越阈值同样要留下读数。
//
// 「为什么没压」的可证形式是 blocked=not_due 与一个真的阈值，而不是那一格空着：
// 空着分不清「没接线」与「接了但判据没通过」，而这两种情况用户在面板上要做的下一步完全不同。
func TestModelNodeCarriesReadingWhenNothingIsCompacted(t *testing.T) {
	original := longInject()
	ls, resp := runModelWith(t, `{"compressMode":"auto"}`, []string{"收到，开始改造"},
		compaction.Effective{ContextTokenBudget: 1000000, ContextCompactTriggerPercent: 0.85}, original)

	if len(ls.prompts) != 1 || !strings.Contains(ls.prompts[0], original) {
		t.Fatalf("未越阈值时模型必须收到原文，prompts=%d", len(ls.prompts))
	}
	in := resp.Obj("compaction").Obj("input")
	if in == nil {
		t.Fatalf("未动手也要有读数那一格：%s", resp.JSON())
	}
	if in.Str("blocked") != compaction.BlockedNotDue {
		t.Fatalf("未动手的原因应记 not_due（空着分不清没接线与判据没过）：%s", in.JSON())
	}
	if in.Bool("acted") || in.Bool("wouldAct") {
		t.Fatalf("未越阈值时两个结论都该是 false：%s", in.JSON())
	}
	if in.Int("estBefore") <= 0 || in.Int("threshold") <= 0 {
		t.Fatalf("水位与阈值都要是真读数：%s", in.JSON())
	}
}

// TestModelNodeOffWritesNoReading off 的语义是「这里压根没接线」（与 detect 的「读了水位没动手」不同）：
// 于是它既不产生读数、也不落审计行。
//
// 这条与上一条成对：两条若写成一条断言，就把「没接」与「接了没压」压成了同一个形状，
// 而 compaction.ModeOff 的全部意义就是它们在面板上是两行不同的话。
func TestModelNodeOffWritesNoReading(t *testing.T) {
	original := longInject()
	ls, resp := runModelWith(t, `{"compressMode":"off"}`, []string{"收到，开始改造"}, smallBudget(), original)

	if len(ls.prompts) != 1 || !strings.Contains(ls.prompts[0], original) {
		t.Fatalf("off 模式必须一个字都不碰投递，prompts=%d", len(ls.prompts))
	}
	if len(ls.audits) != 0 {
		t.Fatalf("off 不该落审计行，实际 %d 条", len(ls.audits))
	}
	if c := resp.Obj("compaction"); c == nil || c.Has("input") {
		t.Fatalf("off 不该产生 input 读数（那是「接线了」的证据）：%s", resp.JSON())
	}
}

// TestModelNodeReadingSurvivesAlongsideModelOutput 压缩读数必须**并进** response_json，不是覆盖它。
//
// 同一格已经住着模型返回的 content / tool_calls / token（model.go 末尾那次赋值）。
// 覆盖的话逐轮明细就再也看不出这一轮模型到底答了什么——为了加一节而弄丢原有数据是本末倒置。
func TestModelNodeReadingSurvivesAlongsideModelOutput(t *testing.T) {
	_, resp := runModelWith(t, `{"compressMode":"detect"}`, []string{"这是模型的正式回复"}, smallBudget(), longInject())
	if got := resp.Str("content"); got != "这是模型的正式回复" {
		t.Fatalf("compaction 那格把模型产出覆盖掉了：content=%q", got)
	}
	if resp.Obj("compaction") == nil {
		t.Fatalf("合并后读数应在：%s", resp.JSON())
	}
}
