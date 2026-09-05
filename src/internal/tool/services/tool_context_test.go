package services

import (
	"os"
	"path/filepath"
	"testing"
)

// TestResolveWorkingDirSymlink 验证：当工作目录本身是软链时，New() 会 best-effort 解析到真实路径，
// 从而让 Resolve 内部的软链二次围栏（common.IsWithin）在「已解析空间」比较，工作区内合法文件不再被误拒。
//
// 注：部分 Windows 沙箱虽能创建目录软链，但 EvalSymlinks 不跟随（返回原路径），无法复现 macOS /tmp
// 这类真实软链场景。此类环境直接 Skip，避免在无效场景误判；测试在 macOS / Linux / 支持软链的 CI 上有效。
func TestResolveWorkingDirSymlink(t *testing.T) {
	cwd, _ := os.Getwd()
	base := filepath.Join(cwd, "_tc_symtest")
	_ = os.RemoveAll(base)
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatalf("mkdir base: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })

	// real/ 为真实目录，sym/ 指向它的软链（模拟 macOS /tmp→/private/tmp 或用户软链 workspace）。
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("mkdir real: %v", err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("writefile: %v", err)
	}
	symDir := filepath.Join(base, "sym")
	if err := os.Symlink(realDir, symDir); err != nil {
		t.Skipf("环境不支持符号链接创建，跳过: %v", err)
	}
	// 验证本环境能否真正跟随目录软链；不能则跳过（见上方注释）。
	if resolved, err := filepath.EvalSymlinks(symDir); err != nil || resolved == symDir {
		t.Skipf("环境无法跟随目录软链（EvalSymlinks=%q err=%v），跳过软链用例", resolved, err)
	}

	// 用软链路径构造 ToolContext —— 修复前 WorkingDir 保留未解析软链，
	// 会让 Resolve 把 a.txt 的真实路径误判为「工作目录之外」。
	ctx := New(symDir, "", "", nil, nil, nil)
	if got, want := ctx.WorkingDir(), realDir; got != want {
		t.Fatalf("resolveWorkingDir 未解析软链：got=%q want=%q", got, want)
	}

	// 给相对路径，应解析成功（修复前此处会被软链围栏误拒）。
	if got, err := ctx.Resolve("a.txt"); err != nil {
		t.Fatalf("软链工作目录内文件被误拒：%v", err)
	} else if want := filepath.Join(realDir, "a.txt"); got != want {
		t.Fatalf("Resolve 结果不符：got=%q want=%q", got, want)
	}

	// 越界路径（真实目录的兄弟）仍必须拒绝。
	if _, err := ctx.Resolve(filepath.Join(base, "evil.txt")); err == nil {
		t.Fatalf("越界路径未被拒绝")
	}
}

// TestResolveWorkingDirPlain 验证：普通（非软链）工作目录被 AbsClean 归一化，且越界路径仍被拒绝。
func TestResolveWorkingDirPlain(t *testing.T) {
	base := t.TempDir()
	wd := filepath.Join(base, "work")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	ctx := New(wd, "", "", nil, nil, nil)
	if got, want := ctx.WorkingDir(), wd; got != want {
		t.Fatalf("WorkingDir 未归一化：got=%q want=%q", got, want)
	}
	// 工作目录内合法文件应放行。
	if got, err := ctx.Resolve("x.txt"); err != nil {
		t.Fatalf("合法文件被拒：%v", err)
	} else if want := filepath.Join(wd, "x.txt"); got != want {
		t.Fatalf("Resolve 结果不符：got=%q want=%q", got, want)
	}
	// 越界文件必须拒绝。
	if _, err := ctx.Resolve(filepath.Join(base, "evil.txt")); err == nil {
		t.Fatalf("越界路径未被拒绝")
	}
}

// TestResolveWorkingDirMissing 验证：工作目录尚不存在时回退到 AbsClean，不 panic、不改变放行语义。
func TestResolveWorkingDirMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-yet")
	ctx := New(missing, "", "", nil, nil, nil)
	if ctx.WorkingDir() == "" {
		t.Fatalf("resolveWorkingDir 返回空")
	}
}
