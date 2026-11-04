package applypilot

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// 本文件落地设计文档 §4 的「招聘站点插件化适配器」——真实零 token 抓取：
// 对齐 career-ops _registry.mjs 的「零 token 扫描公共 posting API」思路，直接解析
// Greenhouse / Lever / Ashby 的公开 JSON 接口（无需鉴权、不消耗 LLM），与 LLM 解耦。
//
// 接口契约以 2026-11-01 的真实响应为准（三处旧实现都与线上不符，这里逐条钉住）：
//   · Greenhouse：GET boards-api.greenhouse.io/v1/boards/{token}/jobs?content=true
//     其 id 是**数字**、公司字段叫 company_name、content 是 **HTML 实体转义**过的富文本，
//     没有 application_url / salary_ranges；投递入口就是 absolute_url。
//   · Lever：GET api.lever.co/v0/postings/{token}?mode=json（v1 返回 401）；
//     顶层是数组，salaryRange.min/max 是**数字**而不是 "$120,000" 文本。
//   · Ashby：GET api.ashbyhq.com/posting-api/job-board/{org}?includeCompensation=true
//     （旧路径 postings-api.jobs 返回 401）；字段是 location / publishedAt / jobUrl / applyUrl，
//     没有 companyName / locationName；薪资在 compensation.compensationTiers[].components[]。
//
// 安全基线：本文件只负责「发现」——FetchJobs 只读不写；Apply（投递）一律由调用方经
// BrowserEngine 驱动，且受 strategy 的「绝不代投」闸门约束（见 strategy.go）。不存在 headless 裸提交。

// 三家公开接口的默认地址（测试拿它钉住「别再退回 v1 / postings-api.jobs」）。
const (
	greenhouseJobsURL = "https://boards-api.greenhouse.io/v1/boards/%s/jobs?content=true"
	leverPostingsURL  = "https://api.lever.co/v0/postings/%s?mode=json"
	ashbyBoardURL     = "https://api.ashbyhq.com/posting-api/job-board/%s?includeCompensation=true"
)

// BoardSpec 一个招聘看板的接入配置（对应 boards.json 中的一条）。
type BoardSpec struct {
	Type    string `json:"type"`     // greenhouse / lever / ashby
	Token   string `json:"token"`    // greenhouse 的 board token / lever·ashby 的 company 标识
	BaseURL string `json:"base_url"` // 可选：覆盖默认 API 基址（自托管 / 代理场景）
	Limit   int    `json:"limit"`    // 单看板抓取上限（0 = 默认 50）
}

// LoadBoards 从 <rootDir>/applypilot/boards.json 读取看板接入清单。
// 只有「这个文件不存在」才等于没配（返回空清单且 err==nil，安全：不联网、不裸爬）；
// 文件在却读不出来（权限/IO/盘坏）必须把错误带回去——不然它会被叫成「未配置招聘源」，
// 用户去核对文件内容，而该核对的是权限（口径②：降级必须点名）。
//
// 认不出的那几条**照原样交出**，不再在这里悄悄丢掉：丢掉就没人看得见它，界面也就没法让用户去改
// 一条自己读不到的配置（与「部分读数」同一口径）。谁能用、谁不能用由 BoardIssue 逐条说。
func LoadBoards(path string) ([]BoardSpec, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var specs []BoardSpec
	if err := json.Unmarshal(b, &specs); err != nil {
		return nil, fmt.Errorf("解析 boards.json 失败: %w", err)
	}
	out := make([]BoardSpec, 0, len(specs))
	for _, s := range specs {
		s.Type = strings.ToLower(strings.TrimSpace(s.Type))
		s.Token = strings.TrimSpace(s.Token)
		if s.Limit <= 0 {
			s.Limit = 50
		}
		out = append(out, s)
	}
	return out, nil
}

// 三种「这一条用不了」的病因（唯一出处：界面横幅、PUT 校验、每轮现读三处共用同一把尺）。
const (
	boardIssueNoType  = "没写类型（type 只认 greenhouse / lever / ashby）"
	boardIssueBadType = "类型不认识（内置抓取器只有 greenhouse / lever / ashby 三家）"
	boardIssueNoToken = "没写看板标识（token：greenhouse 的 board token，lever·ashby 的公司名）"
)

