package impl

// 第 9 轮 · P1-E 的**静态判据**（整类）：「可见」这一族只许有一个字段清单的定义者。
//
// 为什么行为判据不够（visible_dedup_parity_test.go 已经抓到了本次那一刀）：
// 行为判据量的是「参数进不进得去重集」这一**具体字段**；而这一族的失效形状是
// 「两份清单分叉」——下一次分叉可以分在任何一个字段上（新增一个可见字段只加到一边），
// 那时行为判据三档全绿，缺陷照样回来。所以这里守的是形状本身，不点名 Content/Reasoning/Arguments。
//
// 两条规则：
//   A. recall.go 里名字以 visible 开头的那一族函数中，**恰好一个**函数体引用消息字段
//      （字段名全集从 model.ChatMessage / model.ToolCall 的 AST 派生，不是手抄清单）。
//      两个 = 清单又分叉成两份；零个 = 这一族瞎了（改名、或把字段引用挪出 visible* 命名）。
//   B. 那个唯一定义者必须覆盖 Content / Reasoning / Arguments 三枚 —— 少了任何一枚，
//      缓存键与被缓存计算的输入集合就差一枚。
//      这三枚是「送进模型窗口的文本」的清单（Role/Name/ToolCallID 是路由信息，不是内容），
//      它是本围栏唯一的手写清单，因此额外要求这三枚**必须仍在派生全集里**：
//      结构体改名时这条判据要当场 Fatal 而不是悄悄放行。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// visibleFamilyPrefix 这一族的命名约定：定义者与两个读数者都以 visible 开头。
const visibleFamilyPrefix = "visible"

// visibleMustCover 见顶部规则 B 的理由。
var visibleMustCover = []string{"Content", "Reasoning", "Arguments"}

// messageFieldUniverse 从两个结构体的声明处派生字段名全集。
func messageFieldUniverse(t *testing.T) map[string]bool {
	t.Helper()
	files := []string{
		"../../client/model/chat_message.go",
		"../../client/model/tool_call.go",
	}
	want := map[string]bool{"ChatMessage": true, "ToolCall": true}
	out := map[string]bool{}
	hits := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读 %s 失败：%v —— 字段全集派生不出来，本围栏已经看不见东西了", f, err)
		}
		file, e := parser.ParseFile(token.NewFileSet(), f, src, 0)
		if e != nil {
			t.Fatalf("解析 %s 失败：%v", f, e)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok || !want[ts.Name.Name] {
				return true
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				return true
			}
			hits++
			for _, fld := range st.Fields.List {
				for _, nm := range fld.Names {
					out[nm.Name] = true
				}
			}
			return true
		})
	}
	if hits != 2 {
		t.Fatalf("只定位到 %d/2 个消息结构体声明：本围栏的字段全集派生已经对不上形状", hits)
	}
	if len(out) < 8 {
		t.Fatalf("派生出的字段名只有 %d 枚（<8）：字段清单解析不出东西，判据本身在红", len(out))
	}
	for _, k := range visibleMustCover {
		if !out[k] {
			t.Fatalf("手写清单里的 %s 已不在消息结构体字段全集中：字段被改名，本围栏失去抓手，请同步它", k)
		}
	}
	return out
}

// visibleFamilyFieldRefs 返回 visible* 一族里每个函数引用到的消息字段名集合。
func visibleFamilyFieldRefs(t *testing.T, universe map[string]bool) map[string]map[string]bool {
	t.Helper()
	src, err := os.ReadFile("recall.go")
	if err != nil {
		t.Fatalf("读 recall.go 失败: %v", err)
	}
	file, e := parser.ParseFile(token.NewFileSet(), "recall.go", src, 0)
	if e != nil {
		t.Fatalf("解析 recall.go 失败：%v", e)
	}
	out := map[string]map[string]bool{}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, visibleFamilyPrefix) {
			continue
		}
		refs := map[string]bool{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			se, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if _, isIdent := se.X.(*ast.Ident); isIdent && universe[se.Sel.Name] {
				refs[se.Sel.Name] = true
			}
			return true
		})
		out[fn.Name.Name] = refs
	}
	if len(out) < 2 {
		t.Fatalf("只扫到 %d 个 visible* 函数（<2）：这一族的命名约定变了，本围栏已经看不见东西", len(out))
	}
	return out
}

func TestFence_VisibleFieldListHasExactlyOneDefiner(t *testing.T) {
	universe := messageFieldUniverse(t)
	refs := visibleFamilyFieldRefs(t, universe)

	var definers []string
	for name, set := range refs {
		if len(set) > 0 {
			definers = append(definers, name)
		}
	}
	if len(definers) != 1 {
		t.Fatalf("「可见」的字段清单有 %d 个定义者（%v）：恰好一个才成立——两个意味着两份清单会分叉，"+
			"零个意味着这一族瞎了（定义者被改名，或字段引用被挪出 visible* 命名）", len(definers), definers)
	}

	got := refs[definers[0]]
	for _, k := range visibleMustCover {
		if !got[k] {
			t.Fatalf("唯一定义者 %s 没有引用 %s：缓存键的体量输入与被缓存计算的文本输入从此差一枚",
				definers[0], k)
		}
	}
}
