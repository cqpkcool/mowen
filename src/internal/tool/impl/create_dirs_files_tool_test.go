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

func cpRun(t *testing.T, name string, ctx *services.ToolContext, args jsonx.Object) string {
	t.Helper()
	var tool services.Tool
	switch name {
	case "create_dirs":
		tool = NewCreateDirsTool()
	case "create_files":
		tool = NewCreateFilesTool()
	default:
		t.Fatalf("未知工具: %s", name)
	}
	out, err := tool.Execute(args, ctx)
	if err != nil {
		t.Fatalf("Execute 返回错误: %v", err)
	}
	return out
}

// TestCreateDirsBasic 批量建目录；父目录自动递归创建。
func TestCreateDirsBasic(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		"src/utils/",   // 尾斜杠 → 目录
		"docs",         // 无扩展名 → 目录
		"deep/a/b/c/d", // 父目录自动递归
	})))
	t.Logf("输出:\n%s", out)
	for _, d := range []string{"src/utils", "docs", "deep/a/b/c/d"} {
		if !common.IsDir(filepath.Join(wd, filepath.FromSlash(d))) {
			t.Fatalf("目录未创建: %s", d)
		}
	}
	if !strings.Contains(out, "失败 0") {
		t.Fatalf("不应出现失败项: %s", out)
	}
}

// TestCreateFilesBasic 批量建空文件；父目录自动递归创建。
func TestCreateFilesBasic(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, "create_files", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		"src/utils/a.go", // 带扩展名 → 文件
		"README.md",      // 带扩展名 → 文件
		"deep/a/b/c/d.txt",
	})))
	t.Logf("输出:\n%s", out)
	for _, f := range []string{"src/utils/a.go", "README.md", "deep/a/b/c/d.txt"} {
		p := filepath.Join(wd, filepath.FromSlash(f))
		if !fileExists(p) {
			t.Fatalf("文件未创建: %s", f)
		}
		if b, _ := os.ReadFile(p); len(b) != 0 {
			t.Fatalf("create_files 应创建空文件，但内容非空: %s", f)
		}
	}
	if !strings.Contains(out, "失败 0") {
		t.Fatalf("不应出现失败项: %s", out)
	}
}

// TestCreateDirsSchemaDefault 校验 schema 上声明了 paths.default（能力自检界面据此预填测试数据）。
func TestCreateDirsSchemaDefault(t *testing.T) {
	check := func(tool services.Tool, want []string) {
		params := tool.Parameters()
		props, ok := params.Get("properties").(jsonx.Object)
		if !ok {
			t.Fatalf("工具 %s 缺 properties", tool.Name())
		}
		pathsProp, ok := props.Get("paths").(jsonx.Object)
		if !ok {
			t.Fatalf("工具 %s 缺 paths 参数", tool.Name())
		}
		def, ok := pathsProp.Get("default").(jsonx.Array)
		if !ok || def == nil {
			t.Fatalf("工具 %s 的 paths 未声明 default（能力自检将无预填样例）", tool.Name())
		}
		got := make([]string, 0, def.Size())
		for i := 0; i < def.Size(); i++ {
			got = append(got, def.Str(i))
		}
		if len(got) != len(want) {
			t.Fatalf("工具 %s default 条目数=%d, want %d (%v)", tool.Name(), len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("工具 %s default[%d]=%q, want %q", tool.Name(), i, got[i], want[i])
			}
		}
	}
	check(NewCreateDirsTool(), []string{"test_dir/sub1", "test_dir/sub2"})
	check(NewCreateFilesTool(), []string{"test_dir/a.txt", "test_dir/b.txt"})
}

// TestCreateDirsIdempotent 重复执行应幂等：已存在的目录跳过而不是报错。
func TestCreateDirsIdempotent(t *testing.T) {
	ctx := cpCtx(t)
	args := jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"pkg", "pkg/a"}))
	cpRun(t, "create_dirs", ctx, args)
	second := cpRun(t, "create_dirs", ctx, args)
	if !strings.Contains(second, "跳过 2") {
		t.Fatalf("第二次执行应全部跳过，got:\n%s", second)
	}
}

// TestCreateFilesIdempotent 重复执行应幂等：已存在的文件跳过而不是报错。
func TestCreateFilesIdempotent(t *testing.T) {
	ctx := cpCtx(t)
	args := jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"pkg/a.txt"}))
	cpRun(t, "create_files", ctx, args)
	second := cpRun(t, "create_files", ctx, args)
	if !strings.Contains(second, "跳过 1") {
		t.Fatalf("第二次执行应跳过，got:\n%s", second)
	}
}

