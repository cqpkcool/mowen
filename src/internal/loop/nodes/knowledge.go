package nodes

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/kb"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// KnowledgeExecutor 知识库检索节点（第 14 类）。
//
// 一次执行做两件事：拿「用户原话」或「上游产出」去向量库召回，把命中片段带编号注入下一次模型生成。
// 它自己一次 LLM 都不调，于是与 tools/repl/branch 同族——不进「七类调 LLM」名单，也不进压缩入口名单。
//
// 三条口径值得写在最前面，它们都是「错了会静默失效」的那种：
//  1. 注入走 Inject() 而不是只写 LastOutput：model 节点从不把 lastOutput 拼进上下文
//     （见 NodeContext.PendingInject 那段说明）。检索块只落 LastOutput 的话，下游模型根本收不到，
//     而画布上每一步看起来都正常——这是 plan/summarize 那批节点历史上踩过的同一个坑。
//  2. 召回为空不是错误：那是 A3 的正常结果（资料库里确实没有），节点照常 passed。
//     但「引擎/向量库不可用」绝不能退化成空召回，必须报死——否则用户以为资料不足，其实是没装 Qdrant。
//  3. 慢要看得见：首次执行会整库入库（174MB 模型 + 几百篇文档，可能几十秒），
//     节点输出里必须写明「N 篇 / M 块 / 用时 X 秒」，不能静默。
type KnowledgeExecutor struct{}

func (e *KnowledgeExecutor) Type() string { return loopdao.LoopNodeKnowledge }

func (e *KnowledgeExecutor) Execute(ctx *NodeContext) (string, string, error) {
	cfg := knowledgeCfgOf(ctx.Node)
	trace := jsonx.NewObject()
	callCtx, stop := knowledgeCallCtx(ctx)
	defer stop()
	// fail 是三条致命路径的唯一出口：它们都必须同时留下「为什么」在三处——
	// node_run.error_msg（路由与人眼）、response_json.knowledge.fatal（节点执行明细）、
	// 以及返回的 finish="error"（引擎据此把本轮判失败）。少一处就是「报错了但看不见原因」。
	fail := func(reason string) (string, string, error) {
		trace.Put("fatal", reason)
		recordKnowledge(ctx, trace)
		ctx.MarkError(reason)
		return "", "error", nil
	}

	svc := kb.Shared()
	cfg, reason, ok := knowledgeGate(svc, ctx, cfg)
	if !ok {
		return fail(reason)
	}
	// 换地址排在 gate **之后**：那一头判的是「服务有没有装配」，At 在 nil 接收者上返回 nil，
	// 于是顺序反了就会把「没装配」这一态从报死降级成后面某处 nil  panic。
	// 留空时 At 返回的就是 svc 本身（不派生第二份句柄），见 kb.Service.At 那段。
	svc = svc.At(cfg.ServerURL)
	workerID := knowledgeWorkerID(ctx)
	kbID := kb.BaseID(workerID, cfg.Name)
	trace.Put("kbId", kbID).Put("kbName", cfg.Name).Put("rootPath", cfg.RootPath)
	// 生效地址（不是用户填的原文）：留空时这里就是全机那一条，输出因此能回答
	// 「这一轮到底打了哪台服务器」，而不是「你填了什么」。
	trace.Put("serverUrl", svc.BaseURL())
	trace.Put("serverUrlFromNode", cfg.ServerURL != "")

	base, ing, err := knowledgeEnsureIndexed(callCtx, svc, workerID, cfg, kbID)
	if err != nil {
		return fail("知识库入库失败：" + err.Error())
	}
	if base == nil {
		// 入库没报错却读不回账面：后面的检索没有 kb_id 可用。
		return fail("知识库台账里读不到「" + cfg.Name + "」这一条（id=" + kbID + "）")
	}
	trace.Put("docCount", base.DocCount).Put("chunkCount", base.ChunkCount)
	if ing != nil {
		ingest := jsonx.NewObject().
			Put("scanned", ing.Scanned).Put("added", ing.Added).Put("updated", ing.Updated).
			Put("unchanged", ing.Unchanged).Put("skipped", ing.Skipped).Put("failed", ing.Failed).
			Put("pruned", ing.Pruned).Put("chunks", ing.Chunks).Put("durationMs", ing.DurationMs)
		// 只在真换过机时写这一格：一份没有换过机的执行明细里出现空字符串，读的人以为
		// 「有个地址是空的」，而它想说的就是「没这回事」。
		if ing.FromServerURL != "" {
			ingest.Put("fromServerUrl", ing.FromServerURL)
		}
		trace.Put("ingest", ingest)
	}

	query := knowledgeQuery(ctx, cfg)
	trace.Put("queryFrom", cfg.QueryFrom).Put("topK", cfg.TopK).Put("minScore", cfg.MinScore)
	hits, err := svc.Search(callCtx, kbID, query, cfg.TopK, cfg.MinScore)
	if err != nil {
		return fail("知识库检索失败：" + err.Error())
	}
	trace.Put("hits", len(hits))

	block, included, omitted := knowledgeBlock(hits, cfg.MaxContextChars)
	out := knowledgeHeadline(cfg, base, ing, svc.BaseURL(), query, len(hits), included, omitted)
	// 零召回也要往模型那边递一句话，且递的就是节点输出里那一句（两份文本各写一遍就会漂移）。
	// 模型收不到任何资料时，它读到的提示词仍是「只依据下面资料回答」——没有资料又没有这句
	// 「检索跑过、没命中」，它就会凭空编一份资料。
	inject := block
	if len(hits) == 0 {
		inject = kbEmptyRecallNotice
	}
	if inject != "" {
		ctx.Inject(inject)
		out += "\n\n" + inject
	}
	recordKnowledge(ctx, trace)
	ctx.SetLastOutput(out)
	ctx.MarkDone(out)
	return out, "passed", nil
}

