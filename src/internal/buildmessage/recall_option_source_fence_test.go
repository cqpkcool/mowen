package buildmessage

// 召回旋钮的「来源」整类围栏：产品代码里每一处 RecallOption 构造点，三颗旋钮字段都必须
// ①被赋值、②赋的不是字面量。
//
// 这一条管的是行为判据管不到的那一半。同族的
// `internal/tool/impl/recall_knob_wiring_test.go` 量的是「今天这三颗旋钮确实改变输出」；
// 它对新写的代码没有约束力——下一处出口（比如将来给压缩期加一条召回）只要写
// `RecallOption{MaxTokens: 4000}`，全仓仍然一片绿，因为：
//   ① 那枚字面量与出厂默认值**逐字相同**，「读了配置」与「没读」在默认态不可分；
//   ② 新出口往往还没有行为判据（判据永远比代码少一条）。
// 所以「来源」这种性质只能静态判（第 7 轮判断 16：响不响只能静态判，对不对用行为判）。
//
// 第 8 轮实测到的正是被本条放过的形状：`recall_context` 的 query 出口写死 `MaxItems: 6`，
// 而同一行下面两个字段读的是 cfg —— 三兄弟里有一个压根不接线。面板上那句
// 「单次召回最多回填条数」于是只覆盖被动注入那一条出口，界面上没有任何一处说明这个差别。
//
// 两处赋值都必须过这一关的理由不同：
//   - 写成字面量 → 直接死旋钮；
//   - **根本不赋值** → 走引擎 withDefaults() 里那三份同样的默认常数，效果与写死一字不差，
//     但读源码时更看不出来（连「这里有个 6」都看不见）。漏赋值比写死更难查，所以一并判红。

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// recallKnobPrefix 是「喂给召回引擎的整数旋钮」在 properties 里的键名前缀。
const recallKnobPrefix = "ai.context.recall"

// recallKnobFieldsFromSpecs 从**默认规格文件**里导出旋钮清单：
// 前缀命中、值不是 true/false 的那些键，去掉前缀后的尾巴就应当是 RecallOption 的字段名。
//
// 为什么坚持从规格文件导出而不是在本测试里手写三枚字段名：手写清单会随面板演进而陈旧
// （第 7 轮判断 15：口径要按整类钉）。加了第四颗 ai.context.recallFoo 而这里没同步，
// 就要靠这一格立刻出声——它同时也在钉「键名 ↔ 引擎字段名」这条命名契约。
func recallKnobFieldsFromSpecs(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "config", "resources", "ai-default-specs.properties"))
	if err != nil {
		t.Fatalf("读不到默认规格文件（这一格已失明，不是没有旋钮）：%v", err)
	}
	var tails []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !strings.HasPrefix(strings.TrimSpace(key), recallKnobPrefix) {
			continue
		}
		value = strings.TrimSpace(value)
		// 开关（recallEnabled）不经过 RecallOption，它在更上游的漏斗里 gate 整块注入。
		if value == "true" || value == "false" {
			continue
		}
		if _, e := strconv.Atoi(value); e != nil {
			t.Fatalf("旋钮 %s 的默认值 %q 不是整数：本格的「整数值⇒进清单」推论对它不成立", key, value)
		}
		tails = append(tails, strings.TrimPrefix(strings.TrimSpace(key), recallKnobPrefix))
	}
	// 下限闸：清单为空说明「前缀写错了」或「规格文件搬家了」，那时无罪结论是假的。
	if len(tails) < 3 {
		t.Fatalf("从规格导出的召回旋钮只有 %d 颗（≥3 才认）：清单=%v——前缀或文件路径漂移了", len(tails), tails)
	}
	return tails
}

// recallOptionFieldNames 从本包源码读出 RecallOption 的真实字段名。
//
// 不 hard-code：结构体改了字段（改名、加旋钮）必须连带反映到面板与构造点，
// 而这份清单是那条链上唯一免维护的一环。
func recallOptionFieldNames(t *testing.T) map[string]bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "recall.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 recall.go 失败：%v", err)
	}
	out := map[string]bool{}
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != "RecallOption" {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			for _, f := range st.Fields.List {
				for _, n := range f.Names {
					out[n.Name] = true
				}
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("没在 recall.go 里读到 RecallOption 的字段：这一格已失明")
	}
	return out
}

