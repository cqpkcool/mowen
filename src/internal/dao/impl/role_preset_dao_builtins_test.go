package impl

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 本文件守护内置角色预设的「对齐式播种」。
//
// 播种的老写法是「表非空即跳过」，它的后果是：改种子代码对任何存量库永不生效，
// 而内置行在 UI 里又删不掉（Delete 明确拒绝 built_in=1）—— 于是老五条会永远挂在
// 每个升级上来的用户面前，新种子只在装新库时生效。对齐式播种把这两条都堵上，
// 代价是它必须回答两个老写法根本不会碰到的问题：用户编辑过的那行能不能被冲掉、
// 用户自建的同名预设会不会被种子顶掉。下面每条测试都对着其中一个问题写。

func newPresetTestDao(t *testing.T) *RolePresetDao {
	t.Helper()
	ds, err := NewDataStore(t.TempDir() + "/presets_test.db")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	return NewRolePresetDao(ds)
}

func presetCount(t *testing.T, d *RolePresetDao) int {
	t.Helper()
	list, err := d.List()
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	return len(list)
}

func presetNames(t *testing.T, d *RolePresetDao) []string {
	t.Helper()
	list, err := d.List()
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.Name)
	}
	return out
}

// TestBuiltInRolePresetDeclaration 声明本身的形状：数量、ID 前缀、模式词表、字段非空。
// 内置身份靠 ID 认，所以 ID 必须是稳定的 slug —— 一旦有人改回随机 ID，
// 「用户改过名的内置行」下次启动就会被当成孤儿删掉，这条先钉住。
func TestBuiltInRolePresetDeclaration(t *testing.T) {
	declared := BuiltInRolePresets()
	if len(declared) != 3 {
		t.Fatalf("内置预设数量=%d, 期望 3（%v）", len(declared), presetNamesOf(declared))
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	order := map[int]bool{}
	for _, p := range declared {
		if !strings.HasPrefix(p.ID, "rp-") {
			t.Fatalf("内置预设 %q 的 ID=%q 不是固定 slug：对齐式播种靠 ID 认身份，随机 ID 会误删用户编辑过的行", p.Name, p.ID)
		}
		if ids[p.ID] || names[p.Name] {
			t.Fatalf("内置预设 ID 或名称重复: %+v", declared)
		}
		ids[p.ID] = true
		names[p.Name] = true
		if order[p.SortOrder] {
			t.Fatalf("sort_order 重复: %d", p.SortOrder)
		}
		order[p.SortOrder] = true
		if !p.BuiltIn {
			t.Fatalf("内置预设 %q 的 BuiltIn=false", p.Name)
		}
		if p.Name == "" || p.Role == "" || p.SystemPrompt == "" {
			t.Fatalf("内置预设 %q 有空字段: role=%q prompt=%q", p.Name, p.Role, p.SystemPrompt)
		}
		switch p.Mode {
		case "assistant", "plan", "ask":
		default:
			t.Fatalf("内置预设 %q 的 mode=%q 不在工作模式词表 assistant/plan/ask 内", p.Name, p.Mode)
		}
	}
	// 已退役的旧内置不许借尸还魂：名字一旦被撤回，它就只该出现在历史里。
	for _, gone := range []string{"数据分析助手", "文案创作专家", "代码审查员", "SQL 专家", "会议纪要助手"} {
		if names[gone] {
			t.Fatalf("旧内置预设 %q 又回到了种子里", gone)
		}
	}
}

// TestBuiltInPresetWriteToolsNeedWritableMode 钉住「预设自相矛盾」这类缺陷：
// ask/plan 在运行期是只读模式（agent/services 的 ReadOnlyTools 把这两个 mode 映射到
// PolicyReadOnly），白名单只能收窄不能放宽——mode 砍掉的写类工具，DefaultTools 里
// 勾了也不会下发给模型。开发员曾因此拿着一份「有 write_file」的清单却只见到 26 个
// 只读工具，回复「我无法直接写入文件」。
func TestBuiltInPresetWriteToolsNeedWritableMode(t *testing.T) {
	writable := map[string]bool{
		"write_file": true, "create_files": true, "create_dirs": true,
		"search_replace": true, "run_terminal_cmd": true,
	}
	for _, p := range BuiltInRolePresets() {
		var wants []string
		for _, name := range p.DefaultTools {
			if writable[name] {
				wants = append(wants, name)
			}
		}
		if len(wants) == 0 {
			continue
		}
		if p.Mode == "ask" || p.Mode == "plan" {
			t.Fatalf("内置预设 %q 的 mode=%q 是只读模式，却勾了写类工具 %v：运行期这些工具全被过滤，模型只会答复「无法写入文件」",
				p.Name, p.Mode, wants)
		}
	}
}

func presetNamesOf(list []services.RolePreset) []string {
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.Name)
	}
	return out
}