// kbEmptyRecallNotice 零召回时的那句可见文案。
//
// 它同时进节点输出和注入通道：模型那边必须知道「检索跑了、没命中」，否则它会按提示词里
// 「只用下面资料回答」去凭空编一份资料。
const kbEmptyRecallNotice = "（本轮未召回到任何知识库片段）"

// knowledgeGate 补齐两格必填的缺省，再判掉「这个节点此刻不可能干活」的缺口。
//
// 两格留空的缺省：
//   - 数据目录 ← 这个 worker 的工作目录（与文件工具同一套货币，见 kb.Service.DefaultCorpusDir）；
//   - 库名 ← 那份目录本身（见 kb.DefaultBaseName，按目录而不是给一把固定词的理由写在那儿）。
//
// 判序是硬的：缺省必须排在 svc/worker 两道之后——没有服务就推不出目录，
// 没有 worker 就不知道该推哪一份；反过来先填缺省会让「服务没装配」这一态被一句
// 「未配置数据目录」盖掉，用户去填目录而真正没接的是装配。
// 目录与库名都填不上时才报死，报的是「连工作目录都推不出来」而不是「没填」：
// 后者会把人指向一个已经不存在的要求。
func knowledgeGate(svc *kb.Service, ctx *NodeContext, cfg knowledgeConfig) (knowledgeConfig, string, bool) {
	switch {
	case svc == nil:
		return cfg, "知识库服务未装配（进程启动时没接上 kb.SetShared）", false
	case knowledgeWorkerID(ctx) == "":
		return cfg, "知识库节点取不到当前 worker（台账按 worker + 库名定位）", false
	}
	var workDir, workerName string
	if ctx != nil && ctx.Host != nil {
		workDir, workerName = ctx.Host.WorkingDir, ctx.Host.Name
	}
	if cfg.RootPath == "" {
		cfg.RootPath = svc.DefaultCorpusDir(workDir, workerName)
	}
	if cfg.Name == "" {
		cfg.Name = kb.DefaultBaseName(cfg.RootPath)
	}
	if cfg.RootPath == "" {
		return cfg, "知识库节点未配置数据目录，而且这个员工的工作目录也推不出来" +
			"（Host 缺失或数据根未接线）——请在「配置」Tab 的「数据目录(kbRootPath)」那一格里手工填一个本机目录", false
	}
	return cfg, "", true
}

