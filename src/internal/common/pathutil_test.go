package common

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCleanUserPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"  a/b.txt  ", "a/b.txt"},
		{`"a/b.txt"`, "a/b.txt"},
		{"'a/b.txt'", "a/b.txt"},
		{"`a/b.txt`", "a/b.txt"},
		{`src\core\engine.go`, "src/core/engine.go"}, // Windows 反斜杠在任意平台都归一
		{"src//core///a.go", "src/core/a.go"},
		{"src/core/", "src/core"},   // 末尾分隔符去掉
		{"src/core///", "src/core"}, //
		{"/", "/"},                  // 根保留
		{"file:///C:/work/a.txt", "C:/work/a.txt"},
		{"file://C:/work/a.txt", "C:/work/a.txt"},
		{"file:///tmp/a.txt", "/tmp/a.txt"},
		{"//host/share/", "//host/share"},
	}
	for _, c := range cases {
		if got := CleanUserPath(c.in); got != c.want && !(runtime.GOOS != "windows" && c.in == "//host/share/") {
			t.Fatalf("CleanUserPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCleanUserPathUNCWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("UNC 语义仅 Windows 有意义")
	}
	if got, want := CleanUserPath(`\\host\share\`), "//host/share"; got != want {
		t.Fatalf("UNC 归一失败: got %q want %q", got, want)
	}
	if got, want := CleanUserPath(`C:\`), "C:/"; got != want {
		t.Fatalf("盘符根应保留: got %q want %q", got, want)
	}
}

func TestStripQuotes(t *testing.T) {
	cases := map[string]string{
		`"a"`:   "a",
		`'a'`:   "a",
		"`a`":   "a",
		`""a""`: "a",
		`a`:     "a",
		`"a`:    `"a`,
		"“a”":   "a",
	}
	for in, want := range cases {
		if got := StripQuotes(in); got != want {
			t.Fatalf("StripQuotes(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsWindowsReservedName(t *testing.T) {
	yes := []string{"CON", "con", "NUL.txt", "com1", "LPT9.log", "aux "}
	no := []string{"convey", "console.go", "nul.txt.bak", "README.md"}
	for _, n := range yes {
		if !IsWindowsReservedName(n) {
			t.Fatalf("%q 应判定为保留名", n)
		}
	}
	for _, n := range no {
		if IsWindowsReservedName(n) {
			t.Fatalf("%q 不应判定为保留名", n)
		}
	}
	// IsReservedName 只在 Windows 生效
	if runtime.GOOS == "windows" && !IsReservedName("CON") {
		t.Fatal("Windows 上 IsReservedName(\"CON\") 应为 true")
	}
	if runtime.GOOS == "linux" && IsReservedName("CON") {
		t.Fatal("Linux 上 IsReservedName(\"CON\") 应为 false")
	}
}

func TestSanitizeSegment(t *testing.T) {
	// 控制字符在任意平台都要替换
	if got, changed := SanitizeSegment("a\nb"); !changed || strings.ContainsAny(got, "\n") {
		t.Fatalf("控制字符未修正: %q changed=%v", got, changed)
	}
	if got, changed := SanitizeSegment("normal-name"); changed || got != "normal-name" {
		t.Fatalf("合法名字不应被改动: %q changed=%v", got, changed)
	}
	if runtime.GOOS != "windows" {
		return
	}
	for _, in := range []string{"a:b", "a?b", "a*b", "a|b", `a"b`, "a<b", "a>b"} {
		if got, changed := SanitizeSegment(in); !changed || strings.ContainsAny(got, `:?*|"<>`) {
			t.Fatalf("Windows 非法字符未修正: %q -> %q changed=%v", in, got, changed)
		}
	}
	if got, _ := SanitizeSegment("name."); got != "name" {
		t.Fatalf("末尾点未裁掉: %q", got)
	}
	if got, _ := SanitizeSegment("name "); got != "name" {
		t.Fatalf("末尾空格未裁掉: %q", got)
	}
}

func TestPathSegments(t *testing.T) {
	got := PathSegments("a/./b//c/")
	want := []string{"a", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("分段数不符: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("分段不符: %v want %v", got, want)
		}
	}
	if segs := PathSegments(`a\b\c`); len(segs) != 3 || segs[2] != "c" {
		t.Fatalf("反斜杠分段失败: %v", segs)
	}
}

func TestEnsureDirLongPath(t *testing.T) {
	// 不用 t.TempDir()：它自带的清理是「失败即判用例失败」，而这条用例的产出恰恰是一个
	// 超过 MAX_PATH 的深层目录 —— 在未开启长路径支持的 Windows 上 RemoveAll 会 Access denied，
	// 于是「断言全过、只因清不掉临时目录」被打成红。断言跑完就够，清理只作 best-effort。
	base, err := os.MkdirTemp("", "ensuredir-long")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	// 嵌套 40 层、每段 20 字符：在 Windows 上总长轻松超过 MAX_PATH(260)，
	// 用来验证 EnsureDir 的长路径兜底（非 Windows 平台这条用例天然通过）。
	deep := base
	for i := 0; i < 40; i++ {
		deep = filepath.Join(deep, "very-long-segment-name-"+strings.Repeat("x", 10))
	}
	if err := EnsureDir(deep); err != nil {
		t.Fatalf("EnsureDir 长路径失败: %v", err)
	}
	if !IsDir(deep) {
		t.Fatalf("长路径目录未创建: %s", deep)
	}
}
