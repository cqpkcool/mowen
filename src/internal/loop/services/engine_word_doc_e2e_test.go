package services_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	"github.com/mowen/mowen-go/src/internal/tool"
	toolsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	wpspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// 出厂画布「Word 文档助理」(word-doc) 的引擎级端到端判据。
//
// 与 dao 包那条静态播种用例的分工：那条钉的是「图上画了什么」（节点数、白名单、分流规则顺序），
// 本条钉的是「这张图跑起来真的会产出磁盘上的 .docx，而且判负能回炉、达上限能收敛」。
// 静态用例全绿而这条红，通常意味着三件事之一：分流规则与出边 seq 错位、judge 的结论没有回到
// 生成方眼里、或 tools 节点把模型产出的调用蒸发掉了——三种症状在画布上都长得像「跑完了」。

const (
	// wordDocFile 桩交给工具的工作目录内相对路径（沙箱闸要求它落在 working_dir 里）。
	wordDocFile = "report.docx"
	// wordTitleStyle 这张画布的本职承诺落点：一条**命名样式**的 id。
	// 逐段硬设字号字体也能「看着对」，但用户在 Word 里改一处不会全变，所以验收第②条只认这个 id。
	wordTitleStyle = "ReportTitle"
	// wordTitleText 标题段正文，桩靠它在 doc_read 的回执里定位锚点（而不是硬写 p:0）。
	wordTitleText = "2026 年第三季度技术报告"
	// judgeMarker 「校验排版」节点递进模型的稳定判别串，出处是 nodes/judgment.go 的 judgePrompt。
	// eval 会话与主会话在假 agent 下是同一个对象，只能靠这句话分清这一格是干活还是打分。
	judgeMarker = "做质量判定"
	// wordFailNeedle 判负 issues 里的那句原话，用来验 Reflexion 通道真的把结论递回了下一轮生成。
	//
	// 取「样式定义了但还没挂到段落上」这一句而不是「样式尚未定义」：拆成两个循环之后，
	// 排版那一环第一轮就把样式定义出来了（写文档那一环只管内容），所以校验第一次判负点的
	// 是这一条。取错一句就会把「回炉没收到 issues」误判成「issues 内容变了」。
	wordFailNeedle = "但没有任何段落用 para.style_id 引用它"
	// wordTplLoadedMarker [word 样式加载] 那一格投给下游的那句话的前半句，出处是
	// nodes/word_template.go 的 wtMissingTemplateNotice（本夹具的工作目录里没有 .docx，
	// 走的正是 skip 档）。
	//
	// 它是画布上唯一能分清「此刻在哪个循环」的痕迹：两枚思考节点都是 model，桩只看得见
	// userText，而循环一（写文档）与循环二（按模板排版）的差别全在上下文里有没有这一句。
	// 按调用次数排脚本也能分清，但那种桩一旦画布多走一格（回炉）就整体错位，那时红的是桩不是画布。
	wordTplLoadedMarker = "本轮没有可复刻的 Word 样式"
)

// wordDocMarkdown 需求方给的原始素材：桩用它走 doc_write，等价于「模型按 Markdown 新建一份 .docx」。
// 形状照这条画布对外的承诺来（封面三段 + 单独一行 [TOC] + 正文）：素材里没有前导块时，
// 「锚点按现状现读」那条判据永远只见过 p:0 一枚锚点，封面一进来就会挂错段而没人发现。
const wordDocSubtitle = "副标题：研发线与交付情况"

// wordDocDateLine 封面上的日期行（内容按需求方给的素材，不是我们替 Word 算的页码）。
const wordDocDateLine = "日期：2026-10-18"

// wordTocHint 目录域刷新之前那一行缓存结果，正文里唯一能认出「这一格是目录」的可读串。
const wordTocHint = "（目录由 Word 生成：引用 ▸ 更新目录）"

var wordDocMarkdown = "# " + wordTitleText + "\n\n" + wordDocSubtitle + "\n\n" + wordDocDateLine +
	"\n\n[TOC]\n\n本报告汇总本季度的研发进展与下一步计划。\n\n## 结论\n\n整体按计划推进。\n"

// wordDocTask 交给画布的任务文本。刻意不含 judgeMarker 那句话——判别串一旦出现在任务里，
// 桩会把干活那一格误判成打分那一格，整条用例就只是在自说自话。
const wordDocTask = "把 " + wordDocFile + " 排成一版中文报告：要有标题封面与目录；A4、上下 72 磅、左右 2.8 厘米；" +
	"标题另建一条命名样式 " + wordTitleStyle + "（黑体 22 磅加粗居中），正文用默认样式。"

// ───────────────────────── 受控 LoopSession：按磁盘现状决定这一轮做什么 ─────────────────────────

// wordState 工作目录现状的一份快照。
//
// 三条现状一律走**产品自己的出口**读回（doc_read 工具 + wordproc.Measure），桩里不留第二把尺子：
// 硬写 p:0 那种写法在 doc_write 改变首个块时会一路绿到断言那侧，而产品实际改错了段落。
type wordState struct {
	exists      bool
	readOK      bool
	titleAnchor string
	// tocAnchor 目录那一段的锚点，同样从本轮真的 doc_read 回执里取（封面一进来，硬写的编号就全错）。
	tocAnchor string
	// coverOK 首页形状合格：前三段依次是主标题、副标题、日期。
	coverOK bool
	// breakOK 封面之后、目录之前确实有一次分页（段内 break=page 或段落的 page_break_before 都算）。
	breakOK      bool
	styleDefined bool
	styleApplied bool
	lay          *wpspi.Layout
}

