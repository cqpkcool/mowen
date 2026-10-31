package nuphus

import (
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/engine"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// imageOcr 是「OCR 即 function calling 函数」的通用入口：对给定图片（或全屏截图）
// 按「全局配置 → 图像与 OCR」选定的引擎做识别，返回整段文本 text 与结构化文本块 blocks
// （text/rect/confidence）。
// 它是 engine.OcrEngine 被实际调用的标准入口，与 desktop_ocr 同源但命名更通用，
// 不绑定「桌面截图」语义，便于模型在任何需要识别图片文字时直接调用。
func imageOcr(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	// 容错：path 非空时经 resolveInputFile 解析 file:///x、相对路径到工作目录（空 path 表示截全屏）
	imgPath := args.Str("path")
	if imgPath != "" {
		p, err := resolveInputFile(ctx, imgPath)
		if err != nil {
			return "", err
		}
		imgPath = p
	}
	img, err := loadImage(imgPath)
	if err != nil {
		return "", err
	}
	ocr := resolveOcr(ctx)
	blocks, err := ocr.Recognize(img)
	if err != nil {
		return "", err
	}
	arr := jsonx.NewArray()
	var full strings.Builder
	for i, b := range blocks {
		if i > 0 {
			full.WriteString("\n")
		}
		full.WriteString(b.Text)
		arr.Add(jsonx.NewObject().
			Put("text", b.Text).
			Put("rect", jsonx.NewObject().Put("x", b.X).Put("y", b.Y).Put("w", b.W).Put("h", b.H)).
			Put("confidence", b.Confidence))
	}
	out := jsonx.NewObject().
		Put("engine", ocr.Name()).
		Put("available", ocr.Name() != "stub").
		Put("count", len(blocks)).
		Put("text", full.String()).
		Put("blocks", arr)
	return out.JSON(), nil
}

// searchCand 语义检索的一个候选文本片段。
type searchCand struct {
	id     string
	source string
	text   string
}

// semanticSearch 是「语义搜索 即 function calling 函数」的入口：用语义向量（bge-small-zh）
// 把 query 与候选文本做余弦相似度排序，返回最相关片段。
//
// 两种用法二选一：
//  1. 传 scope（工作区内文件或目录路径）：自动分块索引其中的文本文件后检索；
//  2. 传 texts 数组（每项含 id 与 text）：在给定的内联片段内检索（无需读文件）。
//
// limit 控制返回条数（默认 5）。依赖 bge 嵌入模型（.mowen/models 下的 bge-small-zh.onnx
// + vocab.txt）；模型缺失时本函数不会崩溃，而是返回 available=false 与明确的缺失说明。
func semanticSearch(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	query := strings.TrimSpace(args.Str("query"))
	if query == "" {
		return "", fmt.Errorf("semantic_search 需要 query 参数（要检索的查询文本）")
	}
	limit := args.IntOr("limit", 5)
	if limit <= 0 {
		limit = 5
	}
	if limit > 50 {
		limit = 50
	}

	eng := engine.NewEmbeddingEngine()
	// 关键：StubEmbedder.Available() 恒为 true，必须用 Dim()>0 判断「真实引擎是否就绪」。
	real := eng.Dim() > 0 && eng.Name() != "stub"
	if !real {
		out := jsonx.NewObject().
			Put("engine", eng.Name()).
			Put("available", false).
			Put("query", query).
			Put("error", "嵌入引擎不可用：请将 bge-small-zh.onnx 与 vocab.txt 放到 .mowen/models（或设置 NUPHUS_MODELS_DIR）").
			Put("note", "bge ONNX 模型缺失时无法计算向量，semantic_search 此前会静默返回空结果；下载模型后即可正常检索。")
		return out.JSON(), nil
	}

	qVec, err := eng.Embed(query)
	if err != nil {
		return "", fmt.Errorf("编码查询失败: %w", err)
	}

	// 收集候选片段：内联 texts 优先，否则按 scope 索引文件。
	var cands []searchCand

	if arr := args.Arr("texts"); len(arr) > 0 {
		for i, item := range arr.Objects() {
			id := item.Str("id")
			if id == "" {
				id = fmt.Sprintf("inline-%d", i)
			}
			text := item.Str("text")
			if text == "" {
				continue
			}
			cands = append(cands, searchCand{id: id, source: "inline", text: text})
		}
	} else if scope := strings.TrimSpace(args.Str("scope")); scope != "" {
		root, err := resolveScope(ctx, scope)
		if err != nil {
			return "", err
		}
		cands, err = indexPath(root, ctx)
		if err != nil {
			return "", err
		}
	} else {
		return "", fmt.Errorf("必须提供 scope（工作区内文件/目录路径）或 texts（内联候选文本数组）之一")
	}

	if len(cands) == 0 {
		return jsonx.NewObject().
			Put("engine", eng.Name()).
			Put("available", true).
			Put("query", query).
			Put("count", 0).
			Put("results", jsonx.NewArray()).
			Put("message", "未找到可检索的文本片段，请检查 scope 路径或 texts 内容").JSON(), nil
	}

	type scored struct {
		c     searchCand
		score float32
	}
	scoredList := make([]scored, 0, len(cands))
	for _, c := range cands {
		if ctx != nil && ctx.Cancelled() {
			return "", fmt.Errorf("semantic_search 已取消")
		}
		vec, err := eng.EmbedPassage(c.text)
		if err != nil {
			continue
		}
		scoredList = append(scoredList, scored{c: c, score: engine.Cosine(qVec, vec)})
	}
	sort.SliceStable(scoredList, func(i, j int) bool {
		return scoredList[i].score > scoredList[j].score
	})

	n := limit
	if n > len(scoredList) {
		n = len(scoredList)
	}
	results := jsonx.NewArray()
	for i := 0; i < n; i++ {
		s := scoredList[i]
		snippet := s.c.text
		if len(snippet) > 400 {
			snippet = snippet[:400] + "…"
		}
		results.Add(jsonx.NewObject().
			Put("rank", i+1).
			Put("score", roundScore(s.score)).
			Put("source", s.c.source).
			Put("id", s.c.id).
			Put("text", snippet))
	}

	out := jsonx.NewObject().
		Put("engine", eng.Name()).
		Put("available", true).
		Put("dim", eng.Dim()).
		Put("query", query).
		Put("candidates", len(cands)).
		Put("count", n).
		Put("results", results)
	return out.JSON(), nil
}

// resolveScope 把用户给的路径解析为工作区内绝对路径（优先走 ToolContext 沙箱校验）。
func resolveScope(ctx *services.ToolContext, p string) (string, error) {
	if ctx != nil {
		return ctx.Resolve(p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("解析路径失败: %w", err)
	}
	return abs, nil
}

// indexPath 递归收集 root（文件或目录）下文本文件，分块为候选片段。
// 跳过常见无关目录（.git / node_modules / vendor / .mowen / .build / 隐藏目录）与超大文件。
func indexPath(root string, ctx *services.ToolContext) ([]searchCand, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("路径不存在: %w", err)
	}
	var files []string
	if info.IsDir() {
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				name := d.Name()
				if name != "." && (name == ".git" || name == "node_modules" ||
					name == "vendor" || name == ".mowen" || name == ".build" ||
					strings.HasPrefix(name, ".")) {
					return fs.SkipDir
				}
				return nil
			}
			if textExts[strings.ToLower(filepath.Ext(p))] {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	} else {
		files = append(files, root)
	}

	var cands []searchCand
	for _, f := range files {
		if ctx != nil && ctx.Cancelled() {
			break
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if len(data) > 2*1024*1024 { // 跳过 > 2MB 的文件
			continue
		}
		rel := f
		if ctx != nil {
			rel = ctx.Rel(f)
		}
		chunks := chunkText(string(data), maxChunkChars)
		for i, ch := range chunks {
			cands = append(cands, searchCand{
				id:     fmt.Sprintf("%s#%d", rel, i),
				source: rel,
				text:   ch,
			})
			if len(cands) >= maxCandidates {
				break
			}
		}
		if len(cands) >= maxCandidates {
			break
		}
	}
	return cands, nil
}

// chunkText 把文本按行切分为不超过 maxChars 的片段（在行边界处断块）。
func chunkText(text string, maxChars int) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	var chunks []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			chunks = append(chunks, s)
		}
		cur.Reset()
	}
	for _, ln := range lines {
		if cur.Len() > 0 && cur.Len()+len(ln)+1 > maxChars {
			flush()
		}
		if cur.Len() > 0 {
			cur.WriteString("\n")
		}
		cur.WriteString(ln)
		if cur.Len() >= maxChars {
			flush()
		}
	}
	flush()
	return chunks
}

func roundScore(s float32) float64 {
	return math.Round(float64(s)*10000) / 10000
}

// textExts 参与语义索引的文本/源码扩展名。
var textExts = map[string]bool{
	".txt": true, ".md": true, ".markdown": true, ".go": true, ".py": true,
	".js": true, ".ts": true, ".tsx": true, ".jsx": true, ".json": true,
	".yaml": true, ".yml": true, ".toml": true, ".csv": true, ".log": true,
	".html": true, ".htm": true, ".css": true, ".scss": true, ".less": true,
	".java": true, ".kt": true, ".rs": true, ".c": true, ".cpp": true,
	".h": true, ".hpp": true, ".sh": true, ".bash": true, ".zsh": true,
	".rst": true, ".tex": true, ".xml": true, ".sql": true, ".env": true,
}

const (
	maxChunkChars  = 600
	maxCandidates  = 4000
)
