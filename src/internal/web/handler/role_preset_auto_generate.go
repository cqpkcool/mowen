package handler

// 「AI 新建角色预设」：用户只给一个角色名，其余字段（角色定位 / 系统提示词 / 工作模式 /
// 默认工具白名单）由一次 function calling 让模型自己写下来。人工只在「编辑」步出现。
//
// 与 tplimport 的多轮工具循环不同，这里走单次 Chat + tool_choice=required
// + 处理器落库），但有两处刻意不同，改动前请先读完理由：
//   1. 下发给模型的 tools 数组用的是注册表里那颗 create_role_preset **自己的 Spec()**，
//      不是手抄一份 schema。手抄的那份和工具本体一定会分叉：分叉之后模型按抄本填的字段
//      名，智能体在对话里调同一颗工具时就不认了。
//   2. name 一律以用户输入为准，模型给的 name 直接丢弃。它改一个字，列表里就会出现一个
//      和用户所想不同的角色，而用户无从察觉。

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// presetToolExcludedGroups 与前端 14-model-table-config.js 的 EXCLUDE_GROUPS 同源：
// skill / mcp 两类工具各有自己的面板，出现在默认工具白名单里 = 维护界面上根本勾不出这一项，
// 用户下次点保存还会把它静默丢掉。跨语言围栏见 web 包 role_preset_default_tools_fence_test.go。
var presetToolExcludedGroups = map[string]bool{"skill": true, "mcp": true}

const (
	// presetNameMaxRunes 与手填表单的 maxlength=40 对齐：AI 路径不能比人填路径更宽。
	presetNameMaxRunes = 40
	presetRoleMaxRunes = 40
	// presetToolDescRunes 每条工具描述进 prompt 的截断长度。全量描述会把清单撑成上万字，
	// 而模型选工具需要的只是「它是干什么的」这一句。它是**正文**上界：超出的部分切到 80 字
	// 再补一个省略号（truncateRunes 的口径），所以一条描述总长最多 81 字。
	presetToolDescRunes = 80
	// presetPromptMinRunes 提示词短于这个数就是没生成出东西（存下来只会得到一个空壳角色）。
	presetPromptMinRunes = 20
	// presetLoopDescRunes 每类画布进 prompt 的那句职责说明的上界。
	// 取 60 字：knowledge-qa / word-doc 那两条完整描述上百字，全量进来会把工具清单挤到
	// 后面去（模型对长 prompt 尾部的注意力最低），而 60 字足够把「这张画布产出什么」说清。
	presetLoopDescRunes = 60
)

// presetToolEntry 进 prompt 的一条候选工具。
type presetToolEntry struct {
	Name string
	Desc string
	// Domain 域标识（presetToolDomainOf 的返回），只用于把清单分节渲染进 prompt 与写围栏测试。
	Domain string
}

