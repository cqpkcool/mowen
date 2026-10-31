package applypilot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// 本文件落地设计文档 §4 的「招聘站点插件化适配器」——真实零 token 抓取：
// 对齐 career-ops _registry.mjs 的「零 token 扫描公共 posting API」思路，直接解析
// Greenhouse / Lever / Ashby 的公开 JSON 接口（无需鉴权、不消耗 LLM），与 LLM 解耦。
//
// 安全基线：本文件只负责「发现」——FetchJobs 只读不写；Apply（投递）一律由调用方经
// BrowserEngine 驱动，且受 strategy 的「绝不代投」闸门约束（见 strategy.go）。不存在 headless 裸提交。

// BoardSpec 一个招聘看板的接入配置（对应 boards.json 中的一条）。
type BoardSpec struct {
	Type    string `json:"type"`    // greenhouse / lever / ashby
	Token   string `json:"token"`   // greenhouse 的 board token / lever·ashby 的 company 标识
	BaseURL string `json:"base_url"` // 可选：覆盖默认 API 基址（自托管 / 代理场景）
	Limit   int    `json:"limit"`    // 单看板抓取上限（0 = 默认 50）
}

// LoadBoards 从 <rootDir>/applypilot/boards.json 读取看板接入清单；文件缺失或解析失败返回空清单（安全：不联网）。
func LoadBoards(path string) ([]BoardSpec, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil // 缺失不视为错误：无配置则无外部发现
	}
	var specs []BoardSpec
	if err := json.Unmarshal(b, &specs); err != nil {
		return nil, fmt.Errorf("解析 boards.json 失败: %w", err)
	}
	out := make([]BoardSpec, 0, len(specs))
	for _, s := range specs {
		s.Type = strings.ToLower(strings.TrimSpace(s.Type))
		if s.Type == "" || s.Token == "" {
			continue
		}
		if s.Limit <= 0 {
			s.Limit = 50
		}
		out = append(out, s)
	}
	return out, nil
}

// BuildRegistry 按看板清单构建带真实抓取实现的注册表；清单为空时返回仅含空适配器的注册表（安全默认）。
func BuildRegistry(specs []BoardSpec, client *http.Client) *Registry {
	if client == nil {
		client = http.DefaultClient
	}
	r := NewRegistry()
	for _, s := range specs {
		switch s.Type {
		case "greenhouse":
			r.Register(NewAdapter("greenhouse", GreenhouseFetch(s.Token, s.BaseURL, s.Limit, client), nil))
		case "lever":
			r.Register(NewAdapter("lever", LeverFetch(s.Token, s.BaseURL, s.Limit, client), nil))
		case "ashby":
			r.Register(NewAdapter("ashby", AshbyFetch(s.Token, s.BaseURL, s.Limit, client), nil))
		}
	}
	return r
}

// ───────────────────────── Greenhouse ─────────────────────────

// GreenhouseFetch 返回抓取某 Greenhouse 公开看板的 FetchFunc。
// 接口：GET https://boards-api.greenhouse.io/v1/boards/{token}/jobs?content=true
func GreenhouseFetch(token, baseURL string, limit int, client *http.Client) FetchFunc {
	if baseURL == "" {
		baseURL = "https://boards-api.greenhouse.io/v1/boards/" + token + "/jobs?content=true"
	} else {
		baseURL = strings.TrimRight(baseURL, "/") + "/jobs?content=true"
	}
	return func(ctx context.Context, q Query) ([]JobPosting, error) {
		url := baseURL
		if q.Location != "" {
			url += "&location=" + urlEncode(q.Location)
		}
		body, err := httpGet(ctx, client, url)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Jobs []struct {
				ID            string `json:"id"`
				Title         string `json:"title"`
				Company       struct{ Name string `json:"name"` } `json:"company"`
				Location      struct{ Name string `json:"name"` } `json:"location"`
				AbsoluteURL   string `json:"absolute_url"`
				ApplicationURL string `json:"application_url"`
				Content       string `json:"content"`
				SalaryRanges  []struct {
					MinAmount int `json:"min_amount"`
					MaxAmount int `json:"max_amount"`
				} `json:"salary_ranges"`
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
			apply := j.ApplicationURL
			if apply == "" {
				apply = j.AbsoluteURL + "/apply"
			}
			var smin, smax int
			if len(j.SalaryRanges) > 0 {
				smin, smax = j.SalaryRanges[0].MinAmount, j.SalaryRanges[0].MaxAmount
			}
			out = append(out, JobPosting{
				ID:          "gh:" + j.ID,
				Source:      "greenhouse",
				Company:     j.Company.Name,
				Title:       j.Title,
				Location:    j.Location.Name,
				URL:         j.AbsoluteURL,
				Description: stripHTML(j.Content),
				SalaryMin:   smin,
				SalaryMax:   smax,
				ApplyURL:    apply,
			})
		}
		return out, nil
	}
}

