package dao

// 简历类出厂画布（resume-template）的常量与种子图，单独成件与 templates_word.go
// 同一条理由：templates.go 已逼近单文件上限 1,000 行（src/internal/web/repo_size_fence_test.go:29），
// 这一族的 LoopType 常量也随种子函数落在这里，避免再把 templates.go 推过线。
//
// 这里只加展示条目、IsValidLoopType 与 SeedTemplateGraph 的 case 三处接线；常量与种子函数同文件。
const (
	// LoopTypeResumeTpl 整理成稿渲染输出：素材整理成回复正文（不写文件）→「模型调用约束」只交一份
	// 合模板契约的配套数据 JSON（不合格带逐条原因重问，合格才落盘并同批交出主题模板）→
	// 「渲染并导出」用 stdlib html/template 渲出网页文档，就地转出 pdf/docx/pptx → 结束。
	// 没有验收环节：模型在这里不手写 HTML、也不自己拼 JSON。
	//
	// 交付物一律**按这一次交付的名字分目录**（2026-10-26 用户裁定）：那个名字由「模型调用约束」那一格
	// 在整理成稿这一刻起好（回落链：姓名 → 文档名称 → 上传文档的原文件名 → 据内容起一个），
	// 工作目录下以它建一层子目录，数据、模板、四种交付都落在里面。名字写在两枚节点的 workConfig 里
	// （jsonName / templateName / htmlName 三格各带 {__fileStem__}），改形状改一处就够。
	// 旧那三格写的是 {basic.name}：那一枚路径取不到值时整条交付会被判死，而模板的键名是用户定的。
	LoopTypeResumeTpl = "resume-template"
)

// ─────────────────────────────────────────────────────────── 简历模板助手（resume-template）

// ResumeTplDraftToolNames 环节一 [思考（整理简历素材）] 的工具白名单。
//
// 这一格的活只有一件：把散在对话与工作目录里的素材读全，然后**把整理结果写在回复正文里**
// （下一格「模型调用约束」吃的就是上游写进内容通道的那段文本）。
//
// 为什么这份名单**没有 write_file**（与 resume-doc 那份成稿名单的唯一差别）：本张画布里
// 配套数据 JSON 的唯一写者是「模型调用约束」那一格——它把模型吐出的那份 JSON 先按模板契约校验，
// 合格才落盘（文件名就是节点配置里的 jsonName）。给成稿环 write_file，盘上就会有两份
// 同名数据：成稿那一轮写一份「模型自己拼的」，约束那一轮覆盖一份「被校验过的」，
// 而下游渲染只认清单里最后那一份——前一份白落盘，还多一条谁也没读的输出。
//
// 名单里每一个名字都必须真的注册在工具表上，由 services 包的 TestSeedResumeTemplateCanvas
// 逐枚核对（写错一个名字 = 那格能力静默消失，不会有任何报错）。
var ResumeTplDraftToolNames = []string{
	// 先看工作目录里有哪些素材
	"list_dir",
	// 读文本类素材（.md / .txt / .json）
	"read_file",
	// 读 Word / docx 旧简历（doc_read 走 docproc；PDF 不在其内）
	"doc_read",
	// 读老版 .doc 与 .pptx 之类 docproc 认得的载体
	"doc_extract_text",
	// PDF：附件上传已自动内联正文；此工具用于读取工作区路径下的 PDF
	"pdf_to_markdown",
}

// maxResumeTplDraftRounds 环节一（思考↔工具(读素材))）的轮数上限。
//
// 上限 3 轮（与已下线的 resume-doc 画布同档）：成稿那一环上没有判定节点，「模型每轮都交一枚只读一个文件的调用」
// 时 toolcalls:any 这条边永远命中，画布就一路转到撞上全局节点执行上限。
// 兜底边（「成稿轮数达上限 → 约束生成」）必须排在 toolcalls 之前，否则被永久遮蔽。
const maxResumeTplDraftRounds = 3

