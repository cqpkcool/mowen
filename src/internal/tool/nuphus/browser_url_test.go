package nuphus

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 验证 browser_navigate 对工作目录相对写法的容错归一化。
func TestNormalizeBrowserURL(t *testing.T) {
	const wd = "/home/user/work"
	cases := []struct {
		name, in, want string
	}{
		{"相对点斜杠", "file:///./solar-system.html", "file:///home/user/work/solar-system.html"},
		{"相对点斜杠双斜杠", "file://./solar-system.html", "file:///home/user/work/solar-system.html"},
		{"裸文件名", "file:///solar-system.html", "file:///home/user/work/solar-system.html"},
		{"带子目录相对", "file:///solar-system/index.html", "file:///home/user/work/solar-system/index.html"},
		{"无scheme裸路径", "./solar-system.html", "file:///home/user/work/solar-system.html"},
		{"绝对windows", "file:///C:/Users/x/a.html", "file:///C:/Users/x/a.html"},
		{"绝对unix(windows运行时归一到工作目录)", "file:///home/x/a.html", "file:///home/user/work/home/x/a.html"},
		{"http保持", "https://example.com/a", "https://example.com/a"},
		{"data保持", "data:text/html,<b>x</b>", "data:text/html,<b>x</b>"},
		{"权威形式保持", "file://host/share/a.html", "file://host/share/a.html"},
		{"空串", "", ""},
	}
	for _, c := range cases {
		got := normalizeBrowserURL(c.in, wd)
		if got != c.want {
			t.Errorf("%s: normalizeBrowserURL(%q)=%q, want %q", c.name, c.in, got, c.want)
		}
	}
}

// 验证 file:// 地址到本地路径的还原（windows 盘符，含缺斜杠写法 / 权威形式）。
func TestLocalPathOfFileURL(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		want   string
		wantOK bool
	}{
		{"windows盘符标准", "file:///C:/Users/x/a.html", `C:\Users\x\a.html`, true},
		{"windows盘符缺斜杠", "file://C:/Users/x/a.html", `C:\Users\x\a.html`, true},
		{"http忽略", "https://example.com/a", "", false},
		{"权威形式忽略", "file://host/share/a.html", "", false},
		{"空串", "", "", false},
	}
	for _, c := range cases {
		got, ok := localPathOfFileURL(c.in)
		if ok != c.wantOK || got != c.want {
			t.Errorf("%s: localPathOfFileURL(%q)=(%q,%v), want (%q,%v)", c.name, c.in, got, ok, c.want, c.wantOK)
		}
	}
}

