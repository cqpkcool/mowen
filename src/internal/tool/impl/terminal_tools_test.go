package impl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestNormalizeMkdirSkipsAmpersandTokens 回归测试：模型输入 "mkdir src & tools & vendor"
// 时，"&" 应被识别为命令分隔符/后台运行符，而不是目录名。
func TestNormalizeMkdirSkipsAmpersandTokens(t *testing.T) {
	tmp := t.TempDir()
	ctx := services.Of(tmp)
	tool := &windowsRunTerminalCmdTool{}

	msg, handled := tool.normalizeMkdir("mkdir src & tools & vendor", ctx)
	if !handled {
		t.Fatalf("normalizeMkdir should handle simple mkdir command")
	}
	if msg == "" {
		t.Fatalf("normalizeMkdir should return non-empty message")
	}

	// 期望只创建 src、tools、vendor，绝不创建名为 "&" 的目录。
	for _, name := range []string{"src", "tools", "vendor"} {
		if _, err := os.Stat(filepath.Join(tmp, name)); err != nil {
			t.Fatalf("expected directory %q to be created: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(tmp, "&")); err == nil {
		t.Fatalf("directory named '&' should NOT be created")
	}
}

// TestNormalizeMkdirDoubleAmpersandRejected 验证含 "&&" 的复合命令仍交给 shell 处理，
// normalizeMkdir 不介入。
func TestNormalizeMkdirDoubleAmpersandRejected(t *testing.T) {
	tmp := t.TempDir()
	ctx := services.Of(tmp)
	tool := &windowsRunTerminalCmdTool{}

	_, handled := tool.normalizeMkdir("mkdir src && mkdir tools", ctx)
	if handled {
		t.Fatalf("compound command with && should not be handled by normalizeMkdir")
	}
}
