package impl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestDevEnvExtraEnvInjectsPATH 锁定：当全局配置填入开发者工具链路径时，
// devEnvExtraEnv 把对应 bin 目录前置到 PATH，并保留系统原 PATH（不丢失 SystemRoot 等变量）。
func TestDevEnvExtraEnvInjectsPATH(t *testing.T) {
	root := t.TempDir()
	goBin := filepath.Join(root, "go", "bin")
	if err := os.MkdirAll(goBin, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.NewAiManagementConfig(t.TempDir())
	cfg.UpdateConfig(jsonx.NewObject().Put("goPath", filepath.Join(root, "go")))
	ctx := tsvc.OfConfig(t.TempDir(), cfg)
	env := devEnvExtraEnv(ctx)
	if len(env) != 1 {
		t.Fatalf("期望 1 条 PATH 覆盖，实际 %d: %v", len(env), env)
	}
	if !strings.Contains(env[0], filepath.Join(root, "go", "bin")) {
		t.Fatalf("devEnvExtraEnv 未前置 go bin: %s", env[0])
	}
	if !strings.Contains(env[0], os.Getenv("PATH")) {
		t.Fatalf("devEnvExtraEnv 应保留原 PATH: %s", env[0])
	}
}

// TestDevEnvExtraEnvEmptyWhenNoConfig 锁定：无配置 / config 为 nil 时返回 nil（不改动子进程环境）。
func TestDevEnvExtraEnvEmptyWhenNoConfig(t *testing.T) {
	if env := devEnvExtraEnv(tsvc.Of(t.TempDir())); env != nil {
		t.Fatalf("无配置应返回 nil，实际 %v", env)
	}
}