// TestEnsureBuiltInsSeedsDeclaredOnFreshDB 新库第一次播种：恰好声明的那三个，顺序按 sort_order。
func TestEnsureBuiltInsSeedsDeclaredOnFreshDB(t *testing.T) {
	d := newPresetTestDao(t)
	d.EnsureBuiltIns()
	declared := BuiltInRolePresets()
	got := presetNames(t, d)
	if want := presetNamesOf(declared); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("播种结果=%v, 期望按序 %v", got, want)
	}
	for _, p := range declared {
		row, err := d.FindByID(p.ID)
		if err != nil || row == nil {
			t.Fatalf("内置预设 %q(%s) 未落库: %v", p.Name, p.ID, err)
		}
		if row.Mode != p.Mode || row.Role != p.Role || row.SystemPrompt != p.SystemPrompt {
			t.Fatalf("内置预设 %q 落库内容与声明不符: mode=%q role=%q", p.Name, row.Mode, row.Role)
		}
		if !row.BuiltIn {
			t.Fatalf("内置预设 %q 落库后 built_in=0，用户将能在界面上删掉它", p.Name)
		}
		// 默认工具整串比对：INSERT 的占位符与列序错一位时，最先丢的就是这一列（它是最后一个文本列）。
		if got, want := strings.Join(row.DefaultTools, "|"), strings.Join(p.DefaultTools, "|"); got != want {
			t.Fatalf("内置预设 %q 的默认工具落库为 [%s]，声明是 [%s]", p.Name, got, want)
		}
	}
}

// TestEnsureBuiltInsIsIdempotent 跑两次不留痕：行数不涨、ID 不变、created_at 不变。
// created_at 那条是防「先全删再全插」的偷懒实现 —— 那样每次重启都换一批 ID，
// 用户在别的表里引用到的预设 id 会一夜之间失效。
func TestEnsureBuiltInsIsIdempotent(t *testing.T) {
	d := newPresetTestDao(t)
	d.EnsureBuiltIns()
	first, _ := d.List()
	d.EnsureBuiltIns()
	d.EnsureBuiltIns()
	second, _ := d.List()
	if len(second) != len(first) {
		t.Fatalf("重复播种后行数 %d → %d", len(first), len(second))
	}
	for i := range first {
		if first[i].ID != second[i].ID || first[i].CreatedAt != second[i].CreatedAt {
			t.Fatalf("重复播种改写了已有行: %s(%d) → %s(%d)，播种必须是「只补缺」",
				first[i].ID, first[i].CreatedAt, second[i].ID, second[i].CreatedAt)
		}
	}
}

// TestEnsureBuiltInsRetiresOldBuiltIns 存量库升级：上一版随机 ID 的内置行要下掉。
func TestEnsureBuiltInsRetiresOldBuiltIns(t *testing.T) {
	d := newPresetTestDao(t)
	legacy := []string{"数据分析助手", "文案创作专家", "代码审查员", "SQL 专家", "会议纪要助手"}
	for i, n := range legacy {
		if _, err := d.Create(&services.RolePreset{
			Name: n, Role: "旧", SystemPrompt: "旧种子", Mode: "assistant", SortOrder: i, BuiltIn: true,
		}); err != nil {
			t.Fatalf("造旧内置行失败: %v", err)
		}
	}
	d.EnsureBuiltIns()
	for _, n := range legacy {
		for _, got := range presetNames(t, d) {
			if got == n {
				t.Fatalf("旧内置 %q 没被下掉，界面上它将永远删不掉（内置行不许删）", n)
			}
		}
	}
	if presetCount(t, d) != 3 {
		t.Fatalf("下掉旧内置后行数应为 3: %v", presetNames(t, d))
	}
}

