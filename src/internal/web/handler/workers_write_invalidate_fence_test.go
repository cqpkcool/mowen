package handler

// 第 9 轮 · P1-D 的**静态判据**（整类）：改 workers 行的每一个出口，都必须让那份读穿缓存失效。
//
// 为什么这条必须按整类守，而不是像过去那样「谁踩到修谁」：
// WorkerByID 是读穿缓存（worker_handler.go 的 workerCache），失效动作只有
// InvalidateWorkerCache 一个口子。本轮实测到的失效形状是：
//   · 保存 / 删除 worker / 改工作目录 三条出口都带了失效；
//   · 而第四个写出口 UpdateDefaultSession 的两处调用点都没带 ⇒
//     缓存可以继续说「默认会话是 X」而库里已经写着 ''；
//     更糟的是 update 的基座就是这份缓存，而 DAO 的 Update 是整行写回，
//     于是一次毫不相干的「保存员工设置」会把库里刚提交的那一列覆盖回旧快照的值。
// 这类缺陷的触发条件是「有人再加一条写出口」，而行为判据只可能覆盖已知的两条腿，
// 所以这里守的是配对关系本身：**每一条改行调用点，同函数内必须有针对同一个 worker 的失效**。
//
// 三条规则：
//   A. 改行方法名清单从 IWorkersDao 的接口声明派生（Update*/Delete* 前缀），不手写；
//      Create 不在内：新 id 在该键下不可能已有缓存条目，而删除路径已经失效过。
//   B. 站点在持有该缓存的包（本包）里 ⇒ 同函数必须出现 InvalidateWorkerCache，
//      且它带的那个 worker 标识必须与写调用参数里的基名对得上（失效错对象＝没失效）。
//   C. 站点在本包之外 ⇒ 必须在下面的豁免表里逐条点名并写清理由（默认空表；
//      新增未登记即红）。表里每条理由非空，且当前只有一条：冒烟 CLI 不持有这份缓存。
//   D. 下限闸：派生方法数、本包站点数各自带下界，扫描瞎了要当场红，不许把零违规当成功。

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// workersDaoIface 改行方法名清单的出处（接口声明，不是实现）。
const workersDaoIface = "IWorkersDao"

// mutatingPrefixes 「改行」的形状判据。Create 刻意不在内，理由见顶部规则 A。
var mutatingPrefixes = []string{"Update", "Delete"}

// invalidateFn 唯一的失效动作名。
const invalidateFn = "InvalidateWorkerCache"

// cacheOwnerDir 持有那份读穿缓存的包目录（相对模块根）。规则 B/C 就按这条线分。
// 用 var 而不是 const：filepath.Rel 在本机给反斜杠，分隔符必须跟着平台走。
var cacheOwnerDir = filepath.Join("internal", "web", "handler")

// cachelessWriteOutlets 规则 C 的豁免表：本包之外改 workers 行、且确实没有缓存可失效的站点。
// 键 = 相对模块根的文件路径 + "#" + 顶层函数名；值 = 为什么这里不需要失效（必须非空）。
var cachelessWriteOutlets = map[string]string{
	filepath.Join("cmd", "agent-smoke", "main.go") + "#main":
		"冒烟 CLI 在自己的进程里直接操作 DAO，WorkerHandler 的读穿缓存是 handler 包的私有字段，" +
			"这个进程既没有它也不会读到它——跨进程的分叉防护不在本围栏射程（见单实例锁那条设计）",
}

// exprBase 取一个表达式所依托的**基名**：w.ID→w、created.ID→created、wid→wid、字面量原样。
func exprBase(fset *token.FileSet, e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return exprBase(fset, v.X)
	case nil:
		return ""
	default:
		var sb strings.Builder
		_ = printer.Fprint(&sb, fset, e)
		return sb.String()
	}
}

func exprText(fset *token.FileSet, e ast.Expr) string {
	var sb strings.Builder
	_ = printer.Fprint(&sb, fset, e)
	return sb.String()
}

// deriveMutatingMethods 规则 A：从接口声明派生改行方法名。
func deriveMutatingMethods(t *testing.T) map[string]bool {
	t.Helper()
	path := filepath.Join("..", "..", "dao", "services", "worker.go")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v —— 方法清单派生不出来，本围栏已经看不见东西了", path, err)
	}
	file, e := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if e != nil {
		t.Fatalf("解析 %s 失败：%v", path, e)
	}
	out := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != workersDaoIface {
			return true
		}
		it, ok := ts.Type.(*ast.InterfaceType)
		if !ok {
			t.Fatalf("%s 不是接口声明：本围栏的靶子出处变了", workersDaoIface)
		}
		for _, m := range it.Methods.List {
			for _, nm := range m.Names {
				for _, p := range mutatingPrefixes {
					if strings.HasPrefix(nm.Name, p) {
						out[nm.Name] = true
					}
				}
			}
		}
		return true
	})
	if len(out) < 2 {
		t.Fatalf("从 %s 只派生出 %d 个改行方法（<2）：扫描已经看不见这一族，判据本身在红", workersDaoIface, len(out))
	}
	var hasUpdate, hasDelete bool
	for nm := range out {
		hasUpdate = hasUpdate || strings.HasPrefix(nm, "Update")
		hasDelete = hasDelete || strings.HasPrefix(nm, "Delete")
	}
	if !hasUpdate || !hasDelete {
		t.Fatalf("派生出的改行方法族缺 Update* 或 Delete*：%v —— 前缀清单与本包真实形状不符", out)
	}
	return out
}

