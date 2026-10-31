package dao

import (
	"encoding/json"
)

// 出厂画布「PS 设计师」的种子图。放单独一个文件和 templates_knowledge.go 是同一条理由：
// templates.go 已 991 行、单文件上限 1,000 行（src/internal/web/repo_size_fence_test.go:29），
// 这里只加常量、展示条目、IsValidLoopType 与 SeedTemplateGraph 的 case 四处接线。
//
// 这张画布存在的理由不是「换个提示词」：媒体工具族（psd_edit / psd_read / image_*）在标准循环里
// 也能调，但没有任何一格会去核对「文件真的落盘了、图层树真的在、warnings 真的处理了」——
// 模型说「已导出 3 张横幅」而磁盘上什么都没有，标准循环会当成功收尾。
// 这里把那句核对做成一个 judge 节点，判负就带着 issues 回炉，出厂即带这条闭环。

// PSDesignerDefaultToolNames PS 设计师节点默认启用的工具白名单（只有播种这一个读者）。
//
// 与 e2e 那族不同：`E2EDefaultToolNames` 还有一份前端镜像 `AL_E2E_DEFAULT_TOOLS`，因为那是
// 用户在手搭画布、前端建节点时才写进 workConfig 的；这张画布的白名单由播种直接落进节点，
// 前端不再抄一遍（抄一次就多一次会抄错的机会，也就多一条跨语言围栏要养）。
//
// 为什么是白名单而不是全量：这张画布的交付物是图片文件，给它 run_terminal_cmd 或 write_file，
// 模型就会用「写一段脚本生成 PNG」代替真实工具调用——产物路径、尺寸、图层结构都不再可核对。
// 名单里每一个名字都必须真的注册在工具表上，这条由 services 包的
// TestSeedPSDesignerCanvas 逐个核对（写错一个名字 = 那格能力静默消失，不会有任何报错）。
var PSDesignerDefaultToolNames = []string{
	// 素材结构：动手前看清尺寸/位深/通道/图层树
	"image_info", "psd_read",
	// 分层文档的产出与逐层导出
	"psd_edit", "psd_layer_export",
	// 按参数出图、选区掩码与调色：imgproc 门面（形状/渐变/描边/泛洪/叠图、12 种选区、12 种调色）唯一的三个出口。
	// 少任何一格，画布上的工具节点就只能在「已有素材」上做某一半：没有 image_draw 画不出新东西，
	// 没有 image_adjust 就调不了色（PS 设计里「出图」与「调色」是两件事，缺一不可）。
	"image_draw", "image_mask", "image_adjust",
	// 扁平图的重采样、转格式、压缩与拼接（批量三条同族，多素材时省轮次）
	"image_resize", "image_resize_batch",
	"image_convert", "image_convert_batch",
	"image_compress", "image_compress_batch",
	"image_stitch",
	// 找素材：工作目录里有什么图，只有列目录能回答
	"list_dir",
}

// maxPSRevisionRounds 交付验收判负后的回炉上限，与 Reflexion 同档（3 轮）。
//
// 为什么必须有限：judge 判负而模型改不动（例如需求本身矛盾）时，model↔judge 会一路对撞，
// 只能靠全局调用上限才停——reflection/R4 那格实测过这条，故把上限排在分流规则的第一位。
const maxPSRevisionRounds = 3

