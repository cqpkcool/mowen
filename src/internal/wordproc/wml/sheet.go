package wml

// 装载形状：一份 WordprocessingML part 在内存里的唯一样子。
//
// 为什么这份组合只许有一处（Single owner）：一趟操作里「元素序列」「元素树」「文本节点」
// 三者必须同源于**同一次扫描**。分头扫的话，两次偏移在看起来一样的文件上确实一样，
// 但只要有一侧的口径改动（比如开始认 w:instrText），锚点就会指向隔壁段落，
// 而指针错位不报错——读出来正常、写下去也正常，用户只看见改错了地方。
// 正文（impl 的 document）与样式表（styleedit）装载的是不同 part，但必须是同一个形状、同一次扫描。

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// Sheet 一份 part 装载后的形状：字节 + 一次扫描的全部产物。
//
// Raw 与派生物分开：改写只动 Raw 的字节区间（Splice 从后往前应用，所有偏移都必须
// 指在**同一份**未改动的字节上），Tree/Index/Elems 描述的是改写前那一瞬的结构。
// 所以拼完新字节之后要么重新装载，要么就此收手——拿着旧 Index 去改新字节是一次错位改写。
type Sheet struct {
	Raw   []byte
	Elems []ooxml.Element
	Paras []ooxml.Element // 锚点序列：p:N 就是这里的第 N 项（样式表里那几枚 w:p 属于样例，不是锚点）
	Runs  []ooxml.TextRun
	Tree  []*Node
	Index map[int64]*Node
}

// LoadSheet 一趟扫描把字节装成 Sheet：元素序列 + 块 + 文本节点 + 树 + 索引。
func LoadSheet(raw []byte) (*Sheet, error) {
	elems, paras, runs, err := ooxml.WordElements(raw)
	if err != nil {
		return nil, err
	}
	tree := BuildTree(elems)
	return &Sheet{Raw: raw, Elems: elems, Paras: paras, Runs: runs,
		Tree: tree, Index: IndexTree(tree)}, nil
}

// NodeAt 按起始偏移回问树上的节点，span 对不上就报错，不给空壳。
//
// 这条判据是装载与改写之间唯一的契约：树与扁平序列同源于一次 Scan，对不上说明偏移已经失真，
// 而失真的偏移照样能 Splice——改出来的是一份「合法但错位置」的文档。
// 正文那份装载（impl 的 document）与样式表这份（Sheet）都走这里，两家不许各写一份判断。
func NodeAt(index map[int64]*Node, e ooxml.Element) (*Node, error) {
	n := index[e.Start]
	if n == nil || n.End != e.End {
		return nil, fmt.Errorf("wordproc: 元素 %s（偏移 %d..%d）不在装载时建好的树上，拒绝按偏移改写",
			e.Local, e.Start, e.End)
	}
	return n, nil
}

// Node 本索引下的那枚节点。
func (s *Sheet) Node(e ooxml.Element) (*Node, error) { return NodeAt(s.Index, e) }

// Root 第一枚 local 名命中的元素在树上的节点；不存在或偏移对不上返回 nil。
//
// 不报错是因为两族的容忍度本来就不一样：读侧（Measure）碰到没有 w:styles 根的残缺 part
// 要出「没有样式」的读数，写侧要当场拒。把判错的权力留给调用方，这里只负责「找到没有」。
func (s *Sheet) Root(local string) *Node { return RootOf(s.Elems, s.Index, local) }

// RootOf 扁平序列里第一枚 local 命中的元素、且在树上对得上的那一个。
func RootOf(elems []ooxml.Element, index map[int64]*Node, local string) *Node {
	for _, e := range ooxml.Filter(elems, local) {
		if n, err := NodeAt(index, e); err == nil {
			return n
		}
	}
	return nil
}

// DefinedStyleIDs 样式表里真实定义的 w:styleId 集合。
//
// 为什么必须查：w:pStyle 指到一个没定义的 id 时 Word 不报错，它静默回落到 Normal。
// 于是模型看见「设置成功」、用户看见「没变」，而这一条在文件里完全合法，事后无从追。
//
// 空 styleId 不算定义：出处 wordcraft crates/docx/src/read/mod.rs:756
// （`s.attr("w:styleId").filter(|i| !i.is_empty())` 直接 continue）。
// 同名重复按「先出现的那条算」，wordcraft 在读侧用 get(&id).is_some() 跳过后者；
// 这里收成集合，第二条并进第一条，判定结果一致。
func (s *Sheet) DefinedStyleIDs() map[string]bool {
	set := map[string]bool{}
	for _, e := range ooxml.Filter(s.Elems, "style") {
		if id := AttrsOf(s.Raw, e).Get("styleId"); id != "" {
			set[id] = true
		}
	}
	return set
}

// StyleListHint 把样式表里真实存在的 id 列几条出来。
// 不给这份清单，模型拿到「样式不存在」之后唯一能做的还是回头问用户要 id；
// 给了就是一次能自己走完的重试。上限的存在是因为一份 Word 文档能带 200+ 条样式，
// 全列出来这条判决就没人读了。
func StyleListHint(ids map[string]bool) string {
	if len(ids) == 0 {
		return "：这份文档的样式表里一条样式都没有"
	}
	names := make([]string, 0, len(ids))
	for id := range ids {
		names = append(names, id)
	}
	sort.Strings(names)
	const maxHint = 15
	if len(names) > maxHint {
		return fmt.Sprintf("：该文档有 %d 条样式，前 %d 条 id 是 %s…",
			len(names), maxHint, strings.Join(names[:maxHint], "、"))
	}
	return fmt.Sprintf("：该文档的样式 id 有 %s", strings.Join(names, "、"))
}

// Level 一层属性容器：元素名 + 它内部子元素的合法顺序表。
//
// 它住在底座而不是住在某一族里，因为「docDefaults→rPrDefault→rPr」这条路径同时有两个读者：
// 读侧（Measure 要把文档默认值读回成补丁）与写侧（样式编辑要往下合并）。
// 两份路径清单的差别只要有一处写错，读回来的默认值就和写下去的默认值不是同一档，
// 而「改行距结果字号也跟着变」这种症状没人会归因到路径清单上。
type Level struct {
	Local string
	Table []string
}

// Descend 沿 chain 往下走，任一层不存在就返回 nil（那是「还没建」，不是错误）。
func Descend(host *Node, chain []Level) *Node {
	cur := host
	for _, lv := range chain {
		if cur == nil {
			return nil
		}
		cur = cur.Child(lv.Local)
	}
	return cur
}

// 文档默认值两族的下钻路径。容器顺序出处：ECMA-376 CT_DocDefaults，与 wordcraft
// crates/docx/src/write/mod.rs:650-664 的写出顺序一致（rPrDefault 在前、pPrDefault 在后）。
var (
	DefaultsCharChain = []Level{
		{"docDefaults", DocDefaultsOrder},
		{"rPrDefault", []string{"rPr"}},
		{"rPr", RPrOrder},
	}
	DefaultsParaChain = []Level{
		{"docDefaults", DocDefaultsOrder},
		{"pPrDefault", []string{"pPr"}},
		{"pPr", PPrOrder},
	}
)
