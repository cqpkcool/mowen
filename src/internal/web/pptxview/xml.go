package pptxview

import (
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"sort"
	"strconv"
	"strings"
)

// xnode 是 DrawingML / PresentationML 的一枚通用节点：只保留本地名、属性与有序子节点。
// 与 docxview 同一条理由：幻灯片的一枚形状里 sp / pic / graphicFrame / cxnSp 外壳各异，
// 版面框又分住 <a:xfrm> 与 <p:xfrm> 两处，通用树让「按名字下钻」只需一处遍历。
// 属性用本地名索引（r:embed → "embed"），命名空间前缀在 pptx 之间并不稳定。
type xnode struct {
	name  string
	attrs map[string]string
	kids  []*xnode
	text  string
}

func parseXML(s string) (*xnode, error) {
	dec := xml.NewDecoder(strings.NewReader(s))
	var stack []*xnode
	var root *xnode
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xnode{name: t.Name.Local, attrs: map[string]string{}}
			for _, a := range t.Attr {
				n.attrs[a.Name.Local] = a.Value
				// p:sldId 上 id 与 r:id 的本地名都叫 id，通用树按本地名索引会互相盖掉；
				// 关系命名空间那一份另存 r: 前缀，取 rId 时只认这一处，不赌属性书写次序。
				if strings.Contains(a.Name.Space, "relationships") || a.Name.Space == "r" {
					n.attrs["r:"+a.Name.Local] = a.Value
				}
			}
			if len(stack) > 0 {
				stack[len(stack)-1].kids = append(stack[len(stack)-1].kids, n)
			} else if root == nil {
				root = n
			}
			stack = append(stack, n)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(t)
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if root == nil {
		return &xnode{name: "", attrs: map[string]string{}}, nil
	}
	return root, nil
}

func attr(n *xnode, key string) string {
	if n == nil {
		return ""
	}
	return n.attrs[key]
}

func child(n *xnode, name string) *xnode {
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if k.name == name {
			return k
		}
	}
	return nil
}

func children(n *xnode, name string) []*xnode {
	if n == nil {
		return nil
	}
	var out []*xnode
	for _, k := range n.kids {
		if k.name == name {
			out = append(out, k)
		}
	}
	return out
}

// descendant 深度优先找第一枚同名节点（版面框、solidFill、srgbClr 都要穿过好几层）。
func descendant(n *xnode, name string) *xnode {
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if k.name == name {
			return k
		}
		if d := descendant(k, name); d != nil {
			return d
		}
	}
	return nil
}

func esc(s string) string { return html.EscapeString(s) }

// num 读属性里的十进制数，读不出回 0。
func num(n *xnode, key string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(attr(n, key)), 64)
	return v
}

// truth DrawingML 的 b="1"/i="1" 表示开；"0"/"false"/"off" 表示关。
func truth(s string) bool {
	v := strings.ToLower(strings.TrimSpace(s))
	return v != "" && v != "0" && v != "false" && v != "off"
}

// emu2px：1pt = 12700 EMU，1pt = 4/3 px ⇒ px = emu / 9525。
func emu2px(emu float64) float64 { return emu / 9525 }

// pt2px：DrawingML 的 sz 是百分之一磅（2800 = 28pt），spcPts 是百分之一磅。
func pt2px(pt100 float64) float64 { return pt100 / 100 * 4 / 3 }

// rot2deg：a:xfrm@rot 是六万分之一度（5400000 = 90°）。
func rot2deg(rot float64) float64 { return rot / 60000 }

// cssColor 只收 6/8 位十六进制（DrawingML 的 srgbClr val 无 #）；主题色名一律回空，
// 塞进 style 会污染整条规则。图形底色/线条色都走这一句。
func cssColor(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	hex := strings.TrimPrefix(v, "#")
	if len(hex) != 6 && len(hex) != 3 && len(hex) != 8 {
		return ""
	}
	for _, c := range hex {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return ""
		}
	}
	return "#" + hex
}

// solidColor 从一枚 spPr / ln / rPr 里取**直属** a:solidFill 的颜色。
// 只认直属那一枚：descendant 会把描边里的 solidFill 或文字色误当成形状底色。
// srgbClr / sysClr 直读；schemeClr 先按主题表落色，再吃文件里写的亮度/透明度修整。
func solidColor(host *xnode, theme map[string]string) string {
	if host == nil {
		return ""
	}
	fill := child(host, "solidFill")
	if fill == nil {
		return ""
	}
	for _, c := range fill.kids {
		if v := colorFromTag(c, theme); v != "" {
			return v
		}
	}
	return ""
}

