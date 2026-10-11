package dao

// 出厂画布「知识库问答」的种子图。单独一个文件的原因是硬闸门而不是整洁：
// templates.go 现在 982 行，而 repo_size_fence_test.go 对单文件的上限是 1000 行
// （见 §6 第 23 项）——把新模板的种子函数放进来，templates.go 只加常量、展示条目、
// IsValidLoopType 与 SeedTemplateGraph 的 case 共四处接线。

// knowledgeQaPrompt 出厂模型节点的提示词。
//
// `[#k]` 这个编号词汇与 nodes/knowledge.go 拼装资料块用的是同一套，两端各写一遍必然对不上
// （模型标 [1]、资料块写 #1，引用就成了自由发挥）；改动任何一端都要同步另一端，
// 这条同步由 web 包的跨语言围栏与 nodes 包的拼装用例分别钉住。
const knowledgeQaPrompt = "你是知识库问答助手。只依据下面资料块回答，资料里没有的就说没有，不要凭记忆补充。" +
	"引用某条资料时在该句句末标注其编号（如 [#1]），编号必须与资料块里的编号一致。"

// seedKnowledgeQA：start→knowledge→model→end（4 节点 / 3 边，无回环、无工具）。
//
// 形状上的两个理由：
//   - model 节点必须关工具（noToolsWorkConfig）：这张画布的承诺是「只用资料回答」，
//     而 worker 的工具集照旧下发的话，模型真的会产出 write_file，画布上没有任何节点接住它
//     （simple 模板实测过的那条蒸发路径，见 seedSimple 的注释）。
//   - knowledge 在 model 之前且只有一条出边：检索节点的产出靠 Inject 进下一次模型生成，
//     放在 model 之后就是「答完了才把资料递过去」。
//
// 那颗检索节点刻意不写 workConfig（四个旋钮全留空）：
//   - kbRootPath 留空＝这个 worker 的工作目录（与文件工具同一份目录，推导住在 kb.Service.DefaultCorpusDir）；
//   - kbName 留空＝指向的那份目录本身（kb.DefaultBaseName）；
//   - topK / minScore 留空＝继承全局，maxContextChars 留空＝用节点侧默认。
//
// 为什么不在这里替用户写一把「默认知识库」：BaseID(worker, 库名) 是台账主键，同一份模板复制出的
// 两张画布会共用这个名字，一旦有人把其中一张指向另一个目录，后入库那次就会把先入库的文档
// 当成「磁盘上已消失」剪掉。按目录命名则两张画布各指各的目录、各有一条账。
// 出厂就写死 topK/minScore 同样是把全局旋钮变成摆设（与「出厂 model 节点不许预填压缩参数」同一口径，
// 由 templates_test.go 的出厂清单用例守着）。
func seedKnowledgeQA(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	start := newLoopNode(workerID, LoopNodeStart, "开始", 1)
	if err := create(nodes, start); err != nil {
		return err
	}
	search := newLoopNode(workerID, LoopNodeKnowledge, "知识库检索", 2)
	wc.Apply(search)
	answer := newLoopNode(workerID, LoopNodeModel, "带引用作答", 3)
	answer.WorkRole = "知识库问答"
	answer.WorkSystemPrompt = knowledgeQaPrompt
	answer.WorkConfigJSON = noToolsWorkConfig
	wc.Apply(answer)
	end := newLoopNode(workerID, LoopNodeEnd, "结束", 4)
	if err := creates(nodes, search, answer, end); err != nil {
		return err
	}
	return link(edges, workerID,
		tplEdge{start, search, 1},
		tplEdge{search, answer, 1},
		tplEdge{answer, end, 1},
	)
}
