package nodes

// template_render.go：画布上的「渲染并导出」节点（第 17 类）——拿上游那份配套数据 JSON 与一份 HTML 模板
// 交给 stdlib html/template 渲出网页文档，**并就地**把它转成 pdf / docx / pptx 交付件。
//
// 2026-10-21 用户裁定「合并渲染 + 转换为一枚节点，简化画布」：原先这两件事分两格
// （模板渲染 → 文档转换），而它们吃的是**同一份上游数据**、落在**同一个目录**、
// 中间那条边上传递的只有「页面文件的绝对路径」一条信息。分成两格的代价是可观的：
//   - 两处各判一次数据合规（各报各的错，而两份错文本读起来几乎一样）；
//   - 两处各有一套文件名参数（htmlName / baseName），改名要改两处、改一处就分叉；
//   - 画布上多一枚节点与一条边，而这条边上没有任何分支语义。
//
// 它与工具链里的 render_resume 是同一台引擎（internal/template/render 的 RenderBytes：
// missingkey=zero + 扶正后的通用 JSON 承载），三种格式也与 html_to_pdf / ppt_write 同源
// （internal/template/export），所以画布跑出来的那几份与模型自己调工具跑出来的逐字节相同。
//
// 五条承重口径，改这一层前先读：
//  1. 模板来源只有一个出口：templateMode 显式选「上游那份模板文件」还是「本节点在模板那一栏选中的
//     那一份」（内置 9 套 ∪ 该员工上传的），两档各只有一条取数路，且选中的那一份一定回显在产出里。
//     留空静默回落是假旋钮的起手式。
//  2. 挑上游 HTML 时要排掉本节点自己的输出绝对路径：自环重跑时清单里既有上一轮的成品、也有约束节点
//     那份模板，不排就会拿「渲染出来的页面」当模板再渲染一遍——每次仍返回成功，内容却在套娃。
//  3. 三种格式与页面**同目录、同主干**：转换的 OutDir 就是刚写出来的那份 .html 的目录，
//     主干就是它的文件名去扩展名。于是「按姓名分目录」只需要在 htmlName 那一格写一次
//     （出厂默认 `{basic.name}/{basic.name}.html`），四种交付必然落在同一个姓名目录里，不存在两处各写一半。
//     取不到那枚路径时不报死而是走回落链（2026-10-26 用户裁定），且链上「模型起的主干」从上游
//     那枚 .name.txt 边车读回——两枚节点因此仍落在同一个目录里。
//  4. 逐格式独立成单：勾了三种而本机没有 Chrome 时，必须拿到 docx/pptx 两条成功回执 +
//     一条点名 Chrome 的失败。这一条由 export.Convert 保证，本节点只负责把它原样写在产出里，
//     绝不汇总成「转换失败」四个字。全失败也是 passed + 判定不通过——要不要回炉由画布上的分支决定。
//  5. 本节点改写内容通道：交付件收据就是它递给下游的那份文本（出口节点的最终答案读这一格）。
//     上游的 JSON 到这里已经变成文件，留在通道里只会让 end 节点把一整份 JSON 当答案发给用户。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/template/export"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// TemplateRenderExecutor 渲染并导出节点。
type TemplateRenderExecutor struct{}

// Type 本执行器负责的节点类型键。
func (e *TemplateRenderExecutor) Type() string { return loopdao.LoopNodeTemplateRender }

