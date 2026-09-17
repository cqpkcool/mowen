package impl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

func srExecute(t *testing.T, dir, fp, oldS, newS string, all bool) (string, error) {
	t.Helper()
	args := jsonx.NewObject().Put("file_path", fp).Put("old_string", oldS).Put("new_string", newS)
	if all {
		args.Put("replace_all", true)
	}
	return NewSearchReplaceTool().Execute(args, services.Of(dir))
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

func TestSR_Exact(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("line1\nline2\nline3\n"), 0o644)
	out, err := srExecute(t, dir, "a.txt", "line2", "LINE2", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "line1\nLINE2\nline3\n" {
		t.Fatalf("exact got %q out=%s", got, out)
	}
}

func TestSR_IndentationTolerance(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.py"), []byte("def foo():\n    return 1\n"), 0o644)
	// 模型给的 old_string 缩进不同（2 空格 vs 4 空格）
	out, err := srExecute(t, dir, "a.py", "def foo():\n  return 1\n", "def foo():\n  return 42\n", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.py"); got != "def foo():\n  return 42\n" {
		t.Fatalf("indent got %q out=%s", got, out)
	}
}

func TestSR_UnicodeConfusable(t *testing.T) {
	dir := t.TempDir()
	// 文件里是花体单引号，模型给直引号
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("say \u2018hello\u2019\n"), 0o644)
	out, err := srExecute(t, dir, "a.txt", "say 'hello'", "say 'hi'", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "say 'hi'\n" {
		t.Fatalf("unicode got %q out=%s", got, out)
	}
}

func TestSR_CRLFPreserved(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\r\nb\r\nc\r\n"), 0o644)
	_, err := srExecute(t, dir, "a.txt", "b", "B", false)
	if err != nil {
		t.Fatal(err)
	}
	got := readFile(t, dir, "a.txt")
	if got != "a\r\nB\r\nc\r\n" {
		t.Fatalf("crlf got %q", got)
	}
}

func TestSR_BOMPreserved(t *testing.T) {
	dir := t.TempDir()
	content := append([]byte{}, utf8BOM...)
	content = append(content, []byte("x\ny\n")...)
	os.WriteFile(filepath.Join(dir, "a.txt"), content, 0o644)
	_, err := srExecute(t, dir, "a.txt", "x", "X", false)
	if err != nil {
		t.Fatal(err)
	}
	got := readFile(t, dir, "a.txt")
	if !strings.HasPrefix(got, "\ufeffX\ny\n") {
		t.Fatalf("bom got %q", got)
	}
}

func TestSR_AlreadyApplied(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("already replaced text\n"), 0o644)
	out, err := srExecute(t, dir, "a.txt", "original", "already replaced text", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "已存在") {
		t.Fatalf("expected already-applied message, got %q", out)
	}
}

func TestSR_Ambiguous(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("dup\nmiddle\ndup\n"), 0o644)
	out, err := srExecute(t, dir, "a.txt", "dup", "DUP", false)
	if err == nil {
		t.Fatalf("ambiguous 应返回错误，got out=%q", out)
	}
	if !strings.Contains(err.Error(), "匹配到 2 处") {
		t.Fatalf("expected ambiguous message, got %q", err.Error())
	}
	// 不替换
	if got := readFile(t, dir, "a.txt"); got != "dup\nmiddle\ndup\n" {
		t.Fatalf("ambiguous should not modify, got %q", got)
	}
}

func TestSR_ReplaceAllFuzzy(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x foo y\nx foo y\n"), 0o644)
	out, err := srExecute(t, dir, "a.txt", "foo", "FOO", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "x FOO y\nx FOO y\n" {
		t.Fatalf("replace_all got %q out=%s", got, out)
	}
}

func TestSR_EscapeNormalization(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\nb\n"), 0o644)
	// old_string 以字面 \n（两字符）表达换行
	out, err := srExecute(t, dir, "a.txt", "a\\nb", "A\nB", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "A\nB\n" {
		t.Fatalf("escape got %q out=%s", got, out)
	}
}

func TestSR_NoMatchHint(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello world\n"), 0o644)
	out, err := srExecute(t, dir, "a.txt", "not present", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "未在") {
		t.Fatalf("expected no-match hint, got %q", out)
	}
}
