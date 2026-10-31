// Package tplimport 把一份上传的 HTML 整理成「简历模板 + 配套数据」——节点弹窗「模板」那一栏
// 那颗「上传 HTML 文档」按钮背后的后台 agent 循环。
//
// 为什么这里有一条不走画布的 agent 循环：画布那一条（loop/services.Engine.RunForWorker）
// 必须有 worker + task + run 三行库记录才跑得起来，而「上传一份文档、当场整理好」既没有任务，
// 也不该在运行历史里留下一条 run（用户只是在编辑一颗节点）。仓里现存的同形状先例是
// 「AI 新建角色预设」（单次强制 function calling 出结构化 JSON）；
// 本包取两者之长：**强制单颗工具**（结构化产出只从工具参数走，不解析正文）+ **多轮重问**
// （校验不合格就把不合格清单当工具结果回灌，让模型自己改）。
//
// 五条承重口径，改这一层前先读：
//  1. 判据不在本包：什么是「能喂给任意模板的数据」由 render.ValidateDocData 说了算，什么是「一份模板」由
//     render.HasTemplateRefs / ParseTemplate 说了算。这里只组织提示词、跑循环、把结论回灌。
//     在本包再抄一份键清单就是第二把尺（与 loop/nodes/model_constraint.go 口径 1 同源）。
//  2. 分三档，且**模板档不许模型改写模板**：上传的已经是一份能解析的模板时，落盘的模板字节
//     一律是上传那份原文，模型只交配套数据（与「AI 新建角色预设」里 name 一律以用户输入为准
//     同一手法）。用户上传的样式被模型顺手「优化」掉，是一条没有回执的改写。
//  3. 落盘由调用方做，本包一个字节都不写：它只回答「整理出来的是什么、烧了几次、扶正了哪些」，
//     外加把逐轮往来**上报**出去（sink.go 那两枚窄接口，nil 是常态）。
//     这样单测不需要临时目录，也保证「模型失败 ⇒ 盘上什么都不留」由调用方一手决定。
//  4. 失败一律出声：跑满轮数仍不合规返回 *ImportError（带着最后一轮的不合格清单），
//     不回落成「那就存原文吧」——用户要的是能渲染的模板，存一份渲不出来的文件只是把失败推迟。
//  5. 工具这一维由调用方**筛好再交进来**（ToolSet 那三件事）：本包不认识注册表、策略与沙箱，
//     它只决定「哪一颗算产出、其余的交给谁执行」。清单外与预算外都照样要应答那一颗调用，
//     否则 assistant 带着没人应答的 tool_call 进下一次请求，服务端回 400。
package tplimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// Mode 一次导入的档位：由上传那份 HTML 自己决定（Classify），不由用户选。
type Mode string

const (
	// ModeConvert 上传的是一份成品 HTML 文档（没有引用任何数据字段）：要整理成模板语法 + 配套数据。
	ModeConvert Mode = "convert"
	// ModeTemplate 上传的已经是一份能解析的模板：模板原样留着，只补配套数据（口径 2）。
	ModeTemplate Mode = "template"
	// ModeRepair 上传的像模板但语法解析不过：允许模型修语法并补配套数据。
	ModeRepair Mode = "repair"
)

// String 档位的字面值（进日志、回包与提示词）。
func (m Mode) String() string { return string(m) }

// 档位的人话说明，进回包：用户要知道「我传的这份被当成什么处理了」。
//
// ⚠ 这三句只说**整理**那一档干了什么，不许再说「上传的是一份 HTML 文档」（2026-10-23 改）：
// 这一格早就不再只收 HTML，PDF / Word / PPT 都会先被转成 HTML 再进这里，而那一句会被原样念给
// 传 PDF 的用户听——他会以为自己那份被当成 HTML 直接读了，事实上它是从页面图里认出来的。
// 「上传的是哪一种文档」由 ToHTMLResult.Route 那一段念（回包里的 kindDesc），两句各管一半。
const (
	// modeDescConvert 成品文档档的说明。
	modeDescConvert = "已整理成模板语法并生成配套数据"
	// modeDescTemplate 模板档的说明。
	modeDescTemplate = "已是一份模板，模板原样保留，只生成了配套数据"
	// modeDescRepair 修语法档的说明。
	modeDescRepair = "模板语法解析不过，已修好语法并生成配套数据"
)

