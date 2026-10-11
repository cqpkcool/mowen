package nodes

// 分层压缩节点（compress）的判据。分成两半：
//   - 切段/去重/默认值这几手是纯函数，直接量它们的不变量（「一条内容都不丢」是主判据——
//     这个节点的全部风险都在于「为了让段数达标而悄悄丢掉尾巴」）；
//   - Execute 是行为判据：调用数、request_json 归属、两条退回原文的路径各自留下可见读数。

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// distillPara 造一段恰好 n 个字符的条目（head 开头，后面用「字」补齐），用来精确控制切段边界。
func distillPara(head string, n int) string {
	h := []rune(head)
	if len(h) >= n {
		return string(h[:n])
	}
	return head + strings.Repeat("字", n-len(h))
}

// distillText 造 count 段、每段 size 字符、以空行分隔的流程数据。
func distillText(count, size int) string {
	var ps []string
	for i := 1; i <= count; i++ {
		ps = append(ps, distillPara("条目"+string(rune('A'+i-1))+" ", size))
	}
	return strings.Join(ps, "\n\n")
}

// nonSpace 去掉全部空白，用于比较「切完再拼回去」和原文是否等价（分隔符不参与比较）。
func nonSpace(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r != ' ' && r != '\n' && r != '\t' && r != '\r' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// assertNoLoss 钉住「切段只换边界、不丢内容也不改内容顺序」。
func assertNoLoss(t *testing.T, text string, chunks []string) {
	t.Helper()
	if len(chunks) == 0 {
		t.Fatal("一段都没切出来：内容整份消失")
	}
	joined := nonSpace(strings.Join(chunks, ""))
	want := nonSpace(text)
	if joined != want {
		t.Fatalf("切段丢了/乱了内容：拼回去 %d 字，原文 %d 字（首个差异在下标 %d）",
			len([]rune(joined)), len([]rune(want)), firstDiff(joined, want))
	}
}

// assertWithinBudget 钉住「每段都不超过那把尺子」——这是本节点交给模型的唯一输入规模承诺，
// 装箱时少算一个分隔符（段落里的空行、行间的换行）就会越过它，而越过的代价要到真跑时才暴露。
func assertWithinBudget(t *testing.T, budget int, chunks []string) {
	t.Helper()
	for i, ch := range chunks {
		if n := len([]rune(ch)); n > budget {
			t.Fatalf("第 %d 段 %d 字，越过预算 %d 字：装箱没把分隔符算进去", i, n, budget)
		}
	}
}

func firstDiff(a, b string) int {
	ar, br := []rune(a), []rune(b)
	for i := 0; i < len(ar) && i < len(br); i++ {
		if ar[i] != br[i] {
			return i
		}
	}
	return min(len(ar), len(br))
}

func compressReportOf(t *testing.T, ctx *NodeContext) map[string]any {
	t.Helper()
	raw := ctx.NodeRun.ResponseJSON
	if strings.TrimSpace(raw) == "" {
		t.Fatal("response_json 是空的：这次执行没给面板留任何读数")
	}
	got := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("response_json 解不开：%v\n%s", err, raw)
	}
	return got
}

func reportNum(t *testing.T, m map[string]any, key string) int {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("报告里没有 %q 这一项：%+v", key, m)
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("%q 不是数字：%#v", key, v)
	}
	return int(f)
}

