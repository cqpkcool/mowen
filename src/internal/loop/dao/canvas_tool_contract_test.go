package dao_test

// 画布工具契约表的对账判据：那张表（canvas_tool_contract.go）是「AI 新建预设」补工具白名单的
// 唯一依据，它一旦与各 seed 函数本体分叉，分叉的代价不是报错而是一个静默失效的角色。
// 所以这里不用任何手抄的期望值，而是**把 13 类真图逐类铺出来**，从图上的节点类型与
// work_config_json 现推契约，再和表逐格比。改任何一类模板的工具声明而不同步改表，这里就红。

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// derivedContract 从一张真图现推出来的契约。
type derivedContract struct {
	// stance 现推态度，取值域同 loopdao.CanvasToolStance：
	// 有节点声明 selected → whitelist；没有 [执行工具] 节点 → disabled；否则 follow。
	stance string
	// required 全图节点声明的 selected 并集（已排序去重）。
	required []string
	// toolsNodes [执行工具] 节点枚数。
	toolsNodes int
	// toolDisabledNodes 显式声明 tools.enabled=false 的节点枚数。
	toolDisabledNodes int
}

// nodeWorkConfig 只解契约关心的那几个键。
//
// 刻意不用 map[string]any 全量收 work_config_json：那里头还有 maxIterations/kernel/speaker 一堆，
// 收全了反而看不出「这个节点到底声明没声明工具」。Enabled 用 *bool 是为了区分
// 「没写这一键」与「写了 false」——契约的 disabled 那一格靠的就是这个区别。
type nodeWorkConfig struct {
	Tools *struct {
		Enabled  *bool    `json:"enabled"`
		Selected []string `json:"selected"`
	} `json:"tools"`
}