// TestEnsureBuiltInsKeepsUserPresets 对齐只碰内置行：用户自建的预设一行都不许动。
func TestEnsureBuiltInsKeepsUserPresets(t *testing.T) {
	d := newPresetTestDao(t)
	mine, err := d.Create(&services.RolePreset{Name: "我自己的写手", Role: "写作", Mode: "ask", BuiltIn: false})
	if err != nil {
		t.Fatalf("创建自建预设失败: %v", err)
	}
	legacyBuiltIn, err := d.Create(&services.RolePreset{Name: "代码审查员", Role: "旧", Mode: "plan", BuiltIn: true})
	if err != nil {
		t.Fatalf("造旧内置行失败: %v", err)
	}
	d.EnsureBuiltIns()
	got, _ := d.FindByID(mine.ID)
	if got == nil {
		t.Fatalf("用户自建预设被播种删掉了: %s", mine.ID)
	}
	if _, err := d.FindByID(legacyBuiltIn.ID); err != nil {
		t.Fatalf("查旧内置行失败: %v", err)
	}
	d.EnsureBuiltIns()
	again, _ := d.FindByID(legacyBuiltIn.ID)
	if again != nil {
		t.Fatalf("旧内置行 %s 在第二次播种后复活", legacyBuiltIn.ID)
	}
}

// TestEnsureBuiltInsNeverOverwritesUserEdits 用户改过的内置行要留住他的编辑。
// 这是「对齐式播种」相对老写法唯一新增的风险：既然每次启动都跑，那它一旦顺手 UPDATE，
// 就等于用户每重启一次，自己的人设被默认值冲掉一次。
func TestEnsureBuiltInsNeverOverwritesUserEdits(t *testing.T) {
	d := newPresetTestDao(t)
	d.EnsureBuiltIns()
	decl := BuiltInRolePresets()
	row, err := d.FindByID(decl[1].ID)
	if err != nil || row == nil {
		t.Fatalf("取内置预设失败: %v", err)
	}
	row.Name = "我们组的开发"
	row.SystemPrompt = "只改这个仓库的 Go 代码。"
	row.Mode = "ask"
	if _, err := d.Update(row); err != nil {
		t.Fatalf("编辑内置预设失败: %v", err)
	}
	d.EnsureBuiltIns()
	after, _ := d.FindByID(decl[1].ID)
	if after == nil {
		t.Fatalf("用户改过名的内置行被当成孤儿删了 —— 内置身份只能靠 ID 认，不能靠名字")
	}
	if after.Name != "我们组的开发" || after.SystemPrompt != "只改这个仓库的 Go 代码。" || after.Mode != "ask" {
		t.Fatalf("播种把用户编辑冲回默认值: name=%q mode=%q", after.Name, after.Mode)
	}
	if names := presetNames(t, d); len(names) != 3 {
		t.Fatalf("改过名的内置行被冲掉后又插了一条默认值，行数=%d: %v", len(names), names)
	}
}

// TestEnsureBuiltInsYieldsToSameNameUserPreset name 列是 UNIQUE：用户已经自建了同名预设时，
// 播种必须让路（不报错、不重复插），而不是每次启动往库里塞一条唯一约束冲突。
func TestEnsureBuiltInsYieldsToSameNameUserPreset(t *testing.T) {
	d := newPresetTestDao(t)
	decl := BuiltInRolePresets()
	mine, err := d.Create(&services.RolePreset{
		Name: decl[1].Name, Role: "自建", SystemPrompt: "我自己写的开发员", Mode: "assistant", BuiltIn: false,
	})
	if err != nil {
		t.Fatalf("创建同名自建预设失败: %v", err)
	}
	d.EnsureBuiltIns()
	if row, _ := d.FindByID(mine.ID); row == nil {
		t.Fatalf("播种顶掉了用户的同名自建预设")
	} else if row.BuiltIn {
		t.Fatalf("用户的自建预设被改写成了内置（他将无法删除自己建的那条）")
	} else if row.Role != "自建" {
		t.Fatalf("用户的自建预设内容被动了: role=%q", row.Role)
	}
	// 另外两个照常补上，撞名的这一个缺席即可。
	if row, _ := d.FindByID(decl[0].ID); row == nil {
		t.Fatalf("未撞名的内置预设 %q 没补上", decl[0].Name)
	}
	if row, _ := d.FindByID(decl[1].ID); row != nil {
		t.Fatalf("与用户自建预设撞名的种子仍然插进去了，列表里出现两个 %q", decl[1].Name)
	}
	// 第二次跑不炸：撞名是稳定状态，不是每次启动都要重试一遍失败的 INSERT。
	d.EnsureBuiltIns()
	if n := presetCount(t, d); n != 3 {
		t.Fatalf("撞名让每次播种都改变行数: 现有 %d 行 %v", n, presetNames(t, d))
	}
}