// BoardIssue 一条看板配置为什么用不了；空串 = 能用。
//
// 为什么逐条说：boards.json 里写了三条而 type 全拼错时注册表是空的，空注册表只会回一句
// 「未配置任何招聘源」——用户明明配过，读到这句会以为保存没生效，于是再配一遍、再听一遍那句谎话。
func BoardIssue(s BoardSpec) string {
	t := strings.ToLower(strings.TrimSpace(s.Type))
	if t == "" {
		return boardIssueNoType
	}
	s.Type = t
	if boardFetch(s, nil) == nil {
		return boardIssueBadType
	}
	if strings.TrimSpace(s.Token) == "" {
		return boardIssueNoToken
	}
	return ""
}

// BoardIssues 逐条点名「哪几条用不了」，按清单里的行序（第 1 条起算，界面上就按这个序画行）。
func BoardIssues(specs []BoardSpec) []string {
	var out []string
	for i, s := range specs {
		if why := BoardIssue(s); why != "" {
			out = append(out, fmt.Sprintf("第 %d 条：%s", i+1, why))
		}
	}
	return out
}

// UsableBoards 清单里真正能用的那几条（注册表与「配了几家」的读数共用这一处判定）。
func UsableBoards(specs []BoardSpec) []BoardSpec {
	out := make([]BoardSpec, 0, len(specs))
	for _, s := range specs {
		if BoardIssue(s) == "" {
			out = append(out, s)
		}
	}
	return out
}

// BoardsBlock 这一轮是不是一个源都没接上；回空串表示至少接上一条（可以跑）。
//
// 三种形状各说一句，且都不许并进 ErrNoSources 那句「未配置任何招聘源」：
// 清单为空（文件不在）→ 空串，由 ErrNoSources 去点名那个文件——那句在这一格是对的；
// 写了 N 条、一条都不认得 → 点名「N 条没一条接上」加逐条原因；
// 文件读不出来 → 调用方自己带 IO/JSON 的原文，不走这里。
func BoardsBlock(specs []BoardSpec) string {
	if len(specs) == 0 || len(UsableBoards(specs)) > 0 {
		return ""
	}
	return fmt.Sprintf("%d 条没一条接上（%s）", len(specs), strings.Join(BoardIssues(specs), "；"))
}

// NewBoardSource 造一个「每次调用现读这个文件」的 BoardSource（生产装配用它；路径由调用方给，
// 本包不认识数据根）。三态在这里一次收敛，界面上与摘要里那三句话因此是同一把尺：
// 文件不在 → 空注册表 + 无病因（让 ErrNoSources 去点名那个文件）；
// 文件在、读不出来 → 只回病因，整轮跳过；
// 文件在、全接不上 → 病因；接上一部分 → 注册表照用，坏的那几条进 Issues 让摘要点名。
func NewBoardSource(path func() string, client *http.Client) BoardSource {
	return func() BoardsRead {
		if path == nil {
			return BoardsRead{Registry: BuildRegistry(nil, client)}
		}
		p := path()
		if p == "" {
			return BoardsRead{Registry: BuildRegistry(nil, client)}
		}
		specs, err := LoadBoards(p)
		if err != nil {
			return BoardsRead{Cause: "boards.json 读不出来：" + err.Error()}
		}
		reg := BuildRegistry(specs, client)
		if block := BoardsBlock(specs); block != "" {
			return BoardsRead{Registry: reg, Cause: block}
		}
		return BoardsRead{Registry: reg, Issues: BoardIssues(specs)}
	}
}

// ProbeBoard 现抓一块看板一次，只回「取回几条」，不入库也不评分。
//
// 界面上那枚「试抓」用的就是它：token 拼错、站点换了接口这类事，应该在用户按下保存的这一分钟
// 说破，而不是等下一轮调度在日志里悄悄失败——那时界面上只会多一条「本轮没职位」。
// 失败时也把已取回的条数带回去：一家挂了但它先返回过一半职位，两个数都要看得见。
func ProbeBoard(ctx context.Context, s BoardSpec, client *http.Client) (int, error) {
	f := boardFetch(s, client)
	if f == nil {
		return 0, fmt.Errorf("这条看板用不了：%s", BoardIssue(s))
	}
	js, err := f(ctx, Query{})
	if err != nil {
		return len(js), err
	}
	return len(js), nil
}

