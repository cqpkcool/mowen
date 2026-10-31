package applypilot

import (
	"context"
	"strings"
	"sync"
)

// SiteAdapter 招聘站点 / ATS 的插件化适配器接口。
//
// 对齐三项目的适配器范式：
//   · career-ops 的 provider 鸭子类型 {id, fetch, detect?} 注册表（providers/_registry.mjs）
//   · AutoApply 的 BaseScraper（fetch_jobs）/ BaseATSAdapter（fill_form / upload_files）
//   · ApplyPilot 的 ats_common.run_ats_crawl(label, site, strategy, scrape_one) 共享驱动
//
// 设计取舍：不在接口里规定「抽象基类 + 子类」——而是用函数字段注入抓取/投递实现（与
// ApplyPilot 的 ScrapeOneFn 契约同源），既支持结构化子类，也能在测试里直接塞桩。
type SiteAdapter interface {
	// Type 适配器标识（greenhouse / lever / ashby / workday / board ...）。
	Type() string
	// FetchJobs 按查询拉取职位（真实实现走站点公开 API / 页面解析；桩用于测试）。
	FetchJobs(ctx context.Context, q Query) ([]JobPosting, error)
	// Apply 在该站点投递（真实实现驱动 BrowserEngine；桩用于测试）。
	Apply(ctx context.Context, job JobPosting, app Application, resumePath string) error
}

// Query 抓取查询（对齐 career-ops 的 portals.yml 条目 / AutoApply 的 search_profiles.yaml）。
type Query struct {
	Keywords  string `json:"keywords"`
	Location  string `json:"location"`
	Remote    bool   `json:"remote"`
	MinSalary int    `json:"min_salary"` // 最低年薪；>0 时策略据此跳过薪资不足的 JD（未知薪资=0 不触发，避免过度过滤）
	Limit     int    `json:"limit"`
}

// FetchFunc / SubmitFunc 抓取与投递的可注入实现（生产按站点配置 HTTP，测试塞桩）。
type FetchFunc func(ctx context.Context, q Query) ([]JobPosting, error)
type SubmitFunc func(ctx context.Context, job JobPosting, app Application, resumePath string) error

// adapter 以函数字段承载实现的适配器（组合 > 继承）。
type adapter struct {
	t      string
	fetch  FetchFunc
	submit SubmitFunc
}

func (a *adapter) Type() string                          { return a.t }
func (a *adapter) FetchJobs(ctx context.Context, q Query) ([]JobPosting, error) {
	if a.fetch == nil {
		return nil, nil
	}
	return a.fetch(ctx, q)
}
func (a *adapter) Apply(ctx context.Context, job JobPosting, app Application, resumePath string) error {
	if a.submit == nil {
		return nil
	}
	return a.submit(ctx, job, app, resumePath)
}

// Registry 适配器注册表（进程级单例，对齐 career-ops 的 loadProviders 字母序确定注册 + 首命中即止）。
type Registry struct {
	mu       sync.RWMutex
	adapters map[string]SiteAdapter
	order    []string
}

// NewAdapter 以抓取/投递实现构造一个站点适配器（生产按站点配置 HTTP 抓取与投递；测试塞桩）。
//
// 与 NewRegistry 内置的空适配器不同，这里允许注入真实的 FetchJobs / Apply 实现，是「调用方注入」
// 设计（设计文档 §4.2）的对外扩展点——配置真实招聘站点时只需在此提供 fetch/submit 闭包。
func NewAdapter(t string, fetch FetchFunc, submit SubmitFunc) SiteAdapter {
	return &adapter{t: t, fetch: fetch, submit: submit}
}

// NewRegistry 构造并注册内置适配器。
func NewRegistry() *Registry {
	r := &Registry{adapters: map[string]SiteAdapter{}}
	// 内置：通用聚合板 + 四家主流 ATS（共享同一接口，抓取/投递实现由调用方注入）。
	for _, t := range []string{"board", "greenhouse", "lever", "ashby", "workday"} {
		r.Register(&adapter{t: t})
	}
	return r
}

// Register 注册 / 覆盖一个适配器。
func (r *Registry) Register(a SiteAdapter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.adapters[a.Type()]; !ok {
		r.order = append(r.order, a.Type())
	}
	r.adapters[a.Type()] = a
}

// Get 按类型取适配器。
func (r *Registry) Get(t string) (SiteAdapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[t]
	return a, ok
}

// List 已注册类型（按注册顺序）。
func (r *Registry) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// Detect 按 JD 链接推断适配器类型（对齐 career-ops 的 resolveProvider 首命中即止）。
func (r *Registry) Detect(url string) string {
	u := strings.ToLower(url)
	cases := []struct {
		host string
		t    string
	}{
		{"greenhouse.io", "greenhouse"},
		{"lever.co", "lever"},
		{"ashbyhq.com", "ashby"},
		{"workday", "workday"},
	}
	for _, c := range cases {
		if strings.Contains(u, c.host) {
			return c.t
		}
	}
	return "board"
}

// WithFetch 返回带抓取实现的适配器副本（链式配置，不破坏注册表的共享实例）。
func (a *adapter) WithFetch(f FetchFunc) *adapter {
	c := *a
	c.fetch = f
	return &c
}

// WithSubmit 返回带投递实现的适配器副本。
func (a *adapter) WithSubmit(f SubmitFunc) *adapter {
	c := *a
	c.submit = f
	return &c
}

// AutoApplying 一次性在多个适配器上抓取并去重合并（对齐 career-ops scan-ats-full 的多源并发）。
func (r *Registry) AutoApplying(ctx context.Context, types []string, q Query) ([]JobPosting, error) {
	if len(types) == 0 {
		types = r.List()
	}
	var out []JobPosting
	seen := map[string]bool{}
	for _, t := range types {
		a, ok := r.Get(t)
		if !ok {
			continue
		}
		js, err := a.FetchJobs(ctx, q)
		if err != nil {
			continue
		}
		for _, j := range js {
			if seen[j.ID] {
				continue
			}
			seen[j.ID] = true
			out = append(out, j)
		}
	}
	return out, nil
}