// DefaultMaxRepair 首轮之外的重问次数缺省值（合计最多 3 次模型调用）。
//
// 取 2 而不是画布约束节点那个 1：这一格是同步等着的（面板显示「正在整理…」），
// 而模板比一份 JSON 更容易在小地方不合格（少一个 {{end}}、把 details 写成数组），
// 多给一次机会比让用户重传一遍划算；再往上就是分钟级的等待，不如如实报死。
const DefaultMaxRepair = 2

// MaxHTMLBytes 能交给模型整理的上传文档上限。
//
// 它比路由那层的单份上限小得多，管的是另一件事：整份文档要原样进提示词，
// 几十万字的 HTML（多半是内联了 base64 图片）光送进去就超了上下文，
// 而失败形状是「模型输出被截断 ⇒ 参数不是合法 JSON」，用户读不出根因是文档太大。
const MaxHTMLBytes = 512 << 10

// Chat 本包需要的那一次对话出口（spi.ModelClient 的子集）。
//
// 刻意不收整个 ModelClient：本包不发流式、不列模型，收窄接口让单测可以用一个
// 只会按剧本回话的 stub 顶替，不必造 provider/baseUrl 那一整套。
type Chat interface {
	// Chat 一次非流式对话。
	Chat(req *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error)
}

// Request 一次导入的全部入参。
type Request struct {
	// ID 落盘用的模板 id（调用方已净化：basename、去扩展名、拒保留名）。
	// 只用于模板命名与报错定位，不参与渲染。
	ID string
	// HTML 上传的原文（成品文档或模板）。
	HTML string
	// Prompt 用户在面板上写的那句提示词，可空（例如「保留双栏布局，联系方式放右上角」）。
	Prompt string
	// Model 模型名（进 ChatRequest.Model）。
	Model string
	// Temperature 采样温度，沿用该员工的模型配置。
	Temperature float64
	// MaxTokens 单次响应上限；<=0 表示不指定（由服务端缺省）。
	MaxTokens int
	// MaxRepair 首轮之外的重问次数；<=0 用 DefaultMaxRepair。
	MaxRepair int
	// Spec 用户上传弹窗里那格「怎么写」的说明书（2026-10-25 用户裁定：默认显示、可手动修改）。
	// 空白＝按 tplimport.DefaultSpec() 执行（理由见 prompt.go 的 specText）；
	// 这一格里**不许**有栏目清单——栏目由文档自己的结构抽，写死了就等于退回泛化之前那一版。
	Spec string
	// Sink 逐轮/逐产物上报的档案出口；nil＝不上报（口径 3 未动：本包照旧一个字节都不写盘）。
	Sink SessionSink
	// Tools 这一趟允许**真去调用**的工具集，已由调用方按策略与白名单筛好。
	// nil＝不开这一维：下发清单与改动前逐字相同（只有那颗输出工具），任何一颗别的调用都按
	// 「清单里没有它」挡掉。挡掉仍然要应答那一条 tool 消息，因为协议按调用条数配对
	// （理由见 dispatchTools 里那半段）。
	Tools ToolSet
	// MaxToolRounds Tools 非 nil 时生效的工具调用次数上限；<=0 用 DefaultMaxToolRounds。
	MaxToolRounds int
}

