package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestDevEnvPathsAndResolve 锁定：DevEnvPaths 透出 6 个原始路径，ResolveDevEnvBinDirs
// 只把「存在的目录/可执行文件」解析为可注入 PATH 的 bin 目录（目录优先取其 bin 子目录）。
func TestDevEnvPathsAndResolve(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	c.UpdateConfig(jsonx.NewObject().
		Put("mavenPath", "M:/mvn").
		Put("goPath", "G:/go").
		Put("pythonPath", "P:/py").
		Put("javaPath", "J:/jdk").
		Put("nodePath", "N:/node").
		Put("envDesc", "Go=编译工具链；Windows=运行操作系统"))
	paths := c.DevEnvPaths()
	if paths["goPath"] != "G:/go" || paths["envDesc"] != "Go=编译工具链；Windows=运行操作系统" {
		t.Fatalf("DevEnvPaths 取值错误: %+v", paths)
	}

	root := t.TempDir()
	goBin := filepath.Join(root, "go", "bin")
	if err := os.MkdirAll(goBin, 0o755); err != nil {
		t.Fatal(err)
	}
	javaDir := filepath.Join(root, "jdk")
	if err := os.MkdirAll(javaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 可执行文件形态：go.exe 在 go/bin 下，则取其所处目录
	if err := os.WriteFile(filepath.Join(goBin, "go.exe"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	dirs := ResolveDevEnvBinDirs(map[string]string{
		"goPath":     filepath.Join(root, "go", "bin", "go.exe"),
		"javaPath":   javaDir,
		"mavenPath":  filepath.Join(root, "nope"),
		"pythonPath": "",
		"nodePath":   "",
	})
	want := []string{goBin, javaDir}
	if len(dirs) != len(want) {
		t.Fatalf("解析目录数=%d want=%d: %v", len(dirs), len(want), dirs)
	}
	for i := range want {
		if dirs[i] != want[i] {
			t.Fatalf("dirs[%d]=%s want=%s", i, dirs[i], want[i])
		}
	}
}