// Execute 渲染网页文档 → 就地转三种格式 → 逐条收据落账。一次 LLM 都不调（同 knowledge 族）。
//
// 终态：拿不到能渲染的东西是 error（内容通道空、数据不合契约、模板读不到、目录不可写）——
// 本节点在**输入侧**没有「判不通过但照常收尾」那一档：页面出不来就是失败。
// 只有「格式没转出来」是 passed + 判定不通过（口径 4）。
// 落盘名取不到值**不在失败那一档里**（2026-10-26 用户裁定）：走回落链取名并把回落那一级写进判定。
func (e *TemplateRenderExecutor) Execute(ctx *NodeContext) (string, string, error) {
	cfg := templateRenderCfgOf(ctx.Node)
	last := ctx.LastOutputVal()
	trace := jsonx.NewObject().
		Put("templateMode", cfg.Mode).
		Put("htmlName", cfg.HTMLName).
		Put("theme", cfg.Theme).
		Put("formats", strings.Join(cfg.Formats, "、")).
		Put("formatsRaw", cfg.FormatsRaw).
		Put("badFormats", strings.Join(cfg.BadFormats, "、")).
		Put("paper", cfg.Paper).Put("background", cfg.Background)
	fail := func(reason string) (string, string, error) {
		trace.Put("fatal", reason)
		mergeNodeRunResponse(ctx, jsonx.NewObject().Put("templateRender", trace))
		ctx.MarkError(reason)
		return "", "error", nil
	}

	// 勾选先判：填了却一个格式名都没认出来要当场报死，且必须在**动盘之前**——
	// 先渲后判的话页面已经落盘、回执却写着失败，下一轮会拿上一轮那份页面当打印输入。
	selection, whyEmpty := trSelection(cfg)
	if whyEmpty != "" {
		return fail(whyEmpty)
	}

	if strings.TrimSpace(last) == "" {
		return fail("内容通道是空的：本节点要的是上游那份配套数据 JSON（模型调用约束节点判它不合格时不会写这一格）")
	}
	// 上游刚判过「不合格」时，内容通道里留的是成稿格那段中文正文（约束节点刻意不覆盖，
	// 见 model_constraint.go 口径 2）。照着往下解析只会报一句 invalid character 'æ'，
	// 读它的人既看不出是谁不合格、也不知道缺什么——而判定的那条清单就在判定通道里。
	if j := ctx.LastJudgeVal(); j != nil && !j.Pass && !j.Skipped {
		issues := strings.Join(j.Issues, "；")
		if issues == "" {
			issues = "（判定没有给出具体原因）"
		}
		return fail("上游约束节点判定不合格，没有可渲染的配套数据 JSON：" + issues +
			"。请先让成稿格补齐这些栏目，再重跑本节点")
	}
	dir, err := workerWorkspaceDir(ctx)
	if err != nil {
		return fail(err.Error())
	}
	// 数据与命名那几段同一处取：校验一次，渲染与三条转换出口都吃这份结果
	// （判据与约束节点同源——都是 render.ValidateDocData，不在这里再写一遍键清单）。
	// 数据不合结构时渲出来就是缺栏目的页面，而回执上每一步都是绿的，所以这一道必须先过。
	raw := extractJSONObject(last)
	rep := render.ValidateDocData(raw)
	if !rep.OK() {
		return fail("上游数据不合模板格式，渲出来会是缺栏目的页面：" + rep.FatalsText())
	}
	// 落盘名里的 {点分路径} 按这一份数据逐条取值；取不到**不报死**，走与约束节点同一条回落链
	// （2026-10-26 用户裁定）。链上「模型起的主干」这一级从约束节点那枚 .name.txt 边车读回：
	// 数据里那一枚 `__fileStem__` 在落盘前已被整键摘掉，边车是两枚节点之间唯一共享的实物。
	// 于是四种交付与约束节点那份数据/模板必然落在同一个目录、用同一个主干（口径 3）。
	namePaths := artifactNamePaths(cfg.HTMLName)
	segs, nameIssues, level := artifactNameSegs(namePaths, artifactStemSources{
		AIStem:    lastNameSidecarStem(ctx.ArtifactsVal()),
		Texts:     []string{ctx.Task, last},
		DataAt:    rep.StringAt,
		FirstLeaf: rep.FirstStringLeaf,
	})
	trace.Put("nameSegments", strings.Join(segsInPathOrder(namePaths, segs), "、")).
		Put("namingLevel", level)

	htmlRel := expandArtifactPaths(cfg.HTMLName, segs)
	outAbs := filepath.Join(dir, filepath.FromSlash(safeArtifactRel(htmlRel, trDefaultHTMLName)))

	tpl, err := e.loadTemplate(cfg, ctx, outAbs, dir)
	if err != nil {
		return fail(err.Error())
	}
	trace.Put("theme", tpl.ID).Put("templateSource", tpl.Source)
	if tpl.FallbackFrom != "" {
		trace.Put("invalidTheme", tpl.FallbackFrom)
	}
	html, err := render.RenderBytes(tpl.Bytes, tpl.Source, rep.JSON)
	if err != nil {
		return fail(err.Error())
	}
	written, err := writeWorkspaceFileRel(dir, htmlRel, html)
	if err != nil {
		return fail(err.Error())
	}
	recordArtifact(ctx, written)

	// 两处「填了但这轮没读」必须出声（配置层的口径见 trNotUsedNote / InvalidMode）：
	// 面板上写着模板、产出却是上游那份渲的，不点出来就会被读成「配置没接上线」。
	var notes []string
	for _, it := range nameIssues {
		notes = append(notes, it.Msg)
	}
	if cfg.InvalidMode != "" {
		notes = append(notes, "模板来源那一格填的是「"+cfg.InvalidMode+"」，认不出来，本轮按 upstream 走")
	}
	if tpl.FallbackFrom != "" {
		// 只有 builtin 档会走到这一手（upstream 档压根不读那一格，由上面那条 note 说）。
		notes = append(notes, "模板那一栏选的是「"+tpl.FallbackFrom+"」，内置与本员工上传的模板库里都读不到"+
			"（多半是已删除），本轮改用 "+tpl.ID)
	}
	if n := trNotUsedNote(cfg); n != "" {
		notes = append(notes, n)
	}

	// ── 三种格式：与页面同目录、同主干（口径 3） ──
	outDir := filepath.Dir(written)
	base := baseOfName(filepath.Base(written))
	// Word/PPT 的正文栏目次序从**这一份模板**第一次引用到各栏目的先后推出来（DocSchemaOf 按字节缓存，
	// 与约束节点用的是同一次推导）。数据里没被模板引用到的栏目照样导出（export 那侧补在末尾），
	// 于是「网页全对、Word 少一栏」这条静默缺口在结构上就不成立。
	schema := render.DocSchemaOf(tpl.Bytes)
	res := export.Convert(export.Request{
		Data: export.DocData{
			JSON: rep.JSON,
			Keys: schema.OrderedRoots(),
		},
		HTMLPath:   written,
		OutDir:     outDir,
		Base:       base,
		Formats:    selection,
		Title:      cfg.Title,
		Paper:      cfg.Paper,
		Background: cfg.Background,
	})

	receipts := []string{"· html：" + written + "（" + strconv.Itoa(len(html)) + " 字节，模板 " + tpl.Source + "）"}
	// 判定 issues 的第一条恒为模板出处：哪一套模板渲的这件事与「格式有没有转出来」无关，
	// 混在失败清单里就会被读成「出了一个问题」，而不出问题时这一格整个空掉
	// （面板上就再也看不出这份页面是从哪儿来的）。
	issues := []string{"模板：" + tpl.Source}
	issues = append(issues, notes...)
	var okN, badN int
	for _, r := range res {
		if r.OK() {
			okN++
			recordArtifact(ctx, r.Path)
			receipts = append(receipts, "· "+string(r.Format)+"："+r.Path+
				"（"+strconv.Itoa(r.Bytes)+" 字节，引擎 "+r.Engine+"）")
			continue
		}
		badN++
		issues = append(issues, string(r.Format)+"：未产出——"+r.Err)
		receipts = append(receipts, "· "+string(r.Format)+"：未产出——"+r.Err)
	}
	if len(res) == 0 {
		return fail("没有产出任何一条格式回执（勾选与写手对不上，见节点明细）")
	}

	out := convertHeadline(cfg, outDir, base, receipts)
	j := &Judgment{Pass: badN == 0, Score: 100, Issues: issues}
	if badN > 0 {
		j.Score = 0
	}
	ctx.SetLastJudge(j)
	// 判定同时落在这一格的 node_run 上（judge_json）：节点明细与轨迹里那个「判定」区块读的是它，
	// 只在内存里 SetLastJudge 的话，画布上看得见「跑过了」却看不见「过没过」——而口径 4 那句
	// 「全失败也是 passed + 判定不通过」要能被看见才有意义（回炉是分支照它走的）。
	if b, mErr := json.Marshal(map[string]any{
		"pass": j.Pass, "score": j.Score, "issues": issues,
		"produced": okN, "failed": badN, "theme": tpl.ID,
	}); mErr == nil {
		ctx.NodeRun.JudgeJSON = string(b)
	}
	ctx.SetLastOutput(out)
	ctx.Inject(out)
	trace.Put("output", written).Put("bytes", len(html)).Put("templateFrom", tpl.Source).Put("embedded", true).
		Put("produced", okN).Put("failed", badN).Put("dir", outDir)
	if len(notes) > 0 {
		trace.Put("notes", strings.Join(notes, "；"))
	}
	mergeNodeRunResponse(ctx, jsonx.NewObject().Put("templateRender", trace))
	ctx.MarkDone(out)
	return out, "passed", nil
}