func TestCompressCfgFallsBackPerField(t *testing.T) {
	// 空白配置必须拿到那一组「切得动又烧得起」的默认值，而不是 0（0 段预算＝逐字硬切）。
	for name, n := range map[string]*loopdao.LoopNode{
		"nil 节点":       nil,
		"空 workConfig": {ID: "x", Type: loopdao.LoopNodeCompress},
		"全 0":          {WorkConfigJSON: `{"chunkChars":0,"maxChunks":0,"maxChars":0}`},
		"越界值":          {WorkConfigJSON: `{"chunkChars":50,"maxChunks":-3,"maxChars":-1}`},
		"解不开的 JSON":    {WorkConfigJSON: `{"chunkChars":`},
	} {
		c := compressCfg(n)
		if c.ChunkChars != distillDefaultChunkChars || c.MaxChunks != distillDefaultMaxChunks || c.MaxChars != distillDefaultMaxChars {
			t.Errorf("%s：期望回落到默认 %d/%d/%d，实际 %d/%d/%d",
				name, distillDefaultChunkChars, distillDefaultMaxChunks, distillDefaultMaxChars,
				c.ChunkChars, c.MaxChunks, c.MaxChars)
		}
	}

	c := compressCfg(&loopdao.LoopNode{WorkConfigJSON: `{"chunkChars":800,"maxChunks":3,"maxChars":500,"focus":"只留决定与报错"}`})
	if c.ChunkChars != 800 || c.MaxChunks != 3 || c.MaxChars != 500 || c.Focus != "只留决定与报错" {
		t.Fatalf("合法配置被兜底改写了：%+v", c)
	}
	// 逐字段兜底：只有那一项越界，另外两项该原样留着（一起回默认会把用户填的值抹掉）。
	c = compressCfg(&loopdao.LoopNode{WorkConfigJSON: `{"chunkChars":10,"maxChunks":4,"maxChars":700}`})
	if c.ChunkChars != distillDefaultChunkChars || c.MaxChunks != 4 || c.MaxChars != 700 {
		t.Fatalf("期望 3000/4/700，实际 %+v", c)
	}
	// 下限本身是合法值：把它写成「<=」会让面板上能填的最小预算被悄悄换成 3000。
	c = compressCfg(&loopdao.LoopNode{WorkConfigJSON: `{"chunkChars":200,"maxChunks":1,"maxChars":200}`})
	if c.ChunkChars != 200 || c.MaxChunks != 1 || c.MaxChars != 200 {
		t.Fatalf("贴着下限的合法配置被兜底改写：%+v", c)
	}
}

