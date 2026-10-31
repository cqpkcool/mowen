// namevars.go：那一趟「只起名」的模型调用——合成已在本地做完，模型只交一张名字表。
//
// 它与 import.go 的 Run 是两条并列的路，不是 Run 的一个档位：
// Run 那条路的产出是**整份模板字节**（槽位档只把「读」瘦下来，写仍在模型那边）；
// 这一条路的产出只有 {路径: 名字} 一张表（实测一份 430KB 的协议文档：候选 46 条、表不到 2KB），
// 模板那一份字节由 templatize.go 合成、由 rename.go 逐 token 替换——版式不经过模型的手。
//
// 为什么 Run 那条路要留着：认不出结构的文档（没有 data-outline、或合不出任何族）
// Templatize 回 Applied=false，那种文档确实需要模型照着原文写模板。

package tplimport

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

const (
	// toolNameVars 那颗唯一工具的名字；清单里只有它 + ToolChoice="required" ＝「必须调它」。
	toolNameVars = "name_template_fields"
	// namesField 工具参数里那张名字表的字段名。
	namesField = "names"
	// candsMaxBytes 候选清单进提示词的字节上限。
	//
	// 取 24KB：16 份真机语料里候选最多那份（床带-开放接口，142 条）约 9KB，一条都装得下；
	// 真超了说明这份文档的重复结构多到「读全表」本身成了负担，那种情况下宁可截断并如实报数，
	// 也不把 200KB 塞进上下文——模型读不完就会只给前几条起好名字，剩下的照抄机器名。
	candsMaxBytes = 24 << 10
)

// NameVarsRequest 一次起名调用的入参。
type NameVarsRequest struct {
	// Fields 字段候选（Plan.Cands）：机器路径 + 样板那句话 + 差分证据。
	Fields []Candidate
	// Loops 循环位候选（Plan.LoopCands）：fam1 / list3 这些数组键。
	Loops []Candidate
	// Prompt 用户在上传弹窗里写的那句提示词，可空。
	Prompt string
	// Spec 那一格「怎么写」的说明书，可空（空＝不附加，与 specText 同一口径）。
	Spec string
	// Model 模型名。
	Model string
	// Temperature 采样温度。
	Temperature float64
	// MaxTokens 单次响应上限；<=0 表示不指定。
	MaxTokens int
	// MaxRepair 首轮之外的重问次数；<=0 用 DefaultMaxRepair。
	MaxRepair int
	// Probe 拿这份 Plan 试改一遍、只回不成立的清单（调用方传 Plan.RenameProbe）。
	//
	// 为什么由调用方给函数而不是直接收 *Plan：起名那趟与合成那趟在调用方手里是两步，
	// 收 *Plan 会让本文件反向依赖合成层的状态；给一只回调，判据仍然只有 rename.go 那一处。
	Probe func(map[string]string) []string
	// Sink 逐轮上报的档案出口，可空。见 Request.Sink 与 sink.go 文件头（口径 3）。
	Sink SessionSink
	// Tools 这一趟允许真去调用的工具集，可空。它与那颗输出工具一起下发，
	// 所以「只起名」这一条约束靠的是提示词，而不是清单里只有一颗星。见 Request.Tools。
	Tools ToolSet
	// MaxToolRounds 这一趟真调用工具的次数上限；<=0 用 DefaultMaxToolRounds。
	MaxToolRounds int
}

// NameVarsResult 一次起名调用的产出。
type NameVarsResult struct {
	// Mapping 路径 → 新名字（已过 RenameProbe 的全部判据，调用方可以直接 pl.Rename 它）。
	Mapping map[string]string
	// Attempts 实际烧掉几次模型调用。
	Attempts int
	// Unnamed 候选里没被点到的条数（这些位置保持机器名，见 rename.go 口径 2）。
	Unnamed int
	// Listed 清单上真的列出去了几条（candidateList 的字节闸可能砍掉尾部几条）。
	Listed int
	// Omitted 因为字节上限没列出去的条数——必须如实报，不然用户会以为模型看过了全部。
	Omitted int
}

