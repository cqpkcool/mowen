// 这一族判据钉的是「上一轮被杀留下的那行『生成中』，在这一轮开工时必须变成一次点名的失败」。
//
// 起因（第 31 轮 N-16）：ap_site_flows 里的 generating 只由 Generate 在派发之前写下
// （internal/workflow/site_flow_gen.go 那一笔 SaveSiteFlow），收尾只由生成完的回调 finish 写回。
// 进程被杀或崩溃时那条回调根本没机会跑，于是那一行永远停在 generating：
//
//	· 界面角标挂「生成中」、属性窗那句「不动它，跑完自动更新」——没人会再来更新它；
//	· 投递每一轮报「还在生成（跑完会自动把序列写回库里）」而不是「这次失败」，
//	  用户等下去等的是一个已经不存在的东西；
//	· 界面上唯一的重跑入口还把这一行写成「别重复点」。
//
// 改法照 dao/impl 里 settleStaleTraceRunning 那条已经成立的形状：只在启动时扫这一种状态，
// 扫过就不再命中（幂等），且每一行都带着点名病因落进 failed 那一档。
package applypilot

import (
	"strings"
	"testing"
)

// sfSeedRow 存一行，走产品自己的写入路（直接 Exec 会把 SQL 的形状写死在测试里）。
func sfSeedRow(t *testing.T, repo *SQLiteRepo, f *SiteFlow) {
	t.Helper()
	if err := repo.SaveSiteFlow(f); err != nil {
		t.Fatalf("Seed %s/%s: %v", f.WorkflowID, f.NodeID, err)
	}
}

// TestSettleStaleSiteFlowGenerating_SettlesOnlyGenerating 只收 generating，ready 与 failed 一字不动。
//
// 三行各代表一种来历：generating（那一轮死在中途）、ready（跑通过，重启不该抹掉）、
// failed（病因已经说过一次真相，重启不该洗成另一句）。
func TestSettleStaleSiteFlowGenerating_SettlesOnlyGenerating(t *testing.T) {
	repo := sfRepo(t)

	gen := &SiteFlow{WorkflowID: "wf1", NodeID: "n_busy", Site: "zhipin.com",
		Status: SiteFlowGenerating, Cause: "已交给员工 w1 生成，正在用浏览器摸索这个站点的投递流程"}
	ready := &SiteFlow{WorkflowID: "wf1", NodeID: "n_ok", Site: "zhipin.com",
		Status: SiteFlowReady, Steps: []SiteStep{{Tool: "browser_navigate"}, {Tool: "browser_click"}},
		ProvenAt: 1730000000000, RunCount: 3}
	bad := &SiteFlow{WorkflowID: "wf1", NodeID: "n_bad", Site: "zhipin.com",
		Status: SiteFlowFailed, Cause: "这一轮以「error」收尾，没跑完：上一轮的病因原文"}
	sfSeedRow(t, repo, gen)
	sfSeedRow(t, repo, ready)
	sfSeedRow(t, repo, bad)

	n, err := repo.SettleStaleSiteFlowGenerating()
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if n != 1 {
		t.Error("收掉的行数 = " + itoa(n) + "，应当只有那一枚 generating（ready 与 failed 都不许动）")
	}

	// 那一行：换成 failed 档 + 清扫点名那句病因，且一步都没多出来。
	f, ok, err := repo.SiteFlowForNode("wf1", "n_busy")
	if !ok || err != nil {
		t.Fatalf("清扫后那一行要还读得到，got ok=%v err=%v", ok, err)
	}
	if f.Status != SiteFlowFailed {
		t.Error("清扫后状态是「" + f.Status + "」，必须是 failed——挂在 generating 就是本轮要修的那个谎")
	}
	if f.Cause != SiteFlowSettleCause {
		t.Error("病因没换成清扫那一句（还是「" + f.Cause + "」），界面照旧会读出「正在用浏览器摸索」")
	}
	if len(f.Steps) != 0 || f.ProvenAt != 0 || f.RunCount != 0 {
		t.Error("清扫顺手写出了步数/跑通时刻/回放次数——那等于把没收尾的一轮说成跑通过")
	}

	// 另两行逐字不变。
	if g, _, _ := repo.SiteFlowForNode("wf1", "n_ok"); g.Status != SiteFlowReady ||
		len(g.Steps) != 2 || g.ProvenAt != 1730000000000 || g.RunCount != 3 || g.Cause != "" {
		t.Error("ready 那行被清扫改了（重启抹掉一份已验证序列，用户下次看到的是「未生成」）")
	}
	if g, _, _ := repo.SiteFlowForNode("wf1", "n_bad"); g.Status != SiteFlowFailed ||
		g.Cause != "这一轮以「error」收尾，没跑完：上一轮的病因原文" {
		t.Error("failed 那行被清扫重写病因（把上一次点名的真病因换成重启说明，等于丢了那条线索）")
	}
}

