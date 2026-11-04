// 第 29 轮 N-13：摘要里「逐枚点名」的那一句要指得出是哪一枚。
//
// 这一族以前的形状是「一枚招聘源一个站」，站点名就足够认人；画布上长第二枚招聘源之后，
// 同一个站上的两个职位页会给出两句逐字相同的开头（都是站点名），于是「交出去 1」后面那句
// 「本轮没轮到它」到底说的是哪一枚，用户读不出来——口径②要的点名到具体那一枚就此失效。
// 这一族判据只看摘要这一行外部文本，不看日志。
package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// TestSiteFlowGateNoteNamesTheURLNotJustTheSite 两枚同站不同职位的节点，被闸门限掉的那一枚要靠网址认得出来。
func TestSiteFlowGateNoteNamesTheURLNotJustTheSite(t *testing.T) {
	const u1 = "https://www.zhipin.com/job/1"
	const u2 = "https://www.zhipin.com/job/2"
	two := []GraphNode{
		{ID: "n_resume", Type: NodeResume, Name: "简历", Config: map[string]any{"candidateId": "c1"}},
		{ID: "a", Type: NodeSource, Name: "招聘源", Config: map[string]any{"site": "zhipin.com", "url": u1}},
		{ID: "b", Type: NodeSource, Name: "招聘源", Config: map[string]any{"site": "zhipin.com", "url": u2}},
	}
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
		"a": readyRowAt("a", "zhipin.com", u1),
		"b": readyRowAt("b", "zhipin.com", u2),
	}}
	cand := &applypilot.Candidate{ID: "c1", Preferences: applypilot.Prefs{MaxPerRound: 1}}
	sr := &stubStepRunner{out: "已收到"}
	status, summary := newSiteFlowRunner(store, "", sr, cand).RunWorkflow(context.Background(), twoNodeCanvas(two...), "auto")
	if status != RunOK {
		t.Fatalf("第一枚投出去了就该判 ok，读到 %q（摘要：%q）", status, summary)
	}
	// 计数那一格先证明「两枚」这件事本身在摘要里看得见，不是被当成一枚源跑的。
	if !strings.Contains(summary, "招聘源 2 枚") {
		t.Errorf("摘要抬头要报出这一轮有几枚招聘源（否则「交出去 1」读起来就像只有一个源）：%q", summary)
	}
	want := "zhipin.com「" + u2 + "」：本轮没轮到它"
	if !strings.Contains(summary, want) {
		t.Errorf("被限掉的那一枚要按网址点名，摘要里该有 %q：%q", want, summary)
	}
	if strings.Contains(summary, "zhipin.com「"+u1+"」：本轮没轮到") {
		t.Errorf("点名点错了那一枚（真投出去的是 %q）：%q", u1, summary)
	}
	if len(sr.tools) != 3 {
		t.Errorf("闸门只该放过第一份序列（3 步），实际跑了 %d 步", len(sr.tools))
	}
}

// TestSiteFlowLabelFallsToURLWhenSiteEmpty 站点那格空着时，两枚节点也要靠入口网址分得开，不能同称「招聘源」。
func TestSiteFlowLabelFallsToURLWhenSiteEmpty(t *testing.T) {
	const u1 = "https://www.zhipin.com/job/1"
	const u2 = "https://www.zhipin.com/job/2"
	two := []GraphNode{
		{ID: "a", Type: NodeSource, Name: "招聘源", Config: map[string]any{"url": u1}},
		{ID: "b", Type: NodeSource, Name: "招聘源", Config: map[string]any{"url": u2}},
	}
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
		"a": readyRowAt("a", "", u1),
		"b": readyRowAt("b", "", u2),
	}}
	sr := &stubStepRunner{out: "已收到"}
	status, summary := newSiteFlowRunner(store, "", sr, nil).RunWorkflow(context.Background(), twoNodeCanvas(two...), "auto")
	if status != RunOK {
		t.Fatalf("两枚都该投出去（档案没配上限就不限），读到 %q（摘要：%q）", status, summary)
	}
	for _, u := range []string{u1, u2} {
		want := "入口「" + u + "」「已收到」"
		if !strings.Contains(summary, want) {
			t.Errorf("站点空着时这一枚要按入口网址被认出来，摘要里该有 %q：%q", want, summary)
		}
	}
	if c := strings.Count(summary, "节点「招聘源」"); c != 0 {
		t.Errorf("两枚节点同名同类型，退化到节点名就会造出两句读不出是谁的话（出现 %d 次）：%q", c, summary)
	}
}

