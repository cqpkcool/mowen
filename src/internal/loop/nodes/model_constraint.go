package nodes

// model_constraint.go：画布上的「模型调用约束」节点（第 16 类）——本仓唯一一枚「自己调模型，
// 但只准交出一份合模板形状的 JSON」的节点。
//
// 它解决的是「照一份模板产出交付件」这类画布的老问题：模型被要求写 JSON，却偶尔写成
// ```json 围栏 + 一段说明 / 键名自己发明（experiences ≠ experience）/ 把要点写成数组。
// 下游按结构取值时不会报错，只会安静地渲染出空白栏——用户看到的是一份缺了整段的交付件，
// 而轨迹上每一步都是绿的。本节点把这件事变成**当场的事实**：
//   1. 在独立 eval 会话上跑单次生成（与 judge/validate/intent 同范式，不污染主会话上下文）；
//   2. 用 internal/template/render 的判据校验（结构级闸门 ValidateDocData + 从**这份模板文本**
//      推出形状的 DocSchemaOf，两者同源，见 docschema.go 与 docdata.go）；
//   3. 不合格就带着「哪一格为什么不合格」重问，最多 cfg.MaxRepair 次；
//   4. 合格才写内容通道，并把 JSON 与它所对应的那份 HTML 模板同批落盘进产物清单。
//
// 四条承重口径，改这一层前先读：
//  1. 判据不在本文件：什么是「收得下的配套数据」由 render.ValidateDocData 说了算（只管结构），
//     「这一份模板要哪些栏目」由 render.DocSchemaOf 从模板文本推出，这里只组织提示词与重问。
//     2026-10-25 用户裁定：简历业务判据整批退役（缺姓名、经历缺公司/职位、占位名那几条都不再是**数据判据**，
//     「必须有内容」的栏目改由本节点的 requireSections 旋钮说；「模板没引用的键写了」与
//     「引用到而数据整栏没写」两条**都不判死**、只进 note）。2026-10-26 用户裁定补最后一条：
//     **落盘名那一格也不再是判据**——名字里写了 `{点分路径}` 而数据里取不到时，不判死、不重问，
//     走五级回落链取名（模型在成稿这一刻起的 `__fileStem__` → 占位路径的值 → 上传文档名 →
//     数据里第一个非空文本 → 时间戳兜底，见 workspace.go 的 artifactNameSegs），回落哪一级都进 note。
//     在节点里再写一遍键清单就是第二把尺。
//  2. 不合规则**不写内容通道**：把一份判死的 JSON 塞进 last_output，下游渲染节点会拿它渲染出空白页，
//     而回执写着「渲染成功」。内容通道留给上游原文，判定通道写着差在哪，路由是画布的事
//     （与 judge 节点同一套：判定不通过也返回 passed，让 branch 决定回炉还是收口）。
//  3. 主题这一格长在本节点而不是渲染节点：本节点的产出契约是「JSON + 与之对应的 HTML 模板」，
//     两样同批产出、同批落盘，下游才不可能拿到配不上的一对。
//     这一格存的只是模板库里的一个 id（出厂 9 套 ∪ 全局库 `<数据根>/template/` 里上传的那些，
//     含目录树任意一层），id→字节的解析两枚节点共用一处，见 resume_template_resolve.go。
//  4. 注入走 Inject()：model 节点从不把 lastOutput 拼进上下文（见 NodeContext.PendingInject），
//     只写内容通道等于下游模型一个字都收不到——knowledge / word-template 历史上踩过的同一个坑。

