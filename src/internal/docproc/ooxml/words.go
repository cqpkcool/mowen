package ooxml

// WordprocessingML 的「块」这一条规则的唯一出处。
//
// 为什么要在低层包里放一条 word 专用的规则：锚点 p:N 的编号完全等于「文档顺序的第 N 个 w:p」，
// 而这条规则现在有三个读者——doc_read 编号、doc_patch 定位、wordproc 排版定位。
// 各自在自家文件里 Filter(elems,"p") 一次就是三份判断，只要有一处对
// 「进不进 sdt」「跳不跳空段落」的处理不同，锚点就整体错位；
// 错位之后读还能读、写也能写，就是不报错，用户只看见「改错了另一段」。
// 所以这里给函数，不给「请参考 impl 那边的写法」。

// LocalWordBlock 承载一个块的元素 local 名。
const LocalWordBlock = "p"

// LocalWordText 承载文本的元素 local 名（<w:t>，前缀不参与判定）。
const LocalWordText = "t"

// PartDocument 正文所在 part 的路径。写侧与读侧都从这里取，别各抄一份字符串。
const PartDocument = "word/document.xml"

// PartStyles 样式表所在 part。它带三个读者：套用样式前的存在性校验、文档默认值
// （w:docDefaults）的读写、命名单元格样式。路径写错的症状是「样式一律找不到」，
// 而那不是真没有——所以只许有这一处。
const PartStyles = "word/styles.xml"

// WordElements 扫描 wordprocessingml 的正文，一趟给出三样：
// 全部元素（建树用）、按文档顺序的块（锚点 p:N 的编号）、以及其中的文本节点。
//
// 为什么把三个返回值捆在一个函数里：它们必须来自**同一次 Scan**。
// 分头扫的话两次偏移在理论上可以一致，实践里只要有一边换了扫描口径（比如
// 文本节点从 w:t 变成也认 w:instrText），锚点与树就错位，而错位不报错。
func WordElements(raw []byte) (elems []Element, blocks []Element, runs []TextRun, err error) {
	elems, runs, err = Scan(raw, LocalNames(LocalWordText))
	if err != nil {
		return nil, nil, nil, err
	}
	return elems, Filter(elems, LocalWordBlock), runs, nil
}

// WordBlocks 扫描 wordprocessingml 的 document.xml 正文，
// 返回按文档顺序排列的块元素（含表格单元格与嵌套控件里的段落）与其中的文本节点。
func WordBlocks(raw []byte) (blocks []Element, runs []TextRun, err error) {
	_, blocks, runs, err = WordElements(raw)
	return blocks, runs, err
}
