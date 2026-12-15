// apply_candidate_extract.go：把「一份简历正文」变成一张可用的 AI 求职员工档案。
//
// 为什么需要这一步：candidate.json 一直是唯一入口，而它没有任何写侧——用户要跑「自动投简历」
// 只能手抄一份 JSON（界面上那句「请在 <数据根>/applypilot/candidate.json 配置」就是当时的全部指引）。
// 这里补的是那一段：上传简历 → 读正文 → 一次模型调用 → 草稿 → 用户在界面上看过改过 → 保存。
//
// 红线与定制简历同一条（用户 2026-11-02 口径②）：任何一步走不通都以 error 点名原因，绝不交出
// 「看着完整」的假档案。模型没给的字段照实空着，并把「还缺哪几项」一起带回给界面，
// 而不是替用户编一个邮箱。
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	clientimpl "github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// candidateExtractTextCap 缺省的简历正文上限（符文数）：真实取值优先用配置项 attachTextCap
// （与对话附件、定制简历同一把尺），没有配置服务时才用它。
const candidateExtractTextCap = 6000

// candidateSystemPrompt 提取档案的系统提示。承重的是「只许用材料里出现过的事实」那一句：
// 这张档案之后会被真投递使用（姓名/邮箱/电话会填进招聘站点的表单），编一个邮箱就是替用户造假。
//
// 2026-11-05 起多要一份 **resume_data**（简历的结构化正文）：界面上的录入表单、预览与导出读的都是
// 它，而上面那批平铺字段只服务评分与投递那两件事。两份都要的理由不是重复——
// 平铺那几格装不下「几段经历、每段哪几条职责」这种形状，硬塞就会把简历压成一句话。
const candidateSystemPrompt = `你是简历信息抽取助手。把下面这份简历正文抽成一张求职者档案，**只输出一个 JSON 对象**，不要解释、不要代码块围栏、不要结尾说明。

字段（全部顶层键）：
- name：姓名（简历上没有就留空字符串 ""）
- email：邮箱
- phone：电话
- location：常居城市
- title：目标头衔（如「后端工程师」）
- years_exp：工作年限，整数；简历写「3 年+」这类取 3
- skills：技能字符串数组，只收简历里明确出现过的技术/工具/能力
- preferences：对象，含
  · target_roles：想找的岗位名数组
  · locations：可接受城市数组（简历接受远程时把「远程」放进去）
  · remote_ok：布尔，是否接受远程
  · min_salary：整数，年薪最低期望（人民币元；简历没提就 0）
  · exclude_words：不希望出现的行业/岗位关键词数组（没有就 []）
  · min_score：0 到 1 的小数，自动投递的匹配分闸门；用户没明示就填 0.6
  · max_per_company：整数，每家公司累计投递上限；没明示填 2
  · max_per_round：整数，单轮最多评估多少条职位；没明示填 20
- resume_data：这份简历的结构化正文（用来渲染预览和导出 Word/PDF），对象，含下面这些键
  · basic：对象，含 name（姓名）、title（头衔）、email、phone、location（照抄正文写法，没有的给 ""）
  · experience：数组，每段工作经历一个对象，含 company（公司）、position（职位）、
    date（起止，照抄正文那一段，如 "2021.03 - 2024.06"）、details（该段职责，多条用换行分隔）
  · projects：数组，每个项目一个对象，含 name、role、date、description、link（简历没有项目就给 []）
  · customData：对象，键是栏目名、值是条目数组；**教育经历必须写成 customData["教育经历"]**，
    每条含 title（学校）、subtitle（专业与学历）、dateRange（起止）、description（在校经历，没有给 ""）
  · selfEvaluationContent：字符串，「个人优势 / 自我评价」那一段的全文（没有给 ""）

规则：
1) 只能使用简历正文里出现过的事实。正文没有的字段一律留空（字符串给 ""、数组给 []、数字给 0），**绝不猜测、绝不补全、绝不按常见情况推断**。
2) 不要把 JSON 之外的任何字符写进回复。
3) 拿不准的写法按原文照抄，不要翻译或改写姓名、公司名、技能名。
4) resume_data 里每个栏目都要给（没内容就给 [] 或 ""），不要整个键省掉——省掉等于这份简历少了那一栏。`