func TestSplitDistillChunksThreeLevelFallback(t *testing.T) {
	// 一级：空行分条目 + 贪心装箱。
	three := distillText(3, 150)
	chunks := splitDistillChunks(three, 200)
	if len(chunks) != 3 {
		t.Fatalf("150 字的三条按预算 200 该切成 3 段（两条装不下），实际 %d 段", len(chunks))
	}
	assertNoLoss(t, three, chunks)
	assertWithinBudget(t, 200, chunks)

	// 分隔符必须计入装箱：261 的预算装两条 130 字的条目，算上中间那个空行就是 262 字。
	// 只按条目字数装箱的写法在这里会切出 2 段（第一段 262 字），上面那道断言当场红。
	tight := splitDistillChunks(distillText(3, 130), 261)
	if len(tight) != 3 {
		t.Fatalf("130 字三条、预算 261（两条加空行是 262）该切 3 段，实际 %d 段", len(tight))
	}
	assertNoLoss(t, distillText(3, 130), tight)
	assertWithinBudget(t, 261, tight)

	packed := splitDistillChunks(distillText(3, 60), 200)
	if len(packed) != 1 {
		t.Fatalf("三条 60 字（含分隔共 184 字）该装进 1 段，实际 %d 段：%q", len(packed), packed)
	}

	// 边界：条目总字数「正好等于」预算时它是一条装得下的条目，必须整条留着，
	// 不该被当成超限条目去逐行切（把 <= 写成 < 只会在这里失效，其余格子照绿）。
	exact := strings.Join([]string{strings.Repeat("甲", 130), strings.Repeat("乙", 130)}, "\n")
	one := splitDistillChunks(exact, 261)
	if len(one) != 1 || one[0] != exact {
		t.Fatalf("261 字的那条按预算 261 该整条交出，实际 %d 段：%q", len(one), one)
	}

	// 二级：单条超预算 → 继续按行切，不是丢掉。
	long := strings.Join([]string{
		"第1行 " + strings.Repeat("甲", 300),
		"第2行 " + strings.Repeat("乙", 300),
		"第3行 " + strings.Repeat("丙", 300),
	}, "\n")
	linewise := splitDistillChunks(long, 320)
	assertNoLoss(t, long, linewise)
	assertWithinBudget(t, 320, linewise)

	// 行内装箱同理：行间那个换行也要算。261 的预算装两行 130 字，算上换行正好 261——
	// 少算那一个字符的写法会把它们并进同一段（段数从 3 掉到 2，字数却仍然「不越界」，
	// 所以只钉「每段 ≤ 预算」抓不到它，必须连段数一起钉）。
	tightLines := splitDistillChunks(strings.Join([]string{
		strings.Repeat("甲", 130), strings.Repeat("乙", 130), strings.Repeat("丙", 130)},
		"\n"), 261)
	if len(tightLines) != 3 {
		t.Fatalf("三行各 130 字、预算 261（两行加换行是 261）该切 3 段，实际 %d 段：%q",
			len(tightLines), tightLines)
	}
	assertWithinBudget(t, 261, tightLines)
	if len(linewise) != 3 {
		t.Fatalf("三条各 303 字、预算 320，逐行装箱该给 3 段，实际 %d 段", len(linewise))
	}
	for i, ch := range linewise {
		if strings.Contains(ch, "\n\n") {
			t.Errorf("第 %d 段里出现了空行：条目边界被当成可以跨越的东西", i)
		}
	}

	// 三级：单行也超预算 → 按字符硬切，末片可以短，一片都不少。
	oneLine := strings.Repeat("哈", 1000)
	hard := splitDistillChunks(oneLine, 300)
	assertNoLoss(t, oneLine, hard)
	assertWithinBudget(t, 300, hard)
	if len(hard) != 4 {
		t.Fatalf("1000 字单行按 300 硬切该是 4 片（300/300/300/100），实际 %d 片", len(hard))
	}
	if got := len([]rune(hard[3])); got != 100 {
		t.Errorf("末片期望 100 字，实际 %d 字", got)
	}

	// 预算下限：传进 1 也按 distillMinChunkChars 切，退化成逐字切是这条管线的失效形态。
	clamped := splitDistillChunks(oneLine, 1)
	assertNoLoss(t, oneLine, clamped)
	assertWithinBudget(t, distillMinChunkChars, clamped)
	for i, ch := range clamped {
		if len([]rune(ch)) < distillMinChunkChars && i != len(clamped)-1 {
			t.Fatalf("第 %d 段只有 %d 字：预算下限没兜住", i, len([]rune(ch)))
		}
	}
}

func TestSplitWithinCapGrowsBudgetInsteadOfDropping(t *testing.T) {
	text := distillText(12, 300)

	// 段数超标 → 放大预算重切，直到达标；每次放大都不许丢内容。
	got := splitWithinCap(text, 300, 4)
	// 放大后的预算同样是每段的上界（放大是为了达标，不是为了塞爆一次调用）。
	assertWithinBudget(t, 1018, got)
	if len(got) > 4 {
		t.Fatalf("12 段各 300 字、上限 4 段，放大预算后该收进 4 段，实际 %d 段", len(got))
	}
	assertNoLoss(t, text, got)

	// 放大到位次数的上界：预算 300→451→678→1018 时 12 段收成 4 段，正好 3 次。
	if len(got) != 4 {
		t.Fatalf("期望恰好 4 段（每次装箱 3 条），实际 %d 段", len(got))
	}

	// 天花板：放大次数用完仍超标时，交出来的还是「完整内容」而不是截断后的前 maxChunks 段。
	// 这一条是本节点最贵的失效形态——静默丢尾巴会让下游读到一份缺了后半程的蒸馏记录。
	huge := distillText(10, 5000)
	bounded := splitWithinCap(huge, 200, 1)
	// 放大次数用完（distillMaxRetries 轮 ×1.5）后那把尺子停在哪，段就不得超哪。
	assertWithinBudget(t, grownBudget(200, distillMaxRetries), bounded)
	if len(bounded) <= 1 {
		t.Fatalf("5 万字的输入按 1 段的上限居然切得出来：那不是切，是丢")
	}
	assertNoLoss(t, huge, bounded)
}

