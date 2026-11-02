// apply_llm.go：把「简历定制」这一步接到本机真实能力上。
//
// 两份装配体都住在 web 层而不是 applypilot 包：核心引擎的红线是「不依赖大模型/浏览器也能单测」
// （见 applypilot/models.go 文件头），模型客户端与 docx 写手都在它外面。
//
// 装配是**可选**的：没有模型配置 DAO（裁剪构建、单测）就整条传 nil，引擎会跳过定制并在
// 工作流运行摘要里点名「未接入模型」，绝不静默地把档案原件说成定制件。
package web

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	clientimpl "github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// tailorJDClip 喂给模型的 JD 正文上限（符文数）。招聘正文动辄几千字，整篇塞进去既费 token
// 又会让模型去复述岗位职责；截到这一段足够它抓关键词。
const tailorJDClip = 3000

// tailorTextCapDefault 简历正文的缺省上限（符文数）：真实取值优先用配置项 attachTextCap
// （与对话附件读正文同一个尺），没有配置服务时才用它。
const tailorTextCapDefault = 8000

// tailorSystemPrompt 定制简历的系统提示。承重的是「只许用材料里的事实」那一句：
// 自动投递真会把这份文件交到招聘方手里，模型编一段经历就是替用户造假。
const tailorSystemPrompt = `你是简历定制助手。规则：
1) 只能使用下面材料里出现过的事实，绝不编造经历、公司、年限、技能或数字；材料没有的字段留空或整节不写。
2) 把 JD 强调的关键词对应到候选人**真实具备**的那几项上；不具备的技能不要写进简历。
3) 输出可直接投递的简历正文，Markdown 格式：首行「# 姓名 · 目标头衔」，随后按「个人概述 / 核心技能 / 工作经历 / 项目经历 / 教育背景」分节，没有内容的节整节省略。
4) 只输出简历本身：不要解释、不要修改说明、不要代码块围栏。`

// applyModelTailor 用全局默认模型把「档案 + JD」写成一份定制简历（实现 applypilot.LLMRunner）。
type applyModelTailor struct {
	configs daosvc.IModelConfigDao // 模型配置 DAO（全局默认那一行）
	cfg     config.ConfigService   // 取 attachTextCap 作简历正文上限；可为 nil
	log     applypilot.Logger      // 装配日志（走 common.LogOf 形态）
}

// newApplyModelTailor 构造定制器；configs 为 nil 时返回 nil（接口值为 nil，引擎据此跳过定制）。
//
// 为什么在构造处就判空而不是在 Tailor 里判：Go 里「typed nil 装进接口」会得到一个非 nil 的接口值，
// 引擎那边 a.llm != nil 就成立了，于是每投一条都要失败一次、每条记录都挂一句没用的注释。
func newApplyModelTailor(configs daosvc.IModelConfigDao, cfg config.ConfigService, log applypilot.Logger) applypilot.LLMRunner {
	if configs == nil {
		return nil
	}
	return &applyModelTailor{configs: configs, cfg: cfg, log: log}
}

// Tailor 取全局默认模型，据档案与 JD 生成定制简历文本。
//
// 契约：任何一条走不通都以 error 点名原因，绝不回 ("", nil)——空文本加 nil 会被引擎当成
// 「模型没意见」，投递悄悄用回档案原件而库里还写着定制过。
// ctx 没有下传：本仓一次性 Chat 不带 ctx 形参，超时由模型配置的 timeout_ms 决定（全仓同一形状）。
func (t *applyModelTailor) Tailor(_ context.Context, c *applypilot.Candidate, j *applypilot.JobPosting) (string, error) {
	if c == nil || j == nil {
		return "", fmt.Errorf("缺候选人档案或职位信息，无法定制简历")
	}
	row, err := t.configs.GetGlobalDefault()
	if err != nil {
		return "", fmt.Errorf("读全局默认模型配置失败：%w", err)
	}
	if row == nil {
		return "", fmt.Errorf("还没设全局默认模型（在 AI 配置里选定默认模型后这一步才跑得动）")
	}
	mc := row.ToModelConfig()
	if !mc.Usable() {
		return "", fmt.Errorf("全局默认模型「%s」不完整：baseUrl 与 model 都要填", mc.Model)
	}
	// 定制所依据的简历原件必须先读得出来，再花这份 token：读不出来时若照样问模型，模型只能凭
	// 档案那几个字段编一份，而记录会写着「已生成定制简历」——那是替用户造假材料（用户 2026-11-02 口径②）。
	base, berr := t.resumeBaseText(c)
	if berr != nil {
		return "", berr
	}
	cli, err := clientimpl.Create(mc)
	if err != nil {
		return "", fmt.Errorf("创建模型客户端失败：%w", err)
	}
	resp, err := cli.Chat(&model.ChatRequest{
		Messages: []model.ChatMessage{
			model.SystemMessage(tailorSystemPrompt),
			model.UserMessage(tailorUserPrompt(c, base, j, t.textCap())),
		},
	})
	if err != nil {
		return "", fmt.Errorf("模型调用失败：%w", err)
	}
	if resp == nil {
		return "", fmt.Errorf("模型没有返回任何内容")
	}
	text := strings.TrimSpace(resp.Content)
	if text == "" {
		return "", fmt.Errorf("模型返回空内容（可能被长度或安全策略拦下）")
	}
	return text, nil
}

