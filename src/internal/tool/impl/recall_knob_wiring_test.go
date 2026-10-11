package impl

// 第 8 轮：这条出口上的三颗旋钮，每一颗都被**按非默认值**量过一格吗？
//
// 本轮换的问法不是「读失败会不会静默」（第 5~7 轮问的就是它），而是
// 「面板上那颗旋钮，在它声称负责的**每一条**出口上真的改变输出吗」。
// 问出来的形状是这一族的两个特点叠在一起：
//   ① 本文件此前**每一条用例**都用 `NewRecallContextTool(nil)` 构造 —— cfg 为 nil 就走
//     `defaultRecall*` 那两枚常量，于是「从配置读」这半边从来没有被任何判据走过；
//   ② 那两枚常量与配置出厂默认值**逐字相同**（4000 / 900 / 6），所以就算有人把访问器
//     整段删掉换成常量，全仓仍是一片绿。第 8 轮实测正是这个形状：`search()` 里
//     `MaxItems: 6` 是写死的字面量，而同一行下面两个字段读的是 cfg —— 三个兄弟里有一个
//     压根不接线，而它的写死值恰好等于默认值，所以「调面板」与「不调面板」在默认态不可分。
//   后果是用户可见的：`ai.context.recallMaxItems` 的文案是「单次召回最多回填条数」，
//   「单次召回」按字面包括模型主动 query 那一次；把它调到 2 之后被动注入确实只回填 2 条，
//   而模型自己调 recall_context(query=…) 仍然一次拿回 6 条 —— 想省上下文的那只手省不到，
//   界面上也没有任何一处说明这颗旋钮只管一条出口。
//
// 因此下面三格各自的判法不同：
//   - 条数那格是**本轮的缺陷判据**（修之前必红）：两档非默认值各量一次，再加一档默认值量一次，
//     第三档是为了证明「不是把上限换写成另一个常量」；
//   - token 与片段字符那两格现在就是绿的，它们是**补上的接线证据**：把「这条出口读配置」
//     从注释变成判据，两档对比才排得掉「常量假开」这种形状（只量一档小值，写死小值也过）。
//   静态那一半在同目录的 recall_knob_source_fence_test.go：那里管「以后再加一条出口时顺手写死数字」。

import (
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// recallKnobCfg 起**真配置**（不是假 ConfigService）再改旋钮。
// 理由与本族 setArchiveCaps 同源：直接换假接口就证不了「面板字段名 → properties 键名」这段接线，
// 而键名写错正是最省事的失效形状（面板改了就等于没改）。
func recallKnobCfg(t *testing.T, key string, value int) config.ConfigService {
	t.Helper()
	c := config.NewAiManagementConfig(t.TempDir())
	c.UpdateConfig(jsonx.NewObject().Put(key, value))
	if got := recallKnobOf(t, c, key); got != value {
		t.Fatalf("旋钮 %s 没写进真配置：读到 %d，期望 %d（键名与访问器对不上，后面所有判据都会失真）", key, got, value)
	}
	return c
}

// recallKnobOf 把面板字段名换回访问器读数——这一格本身就是「键名对不对」的判据，
// 不许改成「信 UpdateConfig 没报错」。
func recallKnobOf(t *testing.T, c config.ConfigService, key string) int {
	t.Helper()
	switch key {
	case "contextRecallMaxItems":
		return c.ContextRecallMaxItems()
	case "contextRecallMaxTokens":
		return c.ContextRecallMaxTokens()
	case "contextRecallSnippetChars":
		return c.ContextRecallSnippetChars()
	}
	t.Fatalf("未知旋钮 %s：新增一颗旋钮就要在这里加一条，否则新旋钮没有任何读数判据", key)
	return 0
}

func recallRow(tool, content string) *daosvc.ContextArchiveRow {
	return &daosvc.ContextArchiveRow{ToolName: tool, Content: content}
}

// recallKnobRows 七条**互不相同工具名**的存档，每条都含提问词。
//
// 两个数都是判据的一部分，各自挡掉一种假绿：
//   - 工具名必须各不相同：召回引擎另有「同一工具最多占 2 条」的多样性约束（MaxPerTool），
//     同名会把条数先压到 2，那时量的就不是 MaxItems 了；
//   - 条数必须**多于**最大那一档（默认 6）：只有候选数 > 6，「出厂默认」那一档才真的在钉
//     「读到了 6」——否则夹具里 5 条全进，写死 5/6/99 哪个都过，那一格就退化成摆设。
//
// 也不许给这些行填 Entities：实体命中走**硬召回**，它会绕过 MaxItems 上限（预算不绕）。
// 那是一格独立的判据（在 agent 侧），混在这里只会让这一格量的对象说不清。
func recallKnobRows() []*daosvc.ContextArchiveRow {
	names := []string{"read_file", "grep", "list_dir", "run_terminal_cmd", "search_code", "write_file", "delete_file"}
	out := make([]*daosvc.ContextArchiveRow, 0, len(names))
	for _, n := range names {
		out = append(out, recallRow(n, "redis 连接被拒绝 127.0.0.1:6379 端口 6379 · 来源 "+n+" 的短日志\n"))
	}
	return out
}

const recallKnobQuery = "redis 连接被拒绝 6379 端口"

// recallItems 数召回块里的条目数（块里每条形如「\n## 1. 第 N 次工具调用 · 工具名」）。
// 用「## 」而不是「第 N 次工具调用」：后者在说明行里也可能出现，数字就虚高了。
func recallItems(block string) int {
	return strings.Count(block, "\n## ")
}

// TestRecallContext_MaxItemsKnobReachesQueryPath 条数旋钮必须改变**主动 query** 那条出口的回填条数。
//
// 三档一起量，缺一档就不是判据：
//   - 2 与 4 两档证明「值会传到输出」（只量一档，写死那一档也能过）；
//   - 默认那一档证明「没被换成另一枚常量」。它要求候选数严格大于 6（见 recallKnobRows），
//     否则「写死成 8」在那一档同样全进，第三格就成了摆设。
func TestRecallContext_MaxItemsKnobReachesQueryPath(t *testing.T) {
	cases := []struct {
		name  string
		items int // 0 = 不覆盖，走默认
		want  int
	}{
		{name: "面板调到 2", items: 2, want: 2},
		{name: "面板调到 4", items: 4, want: 4},
		{name: "出厂默认 6（候选 7 条 ⇒ 恰好少一条）", items: 0, want: 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newRecallFixture(t, recallKnobRows()...)
			var c config.ConfigService
			if tc.items > 0 {
				c = recallKnobCfg(t, "contextRecallMaxItems", tc.items)
			}
			out, err := NewRecallContextTool(c).Execute(
				jsonx.NewObject().Put("query", recallKnobQuery), fx.ctx)
			if err != nil {
				t.Fatalf("query 召回不应回 error，err=%v", err)
			}
			if got := recallItems(out); got != tc.want {
				t.Fatalf("MaxItems=%d 时块里应有 %d 条，实际 %d 条：这一档没被执法（写死值与默认值同形时，只有非默认档会红）\n%s",
					tc.items, tc.want, got, firstRunies(out, 400))
			}
		})
	}
}

