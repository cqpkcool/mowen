package impl

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// findBundledRG 从测试源码位置向上查找模块根（含 go.mod），再定位随包分发的
// .mowen/rg/rg.exe。用于在无 PATH rg、且测试二进制不在模块根的 CI/离线环境里，
// 仍能确定性地验证 rg 引擎路径。
func findBundledRG() string {
	_, thisFile, _, _ := runtime.Caller(0)
	dir := filepath.Dir(thisFile)
	for i := 0; i < 8; i++ {
		if fileExists(filepath.Join(dir, "go.mod")) {
			p := filepath.Join(dir, ".mowen", "rg", "rg.exe")
			if fileExists(p) {
				return p
			}
			return ""
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// forceRG 重置进程内 rg 缓存并强制走指定二进制（绕过 PATH / 测试 exe 目录限制）。
func forceRG(t *testing.T, bin string) {
	t.Helper()
	rgOnce = sync.Once{}
	rgCached = ""
	t.Setenv("MOWEN_RG_BIN", bin)
}

func matchJSON(path string, line int, text string) string {
	return `{"type":"match","data":{"path":{"text":` + strconv.Quote(path) + `},"line_number":` + strconv.Itoa(line) + `,"lines":{"text":` + strconv.Quote(text) + `}}}`
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
}

// containsAll 断言切片包含给定元素（顺序无关）。
func containsAll(got []string, want ...string) bool {
	for _, w := range want {
		ok := false
		for _, g := range got {
			if g == w {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func TestBuildRGArgs(t *testing.T) {
	base := rgOptions{
		pattern: "TODO", root: "/proj", limit: 50, hidden: true, timeoutSec: 30,
	}
	a := buildRGArgs(base)
	if !containsAll(a, "--json", "--line-number", "--with-filename", "--hidden",
		"--max-columns", "1000", "--max-columns-preview", "--", "TODO", "/proj") {
		t.Fatalf("base args 缺失关键项: %v", a)
	}
	// pattern 与 path 必须在 `--` 之后，且顺序为 pattern 在前、path 在后。
	dash := -1
	for i, s := range a {
		if s == "--" {
			dash = i
		}
	}
	if dash < 0 || a[dash+1] != "TODO" || a[dash+2] != "/proj" {
		t.Fatalf("pattern/path 未正确置于 -- 之后: %v", a)
	}

	// -i / -F / -C / --glob
	withOpts := rgOptions{pattern: "fn", root: "/p", ci: true, literal: true, context: 2, glob: "*.go", hidden: false, limit: 10}
	b := buildRGArgs(withOpts)
	if !containsAll(b, "--ignore-case", "--fixed-strings", "-C", "2", "--glob", "*.go") {
		t.Fatalf("带选项 args 缺失: %v", b)
	}
	if containsAll(b, "--hidden") {
		t.Fatalf("hidden=false 时不应出现 --hidden: %v", b)
	}
}

func TestHasRegexMeta(t *testing.T) {
	if !hasRegexMeta("a.b+") || !hasRegexMeta("func(") || !hasRegexMeta(`\d`) {
		t.Fatal("应识别为正则元字符")
	}
	if hasRegexMeta("hello world") || hasRegexMeta("TODO_2024") {
		t.Fatal("纯字面量不应被判为正则")
	}
}

// TestParseRGStream 不依赖外部 rg，用样例 --json 行验证解析、命中封顶与超长行截断。
func TestParseRGStream(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.go")
	bPath := filepath.Join(dir, "b.go")
	bigPath := filepath.Join(dir, "big.go")
	ctx := services.Of(dir) // workingDir 与 match 路径同根，Rel 才能正确相对化（含 Windows 盘符）
	noKill := func() {}

	lines := strings.Join([]string{
		`{"type":"begin","data":{}}`,
		matchJSON(aPath, 1, "one\n"),
		matchJSON(bPath, 5, "two\n"),
		matchJSON(aPath, 9, "three\n"),
		`{"type":"summary","data":{}}`,
	}, "\n")

	// 全量解析。
	ms, _, scanned, _, limitHit, lineCap := parseRGStream(strings.NewReader(lines),
		rgOptions{root: dir, limit: 100}, ctx, noKill)
	if scanned != 3 || len(ms) != 3 || limitHit || lineCap {
		t.Fatalf("全量解析异常: scanned=%d len=%d limitHit=%v lineCap=%v", scanned, len(ms), limitHit, lineCap)
	}
	if ms[0].rel != "a.go" || ms[0].line != 1 || ms[0].text != "one" {
		t.Fatalf("首条解析错误: %+v", ms[0])
	}

	// 命中封顶：limit=2 → 仅 2 条且 limitHit=true。
	ms2, _, _, _, limitHit2, _ := parseRGStream(strings.NewReader(lines),
		rgOptions{root: dir, limit: 2}, ctx, noKill)
	if len(ms2) != 2 || !limitHit2 {
		t.Fatalf("命中封顶失败: len=%d limitHit=%v", len(ms2), limitHit2)
	}

	// 超长行截断。
	big := matchJSON(bigPath, 1, strings.Repeat("x", rgMaxLineLen+50)+"\n")
	ms3, _, _, _, _, lineCap3 := parseRGStream(strings.NewReader(big),
		rgOptions{root: dir, limit: 100}, ctx, noKill)
	if !lineCap3 || len(ms3[0].text) != rgMaxLineLen+len(" …") {
		t.Fatalf("超长行未截断: lineCap=%v textLen=%d", lineCap3, len(ms3[0].text))
	}

	// files_only 去重。
	filesOnlyLines := strings.Join([]string{
		matchJSON(aPath, 1, "x\n"),
		matchJSON(aPath, 2, "y\n"),
		matchJSON(bPath, 1, "z\n"),
	}, "\n")
	ms4, fs4, _, _, _, _ := parseRGStream(strings.NewReader(filesOnlyLines),
		rgOptions{root: dir, limit: 100, filesOnly: true}, ctx, noKill)
	if len(ms4) != 2 || len(fs4) != 2 {
		t.Fatalf("files_only 去重失败: matches=%d fileset=%d", len(ms4), len(fs4))
	}
}

// TestGrepToolSearch 引擎无关：无论走 rg 还是纯 Go，匹配行的格式应一致（rel:line: text）。
func TestGrepToolSearch(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "srv.go", "package main\nfunc main() {\n  // MAGIC_MARKER hello\n}\n")
	writeFile(t, dir, "other.txt", "nothing here\n")

	out, err := NewGrepTool().Execute(
		jsonx.NewObject().
			Put("pattern", "MAGIC_MARKER").
			Put("glob", "*.go"),
		services.Of(dir))
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "srv.go:3:") || !strings.Contains(out, "MAGIC_MARKER hello") {
		t.Fatalf("未找到预期匹配行:\n%s", out)
	}
	if strings.Contains(out, "other.txt") {
		t.Fatalf("glob 未生效，错误命中 other.txt:\n%s", out)
	}
}

// TestGrepToolFilesMode 验证 output_mode=files 仅列文件。
func TestGrepToolFilesMode(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.go", "package a\n// MARK_X\n")
	writeFile(t, dir, "b.go", "package b\n// MARK_X\n")
	writeFile(t, dir, "c.txt", "MARK_X\n")

	out, err := NewGrepTool().Execute(
		jsonx.NewObject().
			Put("pattern", "MARK_X").
			Put("output_mode", "files"),
		services.Of(dir))
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "a.go") || !strings.Contains(out, "b.go") {
		t.Fatalf("files 模式未列出命中文件:\n%s", out)
	}
	// c.txt 不在 *.go 下（无 glob 时全搜，应出现）；仅校验 a/b 命中即可。
}

// TestGrepToolUsesRealRG 在装有 rg 的环境验证 rg 引擎路径；无 rg 时跳过。
func TestGrepToolUsesRealRG(t *testing.T) {
	if resolveRGPath() == "" {
		t.Skip("环境无 rg，跳过 rg 引擎集成测试（可装 rg 或设 MOWEN_RG_BOOTSTRAP=1 后重跑）")
	}
	dir := t.TempDir()
	writeFile(t, dir, "srv.go", "package main\nfunc main() {\n  // RG_MARKER world\n}\n")

	out, err := NewGrepTool().Execute(
		jsonx.NewObject().Put("pattern", "RG_MARKER"),
		services.Of(dir))
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "(rg)") {
		t.Fatalf("未走 rg 引擎:\n%s", out)
	}
	if !strings.Contains(out, "srv.go:3:") || !strings.Contains(out, "RG_MARKER world") {
		t.Fatalf("rg 引擎未返回预期匹配:\n%s", out)
	}
}

// TestGrepToolContextLines 验证 -C 上下文（仅在有 rg 时；无 rg 时跳过以保证确定性与离线速度）。
func TestGrepToolContextLines(t *testing.T) {
	if resolveRGPath() == "" {
		t.Skip("环境无 rg，跳过 -C 上下文集成测试")
	}
	dir := t.TempDir()
	writeFile(t, dir, "srv.go", "line1\nline2 marker\nline3\n")
	out, err := NewGrepTool().Execute(
		jsonx.NewObject().Put("pattern", "marker").Put("context", 1),
		services.Of(dir))
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "line1") || !strings.Contains(out, "line3") {
		t.Fatalf("-C 上下文未包含相邻行:\n%s", out)
	}
}

// TestGrepToolUsesBundledRG 确定性验证：直接指向随包下载的 .mowen/rg/rg.exe，
// 不依赖 PATH 或测试二进制所在目录，确保 rg 引擎路径在本机/CI 都能跑通。
func TestGrepToolUsesBundledRG(t *testing.T) {
	rg := findBundledRG()
	if rg == "" {
		t.Skip("未找到随包 rg.exe（.mowen/rg/rg.exe），跳过")
	}
	forceRG(t, rg)

	dir := t.TempDir()
	writeFile(t, dir, "srv.go", "package main\nfunc main() {\n  // RG_MARKER bundled\n}\n")

	out, err := NewGrepTool().Execute(
		jsonx.NewObject().Put("pattern", "RG_MARKER"),
		services.Of(dir))
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "(rg)") {
		t.Fatalf("未走 rg 引擎:\n%s", out)
	}
	if !strings.Contains(out, "srv.go:3:") || !strings.Contains(out, "RG_MARKER bundled") {
		t.Fatalf("rg 引擎未返回预期匹配:\n%s", out)
	}
}

// TestGrepToolBundledRGContext 验证 -C 上下文在真实 rg 下生效。
func TestGrepToolBundledRGContext(t *testing.T) {
	rg := findBundledRG()
	if rg == "" {
		t.Skip("未找到随包 rg.exe（.mowen/rg/rg.exe），跳过")
	}
	forceRG(t, rg)

	dir := t.TempDir()
	writeFile(t, dir, "srv.go", "line1\nline2 marker\nline3\n")
	out, err := NewGrepTool().Execute(
		jsonx.NewObject().Put("pattern", "marker").Put("context", 1),
		services.Of(dir))
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "line1") || !strings.Contains(out, "line3") {
		t.Fatalf("-C 上下文未包含相邻行:\n%s", out)
	}
}

// TestGrepToolFilePathIgnoresGlob 验证 path 指向具体文件时，glob 被自动忽略，
// 避免用户填了文件路径却被默认的 **/*.go 过滤掉（能力自检 demo 场景）。
func TestGrepToolFilePathIgnoresGlob(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "note.txt", "TODO: fix this\n")
	writeFile(t, dir, "srv.go", "// TODO in go\n")

	// path 是文件，glob 是 **/*.go：按旧逻辑 note.txt 会被 glob 过滤掉，
	// 修复后应忽略 glob，直接查该文件。
	out, err := NewGrepTool().Execute(
		jsonx.NewObject().
			Put("pattern", "TODO").
			Put("path", filepath.Join(dir, "note.txt")).
			Put("glob", "**/*.go"),
		services.Of(dir))
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "note.txt:1:") || !strings.Contains(out, "TODO: fix this") {
		t.Fatalf("path 为文件时应忽略 glob，但未命中 note.txt:\n%s", out)
	}
	if strings.Contains(out, "srv.go") {
		t.Fatalf("path 为文件时只应查该文件，错误命中其它文件:\n%s", out)
	}
}
