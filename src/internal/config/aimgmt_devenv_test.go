package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestVerifyDevEnvConfigurable 护栏：开发者环境（全局默认客户端工具链路径）必须
// ① 出现在前端 schema / values（UI 可编辑）② userFileKeys 登记（修改持久化到 config.properties）
// ③ 能经 UpdateConfig 回环生效并落盘。防止只加 fields 漏登记 userFileKeys 或漏写默认值。
func TestVerifyDevEnvConfigurable(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())

	wantProps := []string{
		"ai.dev.mavenPath", "ai.dev.goPath", "ai.dev.pythonPath",
		"ai.dev.javaPath", "ai.dev.nodePath", "ai.dev.envDesc",
	}
	wantNames := []string{
		"mavenPath", "goPath", "pythonPath",
		"javaPath", "nodePath", "envDesc",
	}

	// 1) 前端 schema / values 必须可见
	all := c.AllConfig()
	vals := all.Obj("values")
	schemaNames := map[string]bool{}
	for _, it := range all.Arr("schema").Objects() {
		schemaNames[it.Str("name")] = true
	}
	for _, n := range wantNames {
		if !schemaNames[n] {
			t.Fatalf("前端 schema 缺失字段 %s（fields 表漏登记）", n)
		}
		if !vals.Has(n) {
			t.Fatalf("前端 values 缺失字段 %s", n)
		}
	}

	// 2) userFileKeys 必须登记，否则修改不落盘
	for _, k := range wantProps {
		found := false
		for _, uk := range userFileKeys {
			if uk == k {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("userFileKeys 缺失 %s（修改不会被持久化）", k)
		}
	}

	// 3) 回环：UpdateConfig 写入后立即生效并落盘
	patch := jsonx.NewObject()
	patch.Put("mavenPath", "C:/tools/maven/bin")
	patch.Put("goPath", "C:/tools/go")
	patch.Put("pythonPath", "C:/tools/python/python.exe")
	patch.Put("javaPath", "C:/tools/jdk")
	patch.Put("nodePath", "C:/tools/node")
	patch.Put("envDesc", "Go=编译工具链；Windows=运行操作系统；agent 构建环境见本机工具链")
	c.UpdateConfig(patch)

	got := c.AllConfig().Obj("values")
	if got.Str("mavenPath") != "C:/tools/maven/bin" {
		t.Fatalf("mavenPath 回环失败，got %q", got.Str("mavenPath"))
	}
	if got.Str("envDesc") != "Go=编译工具链；Windows=运行操作系统；agent 构建环境见本机工具链" {
		t.Fatalf("envDesc 回环失败，got %q", got.Str("envDesc"))
	}

	// 落盘校验：从同一数据根重建实例，验证持久化生效
	reload := NewAiManagementConfig(c.RootDir())
	if reload.AllConfig().Obj("values").Str("goPath") != "C:/tools/go" {
		t.Fatalf("重启读回 goPath 失败，got %q", reload.AllConfig().Obj("values").Str("goPath"))
	}

	// 落盘原文断言：6 个键均写入 config.properties
	raw, err := os.ReadFile(filepath.Join(c.RootDir(), userFileName))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, k := range wantProps {
		if !strings.Contains(body, k+"=") {
			t.Fatalf("落盘缺失键 %s（修改不会被持久化）", k)
		}
	}
}