import (
	"encoding/json"
	"strconv"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// ModelConstraintExecutor 模型调用约束节点。
type ModelConstraintExecutor struct{}

// Type 本执行器负责的节点类型键。
func (e *ModelConstraintExecutor) Type() string { return loopdao.LoopNodeModelConstraint }

// Execute 单次受约束生成 → 校验 → 不合规重问 → 合格才落盘并写内容通道。
//
// 终态只有两种：会话/模型调用本身失败（error，与 intent/judge 同口径），
// 以及「跑完了，结论如实写着」（passed）。后者即使判定不通过也是 passed：
// 回炉还是收口由画布上的分支决定，节点不替画布判死整轮。
func (e *ModelConstraintExecutor) Execute(ctx *NodeContext) (string, string, error) {
	cfg := modelConstraintCfgOf(ctx.Node)
	trace := jsonx.NewObject().
		Put("themeRaw", cfg.RawTheme).
		Put("jsonName", cfg.JSONName).
		Put("templateName", cfg.TemplateName).
		Put("maxRepair", cfg.MaxRepair).
		Put("maxRepairRaw", cfg.MaxRepairRaw).
		// 面板原文先进账面：分流要到「这一刻用的是哪一份模板」知道的那一刻（见下面 gateSections），
		// 而「填了但一条都没认出来」这件事从原文那一格才读得出来。
		Put("requireSectionsRaw", strings.Join(cfg.RequireSectionsRaw, "、"))
	fail := func(reason string) (string, string, error) {
		trace.Put("fatal", reason)
		recordModelConstraint(ctx, trace)
		ctx.MarkError(reason)
		return "", "error", nil
	}

	// 工作目录与所选模板都在烧模型调用**之前**解析：数据根没递、或面板上选的那份模板已被删掉时，
	// 正确的代价是「立刻停下并说清缺什么」，而不是跑完一整次生成才发现模板落不下去。
	// 解析函数里已经带回落（读不到就换缺省主题并把原值点名），所以只有「缺省那份也坏了」才走到 fail。
	dir, err := workerWorkspaceDir(ctx)
	if err != nil {
		return fail(err.Error())
	}
	// 模板从**全局模板库**读（与面板上传落盘处同一只手）；dir 只管产物落盘，两者不是一回事。
	tplDir, err := resumeLibraryDir(ctx)
	if err != nil {
		return fail(err.Error())
	}
	tpl, err := resolveResumeTemplate(tplDir, cfg.Theme)
	if err != nil {
		return fail(err.Error())
	}
	trace.Put("theme", tpl.ID).Put("templateSource", tpl.Source)
	if tpl.FallbackFrom != "" {
		// 键名沿用 invalidTheme：这一格说的是「面板上那格填的原值本轮没被用上」，与渲染节点同一口径，
		// 换名会让读者以为两枚节点各有一套判据。
		trace.Put("invalidTheme", tpl.FallbackFrom)
	}
	// 骨架、顶层栏目清单、以及「这份数据漏写了模板引用的哪一栏」全从**这一份模板的文本**推一次
	// （按字节缓存，见 DocSchemaOf）。三处必须来自同一次推导：提示词里教格式、落盘后提醒缺栏、
	// 账面报「这轮要哪些栏目」各推一遍就是三把尺。
	schema := render.DocSchemaOf(tpl.Bytes)
	if !schema.HasShape() {
		// 模板里一个数据引用都没有（或解析不过）⇒ 没有任何形状可约束，模型拿到的骨架就是 `{}`。
		// 烧一次调用问「照这份空格式写点什么」必然换回一份谁也用不上的 JSON；当场停下并点名模板。
		return fail("模板「" + tpl.ID + "」里没有引用任何数据栏目（整份模板找不到 {{.x}} 那种引用，" +
			"或模板语法解析不过），本节点无配套数据可生成：请先在模板里写上引用，或换一份带引用的模板")
	}
	// 要求列表按**这一份模板的顶层键**分流：认得的进判据，认不出的只点名、不生效。
	// 分流住在这一刻而不是配置层，是因为「有哪些栏目」属于那一份模板、不属于节点：
	// 按出厂那 10 枚键分流会把用户上传模板的栏目名整批读成「表外」，那一格配置就静默失效了。
	require, unknown := gateSections(cfg.RequireSectionsRaw, schema.Roots())
	trace.Put("requireSections", strings.Join(require, "、")).
		Put("unknownRequireSections", strings.Join(unknown, "、"))
	// form 把「这一轮的格式」三样同源的东西打包：骨架、顶层键、分流后的要求列表。
	// 提示词与判据都读同一枚，分开传三份参数就等于允许有人拿两份不同的形状说话。
	form := constraintForm{schema: schema, require: require, unknown: unknown}

	evalID := "constraint-" + ctx.Run.ID + "-" + ctx.Node.ID
	evalReq := &agentsvc.AgentRequest{
		Worker:  ctx.Host,
		Session: ctx.Req.Session,
		Model:   ctx.Req.Model,
		Mode:    ctx.Req.Mode,
		Stream:  false,
	}
	evalLS, err := ctx.NewEvalSession(evalReq, evalListener(ctx), evalID)
	if err != nil {
		return fail(err.Error())
	}
	defer evalLS.Close()
	if nc, ok := evalLS.(nodeConfigurable); ok {
		nc.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))
	}

	// 压缩入口：口径交给真正跑这一次生成的 eval 会话，再压「即将进 prompt 的那份上游流程数据」。
	// 只换送进 prompt 的那一份，lastOutput 在判定不通过时仍原样留给下游。
	tr := newNodeCompactionTrace(ctx)
	defer tr.record(ctx)
	tr.attach(evalLS)
	// 待生成的原料与意图节点同一把尺（上游没给东西时回落任务原文，见 intentSource 那段说明）：
	// 本节点紧跟在开始节点后面时，内容通道天生是空的。
	source := tr.flow(ctx, "constraint-compact", intentSource(ctx))

	// ── 生成 + 校验 + 重问：最多 1 + cfg.MaxRepair 次模型调用，每次都在这一手里计数。
	attempts := cfg.MaxRepair + 1
	// 落盘名里那几枚 {点分路径} 就是这一轮要从数据里取走的段名：一份名字都没有占位符时是空清单，
	// 这一轮就不问数据要任何名字（2026-10-25 泛化：命名跟着这一格走，不跟着「是不是简历」走）。
	namePaths := artifactNamePaths(cfg.JSONName, cfg.TemplateName)
	var (
		content    string
		rep        render.DocReport
		segs       map[string]string
		nameIssues []render.Issue
		noteMsg    string
		level      string
		used       int
		noText     bool
	)
	for i := 0; i < attempts; i++ {
		prompt := constraintPrompt(source, form, ctx.Node.WorkSystemPrompt)
		switch {
		case i > 0 && noText:
			prompt = constraintPrompt(source, form, constraintNoTextInstruction)
		case i > 0:
			prompt = constraintRepairPrompt(form, content, rep)
		}
		out, fromModel, err := promptOnce(ctx, evalLS, constraintPhase(i), prompt, "", true)
		if err != nil {
			return fail(err.Error())
		}
		used = i + 1
		if !fromModel {
			// 模型一个字都没吐——最常见的形状是它去调工具了（本格在册的工具有一批，
			// 而这一格要的只是一句 JSON）。此时整轮判死是错的重罚：它明明还能接着答，
			// 而这一死在面板上就是「任务失败」四个字，读不出「它只是先去翻了下文件」。
			// 计入一次尝试并重问，重问时把「这一格不需要工具」说破；最后一次仍不给文本才判死。
			if used < attempts {
				noText = true
				continue
			}
			// 判死：不动内容通道（口径 2），把结论写判定通道 + 账面，让画布决定回炉还是收口。
			return fail("模型连续 " + strconv.Itoa(used) +
				" 次没有给出可校验的文本（最后一次它调用的是工具而不是回答），无法校验")
		}
		noText = false
		content = out
		rep = render.ValidateDocData(extractJSONObject(content))
		if missing := missingRequired(rep, form.require); len(missing) > 0 {
			// 节点级「这一栏必须写出内容」：判据在闸门之外（闸门只管结构），但结论同样进 fatals，
			// 因此重问提示词与面板看到的都是同一份清单，不存在两处各说一半。
			// 这一格就是 2026-10-25 退役那几条简历业务必填的替代品：要哪几栏由画布上说，不由模板种类说。
			for _, k := range missing {
				rep.Fatals = append(rep.Fatals, render.Issue{Path: k, Msg: "这一栏被要求必须有内容，实际是空的"})
			}
		}
		// 每一轮都从这一轮的 JSON 重算这些段名：留着上一轮那一份会拿第 1 轮的名字
		// 去标第 3 轮的数据（两份不同人的交付叠在同一个目录名下，正是这条判据要避免的事）。
		// 2026-10-26 用户裁定：取不到**不再并进 fatals、不再重问**——命名走五级回落链
		// （模型起的 `__fileStem__` → 占位路径的值 → 上传文档名 → 数据第一个文本 → 时间戳），
		// 回落的那几级各过一遍占位字与空值那把尺；「这一栏取不到」只进 note 与账面。
		// 数据校验的判据从此只剩两条：结构闸门 + 画布上点名的 requireSections。
		segs, nameIssues, level = artifactNameSegs(namePaths, artifactStemSources{
			AIStem:    artifactStemOf(rep),
			Texts:     []string{ctx.Task, source},
			DataAt:    rep.StringAt,
			FirstLeaf: rep.FirstStringLeaf,
		})
		var notes []string
		for _, it := range nameIssues {
			notes = append(notes, it.Msg)
		}
		noteMsg = strings.Join(notes, "；")
		if rep.OK() {
			break
		}
	}
	trace.Put("attempts", used).Put("modelBytes", len(content))

	if !rep.OK() {
		// 判死：不动内容通道（口径 2），把结论写判定通道 + 账面，让画布决定回炉还是收口。
		j := &Judgment{Pass: false, Score: 0, Issues: issueLines(rep.FatalsText())}
		ctx.SetLastJudge(j)
		trace.Put("fatals", rep.FatalsText()).Put("notes", rep.NotesText()).
			Put("raw", clipRunes(content, 4000))
		b, _ := json.Marshal(map[string]any{"pass": false, "fatals": rep.Fatals, "attempts": used})
		ctx.NodeRun.JudgeJSON = string(b)
		recordModelConstraint(ctx, trace)
		last := ctx.LastOutputVal()
		ctx.MarkDone(last)
		return last, "passed", nil
	}

	// ── 合格：两份产出同批落盘（数据 + 与之对应的 HTML 模板）
	// 落盘名里写哪条路径就按哪条取值；取不到走回落链（见 artifactNameSegs，2026-10-26）。
	// 闸门过了而段名表是空的，只会是「这一份的落盘名压根没有占位符」，替换是空操作。
	trace.Put("nameSegments", strings.Join(segsInPathOrder(namePaths, segs), "、")).
		Put("namingLevel", level)
	// chosenStem 本轮真正用来命名的那一段（回落链走到底的结果）；没有占位符时是空串。
	chosenStem := ""
	if len(namePaths) > 0 {
		chosenStem = segs[namePaths[0]]
	}
	// 保留键 `__fileStem__` 只服务命名：落盘与递下游之前整键摘掉，交付数据里不许夹带命名元数据
	// （这份字节会原样进 docx/pptx 的按栏导出）。
	dataJSON := removeArtifactStemKey(rep.JSON)
	jsonAbs, err := writeWorkspaceFileRel(dir, expandArtifactPaths(cfg.JSONName, segs), dataJSON)
	if err != nil {
		return fail(err.Error())
	}
	tplAbs, err := writeWorkspaceFileRel(dir, expandArtifactPaths(cfg.TemplateName, segs), tpl.Bytes)
	if err != nil {
		return fail(err.Error())
	}
	recordArtifact(ctx, jsonAbs)
	recordArtifact(ctx, tplAbs)
	// 模型起了主干才落命名边车：下游「渲染并导出」读它把四种交付落进**同一个**目录。
	// 没起时不落——回落链在下游会自己接着往下走，留一份上一轮的旧边车反而会串名。
	if aiStem := artifactStemOf(rep); aiStem != "" {
		if _, err := artifactNameSegment(aiStem, ""); err == nil {
			if err := writeNameSidecar(ctx, jsonAbs, aiStem); err != nil {
				return fail(err.Error())
			}
			trace.Put("fileStem", aiStem)
		}
	}

	// 模板引用到、这份数据整根没写的栏目：**只提醒，不拦路**（2026-10-25 用户裁定）。
	// 这份数据本身就是交付物（docx/pptx 按它出条目），版式暂时不渲那一栏不代表内容该丢；
	// 但不写出来的话，「这一栏渲出是一张空白」在现场就读不出来了——于是进回执、进 note、进账面。
	unfilled := schema.Unfilled(dataJSON)
	for _, k := range unfilled {
		rep.Notes = append(rep.Notes, render.Issue{Path: k,
			Msg: "模板引用了这一栏，而这份数据整栏没写——按这份版式渲出来那一栏是空的"})
	}
	if noteMsg != "" {
		// 命名回落同样只进 note：它不是数据缺陷，是「这一枚路径本轮没用上」的如实告知。
		rep.Notes = append(rep.Notes, render.Issue{Path: "*", Msg: noteMsg})
	}

	out := string(dataJSON)
	ctx.Inject(constraintInjectBlock(tpl, jsonAbs, tplAbs, unfilled, rep, chosenStem))
	ctx.SetLastOutput(out)
	j := &Judgment{Pass: true, Score: 100, Issues: issueLines(rep.NotesText())}
	ctx.SetLastJudge(j)
	trace.Put("filledSections", strings.Join(rep.FilledSections(), "、")).
		Put("templateSections", strings.Join(schema.Roots(), "、")).
		Put("unfilledSections", strings.Join(unfilled, "、")).
		Put("artifacts", jsonAbs+"、"+tplAbs).Put("notes", rep.NotesText()).Put("injected", true)
	b, _ := json.Marshal(map[string]any{"pass": true, "notes": rep.Notes, "theme": tpl.ID,
		"unfilled": unfilled, "attempts": used, "namingLevel": level})
	ctx.NodeRun.JudgeJSON = string(b)
	recordModelConstraint(ctx, trace)
	ctx.MarkDone(out)
	return out, "passed", nil
}