// applyCandidateService 档案的读写与 AI 提取。
type applyCandidateService struct {
	rootDir func() string          // 数据根（现取，不在构造时冻结）
	configs daosvc.IModelConfigDao // 全局默认模型那一行；可为 nil
	cfg     config.ConfigService   // 取 attachTextCap 作正文上限；可为 nil
	log     applypilot.Logger      // 装配日志
}

// newApplyCandidateService 构造档案服务。configs 为 nil 时仍可读写档案，
// 只有「让 AI 生成」那一步会如实报「没接模型」——档案面板不该因为模型没配就整个打不开。
func newApplyCandidateService(rootDir func() string, configs daosvc.IModelConfigDao, cfg config.ConfigService, log applypilot.Logger) *applyCandidateService {
	if log == nil {
		log = common.LogOf("ApplyCandidate")
	}
	return &applyCandidateService{rootDir: rootDir, configs: configs, cfg: cfg, log: log}
}

// Load 现读盘上档案与病因（空病因 = 真的没配）。
func (s *applyCandidateService) Load() (*applypilot.Candidate, string) {
	if s == nil || s.rootDir == nil {
		return nil, "档案服务未装配（没定数据根）"
	}
	return loadApplyCandidate(s.rootDir())
}

// Save 落盘（原子写；id 为空当场拒绝）。
func (s *applyCandidateService) Save(c *applypilot.Candidate) error {
	if s == nil || s.rootDir == nil {
		return fmt.Errorf("还没定数据根，档案没处可写")
	}
	return saveApplyCandidate(s.rootDir(), c)
}

// textCap 简历正文上限：优先配置项，取不到用缺省值。
func (s *applyCandidateService) textCap() int {
	if s.cfg != nil {
		if n := s.cfg.AttachTextCap(); n > 0 {
			return n
		}
	}
	return candidateExtractTextCap
}