// BuildRegistry 按看板清单构建带真实抓取实现的注册表；清单为空时返回仅含空适配器的注册表（安全默认）。
//
// 同一类型的多块看板合并成一个适配器（fanOut）：Register 是按类型覆盖的，旧写法里 boards.json
// 列两家 greenhouse 就只剩后一家——前一份配置静默失效，界面读起来像「配了两家只来一家」。
func BuildRegistry(specs []BoardSpec, client *http.Client) *Registry {
	if client == nil {
		client = http.DefaultClient
	}
	r := NewRegistry()
	byType := map[string][]FetchFunc{}
	var order []string // 首次出现的类型顺序：注册顺序即 List() 顺序，保持稳定可测
	for _, s := range specs {
		if BoardIssue(s) != "" {
			continue // 用不了的那条不注册：判据与界面上的横幅是同一句（见 BoardIssue）
		}
		f := boardFetch(s, client)
		if _, ok := byType[s.Type]; !ok {
			order = append(order, s.Type)
		}
		byType[s.Type] = append(byType[s.Type], f)
	}
	for _, t := range order {
		r.Register(NewAdapter(t, fanOut(byType[t]), nil))
	}
	return r
}

// boardFetch 一块看板对应的抓取实现；类型不认识时返回 nil（这条配置被忽略，不注册空实现）。
func boardFetch(s BoardSpec, client *http.Client) FetchFunc {
	switch s.Type {
	case "greenhouse":
		return GreenhouseFetch(s.Token, s.BaseURL, s.Limit, client)
	case "lever":
		return LeverFetch(s.Token, s.BaseURL, s.Limit, client)
	case "ashby":
		return AshbyFetch(s.Token, s.BaseURL, s.Limit, client)
	}
	return nil
}

// fanOut 把同类型的多块看板串成一次抓取：逐家调用，一家挂了不拦别家。
//
// 返回的是「合并结果 + 聚合错误」双值：上游 AutoApplying 会把部分失败连同已取回的职位一起上交，
// 所以这里不必把某一家的 5xx 伪装成全盘成功，也不该让它抹掉另外几家的职位。
func fanOut(fs []FetchFunc) FetchFunc {
	return func(ctx context.Context, q Query) ([]JobPosting, error) {
		var out []JobPosting
		var errs []string
		for _, f := range fs {
			js, err := f(ctx, q)
			out = append(out, js...)
			if err != nil {
				errs = append(errs, err.Error())
			}
		}
		switch {
		case len(errs) == 0:
			return out, nil
		case len(out) == 0:
			return nil, fmt.Errorf("该类型全部看板抓取失败：%s", strings.Join(errs, "; "))
		default:
			return out, fmt.Errorf("部分看板抓取失败：%s", strings.Join(errs, "; "))
		}
	}
}

// ───────────────────────── Greenhouse ─────────────────────────

