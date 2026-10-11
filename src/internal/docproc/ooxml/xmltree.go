package ooxml

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// Node 一棵极小的 XML 树：只留 OOXML 读取需要的信息。
//
// 不复用 encoding/xml 的显式 struct 反序列化，是因为 OOXML 的 body 是**异构有序**序列
// （段落、表格、嵌套内容控件按原序混排），用 struct 表达就得为每种块都开一个字段，
// 而顺序信息当场丢失——Markdown 的标题层级与列表编号全都依赖原序。
//
// 属性按 local 名索引：w:val / a:val / r:embed 在各自元素里不会撞名，
// 撞名的场合（同一元素上同时出现 val= 与 xml:space= 这种）由 Space 字段自行保留。
type Node struct {
	Local    string
	Space    string
	Attrs    map[string]string
	Children []*Node
	Text     string // 仅叶子/文本节点有意义
}

// Attr 取属性，缺失返回空串。
func (n *Node) Attr(local string) string {
	if n == nil {
		return ""
	}
	return n.Attrs[local]
}

// FirstChild 第一个 local 名命中的直接子节点。
func (n *Node) FirstChild(local string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Local == local {
			return c
		}
	}
	return nil
}

// All 返回全部 local 名命中的直接子节点。
func (n *Node) All(local string) []*Node {
	if n == nil {
		return nil
	}
	var out []*Node
	for _, c := range n.Children {
		if c.Local == local {
			out = append(out, c)
		}
	}
	return out
}

// Walk 深度优先遍历（含自身），供「跨任意层级找某类节点」用。
func (n *Node) Walk(fn func(*Node) bool) {
	if n == nil {
		return
	}
	if !fn(n) {
		return
	}
	for _, c := range n.Children {
		c.Walk(fn)
	}
}

// FindDesc 所有后代里 local 名命中的节点（不含自身）。
func (n *Node) FindDesc(local string) []*Node {
	var out []*Node
	for _, c := range n.Children {
		if c.Local == local {
			out = append(out, c)
		}
		out = append(out, c.FindDesc(local)...)
	}
	return out
}

// ParseTree 解析一个 part 为 Node 树，返回根元素。
func ParseTree(raw []byte) (*Node, error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	var stack []*Node
	var root *Node
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("解析 XML part 失败：%w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &Node{Local: t.Name.Local, Space: t.Name.Space, Attrs: map[string]string{}}
			spaced := map[string]bool{}
			for _, a := range t.Attr {
				key := a.Name.Local
				if _, dup := n.Attrs[key]; dup {
					// OOXML 里读者要的是带前缀的那枚（r:id、r:embed），同名的无前缀属性
					// （p:sldId 的 id="256"）只是界面编号。让带命名空间的占住无前缀键，
					// 调用方一律按 local 取即可，且与属性书写顺序无关——
					// 按先到先得的话，同一份文档换个属性顺序就会读成另一个关系 id。
					if a.Name.Space != "" && !spaced[key] {
						n.Attrs[":"+key] = n.Attrs[key]
						delete(n.Attrs, key)
					} else {
						key = a.Name.Space + ":" + key // 两枚都带前缀且撞名：按 URI 分开存
					}
				}
				n.Attrs[key] = htmlUnescape(a.Value)
				spaced[key] = a.Name.Space != ""
			}
			if len(stack) == 0 {
				root = n
			} else {
				top := stack[len(stack)-1]
				top.Children = append(top.Children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				top.Text += string(t)
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("该 part 里没有 XML 元素（空文件或不是 XML）")
	}
	return root, nil
}

func htmlUnescape(s string) string {
	if !strings.ContainsAny(s, "&#") {
		return s
	}
	return unescapeXML([]byte(s))
}