// knowledgeWorkerID 本次执行的 worker：Req 优先（聊天主链路透传），节点单测路径回落到 Host。
func knowledgeWorkerID(ctx *NodeContext) string {
	if ctx == nil {
		return ""
	}
	if ctx.Req != nil {
		if id := strings.TrimSpace(ctx.Req.WorkerID()); id != "" {
			return id
		}
	}
	if ctx.Host != nil {
		return strings.TrimSpace(ctx.Host.ID)
	}
	return ""
}

// knowledgeEnsureIndexed 懒索引：这个库从没成功入库过就先灌一次，再检索。
//
// 判据取「status != ready」而不是「有没有 base 行」：empty（建了没灌）与 error（上次整库失败）
// 都必须重灌，否则节点会拿一份空集合去检索并把它当成「资料不足」。
// 返回的 IngestResult 只在真的动过手时非 nil——「用时 X 秒」那句只在该说的时候说。
//
// ready 之外还要问一句「向量在哪台上」：只判状态的话，节点上那格地址一改、这一轮就拿着
// 一份「台账 ready 但新那台是空的」集合去检索，召回 0 条且什么都不报错——正是这条线一路
// 在消灭的静默零召回。旧台账那一列是空串（补列之前建的库），不等，于是会走一次入库；
// 循环里每篇都按哈希短路，代价只有一次扫描，然后把这一列填上真读数（见 kb.Ingest 口径 4）。
func knowledgeEnsureIndexed(ctx context.Context, svc *kb.Service, workerID string, cfg knowledgeConfig,
	kbID string) (*kb.Base, *kb.IngestResult, error) {
	base, err := svc.Meta().GetBase(ctx, kbID)
	if err != nil {
		return nil, nil, err
	}
	if base != nil && base.Status == kb.BaseStatusReady && base.ServerURL == svc.BaseURL() {
		return base, nil, nil
	}
	started := time.Now()
	fresh, res, err := svc.Ingest(ctx, workerID, cfg.Name, cfg.RootPath)
	if err != nil {
		return nil, nil, err
	}
	if fresh == nil {
		base, err = svc.Meta().GetBase(ctx, kbID)
		if err != nil {
			return nil, nil, err
		}
	} else {
		base = fresh
	}
	if res != nil {
		// 时长以节点自己量的为准：Service 那侧的 DurationMs 只覆盖入库循环，
		// 不含「读台账」那一跳，面板上两个数摆在一起会差出一次数据库往返。
		res.DurationMs = time.Since(started).Milliseconds()
	}
	return base, res, nil
}

// knowledgeQuery 按 queryFrom 取本轮要检索的那句话。
func knowledgeQuery(ctx *NodeContext, cfg knowledgeConfig) string {
	if cfg.QueryFrom == kbQueryFromLast {
		return strings.TrimSpace(ctx.LastOutputVal())
	}
	return strings.TrimSpace(ctx.Task)
}

// knowledgeBlock 把命中拼成带编号引用的上下文块，返回块文本、真进去几条、因字数上限没进去几条。
//
// 编号与默认画布提示词里的 `[#k]` 词汇同源（两端不一致时模型标的号对不上资料，
// 这是「功能↔描述一致」那一族的老账）。截断只发生在**块文本**上，编号与来源行永远完整：
// 半条引用比少一条引用更难查。
func knowledgeBlock(hits []kb.Hit, maxChars int) (string, int, int) {
	var sb strings.Builder
	used := 0
	included := 0
	omitted := 0
	for i, h := range hits {
		text := strings.TrimSpace(h.Payload.Text)
		if text == "" {
			continue
		}
		head := fmt.Sprintf("[#%d] 来源：%s（块 %d，相似度 %.2f）\n",
			i+1, knowledgeSourceName(h), h.Payload.ChunkIdx, h.Score)
		if used+runeLen(head)+runeLen(text) <= maxChars {
			sb.WriteString(head)
			sb.WriteString(text)
			sb.WriteString("\n\n")
			used += runeLen(head) + runeLen(text) + 2
			included++
			continue
		}
		if included == 0 {
			// 第一条就装不下：仍然写满那一行的编号与来源，正文截到装得下的长度（可以为空）。
			// 预算只管**正文**，编号与来源行是账不是料——为了守住一个装不下一条来源行的预算
			// 而返回空块，模型看到的就是与「零召回」一模一样的东西，而那两件事实完全不同。
			room := maxChars - runeLen(head) - runeLen(kbClipMark)
			if room < 0 {
				room = 0
			}
			sb.WriteString(head)
			sb.WriteString(clipRunes(text, room))
			sb.WriteString(kbClipMark)
			used += runeLen(head) + room + runeLen(kbClipMark)
			included++
			// 不 break：剩下的每一条都要如实记进 omitted，否则抬头报的「注入 N 条」
			// 与实际召回数对不上，而那个差额正是用户该不该调大 maxContextChars 的依据。
			continue
		}
		omitted++
	}
	return strings.TrimRight(sb.String(), "\n"), included, omitted
}

