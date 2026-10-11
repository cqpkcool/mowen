package web

// 轮次脚部芯片（「步骤 i / n」+「N 个文件已修改」）的前后端同源契约。
//
// 两枚芯片的数据全都跨语言边界，而且**任何一侧改名都不会有编译期信号**，只会让界面静默失能：
//   · 步骤芯片读模型自报的 todo 清单 —— status 的取值由 todo_write 的 schema enum 决定；
//   · 文件芯片读 messages.files_json —— 字段名与 kind 取值由 filesnap.Change 的 json tag 决定。
// 前端少认一个取值 = 那一行永远画成「待办」/那一项永远不计数；读一个后端没有的键 = 整枚芯片
// 不出现（前端刻意按「无字段即无芯片」处理，宁缺不假）。所以这里从**权威源码**抽清单比对，
// 不在测试里另抄一份（抄的那份会先腐烂）。
//
// 口径都是「前端读的必须都在后端有的里面」（与 TestStaticCompactDetailKeysMatchReport 同一条理由）：
// 反向不要求 —— 后端可以留字段不上界面。
//
// 芯片文案（「步骤 」「个文件已修改」）不在这里钉：Go 侧没有同源物，钉它等于自己抄自己。
// 它在 e2e/verify_turn_chips.js 里按真 DOM 逐字断言（C1/C6a/C9b），那才是用户真正看到的那一层。