// TestSettleStaleSiteFlowGenerating_IdempotentAcrossReads 第二遍一无所获，且列表那一读也说得出失败。
//
// 「重启一次收一批」是幂等的全部根据：扫过的行已不在 generating 取值里。
func TestSettleStaleSiteFlowGenerating_IdempotentAcrossReads(t *testing.T) {
	repo := sfRepo(t)
	for _, id := range []string{"a", "b"} {
		sfSeedRow(t, repo, &SiteFlow{WorkflowID: "wf" + id, NodeID: "n_src", Status: SiteFlowGenerating})
	}
	n, err := repo.SettleStaleSiteFlowGenerating()
	if err != nil {
		t.Fatalf("Settle1: %v", err)
	}
	if n != 2 {
		t.Error("第一遍收成 " + itoa(n) + " 行，两条工作流各一枚残留，应当 2")
	}
	n2, err := repo.SettleStaleSiteFlowGenerating()
	if err != nil {
		t.Fatalf("Settle2: %v", err)
	}
	if n2 != 0 {
		t.Error("第二遍又收了 " + itoa(n2) + " 行——清扫不幂等，每次启动都在改写过好的行")
	}
	// 整表读法也要能说出这一档现在是失败（列表页那一枚角标读的就是它）。
	list, lerr := repo.ListSiteFlows("wfa")
	if lerr != nil {
		t.Fatalf("ListSiteFlows: %v", lerr)
	}
	if len(list) != 1 || list[0].Status != SiteFlowFailed || !strings.Contains(list[0].Cause, "不是真的在生成") {
		t.Error("列表里那一行没读成带点名病因的 failed，界面上就还是「生成中」那一档")
	}
}

// TestSiteFlowSettleCauseSaysDeadSaysWhySaysWayBack 那句病因必须同时给得出三样：不是真在跑、为什么、怎么退。
//
// 逐条比对而不是整句相等：这一句会被界面截断（菜单只取前 24 字），要钉的是三个半句都在场。
// 少了「不是真的在生成」就是挂在进度上；少了「重启」，读的人以为是自己点错了；
// 少了「重新生成」就没有那条「收回来」的退路（口径②）。
func TestSiteFlowSettleCauseSaysDeadSaysWhySaysWayBack(t *testing.T) {
	for _, need := range []string{"不是真的在生成", "重启", "重新生成"} {
		if !strings.Contains(SiteFlowSettleCause, need) {
			t.Error("清扫那句病因里没有「" + need + "」：" + SiteFlowSettleCause)
		}
	}
	// 不许写成成功类字样：那一轮是没跑完的，任何「已验证/成功」都会读成投递已经做完。
	for _, ban := range []string{"已验证", "成功"} {
		if strings.Contains(SiteFlowSettleCause, ban) {
			t.Error("病因里出现了「" + ban + "」——那一轮根本没跑完，这句会把坏读说成好读")
		}
	}
}
