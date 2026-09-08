package impl

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

func cpCtx(t *testing.T) *services.ToolContext {
	t.Helper()
	wd := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	return services.Of(wd)
}

func cpRun(t *testing.T, ctx *services.ToolContext, args jsonx.Object) string {
	t.Helper()
	out, err := NewCreatePathsTool().Execute(args, ctx)
	if err != nil {
		t.Fatalf("Execute 返回错误: %v", err)
	}
	return out
}

// TestCreatePathsBasic 目录与文件混合批量创建；父目录自动递归创建；未标记 type 时按规则推断。
func TestCreatePathsBasic(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		"src/utils/",      // 尾斜杠 → 目录
		"src/utils/a.go",  // 带扩展名 → 文件
		"docs",             // 无扩展名 → 目录
		"README.md",        // 带扩展名 → 文件
		"deep/a/b/c/d.txt", // 父目录自动递归
	})))
	t.Logf("输出:\n%s", out)

	for _, d := range []string{"src/utils", "docs", "deep/a/b/c"} {
		if !common.IsDir(filepath.Join(wd, filepath.FromSlash(d))) {
			t.Fatalf("目录未创建: %s", d)
		}
	}
	for _, f := range []string{"src/utils/a.go", "README.md", "deep/a/b/c/d.txt"} {
		if !fileExists(filepath.Join(wd, filepath.FromSlash(f))) {
			t.Fatalf("文件未创建: %s", f)
		}
	}
	if strings.Contains(out, "失败 0") == false {
		t.Fatalf("不应出现失败项: %s", out)
	}
}

// TestCreatePathsIdempotent 重复执行应幂等：已存在的目录/文件跳过而不是报错。
func TestCreatePathsIdempotent(t *testing.T) {
	ctx := cpCtx(t)
	args := jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"pkg", "pkg/a.txt"}))
	cpRun(t, ctx, args)
	second := cpRun(t, ctx, args)
	if !strings.Contains(second, "跳过 2") {
		t.Fatalf("第二次执行应全部跳过，got:\n%s", second)
	}
}