// ───────────────────────── Lever ─────────────────────────

// LeverFetch 返回抓取某 Lever 公开职位的 FetchFunc。
// 接口：GET https://api.lever.co/v1/postings/{company}?mode=json
func LeverFetch(company, baseURL string, limit int, client *http.Client) FetchFunc {
	if baseURL == "" {
		baseURL = "https://api.lever.co/v1/postings/" + company + "?mode=json"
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
			Categories       struct {
				Team     string `json:"team"`
				Location string `json:"location"`
				Commit   string `json:"commitment"`
			} `json:"categories"`
			SalaryRange struct {
				Min string `json:"min"`
				Max string `json:"max"`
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
			if apply == "" {
				apply = j.HostedURL + "/apply"
			}
			out = append(out, JobPosting{
				ID:          "lv:" + j.ID,
				Source:      "lever",
				Company:     company,
				Title:       j.Text,
				Location:    j.Categories.Location,
				URL:         j.HostedURL,
				Description: stripHTML(j.DescriptionPlain),
				SalaryMin:   parseMoney(j.SalaryRange.Min),
				SalaryMax:   parseMoney(j.SalaryRange.Max),
				ApplyURL:    apply,
			})
		}
		return out, nil
	}
}

// ───────────────────────── Ashby ─────────────────────────

// AshbyFetch 返回抓取某 Ashby 公开职位的 FetchFunc。
// 接口：GET https://api.ashbyhq.com/postings-api.jobs?organizationId={company}
func AshbyFetch(company, baseURL string, limit int, client *http.Client) FetchFunc {
	if baseURL == "" {
		baseURL = "https://api.ashbyhq.com/postings-api.jobs?organizationId=" + company
	} else {
		baseURL = strings.TrimRight(baseURL, "/") + "?organizationId=" + company
	}
	return func(ctx context.Context, q Query) ([]JobPosting, error) {
		body, err := httpGet(ctx, client, baseURL)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Jobs []struct {
				ID             string `json:"id"`
				Title          string `json:"title"`
				CompanyName    string `json:"companyName"`
				LocationName   string `json:"locationName"`
				JobURL         string `json:"jobUrl"`
				ApplyURL       string `json:"applyUrl"`
				DescriptionPlain string `json:"descriptionPlain"`
				IsRemote       bool   `json:"isRemote"`
				EmploymentType string `json:"employmentType"`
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
			apply := j.ApplyURL
			if apply == "" {
				apply = j.JobURL
			}
			out = append(out, JobPosting{
				ID:          "as:" + j.ID,
				Source:      "ashby",
				Company:     j.CompanyName,
				Title:       j.Title,
				Location:    j.LocationName,
				URL:         j.JobURL,
				Description: stripHTML(j.DescriptionPlain),
				Remote:      j.IsRemote,
				ApplyURL:    apply,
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

// urlEncode 极简路径/查询参数转义（避免引入 net/url 的额外心智负担，仅转空格与 &）。
func urlEncode(s string) string {
	s = strings.ReplaceAll(s, " ", "%20")
	s = strings.ReplaceAll(s, "&", "%26")
	return s
}

// parseMoney 解析 "$120,000" / "120000" 等常见薪资文本为整型（解析失败返回 0）。
func parseMoney(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	s = strings.NewReplacer("$", "", ",", "", "¥", "", " ", "", "k", "000", "K", "000").Replace(s)
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}
