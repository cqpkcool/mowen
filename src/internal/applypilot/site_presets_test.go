package applypilot

// 批次 9：国内常用招聘网站预设清单（SitePresets）的形状判据。
//
// 这一份清单是招聘源那枚下拉的唯一出处（GET /api/ai/workflows/site-presets 交的就是它）。
// 它坏得安静的三种方式，各钉一条：
//   - 域名那格写成 www. 开头或带协议：节点存进库里的 Site 与占位符口径不一，指向核对
//     比的是字符串，多一层 www. 会让「同一家站」判成两行；
//   - 首页网址那一格填成某个职位页/搜索页：清单替用户编了一个会过期的 URL，
//     过期后没人看得出来，「生成工作流」的靶子也就错了；
//   - 整份清单被删到只剩两三家：界面上少一家不报错（下拉里就是没有），所以按用户
//     2026-11-06 裁定的那六家点名要求齐。

import (
	"net/url"
	"strings"
	"testing"
)

// sitePresetRuledNames 用户裁定的那六家（范围=「六家主流」）。少于这个数就是清单被删短了。
var sitePresetRuledNames = []string{"BOSS直聘", "智联招聘", "前程无忧", "猎聘", "拉勾", "脉脉"}

func TestSitePresets_RuledSixAreAllPresent(t *testing.T) {
	got := map[string]bool{}
	for _, p := range SitePresets {
		got[p.Name] = true
	}
	for _, want := range sitePresetRuledNames {
		if !got[want] {
			t.Errorf("清单里没有「%s」：这一家在界面上不会报错，只会从下拉里静默消失", want)
		}
	}
}

// TestSitePresets_DomainsAreBareRegistrableDomains 「站点域名」那一格的取值域：
// 纯域名，不带协议、不带 www.、不带路径与斜杠。
func TestSitePresets_DomainsAreBareRegistrableDomains(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range SitePresets {
		if p.Domain == "" || p.Name == "" || p.HomeURL == "" {
			t.Fatalf("有一行是缺格的（界面上那一行会画成「 · 」或空白）：%+v", p)
		}
		if seen[p.Domain] {
			t.Errorf("域名 %q 出现了两次：下拉里两行值相同，选中哪一行都只写得出同一个值", p.Domain)
		}
		seen[p.Domain] = true
		for _, bad := range []string{"://", "/", "www.", "m."} {
			if strings.Contains(p.Domain, bad) {
				t.Errorf("%s 的域名 %q 带上了 %q：那一格要与占位符 zhipin.com 同尺，多一层会让指向核对把同一家站判成两行",
					p.Name, p.Domain, bad)
			}
		}
		if !strings.Contains(p.Domain, ".") {
			t.Errorf("%s 的域名 %q 不像一枚域名", p.Name, p.Domain)
		}
	}
}

// TestSitePresets_HomeURLsAreSiteRootsNotJobPages 「入口网址」那一格只许填站点首页：
// https 协议 + 主机名落在该家的域名里 + 路径是根（清单不替用户编职位页/搜索页参数）。
func TestSitePresets_HomeURLsAreSiteRootsNotJobPages(t *testing.T) {
	for _, p := range SitePresets {
		u, err := url.Parse(p.HomeURL)
		if err != nil {
			t.Fatalf("%s 的首页网址解析不出来：%v", p.Name, err)
		}
		if u.Scheme != "https" {
			t.Errorf("%s 的首页网址协议是 %q，要 https", p.Name, u.Scheme)
		}
		if u.Host != p.Domain && !strings.HasSuffix(u.Host, "."+p.Domain) {
			t.Errorf("%s 的首页主机 %q 不在自己的域名 %q 里：这一格选了以后写的是别家的站",
				p.Name, u.Host, p.Domain)
		}
		if u.Path != "/" && u.Path != "" {
			t.Errorf("%s 的首页网址路径是 %q，不是站点首页：清单不许替用户编一个会过期的职位页/搜索页",
				p.Name, u.Path)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			t.Errorf("%s 的首页网址带了查询串或锚点（%q）：那种参数会过期，过期后看不出来", p.Name, p.HomeURL)
		}
	}
}