func themeColors(parts map[string][]byte, pkg *opcPackage) map[string]string {
	names := sortedPartNames(parts)
	themePart := ""
	for _, name := range masterParts(names) {
		for rid, e := range pkg.table(name) {
			if !strings.HasSuffix(strings.ToLower(e.typ), "/theme") {
				continue
			}
			if p := pkg.target(name, rid); p != "" {
				themePart = p
				break
			}
		}
		if themePart != "" {
			break
		}
	}
	if themePart == "" {
		for _, name := range names {
			n := strings.ToLower(name)
			if strings.HasPrefix(n, "ppt/theme/") && strings.HasSuffix(n, ".xml") {
				themePart = name
				break
			}
		}
	}

	base := map[string]string{}
	if themePart != "" {
		if root, err := parseXML(string(parts[themePart])); err == nil {
			if scheme := descendant(root, "clrScheme"); scheme != nil {
				for _, entry := range scheme.kids {
					for _, c := range entry.kids {
						if v := colorFromTag(c, nil); v != "" {
							base[strings.ToLower(entry.name)] = v
							break
						}
					}
				}
			}
		}
	}
	if len(base) == 0 {
		return map[string]string{}
	}
	theme := map[string]string{}
	for k, v := range base {
		theme[k] = v
	}
	aliases := []string{"bg1", "tx1", "bg2", "tx2", "accent1", "accent2", "accent3", "accent4", "accent5", "accent6", "hlink", "folHlink"}
	if cm := masterClrMap(parts, names); cm != nil {
		for _, alias := range aliases {
			if key := strings.ToLower(attr(cm, alias)); key != "" {
				if v := base[key]; v != "" {
					theme[alias] = v
				}
			}
		}
	}
	defaults := map[string]string{
		"bg1": "lt1", "tx1": "dk1", "bg2": "lt2", "tx2": "dk2",
		"accent1": "accent1", "accent2": "accent2", "accent3": "accent3",
		"accent4": "accent4", "accent5": "accent5", "accent6": "accent6",
		"hlink": "hlink", "folHlink": "folHlink",
	}
	for alias, key := range defaults {
		if theme[alias] == "" {
			if v := base[key]; v != "" {
				theme[alias] = v
			}
		}
	}
	if theme["phClr"] == "" {
		theme["phClr"] = theme["accent1"]
	}
	return theme
}

func sortedPartNames(parts map[string][]byte) []string {
	out := make([]string, 0, len(parts))
	for name := range parts {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func masterParts(names []string) []string {
	var out []string
	for _, name := range names {
		n := strings.ToLower(name)
		if strings.HasPrefix(n, "ppt/slidemasters/") && strings.HasSuffix(n, ".xml") && !strings.Contains(n, "/_rels/") {
			out = append(out, name)
		}
	}
	return out
}

func masterClrMap(parts map[string][]byte, names []string) *xnode {
	for _, name := range masterParts(names) {
		if root, err := parseXML(string(parts[name])); err == nil {
			if cm := descendant(root, "clrMap"); cm != nil {
				return cm
			}
		}
	}
	return nil
}

func colorFromTag(n *xnode, theme map[string]string) string {
	if n == nil {
		return ""
	}
	switch n.name {
	case "srgbClr":
		if c := cssColor(attr(n, "val")); c != "" {
			return applyColorMods(c, n)
		}
	case "sysClr":
		c := cssColor(attr(n, "lastClr"))
		if c == "" {
			switch strings.ToLower(attr(n, "val")) {
			case "windowtext":
				c = "#000000"
			case "window":
				c = "#FFFFFF"
			}
		}
		if c != "" {
			return applyColorMods(c, n)
		}
	case "schemeClr":
		if c := theme[strings.ToLower(attr(n, "val"))]; c != "" {
			return applyColorMods(c, n)
		}
	}
	return ""
}

func applyColorMods(base string, n *xnode) string {
	r, g, b, alpha, ok := rgbOfHex(base)
	if !ok {
		return base
	}
	for _, m := range n.kids {
		v := num(m, "val") / 100000
		switch m.name {
		case "lumMod", "shade":
			r, g, b = r*v, g*v, b*v
		case "lumOff":
			r += (255 - r) * v
			g += (255 - g) * v
			b += (255 - b) * v
		case "tint":
			r = r*v + 255*(1-v)
			g = g*v + 255*(1-v)
			b = b*v + 255*(1-v)
		case "alpha":
			alpha *= v
		}
		r, g, b = clamp255(r), clamp255(g), clamp255(b)
	}
	alpha = clamp255(alpha*255) / 255
	if alpha < 0.999 {
		return fmt.Sprintf("rgba(%d,%d,%d,%.3f)", toByte(r), toByte(g), toByte(b), alpha)
	}
	return fmt.Sprintf("#%02X%02X%02X", toByte(r), toByte(g), toByte(b))
}

func rgbOfHex(s string) (float64, float64, float64, float64, bool) {
	hex := strings.TrimPrefix(strings.TrimSpace(s), "#")
	alpha := 1.0
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	} else if len(hex) == 8 {
		a, err := strconv.ParseUint(hex[6:8], 16, 8)
		if err != nil {
			return 0, 0, 0, 0, false
		}
		alpha = float64(a) / 255
		hex = hex[:6]
	} else if len(hex) != 6 {
		return 0, 0, 0, 0, false
	}
	var vals [3]float64
	for i := range vals {
		v, err := strconv.ParseUint(hex[i*2:i*2+2], 16, 8)
		if err != nil {
			return 0, 0, 0, 0, false
		}
		vals[i] = float64(v)
	}
	return vals[0], vals[1], vals[2], alpha, true
}

func clamp255(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func toByte(v float64) uint8 { return uint8(clamp255(v) + 0.5) }
