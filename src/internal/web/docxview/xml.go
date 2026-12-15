package docxview

import (
	"encoding/xml"
	"html"
	"io"
	"strconv"
	"strings"
)

// xnode 是 OOXML 的一枚通用节点：只保留本地名、属性和有序子节点。
// 用通用树而不是按 w:p/w:r 定义几十个 struct：OOXML 里同一元素在不同命名空间与可选顺序下出现，
// 通用树让「段落里混着 run / hyperlink / bookmark / drawing」这类形状只需一处遍历。
type xnode struct {
	name  string
	attrs map[string]string
	kids  []*xnode
	text  string
}

// parseXML 把一段 OOXML 读成通用树。属性用**本地名**索引（w:val → "val"），
// 因为预览只关心取值，命名空间前缀在 docx 之间并不稳定。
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

// descendant 深度优先找第一枚同名节点（drawing 里找 a:blip 就要穿过 wp:inline/a:graphic 好几层）。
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

// truth w:val="0"/"false"/"off" 表示关；空（只写了 <w:b/>）表示开。
func truth(n *xnode) bool {
	if n == nil {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(attr(n, "val")))
	return v != "0" && v != "false" && v != "off"
}

// twips→px：1pt = 1/72 inch，1 inch = 96 CSS px，1 twip = 1/20 pt ⇒ px = twip * 96 / 1440。
func twips2px(t float64) float64 { return t * 96 / 1440 }

// halfPt→px：w:sz 是半磅，1pt = 4/3 px。
func halfPt2px(h float64) float64 { return h / 2 * 4 / 3 }

func cssColor(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.EqualFold(v, "auto") {
		return ""
	}
	if !strings.HasPrefix(v, "#") {
		v = "#" + v
	}
	// 只收 3/6/8 位十六进制：OOXML 的 w:color 可能是主题色名或非法串，塞进 style 会污染整条规则。
	hex := strings.TrimPrefix(v, "#")
	if len(hex) != 3 && len(hex) != 6 && len(hex) != 8 {
		return ""
	}
	for _, c := range hex {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return ""
		}
	}
	return v
}
