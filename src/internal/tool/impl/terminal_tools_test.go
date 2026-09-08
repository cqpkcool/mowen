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

// TestNormalizeMkdirCompoundWithCurlRejected 回归测试（红线）：
// "mkdir -p vendor & curl -sL -o vendor/three.module.js URL" 这类复合命令中，
// "&" 后面是另一条真实命令，其 token（curl / -sL / -o / URL）绝不能被当成目录名创建，
// 必须整条交回 cmd.exe 原样执行（否则会建出 curl/ -o/ -sL/ 垃圾目录，且下载永不发生）。
func TestNormalizeMkdirCompoundWithCurlRejected(t *testing.T) {
	tmp := t.TempDir()
	ctx := services.Of(tmp)
	tool := &windowsRunTerminalCmdTool{}

	cmd := "mkdir -p vendor & curl -sL -o vendor/three.module.js https://example.com/three.module.js"
	_, handled := tool.normalizeMkdir(cmd, ctx)
	if handled {
		t.Fatalf("复合命令（含 curl/URL/开关）不应被 normalizeMkdir 接管")
	}
	for _, junk := range []string{"curl", "-o", "-sL", "vendor"} {
		if _, err := os.Stat(filepath.Join(tmp, junk)); err == nil {
			t.Fatalf("不应创建垃圾目录 %q", junk)
		}
	}
}

// TestNormalizeMkdirPathTokenRejected 含路径分隔符的 token 也不接管（交给 shell 保留原语义）。
func TestNormalizeMkdirPathTokenRejected(t *testing.T) {
	tmp := t.TempDir()
	ctx := services.Of(tmp)
	tool := &windowsRunTerminalCmdTool{}
	if _, handled := tool.normalizeMkdir("mkdir -p a/b/c", ctx); handled {
		t.Fatal("含路径分隔符的 mkdir 不应被接管")
	}
	if _, handled := tool.normalizeMkdir(`mkdir sub\dir`, ctx); handled {
		t.Fatal("含反斜杠的 mkdir 不应被接管")
	}
}

// TestIsPlainDirName isPlainDirName 的判定矩阵。
func TestIsPlainDirName(t *testing.T) {
	yes := []string{"src", "tools", "vendor", "my-dir", "dir_1", "中文目录", "a.b"}
	no := []string{"", "-p", "--parents", "/p", "a/b", `a\b`, "C:", "https://x.com/y.js", "a|b", "a>b", "*.go"}
	for _, s := range yes {
		if !isPlainDirName(s) {
			t.Fatalf("%q 应判定为纯目录名", s)
		}
	}
	for _, s := range no {
		if isPlainDirName(s) {
			t.Fatalf("%q 不应判定为纯目录名", s)
		}
	}
}