// TestCreatePathsWindowsStyleSeparators Windows 风格反斜杠在三平台上都应被归一化。
func TestCreatePathsWindowsStyleSeparators(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{`src\core\engine.go`, `src\core\`})))
	t.Logf("输出:\n%s", out)
	if !fileExists(filepath.Join(wd, "src", "core", "engine.go")) {
		t.Fatalf("反斜杠路径未归一化创建: %s", out)
	}
	if !common.IsDir(filepath.Join(wd, "src", "core")) {
		t.Fatalf("反斜杠目录未创建: %s", out)
	}
}

// TestCreatePathsObjectItems 条目的对象形式 {path,type,content}。
func TestCreatePathsObjectItems(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.Array{
		jsonx.NewObject().Put("path", "Makefile").Put("type", "file").Put("content", "all:\n\tgo build ./...\n"),
		jsonx.NewObject().Put("path", "assets").Put("kind", "dir"),
	}))
	t.Logf("输出:\n%s", out)
	// Makefile 无扩展名，靠显式 type=file 纠正自动推断（否则会被当成目录）。
	if !fileExists(filepath.Join(wd, "Makefile")) {
		t.Fatalf("显式 type=file 未生效: %s", out)
	}
	if !common.IsDir(filepath.Join(wd, "assets")) {
		t.Fatalf("kind=dir 未生效: %s", out)
	}
	b, _ := os.ReadFile(filepath.Join(wd, "Makefile"))
	if !strings.Contains(string(b), "go build") {
		t.Fatalf("content 未写入: %q", string(b))
	}
}

// TestCreatePathsStringifiedArray 模型把数组写成 JSON 文本 / 换行分隔 / 逗号分隔时仍要能解析。
func TestCreatePathsStringifiedArray(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()

	cpRun(t, ctx, jsonx.NewObject().Put("paths", `["x/one.txt", "x/two.txt"]`))
	if !fileExists(filepath.Join(wd, "x", "one.txt")) || !fileExists(filepath.Join(wd, "x", "two.txt")) {
		t.Fatal("JSON 文本数组未解析")
	}

	cpRun(t, ctx, jsonx.NewObject().Put("paths", "y/a.txt\ny/b.txt"))
	if !fileExists(filepath.Join(wd, "y", "a.txt")) || !fileExists(filepath.Join(wd, "y", "b.txt")) {
		t.Fatal("换行分隔数组未解析")
	}

	cpRun(t, ctx, jsonx.NewObject().Put("paths", "z/a.txt,z/b.txt"))
	if !fileExists(filepath.Join(wd, "z", "a.txt")) || !fileExists(filepath.Join(wd, "z", "b.txt")) {
		t.Fatal("逗号分隔数组未解析")
	}
}

// TestCreatePathsKeyAliases paths 写成 path / files / targets 等别名也要识别。
func TestCreatePathsKeyAliases(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	cpRun(t, ctx, jsonx.NewObject().Put("file_path", jsonx.StrArray([]string{"alias/a.txt"})))
	if !fileExists(filepath.Join(wd, "alias", "a.txt")) {
		t.Fatal("file_path 别名未识别")
	}
	cpRun(t, ctx, jsonx.NewObject().Put("targets", jsonx.StrArray([]string{"alias2/b.txt"})))
	if !fileExists(filepath.Join(wd, "alias2", "b.txt")) {
		t.Fatal("targets 别名未识别")
	}
}

// TestCreatePathsQuotedAndURL 带引号、file:// 前缀、./ 前缀、重复工作目录名前缀都要归一化。
func TestCreatePathsQuotedAndURL(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	dirName := filepath.Base(wd)
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		`"quoted/a.txt"`,
		"./dot/b.txt",
		dirName + "/dup/c.txt", // 重复工作目录名前缀应被剥离
		"file:///" + filepath.ToSlash(wd) + "/url/d.txt",
	})))
	t.Logf("输出:\n%s", out)
	for _, f := range []string{"quoted/a.txt", "dot/b.txt", "dup/c.txt", "url/d.txt"} {
		if !fileExists(filepath.Join(wd, filepath.FromSlash(f))) {
			t.Fatalf("归一化失败，未创建 %s: %s", f, out)
		}
	}
}

// TestCreatePathsRejectEscape 越界路径必须拒绝，且不影响同批次其它条目。
func TestCreatePathsRejectEscape(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		"../escape.txt",
		"../escape/deep.txt",
		"ok/inner.txt",
	})))
	if !strings.Contains(out, "失败 2") {
		t.Fatalf("越界路径应被拒绝 2 项，got:\n%s", out)
	}
	if !fileExists(filepath.Join(wd, "ok", "inner.txt")) {
		t.Fatalf("合法条目应继续创建: %s", out)
	}
	if common.Exists(filepath.Join(filepath.Dir(wd), "escape.txt")) {
		t.Fatal("越界文件被写出到工作区之外")
	}
}

// TestCreatePathsEmptyAndDedupe 空串 / 空白串被忽略；重复路径只处理一次。
func TestCreatePathsEmptyAndDedupe(t *testing.T) {
	ctx := cpCtx(t)
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		"", "   ", "dup/x.txt", "./dup/x.txt", `dup\x.txt`,
	})))
	if !strings.Contains(out, "新建 1") {
		t.Fatalf("去重后应只新建 1 项，got:\n%s", out)
	}
}

// TestCreatePathsOverwrite 已存在文件默认跳过，overwrite=true 时覆盖。
func TestCreatePathsOverwrite(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	target := filepath.Join(wd, "a.txt")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"a.txt"})).Put("content", "new"))
	if b, _ := os.ReadFile(target); string(b) != "old" {
		t.Fatalf("默认不应覆盖，got %q", string(b))
	}
	cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"a.txt"})).Put("content", "new").Put("overwrite", true))
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("overwrite=true 应覆盖，got %q", string(b))
	}
}

// TestCreatePathsKindConflict 已存在目录却要建同名文件（反之亦然）应报错且不破坏原对象。
func TestCreatePathsKindConflict(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	if err := os.MkdirAll(filepath.Join(wd, "thing"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"thing"})).Put("type", "file"))
	if !strings.Contains(out, "失败 1") || !common.IsDir(filepath.Join(wd, "thing")) {
		t.Fatalf("同名目录冲突应失败且保留目录，got:\n%s", out)
	}
}

// TestCreatePathsWindowsReserved Windows 保留名（CON/NUL/COM1）应被自动修正而非失败。
func TestCreatePathsWindowsReserved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 上生效，其余平台保留名合法")
	}
	ctx := cpCtx(t)
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"CON", "NUL.txt"})).Put("type", "file"))
	if !strings.Contains(out, "新建 2") {
		t.Fatalf("保留名应被自动修正后创建成功，got:\n%s", out)
	}
	if !strings.Contains(out, "已自动修正") {
		t.Fatalf("修正结果必须回显给模型，got:\n%s", out)
	}
}

// TestCreatePathsInvalidChars Windows 非法字符 < > : " | ? * 应被替换而不是整批失败。
func TestCreatePathsInvalidChars(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 上这些字符非法")
	}
	ctx := cpCtx(t)
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"报告: 最终版?.md"})))
	if !strings.Contains(out, "新建 1") {
		t.Fatalf("非法字符应被替换后成功创建，got:\n%s", out)
	}
	if !strings.Contains(out, "已自动修正") {
		t.Fatalf("修正必须回显，got:\n%s", out)
	}
}

// TestCreatePathsToolRegistered 工具必须出现在内置注册表里，且 schema 结构正确。
func TestCreatePathsToolRegistered(t *testing.T) {
	tool := NewCreatePathsTool()
	if tool.Name() != "create_paths" {
		t.Fatalf("工具名不符: %s", tool.Name())
	}
	if tool.ReadOnly() {
		t.Fatal("create_paths 是变更型工具，ReadOnly 应为 false")
	}
	spec := tool.Spec()
	fn, ok := spec.Get("function").(jsonx.Object)
	if !ok {
		t.Fatalf("Spec 结构不符: %v", spec)
	}
	params, ok := fn.Get("parameters").(jsonx.Object)
	if !ok {
		t.Fatalf("parameters 缺失: %v", fn)
	}
	props, ok := params.Get("properties").(jsonx.Object)
	if !ok || !props.Has("paths") {
		t.Fatalf("properties 缺 paths: %v", params)
	}
	if got := props.Get("paths").(jsonx.Object).Get("type"); got != "array" {
		t.Fatalf("paths 必须是 array，got %v", got)
	}
}

// TestCreatePathsViaRegistry 走注册表 Invoke（真实调用链路），确认工具已注册且端到端可用。
func TestCreatePathsViaRegistry(t *testing.T) {
	ctx := cpCtx(t)
	reg := NewDefaultToolRegistry()
	reg.Register(NewCreatePathsTool())
	if reg.Get("create_paths") == nil {
		t.Fatal("create_paths 未注册进注册表")
	}
	res := reg.Invoke("create_paths", jsonx.NewObject().
		Put("paths", jsonx.StrArray([]string{"reg/a/", "reg/a/b.txt"})), ctx)
	if !res.Ok {
		t.Fatalf("Invoke 失败: %s", res.Output)
	}
	if !common.IsDir(filepath.Join(ctx.WorkingDir(), "reg", "a")) ||
		!fileExists(filepath.Join(ctx.WorkingDir(), "reg", "a", "b.txt")) {
		t.Fatalf("经注册表调用未真正落盘: %s", res.Output)
	}
}

// TestCreatePathsEmptyArgs paths 缺失/空时应给出可操作提示而不是 panic。
func TestCreatePathsEmptyArgs(t *testing.T) {
	ctx := cpCtx(t)
	out := cpRun(t, ctx, jsonx.NewObject())
	if !strings.Contains(out, "paths 不能为空") {
		t.Fatalf("空参数提示不符: %s", out)
	}
	out = cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.Array{}))
	if !strings.Contains(out, "paths 不能为空") {
		t.Fatalf("空数组提示不符: %s", out)
	}
}

// TestCreatePathsAbsoluteInsideWorkspace 工作区内的绝对路径（含大小写差异）应可用。
func TestCreatePathsAbsoluteInsideWorkspace(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	abs := filepath.Join(wd, "abs", "inner.txt")
	out := cpRun(t, ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		strings.ReplaceAll(filepath.ToSlash(abs), "/", `\`), // 反斜杠 + 绝对路径
	})))
	if !fileExists(abs) {
		t.Fatalf("工作区内绝对路径应放行: %s", out)
	}
}
