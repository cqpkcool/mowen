package impl

import "testing"

// TestCompileGlobStar 回归：曾因「先 QuoteMeta 再替换 `\\*\\*`」导致含 `*` 的 glob 永不匹配，
// 例如 grep glob="*.go" 恒返回空。
func TestCompileGlobStar(t *testing.T) {
	cases := []struct{ glob, path string; want bool }{
		{"*.go", "main.go", true},
		{"*.go", "a/b/main.go", true},
		{"*.go", "main.txt", false},
		{"**/*.js", "src/a/b.js", true},
		{"src/**/*.ts", "src/deep/x.ts", true},
		{"*.{a,b}", "x.{a,b}", true},
	}
	for _, c := range cases {
		f := compileGlob(c.glob)
		if c.glob == "" {
			continue
		}
		if f == nil {
			t.Fatalf("glob %q 编译失败", c.glob)
		}
		if got := f(c.path); got != c.want {
			t.Errorf("glob=%q path=%q got=%v want=%v", c.glob, c.path, got, c.want)
		}
	}
}
