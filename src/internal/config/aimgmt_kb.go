package config

// 知识库域（EmbeddingGemma 2 嵌入 + Qdrant 向量库）的全机配置。
//
// 为什么单开一个接口而不是往 ConfigService 上挂这一组方法：ConfigService 是全仓最广的契约，
// 测试里有一批手写替身；往里加方法会把改动面从「知识库」扩到「所有工具的夹具」。
// 本接口只被 internal/kb 消费，两个真实实现（aiManagementConfig / mergedConfig）都满足它，
// 编译期照样锁住键名——而替身不受影响。
//
// 为什么这组键不进设置面板的 fields 表：它们是机器级参数（向量库地址、模型文件路径、切块尺寸），
// 面板上没有对应的分组，硬塞只会在 UI 里多出一个谁也不看的折叠区。
// 用户该调的旋钮住在画布节点的「干活配置」里（源目录 / topK / minScore），那里才有界面。
// 但这些键仍须登记 userFileKeys——否则 renderUserFile 会在用户保存任一设置时把它们从
// config.properties 里抹掉（症状是「手改的配置重启就没了」）。
//
// 同样只有全局实现类提供这组 getter，mergedConfig（员工级覆盖）没有：地址与模型路径是本机事实，
// 按员工各配一份只会让「同一个知识库在不同画布里表现不同」。员工级要调的旋钮在节点配置上。
type KBConfig interface {
	// KbQdrantBaseUrl 向量库地址；留空＝知识库整域关闭。
	KbQdrantBaseUrl() string
	// KbQdrantApiKey 云端实例的访问令牌；本机部署留空。
	KbQdrantApiKey() string
	// KbCollection 集合名。维度不在这里配（恒由嵌入引擎给出）。
	KbCollection() string
	// KbModelDir EmbeddingGemma 2 模型目录；留空＝按 .mowen/models/embeddinggemma-2 向上探测。
	KbModelDir() string
	// KbModelFile ONNX 文件名（外部权重 model_q4.onnx_data 的名字写死在图里，不可改名）。
	KbModelFile() string
	// KbMaxTokens 单条文本送入模型前的 token 上限。
	KbMaxTokens() int
	// KbEmbedBatchSize 一次 ONNX 推理的条数。
	KbEmbedBatchSize() int
	// KbChunkChars 切块目标字数。
	KbChunkChars() int
	// KbChunkOverlapChars 相邻块重叠字数。
	KbChunkOverlapChars() int
	// KbDefaultTopK 节点未配 topK 时的召回条数。
	KbDefaultTopK() int
	// KbDefaultMinScore 节点未配 minScore 时的相似度下限。
	KbDefaultMinScore() float64
	// KbMaxFileBytes 单篇**文本**文件大小上限，超过跳过入库。
	KbMaxFileBytes() int64
	// KbMaxMediaBytes 单个图片/音频/视频文件的大小上限（媒体天然比文本大两个数量级，
	// 拿文本那一档去卡视频的结果是视频永远进不来）。
	KbMaxMediaBytes() int64
	// KbIncludeExts 扫描白名单扩展名（CSV）。
	KbIncludeExts() string
	// KbIngestTimeoutSec 一次整目录入库的墙钟上限（秒）。
	KbIngestTimeoutSec() int
	// KbAutoStart 启动时是否自动拉起本机向量库（见 kb.AutoStartLocal）。
	// 默认开：用户要的是「装上就能用」，而这族能力唯一的失败形状是「向量库没起、知识库整域哑掉」。
	// 关掉它的正确场景是向量库由别人管（云端、Docker、另一个终端里那份），本程序去拉只会撞上端口。
	KbAutoStart() bool
}

var _ KBConfig = (*aiManagementConfig)(nil)

func (c *aiManagementConfig) KbQdrantBaseUrl() string {
	return c.str("ai.kb.qdrantBaseUrl", defaultOf("ai.kb.qdrantBaseUrl"))
}

func (c *aiManagementConfig) KbQdrantApiKey() string {
	return c.str("ai.kb.qdrantApiKey", defaultOf("ai.kb.qdrantApiKey"))
}

func (c *aiManagementConfig) KbCollection() string {
	return c.str("ai.kb.collection", defaultOf("ai.kb.collection"))
}

func (c *aiManagementConfig) KbModelDir() string {
	return c.str("ai.kb.modelDir", defaultOf("ai.kb.modelDir"))
}

func (c *aiManagementConfig) KbModelFile() string {
	return c.str("ai.kb.modelFile", defaultOf("ai.kb.modelFile"))
}

func (c *aiManagementConfig) KbMaxTokens() int {
	return c.num("ai.kb.maxTokens", parseInt(defaultOf("ai.kb.maxTokens")))
}

func (c *aiManagementConfig) KbEmbedBatchSize() int {
	return c.num("ai.kb.embedBatchSize", parseInt(defaultOf("ai.kb.embedBatchSize")))
}

func (c *aiManagementConfig) KbChunkChars() int {
	return c.num("ai.kb.chunkChars", parseInt(defaultOf("ai.kb.chunkChars")))
}

func (c *aiManagementConfig) KbChunkOverlapChars() int {
	return c.num("ai.kb.chunkOverlapChars", parseInt(defaultOf("ai.kb.chunkOverlapChars")))
}

func (c *aiManagementConfig) KbDefaultTopK() int {
	return c.num("ai.kb.defaultTopK", parseInt(defaultOf("ai.kb.defaultTopK")))
}

func (c *aiManagementConfig) KbDefaultMinScore() float64 {
	return c.numFloat("ai.kb.defaultMinScore", parseFloat(defaultOf("ai.kb.defaultMinScore")))
}

func (c *aiManagementConfig) KbMaxFileBytes() int64 {
	return c.numLong("ai.kb.maxFileBytes", parseLong(defaultOf("ai.kb.maxFileBytes")))
}

func (c *aiManagementConfig) KbMaxMediaBytes() int64 {
	return c.numLong("ai.kb.maxMediaBytes", parseLong(defaultOf("ai.kb.maxMediaBytes")))
}

func (c *aiManagementConfig) KbIncludeExts() string {
	return c.str("ai.kb.includeExts", defaultOf("ai.kb.includeExts"))
}

func (c *aiManagementConfig) KbIngestTimeoutSec() int {
	return c.num("ai.kb.ingestTimeoutSec", parseInt(defaultOf("ai.kb.ingestTimeoutSec")))
}

// KbAutoStart 走 boolean getter 而不是 str＋自己判：props.boolean 对「键缺席」与「值留空」都
// 回落到传进来的默认值，而这里回落的必须是「开」——自己判 `!= "false"` 那一族形状，
// 一份空值 `ai.kb.autoStart=` 会被判成开（用户想关却关不掉），反过来判 `== "true"` 则让缺席变成关。
// 未识别的非空值（手打 typo）落 false：去拉一个用户本意可能不想拉的进程，比不拉更难解释。
func (c *aiManagementConfig) KbAutoStart() bool {
	return c.boolean("ai.kb.autoStart", parseBool(defaultOf("ai.kb.autoStart")))
}