// resumeTplDraftPrompt 环节一 [思考（整理简历素材）] 的系统提示词。
//
// 本张画布的 resume.json 由「模型调用约束」那一格落盘，这一格不碰文件、不写 JSON，
// 所以真正的交付物是**回复正文里那段整理好的素材**——它是下一格的输入（内容通道），
// 「只说一句我整理好了」会让下一格拿到一句空话，而不是内容。
//
// 2026-10-25 用户裁定「基本信息 / 教育经历 / 工作经历 / 项目 / 证书 这种信息默认从文档结构中抽取，
// 不要写死」，这一格就此**不再点名任何栏目**：旧那一份「字段名字典」（basic/experience/projects/
// certificates/publications/customData/skillContent/selfEvaluationContent）整块换成一条口径
// ——「照素材自己的结构列，栏目名用素材里的叫法」。为什么承重的是这一格而不是下一格：
// 下一格的键清单是从**用户选中的那一份模板**现推的（render.DocSchemaOf），这一格若还按简历那套归类，
// 「床带数据推入」这类栏目在它这里就被压成了「工作经历」，下一格再照模板的键去问，
// 模型只能凭记忆重打一遍——栏目名对不上、内容也走样，而每一步回执都是绿的。
const resumeTplDraftPrompt = "你是模板文档助手的第一格，只做素材的收拢与整理。" +
	"素材可能是对话里口述的内容，也可能是工作目录里的旧文档：先 list_dir 看有哪些文件，" +
	"再用 read_file（.md/.txt/.json）、doc_read（.docx）、doc_extract_text（.doc/.pptx）把内容读出来；" +
	"PDF 旧文档若以附件上传会自动内联正文、直接基于正文处理即可，若落在工作区文件里可用 pdf_to_markdown 工具转成 Markdown 再读（不要用 doc_read 读 PDF）。" +
	"读完之后，把整理结果**写在回复正文里**（下一格读的就是你这段回复，它拿不到你去读过的文件）。" +
	"分条的口径只有一条：**照素材自己的结构列，栏目名用素材里的叫法**——文档里那一节叫什么就照那个叫法写" +
	"（叫「床带数据推入」就写「床带数据推入」，不许换成「工作经历」这类你熟悉的叫法）；" +
	"每一节用 `栏目名：` 起头，节里的条目逐行以 `- ` 开头，条目里的字段写成 `字段名：值`；" +
	"素材里没有的栏目整条不写。" +
	"这张画布不预设栏目清单：下一格会拿**你选的那份模板自己声明的那几栏**逐条要值，" +
	"栏目名照原样留着它对得上；模板里没有的那几栏它自己会合并或舍掉，不用你在这一格替它预先归类。" +
	"素材里那枚「这篇文档叫什么」或「这是谁的」（标题、姓名）单独留成一栏，别并进别的栏目——" +
	"下一格就是拿它给这一次交付**起输出文件名**的（文件名主干按「姓名 → 文档名称 → 上传文档的原文件名 → 据内容起一个」这个次序取）。" +
	"三条硬规矩：① 只写素材里有的事实——素材没给的字段一律不写，绝不许替用户补姓名、公司、职位、时间、学历与技能；" +
	"② 日期统一写成 YYYY/MM，带时间轴的栏目按时间倒序，每条的具体产出分条列出（不是一句职责描述）；" +
	"③ 不要写文件、不要输出 JSON、不要 HTML——结构化与落盘归下一格，你只负责把素材整理成一份列全的文本。" +
	"素材不足时按已有信息先交一版、缺的栏目如实不写，不要停下来追问；" +
	"不要用「我将会」「我可以帮你」代替真实内容。"