// wordReceipt 一次工具执行的原样回执，连工具名一起留着：
// 「有没有静默失败」只能从真回执里读，重述一遍就等于另造一份事实。
type wordReceipt struct {
	tool string
	out  string
}

// scriptedWordLS 「Word 文档助理」画布的受控会话：
//   - 干活格（model）：看现状分两阶段——循环一（还没收到样式注入）只把文档写出来就收手，
//     循环二（收到注入之后）才定样式、挂样式、补分页，齐了就交正文；
//   - 打分格（judge 的 eval 会话）：按种子评审标准①②③从磁盘核，一条不满足就判负并点名缺什么。
//
// 刻意让它**每轮重看磁盘**而不是按调用次数排脚本：真实模型也是靠工具观察决定下一步，
// 按次数排的桩一旦画布多走一格（比如回炉）就整体错位，那时红的是桩而不是画布。
// 阶段判别只认 [word 样式加载] 投下来的那句话（见 wordTplLoadedMarker），并且一旦认到就
// 粘住：回炉那一轮的 userText 里只有 issues，没有那句注入，不粘住就会退回循环一的形状。
type scriptedWordLS struct {
	tools      map[string]toolsvc.Tool
	ctx        *toolsvc.ToolContext
	wd         string
	receipts   []wordReceipt
	modelTexts []string // 每一轮干活格真正看到的 userText（含 Reflexion 投进来的 issues）
	judgeRuns  int
	reads      int  // doc_read 被真正调用的次数（「动手前先看现状」那条约束的可数证据）
	tplSeen    bool // [word 样式加载] 那一格是否已经投过话（＝已进入循环二）
}

func (s *scriptedWordLS) exec(name string, args jsonx.Object) (string, error) {
	tl, ok := s.tools[name]
	if !ok {
		return "", fmt.Errorf("工具 %s 不在本会话的注册表里", name)
	}
	return tl.Execute(args, s.ctx)
}

// inspect 走一遍现状：文件在不在、doc_read 读不读得回、命名样式定义没定义、有没有段落引用它。
func (s *scriptedWordLS) inspect() wordState {
	st := wordState{}
	abs := filepath.Join(s.wd, wordDocFile)
	if _, err := os.Stat(abs); err != nil {
		return st
	}
	st.exists = true
	out, err := s.exec("doc_read", wordObj(map[string]any{"path": wordDocFile}))
	if err != nil {
		return st
	}
	s.reads++
	md := jsonx.ParseObject(out).Str("markdown")
	st.readOK = strings.Contains(md, wordTitleText)
	st.titleAnchor = wordAnchorOf(md, wordTitleText)
	st.tocAnchor = wordAnchorOf(md, wordTocHint)
	lay, err := wordproc.Default().Measure(abs)
	if err != nil {
		return st
	}
	st.lay = lay
	for _, brief := range lay.ParaStyles {
		if brief.ID == wordTitleStyle {
			st.styleDefined = true
		}
	}
	for _, p := range lay.Paras {
		if p.StyleID == wordTitleStyle {
			st.styleApplied = true
		}
	}
	// 分页与封面形状都按「读回来的段落挨个数第几枚」判，桩里不留第二段硬写的编号。
	// 角色提示词里明写「动手前先 doc_read，同一轮下锚点会变」，这里就是那条承诺的可数证据。
	st.coverOK = len(lay.Paras) >= 3 && lay.Paras[0].Text == wordTitleText &&
		lay.Paras[1].Text == wordDocSubtitle && lay.Paras[2].Text == wordDocDateLine
	st.breakOK = wordBreakBeforeToc(lay)
	return st
}

func (s *scriptedWordLS) ModelStep(userText string) (*model.ChatResponse, error) {
	if strings.Contains(userText, judgeMarker) {
		s.judgeRuns++
		pass, issues := s.verdict()
		b, _ := json.Marshal(map[string]any{"pass": pass, "score": wordScore(pass), "issues": issues})
		return &model.ChatResponse{Content: string(b)}, nil
	}
	if strings.Contains(userText, wordTplLoadedMarker) {
		s.tplSeen = true
	}
	s.modelTexts = append(s.modelTexts, userText)
	st := s.inspect()
	switch {
	case !s.tplSeen && !st.exists:
		// 循环一：新建文档。一轮只发这一枚调用——doc_write 是覆盖式新建，样式一律不动，
		// 写完就该收手交给样式加载（提示词里那句「已经写出来了就收手」在这里就是这条边）。
		return &model.ChatResponse{Content: "按 Markdown 新建文档。",
			ToolCalls: []model.ToolCall{
				s.call("doc_write", map[string]any{"path": wordDocFile, "markdown": wordDocMarkdown, "title": "季度报告"}),
			}}, nil
	case !s.tplSeen:
		// 循环一：文件已经落盘了 → 不再要工具，由分流的 default 那条边出循环。
		return &model.ChatResponse{Content: wordDocFile + " 已经写好，交下一格按模板排版。"}, nil
	case !st.styleDefined:
		// 循环二第一轮：先把命名样式与纸面定义出来（这一轮判负的正是「样式定义了还没挂上」）。
		return &model.ChatResponse{ToolCalls: []model.ToolCall{s.call("word_typeset", wordTypesetArgs())}}, nil
	case !st.styleApplied || !st.breakOK:
		// 锚点取自这一轮真的读回来的 doc_read 回执：硬写 p:0 时，新建侧一旦多一块前导内容，
		// 样式就静默挂到别的段上，而回执照样是 applied。
		var calls []model.ToolCall
		if !st.styleApplied {
			calls = append(calls, s.call("word_format", map[string]any{
				"path":  wordDocFile,
				"paras": []any{map[string]any{"anchor": st.titleAnchor, "para": map[string]any{"style_id": wordTitleStyle}}},
			}))
		}
		if !st.breakOK {
			// 封面与正文之间隔一整页：这一格画的是角色提示词里那句 break=page 的落点，
			// 插在哪一段仍按现读的目录锚点取，不写死上一轮的编号。
			calls = append(calls, s.call("word_edit", map[string]any{
				"path":    wordDocFile,
				"inserts": []any{map[string]any{"anchor": st.tocAnchor, "before": true, "break": "page"}},
			}))
		}
		return &model.ChatResponse{Content: "样式已定义，把标题段挂上去；封面与目录之间补一次分页。", ToolCalls: calls}, nil
	default:
		return &model.ChatResponse{Content: "已交付 " + wordDocFile + "：A4 纸面与命名样式 " + wordTitleStyle + " 都落在标题段上。"}, nil
	}
}

