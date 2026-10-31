package docproc

// PDF 逐页转图：这一格不进能力矩阵（CapRead/CapWrite/CapPatch 那三档讲的是「文档里有什么字」，
// 转图讲的是「页面长什么样」，与它们不是同一件事），所以它是本包上一枚直给的出口，
// 而不是注册表里第四种能力——加一列能力就要给五个引擎各挂一条「不支持」，而这一格只有 PDF 用得上。

import (
	"errors"

	"github.com/mowen/mowen-go/src/internal/docproc/impl"
)

// PageImagesResult 一次逐页转图的产出。
type PageImagesResult struct {
	// Pages 逐页 PNG 字节，按页序（下标 0 = 第 1 页）。
	Pages [][]byte
	// Total 这份 PDF 的实际总页数。
	//
	// 它与 len(Pages) 可能不等（MaxPages 截断）：回执里要能说清「这份一共几页、只转了前几页」，
	// 否则用户会以为自己那份就只有这几页。
	Total int
}

// PageImageOptions 一次逐页转图的旋钮。零值＝缺省 dpi、不截页。
type PageImageOptions struct {
	// DPI 渲染分辨率；<=0 用底层的缺省（见 impl.defaultPDFImageDPI）。
	DPI float64
	// MaxPages 最多转前几页；<=0 表示全转。
	MaxPages int
}

// ErrNoPDFRaster 这一档在当前构建里不存在（没有 MuPDF）。
//
// 单独一枚哨兵而不是一句字符串：调用方要能认出「这台机器做不到」与「这份 PDF 坏了」，
// 两者的解法完全不同（前者换构建或换格式，后者换文件）。
var ErrNoPDFRaster = errors.New("当前这一版没有带 MuPDF（构建时未启用 cgo），PDF 逐页转图这条路走不了")

// PageImages 把一份 PDF 逐页渲成 PNG 字节。
//
// 收字节而不是收路径：调用方（模板上传那条路）手上拿的正是 multipart 读出来的那份内存件，
// 为它再落一次临时盘只是多一份「用完要删」的簿记。
func PageImages(data []byte, o PageImageOptions) (*PageImagesResult, error) {
	pages, total, err := impl.RenderPDFPagesPNG(data, o.DPI, o.MaxPages)
	if err != nil {
		// 底层那句「没有 MuPDF」是本包自己的哨兵，原样递出去即可；
		// 其余是这份文件自己的问题（不是 PDF / 坏了 / 某页渲不出来），由底层点名。
		if errors.Is(err, impl.ErrNoPDFRaster) {
			return nil, ErrNoPDFRaster
		}
		return nil, err
	}
	return &PageImagesResult{Pages: pages, Total: total}, nil
}
