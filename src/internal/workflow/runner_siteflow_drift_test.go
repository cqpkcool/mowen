package workflow

// 第 22 轮 N-9：招聘源那一格改了「指向」之后，库里那份 ready 的序列就不许再回放。
//
// 为什么单独一族用例（runner_siteflow_test.go 那 18 条钉的是另外四种坏法）：
// 状态机读到 ready 就放行，而 ready 的含义是「那一次在那个站上真跑通过」，不是「节点现在指的是那个站」。
// 序列里每一步的参数（navigate 的 url、搜索框里敲的词）都是生成那一趟的原文，ReplayFlow 一字不改地重放
// ⇒ 不改这一处，用户把站改成 lagou.com 之后，程序仍在 zhipin.com 上把旧表单交一次出去，
// 摘要写「交出去 1」、角标画「已验证」。这是口径②里最坏的一种假成功。
//
// 用例钉的五件事，缺一就有一种坏法漏网：
//   - 真的拒跑（stubStepRunner 一步都不许被调到——这比看文案硬，文案能编，工具序列编不了）；
//   - 病因同时点名旧值与新值（只说「改过」用户不知道该重新生成哪一格）；
//   - 归一化只做在「同一个站」那一档（大小写/末尾斜杠），关键词与城市按原文比；
//   - 一枚改了不许连带废掉同一条画布上另一枚还能回放的招聘源；
//   - 拒跑那几枚不推进 run_count（否则角标上的「已验证 N 次」会自己长大）。

import (
	"context"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// srcNode 一枚招聘源节点，四格指向按参数给（没给的几格留空，与用户只填了网址那种形状一致）。
func srcNode(id, site, url, keywords, city string) GraphNode {
	return GraphNode{ID: id, Type: NodeSource, Name: "招聘源", Config: map[string]any{
		"site": site, "url": url, "keywords": keywords, "city": city}}
}

// resumeNode 出厂那枚简历节点（分派只看 wf_source，简历节点在这里只是把画布摆成真的形状）。
func resumeNode() GraphNode {
	return GraphNode{ID: "n_resume", Type: NodeResume, Name: "简历", Config: map[string]any{"candidateId": "c1"}}
}

// pinnedFlow 库里那一行：钉住 site/url/keywords/city 的 ready 序列。
func pinnedFlow(nodeID, site, url, keywords, city string) *applypilot.SiteFlow {
	f := siteFlowReadyFlow(nodeID, 3)
	f.Site, f.URL, f.Keywords, f.City = site, url, keywords, city
	return f
}

// TestSiteFlow_DriftedTargetIsNeverReplayed 指向改了、库里照旧 ready：一步都不许回放，摘要两头都点名。
func TestSiteFlow_DriftedTargetIsNeverReplayed(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
		"n_src": pinnedFlow("n_src", "zhipin.com", "https://www.zhipin.com/job", "Go", "上海")}}
	sr := &stubStepRunner{out: "投递成功"}
	r := newSiteFlowRunner(store, "", sr, nil)

	wf := twoNodeCanvas(resumeNode(),
		srcNode("n_src", "lagou.com", "https://www.zhipin.com/job", "Go", "上海"))
	status, summary := r.RunWorkflow(context.Background(), wf, "auto")

	if len(sr.tools) != 0 {
		t.Fatalf("改了站点却仍然驱动浏览器回放：%v（等于在用户没选的那个站上真的交了申请）", sr.tools)
	}
	if status != RunSkipped {
		t.Errorf("指向已改是待操作、不是这一轮跑坏了，应判 skipped，实得 %q", status)
	}
	for _, needle := range []string{"指向已改", "zhipin.com", "lagou.com", "网站"} {
		if !strings.Contains(summary, needle) {
			t.Errorf("摘要少了「%s」那一句：%q", needle, summary)
		}
	}
	if !strings.Contains(summary, "交出去 0") || !strings.Contains(summary, "指向已改待重新生成 1") {
		t.Errorf("抬头没把这一档单独计出来：%q", summary)
	}

	// 那对取值的顺序要钉死：左旧右新是用户唯一能照着改回去的方向（反过来他把节点改回旧值还以为修好了）。
	if !strings.Contains(summary, "网站「zhipin.com」→「lagou.com」") {
		t.Errorf("病因里那对取值必须左旧右新：%q", summary)
	}
	if store.saves != 0 {
		t.Errorf("一步都没回放就不许记账，SaveSiteFlow 被调了 %d 次（角标那句「已验证 N 次」会自己长大）", store.saves)
	}
}

