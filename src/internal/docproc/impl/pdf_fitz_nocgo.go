//go:build !cgo || nocgo

package impl

// 纯 Go 构建（CGO_ENABLED=0 或 -tags nocgo）下没有 MuPDF 这一档。
//
// go-fitz 随包带的是静态库（libs/libmupdf_*.a），只有 CGO 那条路能链进去；
// 它另一条路（purego 动态加载 libmupdf.dll）不随包发 DLL，本机没有就加载不了。
// 于是这一档在这里干脆不存在：返回 ok=false，让 pdfEngine.Read 走 ledongthuc 回退——
// 宁可中文 PDF 提不出正文（还有乱码守卫视着，不会污染知识库），也不能让纯 Go 构建编不过。
//
// 与 onnx 子包同一条规矩：带 //go:build cgo 的文件配一个这样的不带标签孪生文件，
// 这样「关掉 CGO 也要建得出」这条底线不需要每个调用方自己记得。
func readPDFPagesViaMuPDF(path string, maxBlocks int) ([]pdfPage, int, bool) {
	return nil, 0, false
}