// TestCreateDirsWindowsStyleSeparators Windows 风格反斜杠在三平台上都应被归一化。
func TestCreateDirsWindowsStyleSeparators(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{`src\core\`})))
	t.Logf("输出:\n%s", out)
	if !common.IsDir(filepath.Join(wd, "src", "core")) {
		t.Fatalf("反斜杠目录未创建: %s", out)
	}
}

// TestCreateFilesWindowsStyleSeparators Windows 风格反斜杠在三平台上都应被归一化。
func TestCreateFilesWindowsStyleSeparators(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, "create_files", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{`src\core\engine.go`})))
	t.Logf("输出:\n%s", out)
	if !fileExists(filepath.Join(wd, "src", "core", "engine.go")) {
		t.Fatalf("反斜杠文件未归一化创建: %s", out)
	}
}

// TestCreateDirsStringifiedArray 模型把数组写成 JSON 文本 / 换行分隔 / 逗号分隔时仍要能解析。
func TestCreateDirsStringifiedArray(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", `["x/one", "x/two"]`))
	if !common.IsDir(filepath.Join(wd, "x", "one")) || !common.IsDir(filepath.Join(wd, "x", "two")) {
		t.Fatal("JSON 文本数组未解析")
	}
	cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", "y/a\ny/b"))
	if !common.IsDir(filepath.Join(wd, "y", "a")) || !common.IsDir(filepath.Join(wd, "y", "b")) {
		t.Fatal("换行分隔数组未解析")
	}
	cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", "z/a,z/b"))
	if !common.IsDir(filepath.Join(wd, "z", "a")) || !common.IsDir(filepath.Join(wd, "z", "b")) {
		t.Fatal("逗号分隔数组未解析")
	}
}

// TestCreateDirsKeyAliases paths 写成 path / dirs / targets 等别名也要识别。
func TestCreateDirsKeyAliases(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("path", jsonx.StrArray([]string{"alias"})))
	if !common.IsDir(filepath.Join(wd, "alias")) {
		t.Fatal("path 别名未识别")
	}
	cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("dirs", jsonx.StrArray([]string{"alias2"})))
	if !common.IsDir(filepath.Join(wd, "alias2")) {
		t.Fatal("dirs 别名未识别")
	}
}

// TestCreateDirsQuotedAndURL 带引号、file:// 前缀、./ 前缀、重复工作目录名前缀都要归一化。
func TestCreateDirsQuotedAndURL(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	dirName := filepath.Base(wd)
	out := cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		`"quoted/sub"`,
		"./dot/sub",
		dirName + "/dup/sub", // 重复工作目录名前缀应被剥离
		"file:///" + filepath.ToSlash(wd) + "/url/sub",
	})))
	t.Logf("输出:\n%s", out)
	for _, d := range []string{"quoted/sub", "dot/sub", "dup/sub", "url/sub"} {
		if !common.IsDir(filepath.Join(wd, filepath.FromSlash(d))) {
			t.Fatalf("归一化失败，未创建 %s: %s", d, out)
		}
	}
}

// TestCreateDirsRejectEscape 越界路径必须拒绝，且不影响同批次其它条目。
func TestCreateDirsRejectEscape(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		"../escape",
		"../escape/deep",
		"ok/inner",
	})))
	if !strings.Contains(out, "失败 2") {
		t.Fatalf("越界路径应被拒绝 2 项，got:\n%s", out)
	}
	if !common.IsDir(filepath.Join(wd, "ok", "inner")) {
		t.Fatalf("合法条目应继续创建: %s", out)
	}
	if common.Exists(filepath.Join(filepath.Dir(wd), "escape")) {
		t.Fatal("越界目录被创建到工作区之外")
	}
}

// TestCreateFilesRejectEscape 越界路径必须拒绝，且不影响同批次其它条目。
func TestCreateFilesRejectEscape(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	out := cpRun(t, "create_files", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		"../escape.txt",
		"ok/inner.txt",
	})))
	if !strings.Contains(out, "失败 1") {
		t.Fatalf("越界路径应被拒绝 1 项，got:\n%s", out)
	}
	if !fileExists(filepath.Join(wd, "ok", "inner.txt")) {
		t.Fatalf("合法条目应继续创建: %s", out)
	}
	if common.Exists(filepath.Join(filepath.Dir(wd), "escape.txt")) {
		t.Fatal("越界文件被写出到工作区之外")
	}
}

// TestCreateDirsEmptyAndDedupe 空串 / 空白串被忽略；重复路径只处理一次。
func TestCreateDirsEmptyAndDedupe(t *testing.T) {
	ctx := cpCtx(t)
	out := cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		"", "   ", "dup/x", "./dup/x", `dup\x`,
	})))
	if !strings.Contains(out, "新建 1") {
		t.Fatalf("去重后应只新建 1 项，got:\n%s", out)
	}
}

// TestCreateFilesEmptyArgs paths 缺失/空时应给出可操作提示而不是 panic。
func TestCreateFilesEmptyArgs(t *testing.T) {
	ctx := cpCtx(t)
	tool := NewCreateFilesTool()
	for _, args := range []jsonx.Object{jsonx.NewObject(), jsonx.NewObject().Put("paths", jsonx.Array{})} {
		out, err := tool.Execute(args, ctx)
		if err == nil {
			t.Fatalf("空参数应返回错误，got out=%q", out)
		}
		if !strings.Contains(err.Error(), "paths 不能为空") {
			t.Fatalf("空参数提示不符: %s", err.Error())
		}
	}
}

// TestCreateDirsToolRegistered 工具必须出现在内置注册表里，且 schema 结构正确。
func TestCreateDirsToolRegistered(t *testing.T) {
	tool := NewCreateDirsTool()
	if tool.Name() != "create_dirs" {
		t.Fatalf("工具名不符: %s", tool.Name())
	}
	if tool.ReadOnly() {
		t.Fatal("create_dirs 是变更型工具，ReadOnly 应为 false")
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

// TestCreateFilesToolRegistered 文件工具 schema 同样为 array 参数。
func TestCreateFilesToolRegistered(t *testing.T) {
	tool := NewCreateFilesTool()
	if tool.Name() != "create_files" {
		t.Fatalf("工具名不符: %s", tool.Name())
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

// TestCreateDirsViaRegistry 走注册表 Invoke（真实调用链路），确认工具已注册且端到端可用。
func TestCreateDirsViaRegistry(t *testing.T) {
	ctx := cpCtx(t)
	reg := NewDefaultToolRegistry()
	reg.Register(NewCreateDirsTool())
	if reg.Get("create_dirs") == nil {
		t.Fatal("create_dirs 未注册进注册表")
	}
	res := reg.Invoke("create_dirs", jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"reg/a/", "reg/a/b"})), ctx)
	if !res.Ok {
		t.Fatalf("Invoke 失败: %s", res.Output)
	}
	if !common.IsDir(filepath.Join(ctx.WorkingDir(), "reg", "a", "b")) {
		t.Fatalf("经注册表调用未真正落盘: %s", res.Output)
	}
}

// TestCreateFilesViaRegistry 走注册表 Invoke（真实调用链路），确认 create_files 端到端可用。
func TestCreateFilesViaRegistry(t *testing.T) {
	ctx := cpCtx(t)
	reg := NewDefaultToolRegistry()
	reg.Register(NewCreateFilesTool())
	if reg.Get("create_files") == nil {
		t.Fatal("create_files 未注册进注册表")
	}
	res := reg.Invoke("create_files", jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"reg/a/b.txt"})), ctx)
	if !res.Ok {
		t.Fatalf("Invoke 失败: %s", res.Output)
	}
	if !fileExists(filepath.Join(ctx.WorkingDir(), "reg", "a", "b.txt")) {
		t.Fatalf("经注册表调用未真正落盘: %s", res.Output)
	}
}

// TestCreateFilesAbsoluteInsideWorkspace 工作区内的绝对路径（含大小写差异）应可用。
func TestCreateFilesAbsoluteInsideWorkspace(t *testing.T) {
	ctx := cpCtx(t)
	wd := ctx.WorkingDir()
	abs := filepath.Join(wd, "abs", "inner.txt")
	out := cpRun(t, "create_files", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{
		strings.ReplaceAll(filepath.ToSlash(abs), "/", `\`), // 反斜杠 + 绝对路径
	})))
	if !fileExists(abs) {
		t.Fatalf("工作区内绝对路径应放行: %s", out)
	}
}

// TestCreateDirsWindowsReserved Windows 保留名（CON/NUL/COM1）应被自动修正而非失败。
func TestCreateDirsWindowsReserved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 上生效，其余平台保留名合法")
	}
	ctx := cpCtx(t)
	out := cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"CON", "NUL"})))
	if !strings.Contains(out, "新建 2") {
		t.Fatalf("保留名应被自动修正后创建成功，got:\n%s", out)
	}
	if !strings.Contains(out, "已自动修正") {
		t.Fatalf("修正结果必须回显给模型，got:\n%s", out)
	}
}

// TestCreateDirsInvalidChars Windows 非法字符 < > : " | ? * 应被替换而不是整批失败。
func TestCreateDirsInvalidChars(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 上这些字符非法")
	}
	ctx := cpCtx(t)
	out := cpRun(t, "create_dirs", ctx, jsonx.NewObject().Put("paths", jsonx.StrArray([]string{"报告: 最终版?"})))
	if !strings.Contains(out, "新建 1") {
		t.Fatalf("非法字符应被替换后成功创建，got:\n%s", out)
	}
	if !strings.Contains(out, "已自动修正") {
		t.Fatalf("修正必须回显，got:\n%s", out)
	}
}