// NameVars 跑起名循环：重问次数最多 1+MaxRepair，每次以工具参数为唯一产出通道。
//
// 接了 Tools 之后模型调用次数可以超过这个数：每一次真执行工具都要再问一次模型，而那一趟
// 不计入「重问」次数（理由见 Run 里那句注释）。Attempts 报的是实际烧掉的次数，不是轮数。
//
// 这里只判「路径在不在候选集上」那一道；名字本身能不能用（撞不撞机器名形状、模板上有没有落点、
// 数据里走不走得通）由 RenameProbe 判——判据只有一个出处，不在这条路上再抄一份。
// 漏改是允许的：没点名的位置保持机器名，那只是名字不好看，不是内容出错。
// 为「模型漏了三条」把整趟判死，用户看到的是一句「整理失败」，比三个机器名糟得多。
func NameVars(cli Chat, req NameVarsRequest) (NameVarsResult, error) {
	if cli == nil {
		return NameVarsResult{}, errors.New("没有可用的模型客户端，无法给模板字段起名")
	}
	total := len(req.Fields) + len(req.Loops)
	if total == 0 {
		return NameVarsResult{}, errors.New("这份模板没有需要起名的位置")
	}
	maxRepair := req.MaxRepair
	if maxRepair <= 0 {
		maxRepair = DefaultMaxRepair
	}
	list, listed, omitted := candidateList(req.Fields, req.Loops)
	reportArtifact(req.Sink, ArtifactCands, "cands.txt", []byte(list))
	specs, maxTool := withTools(nameVarsToolSpecs(), req.Tools, req.MaxToolRounds)
	builder := buildmessage.Default()
	messages := []clientmodel.ChatMessage{
		clientmodel.SystemMessage(nameVarsSystemPrompt(req.Spec)),
		clientmodel.UserMessage(nameVarsUserPrompt(req.Prompt, list, listed, omitted)),
	}

	var lastFatals string
	round := 0
	// calls 实际烧掉几次模型调用：与 Run 同一口径，工具那一维打开后它不再等于 round+1。
	calls := 0
	toolSpent := 0
	for round <= maxRepair {
		cr, err := builder.BuildRequest(messages, buildmessage.Request{
			Model: buildmessage.ModelSpec{
				Model:       req.Model,
				Temperature: req.Temperature,
				MaxTokens:   req.MaxTokens,
			},
			ToolSpecs:  specs,
			ToolChoice: "required",
		})
		if err != nil {
			return NameVarsResult{}, fmt.Errorf("构造起名请求失败：%w", err)
		}
		resp, err := cli.Chat(cr)
		if err != nil {
			return NameVarsResult{}, fmt.Errorf("调用模型起名失败（第 %d 次）：%w", calls+1, err)
		}
		calls++
		idx := round
		reportAssistant(req.Sink, PhaseRename, resp, idx)
		messages = append(messages, resp.ToAssistantMessage())
		// 与 Run 同一形状、同一理由：清单内那几颗先执行先应答，一颗都没执行才算一次重问。
		invoked := dispatchTools(req.Tools, req.Sink, PhaseRename, resp, toolNameVars,
			&messages, &toolSpent, maxTool, idx)
		tc := firstToolCall(resp, toolNameVars)
		if tc == nil {
			if !invoked {
				round++
			}
			// 没走工具那一通道（多半吐了一段正文）：把「只有这一颗工具、必须调它」说破后重问。
			lastFatals = "没有按要求调用 " + toolNameVars + " 工具"
			messages = append(messages,
				clientmodel.UserMessage(noToolInstruction(resp, toolNameVars)))
			continue
		}
		round++
		mapping, fatals := parseNameMapping(argsWithNumbers(tc), req.Fields, req.Loops)
		if len(fatals) == 0 && req.Probe != nil {
			// 名字能不能用由 rename.go 判（撞机器名形状、模板上没有落点、数据里走不通）；
			// 在这一轮就判掉，否则落盘那一步才会炸，用户看到的是一句没有出处的报错。
			fatals = req.Probe(mapping)
		}
		if len(fatals) == 0 {
			return NameVarsResult{
				Mapping:  mapping,
				Attempts: calls,
				Unnamed:  total - len(mapping),
				Listed:   listed,
				Omitted:  omitted,
			}, nil
		}
		lastFatals = strings.Join(fatals, "\n")
		reject := rejectText(fatals)
		messages = append(messages, clientmodel.ToolMessage(tc.ID, toolNameVars, reject))
		reportTurn(req.Sink, Turn{Index: idx, Phase: PhaseRename, Role: RoleTool, Name: toolNameVars, Text: reject})
	}
	return NameVarsResult{}, &ImportError{Mode: ModeConvert, Attempts: calls, Fatals: lastFatals}
}