// call 造一枚工具调用，参数按 JSON 落字符串（模型交来的就是字符串，这里不走捷径）。
func (s *scriptedWordLS) call(name string, args map[string]any) model.ToolCall {
	b, _ := json.Marshal(args)
	return model.ToolCall{ID: name + "-" + fmt.Sprint(len(s.receipts)+1), Name: name, Arguments: string(b)}
}

func (s *scriptedWordLS) ToolStep(calls []model.ToolCall) (bool, string, error) {
	for _, c := range calls {
		out, err := s.exec(c.Name, jsonx.ParseObject(c.Arguments))
		if err != nil {
			return false, "", fmt.Errorf("工具 %s 执行出错: %w", c.Name, err)
		}
		s.receipts = append(s.receipts, wordReceipt{tool: c.Name, out: out})
	}
	return false, "", nil
}

func (s *scriptedWordLS) SessionID() string { return "sess-worddoc" }
func (s *scriptedWordLS) Close()            {}

// verdict 按种子评审标准逐条核磁盘现状，返回是否通过与缺什么。
//
// 只实现标准①②③：④（skipped/warnings 逐条处理）在桩这里没有「后续动作」可判，
// 改由用例直接核每一份真回执的 skipped 是否为空（见 TestEngineWordDocEndToEnd 那条），
// 不在桩里替产品再造一份「我以为回执长这样」。
func (s *scriptedWordLS) verdict() (bool, []string) {
	st := s.inspect()
	var issues []string
	if !st.exists || !st.readOK {
		issues = append(issues, "第①条：工作目录里没有能被 doc_read 读回的 "+wordDocFile+"，交付物还没落盘")
	}
	if !st.styleDefined {
		issues = append(issues, "第②条：命名样式 "+wordTitleStyle+" 尚未由 word_typeset 定义")
	}
	if st.styleDefined && !st.styleApplied {
		issues = append(issues, "第②条：样式定义了但没有任何段落用 para.style_id 引用它")
	}
	if st.lay != nil {
		issues = append(issues, wordLayoutIssues(st.lay)...)
		issues = append(issues, wordCoverIssues(st.lay, st.coverOK, st.breakOK)...)
	}
	return len(issues) == 0, issues
}

func wordScore(pass bool) int {
	if pass {
		return 90
	}
	return 40
}

// wordTypesetArgs 排版那一枚调用的参数：A4 + 上下 72 磅 + 左右 2.8 厘米（79.37 磅）+ 命名样式。
// 取值记法一律照 tool/impl/word_fields.go 的字段字典（对齐写 center、字号按磅、中文字体另有一枚）。
func wordTypesetArgs() map[string]any {
	return map[string]any{
		"path":    wordDocFile,
		"section": -1,
		"page": map[string]any{
			"page_w_pt": 595.28, "page_h_pt": 841.89,
			"margin_top_pt": 72.0, "margin_bottom_pt": 72.0,
			"margin_left_pt": 79.37, "margin_right_pt": 79.37,
		},
		"styles": []any{map[string]any{
			"id": wordTitleStyle, "name": "报告标题", "type": "paragraph",
			"para": map[string]any{"align": "center", "space_after_pt": 18.0, "outline_level": 0},
			"char": map[string]any{"font": "Times New Roman", "font_east_asia": "黑体", "size_pt": 22.0, "bold": true},
		}},
	}
}

