package nodes

import (
	"encoding/json"
	"strconv"
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// CompressExecutor 分层压缩节点：把上游那份「长到一次调用压不动」的流程数据，先按条目边界切段、
// 逐段抽出要点，再归并成一份蒸馏记录交给下游。
//
// 算法参照 agent/Memory/hindsight 的分层蒸馏管线，取其三条承重形状（不是复刻它的记忆库）：
//   - 预算按字符不按 token，越过预算的那一条**继续按条目边界切**而不是丢掉，只有切不动的单条才硬截
//     （hindsight-api-slim/hindsight_api/engine/reflect/prompts.py:652、:691、:628 与 config.py:1606）；
//   - 抽要点时的取舍口径：只留「半年后回忆仍有价值」的，同类陈述合并成一条，寒暄/过程/重复不收
//     （engine/retain/fact_extraction.py:1113-1132、:1163）；
//   - 归并时同一件事合并、互相冲突以靠后的为准，外加逐字去重护栏
//     （engine/reflect/prompts.py:899、:934 与 engine/consolidation/consolidator.py:137）。
//
// 与「观察摘要」节点的分工（两者都会替换内容通道，区别在输入规模）：summarize 用一次调用压一份产出，
// 输入本身长过那一次调用的窗口时它压不动——本节点专为那种输入设：每段各自进一次调用（段序就是我方
// 的 provenance，不靠模型自己标时间），最后只归并一次。
type CompressExecutor struct{}

// Type 节点类型。
func (e *CompressExecutor) Type() string { return loopdao.LoopNodeCompress }

// compressWorkConfig 分层压缩节点的 workConfig。
type compressWorkConfig struct {
	// ChunkChars 每段的字符预算（切段的尺子，也是「一份装得下就不用分层」的那道判据）。
	ChunkChars int `json:"chunkChars"`
	// MaxChunks 段数上限：超出时放大预算重切，不丢尾巴（每一次抽取都是一次模型调用）。
	MaxChunks int `json:"maxChunks"`
	// MaxChars 归并后那份蒸馏记录的目标长度上限（字符）。
	MaxChars int `json:"maxChars"`
	// Focus 蒸馏口径（只保留与什么有关的要点），可空。
	Focus string `json:"focus"`
}

const (
	// distillDefaultChunkChars 每段预算默认值，取 hindsight 的分块预算（config.py:1606 = 3000 字符）。
	distillDefaultChunkChars = 3000
	// distillDefaultMaxChunks 段数上限默认值：本节点的代价是「段数 + 1」次调用，须有个天花板。
	distillDefaultMaxChunks = 8
	// distillDefaultMaxChars 归并后目标长度默认值。
	distillDefaultMaxChars = 1200
	// distillMinChunkChars 预算下限：再小就退化成逐字切，抽出来的要点读不出上下文。
	distillMinChunkChars = 200
	// distillClaimsChars 单段要点条的目标长度（提示词里的约束，不是硬截）。
	distillClaimsChars = 600
	// distillFallbackChars 某段抽取失败时带进归并的原文开头长度。
	distillFallbackChars = 400
	// distillMaxRetries 放大预算重切的次数上限：每次 ×1.5，8 次够覆盖 25 倍规模，再多就是切法失效。
	distillMaxRetries = 8
)

func compressCfg(n *loopdao.LoopNode) compressWorkConfig {
	c := compressWorkConfig{
		ChunkChars: distillDefaultChunkChars,
		MaxChunks:  distillDefaultMaxChunks,
		MaxChars:   distillDefaultMaxChars,
	}
	if n == nil || strings.TrimSpace(n.WorkConfigJSON) == "" {
		return c
	}
	_ = json.Unmarshal([]byte(n.WorkConfigJSON), &c)
	// 逐个兜默认值：面板上「留空 = 不发键」与「填了 0」在 JSON 里分不出来，而 0 段预算等于逐字硬切。
	if c.ChunkChars < distillMinChunkChars {
		c.ChunkChars = distillDefaultChunkChars
	}
	if c.MaxChunks <= 0 {
		c.MaxChunks = distillDefaultMaxChunks
	}
	if c.MaxChars <= 0 {
		c.MaxChars = distillDefaultMaxChars
	}
	return c
}

func (e *CompressExecutor) Execute(ctx *NodeContext) (string, string, error) {
	last := ctx.LastOutputVal()
	cfg := compressCfg(ctx.Node)
	if strings.TrimSpace(last) == "" {
		ctx.MarkDone(last)
		return last, "passed", nil
	}

	chunks := splitWithinCap(last, cfg.ChunkChars, cfg.MaxChunks)
	report := map[string]any{
		"chunkChars": cfg.ChunkChars, "maxChunks": cfg.MaxChunks, "maxChars": cfg.MaxChars,
		"fromChars": len([]rune(last)), "blocks": len(chunks),
	}

	// done 统一收尾：把「交下去什么」和「为什么是这个结果」一起落进 node_run。
	// 面板的节点执行明细读的是这份报告——只 MarkDone 不留读数，「为什么没压」就永久看不见。
	done := func(text string) (string, string, error) {
		if ctx.NodeRun != nil {
			report["toChars"] = len([]rune(text))
			b, _ := json.Marshal(report)
			ctx.NodeRun.ResponseJSON = string(b)
		}
		ctx.MarkDone(text)
		return text, "passed", nil
	}

	if len(chunks) <= 1 {
		// 一次就装得下的输入不需要分层：省掉那「段数 + 1」次调用，原文原样交给下游。
		report["skipped"] = "fits_in_one_block"
		return done(last)
	}

	ls, err := newNodeEvalSession(ctx, "cmp-"+ctx.Run.ID+"-"+ctx.Node.ID)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	defer ls.Close()

	// map：逐段抽要点。段序由我方标在每一条前面——「冲突以靠后的为准」这条判据必须建立在
	// 模型改不动的事实上，否则归并时谁赢取决于模型自己怎么抄那个序号。
	var (
		blocks   []string
		degraded int
	)
	for i, ch := range chunks {
		fallback := clip(ch, distillFallbackChars)
		out, fromModel, err := promptOnce(ctx, ls, "compress-claims",
			claimsPrompt(i+1, len(chunks), ch, cfg), fallback, false)
		if err != nil || !fromModel {
			// 抽不动就带这段的开头进归并：少一条要点比整轮判死好，且失败段数如实登记在报告里。
			degraded++
		}
		blocks = append(blocks, renderClaimsBlock(i+1, len(chunks), out))
	}
	claims := dedupeClaims(strings.Join(blocks, "\n"))

	// reduce：一次归并成一份。这一次是本节点真正产出交付物的调用，占 node_run.request_json。
	out, fromModel, err := promptOnce(ctx, ls, "compress-reduce",
		reducePrompt(claims, cfg), "", true)
	report["degraded"] = degraded
	report["claimChars"] = len([]rune(claims))
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if !fromModel || strings.TrimSpace(out) == "" {
		// 归并失败 → 整条链退回原文（同 summarize 的「不把整轮判死」口径），报告里写清为什么没压。
		report["blocked"] = "reduce_failed"
		return done(last)
	}
	if len([]rune(out)) >= len([]rune(last)) {
		// 定义性底线：压完变大就不提交（本仓库压缩通路的既有不变量，与阶梯那侧同一口径）。
		report["blocked"] = "not_shorter"
		return done(last)
	}

	// 分层压缩的本职就是替换内容通道：下游模型读的是这份蒸馏记录，原文不再往下传。
	ctx.SetLastOutput(out)
	ctx.Inject(out)
	report["raw"] = clip(out, 4000)
	return done(out)
}

// splitWithinCap 段数超过上限时放大预算重切，绝不丢尾巴。
//
// hindsight 那侧遇到失败批次用的是反向动作——把批次对半切小再重试
// （engine/consolidation/consolidator.py:3295 的 adaptive bisection），动机同一个：
// 宁可改切法，也不少喂一段内容。这里只能往大调，因为本节点的段预算同时是「一次调用的输入规模」，
// 调小只会把段数推得更多、把调用数一起推上去。
func splitWithinCap(text string, budget, maxChunks int) []string {
	chunks := splitDistillChunks(text, budget)
	// 装箱是贪心的：每段在「下一个条目放不下」时才收口，所以段数可以略高于 ceil(总量/预算)。
	// 于是重试判据只看真实段数，不拿那个理论下界当证据。
	for i := 0; len(chunks) > maxChunks && i < distillMaxRetries && budget < len([]rune(text)); i++ {
		budget = budget*3/2 + 1
		chunks = splitDistillChunks(text, budget)
	}
	return chunks
}

// splitDistillChunks 按条目边界把文本切成不超过 budget 的若干段。
//
// 三级退让，越往下越粗：空行分段 → 段内逐行装箱 → 单行按字符硬切。
// 抄的是 hindsight 的切法：越预算的那一条继续按边界切（prompts.py:691），
// 只有切不动的单条才按长度截（:628），装箱按原序贪心（:666）。
func splitDistillChunks(text string, budget int) []string {
	if budget < distillMinChunkChars {
		budget = distillMinChunkChars
	}
	var (
		out    []string
		cur    []string
		curLen int
	)
	flush := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, strings.Join(cur, "\n\n"))
		cur, curLen = nil, 0
	}
	for _, p := range splitParagraphs(text) {
		n := len([]rune(p))
		if n <= budget {
			if curLen > 0 && curLen+n > budget {
				flush()
			}
			cur = append(cur, p)
			curLen += n + 2 // 连分隔的空行一起算，装箱才不会超预算
			continue
		}
		flush()
		out = append(out, splitLinewise(p, budget)...)
	}
	flush()
	if len(out) == 0 {
		return []string{text}
	}
	return out
}

