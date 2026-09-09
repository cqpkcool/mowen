// 本文件为纯 Go（无 CGO），可在任意环境编译，用于把本地推理所需模型下载到
// resolveModelsDir 命中的目录（默认项目本地 ./mowen/models，可用 LocalModelsDir() 取得）。
// 模型就绪后，cgo 构建下的 PaddleOcrOnnx / OnnxBertEmbedder 即会被工厂选中。

package onnx

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// ModelFile 描述一个待下载的模型文件。
type ModelFile struct {
	Name string // 落盘文件名
	URL  string // 下载地址
}

// DefaultModels 默认模型清单（OCR 三件套可直接下载；bge 嵌入模型见下方说明）。
//
// OCR 三件套已验证可达：
//   - det/rec 来自 ModelScope RapidAI/RapidOCR（与 nuphus 同一导出，张量名
//     det OUT=sigmoid_0.tmp_0、rec OUT=softmax_11.tmp_0）；
//   - 字典来自 PaddleOCR GitHub release/2.7 官方 ppocr_keys_v1.txt。
//
// bge-small-zh 嵌入模型（bge-small-zh.onnx + vocab.txt）不在此自动下载：
// 公开仓库（Xenova/* 等）在本机网络下返回 401，BAAI/bge-small-zh 仅提供 PyTorch
// 权重无 ONNX。请本地导出后放入 .mowen/models：
//
//	# 1) 下载 PyTorch 权重（HF 直连在本机被拦截时改用 curl 逐文件拉取）
//	# 2) 用 scripts/export_bge.py 导出（torch.onnx.export，已内联权重为单一自包含文件）
//	PYTHONPATH= .build/venv/Scripts/python.exe .build/export_bge.py
//	# 产出 F:/Program/onnx-models/bge-onnx/bge-small-zh.onnx + vocab.txt
//	# 3) 拷入 .mowen/models（单一 bge-small-zh.onnx 即可，无需 .data 配套文件）
//
// 导出模型的 I/O 应匹配 consts.go：IN input_ids/attention_mask/token_type_ids、
// OUT last_hidden_state（取 [CLS] 向量，维度 512 由 embedOutputDim 自动探测，
// 切勿硬编码 384——384 是 bge-small-EN，bge-small-zh 实为 512 维）。
var DefaultModels = []ModelFile{
	{Name: detModelFile, URL: "https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v2.0.7/onnx/PP-OCRv4/det/ch_PP-OCRv4_det_infer.onnx"},
	{Name: recModelFile, URL: "https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v2.0.7/onnx/PP-OCRv4/rec/ch_PP-OCRv4_rec_infer.onnx"},
	{Name: dictFile, URL: "https://raw.githubusercontent.com/PaddlePaddle/PaddleOCR/release/2.7/ppocr/utils/ppocr_keys_v1.txt"},
}

// DownloadModels 把模型下载到 dir（已存在且体积非 0 的文件跳过）。
// onProgress 在每次写入推进时回调（调用方负责节流）。
func DownloadModels(dir string, onProgress func(done, total uint64, name string)) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建模型目录失败: %w", err)
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	for _, mf := range DefaultModels {
		dst := filepath.Join(dir, mf.Name)
		if fi, err := os.Stat(dst); err == nil && fi.Size() > 0 {
			if onProgress != nil {
				onProgress(uint64(fi.Size()), uint64(fi.Size()), mf.Name)
			}
			continue
		}
		if err := downloadOne(client, mf, dst, onProgress); err != nil {
			return fmt.Errorf("下载 %s 失败: %w", mf.Name, err)
		}
	}
	return nil
}

func downloadOne(client *http.Client, mf ModelFile, dst string, onProgress func(done, total uint64, name string)) error {
	resp, err := client.Get(mf.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	total := resp.ContentLength
	var done uint64
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			done += uint64(n)
			if onProgress != nil {
				onProgress(done, uint64(total), mf.Name)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return rerr
		}
	}
	f.Close()
	return os.Rename(tmp, dst)
}