// deriveContractFromGraph 把一类模板铺成真图后，从节点类型与 work_config_json 现推契约。
func deriveContractFromGraph(t *testing.T, db *sql.DB, workerID, loopType string) derivedContract {
	t.Helper()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)`,
		workerID, "w-"+workerID, time.Now().UnixMilli(), time.Now().UnixMilli()); err != nil {
		t.Fatalf("建 workers 行 %s: %v", workerID, err)
	}
	// 走生产同一入口：SeedAgentLoopOfType 会建 agentloop_graphs 行 + 调 SeedTemplateGraph。
	if err := loopdao.SeedAgentLoopOfType(db, workerID, loopType, loopdao.WorkerConfig{}); err != nil {
		t.Fatalf("播种 %s 画布失败: %v", loopType, err)
	}
	_, nodes, _, err := loopdao.ListLoopGraph(db, workerID)
	if err != nil {
		t.Fatalf("读取 %s 画布失败: %v", loopType, err)
	}
	if len(nodes) == 0 {
		t.Fatalf("%s 铺出来是空图（播种分支没接上？契约无从推起）", loopType)
	}
	got := derivedContract{}
	seen := map[string]bool{}
	for _, n := range nodes {
		if n.Type == loopdao.LoopNodeTools {
			got.toolsNodes++
		}
		cfg := strings.TrimSpace(n.WorkConfigJSON)
		if cfg == "" || cfg == "{}" {
			continue
		}
		var wc nodeWorkConfig
		if e := json.Unmarshal([]byte(cfg), &wc); e != nil {
			t.Fatalf("%s 的 work_config_json 解不开（node=%s type=%s）: %v", loopType, n.ID, n.Type, e)
		}
		if wc.Tools == nil {
			continue // 该节点没声明工具这一键：workConfig 整份覆盖时它不参与契约
		}
		if wc.Tools.Enabled != nil && !*wc.Tools.Enabled {
			got.toolDisabledNodes++
		}
		for _, s := range wc.Tools.Selected {
			if s != "" && !seen[s] {
				seen[s] = true
				got.required = append(got.required, s)
			}
		}
	}
	sort.Strings(got.required)
	switch {
	case len(got.required) > 0:
		got.stance = string(loopdao.CanvasToolsWhitelist)
	case got.toolsNodes == 0:
		got.stance = string(loopdao.CanvasToolsDisabled)
	default:
		got.stance = string(loopdao.CanvasToolsFollow)
	}
	return got
}

// TestCanvasToolContractMatchesSeededGraphs 逐类对账：契约表说的 == 真图上声明的。
//
// 三条额外判据，缺一条就会留一个静默分叉口：
//  1. 清单穷尽：LoopTemplateTypes() 里每一类都要被铺出来比过。漏一类 = 那一类的契约没人看过，
//     而新增模板时最可能忘的正是这张表（它和 seed 函数不在同一个文件里）。
//  2. disabled 必须是被**显式关掉**的：图上没有 [执行工具] 节点还不够，还得有节点写了
//     tools.enabled=false。否则「模板作者忘了放工具节点」会被读成「这张画布故意不调工具」，
//     而契约的 disabled 会让预设把工具收成零工具——把一个漏画当成一条设计。
//  3. whitelist 的 Required 要逐格等值，不只是「非空」。多一枚少一枚都会让交集算错。
func TestCanvasToolContractMatchesSeededGraphs(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()

	metas := loopdao.LoopTemplateTypes()
	if len(metas) == 0 {
		t.Fatal("LoopTemplateTypes() 是空的，这条对账没有读者")
	}
	checked := 0
	for i, m := range metas {
		got := deriveContractFromGraph(t, db, "cc"+strconv.Itoa(i), m.Type)
		want := loopdao.CanvasToolContractOf(m.Type)
		label := m.Type + "(" + m.Label + ")"
		if string(want.Stance) != got.stance {
			t.Errorf("%s 契约表说 stance=%s，真图上推出来是 %s（工具节点 %d 枚、声明 enabled=false 的 %d 枚、selected 并集 %v）",
				label, want.Stance, got.stance, got.toolsNodes, got.toolDisabledNodes, got.required)
			continue
		}
		switch want.Stance {
		case loopdao.CanvasToolsWhitelist:
			// 比集合不比次序：表里那三枚常量是**出厂展示序**（前端按它排勾选），
			// 图上推出来的是排序序，两者本就该不同序。次序一旦进判据，改展示序就会红这条对账。
			wantSorted := append([]string(nil), want.Required...)
			sort.Strings(wantSorted)
			if !equalStrs(wantSorted, got.required) {
				t.Errorf("%s 契约表 Required=%v，真图上声明的是 %v", label, want.Required, got.required)
			}
		case loopdao.CanvasToolsDisabled:
			if got.toolDisabledNodes == 0 {
				t.Errorf("%s 被判成 disabled，但图上没有任何节点显式写 tools.enabled=false —— 这是漏画工具节点，不是设计", label)
			}
		case loopdao.CanvasToolsFollow:
			if got.toolsNodes == 0 {
				t.Errorf("%s 被判成 follow（worker 勾什么调什么），但图上没有 [执行工具] 节点", label)
			}
		}
		checked++
	}
	if checked != len(metas) {
		t.Fatalf("只对账了 %d/%d 类模板", checked, len(metas))
	}
}

// TestCanvasToolContractRequiredIsACopy 契约返回的必须是副本。
//
// Required 直接递出 E2EDefaultToolNames 那三枚包级切片的话，调用方（处理器会排序、会 append 补齐）
// 一改就改到了出厂名单上，同一进程里后续所有播种跟着变——这类污染在单测里看不出来，
// 因为跑完这一条测试进程就退了。
//
// 四张 whitelist 档都要试：只试 e2e-test 那一档时，另外三支里任何一支「忘了 copyStrings」
// 都活得过这条判据（变异台账里 C2 那格第一次就是这么存活的）。
func TestCanvasToolContractRequiredIsACopy(t *testing.T) {
	whitelist := []string{
		loopdao.LoopTypeE2ETest,
		loopdao.LoopTypePSDesigner,
		loopdao.LoopTypeWordDoc,
		loopdao.LoopTypeWechatReply,
	}
	for _, lt := range whitelist {
		first := loopdao.CanvasToolContractOf(lt).Required
		if len(first) == 0 {
			t.Fatalf("%s 的 Required 为空：这条判据对它无从下手（契约表少了一档？）", lt)
		}
		before := append([]string(nil), first...)
		for i := range first {
			first[i] = "poisoned"
		}
		second := loopdao.CanvasToolContractOf(lt).Required
		for i := range before {
			if second[i] != before[i] {
				t.Fatalf("%s 第二次拿到的 Required 被第一次的写改动了：[%d] %s want %s（返回了包级切片的本体）",
					lt, i, second[i], before[i])
			}
		}
	}
}

// TestCanvasToolContractUnknownTypeFallsBackLikeSeeding 未知类型的回落口径必须与播种一致。
//
// SeedTemplateGraph 对未知类型走 NormalizeLoopType → standard，契约表若对同一输入给出别的 stance，
// 「铺出来的图」与「按契约校出来的工具」就是两套语义。
func TestCanvasToolContractUnknownTypeFallsBackLikeSeeding(t *testing.T) {
	for _, s := range []string{"", "no-such-canvas", "STANDARD"} {
		got := loopdao.CanvasToolContractOf(s)
		want := loopdao.CanvasToolContractOf(loopdao.NormalizeLoopType(s))
		if got.Stance != want.Stance {
			t.Errorf("类型 %q 的契约 stance=%s，与 NormalizeLoopType 后查到的 %s 不一致", s, got.Stance, want.Stance)
		}
	}
}

// equalStrs 两串排序后的字符串是否逐项相等（空切片与 nil 视为相等：两侧都表示「一枚没有」）。
func equalStrs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