// Result 一次导入的产出。**尚未落盘**（口径 3）。
type Result struct {
	// Mode 实际走的档位。
	Mode Mode
	// ModeDesc 档位的人话说明（进回包，用户看得懂的那一句）。
	ModeDesc string
	// Template 要落盘的模板字节（HTML + Go 模板语法）。模板档下＝上传原文。
	Template string
	// Data 配套数据（已过 render.ValidateDocData 扶正的那一份字节），与模板同主干存成 <id>.json。
	Data []byte
	// Attempts 实际烧掉几次模型调用。
	Attempts int
	// Notes 数据形状歪但已自动扶正的位置（render.DocReport.Notes），如实告知不当失败。
	Notes []string
	// Refs 整理后的模板引用到的**根名**（{{.文档标题}} 里的 文档标题 那一族，中文栏目名也在其中），
	// 进回包与账面。取 render.DocRoots 而不是旧的 render.TemplateRefs——后者只报简历契约里
	// 那几枚字段名，一份中文栏目的模板会被误判成「整理出了 0 个字段」。
	Refs []string
	// Structural 这份产出是**本地结构层合成**的（true）还是模型写出来的（false）。
	//
	// 调用方据此在回执里点名走了哪条路：版式经不经模型的手，是用户判断「这份模板能不能信」的
	// 第一件事实；不放进 Mode 是因为两档都能合成（ModeConvert 才是那一档）。
	Structural bool
}

// ImportError 跑满轮数仍没拿到一份合规的「模板 + 数据」。
//
// 它带着最后一轮的不合格清单：报错里只写「整理失败」的话，用户既不知道该改提示词还是该换文档，
// 也看不出是模型不听话还是那份文档压根整理不出模板。
type ImportError struct {
	// Mode 走的哪一档。
	Mode Mode
	// Attempts 烧掉几次模型调用。
	Attempts int
	// Fatals 最后一轮的不合格清单（逐行、点名路径）。
	Fatals string
}

// Error 人话报错。
func (e *ImportError) Error() string {
	return "调用模型整理了 " + strconv.Itoa(e.Attempts) + " 次仍没得到一份可用的模板（档位 " +
		string(e.Mode) + "）。最后一轮的不合格之处：\n" + e.Fatals
}

// Classify 一份上传的 HTML 该走哪一档。
//
// 两条判据都来自 render（口径 1）：有没有引用任何字段引用 ⇒ 是不是模板；解析得过不过 ⇒ 要不要修。
// 用通用的 HasTemplateRefs（不限简历契约根名），否则一份引用 {{.Title}} 的通用模板会被误判成「成品文档」。
func Classify(html string) Mode {
	if !render.HasTemplateRefs(html) {
		return ModeConvert
	}
	if _, err := render.ParseTemplate([]byte(html), "uploaded"); err != nil {
		return ModeRepair
	}
	return ModeTemplate
}

// parseErrOf 修语法档要贴进提示词的那一条解析错误（其余档为空串）。
//
// 为什么在 Classify 之外再解析一次：Classify 只回答「走哪一档」，而模型要修的是**具体哪一处**。
// 把「语法解析不过」这一句笼统丢过去，它的常见反应是把整份模板重写一遍——
// 那正是口径 2 要防的事（用户的版式被顺手「优化」掉，且没有任何回执）。
func parseErrOf(html string, mode Mode) string {
	if mode != ModeRepair {
		return ""
	}
	if _, err := render.ParseTemplate([]byte(html), "uploaded"); err != nil {
		return err.Error()
	}
	return ""
}

// modeDesc 档位的人话说明。
func modeDesc(m Mode) string {
	switch m {
	case ModeTemplate:
		return modeDescTemplate
	case ModeRepair:
		return modeDescRepair
	default:
		return modeDescConvert
	}
}