// grownBudget 复算 splitWithinCap 放大 n 次后的段预算（判据不能自己数错自己钉的那把尺子）。
func grownBudget(budget, n int) int {
	for i := 0; i < n; i++ {
		budget = budget*3/2 + 1
	}
	return budget
}

func TestDedupeClaimsKeepsBlockMarksAndOrder(t *testing.T) {
	in := "[第1段/共3段]\n- 决定用 sqlite\n- 报错原因是端口占用\n\n[第2段/共3段]\n- 决定用 sqlite\n" +
		"- 决定用  sqlite \n- 用户要求不碰配置\n[第3段/共3段]\n- 最后改了 engine.go\n-   \n"
	out := dedupeClaims(in)

	for _, want := range []string{"[第1段/共3段]", "[第2段/共3段]", "[第3段/共3段]",
		"- 决定用 sqlite", "- 用户要求不碰配置", "- 最后改了 engine.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("去重后少了 %q：\n%s", want, out)
		}
	}
	if n := strings.Count(out, "- 决定用 sqlite"); n != 1 {
		t.Fatalf("同一件事（含空白差一点的那条）还剩 %d 条，去重没生效：\n%s", n, out)
	}
	// 段序标记是「冲突以靠后段为准」判据的唯一证据，去重不能把它抹掉或打乱。
	if i, j := strings.Index(out, "[第1段"), strings.Index(out, "[第3段"); i < 0 || j < 0 || i > j {
		t.Fatalf("段序标记丢了或乱了：\n%s", out)
	}
	if strings.Contains(out, "\n\n\n") {
		t.Errorf("去重后留出了连续空行（空白行没被收掉）：\n%q", out)
	}
}

// newCompressCtx 造一个「上游交来一份多段长文本」的节点上下文，脚本按顺序喂模型。
func newCompressCtx(workCfg, text string, script []string) *NodeContext {
	ctx, _ := injectCtx(loopdao.LoopNodeCompress, "n-compress", workCfg, script, false)
	ctx.SetLastOutput(text)
	return ctx
}

func TestCompressExecutePassthroughWithoutCalls(t *testing.T) {
	// 空输入：一次调用都不该发，内容通道原样。
	empty := newCompressCtx("", "   ", nil)
	out, finish, err := (&CompressExecutor{}).Execute(empty)
	if err != nil || finish != "passed" {
		t.Fatalf("空输入期望 passed/nil，实际 %q/%v", finish, err)
	}
	if *empty.Calls != 0 || strings.TrimSpace(out) != "" {
		t.Fatalf("空输入却发了 %d 次调用或产出了内容：%q", *empty.Calls, out)
	}
	if *empty.PendingInject != "" {
		t.Fatalf("空输入不该往注入通道投递：%q", *empty.PendingInject)
	}

	// 一段装得下：省掉那「段数 + 1」次调用，但要在报告里写明为什么没压——
	// 只 MarkDone 不留读数，面板上就分不清「装了原文」和「压失败了」。
	single := newCompressCtx(`{"chunkChars":300,"maxChunks":4}`, distillText(2, 80), nil)
	got, finish, err := (&CompressExecutor{}).Execute(single)
	if err != nil || finish != "passed" {
		t.Fatalf("单段输入期望 passed/nil，实际 %q/%v", finish, err)
	}
	if *single.Calls != 0 {
		t.Fatalf("装得下的输入烧了 %d 次调用", *single.Calls)
	}
	if got != single.LastOutputVal() {
		t.Fatal("原文没原样交下去")
	}
	if r := compressReportOf(t, single); r["skipped"] != "fits_in_one_block" {
		t.Fatalf("报告里没写 skipped=fits_in_one_block：%+v", r)
	}
}