// loadTemplate 按 templateMode 取那一份模板，返回一个 resumeTemplate（字节 + 给人看的出处 + 回落过的原值）。
//
// **跨档不回落**：builtin 档不会悄悄改用上游那份文件（用户明确点了那一栏，换一份渲出来的东西
// 不再是他选的那套）；upstream 档拿不到可读的 HTML 也报死并点名出路，而不是退回模板库
// （那会让「用我改过的模板」这句话在产物缺失时静默变成「用经典主题」）。
// **档内按本族铁律回落**：那一栏存的 id 在模板库里读不到（最常见是上传的那份已被删）就换缺省主题，
// 原值留在 FallbackFrom 里由产出点名。这一手在两枚节点共用的一处解析里，见 resume_template_resolve.go。
func (e *TemplateRenderExecutor) loadTemplate(cfg templateRenderConfig, ctx *NodeContext, ownOut, dir string) (resumeTemplate, error) {
	if cfg.Mode == trModeBuiltin {
		// 模板库在**全局那一处**（与面板上传落盘同一只手）；入参 dir 是产物落盘目录，
		// 拿它去解模板库会解到某一个员工工作目录里的旧库上——面板上选得出、这里读不到。
		tplDir, err := resumeLibraryDir(ctx)
		if err != nil {
			return resumeTemplate{}, err
		}
		return resolveResumeTemplate(tplDir, cfg.Theme)
	}
	src := lastHTMLArtifact(ctx, ownOut)
	if src == "" {
		return resumeTemplate{}, errNoUpstreamTemplate(cfg)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return resumeTemplate{}, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return resumeTemplate{}, errUpstreamTemplateEmpty(src)
	}
	return resumeTemplate{Bytes: b, Source: "上游模板文件 " + filepath.Base(src)}, nil
}