type writeSite struct {
	relFile  string
	fn       string
	method   string
	bases    map[string]bool // 写调用参数里的基名（用来核对失效的是不是同一个 worker）
	inval    []map[string]bool
	invalPos []string
}

// collectSites 扫全模块，收集「改 workers 行」的调用点及其所在函数体内的失效动作。
func collectSites(t *testing.T, root string, methods map[string]bool) []writeSite {
	t.Helper()
	var sites []writeSite
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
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
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, e := os.ReadFile(p)
		if e != nil {
			return fmt.Errorf("读 %s 失败: %w", p, e)
		}
		file, e := parser.ParseFile(fset, p, src, 0)
		if e != nil {
			// 解析失败必须出声（第 7 轮立的口径）：跳过＝「这个文件里没有写出口」这条无罪结论看不见它。
			return fmt.Errorf("解析 %s 失败，围栏无法对它下结论：%w", p, e)
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return fmt.Errorf("换算相对路径失败 %s: %w", p, e)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var found []writeSite
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				se, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if !methods[se.Sel.Name] {
					return true
				}
				// 只看 workers 这个 DAO 上的调用：receiver 文本里必须带 workers/Workers 字段名，
				// 否则 tasks.Delete、sessions.Delete 这些同名动作会被误当靶子。
				recv := exprText(fset, se.X)
				if !strings.Contains(recv, "workers") && !strings.Contains(recv, "Workers") {
					return true
				}
				s := writeSite{relFile: rel, fn: fn.Name.Name, method: se.Sel.Name,
					bases: map[string]bool{}}
				for _, a := range call.Args {
					s.bases[exprBase(fset, a)] = true
				}
				found = append(found, s)
				return true
			})
			if len(found) == 0 {
				continue
			}
			// 同一函数里的失效动作（可能不止一处）。
			var invalidations []map[string]bool
			var positions []string
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				se, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || se.Sel.Name != invalidateFn {
					return true
				}
				bases := map[string]bool{}
				for _, a := range call.Args {
					bases[exprBase(fset, a)] = true
				}
				invalidations = append(invalidations, bases)
				positions = append(positions, fset.Position(call.Pos()).String())
				return true
			})
			for i := range found {
				found[i].inval = invalidations
				found[i].invalPos = positions
				sites = append(sites, found[i])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 workers 写出口失败：%v", err)
	}
	return sites
}

func TestFence_EveryWorkersRowWriteInvalidatesTheReadThroughCache(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "..")) // 用例 cwd = src/internal/web/handler ⇒ 根 = src
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	if fi, e := os.Stat(root); e != nil || !fi.IsDir() {
		t.Fatalf("扫描根 %s 不存在：这条围栏已经看不见东西了", root)
	}
	methods := deriveMutatingMethods(t)
	sites := collectSites(t, root, methods)

	var inCacheOwner, elsewhere int
	var offenders []string
	seenExempt := map[string]bool{}
	for _, s := range sites {
		if s.relFile == cacheOwnerDir || strings.HasPrefix(s.relFile, cacheOwnerDir+string(filepath.Separator)) {
			inCacheOwner++
			if len(s.inval) == 0 {
				offenders = append(offenders, fmt.Sprintf("%s#%s 调了 %s 却没有 %s（缓存与库从这里开始各说各话）",
					s.relFile, s.fn, s.method, invalidateFn))
				continue
			}
			var hit bool
			for _, bases := range s.inval {
				for b := range bases {
					if s.bases[b] {
						hit = true
					}
				}
			}
			if !hit {
				offenders = append(offenders, fmt.Sprintf("%s#%s 失效的 worker 标识（%v）与写调用参数（%v）对不上：失效错了对象＝没失效",
					s.relFile, s.fn, s.invalPos, keysOf(s.bases)))
			}
			continue
		}
		elsewhere++
		key := s.relFile + "#" + s.fn
		seenExempt[key] = true
		reason, ok := cachelessWriteOutlets[key]
		if !ok {
			offenders = append(offenders, fmt.Sprintf("%s 是本包之外的 workers 写出口却没有登记：%s#%s",
				s.relFile, s.relFile, s.fn))
			continue
		}
		if strings.TrimSpace(reason) == "" {
			offenders = append(offenders, fmt.Sprintf("豁免表里 %s 的理由是空的：豁免必须说清为什么这里不需要失效", key))
		}
	}

	if len(offenders) > 0 {
		t.Fatalf("workers 行有 %d 处写出口与读穿缓存的配对不成立：\n  %s",
			len(offenders), strings.Join(offenders, "\n  "))
	}
	// 豁免表也得是活的：表里留着一条早已被改掉/删掉的站点，等于给下一个同类缺陷预留了空位。
	for key := range cachelessWriteOutlets {
		if !seenExempt[key] {
			t.Fatalf("豁免表里的 %s 在本次扫描中已不存在：条目会掩盖后来挪到同一位置的写出口，请删掉它", key)
		}
	}
	// 下限闸（规则 D）：今天本包有 5 处（保存、删除、改工作目录、删默认会话清指针、惰性生成指针）。
	// 掉到下界以下说明扫描瞎了或靶子被改名，那不能算「违规清零」。
	if inCacheOwner < 4 {
		t.Fatalf("本包里只扫到 %d 个 workers 写出口（<4）：要么围栏看不见新的形状了，要么靶子方法名被改，判据本身在红", inCacheOwner)
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
