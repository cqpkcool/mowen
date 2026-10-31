package handler

// B2（第 5 轮）：批量存坐标这条路必须「一次调用写完一批」，并且不许顺带把节点内容列覆盖掉。
//
// 旧形状是 for 循环里对每个节点 FindByID（一条 23 列 SELECT）+ Update（一条 21 列 UPDATE）：
// 拖 10 个节点 = 20 次**串行**往返（SQLite 只有单连接），期间别的写全排在后面，
// 界面上的直接症状是「松手那一下卡一下」。改成 DAO 的一条 CASE UPDATE 后，往返数与节点数脱钩。
//
// 这里判的是这一层的接线（批次真的落到那一条批量写、跨 worker 的 id 被挡在外面、别人的坐标没被抹掉）；
// 「只打一次库」本身只能静态量，见本文件最后那条形状围栏与 internal/loop/dao 那两份格子。

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func ifacePositionsPath() string {
	return "/api/ai/workers/" + ifaceWorkerID + "/agentloop/positions"
}

// coordOf 取一个节点当前的坐标与两列内容（内容用来验「只动坐标」）。
func coordOf(t *testing.T, env *ifaceEnv, id string) (int, int, string) {
	t.Helper()
	n, err := env.nodeDao.FindByID(id)
	if err != nil || n == nil {
		t.Fatalf("读不回节点 %s（%v）", id, err)
	}
	return n.PosX, n.PosY, n.WorkSystemPrompt
}

// TestUpdatePositionsWritesTheBatchAndSkipsForeign 一批两条 + 一条不属于这个 worker 的 id：
// 两条都改到、那条外来的改不到，且批内节点的**内容列**一个没动。
func TestUpdatePositionsWritesTheBatchAndSkipsForeign(t *testing.T) {
	env := ifaceSetup(t)
	start := env.nodeIDBy["start"]
	model := env.nodeIDBy["model"]
	end := env.nodeIDBy["end"]

	x0, y0, prompt0 := coordOf(t, env, start)
	ex0, ey0, _ := coordOf(t, env, end)
	// 起点必须与目标值不同，否则「写进去了」这条判据会被原样巧合糊过去（夹具退化守卫）。
	if x0 == 777 || y0 == 888 || ex0 == 777 {
		t.Fatalf("夹具起点 (%d,%d) 与目标值撞上，这一格的判决不作数", x0, y0)
	}

	body := `{"positions":[{"id":"` + start + `","posX":777,"posY":888},` +
		`{"id":"` + model + `","posX":111,"posY":222},` +
		`{"id":"ln-不属于这个员工","posX":999,"posY":999}]}`
	code, data, msg := ifaceReq(t, env, "PUT", ifacePositionsPath(), body)
	if code != 200 {
		t.Fatalf("批量存坐标回 %d（%s）：这一条路根本没走通", code, msg)
	}

	x1, y1, prompt1 := coordOf(t, env, start)
	if x1 != 777 || y1 != 888 {
		t.Errorf("起点节点变成 (%d,%d)，期望 (777,888)", x1, y1)
	}
	if prompt1 != prompt0 {
		t.Errorf("这次只该动坐标，work_system_prompt 却从 %q 变成 %q", prompt0, prompt1)
	}
	if mx, my, _ := coordOf(t, env, model); mx != 111 || my != 222 {
		t.Errorf("model 节点变成 (%d,%d)，期望 (111,222)", mx, my)
	}
	// 批外那条：归属校验与 IN 列表各管一头，任何一头被改松都会在这里露出来。
	if nx, ny, _ := coordOf(t, env, end); nx != ex0 || ny != ey0 {
		t.Errorf("批外节点被改成 (%d,%d)，期望原样 (%d,%d)", nx, ny, ex0, ey0)
	}
	// 回包里那张图必须已经带上新坐标：刷新页面读的是这一份，旧值等于「拖了没保存」。
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("序列化回包失败: %v", err)
	}
	if !strings.Contains(string(raw), "777") {
		t.Errorf("回包里没有新坐标 777：前端按这份图重画就会把刚拖的位置弹回去")
	}
}

// TestUpdatePositionsEmptyBatchStillReturnsGraph 空批次不许报错，也不许改动任何节点。
//
// 这一格钉的是「len==0 时那条 SQL 根本不该发出去」：把实现写成无条件拼 CASE，
// 空批次会拼出 `CASE id END`（SQLite 当场报语法错），用户在页面上全选后一键归位就会红。
func TestUpdatePositionsEmptyBatchStillReturnsGraph(t *testing.T) {
	env := ifaceSetup(t)
	start := env.nodeIDBy["start"]
	x0, y0, _ := coordOf(t, env, start)

	code, _, msg := ifaceReq(t, env, "PUT", ifacePositionsPath(), `{"positions":[]}`)
	if code != 200 {
		t.Fatalf("空批次回 %d（%s）：一条都没得写时代码不该失败", code, msg)
	}
	if x1, y1, _ := coordOf(t, env, start); x1 != x0 || y1 != y0 {
		t.Errorf("空批次把起点节点改成 (%d,%d)，期望原样 (%d,%d)", x1, y1, x0, y0)
	}
}

// TestFenceUpdatePositionsCallsTheBatchWriteOnce 形状围栏：这一层的循环里不许再有按 id 取回或逐条写。
//
// 行为格子（上面两条）量不出**往返次数**：把调用点改回 for 里 FindByID+Update，结果一模一样、全绿，
// 而卡顿恰恰长在次数上。这一格就是那条次数判据。
func TestFenceUpdatePositionsCallsTheBatchWriteOnce(t *testing.T) {
	b, err := os.ReadFile("loop_handler_graph.go")
	if err != nil {
		t.Fatalf("读被测文件失败（这条围栏的定位需要更新？）：%v", err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n") // 行尾混装：不归一就切不到函数封口，围栏会静默扩成整份文件
	i := strings.Index(src, "func (h *AgentLoopHandler) updatePositions(")
	if i < 0 {
		t.Fatal("找不到 updatePositions：这条围栏的定位需要更新")
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j > 0 {
		body = body[:j]
	}
	if got := strings.Count(body, "h.nodes.UpdatePositions("); got != 1 {
		t.Errorf("updatePositions 里调了 %d 次批量写（应为 1）：0 次就是退回逐条形状，多次就是白打几趟库", got)
	}
	for _, bad := range []string{"h.nodes.FindByID(", "h.nodes.Update("} {
		if strings.Contains(body, bad) {
			t.Errorf("updatePositions 里出现了 %s：那是一次按 id 的取回/全列覆盖，2N 次往返就是这么长回来的", bad)
		}
	}
	// 空集自废：整个函数体被删空时上面几条都会「全绿」，所以要正面确认它还在建批次与回报纸。
	for _, need := range []string{"range positions", "loopdao.NodePos{", "g.ToJSON()"} {
		if !strings.Contains(body, need) {
			t.Errorf("updatePositions 里缺了 %q：这一格的定位已经看不见东西了", need)
		}
	}
}