// visiblePresetTools 注册表里「能被写进 default_tools、且在维护面板里勾得出来」的工具集，按名字排序。
func visiblePresetTools(reg tsvc.ToolRegistry) []presetToolEntry {
	if reg == nil {
		return nil
	}
	var out []presetToolEntry
	for _, tl := range reg.List() {
		if tl == nil || presetToolExcludedGroups[tl.Group()] {
			continue
		}
		name := strings.TrimSpace(tl.Name())
		if name == "" {
			continue
		}
		out = append(out, presetToolEntry{
			Name: name,
			Desc: truncateRunes(strings.Join(strings.Fields(tl.Description()), " "), presetToolDescRunes),
			// 没登记的工具照样进清单（模型得看得见它），只是落进未分类节；
			// 「该不该登记」是 role_preset_domain_fence_test.go 的判据，不是这里的。
			Domain: presetToolDomainOf(name),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// filterPresetTools 把模型给的白名单与可见集求交。
//
// 四条口径，缺一条就会存进一个用不了的角色：
//   - present=false（模型压根没给这个键）→ kept 是 nil：该预设「不限制」，套用它的员工保持原勾选；
//   - 给了非空数组但全不在注册表里（模型现编了一串名字）→ 按「不限制」存，而不是存成一个
//     零工具角色：零工具的员工一个工具都调不动，比"没限制"坏得多，且没人会想到是名字写错了；
//   - 给了显式空数组 → kept 是空切片：模型真的认为这个角色不需要工具，尊重它；
//   - 重复名字只留一份，前后空白剥掉 —— 模型常在数组里混入 " read_file"。
func filterPresetTools(given []string, present bool, catalog []presetToolEntry) (kept []string, dropped []string) {
	dropped = []string{}
	if !present {
		return nil, dropped
	}
	known := make(map[string]bool, len(catalog))
	for _, e := range catalog {
		known[e.Name] = true
	}
	seen := map[string]bool{}
	kept = []string{}
	for _, raw := range given {
		n := strings.TrimSpace(raw)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if known[n] {
			kept = append(kept, n)
		} else {
			dropped = append(dropped, n)
		}
	}
	if len(kept) == 0 && len(given) > 0 {
		return nil, dropped
	}
	sort.Strings(kept)
	return kept, dropped
}

// forcedCreatePresetSpec 只把 create_role_preset 一颗工具下发给模型。
// 配合 tool_choice="required"（ChatRequest.ToolChoice 是字符串，只认 auto/required/none）
// 等价于「必须调它」：清单里只有这一颗可选。
func forcedCreatePresetSpec(reg tsvc.ToolRegistry) (jsonx.Array, error) {
	tl := reg.Get("create_role_preset")
	if tl == nil {
		return nil, common.ErrInternal("工具注册表里没有 create_role_preset，AI 新建角色预设无法强制走它", nil)
	}
	arr := jsonx.NewArray()
	arr.Add(tl.Spec())
	return arr, nil
}

// extractCreatePresetArgs 从响应里取 create_role_preset 的调用参数；取不到返回 nil。
func extractCreatePresetArgs(resp *clientmodel.ChatResponse) jsonx.Object {
	if resp == nil {
		return nil
	}
	for _, tc := range resp.ToolCalls {
		if !strings.EqualFold(tc.TypeOr("function"), "function") || tc.Name != "create_role_preset" {
			continue
		}
		if !tc.ArgsValid() {
			return nil
		}
		return tc.Args()
	}
	return nil
}

func autoPresetSystemPrompt() string {
	return "你是这个 AI 员工系统的角色设计师。用户只给出一个角色名，你要把它补全成一张可用的角色卡。\n" +
		"\n" +
		"## 输出方式（硬性）\n" +
		"你的回复**只能是一次 `create_role_preset` 工具调用**，不允许输出自然语言、markdown 或 JSON 块，" +
		"调用完成后不要输出任何结尾说明。\n" +
		"\n" +
		"## 字段写法\n" +
		"· name：**原样使用用户给的角色名**，一个字都不要改、不要加前后缀。\n" +
		"· role：一句话角色定位（如「后端性能调优 / 技术顾问」），具体到方向，不要写「专业人士」这种套话。\n" +
		"· systemPrompt：该角色的系统提示词，长度 ≥ 80 字，用中文，按「职责 → 工作风格（3-5 条 bullet）→ 边界与约束」组织。" +
		"它决定这个角色干活的样子，写空话等于没写。\n" +
		"· mode：assistant（直接干活）/ plan（先出计划再执行）/ ask（只答不做），三选一。\n" +
		"· loopType：这个角色该跑哪种 agentloop 画布，只能从下方「可选画布类型」清单里取一个字面值。" +
		"按**产出形态**选，不要按角色名听起来像什么选：\n" +
		"  - 产物要在浏览器里被验证（页面、前端交互）→ e2e-test；要出图/交付 PSD → ps-designer；" +
		"要排版 .docx → word-doc\n" +
		"  - 只回答、不碰任何东西（问答、写作、审稿）→ simple；要靠常驻内核跑代码 → codeact；" +
		"多个角色互相挑刺达成共识 → peer-debate；只依据知识库资料作答 → knowledge-qa\n" +
		"  - 剩下那些「想一步、调一次工具、再看结果」的通用干活角色 → standard；" +
		"反复读大段命令输出改代码的角色 → react；要先拆步骤再逐步推进的 → plan-execute；" +
		"职责混杂、需要先分诊的 → intent-router\n" +
		"  - 拿不准就**整格留空**（不表态）。留空的意思是「套用它的员工沿用自己现有的画布」，" +
		"这比替用户挑错一张画布要好；乱填一张则会让他新建的员工跑一条根本不是为这个角色铺的流程。\n" +
		"· defaultTools：这个角色**真正用得上**的工具白名单，每项必须是下方清单里出现过的名字，一字不差。" +
		"清单里没有合适的就返回空数组。绝不要自己发明工具名——写了不存在的名字等于没写。\n" +
		"  参考判断：这个角色要产出什么，就得配上产出它所需的读写/检索/执行类工具；用不上的（比如纯文案角色不需要跑终端命令）不要塞进去。\n" +
		"  清单按域分了节，每节标题下那句「什么角色用得上」就是这一域的归属：**不属于这个角色的域就整域不要碰**，" +
		"不要因为同族里有几枚名字眼熟就顺手带上。\n" +
		"  与 loopType 一起想：你选了 ps-designer / e2e-test / word-doc / wechat-reply，" +
		"这张画布的节点上另写了一份工具名单，运行期取的是两份名单的**交集**——" +
		"所以那个角色要产出的东西所必需的工具（也就是那张画布自己放行的那些）必须出现在这里，" +
		"否则这个角色一个工具都调不动。\n"
}

// autoPresetUserPrompt 拼这次生成的用户消息：角色名 + 补充说明 + 已有预设 + 按域分节的工具清单 + 画布类型清单。
func autoPresetUserPrompt(name, hint string, catalog []presetToolEntry, existing []*daosvc.RolePreset) string {
	var b strings.Builder
	b.WriteString("## 角色名（必须原样使用）\n")
	b.WriteString(name)
	b.WriteString("\n\n## 用户补充说明\n")
	if hint == "" {
		b.WriteString("（无，按角色名自行判断这个角色的职责与产出）\n")
	} else {
		b.WriteString(hint)
		b.WriteString("\n")
	}
	b.WriteString("\n## 已有角色预设（避免定位雷同）\n")
	if len(existing) == 0 {
		b.WriteString("（暂无）\n")
	} else {
		names := make([]string, 0, len(existing))
		for _, p := range existing {
			names = append(names, p.Name+"（画布="+presetLoopTypeOrUnset(p.LoopType)+"）")
		}
		b.WriteString(strings.Join(names, "、"))
		b.WriteString("\n")
	}
	b.WriteString("\n## 可选画布类型（loopType 只能取冒号左边的字面值）\n")
	b.WriteString(presetLoopTypeCatalogLines())
	b.WriteString("\n## 可选工具清单（defaultTools 只能从这里选，共 ")
	b.WriteString(strconv.Itoa(len(catalog)))
	b.WriteString(" 项，按域分节）\n")
	b.WriteString(presetGroupedToolLines(catalog))
	b.WriteString("\n## 现在请调用 create_role_preset 补全这个角色。\n")
	return b.String()
}

// presetLoopTypeOrUnset 把预设的画布类型渲染成一句人话，供「已有预设」那一节去雷同用。
// 空串渲染成「未定」而不是留白：模型看到一串没有画布信息的旧卡，会以为这个系统不分画布。
func presetLoopTypeOrUnset(t string) string {
	if strings.TrimSpace(t) == "" {
		return "未定"
	}
	return t
}

// presetLoopTypeCatalogLines 渲染 13 类画布：`type：label —— 一句职责`。
//
// 一句职责取 LoopTemplateTypes() 的 description 首句（按「。」切），不自己复述：
// 那份描述是画布下拉框里用户看到的同一句话，复述一遍就会出现「模型按 A 选、用户按 B 看」的两套说法。
func presetLoopTypeCatalogLines() string {
	var b strings.Builder
	for _, m := range loopdao.LoopTemplateTypes() {
		b.WriteString("- ")
		b.WriteString(m.Type)
		b.WriteString("：")
		b.WriteString(m.Label)
		if s := firstSentence(m.Description); s != "" {
			b.WriteString(" —— ")
			b.WriteString(s)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// firstSentence 取中文描述的第一句；没有句号时整句返回，但截到 presetLoopDescRunes 字为止
// （knowledge-qa / word-doc 那两条描述有上百字，全量进 prompt 会把工具清单挤到后面去）。
func firstSentence(s string) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if i := strings.Index(s, "。"); i > 0 {
		s = s[:i]
	}
	return truncateRunes(s, presetLoopDescRunes)
}

// presetGroupedToolLines 按域分节渲染工具清单：每节一行标题 + 一行归属说明 + 该域的工具。
//
// 节序取 presetToolDomains 的声明序，未分类永远排最后；域内保持 visiblePresetTools 的名字序。
// 空域整节跳过（注册表里没这一族工具时，不该在 prompt 里留一句「这一域什么都没有」占位）。
func presetGroupedToolLines(catalog []presetToolEntry) string {
	byDomain := map[string][]presetToolEntry{}
	for _, e := range catalog {
		byDomain[e.Domain] = append(byDomain[e.Domain], e)
	}
	order := make([]string, 0, len(presetToolDomains)+1)
	for _, d := range presetToolDomains {
		if len(byDomain[d.Key]) > 0 {
			order = append(order, d.Key)
		}
	}
	if len(byDomain[presetToolDomainUncategorized]) > 0 {
		order = append(order, presetToolDomainUncategorized)
	}
	var b strings.Builder
	for _, key := range order {
		b.WriteString("### ")
		b.WriteString(presetDomainTitle(key))
		b.WriteString("（")
		b.WriteString(strconv.Itoa(len(byDomain[key])))
		b.WriteString(" 项）：")
		b.WriteString(presetDomainFit(key))
		b.WriteString("\n")
		for _, e := range byDomain[key] {
			b.WriteString("- ")
			b.WriteString(e.Name)
			if e.Desc != "" {
				b.WriteString("：")
				b.WriteString(e.Desc)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

// autoGenerate POST /api/ai/role-presets/auto-generate。
// 入参 {name, hint?}；出参 {preset, droppedTools, model}。
func (h *RolePresetHandler) autoGenerate(c *services.Ctx) error {
	b := c.Body()
	name := strings.TrimSpace(b.Str("name"))
	if name == "" {
		panic(common.ErrBadRequest("请先填写角色名称：AI 需要它作为这个角色的名字"))
	}
	if utf8.RuneCountInString(name) > presetNameMaxRunes {
		panic(common.ErrBadRequest("角色名称请控制在 " + strconv.Itoa(presetNameMaxRunes) + " 字以内"))
	}
	hint := strings.TrimSpace(b.Str("hint"))
	if h.tools == nil {
		panic(common.ErrInternal("工具注册表未装配：AI 无法为该角色匹配默认工具", nil))
	}
	existing, err := h.presets.List()
	if err != nil {
		rethrow(err, "读取角色预设失败")
	}
	// 重名必须在调模型之前拦下：否则为一个必然失败的请求花掉一次生成，
	// 用户等的还是同一个体感时长。
	for _, p := range existing {
		if p.Name == name {
			panic(common.ErrDuplicateName(name))
		}
	}
	catalog := visiblePresetTools(h.tools)
	if len(catalog) == 0 {
		panic(common.ErrInternal("工具注册表里没有可下发的工具：AI 无法为该角色匹配默认工具", nil))
	}

	mc := h.presetModelConfig()
	cli, cliErr := modelClientFactory(mc)
	if cliErr != nil {
		panic(common.WrapBizError(common.CodeModelNotConfigured,
			"初始化模型客户端失败（provider="+mc.Provider+"，model="+mc.Model+"）："+cliErr.Error(), cliErr))
	}
	specs, specErr := forcedCreatePresetSpec(h.tools)
	if specErr != nil {
		rethrow(specErr, "装配 create_role_preset 工具 schema 失败")
	}
	cr, berr := buildmessage.Default().BuildRequest(
		[]clientmodel.ChatMessage{
			clientmodel.SystemMessage(autoPresetSystemPrompt()),
			clientmodel.UserMessage(autoPresetUserPrompt(name, hint, catalog, existing)),
		},
		buildmessage.Request{
			Model:      buildmessage.ModelSpec{Model: mc.Model, MaxTokens: 4096},
			ToolSpecs:  specs,
			ToolChoice: "required",
		},
	)
	if berr != nil {
		rethrow(berr, "构造角色预设生成请求失败")
	}
	resp, chatErr := cli.Chat(cr)
	if chatErr != nil {
		rethrow(chatErr, "调用 LLM 失败")
	}
	args := extractCreatePresetArgs(resp)
	if args == nil {
		panic(common.ErrInternal("AI 没有按 function calling 产出角色设定（未返回合法的 create_role_preset 调用；"+
			"finish_reason="+respFinish(resp)+"，content 前 100 字："+truncateRunes(respContent(resp), 100)+"）", nil))
	}

	prompt := strings.TrimSpace(args.Str("systemPrompt"))
	if utf8.RuneCountInString(prompt) < presetPromptMinRunes {
		panic(common.ErrInternal("AI 生成的系统提示词过短（"+strconv.Itoa(utf8.RuneCountInString(prompt))+
			" 字），没有落库，请在编辑里手动补全后保存", nil))
	}
	given, present := presetToolsArg(args)
	kept, dropped := filterPresetTools(given, present, catalog)
	loopType, rejectedLoop := parsePresetLoopTypeArg(args.Str("loopType"))
	// 过闸。递给它的 present 刻意取 kept != nil 而不是上面那个 present：
	// 模型给了一串全是编造的名字时，filterPresetTools 已经把它折成「不限制」（nil）存下来了，
	// 这时替它写一份画布名单，等于把「AI 瞎编 → 按不限制存」这条既有口径悄悄改掉。
	align := alignPresetToolsToCanvas(loopType, kept, kept != nil, catalog)
	rp := &daosvc.RolePreset{
		Name:         name,
		Role:         truncateRunes(strings.TrimSpace(args.Str("role")), presetRoleMaxRunes),
		SystemPrompt: prompt,
		Mode:         normalizePresetMode(args.Str("mode")),
		DefaultTools: align.Tools,
		LoopType:     loopType,
		BuiltIn:      false,
	}
	created, err := h.presets.Create(rp)
	if err != nil {
		rethrow(err, "创建角色预设失败")
	}
	log.Info("AI 生成角色预设 " + created.ID + " / " + created.Name)
	h.emit()
	c.Ok(jsonx.NewObject().
		Put("preset", created.ToJSON()).
		Put("droppedTools", jsonx.StrArray(dropped)).
		// 画布↔工具这四格是「AI 替用户改了什么」的完整交代，前端逐格点名，不许合并成一句「已对齐」：
		// addedTools=按画布节点名单补进来的；canvasUnmetTools=画布要但当前没注册的（这张画布跑不起来）；
		// rejectedLoopType=AI 给了个不认识的画布类型（已按不表态存）；canvasDisabledTools=画布关了工具却还给了勾选。
		Put("addedTools", jsonx.StrArray(align.Added)).
		Put("canvasUnmetTools", jsonx.StrArray(align.Unmet)).
		Put("rejectedLoopType", rejectedLoop).
		Put("canvasDisabledTools", align.DisabledNote).
		Put("model", mc.Provider+"/"+mc.Model))
	return nil
}

// presetModelConfig 取全局默认模型：角色预设不属于任何员工，用「基础信息维护 → 模型配置」
// 里那份全局默认最贴切（也避免把生成挂到某个恰好配了密钥的员工身上，语义上说不通）。
func (h *RolePresetHandler) presetModelConfig() cfg.ModelConfig {
	var mc cfg.ModelConfig
	if h.owner != nil && h.owner.modelConfigs != nil {
		mc = h.owner.defaultModel()
	}
	if strings.TrimSpace(mc.Provider) == "" || strings.TrimSpace(mc.Model) == "" {
		panic(common.ErrBadRequest("还没有配置全局默认模型（更多功能 → 基础信息维护 → 模型配置），AI 新建需要一个能用的模型"))
	}
	return mc
}

// normalizePresetMode 只认三档，模型给的其它值一律回落 assistant。
func normalizePresetMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "plan", "ask":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return "assistant"
	}
}

// presetToolsArg 区分「没表达」与「给了空数组」：前者不限制，后者零工具。
// 键缺失、值为 null、或值根本不是数组（模型写成一串逗号分隔文本）都算没表达 ——
// 「不像话」不该被翻译成「这个角色一个工具都不许用」。
func presetToolsArg(args jsonx.Object) ([]string, bool) {
	if args == nil {
		return nil, false
	}
	arr := jsonx.ToArray(args.Get("defaultTools"))
	if arr == nil {
		return nil, false
	}
	return jsonx.ToStrList(arr), true
}

func respFinish(resp *clientmodel.ChatResponse) string {
	if resp == nil {
		return "nil"
	}
	return resp.FinishReason
}

func respContent(resp *clientmodel.ChatResponse) string {
	if resp == nil {
		return ""
	}
	return resp.Content
}