// seedResumeTemplate 简历模板助手：成稿（思考↔工具）→ 约束生成（合模板 JSON）→ 渲染并导出 → 结束。
//
// 拓扑是**两个环节、7 节点 / 7 边**（2026-10-21 用户裁定两件事：① 交付侧由工程侧负责；
// ② 「模板渲染」与「文档转换」合并成一枚「渲染并导出」，画布少一格、少一条边）。
//
//	环节一（成稿）：思考（整理简历素材） ↔ 工具（读素材）——只把素材整理进回复正文，不写任何文件；
//	环节二（渲染输出）：约束生成（模型调用约束）→ 渲染并导出（渲网页简历 + 就地转 pdf/docx/pptx）→ 结束。
//
// 与合并前（10 节点）的共同点：**模型不再手写 HTML、也不再自己拼 JSON**。
// 排版由工程侧预先写好的 9 套主题负责，数据契约由 render 包的反射判据负责，
// 三种交付格式由 export 包的三条出口负责，模型在这里只负责「把素材说全」和「按契约填值」。
//
// 三处承重形状：
//   - 收敛兜底（count 规则）必须排在 toolcalls:any 之前，否则被永久遮蔽，上限形同虚设；
//   - 成稿环的 [工具] 出边回到 [思考]，交付那一串是一条直链（约束 → 渲染并导出 → 结束）：
//     两枚都不请求工具调用，所以画布上不需要 [执行工具] 接住任何东西；
//   - 没有「验收」环节：本张画布交付物由工程侧负责、模型不手写 HTML 也不自己拼 JSON，
//     因此去掉了判定/回炉节点（2026-10-23 用户裁定「不需要验证」）。
//
// 「约束生成」判不通过时那一格**不写内容通道**，紧随其后的 [渲染并导出] 就以 error 收尾并点名
// 「本节点要的是上游那份配套数据 JSON（模型调用约束节点判它不合格时不会写这一格）」——整轮当场可见地失败，
// 而不是悄悄渲出一张空白页再让验收去猜。落盘名取不到值**不在失败那一档**（2026-10-26 用户裁定）：
// 两枚节点都走同一条回落链取名，把回落那一级写进判定与账面。
func seedResumeTemplate(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)

	// ── 环节一：成稿（思考 ↔ 工具，只读素材、把整理结果写进回复） ──
	think1 := newLoopNode(workerID, LoopNodeModel, "思考（整理简历素材）", 2)
	think1.WorkRole = "简历模板助手"
	think1.WorkSystemPrompt = resumeTplDraftPrompt
	think1.WorkConfigJSON = toolWhitelistWorkConfig(ResumeTplDraftToolNames)
	wc.Apply(think1)

	bDraft := newLoopNode(workerID, LoopNodeBranch, "成稿分流", 3)
	wc.Apply(bDraft)

	toolsDraft := newLoopNode(workerID, LoopNodeTools, "工具（读素材）", 4)
	wc.Apply(toolsDraft)

	// ── 环节二：渲染输出（约束生成 → 渲染并导出 → 结束） ──
	// 两枚都不带工具白名单：约束那一格在独立评估会话上只吐一份 JSON，渲染并导出一次模型都不调。
	//
	// 约束那一格的 workConfig 只写**文件名**。`{__fileStem__}` 是保留键那一枚占位符：
	// 值由「约束生成」那一格让模型在整理成稿这一刻按回落链起好（姓名 → 文档名称 → 上传文档名 → 据内容起一个），
	// 出厂形状即「工作目录下按这一次交付的名字建一层子目录，数据落进去」。
	// 2026-10-26 用户裁定：旧的 `{basic.name}` 不再出厂自带——那份路径取不到值时整条交付会被判死，
	// 而模板的键名是用户定的（中文键更是压根填不进占位符）。存量画布上仍写 `{basic.name}` 的照旧能用：
	// 取不到就回落到模型起的那个名字，不再判死。
	mc := newLoopNode(workerID, LoopNodeModelConstraint, "约束生成（合模板 JSON）", 5)
	mc.WorkRole = "简历模板助手"
	mc.WorkConfigJSON = `{"jsonName":"{__fileStem__}/{__fileStem__}.json","templateName":"{__fileStem__}/{__fileStem__}-template.html"}`
	wc.Apply(mc)

	// 渲染并导出：交付物落进上游那一次起好的目录，三种格式与它同目录、同主干
	// （baseName 那一格已随合并取消，主干恒等于 htmlName 去扩展名）。
	// formats 留空＝三种全出（export 那侧的语义），画布不替用户预定「只出两份」。
	render := newLoopNode(workerID, LoopNodeTemplateRender, "渲染并导出简历", 6)
	render.WorkConfigJSON = `{"htmlName":"{__fileStem__}/{__fileStem__}.html"}`
	wc.Apply(render)

	end := newLoopNode(workerID, LoopNodeEnd, "结束", 7)
	if err := creates(nodes, start, think1, bDraft, toolsDraft, mc, render, end); err != nil {
		return err
	}

	// 环节一的分流规则按「目标出边」求值，顺序与出边 seq 一一对应：
	//   ① 成稿轮数达上限 → mc：**必须排第一**，否则被 toolcalls:any 永久遮蔽，上限形同虚设；
	//   ② 有工具调用 → toolsDraft：读素材的调用优先执行；
	//   default → mc：这一轮不再要工具了（素材已经整理进回复），交给约束生成。
	if err := setCond(nodes, bDraft, mc.ID,
		map[string]any{"type": "count", "of": "exec", "node": think1.ID, "op": "ge", "max": maxResumeTplDraftRounds, "to": mc.ID},
		map[string]any{"type": "toolcalls", "when": "any", "to": toolsDraft.ID},
	); err != nil {
		return err
	}

	return link(edges, workerID,
		tplEdge{start, think1, 1},
		tplEdge{think1, bDraft, 1},
		// 出边 seq 即求值顺序：mc(1，轮数兜底与「不再要工具」的共同出口) → toolsDraft(2)。
		tplEdge{bDraft, mc, 1},
		tplEdge{bDraft, toolsDraft, 2},
		// 环节一的回环边：工具执行完回到 [思考（整理简历素材）] 再想下一轮。
		tplEdge{toolsDraft, think1, 1},
		// 环节二的直链：约束合格才写内容通道，渲染并导出才拿得到 JSON，它落下的四种交付进产物清单。
		tplEdge{mc, render, 1},
		// 渲染并导出那一格落下的交付进产物清单，本张画布没有验收环节，直接结束。
		tplEdge{render, end, 1},
	)
}