func TestCompressExecuteMapReduceShape(t *testing.T) {
	text := distillText(3, 150)
	reduced := "- 决定用 sqlite\n- 报错原因是端口占用"
	ctx := newCompressCtx(`{"chunkChars":200,"maxChunks":4,"maxChars":600,"focus":"只留决定"}`, text,
		[]string{"- 甲段要点", "- 乙段要点", "- 丙段要点", reduced})

	out, finish, err := (&CompressExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("期望 passed/nil，实际 %q/%v", finish, err)
	}

	stub := ctx.LS.(*scriptSession)
	// 代价口径 =「段数 + 1」：三次抽要点 + 一次归并，一次都不能多、也不能少。
	if len(stub.prompts) != 4 || *ctx.Calls != 4 {
		t.Fatalf("3 段输入期望 4 次调用，实际 %d 次（Calls=%d）", len(stub.prompts), *ctx.Calls)
	}
	// map：每段只把自己那一段交给模型，并带上段序（归并的「靠后者赢」读的就是这个标记）。
	for i := 0; i < 3; i++ {
		p := stub.prompts[i]
		if !strings.Contains(p, "第 "+strconv.Itoa(i+1)+"/3 段") {
			t.Errorf("第 %d 次调用的提示词没有本节点写的段序标记：%s", i+1, headLine(p))
		}
		if !strings.Contains(p, "只留决定") {
			t.Errorf("第 %d 次调用没带上蒸馏口径 focus：填了旋钮却不生效", i+1)
		}
		if !strings.Contains(p, paraOf(text, i)) {
			t.Errorf("第 %d 次调用没收到那一段的正文", i+1)
		}
	}
	// reduce：只吃要点，不吃原文——分层压缩的全部意义在于归并那一次的输入规模可控。
	last := stub.prompts[3]
	for _, marked := range []string{"[第1段/共3段]", "[第2段/共3段]", "[第3段/共3段]"} {
		if !strings.Contains(last, marked) {
			t.Errorf("归并提示词里少了段序标记 %q：靠后者赢的判据没证据了", marked)
		}
	}
	for _, want := range []string{"- 甲段要点", "- 乙段要点", "- 丙段要点"} {
		if !strings.Contains(last, want) {
			t.Errorf("归并提示词里少了要点 %q", want)
		}
	}
	if strings.Contains(last, "条目A") || strings.Contains(last, "字字字") {
		t.Errorf("归并那一次直接读了原文（那份超限的长文本又进了一次窗口）：%s", headLine(last))
	}
	if !strings.Contains(last, "600 字") {
		t.Errorf("归并提示词没带上 maxChars 那道目标长度")
	}

	// 产出替换内容通道 + 投递给下一次模型生成。
	if ctx.LastOutputVal() != reduced || out != reduced {
		t.Fatalf("下游读到的是原文或别的：%q", ctx.LastOutputVal())
	}
	if *ctx.PendingInject != reduced {
		t.Fatalf("注入通道没收到蒸馏记录：%q", *ctx.PendingInject)
	}
	if ctx.NodeRun.Output != reduced {
		t.Fatal("node_run.output 没落蒸馏记录")
	}

	r := compressReportOf(t, ctx)
	if reportNum(t, r, "blocks") != 3 || reportNum(t, r, "degraded") != 0 {
		t.Fatalf("期望 blocks=3 degraded=0，实际 %+v", r)
	}
	if reportNum(t, r, "fromChars") != len([]rune(text)) {
		t.Fatalf("fromChars 量的不是上游那份：%+v", r)
	}
	if reportNum(t, r, "toChars") != len([]rune(reduced)) {
		t.Fatalf("toChars 量的不是交下去那份：%+v", r)
	}
	if reportNum(t, r, "chunkChars") != 200 || reportNum(t, r, "maxChunks") != 4 || reportNum(t, r, "maxChars") != 600 {
		t.Fatalf("报告没回显生效的三个预算（面板要按它判断配没配上）：%+v", r)
	}
	if _, ok := r["blocked"]; ok {
		t.Fatalf("压成功却还写着 blocked：%+v", r)
	}
	if r["skipped"] != nil {
		t.Fatalf("压成功却还写着 skipped：%+v", r)
	}
}

