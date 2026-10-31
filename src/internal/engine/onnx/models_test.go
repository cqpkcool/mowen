//go:build cgo

package onnx

import (
	"os"
	"path/filepath"
	"testing"
)

// TestIconModelPathIsPerFileNotPerDir 钉住图标那一路「按文件逐档找」这个形状的两个方向。
//
// 为什么两侧都要按：只钉「能找到」的话，把第二档（用户数据目录）删掉那一路会**返回空串**，
// 而所有依赖模型的判据遇到空串都走 skip —— 于是那条改动在测试里全绿，真机上却选桩。
// 这条判据不吃机器上有没有真模型：两档都用临时目录现造，所以它是可变异的。
func TestIconModelPathIsPerFileNotPerDir(t *testing.T) {
	userRoot := t.TempDir()
	// 让 userDataModelsDir 落到临时目录：Windows 读 APPDATA，XDG 那一档读 XDG_DATA_HOME。
	t.Setenv("APPDATA", userRoot)
	t.Setenv("XDG_DATA_HOME", userRoot)
	userDir := userDataModelsDir()
	if userDir == "" {
		t.Fatal("userDataModelsDir 在设了 APPDATA/XDG_DATA_HOME 后仍给空串——本条判据的前提没了")
	}

	// 第一档：一个存在、但**没有**那枚模型文件的模型目录（自包含目录只有 OCR 三件套的常见形状）。
	project := filepath.Join(t.TempDir(), ".mowen", "models")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NUPHUS_MODELS_DIR", project)

	// 只在用户数据目录放同名文件 ⇒ 必须找到它（这就是本机那枚的位置）。
	userModel := filepath.Join(userDir, iconModelFile)
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userModel, []byte("not-a-real-model"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := iconModelPath(); got != userModel {
		t.Fatalf("模型只在用户数据目录时找到 %q，期望 %q（少一档兜底=本机明明有模型却选桩）", got, userModel)
	}

	// 两处都有 ⇒ 必须选项目那一份（自包含部署优先于开发机残留）。
	projectModel := filepath.Join(project, iconModelFile)
	if err := os.WriteFile(projectModel, []byte("packaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := iconModelPath(); got != projectModel {
		t.Fatalf("两处都有同名文件时找到 %q，期望 %q（档序漂了：包内那份该赢）", got, projectModel)
	}
}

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
