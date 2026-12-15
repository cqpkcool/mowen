package web

// 批次 9：招聘源录入区那枚「常用招聘网站」下拉的围栏。
//
// 命题（用户口径逐字）：「能下拉选择国内最常用的招聘网站地址」。这一族会安静坏掉的四个位置：
//   - 前端手抄一份站点清单：后端加一家，下拉里就是没有这一家，且不报错。这条与
//     「版式清单只问后端」（TestResumeThemeHasNoSecondHandwrittenList）同一条判据形状；
//   - 下拉只画在自己身上、不写进 node.config：选了 BOSS直聘，存到画布上仍是空域名，
//     右击「生成工作流」拿不到靶子（那两格的 input 监听不会因为程序改值而触发，必须自己写一遍）；
//   - 盘上存的域名不在清单里时，下拉却选中了某一家：屏上挂着「BOSS直聘」，格子里填的是别家；
//   - 清单读不出来时画成空列表或「（自己填）」：那是把一次坏读说成「没有常用网站」（口径②）。
//
// 变异验证：见仓库外台账 scratch/sitepresetmut/run_all.py（每条逐个改回坏形状，每格必须红）。

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

const (
	sitePresetRoute = "/api/ai/workflows/site-presets"
	sitePresetShard = "static/split/app.js/16j-workflow-siteflow.js"
	// 那条注册的次序判据读的是 handler 源码本身（字面段必须排在 /:id 通配之前）。
	sitePresetRegGo = "handler/workflow_handler.go"
)

// TestSitePresetDropdownReadsBackendList 那枚下拉的选项整份来自后端那一条出口，且挂在招聘源那格上。
func TestSitePresetDropdownReadsBackendList(t *testing.T) {
	js := readSplitShard(t, sitePresetShard)
	fn := jsFnRange(t, js, "wfSitePresetOpen")
	if !strings.Contains(fn, "api('GET', '"+sitePresetRoute+"')") {
		t.Error("下拉没有现读 " + sitePresetRoute + "：选项就是手抄的第二份清单")
	}
	// 每开一次窗都要重绑一次（窗体是每次重建的），所以这句必须住在 wfNodePopExtraBind 里。
	bind := jsFnRange(t, js, "wfNodePopExtraBind")
	if !strings.Contains(bind, "wfSitePresetOpen(node)") {
		t.Error("wfNodePopExtraBind 没调 wfSitePresetOpen：窗体重建后这枚下拉永远停在「正在读…」")
	}
	// 现读之前要先问这一格在不在：不在就直接返回，否则每开一次窗就在同一枚下拉上叠一遍监听，
	// 选一次会把 N 家的值连着写 N 遍（N-6 那一族「绑了两遍」的同因）。
	if !strings.Contains(fn, "document.querySelector('#wfNodeSitePreset')) return;") {
		t.Error("wfSitePresetOpen 没有「这格不在就返回」的守卫：监听会按开窗次数叠加")
	}
	// 落点两枚：选项容器 + 那句说明（读失败时那句是唯一的出口，没有落点就等于静默）。
	for _, id := range []string{"wfNodeSitePreset", "wfNodeSitePresetNote"} {
		if !strings.Contains(js, `id="`+id+`"`) {
			t.Errorf("招聘源那格没有 #%s 的落点：这一半功能画不出来", id)
		}
	}
	// 控件必须住在 wf_source 那一段正文里（挂在简历那一段上，招聘源窗里就没有它）。
	start := strings.Index(js, "node.type === 'wf_source'")
	end := strings.Index(js[start:], "wfBoardsFormHtml()")
	if start < 0 || end < 0 {
		t.Fatalf("wf_source 那段没定位到（起点=%d 段内偏移=%d）：这一片的形状改了，判据要跟着改", start, end)
	}
	if !strings.Contains(js[start:start+end], "wfNodeSitePreset") {
		t.Error("wf_source 那段的正文里没有这枚下拉")
	}
}

// TestSitePresetChoiceWritesBothCells 选中一家要同时写「站点域名」「入口网址」两格与 node.config。
//
// 只写 input.value 而不写 node.config 的话，保存画布时取的是 config（16f 那份 graph 序列化），
// 界面看起来填好了、库里还是空的——那是「选了等于没选」。
func TestSitePresetChoiceWritesBothCells(t *testing.T) {
	fn := jsFnRange(t, readSplitShard(t, sitePresetShard), "wfSitePresetOpen")
	for _, want := range []string{
		"addEventListener('change'",
		"node.config.site = picked.domain",
		"node.config.url = picked.homeUrl",
		"site.value = picked.domain",
		"url.value = picked.homeUrl",
		// 认那一家必须按域名认：拿 name 比 row.value（存的是域名）永远比不中，
		// 于是「选了等于没选」——两格照旧空的，而屏上看不出为什么。
		"if (s.domain === v) picked = s;",
	} {
		if !strings.Contains(fn, want) {
			t.Errorf("选中一家之后缺这一手 %q：那一格或那一份 config 没被写，等于选了没选", want)
		}
	}
}

