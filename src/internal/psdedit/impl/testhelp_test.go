// 测试辅助：把写出来的字节交给本项目的读侧读回来，以及造 PNG 夹具。
package impl

import (
	"image"
	"image/png"
	"io"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc"
	imgspi "github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

func encodePNG(w io.Writer, img image.Image) error { return png.Encode(w, img) }

// encodePNGTo 测试里造夹具用的别名（与 encodePNG 同名会与生产代码的编码器混淆）。
func encodePNGTo(w io.Writer, img image.Image) error { return png.Encode(w, img) }

// readBack 把字节交给 imgproc 的读侧解析。
//
// 这是写入器的主要判据：写出来的文件必须能被本项目自己的读侧读回来，
// 且读回的结构（尺寸、图层名、层数、边界、遮罩）与写进去的一致。
// 「自己能读自己」不是循环论证——读侧与写侧是两套独立实现，
// 它们对同一个格式的理解一致，才说明这份字节符合规范。
func readBack(t *testing.T, data []byte) (*imgspi.Document, error) {
	t.Helper()
	return imgproc.ReadPSDBytes(data, imgspi.DecodeOptions{Limits: imgspi.DefaultLimits, SkipMerge: true})
}
