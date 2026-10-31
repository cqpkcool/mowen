package dao

// 出厂画布「Word 文档助理」的种子图。单独一个文件的理由与 templates_ps.go 同一条：
// templates.go 已 991 行、单文件上限 1,000 行（src/internal/web/repo_size_fence_test.go:29），
// 这里只加常量、展示条目、IsValidLoopType 与 SeedTemplateGraph 的 case 四处接线。
//
// 这张画布买的不是「换个提示词」。六枚文档工具（doc_read / doc_write / doc_patch /
// word_edit / word_format / word_typeset）在标准循环里同样能调，但没有任何一格会去核对：
//   - 交付物是不是磁盘上真的 .docx（模型习惯回一份「排版方案 + Markdown 草稿」）；
//   - 样式是不是走**命名样式**（逐段硬设字号字体也能「看着对」，但用户在 Word 里改一处不会全变，
//     而「设计一套样式」正是这类需求的本职）；
//   - 工具回执里的 skipped 是不是被处理掉（align 写成 justify、highlight 写任意十六进制这类
//     不合 OOXML 记法的字段是**整条跳过并给原因**，不读就等于改了个寂寞，且不报错）。
// 这三条都做成 judge 节点的评审标准，判负带 issues 回炉，出厂即带这条闭环。
//
// 拓扑是**两个循环**（2026-10-20 用户裁定）：
//
//	循环一（写文档）：思考（写文档） ↔ 工具（写 word 文档）——只把内容落成 .docx，不碰样式；
//	循环二（排版）：思考（按模板排版） → 工具（按照模板排版） → 校验排版 →（判负）回思考。
//
// 两个循环之间那一格是 [word 样式加载]：它把命名样式投进上下文，所以「照模板排版」这件事
// 只在内容已经落盘之后才开始——先写后排版，换一份模板重跑的就是后一半，内容不用重写。

// WordDocDefaultToolNames 两枚思考节点的文档工具白名单（只有播种这一个读者）。
//
// 为什么是白名单而不是全量：给了 write_file / create_files，模型就会用「写一段 HTML 改名成
// .docx」代替真实工具调用——那种文件 Word 打不开，且画布上再没有一格能发现；给了
// run_terminal_cmd 同理（它会去 pip 装一个 python-docx 自己写）。名单里每一个名字都必须
// 真的注册在工具表上，这条由 services 包的 TestSeedWordDocCanvas 逐个核对
// （写错一个名字 = 那格能力静默消失，不会有任何报错）。
//
// 为什么不给 doc_patch：它与 word_edit 是同一件事的两条路，而 word_edit 一趟里能同时带
// 段落/字符补丁与插删段；两条都留着会让模型在两次调用之间来回换，锚点位移的账就更难对。
//
// 为什么两枚思考节点共用同一份名单而不是「写文档只给 doc_write、排版只给 word_*」：
// 分段的形状由两格的提示词分工（写文档那格明写「样式与版式归下一格」），而不是靠剥掉工具逼出来。
// 真按格剥工具的话，写文档那一轮想先 doc_read 看一眼现状（文件已经在了要不要重写）就没有出口，
// 排版那一轮发现内容缺一块也不能补写——两端各自缺一格，缺的还都是**同名工具**，
// 而白名单剥掉的后果是没有报错、只有能力静默消失。
var WordDocDefaultToolNames = []string{
	// 读结构：锚点 p:N 的唯一来源，也是每轮动手前的「先看现状」
	"doc_read",
	// 新建 .docx 的唯一出口（wordproc 整族只能改，不能从零造一份文件）
	"doc_write",
	// 结构族：换字 / 插段 / 删段 / 插分页符
	"word_edit",
	// 样式族：字与段的直接格式，以及把段落挂到命名样式上（para.style_id）
	"word_format",
	// 版式族：页面设置、文档默认值、命名样式（styles 表）——「设计一套样式」的那格能力
	"word_typeset",
	// 找文件：工作目录里有哪些 .docx，只有列目录能回答
	"list_dir",
}