// TestSitePresetUnknownDomainDoesNotPickAName 存的域名不在清单里时，下拉不许替它挑一家。
func TestSitePresetUnknownDomainDoesNotPickAName(t *testing.T) {
	fn := jsFnRange(t, readSplitShard(t, sitePresetShard), "wfSitePresetOpen")
	if !regexp.MustCompile(`row\.value\s*=\s*hit \? want : ''`).MatchString(fn) {
		t.Error("命中不了清单时没有退回「（自己填）」：挂着某家的名字、格子里填着别家，是一次谎")
	}
	// hit 只能按域名认（config.site 存的就是域名）：拿名字比会把「没命中」和「命中」一起算错。
	if !strings.Contains(fn, "if (s.domain === want) hit = s;") {
		t.Error("清单里认这一家不是按域名认的：盘上存的域名与下拉显示的名字从此各说各的")
	}
	if !strings.Contains(fn, "不在常用清单里") {
		t.Error("「存的域名不在清单里」这一态没有说出来的地方：用户会以为清单坏了")
	}
	// 手改域名之后下拉要跟着退回「（自己填）」，否则它显示的是刚才那一家，而值已经变了。
	if !strings.Contains(fn, "siteInput.addEventListener('input'") {
		t.Error("手改「站点域名」没有把下拉退回「（自己填）」：下拉与那两格从此各说各的")
	}
}

// TestSitePresetReadFailureIsNamed 清单读不出来必须点名，不许画成「没有常用网站」（口径②）。
func TestSitePresetReadFailureIsNamed(t *testing.T) {
	fn := jsFnRange(t, readSplitShard(t, sitePresetShard), "wfSitePresetOpen")
	i := strings.Index(fn, ".catch(")
	if i < 0 {
		t.Fatal("这条现读没有 catch：一次失败会把整段错误处理吞掉（N-6 同因）")
	}
	tail := fn[i:]
	for _, want := range []string{"站点清单读不出来", "e.message", "这不是「没有常用网站」"} {
		if !strings.Contains(tail, want) {
			t.Errorf("读失败那一句缺 %q：坏读必须说得出病因，也不能被读成「清单是空的」", want)
		}
	}
}

// TestSitePresetHasNoSecondHandwrittenList 前端不许出现第二份站点清单（本批的主判据）。
//
// 取值域现读后端那份清单，所以加一家以后这条围栏自动跟着长：多出来的那一家一旦在 JS 里出现，
// 就说明有人又手抄了一行。唯一允许出现的域名字面量是那格输入框的占位符（一枚同尺的示例），
// 站名一枚都不许出现。
func TestSitePresetHasNoSecondHandwrittenList(t *testing.T) {
	js := readStatic(t, "app.js")
	if len(applypilot.SitePresets) == 0 {
		t.Fatal("后端那份清单是空的：这条判据没有靶子")
	}
	for _, p := range applypilot.SitePresets {
		if n := strings.Count(js, p.Name); n > 0 {
			t.Errorf("前端里出现了站名「%s」%d 次：那就是第二份清单的一行（加一家只该改 applypilot）", p.Name, n)
		}
		if p.Domain == "zhipin.com" {
			// 占位符那一句说的是「这一格填什么形状」，不是清单的一行；只许那一次。
			if n := strings.Count(js, p.Domain); n > 1 {
				t.Errorf("zhipin.com 在前端出现 %d 次（只许占位符那一次）：其余每一次都是手抄清单的一行", n)
			}
			continue
		}
		if n := strings.Count(js, p.Domain); n > 0 {
			t.Errorf("前端里出现了清单域名 %q 的字面量 %d 次：%s 那份清单被手抄进了 JS，后端加一家这里就是静默的少一行",
				p.Domain, n, sitePresetRoute)
		}
	}
}

// TestSitePresetRouteRegisteredBeforeWildcard 字面段必须排在 /api/ai/workflows/:id 之前注册。
func TestSitePresetRouteRegisteredBeforeWildcard(t *testing.T) {
	src := readSplitShard(t, sitePresetRegGo)
	literal := strings.Index(src, `r.Get("`+sitePresetRoute+`"`)
	wildcard := strings.Index(src, `r.Get("/api/ai/workflows/:id"`)
	if literal < 0 || wildcard < 0 {
		t.Fatalf("两条注册点缺一条：预设=%d 通配=%d", literal, wildcard)
	}
	if literal > wildcard {
		t.Error("site-presets 注册在 /:id 之后：同段数会被通配吃掉，下拉只会说「清单读不出来」")
	}
}

// TestSitePresetSelectStyleBeatsGlobalModalRule 窗里下拉的计算样式必须压过 .modal-body select。
//
// 特异性 0,1,1 的全局规则给裸 select 钉了 padding:7px 9px + font:inherit，
// 单类（0,1,0）压不过它，32px 高的下拉里文字会被挤成中间一条带。
// 批次 11 之后这同一条坑有了第二枚：「新建／基本信息」窗里那枚员工下拉也住在 .modal-body 之内
// （wfDialog 的正文壳就是 .modal-body wf-boot-body），它的解法不是提特异性而是改用 id 选择器（1,0,0）——
// 顶行 #modalWorkflow .wf-bind-sel 那一族已经整删，两处现在共用这一条尺子。
func TestSitePresetSelectStyleBeatsGlobalModalRule(t *testing.T) {
	css := readStatic(t, "style.css")
	for _, rule := range []struct{ selector, height string }{
		{".wf-boot-body .wf-boot-sel", "height: 32px"},
		{"#wfDlgWorker", "height: 36px"},
	} {
		block := cssBlock(t, css, rule.selector)
		for _, want := range []string{"padding: 0 8px", "font-size", rule.height} {
			if !strings.Contains(block, want) {
				t.Errorf("%s 那条规则缺 %q：压不过 .modal-body select 的下拉会把文字裁成一条带", rule.selector, want)
			}
		}
	}
}
