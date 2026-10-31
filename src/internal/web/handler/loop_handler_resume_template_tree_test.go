package handler

// 模板库「树形目录」这一族的后端出口测试（2026-10-24 从 loop_handler_resume_template_test.go 拆出）。
//
// 拆的边界是「这一栏的账本=盘上的目录结构」：树形列举、目录增删、移动改名，以及出厂件在
// 「内置」那一层的身份闸，全部读同一个 /template-library/tree 与它的三条写口。
// 上传 / 预览 / 删除那一批留在原文件，因为它们量的是模型那一趟、假客户端那套剧本。
// 公用夹具（rtSetup / rtReq / rtUpload / rtUserDir / rtWorkerID）仍住在原文件：同包，不复制。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// ───────────────────────────────────────────────────────── 树形目录

// rtTree 取模板库树（data.tree 已是 []any）。
func rtTree(t *testing.T, env *rtEnv) []any {
	t.Helper()
	code, data, msg := rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/tree"), nil, "")
	if code != 200 {
		t.Fatalf("tree code=%d message=%q", code, msg)
	}
	list, _ := data["tree"].([]any)
	return list
}

// rtTreeByPath 在树里按 path 找一枚节点（深度优先），找不到返回 nil。
func rtTreeByPath(ns []any, path string) map[string]any {
	for _, it := range ns {
		m, _ := it.(map[string]any)
		if m == nil {
			continue
		}
		if m["path"] == path {
			return m
		}
		if ch, ok := m["children"].([]any); ok {
			if hit := rtTreeByPath(ch, path); hit != nil {
				return hit
			}
		}
	}
	return nil
}

// rtCreateDir 建目录（body {path}）。
func rtCreateDir(t *testing.T, env *rtEnv, path string) (int, map[string]any, string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"path": path})
	return rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/dirs"), bytes.NewReader(payload), "application/json")
}

// rtDeleteDir 递归删目录（?path=）。
func rtDeleteDir(t *testing.T, env *rtEnv, path string) (int, map[string]any, string) {
	t.Helper()
	return rtReq(t, env, http.MethodDelete, rtPath(rtWorkerID, "/dirs?path="+url.QueryEscape(path)), nil, "")
}

// rtMoveTpl 把一份模板真移到某个目录下（body {path,dir}，后端在盘上 rename 一次）。
//
// 2026-10-24 顶替 rtSetBuiltinDir：那一路是给「盘上没有位置」的内置模板记 .layout.json 台账用的，
// 出厂件现在自己就住在库里，台账与虚拟的「内置」组一起退场，移动只剩一次真改名。
func rtMoveTpl(t *testing.T, env *rtEnv, path, dir string) (int, map[string]any, string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"path": path, "dir": dir})
	return rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/move"), bytes.NewReader(payload), "application/json")
}

// TestResumeTemplateTreeListsNested 模板库树形列举：上传一份到 a/b 子目录后，树里应出现嵌套结构。
func TestResumeTemplateTreeListsNested(t *testing.T) {
	env := rtSetup(t)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}
	rtUseLLM(t, env, stub, nil)
	if code, _, msg := rtUpload(t, env, [][2]string{{"子目录模板.html", rtPlainDoc}}, ""); code != 200 {
		t.Fatalf("上传失败 code=%d message=%q", code, msg)
	}
	// 把这份模板挪进子目录 a/b：直接落盘到 a/b 下再列树。
	dir := rtUserDir(env)
	if err := os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755); err != nil {
		t.Fatalf("建子目录失败：%v", err)
	}
	if err := os.Rename(filepath.Join(dir, "子目录模板.html"), filepath.Join(dir, "a", "b", "子目录模板.html")); err != nil {
		t.Fatalf("挪动模板失败：%v", err)
	}
	if err := os.Rename(filepath.Join(dir, "子目录模板.schema.json"), filepath.Join(dir, "a", "b", "子目录模板.schema.json")); err != nil {
		t.Fatalf("挪动数据规则失败：%v", err)
	}
	tree := rtTree(t, env)
	node := rtTreeByPath(tree, "a/b/子目录模板")
	if node == nil {
		t.Fatalf("树里没找到 a/b/子目录模板：%v", tree)
	}
	if node["type"] != "tpl" {
		t.Fatalf("该节点应是 tpl，实际 %v", node["type"])
	}
	if node["hasSchema"] != true {
		t.Fatalf("该节点应标 hasSchema=true：%v", node)
	}
	dirNode := rtTreeByPath(tree, "a")
	if dirNode == nil || dirNode["type"] != "dir" {
		t.Fatalf("树里应有目录 a：%v", tree)
	}
}

