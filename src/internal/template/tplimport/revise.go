package tplimport

// revise.go：「按提示词改一份已经在用的模板」那一趟后台 agent 循环
// （节点弹窗「模板」那一栏「改模板」页签里那颗「按提示词改」的后端）。
//
// 它与 import.go 那条导入循环同形（强制单颗工具 + 多轮重问 + 判据全在 render），
// 只在三处刻意不同，改这一层前先读：
//  1. **不碰配套数据**：改的是模板，那一对里的 <id>.json 原样留着（改配色不该把里面的内容也换掉）。
//     所以这一趟的工具只收 template 一枚参数，验收也不再要求 data。
//  2. **不重新分类档位**：导入那一趟要按「上传的是成品文档还是模板」分三档，因为它决定
//     「模不模型改写模板」；这一趟的输入**一定是模板**（面板里选中那一行），档位没有第二种取法。
//     原模板恰好解析不过时也不报死——语法错正是「改」的合理对象之一，提示词里点名让它顺手修好。
//  3. **验收多一道「改完还能渲」**：模板可能被改到语法合法但渲染不过（{{range}} 里用错了字段路径），
//     所以这一趟拿它现有的配套数据真渲一遍（没有数据就用一份空对象），渲不过退回重问。

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// ReviseRequest 一次「按提示词改模板」的全部入参。
type ReviseRequest struct {
	// ID 模板 id（调用方已保证它在库里）。只用于报错定位与模板命名，不参与渲染。
	ID string
	// HTML 当前模板源码（面板代码格里那一版：可能是用户手改过还没保存的）。
	HTML string
	// Prompt 用户的那句改法，可空（空＝只把语法之类的问题修好，其余不动）。
	Prompt string
	// Data 这份模板现有的配套数据（只用于验收时真渲一遍，可空——空就用一份空对象）。
	Data string
	// Model 模型名（进 ChatRequest.Model）。
	Model string
	// Temperature 采样温度，沿用该员工的模型配置。
	Temperature float64
	// MaxTokens 单次响应上限；<=0 表示不指定（由服务端缺省）。
	MaxTokens int
	// MaxRepair 首轮之外的重问次数；<=0 用 DefaultMaxRepair。
	MaxRepair int
}

// ReviseResult 一次改模板的产出。**尚未落盘**（与 import.go 口径 3 同源）。
type ReviseResult struct {
	// Template 改好后的模板字节。
	Template string
	// Attempts 实际烧掉几次模型调用。
	Attempts int
	// Refs 改完后这份模板引用到的根名（{{.文档标题}} 里的 文档标题 那一族，中文栏目名也在其中），
	// 进回包与账面。与 import.go 同源取 render.DocRoots，理由见那里的 Refs 注释。
	Refs []string
}

// ReviseError 跑满轮数仍没拿到一份改好的合规模板。
//
// 形状与 ImportError 同：带着最后一轮的不合格清单，让用户看得见「是模型没听懂要求，
// 还是改完的那一份本身不合格」——只写一句「改失败」，他既不知道该重写提示词还是该自己改代码。
type ReviseError struct {
	// Attempts 烧掉几次模型调用。
	Attempts int
	// Fatals 最后一轮的不合格清单（逐行、点名路径）。
	Fatals string
}

// Error 人话报错。
func (e *ReviseError) Error() string {
	return "调用模型改了 " + strconv.Itoa(e.Attempts) + " 次仍没得到一份可用的模板。最后一轮的不合格之处：\n" + e.Fatals
}