// wordLayoutIssues 核对标准③的那几条版式事实：纸张、四边距、标题段的中文字体与对齐。
// 每一项都从 wordproc 的读数里取，与预览页、与回执用的是同一份数。
func wordLayoutIssues(lay *wpspi.Layout) []string {
	var out []string
	if len(lay.Sections) == 0 {
		return []string{"第③条：这份文档没有节，页面设置无处落脚"}
	}
	p := lay.Sections[0].Page
	for _, want := range []struct {
		name   string
		got    float64
		expect float64
	}{{"A4 页宽", p.PageWPt, 595.28}, {"A4 页高", p.PageHPt, 841.89},
		{"上边距", p.MarginTopPt, 72}, {"下边距", p.MarginBottomPt, 72},
		{"左边距", p.MarginLeftPt, 79.37}, {"右边距", p.MarginRightPt, 79.37}} {
		if !wordNear(want.got, want.expect, 0.5) {
			out = append(out, fmt.Sprintf("第③条：%s 应为 %.2f 磅，读数里是 %.2f", want.name, want.expect, want.got))
		}
	}
	title, ok := wordParaWithStyle(lay, wordTitleStyle)
	if !ok {
		return out
	}
	if title.Align != "center" {
		out = append(out, "第③条：标题段对齐不是 center")
	}
	if len(title.Runs) == 0 {
		return out
	}
	// 中文字体是独立的一枚：只设 char.font 时中文形状根本不变，这是混排文档最常见的假成功。
	if title.Runs[0].FontEastAsia != "黑体" {
		out = append(out, fmt.Sprintf("第③条：标题段中文字体是 %q，不是黑体（char.font_east_asia 没给）", title.Runs[0].FontEastAsia))
	}
	if !wordNear(title.Runs[0].SizePt, 22, 0.3) {
		out = append(out, fmt.Sprintf("第③条：标题段字号 %.1f 磅，不是 22", title.Runs[0].SizePt))
	}
	return out
}

// wordBreakBeforeToc 目录之前有没有真的落一次分页（段内 break=page、或某段写了 page_break_before）。
//
// 判据按「目录是读回来的第几枚段落」挨个数，不照上一次回执写死 p:3：封面一进来锚点就整体错位，
// 硬写的编号会把分页插到别处，而回执照样 applied、两头都不报错。
//
// 两条翻页依据都要问，这不是双保险：段前分页是本仓写侧发得出的那一条（word_edit 把 w:br 写
// 在插入文字之前，读侧就把它归成 pageBreakBefore，见 docx_measure.go:316）；段中 break=page
// 只有外部写成的 .docx 才会带，而那一页也确实翻在目录之前，漏掉就是假 fail。
// 台账 scratch/covermut 的 X1 把这条实测记在案：删前一半立刻红，删后一半照旧绿。
func wordBreakBeforeToc(lay *wpspi.Layout) bool {
	toc := -1
	for i, p := range lay.Paras {
		if strings.Contains(p.Text, wordTocHint) {
			toc = i
			break
		}
	}
	if toc <= 0 {
		return false
	}
	for i := 0; i < toc; i++ {
		if lay.Paras[i].HasPageBreak || lay.Paras[i].PageBreakBefore {
			return true
		}
	}
	return false
}

// wordTocCount 读数里带目录缓存结果那行文字的段数：一枚真域在这一格里只出现一次。

// wordParaPreview 把读数摊成一行「p 序号:文字[分页标记]」，出错时直接看见段落形状。
func wordParaPreview(lay *wpspi.Layout) string {
	var sb strings.Builder
	for i, p := range lay.Paras {
		fmt.Fprintf(&sb, "p%d:%q", i, p.Text)
		if p.HasPageBreak {
			sb.WriteString("[brk]")
		}
		if p.PageBreakBefore {
			sb.WriteString("[pbb]")
		}
		sb.WriteString(" ")
	}
	return sb.String()
}
func wordTocCount(lay *wpspi.Layout) int {
	n := 0
	for _, p := range lay.Paras {
		if strings.Contains(p.Text, wordTocHint) {
			n++
		}
	}
	return n
}

// wordCoverIssues 评审标准③/④里那半条封面与目录事实：首页只有三段、封面后有一次分页、目录只一枚。
//
// 三格都从 wordproc 的读数里取，与预览页用的是同一份数——在桩里替产品重述一份「我以为的封面」
// 就等于把承诺交给打分的那一方自己判。
func wordCoverIssues(lay *wpspi.Layout, coverOK, breakOK bool) []string {
	var out []string
	if !coverOK {
		out = append(out, "第③条：首页不是主标题/副标题/日期这三段，封面形状没落对")
	}
	if !breakOK {
		out = append(out, "第③条：封面之后、目录之前没有分页，目录和正文挤在同一页")
	}
	if n := wordTocCount(lay); n != 1 {
		out = append(out, fmt.Sprintf("第④条：目录应有 1 枚（doc_write 的 [TOC] 那一路），读数里见到 %d 枚", n))
	}
	return out
}

func wordNear(got, want, tol float64) bool {
	d := got - want
	if d < 0 {
		d = -d
	}
	return d <= tol
}

// wordParaWithStyle 找出挂了这条样式的那一段（读数已把样式链折进段落与 run，所以这里能直接看到结果）。
func wordParaWithStyle(lay *wpspi.Layout, id string) (wpspi.ParaLayout, bool) {
	for _, p := range lay.Paras {
		if p.StyleID == id {
			return p, true
		}
	}
	return wpspi.ParaLayout{}, false
}

// wordAnchorOf 从 doc_read 的回执里取「含这段文字的那枚锚点」。
// 锚点注释与正文同处一行（实测形状：`<!--p:0--># 标题`），所以逐行扫、记住最近一枚即可。
func wordAnchorOf(md, needle string) string {
	cur := ""
	for _, line := range strings.Split(md, "\n") {
		if i := strings.Index(line, "<!--p:"); i == 0 {
			if j := strings.Index(line, "-->"); j > 0 {
				cur = line[len("<!--"):j]
			}
		}
		if strings.Contains(line, needle) && cur != "" {
			return cur
		}
	}
	return ""
}

// ───────────────────────── 共用的画布夹具 ─────────────────────────