import (
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// chipJSBlock 截出 app.js 的芯片代码段（从段标题到 e2e 测试 seam 之前）。
// 只比这一段是为了「钉住的正好是芯片口径」：把整个 12k 行 app.js 拉进来比，任何一处无关的
// 'completed' 都会让围栏失去意义。
func chipJSBlock(t *testing.T) string {
	t.Helper()
	app := readStatic(t, "app.js")
	i := strings.Index(app, "// ============================================================ 轮次脚部芯片")
	if i < 0 {
		t.Fatal("未定位到 app.js 的芯片段标题（改名或删除需同步本测试）")
	}
	j := strings.Index(app[i:], "window.__chipFnsForTest")
	if j < 0 {
		t.Fatal("未定位到芯片段的结尾 seam（window.__chipFnsForTest 被改名？需同步本测试）")
	}
	return app[i : i+j]
}

// jsLiteralsIn 按正则抽出捕获组 1 的字符串字面量集合（去重 + 排序，便于 reflect.DeepEqual）。
func jsLiteralsIn(t *testing.T, src, pattern string, why string) []string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	ms := re.FindAllStringSubmatch(src, -1)
	if ms == nil {
		t.Fatalf("芯片段里抽不到「%s」（写法变更需同步本测试，正则=%s）", why, pattern)
	}
	seen := map[string]bool{}
	for _, m := range ms {
		seen[m[1]] = true
	}
	var out []string
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// todoStatusEnumFromSchema 从 todo_write 工具的 schema 里抽 status 的 enum（权威定义）。
// NewTodoWriteTool 体内有两个 StrArray：第一个是 status enum，第二个是 required。
func todoStatusEnumFromSchema(t *testing.T) []string {
	t.Helper()
	src := readGo(t, "../tool/impl/misc_tools.go")
	body := regexp.MustCompile(`(?s)func NewTodoWriteTool\(.*?\n\}\n`).FindString(src)
	if body == "" {
		t.Fatal("未定位到 NewTodoWriteTool（签名变更需同步本测试）")
	}
	ms := regexp.MustCompile(`(?s)"status",.*?jsonx\.StrArray\(\[\]string\{([^}]*)\}`).FindStringSubmatch(body)
	if ms == nil {
		t.Fatal("todo_write 的 status 参数不再是带 enum 的写法，需同步本测试")
	}
	var out []string
	for _, s := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(ms[1], -1) {
		out = append(out, s[1])
	}
	if len(out) == 0 {
		t.Fatal("todo_write 的 status enum 为空")
	}
	sort.Strings(out)
	return out
}

// TestChipStatusVocabularyMatchesTodoSchema 芯片认的 status 取值必须与工具 schema 的 enum 完全一致。
//
// 这条刻意做成**双向**相等（别处只判子集）：少一个值 → 那一类步骤永远不算完成/永远画 ○；
// 多一个值 → 前端在认一个模型永远不会提交的取值，芯片口径与后端台账（todo_ledger）悄悄分家。
// 注意 normalizeStatus 还接受 doing/active 这类别名，那是**入库前**的归一；前端读的是模型原始
// 参数，因此以 enum 为准。提交了别名这类非法值时前端按「未知 = 待办」少算，只会低估不会虚报。
func TestChipStatusVocabularyMatchesTodoSchema(t *testing.T) {
	block := chipJSBlock(t)
	// 芯片段里 status 只经两处进入判断：stepPopRow 的默认值与各处 `s === '...'` 比较。
	compared := jsLiteralsIn(t, block, `\bs\s*===\s*'([a-z_]+)'`, "status 比较")
	defaulted := jsLiteralsIn(t, block, `\|\|\s*'(pending|in_progress|completed)'`, "status 默认值")
	got := append([]string{}, compared...)
	for _, s := range defaulted {
		got = append(got, s)
	}
	sort.Strings(got)
	dedup := got[:0]
	for i, s := range got {
		if i == 0 || s != got[i-1] {
			dedup = append(dedup, s)
		}
	}
	want := todoStatusEnumFromSchema(t)
	if !reflect.DeepEqual(dedup, want) {
		t.Fatalf("芯片认的 status 与 todo_write schema 的 enum 不一致：前端=%v 后端=%v", dedup, want)
	}
}

// TestChipFileKeysMatchSnapChange 文件芯片读的每个字段都必须是 filesnap.Change 真有的 json 键。
func TestChipFileKeysMatchSnapChange(t *testing.T) {
	block := chipJSBlock(t)
	got := jsLiteralsIn(t, block, `\bf\.([a-z]+)`, "文件字段读取")
	want := goStructJSONTags(t, readGo(t, "../filesnap/filesnap.go"), "Change")
	sort.Strings(want)
	set := map[string]bool{}
	for _, w := range want {
		set[w] = true
	}
	for _, g := range got {
		if !set[g] {
			t.Fatalf("芯片读了 files 里不存在的字段 %q（后端 Change 现有键=%v）", g, want)
		}
	}
	// 后端挂了但前端永远不读 = 白落库；这条反向检查只对「芯片图标/行数」必需的键做。
	for _, need := range []string{"path", "additions", "deletions", "binary", "kind"} {
		found := false
		for _, g := range got {
			if g == need {
				found = true
			}
		}
		if !found {
			t.Fatalf("芯片不再读 files 的 %q 字段：明细行会缺路径/缺 +/- 行数/全画成同一种标记", need)
		}
	}
}

// TestChipFileKindsAreBackendVocabulary 芯片按 kind 画的 A/D 标记只能认 filesnap 真写出的取值。
//
// 'modified' 是前端的兜底分支（未知 kind 也按 M 画），因此只判子集不判相等。
// 反向的隐患由 Go 侧注释钉：filesnap.go 的 Kind* 常量组写着「改一处必须同步另一处」。
func TestChipFileKindsAreBackendVocabulary(t *testing.T) {
	block := chipJSBlock(t)
	got := jsLiteralsIn(t, block, `f\.kind === '([a-z]+)'`, "kind 取值比较")
	want := goConstValues(t, readGo(t, "../filesnap/filesnap.go"), "Kind")
	set := map[string]bool{}
	for _, w := range want {
		set[w] = true
	}
	for _, g := range got {
		if !set[g] {
			t.Fatalf("芯片按 %q 画标记，但 filesnap 从不写出该 kind（现有取值=%v）", g, want)
		}
	}
}

// TestChipReadsMessageFilesKey 芯片读的消息字段名必须等于 MessageRow.ToJSON 下发的键。
//
// 后端早已把列名定为 files_json，但**线上契约是小写的 "files"**（键名来自结构体 tag）。
// 拼错这一个词的后果不是报错，而是芯片永远不出现 —— 所以两头都必须从源码抽出来比。
func TestChipReadsMessageFilesKey(t *testing.T) {
	row := readGo(t, "../dao/services/conversation.go")
	key := regexp.MustCompile(`\n\t\to\.Put\("([a-z_]+)", fl\)`).FindStringSubmatch(row)
	if key == nil {
		t.Fatal("未在 MessageRow.ToJSON 里定位到 files 清单的 Put 调用（写法变更需同步本测试）")
	}
	block := chipJSBlock(t)
	if !strings.Contains(block, "if (m."+key[1]+" &&") {
		t.Fatalf("前端未按后端键读取改动清单（后端下发键=%q）", key[1])
	}
}

// TestStaticTodoPlanHasOneSurface 清单的唯一显示面是芯片/步骤段，dock 那一节不得复活。
//
// 为什么钉这条（2026-09-24 删 dock「AI自主规划列表」面板）：同一份 todos 此前有**三个**显示面
// （dock 面板读 todos 表、步骤芯片与进度条步骤段从消息里的 tool_calls 现推），而 dock 那一份
// 需要一整条只有它一个读者的链：HTTP 端点 + DAO 读路径 + 一份实体 ToJSON + 六条 CSS。
// 三个面各自刷新时机不同，表现就是「面板里还是旧的、芯片已经是新的」。
//
// 反向词表收的是**退场实现自己的标识符**（不是「待办」「步骤」这类通用文案），否则会误伤活代码；
// 正向那半同样重要：提示语指向的名字必须真有生产者，否则「见步骤芯片」会变成第二句假话。
func TestStaticTodoPlanHasOneSurface(t *testing.T) {
	html := readStatic(t, "index.html")
	app := readStatic(t, "app.js")
	css := readStatic(t, "style.css")

	for _, gone := range []string{`data-acc="todos"`, "AI自主规划列表", "todoList", "todoEmpty", "btnReloadTodos"} {
		if strings.Contains(html, gone) {
			t.Fatalf("index.html 里又出现了 %q：dock 的清单面板已删除，清单的唯一显示面是步骤芯片", gone)
		}
	}
	for _, gone := range []string{"loadTodos", "renderTodos", "todoStatusInfo", "todo-list"} {
		if strings.Contains(app, gone) {
			t.Fatalf("app.js 里又出现了 %q：它的后端端点与 DAO 读路径已一起退场，接回去就是第二个出处", gone)
		}
	}
	// 死 CSS：这四条只服务那个面板（.toolcard .tstatus 是消息卡片那一套，不在此列）。
	for _, gone := range []string{".msg-item .tstatus", ".msg-item .ttitle", ".msg-item .tactive", ".msg-item .mseq"} {
		if strings.Contains(css, gone) {
			t.Fatalf("style.css 里残留 %q：它已无生产者（死 CSS 不得复活）", gone)
		}
	}
	// Go 侧：端点与 DAO 读路径不得只接回一半（那会变成「有接口没界面」的第二份真相）。
	if strings.Contains(readGo(t, "routes.go"), "todo-list") {
		t.Fatal("routes.go 里又登记了 /todo-list：它已无调用方")
	}
	if strings.Contains(readGo(t, "handler/worker_query_handler.go"), "ListTodos") {
		t.Fatal("面板端点里又出现 ListTodos：清单应从消息里的 tool_calls 现推，不第二次读库")
	}

	// 正向：提示语点名的那个面必须真的存在，且刷新后仍在（stampTurnSteps 从历史消息重推）。
	card := jsTopFunc(t, app, "function appendTodoWriteCard(wrap, argsStr) {")
	if !strings.Contains(card, "「步骤」芯片") {
		t.Fatal("todo_write 的提示语没有指向现存显示面（删掉面板后这句必须说到「步骤」芯片）")
	}
	for _, fn := range []string{"function buildStepsChip(", "function stampTurnSteps("} {
		if !strings.Contains(app, fn) {
			t.Fatalf("提示语指向的 %q 不在了：芯片才是清单的唯一显示面", fn)
		}
	}
}