// TestSiteFlowLongEntryURLIsClippedTheSameWayInBothPlaces 入口网址太长时，摘要里两处提到它的地方要截成一样长，
// 而且整条网址一次都不许原样出现——那一行是摘要，一句长网址能把后面所有读数都淹掉（第 29 轮 N-13）。
//
// 两处分别是「称呼」（填了站点时是「站点名「网址」」，站点空着时是「入口「网址」」）与
// 「指向已改」那句里的新旧两格。两把尺各写一个数就会漂：同一句话里出现两个长短不一的同一个网址，
// 用户读到的是「程序坏了」，不是「这一枚改过指向」。
func TestSiteFlowLongEntryURLIsClippedTheSameWayInBothPlaces(t *testing.T) {
	const keep = 48
	now := "https://www.zhipin.com/job/1?keyword=backend" + strings.Repeat("a", 12)
	then := "https://www.zhipin.com/job/2?keyword=frontnd" + strings.Repeat("b", 12)
	// 夹具守卫：两条都必须超过 48 个字，否则截断那一格压根没被走到，下面每一条期望都是假的。
	if len([]rune(now)) <= keep || len([]rune(then)) <= keep {
		t.Fatalf("两条网址都得超过 %d 个字才走得通截断（实得 now=%d then=%d）",
			keep, len([]rune(now)), len([]rune(then)))
	}
	// 期望按 rune 自己现算，不调产品里那枚 clip：它少加省略号、或两处把 48 改成别的数，都得红。
	head := func(s string) string { return string([]rune(s)[:keep]) + "…" }
	if head(now) == head(then) {
		t.Fatalf("夹具的两条网址截出来是同一个头，点名点错了也读不出来")
	}

	// 一轮只放一枚招聘源，库里那一行的网址故意与节点现在的指向不同（这才走到「指向已改」那一档）。
	one := func(cfg map[string]any, rowSite, rowURL string) string {
		store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
			"a": readyRowAt("a", rowSite, rowURL),
		}}
		sr := &stubStepRunner{out: "已收到"}
		status, summary := newSiteFlowRunner(store, "", sr, nil).RunWorkflow(context.Background(),
			twoNodeCanvas(GraphNode{ID: "a", Type: NodeSource, Name: "招聘源", Config: cfg}), "auto")
		if status != RunSkipped {
			t.Fatalf("指向已改的这一枚一步都不该回放，该判 skipped，实得 %q（摘要：%q）", status, summary)
		}
		if !strings.Contains(summary, "指向已改待重新生成 1") {
			t.Fatalf("抬头要把这一枚记在「指向已改」那一格，摘要：%q", summary)
		}
		return summary
	}

	s1 := one(map[string]any{"site": "zhipin.com", "url": now}, "zhipin.com", then)
	if !strings.Contains(s1, "zhipin.com「"+head(now)+"」") {
		t.Errorf("称呼里那串网址要按 48 个字截，摘要里该有 %q：%q", head(now), s1)
	}
	if !strings.Contains(s1, "入口网址「"+head(then)+"」→「"+head(now)+"」") {
		t.Errorf("指向那句里的新旧两格要与称呼同一把尺（截得一样长），摘要：%q", s1)
	}
	if strings.Contains(s1, now) || strings.Contains(s1, then) {
		t.Errorf("整条网址一次都不许原样进摘要（两处都得截）：%q", s1)
	}

	s2 := one(map[string]any{"url": now}, "", then)
	if !strings.Contains(s2, "入口「"+head(now)+"」") {
		t.Errorf("站点空着时称呼要按入口网址给并截断，摘要：%q", s2)
	}
	if strings.Contains(s2, now) {
		t.Errorf("站点空着那一支也得截断，整条网址不许进摘要：%q", s2)
	}
}

// TestSiteFlowLabelStillNamesTheNodeWhenBothBlank 站点与入口网址两格都空着时，称呼要一路退到节点名、再退到节点 id，
// 两枚节点仍然指得出是谁（第 29 轮 N-13，口径②：一句退化必须认得出落在哪一格）。
//
// 这一族的两档回落都在注释里承诺过，却没有判据钉着：把「退到节点名」或「退到 id」那一段删掉，
// 全绿的套件里读不出来——真到那时摘要会给出一句连「哪一枚」都没有的话。
func TestSiteFlowLabelStillNamesTheNodeWhenBothBlank(t *testing.T) {
	// 两枚都不填站点与网址，只有节点名不同：这是画布上「刚拖出来还没填过」的形状。
	roundA := []GraphNode{
		{ID: "a", Type: NodeSource, Name: "招聘源A", Config: map[string]any{}},
		{ID: "b", Type: NodeSource, Name: "招聘源B", Config: map[string]any{}},
	}
	store := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
		"a": readyRowAt("a", "", ""),
		"b": readyRowAt("b", "", ""),
	}}
	sr := &stubStepRunner{out: "已收到"}
	status, summary := newSiteFlowRunner(store, "", sr, nil).RunWorkflow(context.Background(), twoNodeCanvas(roundA...), "auto")
	if status != RunOK {
		t.Fatalf("两枚都指向得开（全空对全空算没改），都该投出去，实得 %q（摘要：%q）", status, summary)
	}
	for _, nm := range []string{"招聘源A", "招聘源B"} {
		want := "节点「" + nm + "」「已收到」"
		if !strings.Contains(summary, want) {
			t.Errorf("站点与网址都空着时要退到节点名并逐枚点名，摘要里该有 %q：%q", want, summary)
		}
	}

	// 连节点名都是空的：最后一档回落要交出 id，否则两枚会并成一句同样的「节点「」」。
	roundB := []GraphNode{
		{ID: "a", Type: NodeSource, Name: "", Config: map[string]any{}},
		{ID: "b", Type: NodeSource, Name: "", Config: map[string]any{}},
	}
	storeB := &stubFlowStore{rows: map[string]*applypilot.SiteFlow{
		"a": readyRowAt("a", "", ""),
		"b": readyRowAt("b", "", ""),
	}}
	srB := &stubStepRunner{out: "已收到"}
	statusB, summaryB := newSiteFlowRunner(storeB, "", srB, nil).RunWorkflow(context.Background(), twoNodeCanvas(roundB...), "auto")
	if statusB != RunOK {
		t.Fatalf("这一轮两枚也都该投出去，实得 %q（摘要：%q）", statusB, summaryB)
	}
	for _, id := range []string{"a", "b"} {
		want := "节点 " + id + "「已收到」"
		if !strings.Contains(summaryB, want) {
			t.Errorf("连名字都空着时要退到节点 id 逐枚点名，摘要里该有 %q：%q", want, summaryB)
		}
	}
}