// constraintForm 这一次生成要照的那份形状：模板推出来的骨架与顶层键 + 按顶层键分流后的要求列表。
//
// 三样必须来自**同一次推导**（Execute 里那一次 DocSchemaOf）：提示词教格式、落盘后提醒缺栏、
// 账面报「这轮要哪些栏目」各推一遍就是三把尺。打包成一枚而不是三个参数，正是为了让调用方没法分开传。
type constraintForm struct {
	// schema 由当前那份模板的字节推出来的形状（骨架、顶层键、未填栏目）。
	schema *render.DocSchema
	// require 面板那一格里**被这份模板认出来**的栏目：进判据，空就算 fatal。
	require []string
	// unknown 面板那一格里这份模板没有的名字：只在提示词与账面点名，不参与判据。
	unknown []string
}

// constraintNoTextInstruction 上一轮没给文本时的重问前缀。
//
// 说破两件事：①素材已经在输入里了（它不必去翻文件）；②这一格不需要任何工具。
// 只说「再输出一次 JSON」的话，模型会照着它上一轮的打算再调一次工具——重问就白烧一次。
const constraintNoTextInstruction = "上一轮你没有给出任何文本（很可能去调用工具了）。" +
	"这一格不需要任何工具：素材已经完整地在下面的「输入」里，请直接把它整理成 JSON，不要调用工具。"

