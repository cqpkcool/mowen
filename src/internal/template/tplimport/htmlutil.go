package tplimport

// htmlutil.go：这一包共用的那几枚 DOM 小工具。
//
// 它们原先住在骨架化与槽位化那两本文件里（那两路 2026-10-27 已退场），
// 而结构层（structure.go / templatize.go / rename.go）仍在用同一批口径——
// 尤其 soleTextChild 那一枚：它定义的是「这一处的内容就是一段话」，
// 结构层判「哪个位置是数据位」用的正是同一把尺，两处若各写一份就会漂。
//
// ⚠ 只许放**取值与改树**这种无争议的原子操作；任何带业务判据的东西都不许进来
// （那样它就成了第二个判据出处）。

import (
	"sort"
	"strings"

	"golang.org/x/net/html"
)

// attrVal 取一个属性的值；没有返回空串。
func attrVal(n *html.Node, key string) string {
	for i := range n.Attr {
		if strings.EqualFold(n.Attr[i].Key, key) {
			return n.Attr[i].Val
		}
	}
	return ""
}

// textNode 一枚文本节点（插 {{range}} / {{end}} 用）。
func textNode(s string) *html.Node {
	return &html.Node{Type: html.TextNode, Data: s}
}

// soleTextChild 一个元素里**唯一的非空文本子节点**；没有（或有不止一段内容）返回 nil。
//
// 只认「元素的内容就是一段话」这一种形状：<span>推送床带数据</span> 是，
// <p>共 <b>3</b> 条</p> 不是——后者替换掉那段话只会留下半截结构。
func soleTextChild(n *html.Node) *html.Node {
	var found *html.Node
	count := 0
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Type {
		case html.TextNode:
			if strings.TrimSpace(c.Data) == "" {
				continue
			}
			found = c
			count++
		case html.ElementNode:
			return nil
		}
	}
	if count != 1 {
		return nil
	}
	return found
}

// sortedKeys 排过序的一份键（不合格清单的条序必须每次都一样，否则报错文案会漂）。
func sortedKeys(o map[string]any) []string {
	keys := make([]string, 0, len(o))
	for k := range o {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// splitPath 按点分字段路径拆段（空段整段丢掉："a..b" 与 "a.b" 同形）。
func splitPath(path string) []string {
	var out []string
	for _, seg := range strings.Split(path, ".") {
		if s := strings.TrimSpace(seg); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// badKeyName 一段字段名当不当得起 Go 模板里的 {{.段}}；能当返回空串，不能当返回理由。
//
// 只拦**一定会印不出内容**的那几种：空、以数字开头（{{.1a}} 不是合法 Go 模板语法）、
// 含空白或点以外的分隔符（{{.a b}} 会被当成两个标识符；括号、大括号会撞模板语法自己的符号）。
func badKeyName(seg string) string {
	if seg == "" {
		return "这一段是空的"
	}
	if seg[0] >= '0' && seg[0] <= '9' {
		return "不能以数字开头"
	}
	for _, r := range seg {
		switch r {
		case ' ', '\t', '\n', '(', ')', '{', '}', '[', ']', '|', '&', '"', '\'':
			return "不能含「" + string(r) + "」"
		}
	}
	return ""
}
