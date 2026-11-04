package handler

// 信封层的病因出口：nextRunCause 必须由 list / get / 保存回包三处同时带出（同一份 wfJSON），
// 且「保存合法却永不命中的 cron」不能被 400 拒掉——那条校验只管语法，语法确实没错。
// 前端 16f 就靠这一格把「这一条从来没自动跑过」说出原因（口径②：降级必须点名）。

import (
	"strings"
	"testing"
)

// causeOf 取详情/保存回包 data 里的病因字段；缺键返回 (, false) 以便区分「字段没发」和「发的是空串」。
// 列表那一份的 data 是对象（数组挂在 data.workflows 下），由调用方自己取行。
func causeOf(out map[string]any) (string, bool) {
	data, _ := out["data"].(map[string]any)
	if data == nil {
		return "", false
	}
	v, ok := data["nextRunCause"]
	if !ok {
		return "", false
	}
	s, _ := v.(string)
	return s, true
}

func TestWorkflowHandler_TriggerCauseIsDerivedAtRead(t *testing.T) {
	srv, st := wfTriggerServer(t)

	// ① 合法但永不命中 + 没设间隔：保存必须成功，回包必须带病因。
	status, out := wfSend(t, srv, "POST", "/api/ai/workflows",
		`{"name":"永不命中","enabled":true,"trigger":"auto","cron":"0 0 30 2 *"}`)
	if status != 200 {
		t.Fatalf("语法合法的 cron 不该被 400 拒掉，实得 %d/%v", status, out)
	}
	created, _ := out["data"].(map[string]any)
	id, _ := created["id"].(string)
	cause, has := causeOf(out)
	if !has {
		t.Fatal("保存回包缺 nextRunCause 字段（前端无从分辨「没这一格」和「空串」）")
	}
	if !strings.Contains(cause, "写法合法") || !strings.Contains(cause, "不会自动触发") {
		t.Fatalf("保存回包应带出病因，实得：%q", cause)
	}

	// ② 详情读同一条：读时派生，不依赖库里有没有存这句话。
	status, one := wfSend(t, srv, "GET", "/api/ai/workflows/"+id, "")
	if status != 200 {
		t.Fatalf("GET 失败：%v", one)
	}
	if c, _ := causeOf(one); !strings.Contains(c, "写法合法") {
		t.Fatalf("详情读没带出病因，实得：%q", c)
	}

	// ③ 列表读同一条：面板那一栏逐行取的就是这份，缺行等于界面上一片空白。
	status, list := wfSend(t, srv, "GET", "/api/ai/workflows", "")
	if status != 200 {
		t.Fatalf("列表读失败：%v", list)
	}
	// 信封形状：data.workflows 是数组（不是 data 本身）——按错形状取会读到空，把「字段没发」
	// 误判成「列表没数据」，所以这里现读真实形状。
	dataObj, _ := list["data"].(map[string]any)
	rows, _ := dataObj["workflows"].([]any)
	if len(rows) == 0 {
		t.Fatalf("列表为空：%v", list)
	}
	var gotCause string
	var sawKey bool
	for _, r := range rows {
		item, _ := r.(map[string]any)
		if item["id"] != id {
			continue
		}
		v, ok := item["nextRunCause"]
		sawKey = ok
		gotCause, _ = v.(string)
	}
	if !sawKey {
		t.Fatal("列表行缺 nextRunCause 字段")
	}
	if !strings.Contains(gotCause, "写法合法") {
		t.Fatalf("列表行没带出病因，实得：%q", gotCause)
	}

	// ④ 阴性对照：正常配置的三处出口都必须是「有这个键、值为空串」，不能缺键也不能带话。
	status, ok2 := wfSend(t, srv, "POST", "/api/ai/workflows",
		`{"name":"正常","enabled":true,"trigger":"auto","cron":"*/5 * * * *"}`)
	if status != 200 {
		t.Fatalf("正常配置保存失败：%v", ok2)
	}
	if c, has := causeOf(ok2); !has || c != "" {
		t.Fatalf("正常配置的病因应为空串（缺键会被前端读成旧值），实得 has=%v 值=%q", has, c)
	}
	// 库里存的触发点此刻是 0（本夹具没装调度器）：病因仍要说得出，读的是配置而不是库存数。
	w, err := st.Get(id)
	if err != nil || w == nil {
		t.Fatalf("Get: %v / %v", w, err)
	}
	if w.NextRunAt != 0 {
		t.Fatalf("夹具前提变了（本测试不装调度器，库里不该有触发点）：%d", w.NextRunAt)
	}
}

// TestWorkflowHandler_TriggerCauseFollowsIntervalFallback 病因要跟着那两格当前值走：
// 给永不命中的 cron 补上间隔之后，读出来的必须换成「已改按间隔 N 秒触发」，
// 而不是继续喊上一句「不会自动触发」——落库的病因会滞后，派生的不会。
func TestWorkflowHandler_TriggerCauseFollowsIntervalFallback(t *testing.T) {
	srv, _ := wfTriggerServer(t)
	status, out := wfSend(t, srv, "POST", "/api/ai/workflows",
		`{"name":"永不命中带间隔","enabled":true,"trigger":"auto","cron":"0 0 30 2 *","intervalSec":0}`)
	if status != 200 {
		t.Fatalf("保存失败：%v", out)
	}
	created, _ := out["data"].(map[string]any)
	id, _ := created["id"].(string)

	status, out = wfSend(t, srv, "PUT", "/api/ai/workflows/"+id, `{"intervalSec":600}`)
	if status != 200 {
		t.Fatalf("补间隔失败：%v", out)
	}
	c, _ := causeOf(out)
	if !strings.Contains(c, "已改按间隔 600 秒触发") {
		t.Fatalf("补上间隔后病因应换成回落那一版，实得：%q", c)
	}
	if strings.Contains(c, "不会自动触发") {
		t.Fatalf("已经能按间隔跑了，不许再说「不会自动触发」：%q", c)
	}
	// 关掉启用：不是缺陷，病因必须归空（否则界面上每一条停用的自动工作流也在喊狼）。
	// 走 toggle 而不是新建时传 enabled:false —— create 硬写 Enabled:true、不收这一格（那是另一条待裁的缺陷）。
	status, off := wfSend(t, srv, "POST", "/api/ai/workflows/"+id+"/toggle", `{"enabled":false}`)
	if status != 200 {
		t.Fatalf("停用失败：%v", off)
	}
	if c, has := causeOf(off); !has || c != "" {
		t.Fatalf("停用行的病因应为空串，实得 has=%v 值=%q", has, c)
	}
}