// constraintPhase 第几次尝试的日志相位名：第一次叫 model-constraint，重问的那几次带上序号，
// 轨迹里才看得出「这一轮烧了几次、哪一次才谈拢」。
func constraintPhase(i int) string {
	if i == 0 {
		return "model-constraint"
	}
	return "model-constraint-repair-" + strconv.Itoa(i+1)
}

// constraintPrompt 首次生成的提示词：格式骨架与顶层键清单都来自**正在用的那一份模板**
// （render.DocSchemaOf 从模板文本推出），因此「模型照抄的格式」与「校验时比的格式」同源，
// 换一枚模板就换一份骨架，不存在提示词里写着简历格式、模板却是用户上传的那一份。
// extraInstruction 复用节点的系统提示词那一格（workSystemPrompt），可空。
func constraintPrompt(source string, form constraintForm, extraInstruction string) string {
	var sb strings.Builder
	if s := strings.TrimSpace(extraInstruction); s != "" {
		sb.WriteString(s + "\n\n")
	}
	sb.WriteString("请把下面的「输入」整理成一份配套数据，严格照给定的 JSON 格式输出。\n")
	sb.WriteString("输出要求：只输出一行 JSON。不要 ``` 围栏，不要前后解释，不要注释，不要 markdown。\n\n")
	sb.WriteString("格式骨架（键名与层级照抄，值换成输入里的真实内容；某栏没有内容就整栏省略或给空数组）：\n")
	sb.WriteString(form.schema.Skeleton() + "\n\n")
	sb.WriteString("顶层键只允许这些（外加一枚保留键 " + artifactFileStemKey + "，用途见下面「输出文件名」），写错一个字母这一栏就会整段消失：\n")
	sb.WriteString(strings.Join(form.schema.Roots(), " / ") + "\n\n")
	sb.WriteString("硬要求：\n")
	sb.WriteString("- 每一栏都照骨架里那一枚示例值的形状写：文本写字符串、多条并列写成数组、成组的键写成对象；\n")
	sb.WriteString("- 数组里每一项都是对象；一条要点内部不要再嵌数组，多条要点写成该条目里的文本（换行分隔）；\n")
	sb.WriteString("- 输入里没有的信息就不要编，也不要发明骨架之外的键名。\n")
	// 输出文件名在整理成稿这一刻由模型定（2026-10-26 用户裁定）：旧那把尺是「落盘名里的 {basic.name}
	// 取不到就判不合格」，可模板的键名是用户定的（中文键还压根填不进占位符），于是每一份不叫
	// basic.name 的模板都死在同一句上。现在文件名归模型起名，取不到只回落、不判死。
	sb.WriteString("\n输出文件名：请在这份 JSON 的顶层额外写一枚保留键 \"" + artifactFileStemKey +
		"\"，值是这一次交付的文件名主干（不带扩展名、不带目录，也不要出现 / \\ : * ? \" < > |）。\n")
	sb.WriteString("取名按这个优先级，取到你认为最能代表这一份交付的那一个：\n")
	sb.WriteString("① 这份文档是某人的（简历/个人材料）就用他的姓名；② 文档自己的标题或文档名称；" +
		"③ 输入里出现的那份上传文档的原文件名（去掉扩展名）；④ 都没有就照内容起一个简短能认出来的名字。\n")
	sb.WriteString("这一枚键只用于命名：工程侧落盘前会把它整键摘掉，模板永远不会引用它。素材里读不出姓名也不要用「待填写」这类占位字。\n")
	if len(form.require) > 0 {
		sb.WriteString("\n本节点额外要求下列栏目必须写出内容（留空会被判不合格并重问）：\n")
		sb.WriteString("- " + strings.Join(form.require, "、") + "\n")
	}
	if len(form.unknown) > 0 {
		// 不静默丢掉：这一格填错的人以为自己要求生效了，而产出里少了那一栏会被读成「模型没写」。
		sb.WriteString("\n（注意：要求列表里的 " + strings.Join(form.unknown, "、") +
			" 不是当前这份模板的栏目名，这条要求本轮不会被执行——请改成上面那些键名。）\n")
	}
	sb.WriteString("\n输入：\n" + source)
	return sb.String()
}

