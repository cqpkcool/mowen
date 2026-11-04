// 这一条围栏钉第 31 轮 N-16 那枚「启动清扫」的接线形状（判据行为在 applypilot 包内那三条）。
//
// 为什么这里必须钉挂点：settleStaleTraceRunning 那一族踩过的坑是「函数写了、没人调＝死码」，
// 清扫一旦不跑，界面上那一枚角标就永远挂「生成中」——那是本轮要修的谎本身，测试全绿也照样坏。
// 反过来只钉调用也不行：函数体后来被改空（或放宽到连 ready 一起扫）在这条围栏里是静默的。
// 所以两边各钉一段，位置一律按现读的源码定位，不抄行号。
package web

import (
	"regexp"
	"strings"
	"testing"
)

// settleCallText 是 factory.go 里那枚调用的逐字形状；计数与定位都拿它说话。
const settleCallText = "sr.SettleStaleSiteFlowGenerating()"

// TestSiteFlowSettleWiredInsideSchemaOkBranch 清扫必须排在「建表成功」那条腿里、排在把仓库交给界面之前。
//
// 两个落点各有后果：排在 `wfSiteFlows = sr` 之前＝对一张没建成的表说话（清扫必然报错并被吞掉）；
// 排在 `workerHandler.SetSiteFlow(...)` 之后＝第一次 GET 可能先把那句「跑完自动更新」画到屏幕上。
func TestSiteFlowSettleWiredInsideSchemaOkBranch(t *testing.T) {
	f := readGo(t, "factory.go")

	if c := strings.Count(f, settleCallText); c != 1 {
		t.Fatalf("factory.go 里这枚清扫调用出现 %d 次，应当恰好 1 次（0 次＝死码，2 次＝每次启动改两遍库）", c)
	}
	assign := strings.Index(f, "wfSiteFlows = sr")
	handler := strings.Index(f, "workerHandler.SetSiteFlow(")
	if assign < 0 || handler < 0 {
		t.Fatal("认不出 wfSiteFlows = sr 或 workerHandler.SetSiteFlow 那两行的位置（接线判据的靶子换了形状，要跟着改这条围栏而不是留着空转）")
	}
	at := strings.Index(f, settleCallText)
	if !(assign < at && at < handler) {
		t.Errorf("清扫排错了位置：建表成功赋值=%d、清扫=%d、交给界面=%d（必须是 赋值 < 清扫 < 交给界面）", assign, at, handler)
	}
	// 不许落在建表失败那条腿里：那一条腿上表根本没建成，扫它只会多一句假病因。
	br := strings.Index(f, "if ferr := sr.EnsureSiteFlowSchema(); ferr != nil {")
	if br < 0 || br > assign {
		t.Fatal("认不出站点工作流建表那一段的起点（本条围栏的次序判据没了出处）")
	}
	if strings.Contains(f[br:assign], settleCallText) {
		t.Error("清扫写进了建表失败那条腿（那一轮表还没建成，扫不扫都一样读不出来）")
	}
}

// TestSiteFlowSettleLogIsGatedAndErrorIsNamed 收了几份要说、没收成要说、读不出来更要说。
//
// 缺 `n > 0` 闸门＝每次启动刷一条空清扫日志（tempsweep 那一族同形）；
// 缺 err 那一路＝库坏掉的那次启动，界面会读成「用户还没生成」，等于把库的故障洗成没操作。
func TestSiteFlowSettleLogIsGatedAndErrorIsNamed(t *testing.T) {
	f := readGo(t, "factory.go")
	at := strings.Index(f, settleCallText)
	if at < 0 {
		t.Fatal("factory.go 里没有那枚清扫调用")
	}
	// 窗口从「那一行的行首」起算，不从调用本身起算：`if n, serr := ` 那一段在调用左侧，
	// 从 at 起读的话第一段永远缺，这条围栏就会红在一句其实写对了的话上。
	lineStart := strings.LastIndexByte(f[:at], '\n') + 1
	end := lineStart + 900
	if end > len(f) {
		end = len(f)
	}
	seg := f[lineStart:end]
	if !strings.Contains(seg, "if n, serr := ") {
		t.Error("清扫返回的行数与错误都没接住（那句「收掉 N 份」的账就没了出处）")
	}
	if !strings.Contains(seg, "else if n > 0") {
		t.Error("清扫日志没看残留行数（每次启动都会刷一条空账）")
	}
	if !strings.Contains(seg, "log.Warnf") || !strings.Contains(seg, "没收成") {
		t.Error("清扫失败被静默吞掉：那一行照旧挂「生成中」，而日志里一句病因都没有")
	}
	if !strings.Contains(seg, "站点工作流启动清扫") {
		t.Error("清扫成功那句没点名是哪一族收的（读日志的人分不清收的是站点序列还是别的表）")
	}
}

// TestSiteFlowSettleDefinitionScansOnlyGenerating 函数体必须只按 generating 收、写成 failed 并带上那句病因。
//
// 「只扫这一种状态」既是幂等的根据、也是「不动 ready」的根据；这条围栏挡的是函数体被改空
// 或病因不写了那种静默退化（行为那一面由 applypilot 包内三条钉）。
func TestSiteFlowSettleDefinitionScansOnlyGenerating(t *testing.T) {
	s := readGo(t, "../applypilot/site_flow.go")
	body := regexp.MustCompile(`(?s)func \(r \*SQLiteRepo\) SettleStaleSiteFlowGenerating\(\) \(int, error\) \{.*?\n\}`).FindString(s)
	if body == "" {
		t.Fatal("SettleStaleSiteFlowGenerating 函数体未定位（改名/换接收者/换返回型都要同步本围栏）")
	}
	if !strings.Contains(body, "WHERE status=?") {
		t.Error("那条 UPDATE 没按 status 限定（整表被改写的入口）")
	}
	if !strings.Contains(body, "SiteFlowFailed, SiteFlowSettleCause, SiteFlowGenerating") {
		t.Error("函数体不再把 generating 那一档写成 failed 并带上点名病因（清扫成了空转或写错了档）")
	}
	if !strings.Contains(body, "RowsAffected()") {
		t.Error("没回 RowsAffected：日志里那句「收掉 N 份」就是编的")
	}
	// 那句病因必须真被清扫用上（另存一份字符串＝两处迟早分叉，界面上读出的就不是测试钉的那一句）。
	if c := strings.Count(s, "SiteFlowSettleCause"); c < 2 {
		t.Errorf("SiteFlowSettleCause 在 applypilot 里只出现 %d 次（定义之外没有第二个读者＝那句病因没落库）", c)
	}
}