// psDesignerRolePrompt [设计执行] 节点的系统提示词。
//
// 四条硬约束各对应一个真实失败模式：
//   - 「交付物是磁盘上的文件」：模型习惯回一份「设计方案 + 待办」，画布上没有节点会去追产物；
//   - 「warnings 必须处理」：媒体工具的降级都写在回执的 warnings 里（遮罩未应用、alpha 压到底色、
//     图层树在扁平格式里存不下），不读就等于交付了一张自己不知道缺陷的图；
//   - 「含糊先做一版」：judge 每轮都判负会导致模型反复停下来提问，3 轮上限内交不出东西；
//   - 「交付必须含一份 .psd」：2026-10-18 真机「帮我设计一个公司logo」一路只出 PNG 就收工——
//     原话里 psd_edit 只是条件句（「新建或改分层文档用 psd_edit」），需求没写「要分层」模型就当不用建，
//     于是这张以「PS」命名的画布交付的东西在 Photoshop 里打不开第二层。
const psDesignerRolePrompt = "你是 Photoshop 设计师，交付物是工作目录里的真实文件，不是文字方案。" +
	"动手前先用 image_info / psd_read 看清素材的尺寸、位深、通道与图层结构；" +
	"所有改动都要用工具真实落盘：新建或改分层文档用 psd_edit，按参数出图（形状/渐变/描边/泛洪/叠图）用 image_draw，" +
	"调色用 image_adjust（色阶/曲线/亮度对比度/色彩平衡/色相饱和度/自然饱和度/曝光/黑白/阈值/色调分离/渐变映射/反相，" +
	"可带 selections 只改选区内的像素），" +
	"选区要留档或当遮罩用就 image_mask 导成灰度掩码，扁平图的重采样/转格式/压缩/拼接用 image_* 一族，路径一律写在当前工作目录内。" +
	"交付必须含一份可再编辑的分层文档：logo／图标／海报／banner 这类品牌与图形交付，" +
	"先按参数出各层的 PNG，再用 psd_edit（mode=create，layers 里每项的 source_image 指向那些 PNG）把它们合成一份 .psd；" +
	"PNG 只是导出物，只交一张扁平 PNG 等于没交付完，仅当用户明说「只要扁平图／只要 PNG」时才免这一份。" +
	"每轮都要交代：产出了哪个文件、尺寸与格式、图层结构如何，以及工具回执里 warnings 逐条写了什么" +
	"（例如遮罩未应用、透明通道压到不透明底色、目标格式存不下图层树）；" +
	"warnings 里的问题要在本轮或下一轮处理掉，不能只复述一遍。" +
	"需求含糊时按最常见的交付规格先做出一版并写明假设，不要停下来提问；" +
	"不要用「我将会」「我可以帮你」代替真实产出。"

// psDesignerJudgePrompt [交付验收] 节点的评审标准。
//
// 两处「写宽了就会放水」是本节点存在的全部理由，逐条钉死：
//   - ③ 的 .psd：真机那次四张 PNG 全落盘、验收给到 100 分，而交付物在 PS 里打不开第二层——
//     旧措辞「要分层就得有图层树」把判不判分层的主动权交给了模型，模型说「用户没要分层」就过了；
//   - 末尾那句「不要评判篇幅/措辞」：少了它，判定会拿「不够展开」当缺陷，回炉到死。
//
// 措辞会被 nodes/judgment.go 的 judgePrompt 原话当作「评审标准」递进去，那句提示词明确要求
// 「不要自行追加或替换标准」，所以这四条就是判定的全部依据。
// ⚠️ 这份文本必须**同时**写进节点的 WorkSystemPrompt 与 ReflectPrompt——
// 判定节点开着 EnableReflect，而 nodes.NodeReflectOverride 见它开着就只读 ReflectPrompt（见 seedPSDesigner 里那段注释）。
const psDesignerJudgePrompt = "按下面四条验收上方的 Photoshop 设计交付，四条全满足才 pass，任一不满足判 fail：\n" +
	"① 有工具回执证明交付文件真的落盘（路径、尺寸、格式都在回执里），而不是只给出计划或方案文字；\n" +
	"② 尺寸与格式符合需求；需求没写明的按行业默认判（横幅 1920×1080、图标 512×512、需要透明的导出 PNG）；\n" +
	"③ 交付里必须有一份 .psd 分层文档（logo／图标／海报／banner 这类要能再编辑的都算），" +
	"psd_edit 或 psd_read 的回执里 layer_count>0 且图层名可读；只交扁平 PNG 判 fail，" +
	"需求明说只要扁平图／只要 PNG 时才免这一条；要剪贴/遮罩/混合模式的，回执里能看到对应字段；\n" +
	"④ 工具 warnings 里每一条都在后续动作里被处理掉，或被明确说明为可接受。\n" +
	"判 fail 时在 issues 里点名是第几条、缺什么、下一步该调哪个工具补。" +
	"不要评判回复的篇幅、措辞或是否展开说明。"