// constraintRepairPrompt 重问那几轮的提示词：只点名「上一轮哪一格为什么不合格」，
// 并要求其余内容原样保留——让模型重写一遍整份数据会顺手改掉本来合格的那些栏。
func constraintRepairPrompt(form constraintForm, prev string, rep render.DocReport) string {
	var sb strings.Builder
	sb.WriteString("上一轮输出的 JSON 不合格：按模板收下它只会得到一份缺栏目的页面。不合格的地方：\n")
	sb.WriteString(rep.FatalsText() + "\n\n")
	sb.WriteString("请只修正上面这些问题，其余内容原样保留，重新输出**完整**的一份 JSON。\n")
	sb.WriteString("仍然只输出一行：不要 ``` 围栏，不要解释，不要注释。\n\n")
	sb.WriteString("格式骨架（键名与层级照抄）：\n")
	sb.WriteString(form.schema.Skeleton() + "\n\n")
	sb.WriteString("顶层键只允许这些：\n" + strings.Join(form.schema.Roots(), " / ") + "\n\n")
	if len(form.require) > 0 {
		sb.WriteString("必须写出内容的栏目：" + strings.Join(form.require, "、") + "\n\n")
	}
	// 保留键要逐轮点名重申：重问那句是「重新输出完整的一份 JSON」，不带着它模型会顺手丢掉
	// 骨架之外的这一枚，命名就白起了一次。
	sb.WriteString("顶层保留键 \"" + artifactFileStemKey + "\"（这一次交付的文件名主干）照上一轮原样保留，没有点名要改就不改。\n\n")
	sb.WriteString("上一轮的输出：\n" + prev)
	return sb.String()
}

