package pptxview

import (
	"archive/zip"
	"encoding/base64"
	"fmt"
	"io"
	"path"
	"strings"
)

// readParts 打开 pptx（OPC zip），只取预览用得上的部件。
// 与 docxview 同一档闸门：单部件超过 32MB 跳过并记警告；presentation.xml 不在就判不是 pptx。
// 关系表是**按部件**各存一份的（ppt/slides/_rels/slideN.xml.rels），不像 docx 只有一份，
// 所以 rels 也按前缀整族收进来，交给 opcPackage 按需解析。
// SmartArt 另有一套 ppt/diagrams/drawingN.xml 缓存绘制与它自己的图片关系表，整族一并收。
// 真 PowerPoint 会把图放在 ppt/slides/media/、ppt/slideLayouts/media/ 等目录，媒体按包内路径整族收。
func readParts(filePath string) (map[string][]byte, []string, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, nil, fmt.Errorf("不是有效的 pptx（打不开 OPC 包）: %w", err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	var warns []string
	want := func(n string) bool {
		switch {
		case n == "[Content_Types].xml":
			return true
		case n == "ppt/presentation.xml" || n == "ppt/_rels/presentation.xml.rels":
			return true
		case strings.HasPrefix(n, "ppt/slides/") && strings.HasSuffix(n, ".xml"):
			return true
		case strings.HasPrefix(n, "ppt/slides/_rels/") && strings.HasSuffix(n, ".rels"):
			return true
		case strings.HasPrefix(n, "ppt/slideLayouts/") && strings.HasSuffix(n, ".xml"):
			return true
		case strings.HasPrefix(n, "ppt/slideLayouts/_rels/") && strings.HasSuffix(n, ".rels"):
			return true
		case strings.HasPrefix(n, "ppt/slideMasters/") && (strings.HasSuffix(n, ".xml") || strings.HasSuffix(n, ".rels")):
			return true
		case strings.HasPrefix(n, "ppt/theme/") && strings.HasSuffix(n, ".xml"):
			return true
		case strings.HasPrefix(n, "ppt/diagrams/") && (strings.HasSuffix(n, ".xml") || strings.HasSuffix(n, ".rels")):
			return true
		case strings.HasPrefix(strings.ToLower(n), "ppt/") && strings.Contains(strings.ToLower(n), "/media/"):
			return true
		}
		return false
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
	if out["ppt/presentation.xml"] == nil {
		return nil, nil, fmt.Errorf("不是有效的 pptx（缺少 ppt/presentation.xml）")
	}
	return out, warns, nil
}

type relEntry struct {
	target string
	typ    string
}

// opcPackage 把「某部件 + 某个 rId」解成包内另一枚部件的名字。
// pptx 的图不是挂在 document 一份总 rels 上：每张幻灯片有自己的 slideN.xml.rels，
// 版式/母版又各有各的，所以这里按「来源部件」缓存表，不预先全量解码。
type opcPackage struct {
	parts map[string][]byte
	rels  map[string]map[string]relEntry
	built map[string]string
	warns []string
}

func newPackage(parts map[string][]byte) *opcPackage {
	return &opcPackage{parts: parts, rels: map[string]map[string]relEntry{}, built: map[string]string{}}
}

// relsName 一枚部件的关系表住处：ppt/slides/slide1.xml → ppt/slides/_rels/slide1.xml.rels。
func relsName(part string) string {
	dir, base := path.Split(part)
	return dir + "_rels/" + base + ".rels"
}

func (p *opcPackage) table(part string) map[string]relEntry {
	if t, ok := p.rels[part]; ok {
		return t
	}
	t := map[string]relEntry{}
	if data := p.parts[relsName(part)]; len(data) > 0 {
		root, err := parseXML(string(data))
		if err != nil {
			p.warns = append(p.warns, "关系表解析失败: "+relsName(part))
		} else {
			for _, rel := range children(root, "Relationship") {
				id := attr(rel, "Id")
				if id == "" {
					continue
				}
				t[id] = relEntry{target: attr(rel, "Target"), typ: attr(rel, "Type")}
			}
		}
	}
	p.rels[part] = t
	return t
}

// resolve 把 Target 解成包内绝对路径：Target 相对来源部件所在目录，
// "../media/image1.png" 从 ppt/slides/ 起算落在 ppt/media/image1.png。
func resolveTarget(from, target string) string {
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(target, "/")
	}
	return path.Clean(path.Join(path.Dir(from), target))
}

func (p *opcPackage) target(from, rid string) string {
	e := p.table(from)[rid]
	if e.target == "" {
		return ""
	}
	return resolveTarget(from, e.target)
}

func (p *opcPackage) isImage(from, rid string) bool {
	return strings.Contains(strings.ToLower(p.table(from)[rid].typ), "/image")
}

// imageURI 按「这枚形状所在的部件 + rId」取图，编成 data URI；取不到回空。
func (p *opcPackage) imageURI(from, rid string) string {
	if rid == "" {
		return ""
	}
	key := from + "|" + rid
	if v, ok := p.built[key]; ok {
		return v
	}
	name := p.target(from, rid)
	data := p.parts[name]
	if name == "" || len(data) == 0 {
		p.built[key] = ""
		return ""
	}
	uri := "data:" + mimeOf(name) + ";base64," + base64.StdEncoding.EncodeToString(data)
	p.built[key] = uri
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
	case strings.HasSuffix(n, ".wdp"):
		return "image/vnd.ms-photo"
	case strings.HasSuffix(n, ".tif"), strings.HasSuffix(n, ".tiff"):
		return "image/tiff"
	case strings.HasSuffix(n, ".ico"):
		return "image/x-icon"
	case strings.HasSuffix(n, ".emf"), strings.HasSuffix(n, ".wmf"):
		return "application/octet-stream"
	default:
		return "application/octet-stream"
	}
}
