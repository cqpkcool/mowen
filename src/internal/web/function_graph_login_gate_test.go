package web

// Function Graph · 小红书运行前登录门禁围栏（2026-11-22）。
//
// 截图里「全量删除我的评论」直接 ERR「小红书未登录」，根因是流程启动前不验登录。
// 静态围栏钉四件事，缺一件都可能让用户 again 扫了码却没跑 / 没扫码硬跑：
//  ① 门禁函数存在，且执行链在构造节点 then 之前 await 它；
//  ② 未确认登录走中止标记，后续节点全跳过，并给用户明确回显；
//  ③ 登录模板自身（取码/查状态/删 cookies）不触发门禁，否则死循环；
//  ④ 登录成功放行、关窗中止两条回调都在，且登录成功时先摘掉 onCancel，
//     避免「确认登录而关窗」反过来把流程中止；
//  ⑤ 点运行就把整条链标 pending，门禁阶段结果坞写明「正在检查小红书登录」——
//     用户看到「运行中…」时画布不能是一片死寂（截图反馈）。

import (
	"strings"
	"testing"
)

func TestFGraphXhsLoginGateWiring(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, frag := range []string{
		"function fgEnsureXhsLoginBeforeRun(",
		"function fgFlowNeedsXhsLogin(",
		"function fgGateCheckLogin(",
		"function fgGateWaitQrcode(",
		"needsGate ? fgEnsureXhsLoginBeforeRun() : Promise.resolve(true)",
		"__fg_login_aborted__",
		"未确认小红书登录，后续节点未执行",
	} {
		if !strings.Contains(app, frag) {
			t.Errorf("运行前登录门禁接线缺失 %q", frag)
		}
	}

	// 门禁必须排在构造节点执行链之前，否则拦不住后面的节点。
	gate := strings.Index(app, "needsGate ? fgEnsureXhsLoginBeforeRun() : Promise.resolve(true)")
	build := strings.Index(app, "order.forEach(function (id) {")
	if gate < 0 || build < 0 || gate > build {
		t.Fatal("登录门禁必须在 order.forEach 构造执行链之前")
	}
}

func TestFGraphXhsLoginGateExemptsLoginTools(t *testing.T) {
	app := readStatic(t, "app.js")
	if !strings.Contains(app, "FG_QR_NO_GATE = 'xhs_get_login_qrcode xhs_check_login_status xhs_delete_cookies'") {
		t.Fatal("登录模板自身三枚工具必须豁免门禁，否则取码模板会死循环")
	}
	// 判定必须同时看节点 tool 与函数节点打包的 steps，漏后者会让函数图绕过门禁。
	if !strings.Contains(app, "f.steps[k].tool") {
		t.Fatal("门禁没检查函数节点里的 xhs_ 步骤，函数图能绕过登录校验")
	}
}

// 截图反馈：结果坞写「运行中…」，画布节点却全无标记。门禁阶段也必须让画布活起来。
func TestFGraphRunPendingVisibleDuringLoginGate(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, frag := range []string{
		"fgLivePendingAll(order)",
		"fgLiveDropPending(order)",
		"正在检查小红书登录…未登录会自动弹二维码。",
		"badge.textContent = state === 'pending' ? '·'",
	} {
		if !strings.Contains(app, frag) {
			t.Errorf("运行中画布可见性接线缺失 %q", frag)
		}
	}
	// pending 必须在登录门禁之前打上，否则等待扫码期间画布仍是死的。
	pending := strings.Index(app, "fgLivePendingAll(order)")
	gate := strings.Index(app, "needsGate ? fgEnsureXhsLoginBeforeRun() : Promise.resolve(true)")
	if pending < 0 || gate < 0 || pending > gate {
		t.Fatal("待运行高亮必须在登录门禁之前设置")
	}
	css := readStatic(t, "style.css")
	if !strings.Contains(css, ".fg-node.fg-live-pending") {
		t.Fatal("缺少 pending 节点样式，画布仍看不出流程已启动")
	}
}

// 账号被风控（300013）时要明确中止并提示，绝不能当成"未登录"去弹二维码空转。
func TestFGraphXhsRateLimitedNotTreatedAsLoggedOut(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, frag := range []string{
		"function fgXhsRateLimitedText(",
		"return 'rate_limited';",
		"throw new Error('__fg_rate_limited__');",
		"__fg_rate_limited__",
		"风控期间扫码无法解除限制",
	} {
		if !strings.Contains(app, frag) {
			t.Errorf("风控三态中止接线缺失 %q", frag)
		}
	}
}

func TestFGraphXhsQrcodeGateCallbacks(t *testing.T) {
	app := readStatic(t, "app.js")
	for _, frag := range []string{
		"fgShowXhsQrcodeDialog(obj,\n        function () { settle(true); },\n        function () { settle(false); })",
		"var onLogin = fgQrOnLogin;\n      fgQrOnCancel = null;\n      fgQrOnLogin = null;",
		"if (typeof onCancel === 'function') onCancel();",
	} {
		if !strings.Contains(app, frag) {
			t.Errorf("二维码门禁回调接线缺失 %q", frag)
		}
	}
}