// 验证对不存在的本地文件给出友好报错，对存在的文件放行。
func TestValidateFileURL(t *testing.T) {
	// 已存在的文件
	dir := t.TempDir()
	existing := dir + "/ok.html"
	if err := os.WriteFile(existing, []byte("<html/>"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := validateFileURL("file://" + filepath.ToSlash(existing)); err != nil {
		t.Errorf("存在的文件应放行，但报错了: %v", err)
	}
	if err := validateFileURL("https://example.com/a"); err != nil {
		t.Errorf("非 file 协议应放行: %v", err)
	}
	if err := validateFileURL("file://host/share/a.html"); err != nil {
		t.Errorf("权威形式应放行: %v", err)
	}

	// 不存在的文件：应返回包含「文件不存在」的友好报错
	missing := dir + "/nope.html"
	err := validateFileURL("file://" + filepath.ToSlash(missing))
	if err == nil {
		t.Fatal("不存在的文件应报错，但没有")
	}
	if !strings.Contains(err.Error(), "文件不存在") {
		t.Errorf("报错应提示文件不存在，实际: %v", err)
	}
	if !strings.Contains(err.Error(), "文件不存在") {
		t.Errorf("报错应提示文件不存在，实际: %v", err)
	}
}

// 验证「根下裸文件名 file:///filename」先查字面根位置、不存在则回退工作目录。
func TestResolveBrowserURL(t *testing.T) {
	dir := t.TempDir()
	want := "file://" + filepath.ToSlash(filepath.Join(dir, "solar-system.html"))

	// 根位置不存在 → 回退工作目录
	if got := resolveBrowserURL("file:///solar-system.html", dir); got != want {
		t.Errorf("根下裸文件名应回退到工作目录: got %q want %q", got, want)
	}
	// 工作目录里确有该文件时：仍解析到工作目录版本
	if err := os.WriteFile(filepath.Join(dir, "solar-system.html"), []byte("<html/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveBrowserURL("file:///solar-system.html", dir); got != want {
		t.Errorf("文件在 wd 存在时应解析到 wd: got %q want %q", got, want)
	}
	// 相对写法 ./ 不受影响，仍解析到 wd
	if got := resolveBrowserURL("file:///./solar-system.html", dir); got != want {
		t.Errorf("./ 相对写法应解析到 wd: got %q want %q", got, want)
	}
	// 绝对路径不触发回退
	abs := "file:///C:/Users/x/a.html"
	if got := resolveBrowserURL(abs, dir); got != abs {
		t.Errorf("绝对路径应原样: got %q want %q", got, abs)
	}
	// 非 file 协议原样
	httpURL := "https://example.com/a"
	if got := resolveBrowserURL(httpURL, dir); got != httpURL {
		t.Errorf("http 应原样: got %q want %q", got, httpURL)
	}
	// 带子目录的相对路径：根位置不存在 → 回退工作目录
	subWant := "file://" + filepath.ToSlash(filepath.Join(dir, "solar-system/index.html"))
	if got := resolveBrowserURL("file:///solar-system/index.html", dir); got != subWant {
		t.Errorf("带子目录相对路径应回退到工作目录: got %q want %q", got, subWant)
	}
	// 子目录文件在 wd 存在时：解析到 wd 版本
	subDir := filepath.Join(dir, "solar-system")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "index.html"), []byte("<html/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveBrowserURL("file:///solar-system/index.html", dir); got != subWant {
		t.Errorf("子目录文件在 wd 存在时应解析到 wd: got %q want %q", got, subWant)
	}
}

// 验证 resolveInputFile：file:///x、相对写法解析到工作目录并校验存在性（与 read_file 一致的 file:// 容错）。
func TestResolveInputFile(t *testing.T) {
	dir := t.TempDir()
	ctx := services.New(dir, "", "", nil, nil, nil)
	if err := os.WriteFile(filepath.Join(dir, "ok.html"), []byte("<html/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "ok.html")

	// file:///ok.html（根下裸文件名）→ 解析到工作目录
	if got, err := resolveInputFile(ctx, "file:///ok.html"); err != nil || got != want {
		t.Errorf("file:///ok.html 应解析到工作目录: got=%q err=%v want=%q", got, err, want)
	}
	// 平铺相对写法
	if got, err := resolveInputFile(ctx, "ok.html"); err != nil || got != want {
		t.Errorf("ok.html 应解析到工作目录: got=%q err=%v want=%q", got, err, want)
	}
	// 不存在的文件 → 友好报错「文件不存在」
	if _, err := resolveInputFile(ctx, "file:///nope.html"); err == nil || !strings.Contains(err.Error(), "文件不存在") {
		t.Errorf("不存在文件应报『文件不存在』，实际 err=%v", err)
	}
	// 空 path → 报错
	if _, err := resolveInputFile(ctx, ""); err == nil {
		t.Error("空 path 应报错")
	}
	// 绝对路径原样解析（在工作目录内）
	abs := filepath.Join(dir, "ok.html")
	if got, err := resolveInputFile(ctx, abs); err != nil || got != want {
		t.Errorf("绝对路径应解析到工作目录内文件: got=%q err=%v want=%q", got, err, want)
	}
}