// splitParagraphs 按空行切条目，保持原序、丢掉空条目。
func splitParagraphs(text string) []string {
	var out []string
	for _, p := range strings.Split(text, "\n\n") {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// splitLinewise 一个超长条目内部的二级退让：先逐行装箱，单行仍超预算才按字符硬切。
func splitLinewise(p string, budget int) []string {
	var (
		out    []string
		cur    []string
		curLen int
	)
	flush := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, strings.Join(cur, "\n"))
		cur, curLen = nil, 0
	}
	for _, line := range strings.Split(p, "\n") {
		n := len([]rune(line))
		if n > budget {
			flush()
			for _, piece := range cutRunes(line, budget) {
				out = append(out, piece)
			}
			continue
		}
		if curLen > 0 && curLen+n+1 > budget {
			flush()
		}
		cur = append(cur, line)
		curLen += n + 1
	}
	flush()
	if len(out) == 0 {
		return []string{p}
	}
	return out
}

// cutRunes 按字符数硬切成若干片（末片可以短）。
func cutRunes(s string, n int) []string {
	rs := []rune(s)
	var out []string
	for len(rs) > 0 {
		take := n
		if take > len(rs) {
			take = len(rs)
		}
		out = append(out, string(rs[:take]))
		rs = rs[take:]
	}
	return out
}

