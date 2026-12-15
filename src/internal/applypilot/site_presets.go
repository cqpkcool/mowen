package applypilot

// 国内常用招聘网站的预设清单（批次 9，用户 2026-11-06 裁定「能下拉选择国内最常用的招聘网站地址」）。
//
// 这里是这份清单的唯一出处：招聘源录入区那枚下拉现读它（GET /api/ai/workflows/site-presets），
// 前端不抄第二份。理由与「版式清单只问后端」同一条（16h wfLoadThemes 的注释）：手抄的第二份
// 会静默漂，加一家只改这里一处，漏改那一半是看不见的。
//
// 只收有把握的根域名与站点首页两样。具体职位页每人每岗都不同，那是用户自己往「入口网址」
// 那一格粘的东西（右击「生成工作流」要的靶子）；清单不替用户编一个搜索页 URL——
// 编出来的查询参数会过期，而过期了没人看得出来。

// SitePreset 一家招聘网站的预设：界面上的名字 + 落进节点两格的值。
type SitePreset struct {
	// Name 界面上念的名字（下拉那一行的文案）。
	Name string
	// Domain 进「站点域名」那一格的根域名，与那格原有的占位符同尺（zhipin.com，不带 www）。
	// 这一格会进生成提示词的「招聘源：」后面，也会和库里那行 SiteFlow.Site 一起参与指向核对。
	Domain string
	// HomeURL 进「入口网址」那一格的站点首页（https:// 开头，不是某个职位页）。
	HomeURL string
}

// SitePresets 国内最常用的六家招聘网站（用户 2026-11-06 裁定的范围：BOSS直聘 / 智联招聘 /
// 前程无忧 / 猎聘 / 拉勾 / 脉脉）。顺序就是下拉里的显示顺序，按国内求职者的常用程度排。
var SitePresets = []SitePreset{
	{Name: "BOSS直聘", Domain: "zhipin.com", HomeURL: "https://www.zhipin.com/"},
	{Name: "智联招聘", Domain: "zhaopin.com", HomeURL: "https://www.zhaopin.com/"},
	{Name: "前程无忧", Domain: "51job.com", HomeURL: "https://www.51job.com/"},
	{Name: "猎聘", Domain: "liepin.com", HomeURL: "https://www.liepin.com/"},
	{Name: "拉勾", Domain: "lagou.com", HomeURL: "https://www.lagou.com/"},
	{Name: "脉脉", Domain: "maimai.cn", HomeURL: "https://maimai.cn/"},
}