// TestEnsureBuiltInsUsesStableIDs 内置行的 ID 必须就是声明里那个 slug。
// 随机 ID 会让「这条是不是内置」只能靠名字判断，用户改一次名就断。
func TestEnsureBuiltInsUsesStableIDs(t *testing.T) {
	d := newPresetTestDao(t)
	d.EnsureBuiltIns()
	for _, p := range BuiltInRolePresets() {
		var id string
		if e := d.ds.Exec(func(db *sql.DB) error {
			return db.QueryRow("SELECT id FROM role_presets WHERE name=?", p.Name).Scan(&id)
		}); e != nil {
			t.Fatalf("按名字查内置行失败: %v", e)
		}
		if id != p.ID {
			t.Fatalf("内置预设 %q 的落库 ID=%q, 期望声明里的 %q", p.Name, id, p.ID)
		}
	}
}

// TestEnsureBuiltInsDoesNotResurrectDeletedBuiltIn 反证：删除走的还是那条「内置不许删」的闸门，
// 对齐式播种不能顺手把 Delete 的守卫拆了。
func TestEnsureBuiltInsDoesNotResurrectDeletedBuiltIn(t *testing.T) {
	d := newPresetTestDao(t)
	d.EnsureBuiltIns()
	decl := BuiltInRolePresets()
	if err := d.Delete(decl[0].ID); err == nil || !strings.Contains(err.Error(), "内置预设不允许删除") {
		t.Fatalf("删除内置预设应被拒绝，got %v", err)
	}
	// 用户自建的那条仍然能删。
	mine, err := d.Create(&services.RolePreset{Name: "临时", Mode: "ask", BuiltIn: false, ID: common.IDOf("rp")})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if err := d.Delete(mine.ID); err != nil {
		t.Fatalf("删除自建预设失败: %v", err)
	}
}

// TestDefaultToolsKeepUnlimitedApartFromEmpty 「不限制」和「限制但一个都没勾」是两种业务状态，
// 过一遍库之后还必须分得开。并成一种的后果是不可见的：把 null 写成 "[]"，套该预设的员工
// 突然一个工具都调不动；把 "[]" 读成 null，用户精心勾出的零工具角色变成了全工具角色。
func TestDefaultToolsKeepUnlimitedApartFromEmpty(t *testing.T) {
	d := newPresetTestDao(t)

	unlimited, err := d.Create(&services.RolePreset{Name: "不限制", Mode: "assistant"})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	listed, err := d.Create(&services.RolePreset{
		Name: "只用只读", Mode: "assistant", DefaultTools: []string{"read_file", "grep"},
	})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	empty, err := d.Create(&services.RolePreset{Name: "零工具", Mode: "assistant", DefaultTools: []string{}})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	gotU, err := d.FindByID(unlimited.ID)
	if err != nil || gotU == nil {
		t.Fatalf("取「不限制」行失败: %v", err)
	}
	if gotU.DefaultTools != nil {
		t.Fatalf("nil 过库后变成了 %#v：两态被并成一种", gotU.DefaultTools)
	}
	gotL, _ := d.FindByID(listed.ID)
	if len(gotL.DefaultTools) != 2 || gotL.DefaultTools[0] != "read_file" || gotL.DefaultTools[1] != "grep" {
		t.Fatalf("默认工具名单过库变形: %#v", gotL.DefaultTools)
	}
	gotE, _ := d.FindByID(empty.ID)
	if gotE.DefaultTools == nil {
		t.Fatalf("空名单被读成 nil（=不限制）：用户会得到一个全工具的角色")
	}
	if len(gotE.DefaultTools) != 0 {
		t.Fatalf("空名单过库长出了东西: %#v", gotE.DefaultTools)
	}

	// 撤回限制：Update 必须能把名单清回「不限制」，否则界面上取消勾选存不回去。
	gotL.DefaultTools = nil
	if _, err := d.Update(gotL); err != nil {
		t.Fatalf("Update 清空默认工具失败: %v", err)
	}
	after, _ := d.FindByID(listed.ID)
	if after.DefaultTools != nil {
		t.Fatalf("Update 传 nil 没清掉旧名单: %#v", after.DefaultTools)
	}

	// 库里的坏文本（手改过 / 半截写入）只能降级成「不限制」：多给工具比一个都不给更可恢复。
	if e := d.ds.Exec(func(db *sql.DB) error {
		_, e2 := db.Exec("UPDATE role_presets SET default_tools='not-json' WHERE id=?", empty.ID)
		return e2
	}); e != nil {
		t.Fatalf("写坏文本失败: %v", e)
	}
	bad, _ := d.FindByID(empty.ID)
	if bad.DefaultTools != nil {
		t.Fatalf("坏 JSON 被读成 %v，期望按「不限制」处理", bad.DefaultTools)
	}
}