// TestResumeTemplateTreePinsTwoCoordinatesAndBuiltinSlot 2026-10-24 第九回合「真搬家」在 HTTP 层的形状。
//
// 钉五件事，每件都只在这一层量得到（render 层的用例不知道线上发了哪些键）：
//  1. 出厂那一行**同时**带两枚坐标：path＝盘上真实相对路径（内置/classic）、id＝规范 id（裸名 classic）。
//     少发 id 前端回落成 path ⇒ 存量画布里存的 classic 判定「已不在库里」，整树重拉那刻被悄悄改选；
//     少发 path 前端按前缀数「这一层下有几份」报 0，而确认框点下去真删掉 9 份（一句没有回执的谎）。
//  2. 「内置」在树上是一枚**真目录**（type=dir、带 path），不是列举时现拼的虚拟组。
//  3. 出厂件的两种写法（裸 id 与带层的 path）在删除与移动两扇闸上都拦得住——前端按行键发裸 id、
//     按树形发带层 path，两条腿都会真发出去，只拦一种写法就是留一条能删掉出厂件的缝。
//  4. 用户那一侧没有别名腿：id 与 path 逐字相同（有别名腿就是搬家把那 9 枚之外的东西也卷进去了）。
//  5. 反向（闸不许过宽）：别的目录里那枚叫 classic 的用户件照旧搬得动——它是用户自己的东西。
//
// ⚠ 移动那两格给的落点必须是盘上真存在的目录：MoveTemplate 先验目标层再验身份，
// 「目标目录不存在」同样回 400——给一枚不存在的目录，请求在闸门口就停了，
// 那一扇闸改成什么样都量不出来（M4 那条变异第一次就是这么活下来的）。
func TestResumeTemplateTreePinsTwoCoordinatesAndBuiltinSlot(t *testing.T) {
	env := rtSetup(t)
	tree := rtTree(t, env)
	dirNode := rtTreeByPath(tree, render.BuiltinDirName)
	if dirNode == nil || dirNode["type"] != "dir" {
		t.Fatalf("树上应有「%s」这枚真目录：%v", render.BuiltinDirName, tree)
	}
	if dirNode["builtin"] != true {
		t.Errorf("「内置」这枚目录要标 builtin（它是出厂层的唯一位置判据）：%v", dirNode)
	}
	// 目录节点没有 id：它不是模板，发一枚 id 出去就是第二个身份来源。
	if v, ok := dirNode["id"]; !ok || v != "" {
		t.Errorf("目录节点的 id 应是空串（目录没有身份），实际 %v（存在=%v）", v, ok)
	}
	node := rtTreeByPath(tree, render.BuiltinDirName+"/classic")
	if node == nil || node["type"] != "tpl" {
		t.Fatalf("出厂 classic 应在「%s」那一层：%v", render.BuiltinDirName, tree)
	}
	if node["id"] != "classic" {
		t.Errorf("出厂那一行的 id 应是规范 id（裸名 classic），实际 %v", node["id"])
	}
	if node["path"] != render.BuiltinDirName+"/classic" {
		t.Errorf("出厂那一行的 path 应是盘上真实相对路径，实际 %v", node["path"])
	}
	if node["builtin"] != true {
		t.Errorf("出厂那一行要标 builtin（右键菜单唯一的类型判据）：%v", node)
	}

	// 用户那一侧：两枚坐标逐字相同，没有任何别名腿。
	base := render.ResumeLibraryBase(env.rootDir)
	if _, err := render.SaveUserTemplate(base, "我的别名", "<b>{{.Basic.Name}}</b>"); err != nil {
		t.Fatalf("存用户模板失败：%v", err)
	}
	tree = rtTree(t, env)
	usr := rtTreeByPath(tree, "我的别名")
	if usr == nil || usr["type"] != "tpl" {
		t.Fatalf("树里没找到用户模板 我的别名：%v", tree)
	}
	if usr["id"] != "我的别名" || usr["path"] != "我的别名" {
		t.Errorf("用户模板的 id 与 path 必须逐字相同，实际 id=%v path=%v", usr["id"], usr["path"])
	}
	if usr["builtin"] != false {
		t.Errorf("用户模板不许标 builtin：%v", usr)
	}

	// 两种写法都要拦：删除与移动各一遍。
	// ⚠ 移动的落点必须是**盘上真存在的目录**：MoveTemplate 先验目标层（「目标目录不存在」也是 400），
	//   给一枚不存在的目录就让请求在闸门口停下，那一扇闸改成什么样都量不出来（第 M4 格实测存活过一次）。
	if code, _, msg := rtCreateDir(t, env, "出厂闸"); code != 200 {
		t.Fatalf("建目录失败 code=%d message=%q", code, msg)
	}
	for _, w := range []string{"classic", render.BuiltinDirName + "/classic"} {
		code, _, msg := rtReq(t, env, http.MethodDelete, rtPath(rtWorkerID, "/templates?path="+url.QueryEscape(w)), nil, "")
		if code != 400 || !strings.Contains(msg, "不可删除") {
			t.Errorf("删出厂件（写法 %q）应 400 且点名不可删除，code=%d message=%q", w, code, msg)
		}
		if code, _, msg := rtMoveTpl(t, env, w, "出厂闸"); code != 400 || !strings.Contains(msg, "出厂") {
			t.Errorf("移动出厂件（写法 %q）应 400 且点名这是出厂件，code=%d message=%q", w, code, msg)
		}
	}
	// 拦完之后它还得在原地：闸放行一半（只判删除不判移动）就是盘上少一枚出厂件。
	if rtTreeByPath(rtTree(t, env), render.BuiltinDirName+"/classic") == nil {
		t.Fatal("两次被拦之后出厂 classic 不在了：闸是拦住了请求，还是把盘动了？")
	}
	// 反向那一半（闸不许过宽）：**别的**目录里那枚叫 classic 的是用户自己的东西，照旧搬得动
	// （tree.go 口径 1 末句）。少了这一格，「把所有路径里带 classic 的都挡下」也能让上面那四条全绿。
	if code, _, msg := rtCreateDir(t, env, "甲"); code != 200 {
		t.Fatalf("建目录失败 code=%d message=%q", code, msg)
	}
	if _, err := render.SaveUserTemplate(base, "甲/classic", "<b>{{.Basic.Name}}</b>"); err != nil {
		t.Fatalf("存一枚同名的用户模板失败：%v", err)
	}
	if code, data, msg := rtMoveTpl(t, env, "甲/classic", "出厂闸"); code != 200 {
		t.Fatalf("用户自己的 甲/classic 应搬得动，code=%d message=%q", code, msg)
	} else if data["template"] != "出厂闸/classic" {
		t.Errorf("回包的新 id 不对：%v", data)
	}
}

