package render

// tree_test.go：模板库树形结构的测试（2026-10-24 模板库从平表改树，同日出厂件改落盘）。
//
// 这一族要钉的是「id 现在是一条路径、而出厂那 9 份也是盘上的真文件」之后最容易漂的几件事：
//  1. 净化必须**逐段**进行，且穿越（`..`）要被丢段而不是被洗成一个合法但走样的名字；
//  2. 树形列举的层级与「出厂那一族钉在树顶」的形状（出厂身份只看 内置/ 那一层，
//     别的层里同名的 classic 是一份用户模板，该能删、该能移），以及出厂行那**两枚坐标**
//     （ID＝裸名 classic 进 theme、Path＝内置/classic 给前缀算术）各就各位；
//  3. 删目录连内容一起删（用户选定的口径），且删的是库内那一处、不是别的目录；
//  4. 释放只补缺失、**绝不覆盖**（改过的版式被重启冲回出厂值＝偷偷吃用户的编辑）；
//  5. 移动是一次真 rename：配套数据必须跟着走，出厂那枚与目标撞名两种都必须报死。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tplTreeShape 把一棵树压成一行可读的形状串，便于整棵比对：
// `dir:a[dir:b[tpl:x]|tpl:y]`。目录在前、模板在后由被测代码保证，这里只照实描出来。
func tplTreeShape(ns []TplNode) string {
	parts := make([]string, 0, len(ns))
	for _, n := range ns {
		if n.Type == tplNodeDir {
			inner := ""
			if len(n.Children) > 0 {
				inner = "[" + tplTreeShape(n.Children) + "]"
			}
			// 目录也带出厂身份：库根那枚「内置」是出厂 9 份的居所，它钉在树顶与那 9 枚钉在同一处
			// 是同一件事，串里不区分就看不出「这一层被钉住」这条判据到底有没有生效。
			tagDir := "dir:"
			if n.Builtin {
				tagDir = "bdir:"
			}
			parts = append(parts, tagDir+n.Name+inner)
			continue
		}
		tag := "tpl:"
		if n.Builtin {
			tag = "builtin:"
		}
		parts = append(parts, tag+n.Name)
	}
	return strings.Join(parts, "|")
}

func TestSafeUserTemplateIDKeepsPathSegments(t *testing.T) {
	cases := []struct{ in, want string }{
		{"我的模板", "我的模板"},
		{"a/我的模板", "a/我的模板"},
		{"a/b/我的模板", "a/b/我的模板"},
		// 反斜杠当分隔符：Windows 上粘进来的路径不该整段变成一个名字。
		{`a\b`, "a/b"},
		// 前导斜杠按相对处理（id 只能是库内相对路径）。
		{"/a/b", "a/b"},
		// 末段剥扩展名；中间段是目录名，不许剥。
		{"a.html/b", "a.html/b"},
		{"a/b.html", "a/b"},
		{"a/b.HTML", "a/b"},
		// 穿越：丢掉 `..` 那一段，而不是把它洗成一个合法名字。
		{"a/../../etc/passwd", "a/etc/passwd"},
		{"../逃出去", "逃出去"},
		// 空段（连续斜杠、纯空白）丢掉。
		{"a//b", "a/b"},
		{"  a  /  b  ", "a/b"},
	}
	for _, c := range cases {
		if got := safeUserTemplateID(c.in); got != c.want {
			t.Errorf("safeUserTemplateID(%q)=%q，要 %q", c.in, got, c.want)
		}
	}
}

func TestSafeUserTemplateIDRejectsReservedAndEmpty(t *testing.T) {
	// Windows 保留设备名：建出来的「目录」打不开也删不掉，必须被挡掉（回落到代名）。
	for _, bad := range []string{"CON", "con.html", "NUL", "COM1"} {
		got := safeUserTemplateID(bad)
		if got == bad {
			t.Errorf("保留名没被挡掉：%q → %q", bad, got)
		}
		if strings.Contains(got, "/") {
			t.Errorf("保留名回落的代名不该带路径：%q → %q", bad, got)
		}
	}
	// 全空输入也要有个名字（落盘要有个去处），且不能是空串。
	if got := safeUserTemplateID("   "); got == "" {
		t.Error("全空输入回落实为空串")
	}
	if got := safeUserTemplateID("..."); got == "" {
		t.Error("纯点输入回落实为空串")
	}
}