// textCap 简历正文上限：优先配置项，取不到用缺省值。
func (t *applyModelTailor) textCap() int {
	if t.cfg != nil {
		if n := t.cfg.AttachTextCap(); n > 0 {
			return n
		}
	}
	return tailorTextCapDefault
}

// resumeBaseText 取定制所依据的简历正文，三档分开、不许并成「回空串」：
//   - 档案里存了纯文本 ⇒ (正文, nil)；
//   - 既没存正文也没配路径 ⇒ ("", nil)，这是「真的没有简历原件」，提示词那一行会显式写「没有」；
//   - 路径配了却读不出来（文件不在、权限、格式坏）⇒ ("", error)。
//
// 第三档为什么不能像旧写法那样回空串加一笔日志：空串配上 nil 会被调用方读成「材料齐了」，于是模型
// 凭档案字段编一份简历、记录写着「已生成定制简历并投递这一份」，而那份材料从没依据过任何原件——
// 交出去的文件是要给招聘方看的，编造经历等于替用户造假。
// 读法仍与对话附件、文档预览共用同一把注册表（docproc.Default()），不许各写一套。
func (t *applyModelTailor) resumeBaseText(c *applypilot.Candidate) (string, error) {
	if s := strings.TrimSpace(c.ResumeText); s != "" {
		return s, nil
	}
	p := strings.TrimSpace(c.ResumePath)
	if p == "" {
		return "", nil
	}
	res, err := docproc.Default().Read(p, dpi.ReadOptions{})
	if err != nil {
		if t.log != nil {
			t.log.Warnf("[applypilot] 读简历原件失败（%s）：%v", p, err)
		}
		return "", fmt.Errorf("简历原件读不出来（%s）：%w——这一步不往下走：不凭档案字段编一份定制简历交出去", p, err)
	}
	return strings.TrimSpace(res.Markdown), nil
}

// applyDocxRenderer 把定制出来的 Markdown 落成 .docx（实现 applypilot.ResumeRenderer）。
//
// 落点是 work/uploads（与 ResumeVersion.StoragePath 上记的那份一致）：定制件是要上传给外部
// 站点的文件，得是一个用户能在「附件/产出」那一圈看得见的真实路径，不是系统临时目录。
type applyDocxRenderer struct {
	cfg config.ConfigService // 取 UploadsDir；nil 时如实报错，不回落临时目录
}

// newApplyDocxRenderer 构造落盘器；cfg 为 nil 时返回 nil（接口值真为 nil，引擎据此只用档案原件并记一笔）。
func newApplyDocxRenderer(cfg config.ConfigService) applypilot.ResumeRenderer {
	if cfg == nil {
		return nil
	}
	return &applyDocxRenderer{cfg: cfg}
}