func TestCompressExecuteDegradedChunkCarriesOriginalHead(t *testing.T) {
	text := distillText(3, 150)
	ctx := newCompressCtx(`{"chunkChars":200,"maxChunks":4}`, text,
		[]string{"- 甲段要点", "", "- 丙段要点", "- 归并结果"})

	out, finish, err := (&CompressExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("一段抽不动期望仍 passed，实际 %q/%v", finish, err)
	}
	if *ctx.Calls != 4 {
		t.Fatalf("期望仍是 4 次调用，实际 %d", *ctx.Calls)
	}
	stub := ctx.LS.(*scriptSession)
	// 失败那段的开头要带进归并：少一条要点比整轮判死好，但不能什么都不带。
	fallback := clip(strings.TrimSpace(splitDistillChunks(text, 200)[1]), distillFallbackChars)
	body := strings.TrimSuffix(fallback, "…")
	if !strings.Contains(stub.prompts[3], body) {
		t.Fatalf("归并提示词里没有失败段的原文开头：%s", headLine(stub.prompts[3]))
	}
	if r := compressReportOf(t, ctx); reportNum(t, r, "degraded") != 1 {
		t.Fatalf("失败段数没如实登记：%+v", r)
	}
	if out != "- 归并结果" {
		t.Fatalf("降级路径把产出弄丢了：%q", out)
	}
}

func TestCompressExecuteBothFallbacksKeepOriginal(t *testing.T) {
	text := distillText(3, 150)

	// 归并失败：整条链退回原文，报告写明原因，不判死这一轮。
	failed := newCompressCtx(`{"chunkChars":200,"maxChunks":4}`, text, []string{"- 甲", "- 乙"})
	out, finish, err := (&CompressExecutor{}).Execute(failed)
	if err != nil || finish != "passed" {
		t.Fatalf("归并失败期望 passed/nil，实际 %q/%v", finish, err)
	}
	if out != text || failed.LastOutputVal() != text || *failed.PendingInject != "" {
		t.Fatal("归并失败却没把原文原样交下去/还动了注入通道")
	}
	if r := compressReportOf(t, failed); r["blocked"] != "reduce_failed" {
		t.Fatalf("期望 blocked=reduce_failed，实际 %+v", r)
	}

	// 压完变大：定义性底线，不提交（与阶梯那侧同一口径）。
	bigger := strings.Repeat("归并结果比原文还长", len([]rune(text))/9+1)
	long := newCompressCtx(`{"chunkChars":200,"maxChunks":4}`, text,
		[]string{"- 甲", "- 乙", "- 丙", bigger})
	out, finish, err = (&CompressExecutor{}).Execute(long)
	if err != nil || finish != "passed" {
		t.Fatalf("压完变大期望 passed/nil，实际 %q/%v", finish, err)
	}
	if out != text || long.LastOutputVal() != text || *long.PendingInject != "" {
		t.Fatalf("压完变大自然提交了那份更长的：%d 字 vs 原文 %d 字",
			len([]rune(out)), len([]rune(text)))
	}
	if r := compressReportOf(t, long); r["blocked"] != "not_shorter" {
		t.Fatalf("期望 blocked=not_shorter，实际 %+v", r)
	}
	// 那「段数 + 1」次调用是真花了钱的，退回原文不该把账抹掉。
	if *long.Calls != 4 {
		t.Fatalf("退回原文后调用数被抹成 %d 了", *long.Calls)
	}

	// 一样长：也是「没压」。「>=」写成「>」只会放过这一格，而那份等长的产出对下游毫无收益，
	// 还顺手把原文从内容通道里换掉了——这条正是那半个判据的归属证明。
	same := newCompressCtx(`{"chunkChars":200,"maxChunks":4}`, text,
		[]string{"- 甲", "- 乙", "- 丙", distillPara("等长改写 ", len([]rune(text)))})
	out, finish, err = (&CompressExecutor{}).Execute(same)
	if err != nil || finish != "passed" {
		t.Fatalf("等长产出期望 passed/nil，实际 %q/%v", finish, err)
	}
	if len([]rune(out)) != len([]rune(text)) {
		t.Fatalf("夹具本身不等长（%d vs %d），这一格就没在判它该判的东西", len([]rune(out)), len([]rune(text)))
	}
	if out != text || same.LastOutputVal() != text {
		t.Fatal("等长的「压完」被提交了，原文反而不再往下传")
	}
	if r := compressReportOf(t, same); r["blocked"] != "not_shorter" {
		t.Fatalf("等长应判 not_shorter，实际 %+v", r)
	}
}