// errNoUpstreamTemplate 上游没有模板时的那句实话：点名两条出路，别让人去猜引擎坏了。
func errNoUpstreamTemplate(cfg templateRenderConfig) error {
	return errors.New("产物清单里没有上游的 HTML 模板（本节点不扫工作目录，只认清单）。" +
		"两条出路：① 把上游的模型调用约束节点接好并让它这一轮判定通过，它会同时落盘数据与模板；" +
		"② 把本节点的模板来源改成 builtin，并在「模板」那一栏选一份能用的（内置 9 套：" +
		strings.Join(render.BuiltinIDs(), " / ") + "，当前选的是 " + cfg.Theme + "；" +
		"自己上传的模板要先到「模板」那一栏里传一次）。")
}

// errUpstreamTemplateEmpty 模板文件在但一个字都没有：这比「没有模板」更该出声，
// 因为它会被渲染成一份空页面而每一步都显示成功。
func errUpstreamTemplateEmpty(src string) error {
	return errors.New("上游模板是空文件：" + src + "（0 字节或只有空白，渲染出来必然是一张空白页）")
}

// trSelection 交给 export 的勾选清单，与「填了但一个格式名都没认出来」那句实话。
//
// 两个返回值不能合成一个：留空（＝三种全出，export 自己的语义）与「填了 xls 这种不存在的格式」
// 是两件不同的事。后者必须当场报死——原样传空切片下去会被 export 当成「没勾」而把三种全出了，
// 用户以为勾的是 xls，实际拿到 pdf+docx+pptx，这是最坏的一种静默。
func trSelection(cfg templateRenderConfig) (list []string, whyEmpty string) {
	if cfg.FormatsRaw == "" {
		return nil, ""
	}
	list = append(append([]string{}, cfg.Formats...), cfg.BadFormats...)
	if len(list) == 0 {
		return nil, "格式那一格填的是「" + cfg.FormatsRaw + "」，一个都没认出来（可选 " +
			strings.Join(export.Formats(), " / ") + "）"
	}
	return list, ""
}

// convertHeadline 递给下游与出口节点的那份收据：抬头一句 + 逐格式一行（成功的点名路径与字节数，
// 失败的点名原因）。不写「转换成功」这种汇总话——四种里有几种真出来了、哪几种没出，
// 才是用户下一步要看的东西。
func convertHeadline(cfg templateRenderConfig, dir, base string, receipts []string) string {
	var sb strings.Builder
	sb.WriteString("渲染并导出\n")
	sb.WriteString("输出目录：" + dir + "\n")
	sb.WriteString("文件名主干：" + base + "；纸张：" + cfg.Paper)
	if !cfg.Background {
		sb.WriteString("；PDF 未打印背景（pdfBackground=false）")
	}
	sb.WriteString("\n")
	sb.WriteString(strings.Join(receipts, "\n"))
	return sb.String()
}