// TestSiteFlow_CaseAndTrailingSlashAreNotAChange 同一个站的两种写法不许判成「改过」：
// 误判会把还能用的序列白作废，用户得重新生成一遍（真的驱动一次浏览器）。
func TestSiteFlow_CaseAndTrailingSlashAreNotAChange(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
		"n_src": pinnedFlow("n_src", "zhipin.com", "https://www.zhipin.com/job", "Go", "上海")}}
	sr := &stubStepRunner{out: "投递成功"}
	r := newSiteFlowRunner(store, "", sr, nil)

	wf := twoNodeCanvas(resumeNode(),
		srcNode("n_src", "ZHIPIN.COM/", "https://www.zhipin.com/job/", "Go", "上海"))
	status, summary := r.RunWorkflow(context.Background(), wf, "auto")

	if status != RunOK {
		t.Fatalf("同一个站换了写法不该作废序列，实得 %q / %q", status, summary)
	}
	if got := strings.Join(sr.tools, ","); got != "browser_navigate,browser_upload,browser_click" {
		t.Errorf("整份序列该一步不落地重放，实得 %q", got)
	}
}

// TestSiteFlow_KeywordAndCityAreComparedVerbatim 关键词/城市不是「同一个东西的两种写法」：
// 「Go」与「go」、「上海」与「上海市」是两个搜索意图，序列里那一步敲的是原文，所以这两档不许归一化。
func TestSiteFlow_KeywordAndCityAreComparedVerbatim(t *testing.T) {
	cases := []struct {
		name              string
		node              GraphNode
		pinnedKeywords    string
		pinnedCity        string
		wantNeedleInCause string
	}{
		{"关键词大小写", srcNode("n_src", "zhipin.com", "https://www.zhipin.com/job", "go", "上海"),
			"Go", "上海", "搜索关键词"},
		{"城市写法", srcNode("n_src", "zhipin.com", "https://www.zhipin.com/job", "Go", "上海市"),
			"Go", "上海", "城市"},
	}
	for _, c := range cases {
		store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
			"n_src": pinnedFlow("n_src", "zhipin.com", "https://www.zhipin.com/job", c.pinnedKeywords, c.pinnedCity)}}
		sr := &stubStepRunner{}
		r := newSiteFlowRunner(store, "", sr, nil)
		status, summary := r.RunWorkflow(context.Background(), twoNodeCanvas(resumeNode(), c.node), "auto")
		if status != RunSkipped || len(sr.tools) != 0 {
			t.Errorf("%s：这两格改了必须拒跑，实得 status=%q tools=%v", c.name, status, sr.tools)
		}
		if !strings.Contains(summary, c.wantNeedleInCause) {
			t.Errorf("%s：病因没点名是哪一格：%q", c.name, summary)
		}
	}
}