// TestEnsureBuiltInsBackfillsDefaultToolsOnlyForEmptyColumn 一次性回填的边界。
//
// 升级上来的库里，内置行的 default_tools 是空串（这一列在内置行落地时还不存在），
// 不回填就永远显示「不限制」——而内置行删不掉，用户看到三条全是不限制也无从纠正。
// 回填的红线是它只能碰「这一列从来没被填过」的行：
//   - 用户在界面上勾了「限制但不选任何工具」→ 存 '[]' → 解码非 nil，不许冲；
//   - 用户改了内置行的名字/提示词但没动工具列 → 工具补上，人设一个字都不动。
func TestEnsureBuiltInsBackfillsDefaultToolsOnlyForEmptyColumn(t *testing.T) {
	d := newPresetTestDao(t)
	decl := BuiltInRolePresets()
	d.EnsureBuiltIns()

	// 造出「老库」形状：第一条内置行的工具列清空（等价于升级时那一列还没有值）。
	if _, e := d.FindByID(decl[0].ID); e != nil {
		t.Fatalf("内置行 %s 不在库里: %v", decl[0].ID, e)
	}
	surgery := func(id, text string) {
		t.Helper()
		if e := d.ds.Exec(func(db *sql.DB) error {
			_, e2 := db.Exec("UPDATE role_presets SET default_tools=? WHERE id=?", text, id)
			return e2
		}); e != nil {
			t.Fatalf("改写 %s 的工具列失败: %v", id, e)
		}
	}
	surgery(decl[0].ID, "")
	// 第二条模拟「用户主动勾了限制但一个工具都没选」：'[]' 不是空列，回填不能碰。
	surgery(decl[1].ID, "[]")
	// 第三条既是用户编辑过人设、又空着工具列：同时命中「要回填」和「不许冲人设」两条规则。
	edited, _ := d.FindByID(decl[2].ID)
	edited.Name = "我们组的智能体管理员"
	edited.SystemPrompt = "只准动 staging 环境的画布。"
	if _, err := d.Update(edited); err != nil {
		t.Fatalf("编辑内置行失败: %v", err)
	}
	surgery(decl[2].ID, "")

	d.EnsureBuiltIns()

	got, _ := d.FindByID(decl[0].ID)
	if got == nil {
		t.Fatal("回填把内置行弄丢了")
	}
	if want := strings.Join(decl[0].DefaultTools, ","); strings.Join(got.DefaultTools, ",") != want {
		t.Fatalf("空列没被回填：期望 %q 实际 %q", want, got.DefaultTools)
	}
	kept, _ := d.FindByID(decl[1].ID)
	if kept.DefaultTools == nil {
		t.Fatal("用户主动存的零工具（'[]'）被回填冲成了「不限制」：他会得到一个突然什么工具都能调的角色")
	}
	if len(kept.DefaultTools) != 0 {
		t.Fatalf("零工具行长出了工具: %q", kept.DefaultTools)
	}
	after, _ := d.FindByID(decl[2].ID)
	if after.Name != "我们组的智能体管理员" || after.SystemPrompt != "只准动 staging 环境的画布。" {
		t.Fatalf("回填顺手把用户编辑的人设冲回默认值: name=%q", after.Name)
	}
	if want := strings.Join(decl[2].DefaultTools, ","); strings.Join(after.DefaultTools, ",") != want {
		t.Fatalf("人设留住了但工具列没回填: %q", after.DefaultTools)
	}

	// 幂等：第二次跑一行都不该再变（回填是一次性的，不是每次启动的例行 UPDATE）。
	d.EnsureBuiltIns()
	if again, _ := d.FindByID(decl[1].ID); again.DefaultTools == nil || len(again.DefaultTools) != 0 {
		t.Fatalf("第二次播种改掉了零工具行: %q", again.DefaultTools)
	}
	if n := presetCount(t, d); n != 3 {
		t.Fatalf("播种改变了行数: %d %v", n, presetNames(t, d))
	}
}

// TestEnsureBuiltInsBackfillSkipsUserPresets 回填只认声明里的内置 ID：
// 用户自建的预设工具列是空的，说明他要的就是「不限制」。
func TestEnsureBuiltInsBackfillSkipsUserPresets(t *testing.T) {
	d := newPresetTestDao(t)
	mine, err := d.Create(&services.RolePreset{Name: "我的写手", Mode: "assistant"})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	d.EnsureBuiltIns()
	got, _ := d.FindByID(mine.ID)
	if got == nil {
		t.Fatal("自建预设被播种删掉了")
	}
	if got.DefaultTools != nil {
		t.Fatalf("自建预设的工具列被内置种子填上了: %q", got.DefaultTools)
	}
}
