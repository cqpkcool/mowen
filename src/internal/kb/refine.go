package kb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
)

// log 知识点整理这一族的模块级 logger（与 client/impl 同款 common.LogOf）。
var log = common.LogOf("knowledge")

// PDF 知识点整理（2026-10-22 用户裁定）：
//
//	「如果上传的是 pdf，调用大模型来把 pdf 整理成知识点才入向量库。」
//
// 三条口径：
//  1. **替换而不是叠加**：整理产出的知识点是这篇 PDF 唯一进向量库的内容，
//     PDF 文本层的原样正文不直接入库——用户要的是「整理过的知识」，不是「切得更碎的原文」。
//  2. **失败不静默回退**：整理失败（模型没配、调不通、没吐出任何知识点）时该篇记 failed
//     并把人话原因写进台账，绝不悄悄拿原文入库——回退就是让「没配模型」这种配置问题
//     变成「库里躺着一份没人整理过的原文」，用户无从发现。
//  3. **增量不重复花钱**：整理发生在 Ingest 的文本路径上，排在内容哈希那条增量短路**之后**，
//     PDF 没变就整篇跳过——LLM 调用只在 PDF 内容真的变了的那一轮发生。
//
// 模型出处是**全局默认模型**（设置页那一份），每次整理现读不缓存：设置页改完默认模型，
// 下一次 PDF 入库就走新模型，不需要重启进程。
//
// 扫描件（没有文本层的图片型 PDF）不在这条路的管辖内：readText 对它返回空正文，
// Ingest 沿用原有口径记 skipped——大模型这里不是 OCR，喂不进图片。

// refineChat 知识点整理对模型客户端的需求面：只要一次非流式 Chat。
//
// 收这么窄的口而不是直接依赖 spi.ModelClient：整理不需要流式、不需要工具、不需要探活，
// 测试替身只需要实现一个方法。
type refineChat interface {
	Chat(req *model.ChatRequest) (*model.ChatResponse, error)
}

// RefineModelProvider 「PDF 知识点整理用哪个模型」的出处（装配点注入，见 app/impl.go）。
// 返回不可用的 ModelConfig（baseUrl/model 缺失）＝这篇 PDF 入库会带着明确原因失败。
type RefineModelProvider func() config.ModelConfig

const (
	// RefineSegmentRunes 单次喂给大模型的原文上限（rune 数）。PDF 文本层动辄几万字，
	// 一整份塞进一次调用既容易撞上下文上限、整理质量也会被长度稀释；
	// 按段整理再拼接，每段的质量才有保障。
	RefineSegmentRunes = 8000

	// RefineMaxSegments 一篇 PDF 最多整理多少段。2MB 的文件上限（MaxFileBytes）足够装下
	// 一本小书，不封顶的话一次入库可能要打几百次模型调用——那不是整理，是烧钱；
	// 到顶就如实截断，并在产出里注明「只整理了前 N 段」，让用户看得见而不是猜得到。
	RefineMaxSegments = 40
)

// refineSystemPrompt 整理那条系统提示。要求写在明面上：只依据给定内容、逐条输出、
// 保留数字与因果、不要开场白——最后一条最关键，客套话进了向量库就是永远召得回的噪声。
const refineSystemPrompt = `你是知识库整理助手。任务：把用户提供的文档内容整理成一组「知识点」，供向量知识库做语义检索使用。
要求：
1. 只依据给定内容整理，不得添加内容里不存在的事实、数字或结论；
2. 用 Markdown 无序列表逐条输出知识点，每条 1~3 句话，保留关键术语、数字、条件与因果关系；
3. 内容里的表格与清单要拆成一条条独立知识点，不要丢失行列对应关系；
4. 直接输出知识点列表，不要开场白、不要总结、不要评论。`

