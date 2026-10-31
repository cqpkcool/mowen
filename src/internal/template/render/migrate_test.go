package render

// migrate_test.go：模板库改址与「出厂件搬家」这两条一次搬迁的测试（2026-10-24 真搬家那一批）。
//
// 搬迁族的形状全是「一次跑完、跑错就丢原件」，所以这一族每条各挡一种静默：
//  1. 出厂件没搬进 内置/ 那一层 ⇒ 库根留一份**读不出来的影子**（列举列得出、读按 id 走读到别的）；
//  2. 搬家排在了补释放之后 ⇒ 用户改过的那一版被降格成 classic-2，他眼里的失效是「我改的经典版
//     自己变回出厂的了」——那是唯一一份原件，且没有任何回执；
//  3. 旧址里一份叫 classic 的模板落成裸名 ⇒ 它冒充「经典」并白享受「不可删不可移」；
//  4. 配套数据 .json 没跟着模板走 ⇒ 新那一行标着「没有配套数据」，预览回落到写死样例；
//  5. 幂等没守住 ⇒ 每次启动都重跑一遍 rename，第二趟会把已搬好的那份再搬一次（或改名叠成 -2）。
//
// 刻意都从**盘上的旧形状**起步（直接 WriteFile 到库根），而不是走 SaveUserTemplate：
// 后者已经按 templateRel 落进 内置/，用它造不出「存量机器上那份躺在库根」这一台机器真正的起点。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wr 往一个相对库根的落点写字节（中间目录自己建）。
func wr(t *testing.T, baseDir, rel, content string) {
	t.Helper()
	p := filepath.Join(baseDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("建 %s 的父目录失败：%v", rel, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("写 %s 失败：%v", rel, err)
	}
}

// rd 读一个相对库根的落点；不存在时返回 ""（调用方按「该在的地方有内容」判，不该在这里Fatal）。
func rd(t *testing.T, baseDir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(baseDir, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	return string(b)
}

// gone 那个位置盘上确实没有东西。
func gone(t *testing.T, baseDir, rel string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(baseDir, filepath.FromSlash(rel)))
	return os.IsNotExist(err)
}

// lib 模板库那一层的绝对路径（<数据根>/template/），搬迁那几条的起点都写在这一层之下。
func lib(root string) string { return libraryDir(root) }

// TestMoveBuiltinsIntoGroupDirMovesPairAndIsIdempotent 存量机器那个起点：库根躺着一枚改过的
// classic.html（还带配套数据），搬完之后它必须在 内置/ 那一层、内容一个字节没变、源不留残骸，
// 且再跑一趟什么都不动（幂等）。
func TestMoveBuiltinsIntoGroupDirMovesPairAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	wr(t, lib(root), "classic.html", "<b>我改过的经典</b>")
	wr(t, lib(root), "classic.json", `{"basic":{"name":"张三"}}`)
	// 用户自己的一份与一枚目录：这一趟只认出厂名单里那几个裸名，别的连门都不该碰。
	wr(t, lib(root), "我的简历.html", "<b>我的</b>")
	wr(t, lib(root), "我的简历.json", `{"basic":{"name":"李四"}}`)

	moved, err := moveBuiltinsIntoGroupDir(root)
	if err != nil {
		t.Fatalf("搬家失败：%v", err)
	}
	if len(moved) != 1 || moved[0] != "classic" {
		t.Errorf("该只搬动 classic 这一枚，实际：%v", moved)
	}
	g := filepath.Join(lib(root), BuiltinDirName)
	if got := rd(t, g, "classic.html"); got != "<b>我改过的经典</b>" {
		t.Errorf("内置/ 那一层读到的不是用户改过的那一版：%q", got)
	}
	// 配套数据成对走（口径 3）：只搬模板不搬数据，新一行会标着「没有配套数据」。
	if got := rd(t, g, "classic.json"); got == "" {
		t.Error("classic.json 没跟着搬进 内置/（留在库根就是孤儿，且新那一行读不出配套数据）")
	}
	if !gone(t, lib(root), "classic.html") || !gone(t, lib(root), "classic.json") {
		t.Error("库根那一份还在：它是一枚列举列得出、按 id 读不到的影子（masquerade）")
	}
	if rd(t, lib(root), "我的简历.html") == "" {
		t.Error("用户自己的模板被动了：这一趟只认出厂名单")
	}
	// 第二趟：什么都没有，也不报错（每次启动都会跑到这里）。
	again, err := moveBuiltinsIntoGroupDir(root)
	if err != nil {
		t.Fatalf("第二趟不该报错：%v", err)
	}
	if len(again) != 0 {
		t.Errorf("第二趟该一份都不动，实际动了：%v", again)
	}
	if gone(t, g, "classic.html") {
		t.Error("第二趟把已搬好的那份又搬走/改名了（幂等没守住，树里会多出一枚 classic-2）")
	}
	// 搬完之后按裸 id 读得出的正是那一枚（templateRel 那一条别名腿与落点闭环）。
	b, err := TemplateBytes(root, "classic")
	if err != nil || !strings.Contains(string(b), "我改过的经典") {
		t.Errorf("按裸 id 读不回搬好的那一份：err=%v bytes=%q", err, b)
	}
}