// nameVarsToolSpecs 那颗唯一工具的 schema：只有 names 一格，值是 {路径: 名字} 的对象。
func nameVarsToolSpecs() jsonx.Array {
	props := jsonx.NewObject()
	props.Put(namesField, jsonx.NewObject().
		Put("type", "object").
		Put("description", "字段名表：键是清单里逐条给出的机器路径（fam1、fam1.f3、fam1.list2.f7、fam1.seg3.f12 这种），"+
			"值是这一位要变成的字段名。不想改的那条整条不要写（它会保持机器名），但**不许**凭空新增清单上没有的路径。").
		Put("additionalProperties", jsonx.NewObject().Put("type", "string")))
	arr := jsonx.NewArray()
	arr.Add(jsonx.NewObject().Put("type", "function").Put("function", jsonx.NewObject().
		Put("name", toolNameVars).
		Put("description", "给这份已经合成好的模板起字段名：只交一张 {机器路径: 字段名} 的表，模板本体与循环结构都不要动").
		Put("parameters", jsonx.NewObject().
			Put("type", "object").
			Put("properties", props).
			Put("required", jsonx.StrArray([]string{namesField})).
			Put("additionalProperties", false))))
	return arr
}

// parseNameMapping 把工具参数里那张 names 读成 {路径: 名字}，只拦两道：
// 值不是字符串、路径不在候选集上。不合格的条目逐条点名回灌（不是整张表作废——
// 表上其它名字照样能用，重问只为让它别再编造不存在的位置）。
func parseNameMapping(args jsonx.Object, fields, loops []Candidate) (map[string]string, []string) {
	if args == nil {
		return nil, []string{namesField + " 必须是一份对象 {…}：键是机器路径，值是字段名"}
	}
	table := jsonx.ToObject(args[namesField])
	if table == nil {
		return nil, []string{namesField + " 这一格必须是一份对象 {机器路径: 字段名}（没交或交了别的形状都不行——只这一张表，没有第二种产出通道）"}
	}
	want := make(map[string]struct{}, len(fields)+len(loops))
	for _, c := range fields {
		want[c.Path] = struct{}{}
	}
	for _, c := range loops {
		want[c.Path] = struct{}{}
	}
	out := make(map[string]string, len(table))
	var fatals []string
	for _, path := range sortedKeys(table) {
		v, isStr := table[path].(string)
		if !isStr {
			fatals = append(fatals, "路径 "+path+" 的值必须是一个字段名（字符串），收到的是别的类型")
			continue
		}
		if _, ok := want[path]; !ok {
			fatals = append(fatals, "路径 "+path+" 不是清单上的任何一位（清单共 "+strconv.Itoa(len(want))+
				" 条，逐条列在上一条消息里）——模板上没有那个位置，凭空加一栏就等于留一处永远填不上值的空洞")
			continue
		}
		out[path] = strings.TrimSpace(v)
	}
	return out, fatals
}

// candidateList 把两类候选拼成清单文本，并数出「真列出去几条、被字节闸砍掉几条」。
//
// 循环位排在字段前面：它决定这一族整体叫什么（一章？一行参数？一条要点？），
// 模型先读到它，后面那些字段名才不会各起各的。
func candidateList(fields, loops []Candidate) (string, int, int) {
	var sb strings.Builder
	listed := 0
	for _, c := range loops {
		if !emitCandidate(&sb, "循环位", c) {
			break
		}
		listed++
	}
	for _, c := range fields {
		if !emitCandidate(&sb, "字段", c) {
			break
		}
		listed++
	}
	return sb.String(), listed, len(fields) + len(loops) - listed
}