func TestListTemplateTreeIsNested(t *testing.T) {
	root := t.TempDir()
	// 盘上：a/（含 b/ 与 y.html）、a/b/x.html（带配套数据）、根层 z.html
	for _, p := range []string{"a/b/x", "a/y", "z"} {
		if _, err := SaveUserTemplate(root, p, "<b>{{.Basic.Name}}</b>"); err != nil {
			t.Fatalf("存 %s 失败：%v", p, err)
		}
	}
	if err := SaveUserData(root, "a/b/x", []byte(`{"basic":{"name":"张三"}}`)); err != nil {
		t.Fatalf("存配套数据失败：%v", err)
	}

	tree := ListTemplateTree(root)
	// 这一条夹具**没有**跑释放，所以库里只有用户那三份：列树这一趟不许有写（文件头口径 2），
	// 出厂那 9 枚不在盘上就不该凭空出现一行。
	if got, want := tplTreeShape(tree), "dir:a[dir:b[tpl:x]|tpl:y]|tpl:z"; !strings.Contains(got, want) {
		t.Fatalf("树的形状不对：\n got=%s\nwant 含=%s", got, want)
	}
	// 目录在前：第一个节点必须是目录（界面上找东西靠它；出厂那几枚钉得更前，见另一条用例）。
	if len(tree) == 0 || tree[0].Type != tplNodeDir {
		t.Fatalf("目录应排在最前，实际第一项是 %+v", tree[:min(1, len(tree))])
	}
	// 配套数据要按**路径**认（HasUserData 拿的是数据根，递归里递错层级就恒为 false）。
	var x *TplNode
	for i := range tree {
		if tree[i].Name == "a" {
			for j := range tree[i].Children {
				if tree[i].Children[j].Name == "b" {
					x = &tree[i].Children[j].Children[0]
				}
			}
		}
	}
	if x == nil {
		t.Fatalf("没找到 a/b/x：%s", tplTreeShape(tree))
	}
	if !x.HasData {
		t.Errorf("a/b/x 应有配套数据（hasData=true），实际 %+v", *x)
	}
	if x.Path != "a/b/x" {
		t.Errorf("a/b/x 的 Path 应为 a/b/x，实际 %q", x.Path)
	}
}

func TestCreateAndDeleteDirRecursive(t *testing.T) {
	root := t.TempDir()
	if _, err := CreateTemplateDir(root, "我的目录/子目录"); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	for _, p := range []string{"我的目录/子目录/甲", "我的目录/乙"} {
		if _, err := SaveUserTemplate(root, p, "<b>x</b>"); err != nil {
			t.Fatalf("存 %s 失败：%v", p, err)
		}
	}
	// 建同名目录不算错（手滑重名报红不如告诉他建好了）。
	if _, err := CreateTemplateDir(root, "我的目录"); err != nil {
		t.Errorf("重复建同名目录不该报错：%v", err)
	}

	n, err := DeleteTemplateDir(root, "我的目录")
	if err != nil {
		t.Fatalf("删目录失败：%v", err)
	}
	if n != 2 {
		t.Errorf("删前该数出 2 份模板，实际 %d", n)
	}
	if _, err := os.Stat(filepath.Join(libraryDir(root), "我的目录")); !os.IsNotExist(err) {
		t.Errorf("目录应已连同内容一起删掉，实际还在：%v", err)
	}
}

