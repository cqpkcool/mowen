// 本文件是 onnx 子包里唯一不带 //go:build cgo 的文件，作用是让 CGO 禁用的构建也建得出这个包：
// 其余每一个文件都带 cgo 标签，全被排除时调用方那句空导入 `_ "…/internal/engine/onnx"`
// 不是「降级到桩」而是直接编译失败（build constraints exclude all Go files）。
// 删掉本文件的标签或往里加带 cgo 依赖的定义之前，先跑一次 CGO_ENABLED=0 go build ./...。
//
// 模型文件名在这里是单一出处：交付包围栏（internal/app/desktop_pack_fence_test.go）从本文件
// **解析**出这几枚名字再要求打包脚本用同一些，所以换模型只改这里。
// 本仓不含下载器，也不做：文件由人工放进解析出来的模型目录（档序见 models.go 的
// resolveModelsDir，图标那枚逐文件找见 iconModelPath），交付面由 pack_desktop.bat
// 从仓库根 .mowen\models 只点那五份文件铺进包内。

package onnx

// OCR 前处理的几何尺寸。这里是单一出处：preprocessDet / preprocessRec 铺张量时读它们，
// 判据（ocr_pipeline_ab_test.go）也读它们，换模型时「尺寸对不对得上」只在这一处对账。
//
// 下面三个数是 2026-10-28 在**本机真模型 + 真浏览器渲染的 1920x1080 桌面截图**上量出来的，
// 不是抄来的惯例（夹具与逐行真值住 internal/engine/onnx/testdata/，重跑判据即重出表）：
//   - detMaxSide：真值 11 行。带 unclip 外扩后现量的扫描 —— 960 档 8 行专属、3 枚并框，
//     1280 档 10 行专属、2 枚并框，1536 档 11 行专属但仍有 1 枚并框，
//     1920 是「每行一枚专属框 + 零并框」的最小档，2560 再无增益（检测 ms 320→339）。
//     并框＝一枚框吃掉相邻两行，粘了以后识别必然出错字，所以判据把「零并框」当成硬约束。
//   - recImgW：模型输入那两维实测是动态的（[-1,3,-1,-1]），所以 640 是本包自己挑的上限；
//     按真值矩形裁行做 A/B，320 档平均字准 0.683（一行 440x21 的英文被压扁后只剩 "The"），
//     640 档 0.915 且此后 960/1280 不再涨 —— 取 640，代价是识别那一路逐框算力翻倍。
//   - detUnclipRatio（见 ocr_paddle_onnx.go）：2.0 让出厂档逐行「框高/真值字高」落在 0.90~1.26，
//     端到端字准从 0.262（不外扩、把行裁成薄片）回到 0.921（与按真值裁的 0.915 同档）。
const (
	detMaxSide = 1920
	recImgH    = 48
	recImgW    = 640
)

// PP-OCRv4 模型文件名。
const (
	detModelFile = "ch_PP-OCRv4_det.onnx"
	recModelFile = "ch_PP-OCRv4_rec.onnx"
	dictFile     = "ch_PP-OCR_keys_v1.txt"

	embedModelFile = "bge-small-zh.onnx"
	vocabFile      = "vocab.txt"

	// iconModelFile 是 UI 图标检测（YOLO）那枚模型的文件名，与 nuphus 同源同名。
	iconModelFile = "icon_detect.onnx"
)

// ONNX 张量名。下列名称已用 onnxruntime 的 GetInputOutputInfo 对实际下载模型
// （RapidAI/RapidOCR 导出的 PP-OCRv4 det/rec）核对过：
//
//	det: IN "x"            OUT "sigmoid_0.tmp_0"
//	rec: IN "x"            OUT "softmax_11.tmp_0"   ← 注意：不是 Paddle 原版
//	                                               "save_infer_model/scale_0.tmp_1"，
//	                                               RapidOCR 导出把输出改名为 softmax_11.tmp_0
//	bge: IN input_ids/attention_mask/token_type_ids  OUT "last_hidden_state"
//
// 若换用其他来源的导出模型，请先用 GetInputOutputInfo 核对再改这里。
const (
	detInName  = "x"
	detOutName = "sigmoid_0.tmp_0"
	recInName  = "x"
	recOutName = "softmax_11.tmp_0"

	bertInIDs   = "input_ids"
	bertInMask  = "attention_mask"
	bertInTType = "token_type_ids"
	bertOutName = "last_hidden_state"

	// YOLO（图标检测）：IN "images" [1,3,640,640]  OUT "output0" [1,5,8400]。
	// 这两个名字与形状是从**本机那枚 icon_detect.onnx 实测**出来的（ort 的
	// GetInputOutputInfo，见 yolo_model_fence_test.go 那条判据），不是从别处抄的：
	// 输出那 5 个通道是 cx/cy/w/h/conf（单类导出，所以没有逐类概率那一维），
	// 8400 = 80² + 40² + 20² 三个尺度格的候选数。
	yoloInName  = "images"
	yoloOutName = "output0"
)

// 嵌入相关常量。
//
// 注意：向量维度不再硬编码，而是在 NewOnnxBertEmbedder 时通过
// embedOutputDim 从模型实际输出探测（bge-small-zh=384），避免硬编码 512 导致张量形状不匹配。
const (
	maxSeqLen   = 512
	queryPrefix = "为这个句子生成表示以用于检索相关文章："
)