// Run 跑这条导入循环：最多 1+MaxRepair 次模型调用，每次都以「工具调用参数」为唯一产出通道。
//
// 终态只有两种：拿到一份过了判据的模板+数据（Result），或者出错（模型调用失败 / 跑满轮数不合规）。
// 没有「部分成功」那一档：不落盘、不回落存原文（口径 4）。
func Run(cli Chat, req Request) (Result, error) {
	if cli == nil {
		return Result{}, errors.New("没有可用的模型客户端，无法整理模板")
	}
	if strings.TrimSpace(req.HTML) == "" {
		return Result{}, errors.New("上传的文档是空的，没有可整理的内容")
	}
	if len(req.HTML) > MaxHTMLBytes {
		return Result{}, fmt.Errorf("这份文档有 %d KB，超过能交给模型整理的上限 %d KB"+
			"（多半是内联了 base64 图片：把图片改成外链或先删掉再传）",
			len(req.HTML)>>10, MaxHTMLBytes>>10)
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = "resume-template"
	}
	mode := Classify(req.HTML)
	maxRepair := req.MaxRepair
	if maxRepair <= 0 {
		maxRepair = DefaultMaxRepair
	}
	name := ToolName(mode)
	specs, maxTool := withTools(ToolSpecs(mode), req.Tools, req.MaxToolRounds)
	builder := buildmessage.Default()
	messages := []clientmodel.ChatMessage{
		clientmodel.SystemMessage(SystemPrompt(mode, req.Spec, req.HTML)),
		clientmodel.UserMessage(
			UserPrompt(mode, req.Prompt, req.HTML, parseErrOf(req.HTML, mode))),
	}

	var lastFatals string
	round := 0
	// calls 实际烧掉几次模型调用：工具那一维打开后它与 round+1 不再相等（每次真执行都要再问一次）。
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
			return Result{}, fmt.Errorf("构造模板整理请求失败：%w", err)
		}
		resp, err := cli.Chat(cr)
		if err != nil {
			return Result{}, fmt.Errorf("调用模型失败（第 %d 次）：%w", calls+1, err)
		}
		calls++
		// idx 是「第几轮判断」，从 0 起；档案里 assistant 那半条与它对应的 tool 那半条都用它。
		// 不用 round 本身：round 在判产出那一刻就自增了，两条会差一号。
		idx := round
		reportAssistant(req.Sink, PhaseImport, resp, idx)
		messages = append(messages, resp.ToAssistantMessage())

		// 清单内那几颗**先执行**、先应答。为什么必须在判产出之前：协议要求一个 assistant 消息里
		// 每一颗 tool_call 都有一条 tool 消息应答，少答一条，下一次请求就是 400。
		// 不能指望 buildmessage 那一层兜：它会把孤儿对补成「[工具结果缺失，已由系统补齐]」
		// （normalize.go:91）——请求发得出去，但模型读到的是系统故障，而真实原因是这一层漏应答了。
		invoked := dispatchTools(req.Tools, req.Sink, PhaseImport, resp, name,
			&messages, &toolSpent, maxTool, idx)
		tc := firstToolCall(resp, name)
		if tc == nil {
			// 这一轮没有产出。只读文件那种不计重问次数；一颗都没执行（全被名单或预算挡掉）
			// 才算一次——否则编一颗不存在的工具就能白拿一轮，把重问次数整个绕过去。
			if !invoked {
				round++
			}
			// 把「只有这一颗工具、必须调它」说破后重问。与约束节点对「模型一个字都没吐」同一手。
			lastFatals = "没有按要求调用 " + name + " 工具"
			messages = append(messages,
				clientmodel.UserMessage(noToolInstruction(resp, name)))
			continue
		}
		// 同一轮里既读了文件又交了产出：**照收**。那份产出过的是同一套闸，
		// 为它多问一次只会白烧一次分钟级的同步等待。
		round++
		res, fatals := accept(mode, id, req.HTML, tc, resp)
		if len(fatals) == 0 {
			res.Mode = mode
			res.ModeDesc = modeDesc(mode)
			res.Attempts = calls
			res.Refs = render.DocRoots(res.Template)
			return res, nil
		}
		lastFatals = strings.Join(fatals, "\n")
		reject := rejectText(fatals)
		messages = append(messages, clientmodel.ToolMessage(tc.ID, name, reject))
		reportTurn(req.Sink, Turn{Index: idx, Phase: PhaseImport, Role: RoleTool, Name: name, Text: reject})
	}
	return Result{}, &ImportError{Mode: mode, Attempts: calls, Fatals: lastFatals}
}