// seedPSDesigner：start→model(设计执行)→judge(交付验收)→branch{连败达上限→end /
// 有工具调用→tools→回 model / 判负未满上限→model}。6 节点 / 7 边。
//
// 拓扑与 reflection 同形（那张的收敛兜底顺序是画布矩阵实测过的），差别全在两处语义：
//   - model 节点带图片工具白名单与设计师角色提示词（reflection 的模型节点继承 worker 全量）；
//   - judge 节点的评审标准是「交付物四条硬事实」，不是「回答质量」——且这份标准要写两个字段
//     （见下面 review.ReflectPrompt 那三行注释），只写 WorkSystemPrompt 时判定模型读到的是 worker 人设。
//
// 为什么 judge 排在 tools 之前：模型这一轮的产出里既可能有正文也可能有工具调用，
// 先判再执行工具会让「判负但调用还挂着」被回炉边抢走（蒸发那条老路）；
// 分流规则把 toolcalls:any 排在 model 回炉之前，正是为了让调用先落地、下一轮再由验收打分。
func seedPSDesigner(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	design := newLoopNode(workerID, LoopNodeModel, "设计执行", 2)
	design.WorkRole = "PS 设计师"
	design.WorkSystemPrompt = psDesignerRolePrompt
	design.WorkConfigJSON = toolWhitelistWorkConfig(PSDesignerDefaultToolNames)
	wc.Apply(design)

	review := newLoopNode(workerID, LoopNodeJudge, "交付验收", 3)
	review.WorkSystemPrompt = psDesignerJudgePrompt
	// 同一份标准必须写进 ReflectPrompt：判定节点被 newLoopNode 一律置了 EnableReflect=true，
	// 而 nodes.NodeReflectOverride 见它开着反思就只取 ReflectPrompt 并直接 return，
	// WorkSystemPrompt 一个字节都进不了判定模型（src/internal/loop/nodes/override.go 的 NodeReflectOverride）；
	// 紧接着 wc.Apply 又把 ReflectPrompt 派生成 worker 的人设文案（本文件同名 Apply 的反思派生）。
	// 真机后果（2026-10-18，「帮我设计一个公司logo」）：评语在挑「没给 PS 操作步骤」，
	// 而那句话只存在于 worker 那份「不直接生成 .psd 文件」的教程人设里——四条标准一条都没被读。
	review.ReflectPrompt = psDesignerJudgePrompt
	wc.Apply(review)

	branch := newLoopNode(workerID, LoopNodeBranch, "验收分流", 4)
	wc.Apply(branch)

	tools := newLoopNode(workerID, LoopNodeTools, "执行工具", 5)
	wc.Apply(tools)

	end := newLoopNode(workerID, LoopNodeEnd, "结束", 7)
	if err := creates(nodes, start, design, review, branch, tools, end); err != nil {
		return err
	}

	// 规则按「目标出边」求值，顺序与出边 seq 一一对应（三条排序教训与 reflection 同源）：
	//   ① 连败达上限 → end：**必须排第一**，否则它被 toolcalls:any 永久遮蔽，回炉上限形同虚设；
	//   ② 有工具调用 → tools：调用优先执行，不因判负/通过而蒸发（模型这一轮要落盘的动作比评语重要）；
	//   ③ 判负且未达上限 → model：judge 的 issues 经 Reflexion 通道注入下一轮提示词；
	//   default → end：验收通过，或判负但已达上限时交出当前最好结果。
	if err := setCond(nodes, branch, end.ID,
		map[string]any{"type": "count", "of": "attempts", "node": review.ID, "verdict": "fail", "op": "ge", "max": maxPSRevisionRounds, "to": end.ID},
		map[string]any{"type": "toolcalls", "when": "any", "to": tools.ID},
		map[string]any{"type": "count", "of": "attempts", "node": review.ID, "verdict": "fail", "op": "lt", "max": maxPSRevisionRounds, "to": design.ID},
	); err != nil {
		return err
	}

	return link(edges, workerID,
		tplEdge{start, design, 1},
		tplEdge{design, review, 1},
		tplEdge{review, branch, 1},
		// 出边 seq 即求值顺序：end(1，连败达上限的收敛兜底) → tools(2，调用优先执行) →
		// design(3，未达上限的回炉重做)。
		tplEdge{branch, end, 1},
		tplEdge{branch, tools, 2},
		tplEdge{branch, design, 3},
		tplEdge{tools, design, 1},
	)
}

// toolWhitelistWorkConfig 把工具白名单写成节点的 workConfig。
//
// 用 selected 语义而不是 disabled 黑名单：黑名单挡不住后来新增的工具（它默认就是可见的），
// 而这张画布的承诺是「只用图片工具干活」。marshal 失败在本包不可能发生（值全是字符串与布尔），
// 真出错时回退成空串＝节点继承 worker 配置，比 panic 一个出厂模板更合适。
func toolWhitelistWorkConfig(names []string) string {
	selected := make([]any, len(names))
	for i, n := range names {
		selected[i] = n
	}
	b, err := json.Marshal(map[string]any{"tools": map[string]any{"enabled": true, "selected": selected}})
	if err != nil {
		return ""
	}
	return string(b)
}