// wordDocFixture 建一个「worker + 出厂画布 + 引擎」的最小可运行现场：
// 真 DB（生产 DataStore，WAL/busy_timeout 与运行期一致）、真 workers 行（画布外键要父行）、
// 真出厂画布（loopdao.SeedAgentLoopOfType 播种）、真工具注册表（工具会真的写盘）。
// 唯一假的是模型本身——桩会话按磁盘现状决定这一轮产出什么。
type wordDocFixture struct {
	eng *loopsvc.Engine
	wid string
	wd  string
	rn  loopdao.LoopNodeRunDao
	g   loopdao.AgentLoopDao
}

func newWordDocFixture(t *testing.T, ls agentsvc.LoopSession, params loopsvc.Params) *wordDocFixture {
	t.Helper()
	// 关掉「本机 Word 收尾」：这条用例钉的是交付链路的产物，量的是**域刷新前**那份文档
	// （目录那行缓存结果、封面与目录之间的分页、纸面几何）。收尾会把缓存结果换成 Word 排出来的
	// 真条目，段落数与版面随之全变——那是 wordfix 自己那条用例的事，不该在这里冒充回归。
	t.Setenv("MOWEN_WORD_FINISH", "off")
	dir := t.TempDir()
	ds, err := impl.NewDataStore(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-worddoc"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,working_dir,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)`,
		wid, "word-layout-designer", "assistant", wordDocRoleForDB(), 1, "{}", dir, "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if err := loopdao.SeedAgentLoopOfType(db, wid, loopdao.LoopTypeWordDoc, loopdao.WorkerConfig{}); err != nil {
		t.Fatalf("播种 word-doc 出厂画布失败: %v", err)
	}

	reg := tool.CreateDefault()
	tools := map[string]toolsvc.Tool{}
	// 白名单里的每一枚都从注册表取：名单与注册表一旦分叉，这里立刻取不到工具而红，
	// 而不是等到运行期「模型要调的能力静默消失」。
	for _, name := range loopdao.WordDocDefaultToolNames {
		tl := reg.Get(name)
		if tl == nil {
			t.Fatalf("出厂白名单里的 %s 在工具注册表里不存在", name)
		}
		tools[name] = tl
	}
	if s, ok := ls.(*scriptedWordLS); ok {
		s.tools = tools
		s.ctx = toolsvc.New(dir, wid, "sess-worddoc", nil, nil, nil)
		s.wd = dir
	}

	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	eng := loopsvc.NewEngine(loopsvc.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "word-layout-designer", Mode: "agent", ModelConfig: "{}", WorkingDir: dir}},
		Sessions: &fakeSessions{},
		Loops:    g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, params)
	_ = n
	return &wordDocFixture{eng: eng, wid: wid, wd: dir, rn: rn, g: g}
}

func wordDocRoleForDB() string { return "把需求排成一份能打开的 .docx" }

// wordDocParams 收紧兜底上限：画布收敛若坏掉，用例要在几秒内红，而不是烧 20000 次模型调用。
func wordDocParams() loopsvc.Params {
	return loopsvc.Params{CallLimit: 40, TimeLimitMs: 60_000, RunRetention: 20}
}

// nodeRunCensus 按节点类型统计本次运行各节点被执行了几次。
// 只按类型计数、不假设先后：node_runs 排序键是 started_at（毫秒），同毫秒内的两格没有稳定先后，
// 拿它排「判定序列」会偶发红——结论顺序另有判据（pass/fail 各自的条数）。
func nodeRunCensus(t *testing.T, f *wordDocFixture, runID string) map[string]int {
	t.Helper()
	list, err := f.rn.ListByRun(runID)
	if err != nil {
		t.Fatalf("读 node_runs 失败: %v", err)
	}
	census := map[string]int{}
	for _, nr := range list {
		census[nr.NodeType]++
	}
	return census
}

// ───────────────────────── 用例一：交付链路真的走通 ─────────────────────────