// dispatchTools 执行这一轮里**不是**输出工具的那几颗调用，并把结果逐条回灌。
// 返回有没有真的执行过——一条都没执行（全被名单或预算挡掉）时调用方要按「没交产出」处理，
// 消耗一次重问次数；否则那些被挡掉的调用会变成一次免费的死循环。
//
// 三步循环（整理、起名、PDF 还原）共用这一枚：工具那一维与产出那一颗是分开的两件事，
// 判据只该写一次，否则三份「答了没有」的口径迟早各漂各的。
func dispatchTools(tools ToolSet, sink SessionSink, phase string,
	resp *clientmodel.ChatResponse, outName string,
	messages *[]clientmodel.ChatMessage, spent *int, maxTool, index int) bool {
	others := otherToolCalls(resp, outName)
	if len(others) == 0 {
		return false
	}
	invoked := false
	for _, tc := range others {
		var out string
		switch {
		case tools == nil || !tools.Allowed(tc.Name):
			// 名单外（这一维没开时＝任何一颗都在名单外；多半是模型编了一颗不存在的工具）：
			// 不执行，但**必须**应答这一颗，并把名单原样念给它——只说「没有这个工具」，
			// 它下一轮会再编一颗。
			//
			// 这一句也修掉了旧形状里的一处静默：以前这一颗调用没人应答，
			// 由 buildmessage 的孤儿桩补成「[工具结果缺失，已由系统补齐]」（normalize.go:91），
			// 模型看到的是系统故障，而真实原因是「它调了一颗清单外的东西」。
			var allowed []string
			if tools != nil {
				allowed = tools.Names()
			}
			out = notInListText(tc.Name, allowed)
		case *spent >= maxTool:
			out = budgetText(maxTool)
		default:
			*spent++
			res, err := tools.Invoke(tc.Name, tc.Args())
			if err != nil {
				res = "工具执行报错：" + err.Error()
			}
			out = res
			invoked = true
		}
		*messages = append(*messages, clientmodel.ToolMessage(tc.ID, tc.Name, out))
		reportTurn(sink, Turn{Index: index, Phase: phase, Role: RoleTool, Name: tc.Name, Text: out})
	}
	return invoked
}

// otherToolCalls 这一轮里不是输出工具的那几颗调用（保持模型给的次序，不去重）。
func otherToolCalls(resp *clientmodel.ChatResponse, outName string) []clientmodel.ToolCall {
	if resp == nil {
		return nil
	}
	var out []clientmodel.ToolCall
	for i := range resp.ToolCalls {
		tc := resp.ToolCalls[i]
		if !strings.EqualFold(tc.TypeOr("function"), "function") || tc.Name == outName {
			continue
		}
		out = append(out, tc)
	}
	return out
}

// notInListText 名单外那一颗的回灌文案：必须把这一趟**真有**的名单念出来，
// 否则模型只能在同一颗幻觉上再试一次。
func notInListText(name string, allowed []string) string {
	list := "这一趟没有任何工具可以调用"
	if len(allowed) > 0 {
		list = "这一趟可用的工具只有：" + strings.Join(allowed, "、")
	}
	return "没有执行 " + name + "：它不在清单里。" + list +
		"\n请只调用清单里的工具取信息，或者直接调用输出工具交完整的一份产出。"
}