// Extract 用全局默认模型把简历正文抽成一张档案草稿。
//
// resumePath 是这份原件存到 uploads 之后的路径（可为空）：它进档案的 resume_path，
// 之后「定制简历」与「审核通过真投递」才拿得到原件——只留正文不留路径，就成了「我们读得到，
// 但发不出那份文件」。
//
// 契约：任何一步走不通都回 error 并点名，绝不回 (空草稿, nil)。
// ctx 没有下传：本仓一次性 Chat 不带 ctx 形参，超时由模型配置的 timeout_ms 决定（全仓同一形状）。
func (s *applyCandidateService) Extract(_ context.Context, resumeText, resumePath string) (*applypilot.CandidateDraft, error) {
	if s == nil {
		return nil, fmt.Errorf("档案服务未装配")
	}
	text := strings.TrimSpace(resumeText)
	if text == "" {
		return nil, fmt.Errorf("简历正文是空的（读出来 0 个字）：这一步不凭空气生成档案。" +
			"先确认那份文件真有可提取的正文——扫描件/纯图片简历要的是 OCR，不是这一步")
	}
	if s.configs == nil {
		return nil, fmt.Errorf("还没接模型配置，AI 生成这一步跑不动：先在 AI 配置里设好全局默认模型")
	}
	row, err := s.configs.GetGlobalDefault()
	if err != nil {
		return nil, fmt.Errorf("读全局默认模型配置失败：%w", err)
	}
	if row == nil {
		return nil, fmt.Errorf("还没设全局默认模型（在 AI 配置里选定默认模型后这一步才跑得动）")
	}
	mc := row.ToModelConfig()
	if !mc.Usable() {
		return nil, fmt.Errorf("全局默认模型「%s」不完整：baseUrl 与 model 都要填", mc.Model)
	}
	cli, err := clientimpl.Create(mc)
	if err != nil {
		return nil, fmt.Errorf("创建模型客户端失败：%w", err)
	}
	resp, err := cli.Chat(&model.ChatRequest{
		Messages: []model.ChatMessage{
			model.SystemMessage(candidateSystemPrompt),
			model.UserMessage(candidateUserPrompt(text, s.textCap())),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("模型调用失败：%w", err)
	}
	if resp == nil {
		return nil, fmt.Errorf("模型没有返回任何内容")
	}
	content := strings.TrimSpace(resp.Content)
	if content == "" {
		return nil, fmt.Errorf("模型返回空内容（可能被长度或安全策略拦下）")
	}
	obj, err := candidateJSONObject(content)
	if err != nil {
		return nil, err
	}
	var c applypilot.Candidate
	if err := json.Unmarshal(obj, &c); err != nil {
		return nil, fmt.Errorf("模型交回的 JSON 读不成档案：%w", err)
	}
	// id 与简历原件由我们定，不信模型给的：模型会照抄提示里的示例、或把上一份档案的 id 带过来，
	// 那会让新档案顶掉库里那一份（而库里那份是用户对雇主做过投递的依据）。
	c.ID = ""
	c.ResumeText = text
	c.ResumePath = strings.TrimSpace(resumePath)
	// 模型没按格式回 resume_data（只回了平铺那几格、或回了一枚空对象）时，用平铺字段搭一份
	// **最小的**结构化正文，而不是把一张空白表单交回用户。
	if blankJSON(c.ResumeData) {
		c.ResumeData = fallbackResumeData(&c)
	}
	c.ColumnErrs = nil
	s.log.Infof("[applypilot] 简历正文 %d 字已交全局默认模型「%s」抽取档案", len([]rune(text)), mc.Model)
	return &applypilot.CandidateDraft{Candidate: &c, Model: mc.Model, Missing: c.MissingSubmitFields()}, nil
}

// candidateJSONObject 从模型回复里取出那一个 JSON 对象。
//
// 为什么不能直接 Unmarshal 整段：模型常在 JSON 外面裹 ```json 围栏、或前后各加一句中文说明。
// 这里只承认第一对到最后一对花括号之间的内容；一对都取不到就点名（带回前 120 字原文），
// 绝不回一个空对象——空对象会被读成「模型说这份简历什么都没写」，而实际是它根本没按格式回话。
func candidateJSONObject(content string) ([]byte, error) {
	a := strings.Index(content, "{")
	b := strings.LastIndex(content, "}")
	if a < 0 || b < a {
		clip := content
		if len([]rune(clip)) > 120 {
			clip = string([]rune(clip)[:120])
		}
		return nil, fmt.Errorf("模型没交出 JSON 对象（回的是自然语言，或被长度拦腰截断）：前 120 字=%q", clip)
	}
	return []byte(content[a : b+1]), nil
}

// candidateUserPrompt 拼用户消息：正文按上限裁，并说明裁了多少（裁了不说＝模型以为简历就这么短）。
func candidateUserPrompt(text string, maxRunes int) string {
	r := []rune(text)
	body := text
	if maxRunes > 0 && len(r) > maxRunes {
		body = string(r[:maxRunes]) + fmt.Sprintf("\n……（正文共 %d 字，已截到前 %d 字）", len(r), maxRunes)
	}
	return "简历正文：\n" + body + "\n\n现在只输出一个 JSON 对象。"
}

// blankJSON 这一格是不是「没有内容」：没给、给成 null、或给了一枚空对象 {} 都算。
//
// {} 是最容易被漏的一档：模型照着提示写了 resume_data 却一个键都没填，
// 只看 len(raw)>0 就会把它当成「这份简历有了」，界面上看到的仍是一张空白表单。
func blankJSON(raw []byte) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null" || s == "{}"
}

// fallbackResumeData 用平铺那几格搭一份**最小的**结构化正文（模型没回 resume_data 时的回落）。
//
// 为什么要这一手而不是让它空着：录入表单、预览、导出读的都是 resume_data，
// 空着等于「上传完简历却看到一张空白表单」，而实际是模型没按格式回话——那条静默失败会被读成
// 我们的抽取整件没工作。搭出来的这份只含平铺字段里真有的那几格，经历与教育照实给空数组，
// 一个栏目都不替用户编（口径②：走不通就说清是哪一种走不通，而不是假装完整）。
func fallbackResumeData(c *applypilot.Candidate) []byte {
	out := map[string]any{
		"basic": map[string]any{"name": c.Name, "title": c.Title, "email": c.Email,
			"phone": c.Phone, "location": c.Location},
		"experience":            []any{},
		"customData":            map[string]any{},
		"selfEvaluationContent": "",
	}
	b, err := json.Marshal(out)
	if err != nil {
		// 这份对象是自己搭的（全是标量与空集合），理论上编不坏；真坏了就留空，
		// 由界面那句「还没录入简历」如实说，不塞一份半截 JSON 进去。
		return nil
	}
	return b
}