// maxWordRevisionRounds 校验排版判负后的回炉上限，与 Reflexion / PS 设计师同档（3 轮）。
//
// 为什么必须有限：需求本身做不到的时候（例如要页眉页脚里的具体内容，这一层没有那条路），
// judge 会一路判负，model↔judge 对撞只能靠这条上限收敛。
const maxWordRevisionRounds = 3

// maxWordWriteRounds 循环一（思考↔工具(写 word 文档)）的轮数上限，与回炉上限同档。
//
// 为什么这一格也要有上限：写文档那一环上没有判定节点，「模型每轮都交一枚改不到交付物的调用」
// （例如反复 list_dir）时，toolcalls:any 这条边永远命中，画布就一路转到撞上全局节点执行上限——
// 那时候整轮以 limit 收尾，用户看到的是「这个 worker 转个不停、既不结束也不交东西」。
// 兜底边（「写文档轮数达上限 → 样式加载」）必须排在 toolcalls 之前，否则被它永久遮蔽。
const maxWordWriteRounds = 3

// wordDocWritePrompt [思考（写文档）] 节点的系统提示词：这一格只负责把内容落进 .docx。
//
// 与下一格的分工是这张画布的形状本身，两句话各管一头：
//   - 「不要在这一步设字号字体」：样式归 [思考（按模板排版）]，那里才有 [word 样式加载] 投进来的
//     那份命名样式表；在这一格刷格式，等于排版那一轮要在别人硬设过的段落上再挂一次样式；
//   - 「已经写出来了就收手」：doc_write 是覆盖式新建，重跑一次就把上一轮的内容抹掉。
const wordDocWritePrompt = "你是 Word 文档助理，现在只做一件事：把任务里给定的内容写进工作目录里真实存在的 .docx 文件。" +
	"本次任务文本里已包含【用户提问】与【回答内容】两块，把它们分别写进文档：提问与回答各自成块，必要时加封面与目录。" +
	"新建文档只有 doc_write 一条路（由 Markdown 生成 .docx）；文件已经写出来了就收手，不要重复新建（重跑会把已有内容抹掉）。" +
	"不要在这一步设字号、字体、对齐与行距，也不要定样式——样式与版式归下一格，你先保证内容齐全、结构清楚。" +
	"目录就是 Markdown 里单独一行的 [TOC]，它会落成一枚 Word 真目录域，页码由 Word 在「引用 ▸ 更新目录」时填，" +
	"不要在正文里手写条目与页码。" +
	"封面也走 doc_write：Markdown 开头依次放主标题（一行 # ）、副标题、日期这三段，正文从它们之后写；" +
	"封面与正文之间要隔一整页的话，用 word_edit 在正文首段前插 break=page。" +
	"需求含糊时按中文文档常规先写一版并写明假设，不要停下来提问；" +
	"不要用「我将会」「我可以帮你」代替真实产出。"