// TestMoveBuiltinsDemotesLooseShadowWhenGroupSlotTaken 两种到达顺序都不留影子：
// 内置/ 那一位已经被占（出厂件已补好），而库根还躺着一枚同名 classic ⇒ **输的是库根那一份**：
// 它顺延改名留在库根、降格成一枚普通用户模板，绝不覆盖那一层里已经站着的那一枚。
func TestMoveBuiltinsDemotesLooseShadowWhenGroupSlotTaken(t *testing.T) {
	root := t.TempDir()
	// 起点：那一层已有一枚出厂 classic，库根另有一份同名的（手放过、或旧版本残留）。
	wr(t, lib(root), BuiltinDirName+"/classic.html", "<b>出厂版</b>")
	wr(t, lib(root), "classic.html", "<b>库根那一份影子</b>")
	wr(t, lib(root), "classic.json", `{"basic":{"name":"影子数据"}}`)

	moved, err := moveBuiltinsIntoGroupDir(root)
	if err != nil {
		t.Fatalf("搬家失败：%v", err)
	}
	if len(moved) != 1 || moved[0] != "classic-2" {
		t.Errorf("库根那一份该被降格成 classic-2 留在库根，实际：%v", moved)
	}
	if got := rd(t, lib(root), BuiltinDirName+"/classic.html"); got != "<b>出厂版</b>" {
		t.Errorf("那一层已经站着的那一枚被覆盖了：%q（口径「绝不覆盖」破）", got)
	}
	if got := rd(t, lib(root), "classic-2.html"); got != "<b>库根那一份影子</b>" {
		t.Errorf("降格那一份内容没保住：%q（搬丢了）", got)
	}
	// 数据用**同一个新主干**（口径 3）：改了模板名不改数据名，那份数据就挂到别人名下。
	if got := rd(t, lib(root), "classic-2.json"); got == "" {
		t.Error("classic-2.json 没跟着改名：配套数据串台到 classic 名下")
	}
	if !gone(t, lib(root), "classic.html") {
		t.Error("裸名影子还在库根")
	}
}

// TestReleaseBuiltinMovesBeforeFilling 承重顺序那把刀：**先搬家、再补缺**。
// 起点是存量机器上「用户改过的 classic 还躺在库根」，跑一次释放之后 内置/ 那一枚必须是他那一版。
// 顺序反了（先补再搬）这一条就会红：那一层先拿到出厂字节，用户那一份随后被降格成 classic-2，
// 而他看到的只有「我改的经典版自己变回出厂的了」。
func TestReleaseBuiltinMovesBeforeFilling(t *testing.T) {
	root := t.TempDir()
	wr(t, lib(root), "classic.html", "<b>我改过的经典</b>")

	released, err := ReleaseBuiltinTemplates(root)
	if err != nil {
		t.Fatalf("释放失败：%v", err)
	}
	for _, id := range released {
		if id == "classic" {
			t.Error("classic 被记成「这次新建的」：那一层里站着的是搬家搬过去的用户那一份，不是新建的")
		}
	}
	if got := rd(t, lib(root), BuiltinDirName+"/classic.html"); got != "<b>我改过的经典</b>" {
		t.Errorf("内置/ 那一枚 classic 不是用户改过的那一版：%q（先补后搬才会这样）", got)
	}
	// 其余 8 枚照旧补齐，且落在同一层。
	for _, id := range BuiltinIDs() {
		if id == "classic" {
			continue
		}
		if got := rd(t, lib(root), BuiltinDirName+"/"+id+".html"); got == "" {
			t.Errorf("%s 没释放进 内置/ 那一层", id)
		}
	}
	if !gone(t, lib(root), "classic.html") {
		t.Error("库根还留着一枚裸名 classic（影子）")
	}
}