// TestRecallKnobNamesResolveToEngineFields 命名契约：面板上每颗召回旋钮，
// 在召回引擎的入参结构里都必须有一个同名（去掉 ai.context.recall 前缀后）字段。
//
// 判的是「键名起了但引擎里没有对应读数」这一类：那种旋钮在界面上完全正常，
// 存取都成功，只是没有任何一处代码会去读它——用户调了半天，改的是一行配置文本。
func TestRecallKnobNamesResolveToEngineFields(t *testing.T) {
	knobs := recallKnobFieldsFromSpecs(t)
	fields := recallOptionFieldNames(t)
	for _, k := range knobs {
		if !fields[k] {
			t.Fatalf("旋钮 ai.context.recall%s 在 RecallOption 里没有同名字段（现有字段：%v）"+
				"——要么改名对上，要么把它变成引擎不吃的开关并从整数默认值里排除，别留一颗没人读的旋钮", k, mapsKeys(fields))
		}
	}
}

// TestRecallOptionLiteralsSourceEveryKnob 产品代码里每一处 RecallOption 构造点，
// 三颗旋钮字段都必须显式赋值，且赋的是配置来源（访问器或从配置烤进来的结构字段）。
func TestRecallOptionLiteralsSourceEveryKnob(t *testing.T) {
	knobs := recallKnobFieldsFromSpecs(t)
	srcRoot, err := filepath.Abs(filepath.Join("..", "..")) // 用例 cwd = src/internal/buildmessage
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	if fi, e := os.Stat(srcRoot); e != nil || !fi.IsDir() {
		t.Fatalf("扫描根 %s 不存在：这条围栏已经看不见东西了", srcRoot)
	}

	var (
		checked   int // 扫到的 RecallOption 构造点总数（含测试）
		product   int // 其中属于产品代码的构造点数——下限闸读它
		offenders []string
	)
	err = filepath.WalkDir(srcRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", "build_tmp", "dist":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		isTest := strings.HasSuffix(p, "_test.go")
		fset := token.NewFileSet()
		file, e := parser.ParseFile(fset, p, nil, 0)
		if e != nil {
			// 解析失败**必须出声**：跳过就等于「这个文件里的构造点不存在」，
			// 而那条无罪结论是拿扫描计数当判据算出来的。build 标签不影响 go/parser 的语法解析，
			// 所以这里只会撞到真语法错（别人的在飞半成品也会撞上——归因看包编译）。
			return fmt.Errorf("解析 %s 失败，围栏无法对它下结论：%w", p, e)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || !isRecallOptionLit(lit) {
				return true
			}
			checked++
			if isTest {
				return true
			}
			product++
			got := map[string]ast.Expr{}
			for _, el := range lit.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					offenders = append(offenders, posOf(fset, el)+"：RecallOption 位置初始化（字段顺序一改就静默错位）")
					continue
				}
				id, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				got[id.Name] = kv.Value
			}
			for _, k := range knobs {
				v, ok := got[k]
				if !ok {
					offenders = append(offenders, rel(p, srcRoot)+"/"+posOf(fset, lit)+
						" 没有给 "+k+" 赋值：它会退回引擎里那三份默认常数，与写死一字不差")
					continue
				}
				if bl, isLit := v.(*ast.BasicLit); isLit && bl.Kind == token.INT {
					offenders = append(offenders, rel(p, srcRoot)+" 的 "+k+" 写死成 "+bl.Value+
						"：面板上那颗同名旋钮在这条出口上不再生效")
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("扫描失败：%v", err)
	}
	// 两道下限闸，缺一即「无罪」不可信。
	if product < 1 {
		t.Fatalf("产品代码里一个 RecallOption 构造点都没扫到（总构造点 %d，全在测试里）："+
			"扫描根或选路漂移了，这条围栏已经不执法", checked)
	}
	if checked < product {
		t.Fatalf("构造点计数自相矛盾：产品 %d > 总数 %d", product, checked)
	}
	if len(offenders) > 0 {
		t.Fatalf("以下召回旋钮没有来源（共 %d 处）：\n  %s", len(offenders), strings.Join(offenders, "\n  "))
	}
}

// isRecallOptionLit 判定复合字面量是不是 buildmessage.RecallOption（两种写法：
// 同包的 `RecallOption{…}` 与跨包的 `buildmessage.RecallOption{…}`）。
func isRecallOptionLit(lit *ast.CompositeLit) bool {
	switch t := lit.Type.(type) {
	case *ast.Ident:
		return t.Name == "RecallOption"
	case *ast.SelectorExpr:
		return t.Sel != nil && t.Sel.Name == "RecallOption"
	}
	return false
}

func posOf(fset *token.FileSet, n ast.Node) string {
	p := fset.Position(n.Pos())
	return filepath.Base(p.Filename) + ":" + strconv.Itoa(p.Line)
}

func rel(p, root string) string {
	if r, e := filepath.Rel(root, p); e == nil {
		return r
	}
	return p
}

func mapsKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