func TestDeleteDirRefusesEscapeAndRoot(t *testing.T) {
	root := t.TempDir()
	if _, err := CreateTemplateDir(root, "真目录"); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	// 穿越与根目录这两种「删错就是灾难」的形状必须被挡回去。
	for _, bad := range []string{"", ".", "..", "真目录/../../..", "/etc"} {
		if _, err := DeleteTemplateDir(root, bad); err == nil {
			t.Errorf("删 %q 本该被拒，实际通过了", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(libraryDir(root), "真目录")); err != nil {
		t.Errorf("拒绝的那些删除不该动到真目录：%v", err)
	}
}

// ─────────────────────────────────────────────────────── 在文件管理器里露出来
//
// TestTemplateRevealDir 右键那一行「在资源管理器中打开」的落点尺（2026-10-26 新增）。
// 五种静默各有对应的期望值，所以逐枚点名，不写「都是目录」那种弱判据：
// 目录落到库根（用户以为开的是那一层）、模板拼扩展名找不到 `.htm`／大写那一类（点了没反应）、
// 已消失的那一行回落到库根（开的根本不是他点的那一枚）、穿越段被净化后开成隔壁那层（开错了地方）。
func TestTemplateRevealDir(t *testing.T) {
	root := t.TempDir()
	if _, err := CreateTemplateDir(root, "我的目录/子目录"); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	for _, p := range []string{"我的目录/子目录/甲", "我的目录/乙", "根上那份"} {
		if _, err := SaveUserTemplate(root, p, "<b>x</b>"); err != nil {
			t.Fatalf("存 %s 失败：%v", p, err)
		}
	}
	// 列举认 `.html` 与 `.htm`（tplIDOf），而拼接法只会认前者：盘上放一枚 `.htm`，
	// 树上必然列得出这一行，reveal 却拼不出文件名——这一枚就是那条拼接法的反例。
	if err := os.WriteFile(filepath.Join(libraryDir(root), "另一份.htm"), []byte("<b>y</b>"), 0o644); err != nil {
		t.Fatalf("造 .htm 夹具失败：%v", err)
	}

	lib := libraryDir(root)
	for _, tc := range []struct {
		name, path, want string
	}{
		{"空白处＝库根", "", lib},
		{"一层目录", "我的目录", filepath.Join(lib, "我的目录")},
		{"嵌套目录", "我的目录/子目录", filepath.Join(lib, "我的目录", "子目录")},
		{"根层的模板开它所在那一层", "根上那份", lib},
		{"子层里的模板开它的父层", "我的目录/乙", filepath.Join(lib, "我的目录")},
		{".htm 也算一份（不靠拼 .html）", "另一份", lib},
	} {
		got, err := TemplateRevealDir(root, tc.path)
		if err != nil {
			t.Errorf("%s：本该给出目录，实际报错 %v", tc.name, err)
			continue
		}
		if filepath.Clean(got) != filepath.Clean(tc.want) {
			t.Errorf("%s：该开 %s，实际算出 %s", tc.name, tc.want, got)
		}
		if info, serr := os.Stat(got); serr != nil || !info.IsDir() {
			t.Errorf("%s：算出的落点 %s 不是一个能打开的目录", tc.name, got)
		}
	}

	// 那两条「带段的穿越」是逐段校验那一层**唯一**守得住的形状：`a/../a` 与 `a/./b` 折回来仍在库内，
	// insideLibrary 那把尺照样放行，而落点已经不是树上看着的那一行——这正是「静默洗成另一处再去开」，
	// 比报死难查得多。只列 `..`/`/etc` 那一类会折到库外的写法，逐段校验被删也量不出来。
	for _, bad := range []string{".", "..", "我的目录/../../..", "我的目录/../我的目录", "我的目录/./子目录", "/etc", "带?问号", "子目录/已消失", "没这一份"} {
		if got, err := TemplateRevealDir(root, bad); err == nil {
			t.Errorf("reveal %q 本该报死，实际指向 %s", bad, got)
		}
	}
	// 数据根没配时也不许给一个目录出去：这条口的后果是起一个文件管理器，指错了就是开错盘子。
	if got, err := TemplateRevealDir("", "我的目录"); err == nil {
		t.Errorf("baseDir 为空本该报死，实际指向 %s", got)
	}
}

// ─────────────────────────────────────────────────────── 出厂件：释放、读口与身份
//
// 2026-10-24 出厂那 9 套不再是嵌在二进制里的字节：启动时释放成模板库里「内置」那一层的真文件，
// 于是「内置/用户」两把尺收成一把（render.TemplateBytes）。这一族四条用例各挡一种静默：
// 释放把用户改过的那一版冲掉（丢稿）、读口在 内置/ 缺文件时报死（面板没打开过就先跑画布那一趟）、
// BuiltinBytes 静默读出一枚同名用户模板（把「出厂」降格成「盘上恰好有这么个文件」）、
// 列树把子目录里那枚 classic 认成出厂件（它就白享受「不可删、不可移」，而那是用户自己的东西）。

// TestReleaseBuiltinTemplatesOnlyFillsMissing 释放的三条口径：第一次补齐 9 份、
// 第二次一份都不新建、已存在的那一份**绝不覆盖**。
func TestReleaseBuiltinTemplatesOnlyFillsMissing(t *testing.T) {
	root := t.TempDir()
	first, err := ReleaseBuiltinTemplates(root)
	if err != nil {
		t.Fatalf("首次释放失败：%v", err)
	}
	if len(first) != len(BuiltinIDs()) {
		t.Errorf("首次该新建 %d 份，实际 %d 份：%v", len(BuiltinIDs()), len(first), first)
	}
	// 落点是库根下的「内置」那一层（<数据根>/template/内置/），不是数据根自己那一级、也不是库根裸放。
	if _, err := os.Stat(filepath.Join(libraryDir(root), BuiltinDirName, "classic.html")); err != nil {
		t.Fatalf("classic.html 没落在 %s/ 那一层：err=%v", BuiltinDirName, err)
	}
	if _, err := os.Stat(filepath.Join(libraryDir(root), "classic.html")); !os.IsNotExist(err) {
		t.Errorf("出厂件不该在库根留一份裸名同名的影子（那份会既列得出来、又读不到——读口只认 内置/ 那一条）")
	}
	if _, err := os.Stat(filepath.Join(root, "classic.html")); !os.IsNotExist(err) {
		t.Errorf("出厂件不该落在数据根自己那一层（那是旧 resume-templates/ 那一路的混币形状）")
	}
	// 改过一份再释放：那一版必须原样留着，既不新建也不覆盖。
	if _, err := SaveUserTemplate(root, "classic", "<b>我改过的版式</b>"); err != nil {
		t.Fatalf("改出厂件失败：%v", err)
	}
	second, err := ReleaseBuiltinTemplates(root)
	if err != nil {
		t.Fatalf("第二次释放失败：%v", err)
	}
	if len(second) != 0 {
		t.Errorf("第二次不该再新建任何一份，实际新建了 %v", second)
	}
	b, err := TemplateBytes(root, "classic")
	if err != nil {
		t.Fatalf("读 classic 失败：%v", err)
	}
	if !strings.Contains(string(b), "我改过的版式") {
		t.Error("再释放把用户改过的那一版冲回了出厂值（口径 1 破＝偷偷吃用户的编辑）")
	}
	// 出厂件不可删，且理由要点名「下次启动会补回来」——只说「内置不可删」是旧那把尺的话。
	err = DeleteUserTemplate(root, "classic")
	if err == nil {
		t.Fatal("删出厂模板本该报死")
	}
	if !strings.Contains(err.Error(), "补回来") {
		t.Errorf("删出厂件的报错该点名「下次启动会补回来」，实际：%s", err.Error())
	}
}

// TestTemplateBytesSelfHealsMissingBuiltin 出厂件不在盘上时，读口自己补一次再读：
// 「面板从没打开过（启动释放那一路没跑）就先跑画布」这一趟不该因为缺文件报死。
func TestTemplateBytesSelfHealsMissingBuiltin(t *testing.T) {
	root := t.TempDir()
	b, err := TemplateBytes(root, "swiss")
	if err != nil {
		t.Fatalf("首次读就该把出厂件补出来：%v", err)
	}
	if len(b) == 0 {
		t.Error("补出来的模板是空的")
	}
	if _, err := os.Stat(filepath.Join(libraryDir(root), BuiltinDirName, "swiss.html")); err != nil {
		t.Errorf("惰性自愈必须在盘上 内置/ 那一层留下那一份文件：%v", err)
	}
	// 非出厂 id 读不到就是读不到，不许「补」出一份来（那等于凭空造一枚用户的模板名）。
	if _, err := TemplateBytes(root, "不存在的模板"); err == nil {
		t.Error("读一枚不存在的用户模板本该报错")
	}
	// 没有数据根时不按进程 cwd 猜一处库（#64 消掉的那套第二目录货币）。
	if _, err := TemplateBytes("", "classic"); err == nil {
		t.Error("baseDir 为空时读取本该报死，而不是去猜一个库目录")
	}
}

// TestBuiltinBytesRefusesNonBuiltin 那枚「我知道这是出厂件」的断言还得有牙。
func TestBuiltinBytesRefusesNonBuiltin(t *testing.T) {
	root := t.TempDir()
	if _, err := SaveUserTemplate(root, "我的版式", "<b>x</b>"); err != nil {
		t.Fatalf("存用户模板失败：%v", err)
	}
	if _, err := BuiltinBytes(root, "我的版式"); err == nil {
		t.Error("非出厂 id 走 BuiltinBytes 本该报死")
	}
	if _, err := BuiltinBytes(root, "classic"); err != nil {
		t.Errorf("出厂 id 走 BuiltinBytes 该读得到（读口就是盘上那一份）：%v", err)
	}
}

// TestListTemplateTreePinsBuiltinsAtTop 出厂那一族钉在树顶：库根第一行是「内置」那枚真目录，
// 里面 9 枚各带 builtin=true，而它们的身份是**盘上那一条路径推出来的**——只有 内置/ 那一层里
// 命中出厂名单的那 9 枚才算，别的层里同名的 classic 是一份用户模板（该能删、该能移）。
// 这一条还钉**两枚坐标**各就各位：出厂行的 ID 是裸名 classic（theme 存的就是它），
// Path 是内置/classic（前端数「这层下有几份」按它算）。
func TestListTemplateTreePinsBuiltinsAtTop(t *testing.T) {
	root := t.TempDir()
	if _, err := ReleaseBuiltinTemplates(root); err != nil {
		t.Fatalf("释放失败：%v", err)
	}
	if _, err := CreateTemplateDir(root, "aaa"); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if _, err := SaveUserTemplate(root, "aaa/classic", "<b>我的同名版式</b>"); err != nil {
		t.Fatalf("存子目录里的同名模板失败：%v", err)
	}
	if _, err := SaveUserTemplate(root, "我的", "<b>y</b>"); err != nil {
		t.Fatalf("存用户模板失败：%v", err)
	}
	tree := ListTemplateTree(root)
	if len(tree) == 0 || !tree[0].Builtin || tree[0].Type != tplNodeDir {
		t.Fatalf("树顶第一行该是出厂那一层（内置 目录），实际：%s", tplTreeShape(tree))
	}
	if tree[0].Path != BuiltinDirName {
		t.Errorf("出厂那一层的 Path 应是 %s，实际 %q", BuiltinDirName, tree[0].Path)
	}
	// 那 9 枚住在这一层里、且只有这一层里的算出厂身份。
	var n int
	var classicNode *TplNode
	_ = walkTree(tree, func(x *TplNode) {
		if x.Type != tplNodeTpl || !x.Builtin {
			return
		}
		n++
		if x.ID == "classic" {
			cp := *x
			classicNode = &cp
		}
	})
	if n != len(BuiltinIDs()) {
		t.Errorf("整棵树应有 %d 枚出厂模板，实际 %d：%s", len(BuiltinIDs()), n, tplTreeShape(tree))
	}
	if classicNode == nil {
		t.Fatalf("树里没有 ID=classic 那一枚出厂行：%s", tplTreeShape(tree))
	}
	if classicNode.Path != BuiltinDirName+"/classic" {
		t.Errorf("出厂行的 Path 该是盘上那条 内置/classic，实际 %q", classicNode.Path)
	}
	if classicNode.Name != BuiltinName("classic") {
		t.Errorf("出厂那一行的显示名该是中文名，实际 name=%q id=%q", classicNode.Name, classicNode.ID)
	}
	// 库根不许再躺一枚裸名的 classic 行：那会是一枚「列得出、读不到」的影子。
	for _, x := range tree {
		if x.Type == tplNodeTpl && IsBuiltin(x.ID) {
			t.Errorf("出厂名 %s 不该出现在库根那一层：%s", x.ID, tplTreeShape(tree))
		}
	}
	sub := findTreeNode(tree, "aaa/classic")
	if sub == nil {
		t.Fatalf("子目录里那枚 classic 没列出来：%s", tplTreeShape(tree))
	}
	if sub.Builtin {
		t.Error("子目录里的 classic 不该被认成出厂件（判据只看 内置/ 那一层）")
	}
	if sub.Name != "classic" {
		t.Errorf("用户模板的显示名就是它的 id 末段，实际 %q", sub.Name)
	}
	if sub.ID != "aaa/classic" {
		t.Errorf("用户模板的 ID 应与 Path 同一条，实际 id=%q path=%q", sub.ID, sub.Path)
	}
	// 没有数据根＝列不出任何一行：出厂件现在住在盘上，数据根就是它们的家。
	if got := ListTemplateTree(""); len(got) != 0 {
		t.Errorf("baseDir 为空该列不出任何一行，实际：%s", tplTreeShape(got))
	}
}

// walkTree 深度优先把每个节点递给 fn（下面几条点名出厂那一族时不用各写一遍递归）。
func walkTree(ns []TplNode, fn func(*TplNode)) error {
	for i := range ns {
		fn(&ns[i])
		if len(ns[i].Children) > 0 {
			if err := walkTree(ns[i].Children, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// findTreeNode 按路径在树里找一枚节点（下面几条点名用的取法）。
func findTreeNode(ns []TplNode, path string) *TplNode {
	for i := range ns {
		if ns[i].Path == path {
			return &ns[i]
		}
		if ns[i].Type == tplNodeDir {
			if got := findTreeNode(ns[i].Children, path); got != nil {
				return got
			}
		}
	}
	return nil
}

// ─────────────────────────────────────────────────────── 模板移动（顶替旧的归位台账）
//
// 旧那一套（.layout.json + 内置挂虚拟目录）记的只是「出厂那一枚在树上挂哪一行」，
// 盘上那份文件从没真的动过。现在树就是盘，移动是一次 rename，所以这五条各钉一处：
// 数据没跟着走（留在原地变孤儿，新一行还标着「没有配套数据」）、
// 出厂那枚被动走（下次启动在库根按出厂字节长出第二份同名版式，树里两枚「经典」）、
// 目标撞名被静默改成 classic-2（用户下次按老名字找不到自己那份）、
// 目标目录不存在时顺手建一层（名字打错了也照办）、
// 以及源被搬走却同时留在两处（rename 失败退成复制时必须删源，否则「移动」变成「复制」）。

// TestMoveTemplateIsARealRename 用户模板的移动：模板与配套数据一起走，源不留残骸。
func TestMoveTemplateIsARealRename(t *testing.T) {
	root := t.TempDir()
	if _, err := CreateTemplateDir(root, "常用"); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if _, err := SaveUserTemplate(root, "我的简历", "<b>{{.Basic.Name}}</b>"); err != nil {
		t.Fatalf("存模板失败：%v", err)
	}
	if err := SaveUserData(root, "我的简历", []byte(`{"basic":{"name":"张三"}}`)); err != nil {
		t.Fatalf("存配套数据失败：%v", err)
	}
	newID, err := MoveTemplate(root, "我的简历", "常用")
	if err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	if newID != "常用/我的简历" {
		t.Errorf("新 id 应是 常用/我的简历，实际 %q", newID)
	}
	dir := libraryDir(root)
	for _, want := range []string{"常用/我的简历.html", "常用/我的简历.json"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(want))); err != nil {
			t.Errorf("%s 没落到目标目录（配套数据不跟着走就是留在原地的一份孤儿）：%v", want, err)
		}
	}
	for _, gone := range []string{"我的简历.html", "我的简历.json"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("源文件没被搬走，移动成了复制：%s 还在根层", gone)
		}
	}
	// 搬完读得到、且读的是新那一条路径；旧路径再也读不到。
	if b, err := TemplateBytes(root, newID); err != nil || !strings.Contains(string(b), "Basic.Name") {
		t.Errorf("新路径读不出内容：err=%v bytes=%d", err, len(b))
	}
	if _, err := TemplateBytes(root, "我的简历"); err == nil {
		t.Error("旧路径不该还读得到（读得到就说明盘上留了两份）")
	}
	// toDir 为空＝搬回库根。
	back, err := MoveTemplate(root, newID, "")
	if err != nil {
		t.Fatalf("搬回根层失败：%v", err)
	}
	if back != "我的简历" {
		t.Errorf("搬回根层后的 id 应是 我的简历，实际 %q", back)
	}
	// 本来就在这一层：不算错，也不动盘（幂等，重复点同一动作不该报红）。
	again, err := MoveTemplate(root, "我的简历", "")
	if err != nil || again != "我的简历" {
		t.Errorf("原地移动该静默成功，实际 id=%q err=%v", again, err)
	}
}

// TestMoveTemplateRefusesFourShapes 四种必须报死的移动，以及报死之后盘上什么都没变。
func TestMoveTemplateRefusesFourShapes(t *testing.T) {
	root := t.TempDir()
	if _, err := ReleaseBuiltinTemplates(root); err != nil {
		t.Fatalf("释放失败：%v", err)
	}
	if _, err := CreateTemplateDir(root, "常用"); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if _, err := SaveUserTemplate(root, "我的简历", "<b>甲</b>"); err != nil {
		t.Fatalf("存模板失败：%v", err)
	}
	if _, err := SaveUserTemplate(root, "常用/我的简历", "<b>乙</b>"); err != nil {
		t.Fatalf("存目标目录里那份失败：%v", err)
	}
	cases := []struct {
		name        string
		id, toDir   string
		wantSnippet string
	}{
		{"出厂那枚不许动", "classic", "常用", "不能移动"},
		{"出厂那枚换种写法也不许动", BuiltinDirName + "/classic", "常用", "不能移动"},
		{"目标撞名报死", "我的简历", "常用", "已经有一份"},
		{"目标目录不存在", "我的简历", "没建过的目录", "目标目录不存在"},
		{"目标在库外", "我的简历", "../外部", "穿越"},
		{"源不存在", "没这份", "常用", ""},
	}
	for _, c := range cases {
		_, err := MoveTemplate(root, c.id, c.toDir)
		if err == nil {
			t.Errorf("%s：本该被拒（%s → %s）", c.name, c.id, c.toDir)
			continue
		}
		if c.wantSnippet != "" && !strings.Contains(err.Error(), c.wantSnippet) {
			t.Errorf("%s：报错该点名「%s」，实际：%s", c.name, c.wantSnippet, err.Error())
		}
	}
	// 报死的那些不该动到任何一份：出厂 classic 还在 内置/ 那一层，两份「我的简历」各自还在。
	for _, keep := range []string{BuiltinDirName + "/classic.html", "我的简历.html", "常用/我的简历.html"} {
		if _, err := os.Stat(filepath.Join(libraryDir(root), filepath.FromSlash(keep))); err != nil {
			t.Errorf("移动被拒之后 %s 不在了：%v", keep, err)
		}
	}
	// 子目录里那枚同名的 classic **不是**出厂身份：能搬去别的目录（只是搬不回根层，那里有位子被占着）。
	if _, err := CreateTemplateDir(root, "另一处"); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if _, err := SaveUserTemplate(root, "常用/classic", "<b>我的经典仿款</b>"); err != nil {
		t.Fatalf("存同名用户模板失败：%v", err)
	}
	got, err := MoveTemplate(root, "常用/classic", "另一处")
	if err != nil {
		t.Fatalf("子目录里的同名 classic 该能搬：%v", err)
	}
	if got != "另一处/classic" {
		t.Errorf("搬完的 id 应是 另一处/classic，实际 %q", got)
	}
	if _, err := MoveTemplate(root, got, ""); err == nil {
		t.Error("搬回根层会盖掉出厂那一份 classic，本该报死（口径 3 对出厂位同样成立）")
	}
}
