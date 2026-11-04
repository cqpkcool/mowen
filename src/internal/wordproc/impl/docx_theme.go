package impl

// 主题字体：`w:rFonts` 的 `*Theme` 记号解成真字体名。
//
// 为什么要这一层：Word 写文档默认值时几乎不写字面字体名，写的是一枚**主题引用**
// （`<w:rFonts w:asciiTheme="minorHAnsi"/>`），真面目住在同一包里那份
// `word/theme/theme1.xml` 的 `a:fontScheme/a:majorFont|minorFont/a:latin@typeface` 上。
// 本仓原来只认字面名（`docx_measure.go` 那句「仍不参与的四层」里点过名），
// 症状是中文模板的正文在预览里一律落回浏览器的缺省面，而 Word 打开是等线——
// 同一份文件两种样子，就是「预览与 Word 不同判」这一族最难查的形状。
//
// 判据的唯一出处是被移植那份实现（源: wordcraft crates/docx/src/read/props.rs:84-87 的 theme_font、
// :145-165 的西文取层链、crates/docx/src/read/mod.rs:674-682 的 fontScheme 读法）：
// 记号只看 **major / minor 前缀**，别的后缀一概不看（`majorHAnsi`／`majorEastAsia`／`minorBidi`
// 全都按前缀落到同一枚面上）；主题那支是空串就回「没解出来」，让调用方按字面名走——
// 这里不替文件编一个字体。
//
// 中日韩那一支**刻意不接主题**：真机文件里 `a:ea@typeface` 是空串（本机实测：那份带 theme part 的
// 中文协议文档 major/minor 两枚都是 `<a:ea typeface=""/>`），中文面孔住在
// `a:font script="Hans"` 那 94 条逐字种清单里，而选哪一条要看这个 run 的语种——被移植那份同样
// 把 `w:eastAsiaTheme` 留给继承（源: props.rs:168-170 的注释）。所以本仓的 eastAsia 仍只认字面名，
// 而那一句照旧写在 Measure 的警告里（改警告前先跑这一族的测试）。

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// themeRelTail 关系类型串的尾巴（完整的是一长串 namespace URI）。
//
// 按尾巴而不是按整串比对：与 slideproc 那条 `relTarget(part, "theme")` 同一个理由——
// 命名空间的年份段（…/2006/relationships/theme）会随版本变，而结尾那一个词不会。
const themeRelTail = "/relationships/theme"

// themeDirWord word 那一族 theme part 的所在目录（回退路径用）。
//
// 关系表查不到时按这个目录扫包：真机 Word 一定写关系，而**手改过**或别的生成器写的文件
// 常常只有部件没有关系条目——那种文件里 theme1.xml 明摆在包里，按关系查就什么都查不到，
// 于是整份文档的主题字体白丢。回退口径与 slideproc 同一条（deck.go:444-451 的 firstPart）。
const themeDirWord = "word/theme/"

// themeFaces 一份主题里的头面与脚面（西文两支；中日韩见文件头那段）。
type themeFaces struct {
	major string // a:majorFont/a:latin@typeface（标题那一路吃的面）
	minor string // a:minorFont/a:latin@typeface（正文那一路吃的面）
}

// latinOf 一枚 `*Theme` 记号解成的字体名；解不出回空串。
//
// 只认前缀这一件事是有出处的：`majorHAnsi`／`majorEastAsia`／`majorBidi` 在 OOXML 里是三个
// 不同的记号，而一份主题的 latin 只有一枚——被移植那份就是这么落的
// （源: props.rs:85 `if t.starts_with("major")`）。空记号（文件没写这一枚属性）也回空串，
// 于是调用方那条取层链会自然地往下走。
func (t themeFaces) latinOf(token string) string {
	if token == "" {
		return ""
	}
	if strings.HasPrefix(token, "major") {
		return t.major
	}
	return t.minor
}

// readThemeFaces 从归档里取这一份文档的主题，解出两枚面。
//
// 三步都在这一份里：① 关系表按类型找 theme part（找的是**这份文档**的关系，不是包里的第一份——
// 一份 docx 可以挂多份 theme，按 part 目录扫会拿到隔壁那份）；② 退一步按 `word/theme/` 扫包；
// ③ 解 `a:themeElements/a:fontScheme`。任何一步落空都回零值（两枚空串），
// 那时 latinOf 恒回空串，读侧的行为与这一族落地前逐字相同——这是这一处改动的安全网。
func readThemeFaces(a *ooxml.Archive, docPart string) themeFaces {
	raw, ok := themePartBytes(a, docPart)
	if !ok {
		return themeFaces{}
	}
	root, err := ooxml.ParseTree(raw)
	if err != nil {
		return themeFaces{}
	}
	fs := root.FirstChild("themeElements").FirstChild("fontScheme")
	major, minor := fs.FirstChild("majorFont").FirstChild("latin").Attr("typeface"),
		fs.FirstChild("minorFont").FirstChild("latin").Attr("typeface")
	return themeFaces{major: strings.TrimSpace(major), minor: strings.TrimSpace(minor)}
}

// themePartBytes 这一份文档的主题部件字节。
//
// 次序是「先按关系、后按目录」：关系是 OPC 的正解，目录扫包只是给手改的文件兜底。
// 两者都查不到回 (nil,false)，调用方按「这份文件没有主题」办。
func themePartBytes(a *ooxml.Archive, docPart string) ([]byte, bool) {
	if relRaw, ok := a.Data(ooxml.RelPartPath(docPart)); ok {
		want := ooxml.PartDir(docPart) // "word"，PartDir 不给尾斜杠
		for _, r := range ooxml.ParseRels(relRaw) {
			if !strings.HasSuffix(r.Type, themeRelTail) || r.Mode == "External" {
				continue
			}
			if b, ok := a.Data(ooxml.RelPart(want, r.Target)); ok {
				return b, true
			}
		}
	}
	for _, n := range a.Names() {
		if strings.HasPrefix(n, themeDirWord) && strings.HasSuffix(n, ".xml") {
			if b, ok := a.Data(n); ok {
				return b, true
			}
		}
	}
	return nil, false
}