// TestSiteFlow_OneDriftedSourceDoesNotVoidTheGoodOne 同一条画布两枚招聘源，一枚改了指向：
// 还能对上的那枚照旧回放（与「库里某一行读不出来也不作废整表」同一口径），计数各归各。
func TestSiteFlow_OneDriftedSourceDoesNotVoidTheGoodOne(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
		"n_src":  pinnedFlow("n_src", "zhipin.com", "https://www.zhipin.com/job", "Go", "上海"),
		"n_src2": pinnedFlow("n_src2", "lagou.com", "https://www.lagou.com/job", "Go", "上海")}}
	sr := &stubStepRunner{out: "投递成功"}
	r := newSiteFlowRunner(store, "", sr, nil)

	wf := twoNodeCanvas(resumeNode(),
		srcNode("n_src", "zhipin.com", "https://www.zhipin.com/job", "Go", "上海"),
		srcNode("n_src2", "liepin.com", "https://www.lagou.com/job", "Go", "上海"))
	status, summary := r.RunWorkflow(context.Background(), wf, "auto")

	if status != RunOK {
		t.Fatalf("还有一枚对得上，整轮该判 ok，实得 %q / %q", status, summary)
	}
	if !strings.Contains(summary, "交出去 1") || !strings.Contains(summary, "指向已改待重新生成 1") {
		t.Errorf("两档计数没分开：%q", summary)
	}
	if len(sr.tools) != 3 {
		t.Errorf("只有没改的那枚该回放（三步），实得 %d 步：%v", len(sr.tools), sr.tools)
	}
	// 记账只算真跑通的那一枚：一次，且是 n_src 那份（RunCount 从 3 推到 4）。
	if store.saves != 1 || store.savedCounts[0] != 4 {
		t.Errorf("拒跑那枚不该记账：saves=%d counts=%v", store.saves, store.savedCounts)
	}
}

// TestSiteFlowTargetDrift_EmptyWhenNothingWasPinned 新建后什么都没录、库里那行也是空的：
// 不许把「两边都没填」说成「改过」——那会让一条还没生成的画布在角标上挂着假病因。
func TestSiteFlowTargetDrift_EmptyWhenNothingWasPinned(t *testing.T) {
	node := srcNode("n_src", "", "", "", "")
	f := siteFlowReadyFlow("n_src", 0)
	f.Site, f.URL, f.Keywords, f.City = "", "", "", ""
	if got := SiteFlowTargetDrift(node, f); got != "" {
		t.Errorf("两边都空着不该有病因，实得 %q", got)
	}
	if got := SiteFlowTargetDrift(node, nil); got != "" {
		t.Errorf("没有那一行时不该编病因，实得 %q", got)
	}
}

// TestSiteFlow_ClearingACellIsADrift 「把那一格清掉」和「把那一格改成别的站」是同一件坏事：
// 序列里那一步照旧会去旧站上把表单交出去。第 22 轮台账跑出一格存活变异（now == then || now == ""
// 这种「空着等于没改」的写法没人抓），所以这一条既钉拒跑，也钉那句里把空值写成「（空着）」而不是「没有」。
func TestSiteFlow_ClearingACellIsADrift(t *testing.T) {
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
		"n_src": pinnedFlow("n_src", "zhipin.com", "https://www.zhipin.com/job", "Go", "上海")}}
	sr := &stubStepRunner{out: "投递成功"}
	r := newSiteFlowRunner(store, "", sr, nil)

	wf := twoNodeCanvas(resumeNode(), srcNode("n_src", "", "", "Go", "上海"))
	status, summary := r.RunWorkflow(context.Background(), wf, "auto")

	if len(sr.tools) != 0 {
		t.Fatalf("清空指向之后仍去回放：%v（旧序列还在那个站上真交了一次）", sr.tools)
	}
	if status != RunSkipped {
		t.Errorf("清空与改站是同一档待操作，应判 skipped，实得 %q", status)
	}
	for _, needle := range []string{"网站「zhipin.com」→「（空着）」",
		"入口网址「https://www.zhipin.com/job」→「（空着）」"} {
		if !strings.Contains(summary, needle) {
			t.Errorf("少了那一句（空着要说成空着，不说成「没有」）：%q", needle)
		}
	}
	if !strings.Contains(summary, "指向已改待重新生成 1") {
		t.Errorf("这一档没单独计出来：%q", summary)
	}
	if store.saves != 0 {
		t.Errorf("拒跑那枚不许记账，SaveSiteFlow 被调了 %d 次", store.saves)
	}
}