// TestEngineWordDocEndToEnd 让一个真实存在的 worker 跑出厂画布 word-doc 跑到底：
// 写文档那一环把 .docx 写出来 → 样式加载投话 → 排版那一环定样式挂样式 → 校验排版判负 → 回炉 → 通过收尾。
//
// 三条链路各自都要在这里被证一次，缺一条都会出现「画布跑完了、文件不存在」：
//  1. 画布→模型→tools 节点→真工具：交付物在磁盘上，且版式事实读得回来；
//  2. judge 的结论回到生成方：回炉那一轮真的收到了 issues 原话（Reflexion 通道）；
//  3. 分流规则按出边 seq 求值：循环一有调用先执行、不再要工具就出循环；循环二判负未满上限才回炉。
func TestEngineWordDocEndToEnd(t *testing.T) {
	ls := &scriptedWordLS{}
	f := newWordDocFixture(t, ls, wordDocParams())

	run, err := f.eng.RunForWorker(f.wid, wordDocTask, "", loopsvc.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker 报错: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 run 以 done 收尾，实际=%s err=%s", run.Status, run.ErrorMsg)
	}

	// 引擎跑的必须真是这张画布：画布缺失/校验不过时 ensureRunnableGraph 会静默改播 standard，
	// 那时下面每一条断言都在验另一张图。
	g, err := f.g.GetByWorker(f.wid)
	if err != nil || g == nil {
		t.Fatalf("读画布失败: %v", err)
	}
	if g.LoopType != loopdao.LoopTypeWordDoc {
		t.Fatalf("引擎实际跑的画布类型是 %q，不是 %q（被兜底重播了）", g.LoopType, loopdao.LoopTypeWordDoc)
	}

	// 两个循环各自都真的转起来了：
	//   循环一 2 轮思考（第 1 轮发 doc_write、第 2 轮见文件已落盘就收手）+ 1 次工具 + 2 次分流；
	//   样式加载 1 次；
	//   循环二 2 轮思考（定样式 / 挂样式+插分页）+ 2 次工具 + 2 轮打分 + 2 次分流。
	census := nodeRunCensus(t, f, run.ID)
	for typ, want := range map[string]int{
		loopdao.LoopNodeStart: 1, loopdao.LoopNodeWordTemplate: 1,
		loopdao.LoopNodeModel: 4, loopdao.LoopNodeJudge: 2,
		loopdao.LoopNodeBranch: 4, loopdao.LoopNodeTools: 3, loopdao.LoopNodeEnd: 1,
	} {
		if census[typ] != want {
			t.Fatalf("节点 %s 执行了 %d 次，期望 %d 次（全部计数：%v）", typ, census[typ], want, census)
		}
	}
	if ls.judgeRuns != 2 {
		t.Fatalf("校验排版真正发起判定 %d 次，期望 2 次（为 0 就说明 judge 是一枚死桩，全绿也没人在验收）", ls.judgeRuns)
	}
	if !ls.tplSeen {
		t.Fatal("没有任何一轮思考收到 [word 样式加载] 投下来的那句话：样式注入没走到模型眼里（回炉那一轮不重发，所以这里按「见过一次」判）")
	}

	// 判负一轮、通过一轮：分流拿的是当前结论 + 累计失败数，两态都得到过才说明边选对了。
	list, err := f.rn.ListByRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var passCnt, failCnt int
	for _, nr := range list {
		if nr.NodeType != loopdao.LoopNodeJudge || nr.JudgeJSON == "" {
			continue
		}
		if jsonx.ParseObject(nr.JudgeJSON).Bool("pass") {
			passCnt++
		} else {
			failCnt++
		}
	}
	if passCnt != 1 || failCnt < 1 {
		t.Fatalf("验收结论应为 1 通过 / 至少 1 次判负（判负为 0 说明回炉那条边根本没被走到），实际 %d / %d", passCnt, failCnt)
	}

	// 出厂播种的那枚 missingTemplate=skip 必须**真的被 nodes 侧认下来**。这一格是跨包的字符串
	// （dao 不能反向 import nodes，键名没有编译期信号），键一漂就回到缺省「报死」：
	// 上面那句 census 会少一格、run 也不会是 done。这里再读一次账面，钉的是「跳过、但如实告知」。
	// 夹具的工作目录是空 tempdir，本来就没有 .docx，正是这一档的现场。
	var tplRuns int
	var tplOut string
	for _, nr := range list {
		if nr.NodeType != loopdao.LoopNodeWordTemplate {
			continue
		}
		tplRuns++
		tplOut = nr.Output
	}
	if tplRuns != 1 {
		t.Fatalf("加载样式节点执行了 %d 次，期望 1 次（它夹在两个循环之间，回炉是从分流直接回到排版思考，不该再过一遍模板）", tplRuns)
	}
	if !strings.Contains(tplOut, "本轮没有可复刻的 Word 样式") {
		t.Fatalf("加载样式节点的产出没写那句跳过告知，实际=%q（播种的 skip 没生效，或告知被改静默了）", tplOut)
	}

	// Reflexion 通道：回炉那一轮干活格看到的 userText 里必须带着上一轮判负的原话。
	// 缺了它，回炉就是「从零重试」，画布上那条「分流→思考（按模板排版）」的边只剩计数在涨。
	// 4 轮 = 循环一 2 轮（写 / 收手）+ 循环二 2 轮（定样式 / 挂样式+插分页），回炉的是最后一轮。
	if len(ls.modelTexts) != 4 {
		t.Fatalf("两枚思考节点合计发起 %d 轮，期望 4 轮", len(ls.modelTexts))
	}
	last := ls.modelTexts[len(ls.modelTexts)-1]
	if !strings.Contains(last, wordFailNeedle) {
		t.Fatalf("回炉那一轮没有收到验收的 issues（应含 %q），实际看到：%q", wordFailNeedle, last)
	}

	// 工具真的执行过、且没有一条被静默跳过：标准④在这里由用例核原样回执。
	// 4 枚 = 循环一 1 枚（新建）+ 循环二 3 枚（定样式 / 挂样式 / 插分页）。
	if len(ls.receipts) != 4 {
		t.Fatalf("执行工具节点应落地 4 枚调用（新建 / 定样式 / 挂样式+插分页），实际 %d: %+v", len(ls.receipts), ls.receipts)
	}
	for _, rc := range ls.receipts {
		if strings.Contains(rc.out, "失败：") || strings.Contains(rc.out, "参数有误") {
			t.Fatalf("%s 的回执是失败话术：%s", rc.tool, rc.out)
		}
		o := jsonx.ParseObject(rc.out)
		if o.Has("skipped") && len(o.Arr("skipped")) != 0 {
			t.Fatalf("%s 有被跳过的项（记法或锚点不合 OOXML），回执：%s", rc.tool, rc.out)
		}
	}
	if got := jsonx.ParseObject(ls.receipts[0].out).Bool("written"); !got {
		t.Fatalf("doc_write 回执没有 written=true: %s", ls.receipts[0].out)
	}

	// 交付物：磁盘上真有一份 .docx，且三条版式事实都读得回来。
	abs := filepath.Join(f.wd, wordDocFile)
	lay, err := wordproc.Default().Measure(abs)
	if err != nil {
		t.Fatalf("交付物读不回来（%s）: %v", abs, err)
	}
	if iss := wordLayoutIssues(lay); len(iss) > 0 {
		t.Fatalf("交付物的版式事实不合格：%s", strings.Join(iss, "；"))
	}
	// 命名样式这条本职承诺要同时成立两头：定义过、且被段落引用。
	var defined bool
	for _, b := range lay.ParaStyles {
		defined = defined || b.ID == wordTitleStyle
	}
	if !defined {
		t.Fatalf("styles.xml 里没有命名样式 %s（word_typeset 那一步没落地）", wordTitleStyle)
	}
	title, ok := wordParaWithStyle(lay, wordTitleStyle)
	if !ok {
		t.Fatalf("没有任何段落引用样式 %s：样式建了却没挂上去，用户在 Word 里改一处不会全变", wordTitleStyle)
	}
	if title.Text != wordTitleText {
		t.Fatalf("样式挂错了段落：应挂在 %q 上，实际挂在 %q（锚点是这轮从 doc_read 现读的）", wordTitleText, title.Text)
	}
	// 封面与目录这两格也要在**交付的那份文件**上成立，不只是在桩的验收里过一遍：
	// 承诺是给用户的，最后一步（挂样式、插分页）改坏了形状的话，光看 passCnt 是发现不了的。
	if len(lay.Paras) < 3 || lay.Paras[0].Text != wordTitleText ||
		lay.Paras[1].Text != wordDocSubtitle || lay.Paras[2].Text != wordDocDateLine {
		t.Fatalf("首页不是主标题/副标题/日期这三段：%s", wordParaPreview(lay))
	}
	if !wordBreakBeforeToc(lay) {
		t.Fatalf("封面之后、目录之前没有分页，目录和正文挤在同一页：%s", wordParaPreview(lay))
	}
	if n := wordTocCount(lay); n != 1 {
		t.Fatalf("交付物里的目录域有 %d 枚（应为 1 枚，doc_write 的 [TOC] 那一路）：%s", n, wordParaPreview(lay))
	}

	if ls.reads < 2 {
		t.Fatalf("doc_read 只被调用 %d 次：「动手前先读结构」那条约束没真的生效", ls.reads)
	}
}

