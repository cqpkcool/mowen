package web

// 「停止后不许残留呼吸节点」的跨语言围栏（docs/render-stream-consistency.md D9/D10）。
//
// 这条缺陷链有三段守卫，任何一段先被后来的重构磨掉，症状都会原样复发
// （「任务停了，节点还在呼吸」）：
//   · 前端展示层：空闲时一枚呼吸都不留（dedupeRunningTraceHighlights 的 busy 判定）；
//   · 前端退出忙态：setBusy(false) 必须**当场**熄灭，不等下一次重渲染；
//   · 后端数据层：启动清扫 settleStaleTraceRunning 必须真的挂在迁移链上（只定义不调用 = 死码）。

import (
	"regexp"
	"strings"
	"testing"
)

// TestStaticIdleBreathGuard 钉前端两枚旋钮同源生效。
func TestStaticIdleBreathGuard(t *testing.T) {
	app := readStatic(t, "app.js")

	dedupe := jsFnRange(t, app, "dedupeRunningTraceHighlights")
	// 钉整句而不是符号在场：把 `S.busy ? 1 : 0` 改成 `1`（= 退回旧版无条件留最后一枚）
	// 时，函数里仍有 S.busy 的其它引用可能骗过宽松 pin。
	if !strings.Contains(dedupe, "S.busy ? 1 : 0") {
		t.Fatal("dedupeRunningTraceHighlights 不再按 S.busy 决定保留数（空闲清零这条守卫被改丢）")
	}
	if regexp.MustCompile(`nodes\.length\s*<=\s*1\s*\)\s*return`).MatchString(dedupe) {
		t.Fatal("dedupeRunningTraceHighlights 退回旧版「≤1 直接 return」早退，空闲清零永远轮不到")
	}

	setBusy := jsFnRange(t, app, "setBusy")
	if !strings.Contains(setBusy, "if (!on) dedupeRunningTraceHighlights();") {
		t.Fatal("setBusy 退出忙态时未即时熄灭呼吸节点（点「停止」后要等重渲染才熄灭 = 半个修复没在）")
	}
}

// TestStaticStartupSweepWired 钉后端启动清扫「定义 + 挂点」两句都在，且 SQL 守白名单。
// 只钉定义会被「没人调」的静默死码放过；只钉调用会被「函数体后来被改空」放过。
func TestStaticStartupSweepWired(t *testing.T) {
	ds := readGo(t, "../dao/impl/datasource.go")
	if !strings.Contains(ds, "ds.settleStaleTraceRunning()") {
		t.Fatal("migrate 链未调用 settleStaleTraceRunning（清扫成了死码，杀进程残留 running 行照旧呼吸）")
	}
	body := regexp.MustCompile(`(?s)func \(ds \*DataStore\) settleStaleTraceRunning\(\) \{.*?\n\}`).FindString(ds)
	if body == "" {
		t.Fatal("settleStaleTraceRunning 函数体未定位（改名/换接收者需同步本围栏）")
	}
	if !strings.Contains(body, "role IN ('trace_node','trace_output') AND status=1") {
		t.Fatal("清扫 SQL 丢了轨迹 role 白名单或 status=1 判据（越界改聊天行 / 改不动残留行）")
	}
}
