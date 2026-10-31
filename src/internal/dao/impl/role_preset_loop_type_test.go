package impl

// 本文件守护 role_presets.loop_type 这一列的三件事：
//  1. 过库形状——空串（不表态）与 13 类字面值必须各归各，Update 还要能把类型清回不表态；
//  2. 内置行的对齐式播种——只补「这一列从来没被填过」的行，用户选过的一个字不动；
//  3. v18 一次性迁移——按名字补两张存量自建预设，且不越界去碰别的自建行。
//
// 为什么第 2、3 条要分开写：它们的写者不同、边界也不同。播种的铁律是「只碰 built_in=1」，
// 迁移偏偏要按名字碰自建行；一旦有人把两者合并（"都在播种里按名字补"），那条铁律就作废了，
// 连带后果是用户自建的每一个预设下次启动都可能被某个种子清单顶掉。

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// TestRolePresetLoopTypeRoundTripAndClear loop_type 的读写闭环。
//
// 「不表态」必须是空串而不是被某处顺手填成 standard：ToJSON 里那一格缺省成 standard，
// 前端就会显示「标准循环」，而它实际啥也没选。
func TestRolePresetLoopTypeRoundTripAndClear(t *testing.T) {
	d := newPresetTestDao(t)

	created, err := d.Create(&services.RolePreset{Name: "建议 e2e 的角色", Mode: "assistant", LoopType: loopdao.LoopTypeE2ETest})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	got, err := d.FindByID(created.ID)
	if err != nil || got == nil {
		t.Fatalf("取行失败: %v", err)
	}
	if got.LoopType != loopdao.LoopTypeE2ETest {
		t.Fatalf("loop_type 过库变形: %q", got.LoopType)
	}
	if got.ToJSON().StrOr("loopType", "") != loopdao.LoopTypeE2ETest {
		t.Fatalf("ToJSON 没带 loopType: %v", got.ToJSON().Get("loopType"))
	}

	// 清回不表态：Update 是全量更新，实体字段齐就该写得进空串。
	got.LoopType = ""
	if _, err := d.Update(got); err != nil {
		t.Fatalf("Update 清空 loop_type 失败: %v", err)
	}
	after, _ := d.FindByID(created.ID)
	if after.LoopType != "" {
		t.Fatalf("清不回不表态: %q", after.LoopType)
	}
	// 不表态那态在 JSON 里也要看得见（有键、值为空串），前端据此把下拉框停在「不表态」而不是猜。
	obj := after.ToJSON()
	if !obj.Has("loopType") || obj.Str("loopType") != "" {
		t.Fatalf("不表态应序列化成为空串的 loopType 键，实际=%v", obj.Get("loopType"))
	}

	// 清完之后还必须能改成另一类。只有「非空 → 空」这一半时，UPDATE 语句里那一列被写成常量 ""
	// 也能全绿（台账 R2 那格就是这么活下来的）：空串恰好既是「清回不表态」也是「没写进去」。
	after.LoopType = loopdao.LoopTypeReact
	if _, err := d.Update(after); err != nil {
		t.Fatalf("Update 改写 loop_type 失败: %v", err)
	}
	changed, _ := d.FindByID(created.ID)
	if changed.LoopType != loopdao.LoopTypeReact {
		t.Fatalf("Update 改成另一类没写进去：期望 %q 实际 %q（这一列在 UPDATE 里被抹平了）",
			loopdao.LoopTypeReact, changed.LoopType)
	}

	// 另一行完全没给这一列：库里 DEFAULT '' 必须读成空串。
	plain, err := d.Create(&services.RolePreset{Name: "没提画布的角色", Mode: "assistant"})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if p, _ := d.FindByID(plain.ID); p.LoopType != "" {
		t.Fatalf("未给 loop_type 的行被读成 %q（不该有隐式默认）", p.LoopType)
	}
}