// GreenhouseFetch 返回抓取某 Greenhouse 公开看板的 FetchFunc。
// 接口：GET https://boards-api.greenhouse.io/v1/boards/{token}/jobs?content=true
func GreenhouseFetch(token, baseURL string, limit int, client *http.Client) FetchFunc {
	if baseURL == "" {
		baseURL = fmt.Sprintf(greenhouseJobsURL, token)
	} else {
		baseURL = strings.TrimRight(baseURL, "/") + "/jobs?content=true"
	}
	return func(ctx context.Context, q Query) ([]JobPosting, error) {
		body, err := httpGet(ctx, client, baseURL)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Jobs []struct {
				ID      json.Number `json:"id"` // 线上是数字，声明成 string 会让整个看板 unmarshal 失败
				Title   string      `json:"title"`
				Company string      `json:"company_name"`
				Loc     struct {
					Name string `json:"name"`
				} `json:"location"`
				AbsoluteURL    string `json:"absolute_url"`
				Content        string `json:"content"` // HTML 实体转义过的富文本
				FirstPublished string `json:"first_published"`
				UpdatedAt      string `json:"updated_at"`
				Metadata       []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"metadata"`
			} `json:"jobs"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, fmt.Errorf("greenhouse 解析失败: %w", err)
		}
		var out []JobPosting
		for _, j := range resp.Jobs {
			if limit > 0 && len(out) >= limit {
				break
			}
			if j.AbsoluteURL == "" {
				continue // 没有投递入口的职位不进入流水线
			}
			company := j.Company
			if company == "" {
				company = token
			}
			posted := parseTimeMs(j.FirstPublished)
			if posted == 0 {
				posted = parseTimeMs(j.UpdatedAt)
			}
			remote := looksRemote(j.Loc.Name)
			for _, m := range j.Metadata {
				if strings.EqualFold(strings.TrimSpace(m.Name), "Location Type") && strings.EqualFold(strings.TrimSpace(m.Value), "Remote") {
					remote = true
				}
			}
			out = append(out, JobPosting{
				ID:          "gh:" + j.ID.String(),
				Source:      "greenhouse",
				Company:     company,
				Title:       j.Title,
				Location:    j.Loc.Name,
				URL:         j.AbsoluteURL,
				Description: cleanHTML(j.Content),
				ApplyURL:    j.AbsoluteURL,
				Remote:      remote,
				PostedAt:    posted,
			})
		}
		return out, nil
	}
}

// ───────────────────────── Lever ─────────────────────────