// TestRecallContext_MaxTokensKnobReachesBothShapes token 预算旋钮必须改变主动召回的正文体量。
//
// 量法是对比，不是绝对阈值：同一条超长存档，500（面板下界）与默认 4000 两档各跑一次，
// 小的那档必须明显更小、而默认那档仍在 1500 之上。只量小值那一档的话，
// 「把常量写成 500」这种变异照样过——那正是本轮要防的「常量假开」。
func TestRecallContext_MaxTokensKnobReachesBothShapes(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 4000; i++ {
		sb.WriteString("connection refused retry step " + strconv.Itoa(i) + "\n")
	}
	long := sb.String()

	measure := func(t *testing.T, c config.ConfigService) int {
		t.Helper()
		fx := newRecallFixture(t, recallRow("run_terminal_cmd", long))
		out, err := NewRecallContextTool(c).Execute(jsonx.NewObject().Put("seq", 1), fx.ctx)
		if err != nil {
			t.Fatalf("按 seq 召回不应回 error，err=%v", err)
		}
		return buildmessage.EstimateTokens(out)
	}

	small := measure(t, recallKnobCfg(t, "contextRecallMaxTokens", 500))
	full := measure(t, nil)
	if small >= 1500 {
		t.Fatalf("面板把预算改成 500 之后正文仍在 %d token：这颗旋钮没传到 seq 那条出口", small)
	}
	if full < 1500 {
		t.Fatalf("默认预算下正文只有 %d token（比 500 档还小），对比失去意义——说明裁剪写错了方向", full)
	}
}

// TestRecallContext_SnippetCharsKnobReachesQueryPath 片段窗口字符数旋钮必须改变片段长度。
//
// 判「片段」而不是判「整块」：块里还有固定的说明行与实体清单，只比总长会被那份常量稀释，
// 出现「旋钮动了但总量看着没动」的钝判据。切法按块文案的两个标记之间取。
func TestRecallContext_SnippetCharsKnobReachesQueryPath(t *testing.T) {
	// 一条 4000 字正文，提问词出现在头部与 3000 字之后两处（单处命中时窗口数不足以比长度）。
	body := "端口 6379 首次出现\n" + strings.Repeat("填充行 padding line\n", 600) + "端口 6379 再次出现\n"
	if len([]rune(body)) < 2000 {
		t.Fatalf("夹具正文太短（%d 字），片段窗口长度对比量不出差别", len([]rune(body)))
	}

	longest := func(t *testing.T, c config.ConfigService) int {
		t.Helper()
		fx := newRecallFixture(t, recallRow("grep", body))
		out, err := NewRecallContextTool(c).Execute(
			jsonx.NewObject().Put("query", recallKnobQuery), fx.ctx)
		if err != nil {
			t.Fatalf("query 召回不应回 error，err=%v", err)
		}
		parts := strings.Split(out, "--- 片段 ---\n")
		if len(parts) < 2 {
			t.Fatalf("块里一个片段都没有，无从量片段长度：\n%s", firstRunies(out, 300))
		}
		n := 0
		for _, p := range parts[1:] {
			sn := p
			if i := strings.Index(sn, "\n--- 片段结束 ---"); i >= 0 {
				sn = sn[:i]
			}
			if l := len([]rune(sn)); l > n {
				n = l
			}
		}
		return n
	}

	tight := longest(t, recallKnobCfg(t, "contextRecallSnippetChars", 200))
	// 200 是面板下界：窗口按 rune 切、alignLines 只会往里收，所以 210 是合法上界。
	if tight > 210 {
		t.Fatalf("面板把片段窗口设成 200 字，实际最长片段 %d 字：这颗旋钮没传到 query 那条出口", tight)
	}
	loose := longest(t, nil)
	if loose < 500 {
		t.Fatalf("默认 900 字档下最长片段只有 %d 字，与 200 档分不开 ⇒ 两档判据都无意义", loose)
	}
}