// TestResumeTemplateCreateAndDeleteDir 建目录 + 递归删目录（删前数出模板数）。
func TestResumeTemplateCreateAndDeleteDir(t *testing.T) {
	env := rtSetup(t)
	code, data, msg := rtCreateDir(t, env, "我的目录/子目录")
	if code != 200 {
		t.Fatalf("建目录失败 code=%d message=%q", code, msg)
	}
	if data["path"] != "我的目录/子目录" {
		t.Fatalf("回包 path 应原样返回净化后路径，实际 %v", data["path"])
	}
	// 目录里放两份模板（直接走 render 落盘，避免为这两份跑模型）。
	base := render.ResumeLibraryBase(env.rootDir)
	for _, name := range []string{"我的目录/子目录/甲", "我的目录/子目录/乙"} {
		if _, err := render.SaveUserTemplate(base, name, "<b>x</b>"); err != nil {
			t.Fatalf("存 %s 失败：%v", name, err)
		}
	}
	// 递归删：删前数出 2 份模板，删后整棵目录（含父目录）应消失。
	code, del, msg := rtDeleteDir(t, env, "我的目录/子目录")
	if code != 200 {
		t.Fatalf("删目录失败 code=%d message=%q", code, msg)
	}
	if del["count"] != float64(2) {
		t.Fatalf("删前应数出 2 份模板，实际 %v", del["count"])
	}
	if _, err := os.Stat(filepath.Join(rtUserDir(env), "我的目录")); !os.IsNotExist(err) {
		t.Fatalf("目录应已连同父目录一起删掉：%v", err)
	}
}