// LeverFetch 返回抓取某 Lever 公开职位的 FetchFunc。
// 接口：GET https://api.lever.co/v0/postings/{company}?mode=json
func LeverFetch(company, baseURL string, limit int, client *http.Client) FetchFunc {
	if baseURL == "" {
		baseURL = fmt.Sprintf(leverPostingsURL, company)
	} else {
		baseURL = strings.TrimRight(baseURL, "/") + "?mode=json"
	}
	return func(ctx context.Context, q Query) ([]JobPosting, error) {
		body, err := httpGet(ctx, client, baseURL)
		if err != nil {
			return nil, err
		}
		var jobs []struct {
			ID               string `json:"id"`
			Text             string `json:"text"`
			HostedURL        string `json:"hostedUrl"`
			ApplyURL         string `json:"applyUrl"`
			DescriptionPlain string `json:"descriptionPlain"`
			Description      string `json:"description"`
			CreatedAt        int64  `json:"createdAt"` // 毫秒时间戳
			WorkplaceType    string `json:"workplaceType"`
			Categories       struct {
				Location     string   `json:"location"`
				AllLocations []string `json:"allLocations"`
			} `json:"categories"`
			SalaryRange struct {
				Min      moneyValue `json:"min"` // 线上是数字；moneyValue 兼容字符串形状
				Max      moneyValue `json:"max"`
				Interval string     `json:"interval"`
			} `json:"salaryRange"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil {
			return nil, fmt.Errorf("lever 解析失败: %w", err)
		}
		var out []JobPosting
		for _, j := range jobs {
			if limit > 0 && len(out) >= limit {
				break
			}
			apply := j.ApplyURL
			if apply == "" && j.HostedURL != "" {
				apply = strings.TrimRight(j.HostedURL, "/") + "/apply"
			}
			loc := j.Categories.Location
			if loc == "" && len(j.Categories.AllLocations) > 0 {
				loc = j.Categories.AllLocations[0]
			}
			desc := j.DescriptionPlain
			if strings.TrimSpace(desc) == "" {
				desc = cleanHTML(j.Description)
			}
			posted := j.CreatedAt
			if posted > 0 && posted < 1e12 { // 防御：秒级时间戳统一成毫秒
				posted *= 1000
			}
			smin, smax, sunread := salaryPair(j.SalaryRange.Min, j.SalaryRange.Max, j.SalaryRange.Interval)
			out = append(out, JobPosting{
				ID:               "lv:" + j.ID,
				Source:           "lever",
				Company:          company,
				Title:            j.Text,
				Location:         loc,
				URL:              j.HostedURL,
				Description:      strings.TrimSpace(desc),
				SalaryMin:        smin,
				SalaryMax:        smax,
				SalaryUnreadable: sunread,
				ApplyURL:         apply,
				Remote:           strings.EqualFold(j.WorkplaceType, "remote") || looksRemote(loc),
				PostedAt:         posted,
			})
		}
		return out, nil
	}
}

// ───────────────────────── Ashby ─────────────────────────

// AshbyFetch 返回抓取某 Ashby 公开职位的 FetchFunc。
// 接口：GET https://api.ashbyhq.com/posting-api/job-board/{company}?includeCompensation=true
func AshbyFetch(company, baseURL string, limit int, client *http.Client) FetchFunc {
	if baseURL == "" {
		baseURL = fmt.Sprintf(ashbyBoardURL, company)
	} else {
		baseURL = strings.TrimRight(baseURL, "/") + "?includeCompensation=true"
	}
	return func(ctx context.Context, q Query) ([]JobPosting, error) {
		body, err := httpGet(ctx, client, baseURL)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Jobs []struct {
				ID               string `json:"id"`
				Title            string `json:"title"`
				Location         string `json:"location"`
				JobURL           string `json:"jobUrl"`
				ApplyURL         string `json:"applyUrl"`
				DescriptionHTML  string `json:"descriptionHtml"`
				DescriptionPlain string `json:"descriptionPlain"`
				PublishedAt      string `json:"publishedAt"`
				IsRemote         bool   `json:"isRemote"`
				IsListed         *bool  `json:"isListed"` // 缺省视为已发布
				WorkplaceType    string `json:"workplaceType"`
				Secondary        []struct {
					Location string `json:"location"`
				} `json:"secondaryLocations"`
				Compensation struct {
					Tiers []struct {
						Components []struct {
							Type     string     `json:"compensationType"`
							Interval string     `json:"interval"`
							Min      moneyValue `json:"minValue"`
							Max      moneyValue `json:"maxValue"`
						} `json:"components"`
					} `json:"compensationTiers"`
				} `json:"compensation"`
			} `json:"jobs"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, fmt.Errorf("ashby 解析失败: %w", err)
		}
		var out []JobPosting
		for _, j := range resp.Jobs {
			if limit > 0 && len(out) >= limit {
				break
			}
			if j.IsListed != nil && !*j.IsListed {
				continue // 内部/未发布职位不进入流水线
			}
			apply := j.ApplyURL
			if apply == "" {
				apply = j.JobURL
			}
			if apply == "" {
				continue
			}
			loc := j.Location
			if loc == "" && len(j.Secondary) > 0 {
				loc = j.Secondary[0].Location
			}
			desc := j.DescriptionPlain
			if strings.TrimSpace(desc) == "" {
				desc = cleanHTML(j.DescriptionHTML)
			}
			var smin, smax int
			var salaryUnreadable bool // 这一条写了薪资却没读出数：与「压根没披露」分开（见 salaryPair）
			for _, tier := range j.Compensation.Tiers {
				for _, c := range tier.Components {
					if !strings.EqualFold(c.Type, "Salary") {
						continue
					}
					lo, hi, bad := salaryPair(c.Min, c.Max, c.Interval)
					if lo == 0 && hi == 0 {
						salaryUnreadable = salaryUnreadable || bad
						continue
					}
					smin, smax, salaryUnreadable = lo, hi, false
					break
				}
				if smin != 0 || smax != 0 {
					break
				}
			}
			out = append(out, JobPosting{
				ID:               "as:" + j.ID,
				Source:           "ashby",
				Company:          company,
				Title:            j.Title,
				Location:         loc,
				URL:              j.JobURL,
				Description:      strings.TrimSpace(desc),
				SalaryMin:        smin,
				SalaryMax:        smax,
				SalaryUnreadable: salaryUnreadable,
				ApplyURL:         apply,
				Remote:           j.IsRemote || strings.EqualFold(j.WorkplaceType, "remote") || looksRemote(loc),
				PostedAt:         parseTimeMs(j.PublishedAt),
			})
		}
		return out, nil
	}
}

// ───────────────────────── 工具 ─────────────────────────

