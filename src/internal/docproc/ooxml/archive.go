// Package ooxml 是 Open XML 的低层原语：压缩包定点改写、元素字节定位与关系解析。
//
// 为什么定点改写走「字节偏移 + splice」而不是 decode→改→encode：
// Go 的 xml.Encoder 会自行重新声明命名空间并把前缀改成 a0/aa 之类，
// 而 OOXML 的 document.xml 头部写着 mc:Ignorable="w14 wp14…"——那是**按前缀名**引用的。
// 前缀被改名后 Word 判定为无法忽略扩展、直接拒绝打开。整份 decode/encode 一次，
// 除了目标那几个字符以外全文件的重排都足以改变样式表的字节。
// 所以本包的不变量是：改写只许替换**元素自己的字节区间**（<w:t>／<a:t> 的正文，
// 或 slideproc 那一格的 <a:pPr>／<a:rPr> 整段），其余 part 逐字节原样重写。
// 不许出现的写法是「把整份 XML 重排后再写回去」——那才是让前缀改名、文件报废的那一步。
package ooxml

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Archive 一份 Open XML 包：entry 顺序与解压后的内容。
//
// 顺序必须保留：OOXML 的读取方按 [Content_Types].xml 在首来定位内容类型表，
// archive/zip.Writer 按写入顺序产出，所以这里带 order 而不是遍历 map。
type Archive struct {
	path  string
	order []string
	parts map[string][]byte
}

// Open 读入整个包。非 zip（旧二进制 .doc/.ppt/.xls 就是这个下场）返回可读错误。
func Open(path string) (*Archive, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("打开 Open XML 包失败（不是有效的 .docx/.pptx/.xlsx，或它是 .doc/.ppt/.xls 旧二进制格式）：%w", err)
	}
	defer zr.Close()
	a := &Archive{path: path, parts: make(map[string][]byte, len(zr.File))}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue // 目录 entry 不承载内容
		}
		data, err := readEntry(f)
		if err != nil {
			return nil, fmt.Errorf("读取 %s 失败：%w", f.Name, err)
		}
		if _, dup := a.parts[f.Name]; !dup {
			a.order = append(a.order, f.Name)
		}
		a.parts[f.Name] = data
	}
	return a, nil
}

func readEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// Names 按原始 entry 顺序给出全部 part 名。
func (a *Archive) Names() []string { return append([]string(nil), a.order...) }

// Data 取一个 part 的解压内容。
func (a *Archive) Data(name string) ([]byte, bool) {
	d, ok := a.parts[name]
	return d, ok
}

// Has 判断 part 是否存在。
func (a *Archive) Has(name string) bool { _, ok := a.parts[name]; return ok }

// Put 写入或新增一个 part；新增的排在尾部（[Content_Types].xml 需由调用方自己补 Override）。
func (a *Archive) Put(name string, data []byte) {
	if _, ok := a.parts[name]; !ok {
		a.order = append(a.order, name)
	}
	a.parts[name] = data
}

// Save 原子落盘：先写同目录临时文件再改名覆盖。
//
// 直接 os.WriteFile 到原路径会在写一半时被中断（磁盘满、进程被杀）时留下一个
// 打不开的文档，而用户手上那份是唯一的原件；这里宁可留下 .tmp 也不能毁了原件。
func (a *Archive) Save() error {
	if a.path == "" {
		return fmt.Errorf("docproc: 该 Archive 未关联文件路径，无法落盘")
	}
	dir := filepath.Dir(a.path)
	tmp, err := os.CreateTemp(dir, ".docproc-*.tmp")
	if err != nil {
		return fmt.Errorf("建临时文件失败：%w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		if _, e := os.Stat(tmpName); e == nil {
			os.Remove(tmpName)
		}
	}()
	zw := zip.NewWriter(tmp)
	for _, name := range a.order {
		data, ok := a.parts[name]
		if !ok {
			continue
		}
		w, err := zw.Create(name)
		if err != nil {
			return fmt.Errorf("写入 %s 失败：%w", name, err)
		}
		if _, err := w.Write(data); err != nil {
			return fmt.Errorf("写入 %s 内容失败：%w", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("收尾 zip 失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("刷新临时文件失败：%w", err)
	}
	if err := os.Rename(tmpName, a.path); err != nil {
		return fmt.Errorf("替换原文档失败（文件可能正被 Word/Excel 打开）：%w", err)
	}
	return nil
}

// RelPart 把关系表里的 Target 换成包内 part 名。
//
// baseDir 是**源 part 所在的目录**（"word"、"xl"），不带尾斜杠——OPC 规定关系目标是
// 相对源 part 那个目录的。四种写法都真实存在，缺一种的处理就是「图不见了」而不是报错：
//   - "media/image1.png"：相对基准目录，直接拼。
//   - "/word/media/image1.png"：包根绝对（OPC 的另一种规定写法），去掉前导斜杠就是答案，
//     再叠一层基准目录就多出一层 word/。
//   - "../media/image1.png"：退回上一级，交给 path.Join 的 Clean 处理。
//   - "word/media/image1.png"：目标已经带目录（Word 在某些模板里就这么写）——
//     按猜法处理这一种会多出一层基准目录，于是「存在性判断」与「取内容」分头失败，
//     报错还都指向错误的方向。
//
// 绝对地址（http://…、mailto:…）原样返回：那是给人点的，不是包内路径。
func RelPart(baseDir, target string) string {
	t := strings.ReplaceAll(target, "\\", "/")
	if IsAbsoluteURL(t) {
		return t
	}
	if strings.HasPrefix(t, "/") {
		return strings.TrimPrefix(t, "/")
	}
	t = strings.TrimPrefix(t, "./")
	if baseDir != "" && strings.HasPrefix(t, baseDir+"/") {
		return t
	}
	return path.Join(baseDir, t)
}

// PartDir 源 part 所在的目录（不带尾斜杠；根目录下的 part 回空串）。
func PartDir(part string) string {
	i := strings.LastIndex(part, "/")
	if i < 0 {
		return ""
	}
	return part[:i]
}

// Build 把 parts 打成一个包写到 path（新建文档用，不要求来源 Archive）。
func Build(path string, order []string, parts map[string][]byte) error {
	a := &Archive{path: path, order: order, parts: parts}
	return a.Save()
}
