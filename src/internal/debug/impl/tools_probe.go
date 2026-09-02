package impl

import (
	"github.com/mowen/mowen-go/src/internal/debug/model"
	"github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ToolsProbe 诊断探针：列举全部已桥接工具（core / mcp / skill）及分组计数。对应 Java ToolsProbe。
type ToolsProbe struct {
	baseProbe
	source spi.DebugSource
}

// NewToolsProbe 构造。
func NewToolsProbe(source spi.DebugSource) *ToolsProbe {
	return &ToolsProbe{
		baseProbe: baseProbe{
			name:    "tools",
			desc:    "列举全部已桥接工具（core / mcp / skill）及分组计数；可传 group 过滤",
			kind:    model.KindDiagnostic,
			argHint: "group=<core|mcp|skill，可选>",
		},
		source: source,
	}
}

// Run 执行。对应 Java ToolsProbe.run（支持传 group 只看某一组）。
func (p *ToolsProbe) Run(args jsonx.Object) (model.DebugResult, error) {
	filter := ""
	if args != nil {
		filter = args.Str("group")
	}
	tools := p.source.Tools()
	groups := jsonx.NewObject()
	list := jsonx.NewArray()
	for _, t := range tools {
		g := t.Group()
		groups.Put(g, groups.Int(g)+1)
		if filter != "" && filter != g {
			continue
		}
		o := jsonx.NewObject()
		o.Put("name", t.Name())
		o.Put("group", g)
		o.Put("readOnly", t.ReadOnly())
		o.Put("description", t.Description())
		list = append(list, o)
	}
	o := jsonx.NewObject()
	o.Put("total", len(tools))
	o.Put("matched", len(list))
	o.Put("groups", groups)
	if filter != "" {
		o.Put("group", filter)
	}
	o.Put("tools", list)
	return model.Success(o), nil
}
