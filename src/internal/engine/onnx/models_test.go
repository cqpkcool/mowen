//go:build cgo

package onnx

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFindModelsDirUpward 验证从任意子目录向上回溯可命中项目根下的 .mowen/models。
func TestFindModelsDirUpward(t *testing.T) {
	tmp := t.TempDir()
	// 构造 tmp/project/.mowen/models
	root := filepath.Join(tmp, "project")
	models := filepath.Join(root, ".mowen", "models")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}

	// 从项目根直接命中
	if got := findModelsDirUpward(root); got != models {
		t.Fatalf("expected %q, got %q", models, got)
	}

	// 从深层子目录向上回溯命中
	deep := filepath.Join(root, "src", "cmd", "server")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findModelsDirUpward(deep); got != models {
		t.Fatalf("from deep dir expected %q, got %q", models, got)
	}

	// 从无关目录向上回溯不应误命中
	other := filepath.Join(tmp, "other", "nested")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findModelsDirUpward(other); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}

// TestResolveModelsDirUpward 验证 resolveModelsDir 能容忍非标准启动路径。
func TestResolveModelsDirUpward(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "project")
	models := filepath.Join(root, ".mowen", "models")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}

	// 切换 cwd 到项目子目录，resolveModelsDir 应通过向上回溯找到模型目录。
	deep := filepath.Join(root, "src", "internal", "engine", "onnx")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	oldWd, _ := os.Getwd()
	if err := os.Chdir(deep); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)

	got, err := resolveModelsDir()
	if err != nil {
		t.Fatalf("resolveModelsDir failed: %v", err)
	}
	if got != models {
		t.Fatalf("expected %q, got %q", models, got)
	}
}
