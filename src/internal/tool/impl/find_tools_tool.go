package impl

import (
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 工具数上百枚，一次全量回灌会把刚省下的上下文又吃回去：列表默认只给 20 枚摘要，
// 完整 schema 只在 name 精确查询（或显式 with_schema 且命中很少）时给。
const (
	findToolsDefaultLimit = 20
	findToolsMaxLimit     = 50
	findToolsMaxNames     = 200
	findToolsMaxDescRunes = 220
	findToolsMaxParams    = 12
	findToolsSchemaHits   = 5
)

// findToolsTool 工具发现（元工具）：按关键词 / 分组 / 只读性检索**当前注册表**里的
// function calling 工具，并可凭精确工具名取回完整参数 JSON Schema。
//
// 为什么持有注册表引用而不是构造期拷一份清单：MCP 桥接、Skills 桥接与经验四枚工具都是
// 启动后经 ReplaceGroup / Register 动态灌进同一张表的（见 app/impl.go 与 web/factory.go）。
// 拷快照会让「刚连上的 MCP server 有哪些工具」永远查不到，而这恰恰是本工具最该答的问题。
//
// 本工具只读、不改任何状态：它不执行被查到的工具，也不替模型改写参数。
type findToolsTool struct {
	*services.BaseTool
	registry services.ToolRegistry
}

// NewFindToolsTool 构造工具发现工具。reg 必须就是最终下发给模型的那张注册表。
func NewFindToolsTool(reg services.ToolRegistry) *findToolsTool {
	return &findToolsTool{
		BaseTool: services.NewBaseTool("find_tools",
			"查找当前系统已注册、可由 function calling 调用的工具（也叫函数/工具清单）。"+
				"当你不确定有没有某个能力、不知道工具确切名字、或需要确认某枚工具的参数名与必填项时用本工具："+
				"给 query 按中文/英文关键词搜工具名、说明、分组与参数名；给 group 精确筛一类；"+
				"给 name 精确工具名则取回该工具**完整的参数 JSON Schema**，照着它组装调用参数。"+
				"names_only=true 可先扫一遍全部工具名；read_only=true 只看只读工具。"+
				"本工具只读，不会执行被查到的工具；清单是系统注册全集，你能否调用仍以本轮下发的 tools 为准"+
				"（若某枚工具没出现在你的可用列表里，需要到员工「可用工具」面板勾选）。",
			true, "core",
			services.Schema(services.Obj(
				"query", services.Str("检索关键词，空格分隔多个词需全部命中；可匹配工具名、中文说明、分组、参数名与参数说明。留空＝不过滤"),
				"name", services.Str("精确工具名。给了它就直接返回这一枚的完整调用定义（含 parameters JSON Schema），忽略其它过滤条件"),
				"group", services.Str("按分组精确过滤，如 file / shell / nuphus_browser / mcp / experience；留空＝全部分组"),
				"read_only", services.Bool("true 只列只读工具；false 只列可写工具；不给＝两者都要"),
				"limit", services.Num("本次最多返回几枚，默认 20、上限 50（仅列表模式生效）"),
				"with_schema", services.Bool("列表里附带完整 parameters JSON Schema。命中超过 5 枚时只为前 5 枚附，避免撑爆上下文"),
				"names_only", services.Bool("只按名称列清单（最多 200 个），适合先看有哪些工具再精确查 schema"),
			))),
		registry: reg,
	}
}

func (t *findToolsTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if args == nil {
		args = jsonx.NewObject()
	}
	if t.registry == nil {
		return "工具检索不可用：本进程没有装配工具注册表，无法列出可用工具。", nil
	}
	all := t.registry.List()
	sort.Slice(all, func(i, j int) bool { return all[i].Name() < all[j].Name() })
	total := len(all)
	if total == 0 {
		return "工具检索：注册表里一枚工具都没有。", nil
	}

	// 精确名优先：这是「查到名字 → 拿完整 schema → 组装调用」这条主路径。
	if name := strings.TrimSpace(args.Str("name")); name != "" {
		for _, tl := range all {
			if tl.Name() == name {
				return t.detail(tl), nil
			}
		}
		return "没有找到名为 " + name + " 的工具（注册表共 " + strconv.Itoa(total) + " 枚）。" +
			"工具名要完全一致、大小写敏感；可改用 query 关键词检索，或 names_only=true 先扫一遍名字。", nil
	}

	query := strings.TrimSpace(args.Str("query"))
	group := strings.TrimSpace(args.Str("group"))
	onlyReadOnly := false
	filterReadOnly := args.Has("read_only")
	if filterReadOnly {
		onlyReadOnly = args.Bool("read_only")
	}
	words := strings.Fields(strings.ToLower(query))

	hits := make([]services.Tool, 0, total)
	for _, tl := range all {
		if group != "" && tl.Group() != group {
			continue
		}
		if filterReadOnly && tl.ReadOnly() != onlyReadOnly {
			continue
		}
		if len(words) > 0 {
			blob := findToolsBlob(tl)
			ok := true
			for _, w := range words {
				if !strings.Contains(blob, w) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		hits = append(hits, tl)
	}

	if len(hits) == 0 {
		return t.noHits(all, query, group, filterReadOnly, onlyReadOnly), nil
	}
	if args.Bool("names_only") {
		return t.namesOnly(hits, total, query, group), nil
	}

	limit := args.IntOr("limit", findToolsDefaultLimit)
	if limit <= 0 {
		limit = findToolsDefaultLimit
	}
	if limit > findToolsMaxLimit {
		limit = findToolsMaxLimit
	}
	shown := hits
	rest := 0
	if len(hits) > limit {
		shown = hits[:limit]
		rest = len(hits) - limit
	}
	withSchema := args.Bool("with_schema")

	var sb strings.Builder
	sb.WriteString("[可用工具检索] 注册表共 " + strconv.Itoa(total) + " 枚，命中 " +
		strconv.Itoa(len(hits)) + " 枚，本次列出 " + strconv.Itoa(len(shown)) + " 枚。\n")
	sb.WriteString("过滤：query=" + findToolsQuote(query) + " group=" + findToolsQuote(group) +
		" read_only=" + findToolsReadOnlyLabel(filterReadOnly, onlyReadOnly) + "；按工具名升序。\n")
	sb.WriteString("用法：name 给精确工具名可取回完整 parameters JSON Schema；names_only=true 先扫全量工具名。\n")
	for i, tl := range shown {
		sb.WriteString("\n" + strconv.Itoa(i+1) + ". " + tl.Name() + " [" + tl.Group() + "] " +
			findToolsMode(tl.ReadOnly()) + "\n")
		sb.WriteString("   说明：" + findToolsClip(tl.Description(), findToolsMaxDescRunes) + "\n")
		sb.WriteString("   参数：" + findToolsParamsBrief(tl) + "\n")
		if withSchema && i < findToolsSchemaHits {
			sb.WriteString("   parameters：" + tl.Parameters().JSON() + "\n")
		}
	}
	if withSchema && len(shown) > findToolsSchemaHits {
		sb.WriteString("\n（with_schema 只为前 " + strconv.Itoa(findToolsSchemaHits) +
			" 枚附完整 schema；要看后面几枚请改用 name 精确查询。）\n")
	}
	if rest > 0 {
		sb.WriteString("\n还有 " + strconv.Itoa(rest) + " 枚未列出：收窄 query / 指定 group / 调大 limit（上限 " +
			strconv.Itoa(findToolsMaxLimit) + "），或 names_only=true 只看名字。\n")
	}
	return sb.String(), nil
}

// detail 精确名分支：直接给 OpenAI tools 数组里那一项，参数名与必填项一次性说清。
func (t *findToolsTool) detail(tl services.Tool) string {
	var sb strings.Builder
	sb.WriteString("[工具详情] " + tl.Name() + " [" + tl.Group() + "] " + findToolsMode(tl.ReadOnly()) + "\n")
	sb.WriteString("说明：" + tl.Description() + "\n")
	sb.WriteString("完整调用定义（tools 数组中的一项，parameters.properties 就是参数表）：\n")
	sb.WriteString(tl.Spec().JSON() + "\n")
	sb.WriteString("调用时按 properties 里的键组装参数，required 列出的必填；" +
		"本清单是系统注册全集，能否调用以你本轮收到的 tools 为准。")
	return sb.String()
}

func (t *findToolsTool) namesOnly(hits []services.Tool, total int, query, group string) string {
	shown := hits
	rest := 0
	if len(hits) > findToolsMaxNames {
		shown = hits[:findToolsMaxNames]
		rest = len(hits) - findToolsMaxNames
	}
	var sb strings.Builder
	sb.WriteString("[可用工具检索·只看名称] 注册表共 " + strconv.Itoa(total) + " 枚，命中 " +
		strconv.Itoa(len(hits)) + " 枚，列出 " + strconv.Itoa(len(shown)) + " 个工具名。\n")
	sb.WriteString("过滤：query=" + findToolsQuote(query) + " group=" + findToolsQuote(group) + "\n")
	for i, tl := range shown {
		if i > 0 {
			if i%10 == 0 {
				sb.WriteString("\n")
			} else {
				sb.WriteString("  ")
			}
		}
		sb.WriteString(tl.Name())
	}
	sb.WriteString("\n\n下一步：把想用的工具名填进 name 参数，取回完整 parameters JSON Schema 再调用。")
	if rest > 0 {
		sb.WriteString("（还有 " + strconv.Itoa(rest) + " 个未列，请收窄 query 或指定 group。）")
	}
	return sb.String()
}

func (t *findToolsTool) noHits(all []services.Tool, query, group string, filterReadOnly, onlyReadOnly bool) string {
	var sb strings.Builder
	sb.WriteString("[可用工具检索] 注册表共 " + strconv.Itoa(len(all)) + " 枚，没有命中的工具。\n")
	sb.WriteString("过滤：query=" + findToolsQuote(query) + " group=" + findToolsQuote(group) +
		" read_only=" + findToolsReadOnlyLabel(filterReadOnly, onlyReadOnly) + "\n")
	counts := map[string]int{}
	for _, tl := range all {
		counts[tl.Group()]++
	}
	groups := make([]string, 0, len(counts))
	for g := range counts {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	sb.WriteString("现有分组（group= 精确匹配）：")
	for i, g := range groups {
		if i > 0 {
			sb.WriteString("、")
		}
		sb.WriteString(g + "(" + strconv.Itoa(counts[g]) + ")")
	}
	sb.WriteString("\n建议：换更短的关键词（工具名多用英文，说明用中文，如 browser、pdf、截图、文件），" +
		"或只给 group、或 names_only=true 先扫全量工具名。")
	return sb.String()
}

// findToolsBlob 检索语料：工具名 + 中文说明 + 分组 + 参数名与参数说明。
// 参数说明也进去，模型按「截图」「路径」这类中文词才查得到对应工具。
func findToolsBlob(tl services.Tool) string {
	var b strings.Builder
	b.WriteString(tl.Name())
	b.WriteString(" ")
	b.WriteString(tl.Description())
	b.WriteString(" ")
	b.WriteString(tl.Group())
	props := tl.Parameters().Obj("properties")
	for _, k := range props.Keys() {
		b.WriteString(" ")
		b.WriteString(k)
		b.WriteString(" ")
		b.WriteString(props.Obj(k).Str("description"))
	}
	return strings.ToLower(b.String())
}

// findToolsParamsBrief 参数摘要：key(类型[,必填]: 说明)，最多 12 个，超出报剩余数。
func findToolsParamsBrief(tl services.Tool) string {
	params := tl.Parameters()
	props := params.Obj("properties")
	keys := props.Keys()
	sort.Strings(keys)
	if len(keys) == 0 {
		return "无参数"
	}
	required := map[string]bool{}
	for _, k := range params.StrList("required") {
		required[k] = true
	}
	shown := keys
	rest := 0
	if len(keys) > findToolsMaxParams {
		shown = keys[:findToolsMaxParams]
		rest = len(keys) - findToolsMaxParams
	}
	parts := make([]string, 0, len(shown))
	for _, k := range shown {
		p := props.Obj(k)
		typ := p.Str("type")
		if typ == "" {
			typ = "any"
		}
		item := k + "(" + typ
		if required[k] {
			item += ",必填"
		}
		if d := strings.TrimSpace(p.Str("description")); d != "" {
			item += ": " + findToolsClip(d, 60)
		}
		parts = append(parts, item+")")
	}
	out := strings.Join(parts, "、")
	if rest > 0 {
		out += " …另有 " + strconv.Itoa(rest) + " 个参数（用 name 精确查询看完整 schema）"
	}
	return out
}

func findToolsMode(readOnly bool) string {
	if readOnly {
		return "只读"
	}
	return "可写"
}

func findToolsReadOnlyLabel(filtered, only bool) string {
	if !filtered {
		return "不限"
	}
	if only {
		return "true"
	}
	return "false"
}

func findToolsQuote(s string) string {
	if s == "" {
		return "(空)"
	}
	return `"` + s + `"`
}

// findToolsClip 按 rune 截断，避免把中文说明切出半个字符。
func findToolsClip(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + "…"
}
