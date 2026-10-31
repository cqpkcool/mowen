//go:build cgo

// Indra OCR 1.1（Datalab，ONNX Runtime 导出）这一路的常量单一出处。
//
// 带 cgo 标签是为了守住 consts.go 顶上那条不变量（「本文件是 onnx 子包里唯一不带 //go:build cgo
// 的文件」）：本包能被非 cgo 构建看见的只有 consts.go 那一份，Indra 这路的文件名/张量名只给
// cgo 那侧的流水线用，非 cgo 构建里一个读者都没有。
//
// 与 PP-OCR 那份 consts.go 分开放，是刻意的：交付包围栏（internal/app/desktop_pack_fence_test.go）
// 从 consts.go **解析**模型文件名并要求打包脚本带上同一些，而 Indra 按 OpenRAIL-M 的裁定
// 只本机自用、不进交付包 —— 名字写进 consts.go 就等于让围栏去逼打包脚本分发模型。
//
// 下面每个张量名/形状都是**实测**：scratch/indra/goldens/*/stages.jsonl 里
// 记着真实现每次会话调用的输入输出名与形状（golden.py 套壳他们的 pipeline.py 采的），
// 不是照别人家的导出猜的。

package onnx

// Indra 模型目录的目录名（在 resolveModelsDir 解析出来的模型根之下）。
const indraModelSubdir = "indra"

// Indra 模型文件名。meta.json 里除几何数外还存着四套字表（vocab/vocab_cjk/vocab_rtl/vocab_world）。
const (
	indraDetFile     = "det.onnx"
	indraRecFile     = "rec.onnx"    // 拉丁主识别器：读 window 高的窗口（rec_window×rec_height）
	indraScriptFile  = "script.onnx" // 行级文字分组分类器
	indraOrientFile  = "orient.onnx" // 页级方向（5 类：0/90/180/270 + 竖排）
	indraOrderFile   = "order.onnx"  // 阅读顺序 + 版面类别
	indraMetaFile    = "meta.json"
	indraRecCJkFile  = "rec_cjk.onnx" // 各分组识别器：只读单高的行带
	indraRecRtlFile  = "rec_rtl.onnx"
	indraRecWorldFil = "rec_world.onnx"
)

// 只出现在「盘上有没有」这一问里的两枚文件名：int8 量化版识别器（源:322-325 自动优先）
// 与本移植**不支持**的 CenterMask（源:428-431；盘上出现就报错，见 indra_engine.go 头部）。
const (
	indraRecInt8File = "rec.int8.onnx"
	indraMaskFile    = "mask.onnx"
)

// 张量名：det/orient 的单输入都叫 "x"，识别与分组还多一枚 "widths"（真有效宽度，INT64）。
const (
	indraInX       = "x"
	indraInWidths  = "widths"
	indraDetOut    = "out" // [1,3,h,w]：核心 logit、上距离、下距离（**未过 sigmoid**）
	indraRecGreedy = "ids"
	indraRecConf   = "conf"
	indraRecLen    = "lengths"
	indraProbOut   = "p" // orient/script 的输出名
	indraOrderPair = "a"
	indraOrderCls  = "cls"
	indraInFeats   = "feats"
	indraInMask    = "mask"
)

// 检测的几何口径（源:det_post.py 顶部那四条 + 实测 det 输出 [1,3,H/2,W/2]）。
const (
	indraOutStride   = 2    // det 输出是输入的 1/2 分辨率
	indraInputMult   = 32   // 输入的 H、W 都要补到它的倍数
	indraCoreXShrink = 0.15 // 训练侧核心带比行短这个比例（每边），解码时把 x 两侧各补回来
)

// 识别侧的行裁切口径（源:rec_preproc.py 顶部）。
const (
	indraPadY     = 0.2  // 行高上下各扩这个比例
	indraPadX     = 0.3  // 行高左右各扩这个比例（注意：按行高算，不是按行宽）
	indraMaxLineW = 4096 // 裁出的行带最宽多少像素
	indraWidthMul = 8    // 宽度补到它的倍数（时间步长）
)

// 阈值与分派（源:pipeline.py 的模块级常量，全部是模型侧定的数，本包只照抄不改）。
const (
	indraDetThresh  = 0.5  // decode 的核心概率阈值
	indraDetMinArea = 2    // 连通域面积下限（1/2 分辨率上的像素数）
	indraMinConf    = 0.5  // 低于它的行：框留着、文字清空
	indraRouteSure  = 0.95 // 分组分类器的「确定」线，不过的行同时交给基识别器争一次
	indraOrientMin  = 0.95 // 方向类的胜出概率下限，不过就当正放
	indraVertical   = 4    // 方向第 4 类 = 竖排页（整页转 1/4 圈后按行读）
	indraSkewMin    = 0.3  // 小于这个倾角不动（搜索步长就是 0.1）
	indraSkewMax    = 45.0 // 倾角搜索范围（度），整 90 度那几档由方向类管
	indraRecSideMax = 2048 // 分组/基识别器输入的宽上限（他们叫 max_width）
)

// indraOrientSide 是 orient.onnx 读的方图边长（源:pipeline.py:55 ORIENT_SIDE，实测 768×768 输入）。
const indraOrientSide = 768

// 自适应重检的三枚数（源:pipeline.py:43-54 的 ADAPTIVE_MIN_H / ADAPTIVE_TARGET_H / ADAPTIVE_MAX_SIDE）：
// 中位行高小于 9 像素就把长边按「12/中位行高」再放大检一次，长边封顶 2048、且只放大不缩小。
const (
	indraAdaptiveMinH    = 9.0
	indraAdaptiveTargetH = 12.0
	indraAdaptiveMaxSide = 2048.0
)

// indraPreviewSide 是 preview 的缺省边长（源:pipeline.py:149 PREVIEW_SIDE）。
// 斜角搜索与 orient.onnx 读的是它的再一半（side=800 与 768），不是这一枚。
const indraPreviewSide = 1600

// 分组名的两个字面量：源里 "base" 是「交回基识别器」那一档（pipeline.py:531、543、559），
// "cjk" 是竖排页整页交出去的那一档（源:441-444 那句 if vertical and "cjk" in self.groups）。
// 它们必须与 meta.json 的 script_groups / vocab_<组> 里的写法逐字一致，改一处要三处同改。
const (
	indraGroupBase = "base"
	indraGroupCJK  = "cjk"
)

// indraRecBaseLabel 是基识别器的会话名（源:307 的 rec.onnx 去掉后缀那一截）。
// 分组识别器的那截是 "rec_<组>"，由 indraRouteGroups 现拼（源:332 的 f"rec_{g}.onnx"）——
// 它们和 golden 账里 run:rec / run:rec_<组> 的名字逐字对应，改一处就要同步那本账。
const indraRecBaseLabel = "rec"

// indraLineStep 是 det 那一步的批大小上限与分桶参数（源:rec_preproc.py 的 width_batches 默认值）。
const (
	indraMaxBatch  = 64
	indraMaxRatio  = 1.3
	indraMinBucket = 64
	indraMaxArea   = 64 * 640
)