// compressReqSession 在脚本桩之上暴露 LastRequest，用来钉「哪一次调用占 request_json」。
type compressReqSession struct {
	scriptSession
}

func (s *compressReqSession) LastRequest() *model.ChatRequest {
	last := ""
	if len(s.prompts) > 0 {
		last = s.prompts[len(s.prompts)-1]
	}
	return &model.ChatRequest{Model: "test", Messages: []model.ChatMessage{{Role: "user", Content: last}}}
}

// TestCompressExecuteReduceOwnsRequestJSON 一份 node_run 只有一份 request_json，它必须回答
// 「本节点真正提交给下游的那一次吃了什么」= 归并那次，而不是第一次抽要点。
//
// 这条链上最容易静默失效：把 claimsPrompt 那次的 recordRequest 改成 true，画布面板上看到的就是
// 「第 1/3 段」那份中间产物，排查时按它复现不出本节点的产出。
func TestCompressExecuteReduceOwnsRequestJSON(t *testing.T) {
	text := distillText(3, 150)
	ctx, _ := injectCtx(loopdao.LoopNodeCompress, "n-compress", `{"chunkChars":200,"maxChunks":4}`, nil, false)
	stub := &compressReqSession{scriptSession: scriptSession{
		given: []string{"- 甲", "- 乙", "- 丙", "- 归并后的蒸馏记录"}}}
	ctx.LS = stub
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return stub, nil
	}
	ctx.SetLastOutput(text)

	if _, finish, err := (&CompressExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("期望 passed/nil，实际 %q/%v", finish, err)
	}
	req := ctx.NodeRun.RequestJSON
	if strings.TrimSpace(req) == "" {
		t.Fatal("request_json 没落库：面板上「本节点提交了什么」那一格恒空")
	}
	if !strings.Contains(req, "把它们归并成一份统一的蒸馏记录") {
		t.Fatalf("request_json 里不是归并那一次的提交：%s", headLine(req))
	}
	for _, claimsOnly := range []string{"只从这一段里抽取", "第 1/3 段"} {
		if strings.Contains(req, claimsOnly) {
			t.Fatalf("request_json 被抽要点那一次占了（%q）：面板会拿中间产物当本节点的提交", claimsOnly)
		}
	}

	// 归并那一次叫错了：面板上「本节点提交了什么」仍必须是归并那一份，而不是某一段的抽要点。
	// 注：这一格抓不到「把 claims 的 recordRequest 改成 true」——中间写入总会被最后一次归并覆盖，
	// 终态无差别（台账 distillmut 的 E08 因此记为等价变异，不是判据无牙）。
	failing, fs := newCompressFailCtx(`{"chunkChars":200,"maxChunks":4}`, text, 4)
	if _, finish, err := (&CompressExecutor{}).Execute(failing); err != nil || finish != "error" {
		t.Fatalf("第 4 次调用报错时期望 error，实际 %q/%v（桩没生效：跑了 %d 次）", finish, err, len(fs.prompts))
	}
	if req := failing.NodeRun.RequestJSON; !strings.Contains(req, "逐段抽出的要点") ||
		strings.Contains(req, "只从这一段里抽取") {
		t.Fatalf("报错那一格的 request_json 不是归并那一次的提交：%s", headLine(req))
	}
}

