package applypilot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// ErrNoSources 注册表里没有任何「带抓取实现」的适配器：boards.json 缺失/为空时不再假装成功。
var ErrNoSources = errors.New("未配置任何招聘源（<数据根>/applypilot/boards.json 不存在，或清单里一条都没写）")

// ErrBoardsConfig 那份 boards.json **在**、却一条都接不上（JSON 坏掉／权限读不出来／type 全不认识）。
//
// 为什么单独开一个哨兵：这三种形状过去全被压成 ErrNoSources 那一句「未配置任何招聘源」，
// 而用户明明配过——他会去新建一份覆盖掉那个本来还能救的文件（口径②：降级必须点名，
// 且「没配」与「在但读不出来」不许共用一句）。
var ErrBoardsConfig = errors.New("招聘源配置不能用")

// SiteAdapter 招聘站点 / ATS 的插件化适配器接口。
//
// 对齐三项目的适配器范式：
//
//	· career-ops 的 provider 鸭子类型 {id, fetch, detect?} 注册表（providers/_registry.mjs）
//	· AutoApply 的 BaseScraper（fetch_jobs）/ BaseATSAdapter（fill_form / upload_files）
//	· ApplyPilot 的 ats_common.run_ats_crawl(label, site, strategy, scrape_one) 共享驱动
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

// Query 抓取查询：档案里的偏好原样带给每个适配器，由站点侧决定能不能按它筛。
//
// 内置三家看板抓取器（greenhouse / lever / ashby）**一条都不读**——它们的公开接口没有这些条件，
// 条数上限走 boards.json 每看板的 limit，「薪资/地点/关键词不合就跳过」发生在评分与决策阶段
// （读的是 Candidate.Preferences，见 scoring.go 与 strategy.go）。所以这些字段是给自研适配器的
// 提示，不是全局过滤器；没有读者的旋钮一律不留（原先的 limit 就是这么删的）。
type Query struct {
	Keywords  string `json:"keywords"`
	Location  string `json:"location"`
	Remote    bool   `json:"remote"`
	MinSalary int    `json:"min_salary"`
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

func (a *adapter) Type() string { return a.t }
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
//
// 表在 plans.go 的 sourceHosts：投递计划要用同一份 URL→类型判据，两处各写一份迟早会分叉。
func (r *Registry) Detect(url string) string {
	return DetectSource(url)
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
//
// 诚实失败：没有可用的抓取实现（内置空适配器不算）时返回 ErrNoSources；全部源都报错时返回聚合错误，
// 不再像旧实现那样「continue 掉所有错误 → 空列表 + nil」，让上层把「没配源」误报成「本轮没职位」。
//
// 部分失败是双返回值：某一家挂了但它已经返回过职位（分页抓到一半被限流），那些职位照用，
// 错误同时原样带出——只丢错误会让「三家取回 40 条、一家挂了」读成满轮成功，只丢职位则让别的源白跑。
// 上层（RunRound）按「拿到几条」决定继续还是终止，失败原因必须落到日志。
func (r *Registry) AutoApplying(ctx context.Context, types []string, q Query) ([]JobPosting, error) {
	if len(types) == 0 {
		types = r.List()
	}
	var out []JobPosting
	var errs []string
	attempted := 0
	seen := map[string]bool{}
	// add 把一个源的职位并入合并结果（跨源按 ID 去重，先命中的源保留）。
	add := func(js []JobPosting) {
		for _, j := range js {
			if seen[j.ID] {
				continue
			}
			seen[j.ID] = true
			out = append(out, j)
		}
	}
	for _, t := range types {
		a, ok := r.Get(t)
		if !ok || !hasFetch(a) {
			continue
		}
		attempted++
		js, err := a.FetchJobs(ctx, q)
		add(js)
		if err != nil {
			errs = append(errs, t+": "+err.Error())
		}
	}
	if attempted == 0 {
		return nil, ErrNoSources
	}
	if len(errs) > 0 {
		if len(out) == 0 {
			return nil, fmt.Errorf("所有招聘源抓取失败：%s", strings.Join(errs, "; "))
		}
		return out, fmt.Errorf("部分招聘源抓取失败：%s", strings.Join(errs, "; "))
	}
	return out, nil
}

// hasFetch 只有带真实抓取实现的适配器才参与「有没有源」的判定（内置空适配器默认不算）。
func hasFetch(a SiteAdapter) bool {
	if ad, ok := a.(*adapter); ok {
		return ad.fetch != nil
	}
	return true
}

// hasSubmit 该适配器是否自带真实投递实现（注入了 submit 闭包）。
//
// 与 hasFetch 对称：内置空适配器的 Apply 是「返回 nil」——那不叫投出去了，那叫什么都没做。
// 判据不把这种假成功交给 deliver，投递就会静默记成 applied。
func hasSubmit(a SiteAdapter) bool {
	if ad, ok := a.(*adapter); ok {
		return ad.submit != nil
	}
	return true
}