// Revise 跑这一趟改模板循环：最多 1+MaxRepair 次模型调用，产出只从那颗工具的参数走。
//
// 终态两种：拿到一份过了判据的模板（ReviseResult），或出错（模型调用失败 / 跑满轮数不合规）。
// 没有「那就用原来那份」那一档——静默回落成原模板，用户看到的还是「点了没变化」，
// 而这一趟已经真实烧掉了几次模型调用。
func Revise(cli Chat, req ReviseRequest) (ReviseResult, error) {
	if cli == nil {
		return ReviseResult{}, fmt.Errorf("没有可用的模型客户端，无法改模板")
	}
	src := strings.TrimSpace(req.HTML)
	if src == "" {
		return ReviseResult{}, fmt.Errorf("这份模板是空的，没有可改的内容")
	}
	if len(src) > MaxHTMLBytes {
		return ReviseResult{}, fmt.Errorf("这份模板有 %d KB，超过能交给模型的上限 %d KB"+
			"（多半是内联了 base64 图片：把图片改成外链或先删掉）",
			len(src)>>10, MaxHTMLBytes>>10)
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = "resume-template"
	}
	name := toolReviseTemplate
	specs := ReviseToolSpecs()
	builder := buildmessage.Default()
	data := strings.TrimSpace(req.Data)
	if data == "" {
		data = "{}"
	}
	// 原模板本身解析不过时不报死，把那条错误贴进提示词让它顺手修好（见文件头口径 2）。
	parseErr := ""
	if _, err := render.ParseTemplate([]byte(src), id); err != nil {
		parseErr = err.Error()
	}
	messages := []clientmodel.ChatMessage{
		clientmodel.SystemMessage(ReviseSystemPrompt(src)),
		clientmodel.UserMessage(ReviseUserPrompt(req.Prompt, src, parseErr)),
	}

	var lastFatals string
	maxRepair := req.MaxRepair
	if maxRepair <= 0 {
		maxRepair = DefaultMaxRepair
	}
	for round := 0; round <= maxRepair; round++ {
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
			return ReviseResult{}, fmt.Errorf("构造改模板请求失败：%w", err)
		}
		resp, err := cli.Chat(cr)
		if err != nil {
			return ReviseResult{}, fmt.Errorf("调用模型失败（第 %d 次）：%w", round+1, err)
		}
		attempts := round + 1
		tc := firstToolCall(resp, name)
		if tc == nil {
			lastFatals = "没有按要求调用 " + name + " 工具"
			messages = append(messages, resp.ToAssistantMessage(),
				clientmodel.UserMessage(noToolInstruction(resp, name)))
			continue
		}
		messages = append(messages, resp.ToAssistantMessage())
		tpl, fatals := acceptRevise(id, data, tc, resp)
		if len(fatals) == 0 {
			return ReviseResult{Template: tpl, Attempts: attempts,
				Refs: render.DocRoots(tpl)}, nil
		}
		lastFatals = strings.Join(fatals, "\n")
		messages = append(messages, clientmodel.ToolMessage(tc.ID, name, rejectText(fatals)))
	}
	return ReviseResult{}, &ReviseError{Attempts: maxRepair + 1, Fatals: lastFatals}
}

// acceptRevise 这一趟的验收闸：过了返回 (改好的模板, nil)，没过返回 (空串, 不合格清单)。
//
// 四道判据按「先便宜的、先能指名道姓的」排：参数是不是合法 JSON → 交没交模板 →
// 还像不像一份模板（不许退化成成品文档）→ 语法解析与**真渲一遍**过不过。
//
// 最后那道是这一趟独有的：语法合法但渲不出来（例如 {{range}} 套在了非列表字段上）的模板
// 落盘之后，面板上选中它就是一个空页面——那正是「按提示词改」最容易改出来的形状。
func acceptRevise(id, data string, tc *clientmodel.ToolCall,
	resp *clientmodel.ChatResponse) (string, []string) {
	if !tc.ArgsValid() {
		if resp != nil && resp.Truncated() {
			return "", []string{"工具参数不是合法 JSON，而且这一次的输出被 max_tokens 截断了" +
				"（finish_reason=length）。请精简模板里的 CSS（合并选择器、去掉重复声明）后重新交完整的一份"}
		}
		return "", []string{"工具参数不是合法 JSON（arguments 解析失败），请重新交完整的一份"}
	}
	tpl := argsWithNumbers(tc).Str(templateField)
	if strings.TrimSpace(tpl) == "" {
		return "", []string{"没有交 " + templateField + "：改好之后的模板是必交的"}
	}
	if !render.HasTemplateRefs(tpl) {
		return "", []string{"交上来的模板里没有引用任何数据字段（一处 {{.字段}} 这样的引用都没有）：" +
			"改的时候不许把字段引用换成写死的内容，原模板引用了哪些字段就保留哪些"}
	}
	if _, err := render.ParseTemplate([]byte(tpl), id); err != nil {
		return "", []string{err.Error() + "。请修正模板语法后重新交完整的一份"}
	}
	if _, err := render.RenderBytes([]byte(tpl), id, []byte(data)); err != nil {
		return "", []string{"改完的模板渲染不过：" + err.Error() + "。请改回能渲染的写法后重新交完整的一份"}
	}
	return tpl, nil
}
