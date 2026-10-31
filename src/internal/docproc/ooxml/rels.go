package ooxml

// 关系表（OPC relationships）：正文里那些 r:id 短名的去处。
//
// 为什么住在 ooxml 而不是某个引擎的 impl 里：docx 的读侧要它两次（超链接的目标、
// 图片的媒体 part），wordproc 的版式读数是**第二个读者**，pptx 那边还有第三家在路上。
// 两处各写一份表结构与折叠规则时，"../media/image1.png" 这种写法就会在一边折对、
// 在另一边查不到——症状是「同一张图在 Markdown 里有、在版式里没有」，
// 而没人会把它归因到关系表上。折叠规则本身只有一份，就在 archive.go 的 RelPart 上。

import "strings"

// Rel 一条关系记录的关键事实。
type Rel struct {
	// Target 关系目标：Mode 为 External 时是绝对地址，其余是**相对源 part 所在目录**的路径
	// （折成包内 part 用 RelPart）。
	Target string
	// Mode 关系模式：空＝包内，"External"＝包外。判「这条能不能点出去」全靠它。
	Mode string
	// Type 关系类型（超链接 / image / styles …）。多数判据只看 Mode 与 Target，
	// 留着它是因为「这枚 rId 到底指向什么」在诊断里必须说得出话。
	Type string
}

// Rels rId → 关系。
type Rels map[string]Rel

// ParseRels 解析一枚 .rels part。
//
// 解析失败回空表而不是报错：关系表读不出时，「链接只有文字、没有目标」比
// 「整份文档读不出来」更接近用户预期，而缺表这件事由调用方记进自己的警告。
func ParseRels(raw []byte) Rels {
	out := Rels{}
	root, err := ParseTree(raw)
	if err != nil {
		return out
	}
	for _, r := range root.All("Relationship") {
		out[r.Attr("Id")] = Rel{Target: r.Attr("Target"), Mode: r.Attr("TargetMode"), Type: r.Attr("Type")}
	}
	return out
}

// TargetOf 取一条关系；rId 不在表里时回零值（Target 为空串），由调用方决定怎么报。
func (rs Rels) TargetOf(rID string) Rel { return rs[rID] }

// RelPartPath 源 part 对应的关系 part 路径（OPC 的命名规律：同目录下 _rels/<文件名>.rels）。
//
// 必须是函数而不是常量：正文那份是 word/_rels/document.xml.rels，样式表那份在同一目录下
// 换个文件名，写死任何一条都会在第二个 part 上取错表。
func RelPartPath(sourcePart string) string {
	dir := PartDir(sourcePart) // "word/"，PartDir 不给尾斜杠
	base := sourcePart
	if dir != "" {
		base = sourcePart[len(dir)+1:]
		return dir + "/_rels/" + base + ".rels"
	}
	return "_rels/" + base + ".rels"
}

// relURLSchemes 关系目标里「这是给人点的地址，不是包内路径」的那几种写法。
// 名单而不是通用 scheme 猜测：Windows 绝对路径（"C:\media\x.png"）也带冒号，
// 按「冒号前是字母就算 scheme」会把它认成地址从而原样返回，那条路径就此永远查不到 part。
// 名单外又带 "://" 的按地址处理——那是自定义协议（osf:、sip:…）的真实形状。
var relURLSchemes = []string{"http://", "https://", "mailto:", "ftp://", "ftps://", "tel:", "news:", "webcal:"}

// IsAbsoluteURL 认绝对地址。
func IsAbsoluteURL(s string) bool {
	l := strings.ToLower(s)
	for _, p := range relURLSchemes {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return strings.Contains(l, "://")
}
