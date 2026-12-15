package docxview

import (
	"archive/zip"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
)

// part 是 zip 里一枚已读出的部件（按名字索引）。
type part struct {
	name string
	data []byte
}

// readParts 打开 docx（OPC zip），只取出预览用得上的那几枚部件。
// 上限与预览端点同一档：单部件超过 32MB 直接跳过并记警告，不让一份畸形包把内存吃光。
func readParts(path string) (map[string][]byte, []string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil, fmt.Errorf("不是有效的 docx（打不开 OPC 包）: %w", err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	var warns []string
	want := func(n string) bool {
		return n == "word/document.xml" || n == "word/styles.xml" ||
			n == "word/_rels/document.xml.rels" ||
			(n == "word/numbering.xml") ||
			(strings.HasPrefix(n, "word/media/")) ||
			(n == "[Content_Types].xml")
	}
	for _, f := range zr.File {
		if !want(f.Name) {
			continue
		}
		if f.UncompressedSize64 > 32<<20 {
			warns = append(warns, "部件过大已跳过: "+f.Name)
			continue
		}
		rc, oerr := f.Open()
		if oerr != nil {
			warns = append(warns, "部件读取失败: "+f.Name)
			continue
		}
		b, rerr := io.ReadAll(rc)
		rc.Close()
		if rerr != nil {
			warns = append(warns, "部件读取失败: "+f.Name)
			continue
		}
		out[f.Name] = b
	}
	if out["word/document.xml"] == nil {
		return nil, nil, fmt.Errorf("不是有效的 docx（缺少 word/document.xml）")
	}
	return out, warns, nil
}

// relEntry 一条关系：rId → 目标部件名。
type relEntry struct {
	id     string
	target string
}

// imageBank 把 rel 里指向图片的 rId 换成 data URI。
// 只在渲染遇到 drawing 时才真正取：word/media 下的字节先按名字存着，不预先全量 base64。
type imageBank struct {
	parts map[string][]byte
	rels  map[string]string // rId → "word/media/xxx"
	warns []string
	built map[string]string // rId → data URI（缓存，一图多引用只编一次）
}

func newImageBank(parts map[string][]byte) *imageBank {
	b := &imageBank{parts: parts, rels: map[string]string{}, built: map[string]string{}}
	b.readRels(parts["word/_rels/document.xml.rels"])
	return b
}

func (b *imageBank) readRels(data []byte) {
	if len(data) == 0 {
		return
	}
	root, err := parseXML(string(data))
	if err != nil {
		b.warns = append(b.warns, "关系表解析失败，图片不会内联")
		return
	}
	for _, rel := range children(root, "Relationship") {
		id := attr(rel, "Id")
		tgt := attr(rel, "Target")
		if id == "" || tgt == "" || !strings.Contains(strings.ToLower(attr(rel, "Type")), "/image") {
			continue
		}
		if strings.HasPrefix(tgt, "/") {
			tgt = strings.TrimPrefix(tgt, "/")
		} else {
			tgt = "word/" + strings.TrimPrefix(tgt, "./")
		}
		tgt = strings.ReplaceAll(tgt, "word/word/", "word/")
		b.rels[id] = tgt
	}
}

func (b *imageBank) uri(rid string) string {
	if rid == "" {
		return ""
	}
	if v, ok := b.built[rid]; ok {
		return v
	}
	name := b.rels[rid]
	if name == "" {
		b.built[rid] = ""
		return ""
	}
	data := b.parts[name]
	if len(data) == 0 {
		b.built[rid] = ""
		return ""
	}
	mime := mimeOf(name)
	uri := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	b.built[rid] = uri
	return uri
}

func mimeOf(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.HasSuffix(n, ".png"):
		return "image/png"
	case strings.HasSuffix(n, ".jpg"), strings.HasSuffix(n, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(n, ".gif"):
		return "image/gif"
	case strings.HasSuffix(n, ".bmp"):
		return "image/bmp"
	case strings.HasSuffix(n, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(n, ".webp"):
		return "image/webp"
	default:
		return "application/octet-stream"
	}
}