// budgetText 预算用尽那一句回灌。说清「上限到了」而不是「不许调用工具」，
// 否则模型会以为清单变了，把已有的信息也重新去捞一遍。
//
// 这一句不说「模板」而说「产出」：三步循环共用 dispatchTools，起名那一步交的是一张名字表。
func budgetText(maxTool int) string {
	return "没有执行这一颗：这一趟调用工具的上限 " + strconv.Itoa(maxTool) +
		" 次已经用完。请用手上已有的信息直接调用输出工具，交完整的一份产出。"
}

// firstToolCall 从响应里取本次要的那一颗工具调用；取不到返回 nil。
//
// 认名字而不是认「第一个调用」：模型偶尔会连带调一个清单外的名字，
// 拿第一个就会去校验一份根本不是产出的参数，然后把「不合格」这句话回灌给它——它会越改越歪。
func firstToolCall(resp *clientmodel.ChatResponse, name string) *clientmodel.ToolCall {
	if resp == nil {
		return nil
	}
	for i := range resp.ToolCalls {
		tc := resp.ToolCalls[i]
		if !strings.EqualFold(tc.TypeOr("function"), "function") {
			continue
		}
		if tc.Name != name {
			continue
		}
		return &resp.ToolCalls[i]
	}
	return nil
}

// argsWithNumbers 把一颗工具调用的参数按「数字保留原文」重新解析一次。
//
// 为什么不直接用 tc.Args()：它走的是缺省 json.Unmarshal，数字一律变成 float64，于是超出精确整数
// 区间（2^53，约 15~16 位）的那一串会把末几位改掉——身份证、长学号那一类。render 那边「数字按文本
// 收下」的容错认的是 json.Number，扶得正形状、扶不回位数，落盘就是一串看着没错、核一遍就错的号码。
// 11 位电话量不到这一处：float64 装得下它，而 Go 的编码器对 1e21 以下的数用定点格式，绕一圈字节照旧
// （这一点是量出来的，先前那句「会变成 1.38e+10」不成立）。能钉住它的是 18 位那一条，
// 见 TestRunKeepsLongDigitsVerbatim。这一处必须自己解一遍。
func argsWithNumbers(tc *clientmodel.ToolCall) jsonx.Object {
	dec := json.NewDecoder(strings.NewReader(tc.Arguments))
	dec.UseNumber()
	var o jsonx.Object
	if err := dec.Decode(&o); err != nil {
		return tc.Args()
	}
	return o
}

// accept 一次工具调用的验收闸：过了返回 (Result, nil)，没过返回 (零值, 不合格清单)。
//
// 五道判据按「先便宜的、先能指名道姓的」排：参数是不是合法 JSON → 数据过不过 render.ValidateDocData
// → 模板从哪来（模板档用上传原文 / 其余用模型交的）→ 模板解析/渲染得过不过
// → 页面里有没有真印出数据的内容。
// 最后那一条是本闸唯一的「语义」判据（见下面那段注释）：一份模板语法完全合法、却通篇不引用数据，
// 落盘之后选中它就是一张白纸——不拦就没有任何回执。
//
// ⚠ 这里**不判栏目**：什么是「该有的栏目」由上传那份文档自己决定（口径 1），
// 旧形状里那一道「渲染出来有没有姓名」是简历业务的判据，2026-10-24 通用化时换成了
// anyValueRendered（数据里的值有没有一处真出现在页面上）。
func accept(mode Mode, id, uploaded string, tc *clientmodel.ToolCall,
	resp *clientmodel.ChatResponse) (Result, []string) {
	if !tc.ArgsValid() {
		// 参数不是合法 JSON：最常见的原因是输出被 max_tokens 截断（一份带内联 CSS 的模板很容易超）。
		// 截断要单独点名，否则模型对着「不是合法 JSON」这句瞎猜，下一轮还是被切在同一处。
		if resp != nil && resp.Truncated() {
			return Result{}, []string{"工具参数不是合法 JSON，而且这一次的输出被 max_tokens 截断了" +
				"（finish_reason=length）。请精简模板里的 CSS（合并选择器、去掉重复声明）后重新交完整的一份"}
		}
		return Result{}, []string{"工具参数不是合法 JSON（arguments 解析失败），请重新交完整的一份"}
	}
	args := argsWithNumbers(tc)

	dataRaw := args.Get(dataField)
	if dataRaw == nil {
		return Result{}, []string{"没有交 " + dataField + "：配套数据是必交的，模板要靠它才渲染得出内容"}
	}
	dataObj := jsonx.ToObject(dataRaw)
	if dataObj == nil {
		return Result{}, []string{dataField + " 必须是一份对象 {…}，不能是字符串或数组"}
	}
	dataBytes, err := json.Marshal(map[string]any(dataObj))
	if err != nil {
		return Result{}, []string{dataField + " 无法序列化：" + err.Error()}
	}
	rep := render.ValidateDocData(dataBytes)
	if !rep.OK() {
		return Result{}, issueLines(rep.FatalsText())
	}

	tpl := args.Str(templateField)
	if mode == ModeTemplate {
		// 口径 2：模板档下模型给的 template 一律丢弃，落盘的是上传那份原文。
		tpl = uploaded
	}
	if strings.TrimSpace(tpl) == "" {
		return Result{}, []string{"没有交 " + templateField + "：整理后的模板是必交的"}
	}
	return verifyTpl(mode, id, tpl, rep)
}