// constraintInjectBlock 投给下一次模型生成的那一份：数据在哪、模板在哪、这轮收下了什么。
//
// 投的是**路径 + 结论**而不是整份 JSON：内容通道里已经有那一份字节，下游若还要喂模型，
// 由渲染/转换节点按文件取；把同一份 JSON 在两条通道上各塞一遍会白吃一倍上下文。
// 模板那一行报的是解析后的出处（内置主题还是本员工上传的那份），回落过就更补一句原值——
// 只说「用的是 classic」会让人以为面板上选的那套生效了。
// unfilled 单列一行而不是混进「扶正」那段：那是「这份版式渲不出这一栏」，与「形状歪但已扶好」
// 是两件事，混在一起读就会把该补的内容当成已经修好了。
func constraintInjectBlock(tpl resumeTemplate, jsonAbs, tplAbs string, unfilled []string, rep render.DocReport, stem string) string {
	var sb strings.Builder
	sb.WriteString("【配套数据已按模板形状校验】" + tpl.Source + "\n")
	if tpl.FallbackFrom != "" {
		sb.WriteString("（面板上选的是「" + tpl.FallbackFrom + "」，这一份在工作目录的模板库里读不到，本轮改用 " +
			tpl.ID + "；要用它请重新上传一次。）\n")
	}
	sb.WriteString("数据文件：" + jsonAbs + "\n")
	sb.WriteString("HTML 模板：" + tplAbs + "\n")
	if stem != "" {
		sb.WriteString("输出文件名主干：" + stem + "（下游「渲染并导出」的交付物与这几份落在同一个目录、用同一个主干）\n")
	}
	if len(unfilled) > 0 {
		sb.WriteString("\n模板引用了、这份数据整栏没写（内容本身仍然有效，只是这份版式渲不出那一栏）：\n- " +
			strings.Join(unfilled, "\n- ") + "\n")
	}
	if n := rep.NotesText(); n != "" {
		sb.WriteString("\n形状歪但已自动扶正的位置（不必重做，如实告知）：\n" + n + "\n")
	}
	sb.WriteString("已收下的栏目：" + strings.Join(rep.FilledSections(), "、"))
	return sb.String()
}