// refineClient 取知识点整理的模型客户端。memo 上挂测试替身（refineChatOverride）与装配点注入的
// 模型出处（refineModelFn）；替身优先，生产路径每次现读全局默认模型——设置页改完即生效。
func (s *Service) refineClient() (refineChat, config.ModelConfig, error) {
	if s.m.refineChatOverride != nil {
		return s.m.refineChatOverride, config.ModelConfig{Model: "fake-refine"}, nil
	}
	mc := config.ModelConfig{}
	if s.m.refineModelFn != nil {
		mc = s.m.refineModelFn()
	}
	if !mc.Usable() {
		return nil, mc, fmt.Errorf("PDF 知识点整理需要大模型：全局默认模型未配置完整（baseUrl/model 缺失），请先到「设置 → 模型配置」里配好")
	}
	cli, err := impl.Create(mc)
	if err != nil {
		return nil, mc, fmt.Errorf("构造知识点整理模型客户端失败: %w", err)
	}
	return cli, mc, nil
}

// refineKnowledgePoints 把一篇 PDF 的文本层整理成知识点 Markdown（分段调模型再拼接）。
//
// 返回空串且无错＝原文本来就没有可整理的内容（空文本），调用方沿用自己的空正文口径。
func (s *Service) refineKnowledgePoints(ctx context.Context, cli refineChat, modelName, docName, text string) (string, error) {
	return refineTextWithLimits(ctx, cli, modelName, docName, text, RefineSegmentRunes, RefineMaxSegments)
}

// refineTextWithLimits refineKnowledgePoints 的可调参版本（分段上限与段长从入参走，测试用小值量行为）。
func refineTextWithLimits(ctx context.Context, cli refineChat, modelName, docName, text string, segRunes, maxSegs int) (string, error) {
	segs := splitRefineSegments(text, segRunes)
	if len(segs) == 0 {
		return "", nil
	}
	truncated := false
	if maxSegs > 0 && len(segs) > maxSegs {
		segs = segs[:maxSegs]
		truncated = true
	}
	total := len(segs)
	var out []string
	for i, seg := range segs {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		req := &model.ChatRequest{
			Model: modelName,
			// 整理要的是「忠实压缩」不是创作：温度压低，减少模型发挥的空间。
			Temperature: 0.2,
			Messages: []model.ChatMessage{
				model.SystemMessage(refineSystemPrompt),
				model.UserMessage(fmt.Sprintf("文档名：%s\n\n请把下面这份文档的第 %d/%d 段内容整理成知识点：\n\n%s", docName, i+1, total, seg)),
			},
		}
		resp, err := cli.Chat(req)
		if err != nil {
			return "", fmt.Errorf("第 %d/%d 段知识点整理失败: %w", i+1, total, err)
		}
		if c := strings.TrimSpace(resp.Content); c != "" {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("模型没有返回任何可入库的知识点")
	}
	joined := strings.Join(out, "\n\n")
	if truncated {
		joined += "\n\n（注意：原文过长，本篇仅整理了前 " + strconv.Itoa(total) + " 段，其余内容未入知识库。）"
	}
	return joined, nil
}

// splitRefineSegments 把原文切成喂模型的段：优先在空行（\n\n）处断开——段落边界比硬切
// 更不容易把一句话劈成两半；窗口前半段找不到边界就硬切，保证每段都有实质前进，绝不原地打转。
// 空文本返回 nil，调用方据此走自己的空正文口径。
func splitRefineSegments(text string, segRunes int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if segRunes <= 0 {
		segRunes = RefineSegmentRunes
	}
	rs := []rune(text)
	if len(rs) <= segRunes {
		return []string{text}
	}
	var out []string
	start := 0
	for start < len(rs) {
		if len(rs)-start <= segRunes {
			out = append(out, strings.TrimSpace(string(rs[start:])))
			break
		}
		end := start + segRunes
		cut := end
		for i := end - 2; i >= start+segRunes/2; i-- {
			if rs[i] == '\n' && rs[i+1] == '\n' {
				cut = i + 2
				break
			}
		}
		out = append(out, strings.TrimSpace(string(rs[start:cut])))
		start = cut
	}
	return out
}

// ───────────────────────── 整理结果落盘（sidecar，供管理面板预览） ─────────────────────────
//
// PDF 经大模型整理出的「知识点全文」要能在「导入文档」管理面板里直接预览——那是一份给人看的副本，
// 不在向量库那条链上（向量库里存的是切块后的碎片）。它落盘成 sidecar：
//
//	<DataRoot>/kb-refine/<contentHash>.md
//
// contentHash 是**原文**的内容哈希（scan 时算、台账 content_hash 列同值）：于是「按 docID 查台账取
// hash → 读 sidecar」这一条只读链，与入库那一条「用 f.hash 命名」的写链用同一个 key 对齐，
// 不会出现「台账说 A、文件叫 B」。DataRoot 取 Config.DataRoot（即 .mowen 目录），与 qdrant 程序
// 同住一份数据根派生量，不留第二个落点（见 config.go 头部 DataRoot 那段）。
//
// 落盘失败不阻断入库：整理结果只是预览副本，丢了它只是面板看不到，向量库里那份切块照常存在——
// 不能因为多写一份文件失败，就把这一整篇 PDF 打成 failed。

// RefinedDir 整理结果 sidecar 的根目录（<DataRoot>/kb-refine）。
func RefinedDir(dataRoot string) string {
	return filepath.Join(dataRoot, common.KbRefineDirName)
}

// refinedPath 一篇 PDF 整理结果 sidecar 的落点：按**原文**内容哈希命名。
func refinedPath(dataRoot, hash string) string {
	return filepath.Join(RefinedDir(dataRoot), hash+".md")
}

// writeRefined 把整理出的知识点全文落盘为 sidecar。hash 是原文内容哈希（与台账 content_hash 同值）。
// 目录不存在先建；文件名用 hash，于是面板「查台账取 hash → 读文件」能指到同一份。
func (s *Service) writeRefined(text, hash string) error {
	if strings.TrimSpace(s.cfg.DataRoot) == "" {
		return fmt.Errorf("数据根未配置，无法落盘知识点整理结果")
	}
	if strings.TrimSpace(hash) == "" {
		return fmt.Errorf("内容哈希为空，无法落盘知识点整理结果")
	}
	dir := RefinedDir(s.cfg.DataRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建知识点目录失败: %w", err)
	}
	if err := os.WriteFile(refinedPath(s.cfg.DataRoot, hash), []byte(text), 0o644); err != nil {
		return fmt.Errorf("写入知识点整理结果失败: %w", err)
	}
	return nil
}

// ReadRefined 按内容哈希读回知识点全文。文件不存在（非 PDF、整理未跑、或被外部删掉）返回空串与 nil，
// 调用方据此判定「无预览」而不是把「文件缺失」当异常——预览是给人看的副本，缺失不该拖垮主链路。
func (s *Service) ReadRefined(hash string) (string, error) {
	if strings.TrimSpace(hash) == "" {
		return "", nil
	}
	b, err := os.ReadFile(refinedPath(s.cfg.DataRoot, hash))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("读取知识点整理结果失败: %w", err)
	}
	return string(b), nil
}