// verifyTpl 一份模板过不过最后那三道闸（引用、解析、渲染得看得见数据）。
//
// 从 accept 里分出来是因为模板现在有**两个来路**（模型交的 / 本地在骨架上合成的），
// 而这三道闸对两路必须完全一样——合成出来的模板既然要落盘、要渲染给用户看，
// 它就没有资格少过任何一道（尤其「渲染出来看得见数据」：合成那一路同样能把字段写歪）。
func verifyTpl(mode Mode, id, tpl string, rep render.DocReport) (Result, []string) {
	if mode == ModeConvert && !render.HasTemplateRefs(tpl) {
		return Result{}, []string{"交上来的模板里没有引用任何数据字段（一处 {{.字段}} 这样的引用都没有）：" +
			"那还是原来那份文档，不是模板。请把文档里的真实内容搬进 " + dataField +
			"，原位置换成 {{.字段}} 引用"}
	}
	if _, err := render.ParseTemplate([]byte(tpl), id); err != nil {
		return Result{}, []string{err.Error() + "。请修正模板语法后重新交完整的一份"}
	}
	out, err := render.RenderBytes([]byte(tpl), id, rep.JSON)
	if err != nil {
		return Result{}, []string{err.Error()}
	}
	// 最后一道是这一格唯一的**语义**判据：渲染出来的页面里要真能看见数据里的内容。
	//
	// 2026-10-24 通用化之前这一道卡的是「渲染结果里有没有姓名」——那是简历业务的判据，
	// 对一份 PPT 整理出来的模板是句胡话（它没有姓名）。通用的问法换成
	// 「数据里写的东西有没有一处真的出现在页面上」：挡的是同一类失败——
	// 模板通篇没有引用配套数据（落盘之后选中它就是一张空页面），
	// 而这在语法上完全合法，不拦就会存下一份看着成功、打开是白纸的模板。
	if want, seen := anyValueRendered(rep.JSON, out); !seen {
		detail := ""
		if want != "" {
			detail = "（例如「" + want + "」这一处就没印出来）"
		}
		return Result{}, []string{"用这份数据渲染出来的页面里看不到数据里的任何内容" + detail + "：" +
			"模板通篇没有一处把 " + dataField + " 里的值印出来（选中它就是一张空页面）。" +
			"请把文档里的真实内容搬进 " + dataField + "，原位置换成 {{.字段}} 引用"}
	}

	return Result{Template: tpl, Data: rep.JSON, Notes: issueLines(rep.NotesText())}, nil
}