// gateSections 把面板那一格填的栏目名按**这份模板的顶层键**分成两段：认得的进判据、认不出的只点名。
// 大小写与空白在配置层已经统一掉（parseSectionList），这里只比对名字。
// 表外名字不判死：手打错一个字符的代价是「这一条要求没生效」并在提示词与账面各点一次名，
// 而不是整轮失败——但绝不静默丢掉，否则填的人会以为要求生效了。
func gateSections(raw, roots []string) (known, unknown []string) {
	if len(raw) == 0 {
		return nil, nil
	}
	in := map[string]bool{}
	for _, r := range roots {
		in[r] = true
	}
	for _, name := range raw {
		if in[name] {
			known = append(known, name)
			continue
		}
		unknown = append(unknown, name)
	}
	return known, unknown
}

// missingRequired 本节点额外要求的栏目里，哪些在这份数据上是空的。
// 「有没有内容」这条判据住在 render.DocReport 那把尺里（与闸门同源），节点只点名要问哪几栏。
func missingRequired(rep render.DocReport, require []string) []string {
	if len(require) == 0 {
		return nil
	}
	var out []string
	for _, k := range require {
		if rep.SectionEmpty(k) {
			out = append(out, k)
		}
	}
	return out
}

// extractJSONObject 从模型正文里取出那一份 JSON 对象：先剥 ``` 围栏，再取第一枚 { 到最后一枚 }。
//
// 为什么不能直接拿整段正文去解析：模型最常见的两种「对但歪」是裹围栏与在 JSON 前后各加一句
// 说明（「好的，这是简历：{...}」）。这两种都是**同一份数据**，判死再重问一次要花钱，
// 而按括号取出来的那段本来就正是它想交的东西。真取不出对象时原样返回，让判据去说「不是合法 JSON」。
func extractJSONObject(content string) []byte {
	s := strings.TrimSpace(content)
	if s == "" {
		return nil
	}
	if strings.Contains(s, "```") {
		s = strings.ReplaceAll(s, "```json", "```")
		s = strings.ReplaceAll(s, "```JSON", "```")
		seg := strings.Split(s, "```")
		if len(seg) >= 2 {
			// 取围栏里最长的那一段（模型偶尔在围栏前后各写一句说明，段数因此不止两段）。
			best := ""
			for _, part := range seg {
				if len(strings.TrimSpace(part)) > len(strings.TrimSpace(best)) {
					best = part
				}
			}
			s = strings.TrimSpace(best)
		}
	}
	first, last := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if first < 0 || last <= first {
		return []byte(s)
	}
	return []byte(s[first : last+1])
}

// issueLines 把「- 路径：说明」那种多行文本拆成 issues 列表（判定通道与面板按条显示，不是一整段）。
func issueLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
		if l == "" {
			continue
		}
		out = append(out, l)
	}
	return out
}

// recordModelConstraint 把本次读数的账面并进 node_run.response_json（节点执行明细那一屏读它）。
func recordModelConstraint(ctx *NodeContext, trace jsonx.Object) {
	if ctx == nil || trace == nil {
		return
	}
	mergeNodeRunResponse(ctx, jsonx.NewObject().Put("modelConstraint", trace))
}