// wordDocTypesetPrompt [思考（按模板排版）] 节点的系统提示词。
//
// 每一句各对应一个真实失败模式，取值与参数名一律照抄 tool/impl/word_fields.go 的字段字典
// （提示词里写错一个参数名，模型就照着写错，回执把它当非法键拒掉，而它以为自己已经设过了）：
//   - 「锚点会位移」：插删段之后 p:N 整体错位，沿用旧锚点就是改错另一段，且不报错；
//   - 「命名样式」：这条是这张画布区别于标准循环的本职承诺；
//   - 「中文字体有两枚」：只设 font 时中文形状根本不变，混排文档最常见的假成功；
//   - 「做不到的别绕」：表格样式、页眉页脚内容、页码统计都不在写侧能力里；目录（[TOC]）与封面（三段+分页）有出口。
//
// 开头那一句「先 doc_read 看现状」是两循环形状带出来的：文档由上一格写出来了，
// 这一格是**改**而不是**造**，文档不存在时才回头用 doc_write 补。
const wordDocTypesetPrompt = "文档已经由上一格写进工作目录了：先 doc_read 看一眼现状再动手，不要重新新建一份（只有文档不存在时才用 doc_write 补写）。" +
	"你是 Word 文档助理，负责把这份 .docx 按指定的命名样式排版，不是排版方案文字。" +
	"本次任务文本里已包含【用户提问】与【回答内容】两块，它们在文档里应当各自成块：提问用提问样式、回答用回答样式。" +
	"动手前先 doc_read 拿带 <!--p:N--> 锚点的结构；只要本轮插过或删过段落，锚点就整体位移，" +
	"下一次改动之前必须重新 doc_read，不要沿用上一轮的编号（old_text 与文档现状不符时整次调用一条都不落盘）。" +
	"新建文档只有 doc_write 一条路（由 Markdown 生成 .docx）；换文字、插段、删段用 word_edit；" +
	"改字与段的直接格式用 word_format；纸张、四边距、分栏、文档网格、文档默认值和命名样式用 word_typeset。" +
	"样式要走命名样式：先用 word_typeset 的 styles 一次定义好提问、回答、正文等样式（给出 id，" +
	"以及各自的字体、字号、行距、缩进、颜色），再用 word_format 的 para.style_id 把它们挂到段落上；" +
	"不要通篇逐段硬设 size_pt 与 font——那样用户在 Word 里改一处不会全变。" +
	"中文文档的字体是两枚：char.font 只管西文，中文要另写 char.font_east_asia，只设 font 时中文字形不变。" +
	"取值只认 OOXML 的记法：两端对齐是 both 不是 justify，highlight 只能从固定色表里选，" +
	"line_rule 与 line_value 必须一起给；被跳过的字段会在回执里点名原因，逐条改掉再走一轮。" +
	"目录走 doc_write：把单独一行的 [TOC] 写进 Markdown，它会落成一枚 Word 真目录域——" +
	"页码由 Word 在「引用 ▸ 更新目录」时填，这一层不排版面也不猜页码，所以不要在正文里手写条目和页码。" +
	"封面也走 doc_write：Markdown 开头依次放主标题（一行 # ）、副标题、日期这三段，正文从它们之后写；" +
	"封面与正文之间要隔一整页，就用 word_edit 在封面之后的第一块内容（目录或正文首段）前插 break=page，或给那一段设 para.page_break_before。" +
	"这一层不画背景图也不排版式封面：封面的形状就是那三段加一次分页，别承诺图形化的封面页。" +
	"这一层做不到的事不要承诺也不要绕道：表格样式、页眉页脚内容、全文页码统计都不在能力内，" +
	"其余做不到的如实说明限制，不要拿别的工具绕过去做。" +
	"每轮都要交代：动了哪个文件的哪几段、回执里 skipped 与 warnings 逐条写了什么、问题处理了没有；" +
	"需求含糊时按中文文档常规先做一版并写明假设，不要停下来提问；" +
	"不要用「我将会」「我可以帮你」代替真实产出。"

// wordDocJudgePrompt [校验排版] 节点的评审标准。
//
// 措辞会被 nodes/judgment.go 的 judgePrompt 原话当作「评审标准」递进去，那句提示词明确要求
// 「不要自行追加或替换标准」，所以这四条就是判定的全部依据——写宽了会把「只交了一份方案」判成通过。
const wordDocJudgePrompt = "按下面四条验收上方的 Word 文档交付，四条全满足才 pass，任一不满足判 fail：\n" +
	"① 有工具回执证明 .docx 真的落盘（回执里有文件路径，且之后的 doc_read 能读回内容），" +
	"而不是只给出排版方案、样式说明或 Markdown 草稿；\n" +
	"② 样式走的是命名样式：word_typeset 的 styles 里定义过样式 id，且段落用 style_id 引用它；" +
	"通篇只见到逐段硬设字号字体、styles 一条都没定义，判 fail（需求明说要单点改格式时除外）；\n" +
	"③ 问答结构清晰：文档里「提问」与「回答」分块明确，各自用了指定的命名样式；需求要封面/标题页时，" +
	"首页只有主标题、副标题、日期这三段，目录与正文都从第二页起，且封面之后那一次分页要真的落在回执里" +
	"（word_edit 的 break=page 或 para.page_break_before）；需求没要求封面时这一条不查，不要因为文档缺封面判 fail；\n" +
	"④ 工具回执里每一条 skipped 与 warning 都在后续动作里被处理掉，或被明确说明为可接受；" +
	"凡对表格样式、页眉页脚内容、全文页码统计这几项**这一层做不到**的东西声称已完成的，判 fail；\n" +
	"文档里要有目录时，它必须是 doc_write 的 [TOC] 那一路落出来的域——手写条目或我们替 Word 猜的页码判 fail。\n" +
	"判 fail 时在 issues 里点名是第几条、缺什么、下一步该调哪个工具补。" +
	"不要评判回复的篇幅、措辞或是否展开说明。"

