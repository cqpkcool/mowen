package gemma

// 本文件是「模型侧事实」的唯一出处：常量、路径解析、就绪判据。
//
// 每一条都来自实际读过的文件（.mowen/models/embeddinggemma-2/），不是从模型卡抄的：
// 抄错的形状（维度、张量名、前缀文案）全都编译得过、跑得起来，只在检索质量上表现出来。

const (
	// ModelDimName 向量维度。EmbeddingGemma 2 原生 768，支持 MRL 截到 128/256/512，
	// 但截断要改集合维度，属于「换一套库重灌」的量级，这里不暴露成旋钮。
	ModelDim = 768

	// modelSubdir .mowen/models 下的模型目录名。
	modelSubdir = "embeddinggemma-2"

	// defaultModelFile 与 kb.DefaultConfig().ModelFile 同值（两边漂移由 config_kb_test 钉住）。
	defaultModelFile = "model_q4.onnx"

	// weightsFileSuffix 外部权重文件名后缀。
	//
	// 这个名字是**写死在计算图里**的：q4 导出把权重放在 model_q4.onnx_data，图里的
	// external_data 字段直接记这个名字。改主文件名却不带同名 .onnx_data，ORT 会在
	// 建会话时报「找不到文件」，看起来像「模型没下载全」，其实是改名改的。
	weightsFileSuffix = "_data"

	// visionModelFile / audioModelFile 两个多模态编码器的文件名（与主模型同一目录，
	// 各自的 <名字>_data 也是写死在图里的）。
	//
	// 定义在 spec.go（纯 Go）而不是带 cgo 标签的文件里：paths.go 的 checkEncoderFiles
	// 要在 CGO_ENABLED=0 的构建里也报得出「缺哪几个文件」，常量跟着 cgo 走的话那份构建直接编不过。
	visionModelFile = "vision_encoder_q4.onnx"
	audioModelFile  = "audio_encoder_q4.onnx"

	// tokenizerFile 分词器文件（32MB：262144 词元 + 514906 条合并规则）。
	tokenizerFile = "tokenizer.json"

	// queryPrefix / passagePrefix 任务导向前缀（task-steered）。
	//
	// 逐字取自模型仓库的 config_sentence_transformers.json，一个字节都不能改：
	// 训练时两侧各自带固定前缀，写成别的文案等于把向量挪出模型见过的分布。
	// 症状最难查——单条向量的数值交叉验证照样绿（前缀错了照样自洽），只有真实检索指标抓得住。
	queryPrefix   = "task: search result | query: "
	passagePrefix = "title: none | text: "

	// 图IO 张量名（读自 model_q4.onnx 的计算图，不是猜的）。
	inInputIDs      = "input_ids"
	inAttentionMask = "attention_mask"
	inImageFeatures = "image_features"
	inVideoFeatures = "video_features"
	inAudioFeatures = "audio_features"
	outSentenceEmb  = "sentence_embedding"

	// maxTextLenForProbe 冒烟探测用的最小输入长度。
	maxTextLenForProbe = 16
)

// multimodalInputDim 三个多模态输入的特征维（纯文本推理传空张量 [0,512]，但形状的第二维必须是 512）。
//
// 为什么第二维不能写成 0：图的声明是 [batch, 512]，动态轴为 0 时维度仍要一致；
// 传 [0,0] 会在建会话/Run 时报形状不匹配，而报出来的名字是 image_features，
// 与「我们只做文本」这件事看起来互相矛盾，很容易让人以为模型不支持纯文本。
const multimodalInputDim = 512