// TestMigrateLegacyRefusesBuiltinNames 旧址搬迁撞出厂裸名：落成**品名**，不占住裸名那一格。
// 这一条钉的是 freeStem 里那句「裸名撞上进出厂名单就算被占」——它比的不是库根那个位置有没有文件
// （真搬家之后那里是空的），按盘比就会放行一枚 classic.html 进库根，从此读不出来还冒充「经典」。
func TestMigrateLegacyRefusesBuiltinNames(t *testing.T) {
	root := t.TempDir()
	// 释放先跑（调用方那一条顺序），于是 内置/ 有出厂 classic，库根是空的。
	if _, err := ReleaseBuiltinTemplates(root); err != nil {
		t.Fatalf("释放失败：%v", err)
	}
	factory := rd(t, lib(root), BuiltinDirName+"/classic.html")
	if factory == "" {
		t.Fatal("前置没做好：内置/ 那一层的出厂 classic 不在")
	}
	worker := t.TempDir()
	wr(t, worker, "resume-templates/classic.html", "<b>别人的经典</b>")
	wr(t, worker, "resume-templates/classic.json", `{"basic":{"name":"王五"}}`)
	wr(t, worker, "resume-templates/我的简历.html", "<b>我的</b>")

	moved, err := MigrateResumeTemplates(root, []string{worker})
	if err != nil {
		t.Fatalf("搬迁失败：%v", err)
	}
	if !strings.Contains(strings.Join(moved, ","), "classic-2") {
		t.Errorf("旧址那枚 classic 该落成 classic-2，实际：%v", moved)
	}
	if !gone(t, lib(root), "classic.html") {
		t.Error("库根出现了裸名 classic：它冒充出厂件，而 templateRel 根本读不到它")
	}
	if got := rd(t, lib(root), "classic-2.html"); got != "<b>别人的经典</b>" {
		t.Errorf("classic-2.html 内容不对：%q", got)
	}
	if rd(t, lib(root), "classic-2.json") == "" {
		t.Error("配套数据没跟着改名（串台到 classic 名下）")
	}
	if gone(t, lib(root), "我的简历.html") {
		t.Error("不撞名的那份该原样搬进来")
	}
	if got := rd(t, lib(root), BuiltinDirName+"/classic.html"); got != factory {
		t.Error("出厂那一枚被动了（搬迁绝不覆盖）")
	}
}

// TestMigrateResumeTemplatesNoLegacyIsSilent 没有旧库是最常见的情况（新装），不该报成错，
// 也不该在盘上凭空建出一层 template/内置/ 之外的东西。
func TestMigrateResumeTemplatesNoLegacyIsSilent(t *testing.T) {
	root := t.TempDir()
	moved, err := MigrateResumeTemplates(root, []string{filepath.Join(root, "没这个目录")})
	if err != nil {
		t.Errorf("没有旧库本该静默通过，实际报错：%v", err)
	}
	if len(moved) != 0 {
		t.Errorf("没有旧库不该搬出任何东西：%v", moved)
	}
	if _, err := MigrateResumeTemplates("", nil); err == nil {
		t.Error("没有数据根时报错才对（否则会往进程 cwd 猜一处库）")
	}
}

// TestTemplateRelAndIdAreTheOnlyAliasLeg 那条别名腿只有一处，且两种写法指的是同一枚：
// 裸 id ⇄ 内置/ 那一层。这一条是给「第二把尺」上锁的——任何一处自己拼 "内置/" 都会在这里露出来。
func TestTemplateRelAndIdAreTheOnlyAliasLeg(t *testing.T) {
	cases := []struct{ id, wantRel string }{
		{"classic", BuiltinDirName + "/classic"},
		{"我的简历", "我的简历"},
		{"常用/classic", "常用/classic"}, // 别的层里的同名件不是出厂身份，不认这条别名
	}
	for _, c := range cases {
		if got := templateRel(c.id); got != c.wantRel {
			t.Errorf("templateRel(%q)=%q，要 %q", c.id, got, c.wantRel)
		}
		// 往返：盘上那条路径换算回 id，再拼一次路径应当同一条。
		back := idOfTemplateRel(c.wantRel)
		if templateRel(back) != c.wantRel && back != c.id {
			t.Errorf("%q → id %q 之后拼不回原路径", c.wantRel, back)
		}
	}
	// 两种写法都该被那两条闸认成出厂件（只认裸名的话，前端交回 内置/classic 就是旁路）。
	for _, w := range []string{"classic", BuiltinDirName + "/classic"} {
		if !IsBuiltinSlot(w) {
			t.Errorf("%q 该被认成出厂件（不可删不可移）", w)
		}
	}
	if IsBuiltinSlot("常用/classic") {
		t.Error("别的层里那枚同名的 classic 是用户的东西，不该被挡")
	}

	// 配套数据与模板共用同一条腿：否则表现是「模板搬到 内置/ 了，数据还留在库根」。
	root := t.TempDir()
	if _, err := SaveUserTemplate(root, "classic", "<b>x</b>"); err != nil {
		t.Fatalf("改出厂件失败：%v", err)
	}
	if err := SaveUserData(root, "classic", []byte(`{"basic":{"name":"甲"}}`)); err != nil {
		t.Fatalf("存配套数据失败：%v", err)
	}
	if gone(t, lib(root), BuiltinDirName+"/classic.json") {
		t.Errorf("配套数据没落在 内置/ 那一层，实际落在：%q", rd(t, lib(root), "classic.json"))
	}
	if !HasUserData(root, "classic") || !HasUserData(root, BuiltinDirName+"/classic") {
		t.Error("两种写法都该读得出「这份有配套数据」")
	}
}