// seedWordDoc 两个循环：
//
//	start → think1(思考·写文档) → b1(写文档分流){ 轮数达上限→tpl / 有工具调用→tools1→回 think1 / 无调用→tpl }
//	      → tpl(word 样式加载) → think2(思考·按模板排版) →{ 有工具调用→tools2 / 无调用→ } review(校验排版)
//	      → b2(排版验收分流){ 连败达上限→end / 判负未满上限→think2 / 通过→end }
//
// 10 节点 / 12 边。
//
// 这张画布的本职已从「按模板从零排版一份报告」改为「把用户给定的提问与回答按指定命名样式
// 排成工作目录里的 .docx」：任务的【用户提问】与【回答内容】是待排版的数据，落进 user 消息通道；
// 「指定样式」来自 [word 样式加载] 节点内嵌的那份快照（命名样式 id 经 Inject 进模型上下文）。
// 两段提示词与验收四条都已按这个新本职重写。
//
// 为什么拆成两个循环而不是一个（2026-10-20 用户裁定）：写文档与排版是两件事，各自都要「看回执→
// 改下一轮」的机会。合成一个循环时，模型在同一轮里既新建内容又刷格式，锚点位移与 skipped 回执
// 混在一起，judge 判负时说的「第几条」指不到具体那一次调用；拆开之后判负回炉的是排版那一环，
// 已经写好的内容不被重跑抹掉（doc_write 是覆盖式新建，重跑一次就没了）。
//
// [word 样式加载] 排在两循环之间，为的是这张画布的本职：交付件要按**指定的命名样式**排版。
// 没有这一格，模型手里只有 wordDocTypesetPrompt 里那句抽象的「样式要走命名样式」，
// 它会自己发明一套标题字号——那正是提示词想拦住的事，而拦不住的原因是没有事实来源。
// 这一格走的是 inject 通道（不是 last_output）：模型只把待投递的话拼进下一次生成，
// 口径见 nodes/word_template.go 头上承重口径 1。
//
// 播种带上 missingTemplate=skip：新建的员工工作目录里通常还没有 .docx，配成缺省的报死会让
// 这张出厂画布一跑就整轮判失败，症状是「预设画布直接不能用」。跳过那一档仍然往下投一句
// 「本轮没有模板」，所以模型不会静默地按自己的品味排——它看得见自己此刻没有模板可照。
// 这一格的键名与 nodes 侧的白名单是两份字符串（dao 不能反向 import nodes，会成环），
// 键名漂了的后果由 services 那条引擎级 e2e 兜住：夹具的工作目录里没有 .docx，
// 键一漂这一格就改回报死，整轮 status=error，那条用例必红。
func seedWordDoc(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)

	// ── 循环一：写文档（思考 ↔ 工具） ──
	think1 := newLoopNode(workerID, LoopNodeModel, "思考（写文档）", 2)
	think1.WorkRole = "Word 文档助理"
	think1.WorkSystemPrompt = wordDocWritePrompt
	think1.WorkConfigJSON = toolWhitelistWorkConfig(WordDocDefaultToolNames)
	wc.Apply(think1)

	bWrite := newLoopNode(workerID, LoopNodeBranch, "写文档分流", 3)
	wc.Apply(bWrite)

	toolsWrite := newLoopNode(workerID, LoopNodeTools, "工具（写 word 文档）", 4)
	wc.Apply(toolsWrite)

	// ── 两循环之间：把命名样式投进上下文 ──
	tpl := newLoopNode(workerID, LoopNodeWordTemplate, "word 样式加载", 5)
	tpl.WorkConfigJSON = `{"missingTemplate":"skip"}`

	// ── 循环二：按模板排版（思考 → 工具 → 校验 → 判负回炉） ──
	think2 := newLoopNode(workerID, LoopNodeModel, "思考（按模板排版）", 6)
	think2.WorkRole = "Word 文档助理"
	think2.WorkSystemPrompt = wordDocTypesetPrompt
	think2.WorkConfigJSON = toolWhitelistWorkConfig(WordDocDefaultToolNames)
	wc.Apply(think2)

	toolsTypeset := newLoopNode(workerID, LoopNodeTools, "工具（按照模板排版）", 7)
	wc.Apply(toolsTypeset)

	review := newLoopNode(workerID, LoopNodeJudge, "校验排版", 8)
	review.WorkSystemPrompt = wordDocJudgePrompt
	wc.Apply(review)

	bReview := newLoopNode(workerID, LoopNodeBranch, "排版验收分流", 9)
	wc.Apply(bReview)

	end := newLoopNode(workerID, LoopNodeEnd, "结束", 10)
	if err := creates(nodes, start, think1, bWrite, toolsWrite, tpl,
		think2, toolsTypeset, review, bReview, end); err != nil {
		return err
	}

	// 循环一的分流规则按「目标出边」求值，顺序与出边 seq 一一对应：
	//   ① 写文档轮数达上限 → tpl：**必须排第一**，否则被 toolcalls:any 永久遮蔽，上限形同虚设；
	//   ② 有工具调用 → toolsWrite：调用优先执行；
	//   default → tpl：这一轮不再要工具了（文档已经写出来），交给样式加载。
	if err := setCond(nodes, bWrite, tpl.ID,
		map[string]any{"type": "count", "of": "exec", "node": think1.ID, "op": "ge", "max": maxWordWriteRounds, "to": tpl.ID},
		map[string]any{"type": "toolcalls", "when": "any", "to": toolsWrite.ID},
	); err != nil {
		return err
	}

	// 循环二的分流：连败达上限的收敛兜底同样排第一；判负未满上限回到 [思考（按模板排版）]，
	// judge 的 issues 经 Reflexion 通道注入下一轮提示词；default → end（校验通过即收尾）。
	//
	// 这里**没有** toolcalls 那条边：循环二里 [工具（按照模板排版）] 排在校验**之前**，
	// 调用在这一格就已经落地了，分流再指回它只会把同一批调用执行第二遍。
	if err := setCond(nodes, bReview, end.ID,
		map[string]any{"type": "count", "of": "attempts", "node": review.ID, "verdict": "fail", "op": "ge", "max": maxWordRevisionRounds, "to": end.ID},
		map[string]any{"type": "count", "of": "attempts", "node": review.ID, "verdict": "fail", "op": "lt", "max": maxWordRevisionRounds, "to": think2.ID},
	); err != nil {
		return err
	}

	return link(edges, workerID,
		tplEdge{start, think1, 1},
		tplEdge{think1, bWrite, 1},
		// 出边 seq 即求值顺序：tpl(1，轮数兜底与「不再要工具」的共同出口) → toolsWrite(2)。
		tplEdge{bWrite, tpl, 1},
		tplEdge{bWrite, toolsWrite, 2},
		// 循环一的回环边：工具执行完回到 [思考（写文档）] 再想下一轮。
		tplEdge{toolsWrite, think1, 1},
		tplEdge{tpl, think2, 1},
		// 循环二的两条出边：有工具调用走 [工具（按照模板排版）]，没调用**直达** [校验排版]。
		// 第二条不是冗余边——引擎的选边逻辑（services/engine_testnode.go 的 routeNextNode）
		// 在「model 这一轮没有产出工具调用」时会把指向 tools 节点的出边整条丢掉。
		// 少了这条直连边，模型一句「排版好了」不带调用就会让整轮在思考那一格收尾：
		// 校验一次都不跑、run 还是 done，用户拿到的是「自说自话通过了」。
		tplEdge{think2, toolsTypeset, 1},
		tplEdge{think2, review, 2},
		tplEdge{toolsTypeset, review, 1},
		tplEdge{review, bReview, 1},
		// 出边 seq 即求值顺序：end(1，连败达上限的收敛兜底，也是通过的出口) → think2(2，判负回炉)。
		tplEdge{bReview, end, 1},
		tplEdge{bReview, think2, 2},
	)
}