// RefinedKnowledgePoints 读回一篇文档经大模型整理出的知识点全文（面板预览用）。
//
// 只经台账与 sidecar 两处读：先按 docID 在库里点名这一篇取 ContentHash，再读 sidecar 文件。
// 寻址与读侧同一条纪律走 At()（serverURLOverride），否则「面板查 B 台、向量在 A 台」那类零召回
// 的同源坑会出现在预览上。hash 为空（非 PDF / 从未成功入库）返回空串，调用方按「无预览」处理。
func (s *Service) RefinedKnowledgePoints(ctx context.Context, kbID, docID, serverURLOverride string) (string, error) {
	svc := s.At(serverURLOverride)
	if strings.TrimSpace(kbID) == "" || strings.TrimSpace(docID) == "" {
		return "", fmt.Errorf("读取知识点被拒：kbId 与 docId 都不能为空")
	}
	if svc.Meta() == nil {
		return "", Unavailable("知识库台账未装配（数据库连接缺失），无法读取知识点")
	}
	docs, err := svc.Meta().ListDocs(ctx, kbID)
	if err != nil {
		return "", err
	}
	var hash string
	for _, d := range docs {
		if d.ID == docID {
			hash = d.ContentHash
			break
		}
	}
	if strings.TrimSpace(hash) == "" {
		return "", nil
	}
	return svc.ReadRefined(hash)
}