// TestResumeTemplateCreateDirRejectsEscape 防穿越：目录名含 .. 或绝对路径要被后端拒掉。
func TestResumeTemplateCreateDirRejectsEscape(t *testing.T) {
	env := rtSetup(t)
	for _, bad := range []string{"../逃出去", "a/../../etc", "/abs"} {
		code, _, msg := rtCreateDir(t, env, bad)
		if code != 400 {
			t.Fatalf("建目录 %q 应被拒，code=%d message=%q", bad, code, msg)
		}
	}
}

// TestResumeTemplateMoveTemplate 移动是一次真改名：树里换到目录下、盘上旧路径消失、出厂件钉在 内置/ 那一层。
//
// 这一族量的是「面板上拖一下，盘上到底动没动」——旧的 .layout.json 台账只改一份 JSON，
// 盘上文件一直躺在库根，于是「移进目录」与「重命名一份模板」两件事在盘上根本分不开。
func TestResumeTemplateMoveTemplate(t *testing.T) {
	env := rtSetup(t)
	if code, _, msg := rtCreateDir(t, env, "常用"); code != 200 {
		t.Fatalf("建目录失败 code=%d message=%q", code, msg)
	}
	// 一份用户模板直接落盘（不为它跑模型）。
	base := render.ResumeLibraryBase(env.rootDir)
	if _, err := render.SaveUserTemplate(base, "移走我", "<b>{{.Basic.Name}}</b>"); err != nil {
		t.Fatalf("存模板失败：%v", err)
	}
	code, data, msg := rtMoveTpl(t, env, "移走我", "常用")
	if code != 200 {
		t.Fatalf("移动失败 code=%d message=%q", code, msg)
	}
	if data["template"] != "常用/移走我" || data["from"] != "移走我" {
		t.Fatalf("回包的新旧 id 不对：from=%v template=%v", data["from"], data["template"])
	}
	tree := rtTree(t, env)
	node := rtTreeByPath(tree, "常用/移走我")
	if node == nil || node["type"] != "tpl" {
		t.Fatalf("树里没找到 常用/移走我：%v", tree)
	}
	// 旧路径必须从树上消失：还挂着两条就是「移动」变成了「复制」。
	if rtTreeByPath(tree, "移走我") != nil {
		t.Fatalf("移动后根层仍挂着移走我：%v", tree)
	}
	dir := rtUserDir(env)
	if _, err := os.Stat(filepath.Join(dir, "常用", "移走我.html")); err != nil {
		t.Fatalf("盘上没落到新路径：%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "移走我.html")); !os.IsNotExist(err) {
		t.Fatalf("盘上旧文件没消失：%v", err)
	}
	// 出厂件固定在 内置/ 那一层：它是释放的落点，移走下次会在同一处按出厂字节再长一份。
	if code, _, msg := rtMoveTpl(t, env, "classic", "常用"); code != 400 {
		t.Fatalf("移出厂件应 400，code=%d message=%q", code, msg)
	} else if !strings.Contains(msg, "出厂") {
		t.Fatalf("理由应点名这是出厂件：%q", msg)
	}
	// 目标目录不存在 / 源不存在：都报死，不许悄悄建目录或建模板。
	if code, _, msg := rtMoveTpl(t, env, "移走我", "没有这个目录"); code != 400 {
		t.Fatalf("移进不存在的目录应 400，code=%d message=%q", code, msg)
	}
	if code, _, msg := rtMoveTpl(t, env, "查无此板", "常用"); code != 400 {
		t.Fatalf("移一份不存在的模板应 400，code=%d message=%q", code, msg)
	}
}