// anyValueRendered 配套数据里写的值，有没有至少一处真的出现在渲染结果里。
// 返回 (用来点名的那一个值, 有没有看见)。
//
// 取「长度 ≥ 2 的非空文本」作候选而不是随便挑一个：单字符（标点、一个字母）太容易在
// 一份 CSS 或一段标签属性里偶然出现，命中了也说明不了页面真印出了内容。
// 收集全部候选逐个比对而不是只试第一个：数据里的顺序由模型定，
// 第一个恰好是模板没引用到的那一栏不代表其余也没印出来——那会白退回一轮。
func anyValueRendered(data, out []byte) (string, bool) {
	var generic any
	if err := json.Unmarshal(data, &generic); err != nil {
		return "", true // 解不出来（理论上不会：它刚过 ValidateDocData）就别拿这一道去挡
	}
	cands := make([]string, 0, 8)
	collectTexts(generic, &cands)
	page := string(out)
	for _, c := range cands {
		if strings.Contains(page, c) {
			return "", true
		}
	}
	if len(cands) == 0 {
		return "", false
	}
	return cands[0], false
}

// collectTexts 递归收集一个值里所有「长度 ≥ 2 的非空文本」。
func collectTexts(v any, out *[]string) {
	switch t := v.(type) {
	case string:
		if s := strings.TrimSpace(t); len([]rune(s)) >= 2 {
			*out = append(*out, s)
		}
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys) // 次序定死：同一份数据点名的那一个必须每次都一样，否则报错文案会漂
		for _, k := range keys {
			collectTexts(t[k], out)
		}
	case []any:
		for _, e := range t {
			collectTexts(e, out)
		}
	}
}

// rejectText 回灌给模型的工具结果：不合格清单 + 一句「只改这些、其余原样保留」。
//
// 后半句不是客套：让模型「重新交一份」而不说保留，它会把本来合格的那些栏一起重写，
// 于是每一轮都在不同的地方不合格，轮数白白烧完（画布约束节点的重问提示词同一口径）。
func rejectText(fatals []string) string {
	var sb strings.Builder
	sb.WriteString("没有收下，这一份还不能用。不合格的地方：\n")
	for _, f := range fatals {
		sb.WriteString("- " + f + "\n")
	}
	sb.WriteString("\n请只修正上面这些问题，其余内容原样保留，重新调用工具交**完整**的一份" +
		"（不要只交改动的那几行，也不要输出正文说明）。")
	return sb.String()
}

// noToolInstruction 模型没调工具时那一句重问。
//
// 把它上次吐的正文前 200 字回贴给它：只说「请调用工具」的话，模型常把刚才那段正文再讲一遍，
// 而贴回原文能让它看见「这段话没有地方可去，产出只能从工具参数走」。
func noToolInstruction(resp *clientmodel.ChatResponse, name string) string {
	var sb strings.Builder
	sb.WriteString("你上一次的回复没有调用 " + name + " 工具，所以没有任何产出被收下。")
	sb.WriteString("这一格只认工具调用：整理结果必须作为 " + name + " 的参数交出来，正文里写的内容一律不会被采用。")
	if resp != nil {
		if s := strings.TrimSpace(resp.Content); s != "" {
			sb.WriteString("\n你上一次输出的正文（前 200 字）：" + clipRunes(s, 200))
		}
		if len(resp.ToolCalls) > 0 {
			sb.WriteString("\n你上一次调用的工具名：" + resp.ToolCalls[0].Name +
				"——清单里没有它，只有 " + name + " 一颗。")
		}
	}
	sb.WriteString("\n现在请调用 " + name + " 交完整的一份。")
	return sb.String()
}

// issueLines 把「- 路径：说明」那种多行文本拆成条（回灌与回包都按条走，不是一整段）。
func issueLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
		if l == "" {
			continue
		}
		out = append(out, l)
	}
	return out
}

// clipRunes 按字（不是字节）截断，超出补一个省略号。截中文按字节切会切出半个字。
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