// httpGet 带超时的 GET，返回响应体。
func httpGet(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	c := &http.Client{Timeout: 15 * time.Second}
	if client != http.DefaultClient {
		c = client
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s -> %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// stripHTML 粗略去除 HTML 标签（公开 posting API 的 content 常为富文本）。
func stripHTML(s string) string {
	if !strings.Contains(s, "<") {
		return strings.TrimSpace(s)
	}
	var b strings.Builder
	in := false
	for _, r := range s {
		if r == '<' {
			in = true
			continue
		}
		if r == '>' {
			in = false
			continue
		}
		if !in {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// cleanHTML 处理「先实体转义、再带标签」的富文本（Greenhouse 的 content 就是这种形状）。
func cleanHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	s = stripHTML(html.UnescapeString(s))
	return strings.TrimSpace(strings.ReplaceAll(s, "\u00a0", " "))
}

// parseTimeMs 把 RFC3339 时间（Ashby/Greenhouse 的 publishedAt/first_published）转成毫秒；解析失败返回 0。
func parseTimeMs(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// looksRemote 只做「地点名里带 Remote」的粗判（各站点没有统一的远程字段）。
func looksRemote(loc string) bool {
	return strings.Contains(strings.ToLower(loc), "remote")
}

// annualize 把小时/月薪换算成年薪，便于与候选人 MinSalary 比较（未知周期按年薪处理）。
func annualize(v int, interval string) int {
	if v <= 0 {
		return 0
	}
	up := strings.ToUpper(interval)
	switch {
	case strings.Contains(up, "HOUR"):
		return v * 2080 // 40h × 52w
	case strings.Contains(up, "MONTH"):
		return v * 12
	}
	return v
}

// moneyValue 兼容公开 API 的两种薪资形状：Lever v0 是 JSON 数字，历史/第三方看板可能给 "$120,000" 文本。
//
// 取值域：正常金额、0（没披露：null / 空串 / 缺失）、moneyUnreadable（-1，那一格确实写了内容但我们
// 一个数都没读出来，如 "Competitive"／"$120K–$150K USD"）。为什么要把第三种单独留下来：下游把
// 「两个数都是 0」读成「站点没披露薪资 ⇒ 不扣分、可以自动投」，而薪资写了读不出来时用户的
// min_salary 闸门根本没被核对过——把两种情形混成一个 0，就是替他做了他没做的决定。
type moneyValue int

// moneyUnreadable 是 moneyValue 的「有内容但读不出来」哨兵（真实薪资不会是负数）。
const moneyUnreadable = moneyValue(-1)

func (m *moneyValue) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" || s == `""` || s == "" {
		*m = 0 // 没披露：与「披露了读不出来」分开，空串不算坏数据
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var text string
		if err := json.Unmarshal(b, &text); err != nil {
			return err
		}
		if v := parseMoney(text); v > 0 {
			*m = moneyValue(v)
			return nil
		}
		*m = moneyUnreadable
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	*m = moneyValue(int(f))
	return nil
}

// salaryPair 把一对原始薪资换成年薪区间，第三值单独说「写了但一分没读出来」。
//
// 只有一边读得出来时不算坏读：可核对的那一边照样能挡住低于期望的那条（Decide 用的是上限，
// salaryOK 用的是下限/上限里非零的那一个）。
func salaryPair(min, max moneyValue, interval string) (int, int, bool) {
	smin, smax := annualize(int(min), interval), annualize(int(max), interval)
	// annualize 对 <=0（含 -1 这个哨兵）一律回 0，所以这里只需判「一分没读出 + 原始那格是坏的」。
	unreadable := (min == moneyUnreadable || max == moneyUnreadable) && smin == 0 && smax == 0
	return smin, smax, unreadable
}

// parseMoney 解析 "$120,000" / "100.5k" / "1.2m" 等薪资文本为整型（解析失败返回 0）。
func parseMoney(s string) int {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), ",", ""))
	if s == "" {
		return 0
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "k"):
		mult, s = 1e3, strings.TrimSuffix(s, "k")
	case strings.HasSuffix(s, "m"):
		mult, s = 1e6, strings.TrimSuffix(s, "m")
	}
	start, end := -1, -1
	for i, r := range s {
		if (r >= '0' && r <= '9') || (r == '.' && start >= 0) {
			if start < 0 {
				start = i
			}
			end = i + 1
			continue
		}
		if start >= 0 {
			break
		}
	}
	if start < 0 {
		return 0
	}
	f, err := strconv.ParseFloat(s[start:end], 64)
	if err != nil {
		return 0
	}
	return int(f * mult)
}