// RenderResume 把 markdown 写成 <uploads>/applypilot_<职位>_<毫秒>.docx，返回绝对路径。
//
// 失败一律回 error（调用方会回退档案原件并把原因写进投递记录）；空 markdown 不算成功。
func (r *applyDocxRenderer) RenderResume(_ context.Context, c *applypilot.Candidate, j *applypilot.JobPosting, markdown string) (string, error) {
	if strings.TrimSpace(markdown) == "" {
		return "", fmt.Errorf("定制文本为空，没有可落盘的内容")
	}
	dir := strings.TrimSpace(r.cfg.UploadsDir())
	if dir == "" {
		return "", fmt.Errorf("上传目录不可用（work/uploads 没配出来）")
	}
	if err := common.EnsureDir(dir); err != nil {
		return "", fmt.Errorf("创建上传目录失败：%w", err)
	}
	name := "applypilot_" + safeFileStem(j.ID) + "_" + strconv.FormatInt(time.Now().UnixMilli(), 10) + ".docx"
	dst := filepath.Join(dir, name)
	if err := docproc.Default().Write(markdown, dst, dpi.WriteOptions{Title: resumeDocTitle(c, j)}); err != nil {
		return "", fmt.Errorf("定制简历写成 docx 失败：%w", err)
	}
	return dst, nil
}

// resumeDocTitle 文档标题（落进 docx 的核心属性与首个标题）：「姓名 · 应聘职位」。
func resumeDocTitle(c *applypilot.Candidate, j *applypilot.JobPosting) string {
	if c == nil || j == nil {
		return "定制简历"
	}
	if strings.TrimSpace(c.Name) == "" {
		return "定制简历 · " + j.Title
	}
	return c.Name + " · " + j.Title
}

// tailorUserPrompt 拼用户消息：档案摘要 + 简历正文 + JD。
//
// 简历正文缺字段时要显式写「没有」，否则模型会把空缺当「不重要」，输出一份什么都不提的简历。
func tailorUserPrompt(c *applypilot.Candidate, resumeMD string, j *applypilot.JobPosting, maxRunes int) string {
	var b strings.Builder
	b.WriteString("【候选人档案】\n")
	b.WriteString("姓名：" + orNone(c.Name) + "\n")
	b.WriteString("当前/目标头衔：" + orNone(c.Title) + "\n")
	b.WriteString("工作年限：" + nonNeg(c.YearsExp) + "\n")
	b.WriteString("城市：" + orNone(c.Location) + "\n")
	b.WriteString("邮箱：" + orNone(c.Email) + "　电话：" + orNone(c.Phone) + "\n")
	b.WriteString("技能标签：" + orNone(strings.Join(c.Skills, "、")) + "\n")
	if len(c.Preferences.TargetRoles) > 0 {
		b.WriteString("目标职位：" + strings.Join(c.Preferences.TargetRoles, "、") + "\n")
	}
	b.WriteString("\n【简历正文（定制只许依据这份材料）】\n")
	if strings.TrimSpace(resumeMD) == "" {
		b.WriteString("（档案里没有可用的简历正文：只按上面的档案字段组织，不要凭空补经历）\n")
	} else {
		b.WriteString(clipRunes(resumeMD, maxRunes) + "\n")
	}
	b.WriteString("\n【应聘职位】\n")
	b.WriteString("公司：" + orNone(j.Company) + "\n")
	b.WriteString("职位：" + orNone(j.Title) + "\n")
	b.WriteString("地点：" + orNone(j.Location) + "\n")
	if len(j.RequiredSkills) > 0 {
		b.WriteString("JD 要求的技能：" + strings.Join(j.RequiredSkills, "、") + "\n")
	}
	b.WriteString("JD 正文：\n" + clipRunes(j.Description, tailorJDClip) + "\n")
	return b.String()
}

// orNone 空值占位，避免提示词里出现「姓名：」这种后半空行的读法。
func orNone(s string) string {
	if t := strings.TrimSpace(s); t != "" {
		return t
	}
	return "（未填写）"
}

// nonNeg 年限读数：负数是脏数据，按「未填写」交代而不是把负数喂给模型。
func nonNeg(n int) string {
	if n <= 0 {
		return "（未填写）"
	}
	return strconv.Itoa(n) + " 年"
}

// clipRunes 按符文截断（中文一个字算一个，不切在多字节中间）。
func clipRunes(s string, n int) string {
	if n <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "\n…（以上按长度上限截断）"
}

// safeFileStem 把职位 id 收成可当文件名的那一段。
//
// 必须做这一步：id 来自外部招聘接口的返回值，直接拼进路径就能被 "../" 或绝对路径带出 uploads。
// 只留字母数字与 -_（点也吃掉：文件名末尾另接扩展名，留点只会放行「..」这类片段）。
func safeFileStem(id string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(id) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
		if b.Len() >= 40 {
			break
		}
	}
	if s := b.String(); s != "" {
		return s
	}
	return "job"
}