const kbClipMark = "…（本块已截断）"

// knowledgeSourceName 来源显示名：实现类回的是台账里的文件名，空得离谱时退回块号。
func knowledgeSourceName(h kb.Hit) string {
	if s := strings.TrimSpace(h.Payload.SourceName); s != "" {
		return s
	}
	if s := strings.TrimSpace(h.Payload.SourcePath); s != "" {
		return s
	}
	return "未知来源"
}

// knowledgeHeadline 节点输出的抬头：账面（N 篇 / M 块 / 用时）+ 本次检索的读数。
//
// serverURL 是**换好之后的生效地址**（kb.Service.BaseURL()），不是节点里填的原文：输出要回答的是
// 「这一轮打了哪台」，而填没填、留空回落成什么，是那一格自己的事。
func knowledgeHeadline(cfg knowledgeConfig, base *kb.Base, ing *kb.IngestResult, serverURL, query string,
	hits, included, omitted int) string {
	var sb strings.Builder
	sb.WriteString("知识库「" + cfg.Name + "」：" + fmt.Sprintf("%d 篇 / %d 块", base.DocCount, base.ChunkCount))
	if ing != nil {
		// 「本轮索引」而不是「首次索引」：这一句只在动过手时出现，而动手有两种——真首次，
		// 以及节点上那格地址改了、整库换机重嵌。后者说成「首次」就是假话，而它是这颗节点
		// 唯一的慢原因说明。
		sb.WriteString(fmt.Sprintf("（本轮索引，用时 %.1f 秒）", float64(ing.DurationMs)/1000.0))
	}
	sb.WriteString("\n向量库 " + serverURL)
	if cfg.ServerURL == "" {
		sb.WriteString("（全机默认，节点这格留空）")
	} else {
		sb.WriteString("（节点填写）")
	}
	if ing != nil && ing.FromServerURL != "" {
		sb.WriteString(fmt.Sprintf("：地址从「%s」换过来，整库重嵌 %d 篇", ing.FromServerURL, ing.Updated))
	}
	q := clipRunes(query, 60)
	if q == "" {
		q = "（空）"
	}
	sb.WriteString("\n检索「" + q + "」→ 命中 " + fmt.Sprintf("%d 条", hits))
	sb.WriteString(fmt.Sprintf("，注入 %d 条", included))
	if omitted > 0 {
		sb.WriteString(fmt.Sprintf("，另有 %d 条因 maxContextChars 未注入", omitted))
	}
	return sb.String()
}

func recordKnowledge(ctx *NodeContext, trace jsonx.Object) {
	if ctx == nil || trace == nil {
		return
	}
	mergeNodeRunResponse(ctx, jsonx.NewObject().Put("knowledge", trace))
}

func runeLen(s string) int { return len([]rune(s)) }

// clipRunes 按 rune 截断（中文按字计，与 maxContextChars 的「字数」口径同一货币）。
func clipRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimRight(string(r[:n]), " \t\n")
}

// knowledgeCallCtx 把画布的停止信号翻成 context 取消。
//
// 一次整库入库能跑几十秒到几分钟（174MB 模型逐条嵌入），而引擎的停止是关 CancelCh：
// 不接这根线，用户点了「停止」也得等它自己灌完，节点看起来像卡死。
func knowledgeCallCtx(nc *NodeContext) (context.Context, func()) {
	if nc == nil || nc.CancelCh == nil {
		return context.Background(), func() {}
	}
	callCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		select {
		case <-nc.CancelCh:
			cancel()
		case <-done:
		}
	}()
	return callCtx, func() {
		close(done)
		cancel()
	}
}