// TestEnsureBuiltInsBackfillsLoopTypeOnlyForEmptyColumn 内置行的画布类型回填边界。
//
// 三条各守一个坑：空列要补上（内置行删不掉，不补就永远显示不表态）；
// 用户亲手选过的类型不许被种子顶掉；补类型不能顺手把人设冲回默认值。
func TestEnsureBuiltInsBackfillsLoopTypeOnlyForEmptyColumn(t *testing.T) {
	d := newPresetTestDao(t)
	decl := BuiltInRolePresets()
	d.EnsureBuiltIns()

	surgery := func(id, text string) {
		t.Helper()
		if e := d.ds.Exec(func(db *sql.DB) error {
			_, e2 := db.Exec("UPDATE role_presets SET loop_type=? WHERE id=?", text, id)
			return e2
		}); e != nil {
			t.Fatalf("改写 %s 的 loop_type 失败: %v", id, e)
		}
	}
	// 第一条造回「升级前」的形状：这一列还没有值。
	surgery(decl[0].ID, "")
	// 第二条模拟用户已在编辑里选过：种子必须让位。
	surgery(decl[1].ID, loopdao.LoopTypeSimple)
	// 第三条既被用户改过名、又空着类型：同时命中「要回填」与「不许冲人设」。
	edited, _ := d.FindByID(decl[2].ID)
	edited.Name = "我们组的管理员"
	if _, err := d.Update(edited); err != nil {
		t.Fatalf("编辑内置行失败: %v", err)
	}
	surgery(decl[2].ID, "")

	d.EnsureBuiltIns()

	got0, _ := d.FindByID(decl[0].ID)
	if got0.LoopType != decl[0].LoopType {
		t.Fatalf("空列没被回填：期望 %q 实际 %q", decl[0].LoopType, got0.LoopType)
	}
	got1, _ := d.FindByID(decl[1].ID)
	if got1.LoopType != loopdao.LoopTypeSimple {
		t.Fatalf("用户选过的类型被种子顶成了 %q", got1.LoopType)
	}
	got2, _ := d.FindByID(decl[2].ID)
	if got2.Name != "我们组的管理员" {
		t.Fatalf("回填类型时把用户改的名字冲回了默认值: %q", got2.Name)
	}
	if got2.LoopType != decl[2].LoopType {
		t.Fatalf("人设留住了但类型没回填: %q", got2.LoopType)
	}

	// 幂等：第二次跑一行都不该再变。
	d.EnsureBuiltIns()
	if again, _ := d.FindByID(decl[1].ID); again.LoopType != loopdao.LoopTypeSimple {
		t.Fatalf("第二次播种改掉了用户选过的类型: %q", again.LoopType)
	}
	// 种子声明本身必须每内置行都带类型：漏一条，上面那条「空列被补上」就退化成只测了第一行。
	for _, p := range decl {
		if p.LoopType == "" {
			t.Fatalf("内置预设 %s 没声明 LoopType（回填对它就是空操作，播种形状测不到）", p.Name)
		}
	}
}

// TestEnsureBuiltInsBackfillSkipsUserPresetLoopType 自建行的类型列不归播种管。
func TestEnsureBuiltInsBackfillSkipsUserPresetLoopType(t *testing.T) {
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
	if got.LoopType != "" {
		t.Fatalf("自建预设的类型列被内置种子填上了: %q", got.LoopType)
	}
}

