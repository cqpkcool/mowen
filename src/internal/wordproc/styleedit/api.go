package styleedit

// 契约：样式编辑那一族的接口与请求形状。
//
// 为什么接口只吃字节、不接「文档」句柄：一次排版可能同时动正文（w:sectPr）与样式表
// （w:docDefaults / w:style），而这两个 part 必须**只存一次盘**。让调用方持有装载与存盘，
// 本包只做「给我样式表，还你改完的样式表」，中间状态就出不了这个包。
//
// 为什么不把 Editor 挂进 wordproc 的注册表（spi.Engine）：Engine 是「一种文件格式一档实现」
// 的那一层，而本包只处理 WordprocessingML 的样式表，没有第二种实现要回退。
// 挂上去等于多一个永远不会被选中的格子。

import "github.com/mowen/mowen-go/src/internal/wordproc/spi"

// Request 一次样式编辑要落的两族。两格都是可选的，全空时 Apply 报 changed=false。
type Request struct {
	// Defaults 文档默认值（w:docDefaults）。没有直接格式的段落与 run 全部跟着动，
	// 这是「一次改整篇」最便宜的一条路，也是唯一不会被某段的直接格式盖住的那条。
	Defaults *spi.DefaultsPatch
	// Styles 命名样式清单（w:style）。按 w:styleId 定位：已存在就是改这条，不存在就是建这条。
	Styles []spi.StyleDef
}

// Editor 样式编辑那一族的唯一入口。
type Editor interface {
	// Apply 在一份 word/styles.xml 的字节上落一次编辑。
	//
	// 三件必须一起成立的事：
	//   - 判决进 rep（Apply/Skip/Warn 各自点名 label：docDefaults、style:<id>）；
	//   - 一条都没落地时原样吐回字节并 changed=false，调用方据此不存盘；
	//   - 拒绝落地的从来不是「这个值不合法所以悄悄改一个」，而是当场给出原因进 Skipped。
	Apply(stylesXML []byte, req Request, rep *spi.Report) (out []byte, changed bool, err error)
}