// compressFailSession 在第 at 次（1 起）ModelStep 直接报错，其余走脚本桩。
type compressFailSession struct {
	compressReqSession
	at int
}

func (s *compressFailSession) ModelStep(userText string) (*model.ChatResponse, error) {
	if len(s.prompts)+1 == s.at {
		s.prompts = append(s.prompts, userText)
		return nil, errors.New("上游模型 500")
	}
	return s.compressReqSession.ModelStep(userText)
}

func newCompressFailCtx(workCfg, text string, at int) (*NodeContext, *compressFailSession) {
	ctx, _ := injectCtx(loopdao.LoopNodeCompress, "n-compress", workCfg, nil, false)
	stub := &compressFailSession{
		compressReqSession: compressReqSession{scriptSession: scriptSession{
			given: []string{"- 甲段要点", "- 乙段要点"}}},
		at: at}
	ctx.LS = stub
	ctx.NewEvalSession = func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
		return stub, nil
	}
	ctx.SetLastOutput(text)
	return ctx, stub
}

func TestCompressExecuteMarksErrorWithoutSessionFactory(t *testing.T) {
	ctx := newCompressCtx(`{"chunkChars":200,"maxChunks":4}`, distillText(3, 150), nil)
	ctx.NewEvalSession = nil

	out, finish, err := (&CompressExecutor{}).Execute(ctx)
	if err != nil || finish != "error" {
		t.Fatalf("没有会话工厂时期望 error/nil（不是 panic，也不是 passed），实际 %q/%v", finish, err)
	}
	if out != "" || ctx.NodeRun.Status != loopdao.LoopStatusError || ctx.NodeRun.ErrorMsg == "" {
		t.Fatalf("错误状态没落全：status=%q msg=%q", ctx.NodeRun.Status, ctx.NodeRun.ErrorMsg)
	}
	// 判死这一轮时内容通道必须还是上游原文——下游拿到的不该是被清空的那份长文本。
	if ctx.LastOutputVal() != distillText(3, 150) {
		t.Fatalf("错误路径动了内容通道：%q", ctx.LastOutputVal())
	}
	if *ctx.Calls != 0 {
		t.Fatalf("会话起不来却记了 %d 次模型调用", *ctx.Calls)
	}
}

// TestCompressExecutorRegistered 新节点必须真的接进工厂：调色板能拖出来、工厂取不到执行器，
// 画布上就是一条「保存成功、运行时报未知节点类型」的死节点。
// 同一条也钉住退役的 compact 没有被复活（#177 删的是它，新的这枚叫 compress）。
func TestCompressExecutorRegistered(t *testing.T) {
	f := NewFactory()
	ex, err := f.Get(loopdao.LoopNodeCompress)
	if err != nil {
		t.Fatalf("工厂里没有 compress：%v", err)
	}
	if _, ok := ex.(*CompressExecutor); !ok {
		t.Fatalf("compress 注册的不是 CompressExecutor：%T", ex)
	}
	if got := ex.Type(); got != loopdao.LoopNodeCompress {
		t.Fatalf("Type() 返回 %q，与注册键不一致（工厂按 Type() 建表，不一致就是取不到）", got)
	}
	if _, err := f.Get("compact"); err == nil {
		t.Fatal("退役类型 compact 又能被执行了")
	}
}

func headLine(s string) string {
	i := strings.IndexByte(s, '\n')
	if i < 0 {
		i = min(60, len(s))
	}
	return s[:i]
}

func paraOf(text string, i int) string {
	parts := splitParagraphs(text)
	if i >= len(parts) {
		return ""
	}
	return parts[i]
}