// TestMigrateV18BackfillsNonBuiltInPresetsByName 一次性迁移只按名字补那两张，且只补空列。
//
// 这里刻意「造出存量库形状 → 关库 → 重开」，因为 migrateV18 是启动期跑的：
// 直接对新库断言等于什么都没测（那两张预设根本不在库里，命中 0 行）。
func TestMigrateV18BackfillsNonBuiltInPresetsByName(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "v18.db")

	ds, err := NewDataStore(dbPath)
	if err != nil {
		t.Fatalf("首次打开失败: %v", err)
	}
	d := NewRolePresetDao(ds)
	seed := func(name, loopType string, builtIn bool) {
		t.Helper()
		if _, e := d.Create(&services.RolePreset{
			Name: name, Mode: "assistant", BuiltIn: builtIn, LoopType: loopType,
		}); e != nil {
			t.Fatalf("造存量行 %s 失败: %v", name, e)
		}
	}
	seed("前端开发", "", false)                       // 存量库形状：这一列刚被 ensureColumn 补出来，全空
	seed("文档管理", "", false)                       // 同上
	seed("我的翻译", "", false)                       // 同名规则之外的自建行：迁移不该碰
	seed("前端开发副本", loopdao.LoopTypeSimple, false) // 用户已选过：哪怕名字像也不改（这里靠名字不命中）
	// 内置行不走这里（走播种），先确认迁移不会因为它而改动账面。
	seed("工作助手", "", true)
	ds.Close()

	// 重开 = 跑一遍 v18。
	ds2, err := NewDataStore(dbPath)
	if err != nil {
		t.Fatalf("重开失败: %v", err)
	}
	defer ds2.Close()
	d2 := NewRolePresetDao(ds2)
	list, err := d2.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := map[string]string{
		"前端开发":   loopdao.LoopTypeE2ETest,
		"文档管理":   loopdao.LoopTypeWordDoc,
		"我的翻译":   "",
		"前端开发副本": loopdao.LoopTypeSimple,
		"工作助手":   "", // 内置那三张的类型由播种管，迁移一条都不碰
	}
	seen := map[string]bool{}
	for _, p := range list {
		if w, ok := want[p.Name]; ok {
			seen[p.Name] = true
			if p.LoopType != w {
				t.Errorf("%s 的 loop_type 期望=%q 实际=%q", p.Name, w, p.LoopType)
			}
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("夹具行 %s 没进库里，这条判据是空的", name)
		}
	}

	// 幂等：再重开一次，已被填上的行不该再动（WHERE 里带着「这一列为空」那个条件）。
	ds2.Close()
	ds3, err := NewDataStore(dbPath)
	if err != nil {
		t.Fatalf("第三次打开失败: %v", err)
	}
	defer ds3.Close()
	again, _ := NewRolePresetDao(ds3).List()
	for _, p := range again {
		if w, ok := want[p.Name]; ok && p.LoopType != w {
			t.Errorf("二次启动改写了 %s：%q（期望仍是 %q）", p.Name, p.LoopType, w)
		}
	}

	// 到这里只证明了「该补的补上了、补过的不再动」。v18 那句 WHERE 上挂着两条边界，
	// 而上面那批夹具恰好同时落在两条边界之内，于是去掉任一条条件的变异都能存活（台账 B1/B2）。
	// 这里刻意再造出两个「迁移不该越界」的形状：
	//   - 一张自建行被用户后来自己选成了别的类型 → 「这一列从来没被填过」那条必须拦住它；
	//   - 一张同名行被标成内置且清空类型 → 「只碰 built_in=0」那条必须拦住它（内置归播种管）。
	// 两步都用裸 UPDATE 造：它们要的是「升级后 / 用户操作后」的库形状，不是本族代码的行为。
	mark := func(stmt string, args ...any) {
		t.Helper()
		if e := ds3.Exec(func(db *sql.DB) error {
			_, e2 := db.Exec(stmt, args...)
			return e2
		}); e != nil {
			t.Fatalf("造越界形状失败: %v", e)
		}
	}
	mark("UPDATE role_presets SET loop_type=? WHERE name=?", loopdao.LoopTypeReact, "前端开发")
	mark("UPDATE role_presets SET built_in=1, loop_type='' WHERE name=?", "文档管理")
	ds3.Close()

	// 第四次打开 = 又跑一遍 v18。回填表里那两条名字若被改掉，这一跑就什么都量不到，先自证夹具不空。
	backfill := map[string]bool{}
	for _, e := range v18PresetLoopTypeBackfill {
		backfill[e.name] = true
	}
	if !backfill["前端开发"] || !backfill["文档管理"] {
		t.Fatal("夹具退化：回填表已不含这两张名字，这两条越界判据抓不到任何东西")
	}
	ds4, err := NewDataStore(dbPath)
	if err != nil {
		t.Fatalf("第四次打开失败: %v", err)
	}
	defer ds4.Close()
	bounded, _ := NewRolePresetDao(ds4).List()
	for _, p := range bounded {
		switch p.Name {
		case "前端开发":
			if p.LoopType != loopdao.LoopTypeReact {
				t.Errorf("用户后来自己选过的类型被 v18 按名字冲成了 %q（WHERE 里少了「这一列仍为空」那条）", p.LoopType)
			}
		case "文档管理":
			if p.LoopType != "" {
				t.Errorf("内置行被 v18 填上了类型 %q（迁移越界：内置那三张的类型只由播种写）", p.LoopType)
			}
		}
	}
}