// ───────────────────────── 用例二：回炉上限真的收敛 ─────────────────────────

// proseOnlyLS 只会交文字、从不产工具调用的会话——「需求本身做不到」那一档的形状
// （例如要页眉页脚里的具体内容，这一层写侧没有那条路）。验收每轮都判负。
type proseOnlyLS struct {
	turns int
	// toolSteps 工具被真正执行的次数：两个循环里都有一枚工具节点排在思考之后，
	// 没有调用时它是空转（节点照旧执行、一步工具都不跑）——可数的判据只能是这个计数，
	// 不是「工具节点执行了几次」。
	toolSteps int
}

func (s *proseOnlyLS) ModelStep(userText string) (*model.ChatResponse, error) {
	if strings.Contains(userText, judgeMarker) {
		b, _ := json.Marshal(map[string]any{"pass": false, "score": 30,
			"issues": []string{"第①条：工作目录里没有 " + wordDocFile}})
		return &model.ChatResponse{Content: string(b)}, nil
	}
	s.turns++
	return &model.ChatResponse{Content: fmt.Sprintf("第 %d 版排版说明（仍然没有文件）", s.turns)}, nil
}

func (s *proseOnlyLS) ToolStep([]model.ToolCall) (bool, string, error) {
	s.toolSteps++
	return false, "", nil
}
func (s *proseOnlyLS) SessionID() string { return "sess-worddoc-prose" }
func (s *proseOnlyLS) Close()            {}

// TestEngineWordDocRevisionGuardConverges 验循环二那条收敛兜底：**连败达上限必须排在回炉边之前**。
//
// 判负且没有待执行调用时，循环二只剩「回炉」与「达上限收手」两条边。拆掉第一条规则、
// 或把它排到回炉边之后被遮蔽，思考↔校验就一路对撞直到撞上全局调用上限，
// 对外表现是「这个 worker 转个不停、既不结束也不交东西」——本用例正是钉这一条：
// 上限 3 轮就交出当前最好结果收尾，而 CallLimit 是 40，红得起来。
//
// 模型干活轮数是 4 而不是 3：循环一那枚思考节点也会走一轮（它从不产调用，当轮就由 default
// 那条边出循环），之后才是循环二的 3 轮回炉。
func TestEngineWordDocRevisionGuardConverges(t *testing.T) {
	ls := &proseOnlyLS{}
	f := newWordDocFixture(t, ls, wordDocParams())

	run, err := f.eng.RunForWorker(f.wid, wordDocTask, "", loopsvc.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker 报错: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("收敛兜底应让 run 正常收尾(done)，实际=%s err=%s", run.Status, run.ErrorMsg)
	}
	census := nodeRunCensus(t, f, run.ID)
	if census[loopdao.LoopNodeJudge] != 3 {
		t.Fatalf("校验排版跑了 %d 轮，期望恰好 3 轮（回炉上限）；多出来就是没收敛：%v",
			census[loopdao.LoopNodeJudge], census)
	}
	if census[loopdao.LoopNodeModel] != 4 {
		t.Fatalf("两枚思考节点合计跑了 %d 轮，期望 4 轮（循环一 1 轮 + 循环二 3 轮，多一轮就是回炉边盖住了兜底边）：%v",
			census[loopdao.LoopNodeModel], census)
	}
	if census[loopdao.LoopNodeWordTemplate] != 1 {
		t.Fatalf("样式加载跑了 %d 次，期望 1 次（它夹在两环之间，不随回炉重跑）：%v",
			census[loopdao.LoopNodeWordTemplate], census)
	}
	if ls.toolSteps != 0 {
		t.Fatalf("这轮会话从没产出工具调用，工具却被真执行了 %d 次", ls.toolSteps)
	}
	if ls.turns != 4 {
		t.Fatalf("模型干活格发起 %d 次，期望 4 次", ls.turns)
	}
}

