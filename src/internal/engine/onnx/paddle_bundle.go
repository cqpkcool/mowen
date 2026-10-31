//go:build cgo

// 本文件把「一本 PP-OCR 系本地模型」的全部差异点收成一张表。
//
// 为什么要这张表：v4 与 v6 官方 ONNX 导出在**推理链**上几乎同形（det 输入名都是 x、
// rec 都是 1x3x48x动态、归一化的 mean/std 都一样），差异全落在六枚读数上——文件名、
// 输出张量名、字典、det 的阈值与外扩系数。把这六枚散在 consts.go 与 postprocessDet 里
// 写死，就是「换一本模型要改五个地方，漏一处不报错、只把字认错」：
// 输出张量名错 ⇒ 建会话失败 ⇒ 工厂静默选桩；阈值与外扩错 ⇒ 检得出框，但框裁薄了，
// 识别吐出「居斤T台」那种一本正经的胡说，置信度还有 0.92。
//
// 表里的数不是抄文档来的：v4 那一行的 0.3 / 2.0 / 1920 / 640 是本机真模型 + 真 1920x1080
// 截图上量的（读数与量法见 consts.go 头部注释）；v6 那一行的 0.2 / 1.4 逐字来自
// .mowen/models/PP-OCRv6/PP-OCRv6_small_det_onnx_inference.yml 的 PostProcess 段，
// 张量名与字典枚数是 README 里那次真跑全零输入的实测。
package onnx

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mowen/mowen-go/src/internal/engine"
)

// paddleBundle 一本本地 PP-OCR 系模型的差异点清单（det/rec 两枚会话 + 一本字典）。
type paddleBundle struct {
	// tier 这一本对应的档位字面量，与 config 的 ai.ocr.engine opts 同一个写法；
	// 空串 = 不走「点名」那条链（v4 至今由 local 档的兜底链选中，见 engine.NewOcrEngine）。
	tier string
	// engineName engine.OcrEngine.Name() 的返回值。结果里的 engine 字段就报这个名，
	// 它是「这台机器实际跑了哪一本」唯一的可见证据，所以两档必须不同名。
	engineName string
	// label 报错文案里给模型起的名字（人类可读，出现在「缺文件」那一句里）。
	label string
	// subDir 相对模型目录的那一层子目录；空串 = 三件套直接平铺在模型目录里（v4 的历史形状）。
	subDir string
	// detFile/recFile/dictFile 三件套的文件名。
	detFile  string
	recFile  string
	dictFile string
	// detOut/recOut 两枚会话的输出张量名（输入名两边都是 x，仍用 consts.go 那两枚常量）。
	detOut string
	recOut string
	// detThresh 概率图二值化的那道线（postprocessDet 里 data[i] > 它）。
	detThresh float32
	// detUnclip DB 后处理的外扩系数：面积 × 系数 / 周长 = 每枚框向外铺的像素数。
	detUnclip float64
	// detMaxSide 检测输入的最长边上限，决定「多小的字还检得出来」（见 Recognize 那一句）。
	detMaxSide int
	// recMaxW 识别输入那维的宽度上限，超过它就整体横向压扁（见 preprocessRec）。
	recMaxW int
}

// PP-OCRv6 官方 ONNX 导出的文件名与读数。文件名带 small 那一对（30.5 MB）：
// medium 一对是 135 MB，官方口径精度差 +4.6/+5.1 个百分点，但本机 CPU 上的延迟与本仓的
// 交付体积都没量过，所以先接 small，medium 要加就是这张表多一行（链上零改动）。
const (
	v6SubDir       = "PP-OCRv6"
	v6DetModelFile = "PP-OCRv6_small_det.onnx"
	v6RecModelFile = "PP-OCRv6_small_rec.onnx"
	v6DictFile     = "PP-OCRv6_keys.txt"
	// v6OutName 是 det 与 rec 两枚会话**共用**的输出名：官方导出把末梢算子统一改成了
	// fetch_name_0，不再是 v4 那种按 op index 编号（sigmoid_0.tmp_0 / softmax_11.tmp_0）。
	v6OutName = "fetch_name_0"
	// v6DetThresh/v6DetUnclip 逐字来自 v6 那份 det 的 inference.yml（thresh / unclip_ratio）。
	// 本机 1920x1080 夹具实测（量法见 TestPaddleV6BundleNumbers）：unclip 这一枚是承重的，
	// 1.4 给 0.942、换成 v4 那枚 2.0 掉到 0.932（外扩把相邻两行粘成一枚框）；
	// thresh 两枚在这张图上同分，所以它由 ocr_det_params_test.go 那根 helper 级判据钉住。
	v6DetThresh = float32(0.2)
	v6DetUnclip = 1.4
)

// paddleV4Bundle 是出厂那一本：每一枚读数都等于改造前代码里写死的那几个值，
// 这一行是「重构没改行为」唯一对得上的地方，动它必须同时动 ocr_pipeline_ab_test.go 那几条判据。
var paddleV4Bundle = paddleBundle{
	tier:       "",
	engineName: "paddle-ocr-onnx",
	label:      "PP-OCRv4",
	subDir:     "",
	detFile:    detModelFile,
	recFile:    recModelFile,
	dictFile:   dictFile,
	detOut:     detOutName,
	recOut:     recOutName,
	detThresh:  float32(0.3),
	detUnclip:  detUnclipRatio,
	detMaxSide: detMaxSide,
	recMaxW:    recImgW,
}

// paddleV6Bundle 是 PP-OCRv6 small 那一本（档位字面量与工厂路由共用 engine 包里那一个符号）。
var paddleV6Bundle = paddleBundle{
	tier:       engine.OcrTierV6,
	engineName: "paddle-ocr-v6-onnx",
	label:      "PP-OCRv6",
	subDir:     v6SubDir,
	detFile:    v6DetModelFile,
	recFile:    v6RecModelFile,
	dictFile:   v6DictFile,
	detOut:     v6OutName,
	recOut:     v6OutName,
	detThresh:  v6DetThresh,
	detUnclip:  v6DetUnclip,
	detMaxSide: detMaxSide,
	recMaxW:    recImgW,
}

// dir 把「模型目录」收敛成这一本三件套实际住的那一层。
//
// 子目录不存在时回退到平铺：本机 v4 就是平铺在 .mowen/models 根下，而 v6 是官方给的
// PP-OCRv6/ 子目录；用户手工把 v6 那四份文件拷到根下也要能用，所以「先试子目录、
// 不在就试平铺」，真正缺文件由 validate 报出（它会点名到具体路径，不会指错地方）。
func (b paddleBundle) dir(modelsDir string) string {
	if b.subDir == "" {
		return modelsDir
	}
	sub := filepath.Join(modelsDir, b.subDir)
	if info, err := os.Stat(sub); err == nil && info.IsDir() {
		return sub
	}
	return modelsDir
}

// validate 校验这一本的三件套齐不齐，缺就把缺的文件名与所在目录一起报出来。
//
// 报错必须带上目录：两本模型的字典文件同名不同目录时，只说「缺 xxx.txt」没法自查
// 是「压根没下」还是「下到了另一本的那层目录里」。
func (b paddleBundle) validate(dir string) error {
	var missing []string
	for _, f := range []string{b.detFile, b.recFile, b.dictFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s 模型缺失 (%d)，目录 %s：%v", b.label, len(missing), dir, missing)
	}
	return nil
}