// claimsPrompt 单段抽要点的提示词。取舍口径照搬 hindsight 的事实抽取规则
// （fact_extraction.py:1113-1132 的「留/删/合并」三档，与 :1163 那句「半年后还用得上吗」）。
func claimsPrompt(idx, total int, text string, cfg compressWorkConfig) string {
	var sb strings.Builder
	sb.WriteString("下面是一份长流程数据里的第 " + strconv.Itoa(idx) + "/" + strconv.Itoa(total) + " 段。")
	sb.WriteString("只从这一段里抽取「半年后回忆它仍有价值」的事实要点。\n")
	sb.WriteString("留：决定与结论、数字、文件路径、报错原因、用户明确表达过的偏好与约束。\n")
	sb.WriteString("删：寒暄、纯过程性叙述、与本段无关的套话、以及同一件事的第二第三种说法。\n")
	sb.WriteString("同一件事的多条陈述合并成一条要点，不要逐句罗列。\n")
	sb.WriteString("每行一条、以「- 」开头，原文里的数字与路径写法原样保留，" +
		"总长度不超过 " + strconv.Itoa(distillClaimsChars) + " 字。只输出要点本身。\n\n")
	if f := strings.TrimSpace(cfg.Focus); f != "" {
		sb.WriteString("蒸馏口径：" + f + "\n\n")
	}
	sb.WriteString(text)
	return sb.String()
}

// renderClaimsBlock 把某段抽出的要点标上段序。归并时的「冲突以靠后段为准」判据读的就是这个标记，
// 所以标记由我方拼，不要求模型在要点里自己写时间戳。
func renderClaimsBlock(idx, total int, claims string) string {
	return "[第" + strconv.Itoa(idx) + "段/共" + strconv.Itoa(total) + "段]\n" + strings.TrimSpace(claims)
}

// dedupeClaims 丢掉完全重复的要点行（空白归一后逐字相等，段序标记不参与比较）。
// 对应 hindsight 的那道 create 去重护栏（consolidator.py:137）：语义去重它交给模型再判一次，
// 本节点只在归并前把一字不差的重复收掉，省一次调用也避免归并把同一件事又数一遍。
func dedupeClaims(claims string) string {
	seen := map[string]bool{}
	var (
		out []string
		cur []string
	)
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.Join(cur, "\n"))
			cur = nil
		}
	}
	for _, line := range strings.Split(claims, "\n") {
		if strings.HasPrefix(line, "[第") {
			flush()
			out = append(out, line)
			continue
		}
		key := strings.Join(strings.Fields(line), " ")
		if key == "" {
			continue
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		cur = append(cur, strings.TrimRight(line, " \t"))
	}
	flush()
	return strings.Join(out, "\n")
}

// reducePrompt 归并提示词：重写成一份而不是续写，冲突以段序靠后的为准
// （prompts.py:899 的 reduce 形状与 :934 的 latest-mentioned_at-wins）。
func reducePrompt(claims string, cfg compressWorkConfig) string {
	var sb strings.Builder
	sb.WriteString("下面是一份长流程数据**逐段抽出的要点**，每小节前有 [第i段/共N段] 标记。\n")
	sb.WriteString("把它们归并成一份统一的蒸馏记录——是重写成一份，不是续写，也不是按段罗列。\n")
	sb.WriteString("规则：\n")
	sb.WriteString("1. 同一件事的多个说法合并成一条；\n")
	sb.WriteString("2. 互相冲突时，以段序更靠后的那条为准（靠后的段落更新），被淘汰的那条不要再出现；\n")
	sb.WriteString("3. 已被后文推翻的前文结论直接删掉；\n")
	sb.WriteString("4. 保留全部事实、数字、文件路径、决定与失败原因，去掉寒暄与过程性描述。\n")
	sb.WriteString("长度不超过 " + strconv.Itoa(cfg.MaxChars) + " 字。")
	sb.WriteString("每行一条要点、以「- 」开头，不要输出段序标记，不要任何前后缀说明。\n\n")
	if f := strings.TrimSpace(cfg.Focus); f != "" {
		sb.WriteString("蒸馏口径：" + f + "\n\n")
	}
	sb.WriteString(claims)
	return sb.String()
}