// ───────────────────────── 用例三：收敛兜底排在待执行调用之前 ─────────────────────────

// loopingWordLS 每轮都交一枚「永远改不到交付物」的调用（列目录），验收每轮都判负。
// 这是两处兜底的靶子：循环一靠「写文档轮数达上限」出环，循环二靠「连败达上限」收手，
// 而不是让待执行调用一直把画布挂在工具那条边上。
type loopingWordLS struct {
	turns int
}

func (s *loopingWordLS) ModelStep(userText string) (*model.ChatResponse, error) {
	if strings.Contains(userText, judgeMarker) {
		b, _ := json.Marshal(map[string]any{"pass": false, "score": 25,
			"issues": []string{"第①条：目录里只有空清单，" + wordDocFile + " 还没落盘"}})
		return &model.ChatResponse{Content: string(b)}, nil
	}
	s.turns++
	return &model.ChatResponse{Content: "先看一眼工作目录里有什么。",
		ToolCalls: []model.ToolCall{{ID: fmt.Sprint(s.turns), Name: "list_dir", Arguments: `{"path":"."}`}}}, nil
}

func (s *loopingWordLS) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *loopingWordLS) SessionID() string                                     { return "sess-worddoc-loop" }
func (s *loopingWordLS) Close()                                                {}

// TestEngineWordDocGuardBeatsPendingToolCalls 钉住两条「兜底必须排在待执行调用之前」的顺序裁定。
//
// 循环一那处（写文档轮数达上限→样式加载，排在 toolcalls:any 之前）是这条用例现在主要咬的对象：
// 本桩每轮都交一枚调用，没有这条兜底时画布就永远停在「思考↔工具(写 word 文档)」上，
// 一路烧到全局节点执行上限（那时整轮是 limit 而不是 done，用户看到的是「转不停的 worker」）。
// 循环二那处（连败达上限→结束）接着把后一半收敛掉：3 轮判负后交出当前最好结果。
// 两处都在「模型按预期收敛」的正常跑法里看不出来——那种跑法最多连败一两轮，永远碰不到兜底那条边。
func TestEngineWordDocGuardBeatsPendingToolCalls(t *testing.T) {
	ls := &loopingWordLS{}
	f := newWordDocFixture(t, ls, wordDocParams())

	run, err := f.eng.RunForWorker(f.wid, wordDocTask, "", loopsvc.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker 报错: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("达上限应以 done 交出当前结果，实际=%s err=%s（没收敛就是循环一那条兜底被换了）", run.Status, run.ErrorMsg)
	}
	census := nodeRunCensus(t, f, run.ID)
	// 3 轮打分：前两轮回炉，第 3 轮连败达上限，兜底边必须赢过还挂着的那枚调用。
	if census[loopdao.LoopNodeJudge] != 3 {
		t.Fatalf("校验排版跑了 %d 轮，期望恰好 3 轮：%v", census[loopdao.LoopNodeJudge], census)
	}
	// 工具 5 次 = 循环一 2 次（第 3 轮那枚调用被「写文档轮数达上限」拦下，直接出环）
	//        + 循环二 3 次（每轮判负回炉各一次）。
	if census[loopdao.LoopNodeTools] != 5 {
		t.Fatalf("执行工具跑了 %d 次，期望 5 次（循环一第 3 轮的调用该被兜底边拦下）：%v", census[loopdao.LoopNodeTools], census)
	}
	// 模型 6 轮 = 循环一 3 轮（达轮数上限）+ 循环二 3 轮（达连败上限）。
	if census[loopdao.LoopNodeModel] != 6 {
		t.Fatalf("两枚思考节点合计发起 %d 轮，期望 6 轮：%v", census[loopdao.LoopNodeModel], census)
	}
	if ls.turns != 6 {
		t.Fatalf("模型干活格发起 %d 轮，期望 6 轮", ls.turns)
	}
}

// 编译期把用到的接口形状钉住：假会话一旦不再实现 LoopSession，上面的夹具构造函数会在这一行先红，
// 报错点比「RunForWorker 里某处断言失败」离根因近得多。
var (
	_ agentsvc.LoopSession = (*scriptedWordLS)(nil)
	_ agentsvc.LoopSession = (*proseOnlyLS)(nil)
	_ agentsvc.LoopSession = (*loopingWordLS)(nil)
)

// wordObj 把一份 Go 值转成工具入参对象（与模型交来的 JSON 走同一条解析口）。
func wordObj(v any) jsonx.Object {
	b, _ := json.Marshal(v)
	return jsonx.ParseObject(string(b))
}