// emitCandidate 写一行候选；超过字节上限就回 false（调用方据此停止并如实报未列条数）。
func emitCandidate(sb *strings.Builder, tag string, c Candidate) bool {
	line := tag + " " + c.Path + "｜" + c.Kind + "｜「" + c.Text + "」｜" + c.Why + "\n"
	if sb.Len()+len(line) > candsMaxBytes {
		return false
	}
	sb.WriteString(line)
	return true
}

// nameVarsSystemPrompt 起名的系统提示词。
//
// 三条必须说破的：不碰模板、只能照清单改名、名字要能当数据键。
// 少了第一条它一定会顺手「重写一份更好的模板」——那一趟就白跑了，还会把本地算好的版式换掉。
func nameVarsSystemPrompt(spec string) string {
	var sb strings.Builder
	sb.WriteString("任务只有一个：给一份**已经由本地程序合成好**的 HTML 模板里的数据位置起字段名。\n" +
		"模板的版式、循环结构（{{range}}）、哪些位置做成了数据、哪些留成固定文案——全部已经定好了，" +
		"你一个字都改不了，也不需要改；你只交一张 {机器路径: 字段名} 的表。\n\n" +
		"清单每行是一条待起名的位置，形状是「" +
		candShapeLine + "」：\n" +
		"· 机器路径就是数据里的位置，形如 fam1（第 1 族章节）、fam1.f3（那一族的第 3 枚字段）、" +
		"fam1.list2.f7（那一族里第 2 处循环的某枚字段）、fam1.seg3.f12（那一族里只有部分章节才有的那一处，段名叫 segN）。名字里的数字没有含义，请全部改掉。\n" +
		"· 「样例」是那一位在文档里出现的原话，只给你认内容用，不是要你照抄。\n" +
		"· 「证据」是本地差分得到的理由，说明这一位为什么是数据。\n\n" +
		"字段名的规矩：\n" +
		"1. 用这份文档自己的说法命名（表头写「参数名称」就叫 参数名称，不要叫 fieldName）。\n" +
		"2. 中文、字母、数字、下划线都行；但不能含空格、点、括号这类符号，不能以数字开头。\n" +
		"3. 不许用 famN、listN、segN、fN 这四种形状（那是保留的机器名）。\n" +
		"4. 循环位（kind=loop）是一个数组，名字要能代表「一条记录是什么」：一章就叫 章节，" +
		"一行参数就叫 参数行；可选段（kind=segment）是「有的章节有、有的章节没有」的那一处，名字要能代表那一处是什么：就叫 返回码说明 那种。\n" +
		"5. 拿不准的、或者你认为该保持固定文案的，整条不要写——它会保持机器名，不会出错。\n" +
		"6. 同一个数组里的不同条目要起**同一个名字**：一条路径只能有一个名字。\n")
	if s := strings.TrimSpace(spec); s != "" {
		sb.WriteString("\n用户对这份文档的说法（作参考，不能凌驾上面六条）：\n" + clipRunes(s, specExcerptBytes) + "\n")
	}
	return sb.String()
}

// candShapeLine 清单那一行的形状（提示词与 candidateList 共用一句，免得两处说法漂开）。
const candShapeLine = "档位 机器路径｜身份｜「样例」｜证据"

// nameVarsUserPrompt 那一轮的用户消息：清单 + 用户那句提示词 + 被砍掉的条数。
func nameVarsUserPrompt(userHint, list string, listed, omitted int) string {
	var sb strings.Builder
	sb.WriteString("这份模板合成出了 " + strconv.Itoa(listed) + " 处要做成数据的位置，逐条如下：\n\n")
	sb.WriteString(list)
	if omitted > 0 {
		sb.WriteString("\n另有 " + strconv.Itoa(omitted) + " 处因为清单过长没有列出来——" +
			"请只给上面这些起名，没列出的会保持机器名，不会出错。\n")
	}
	if h := strings.TrimSpace(userHint); h != "" {
		sb.WriteString("\n用户那句提示词（只影响起名的说法，不改变要起名的位置）：\n" + clipRunes(h, 2000) + "\n")
	}
	sb.WriteString("\n请调用 " + toolNameVars + "，只交 names 那张表。")
	return sb.String()
}
