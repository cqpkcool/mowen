package services

// tool_context_test.go 的第二圈版本：模型 function calling 的读写合法域从「一枚工作目录」
// 扩成「工作目录 + 公共工作目录 <数据根>/work」（2026-10-27 用户裁定）。
//
// 这五格各自钉一条会真出事的形状：
//   1) 圈内合法 —— 少判一圈就是「模板库里的模板读不到」；
//   2) 圈外仍拒 —— 多放行一寸就是沙箱消失，这条是这次改动唯一动到的安全判据；
//   3) 相对路径的锚点不许被第二圈抢走 —— 抢了会把 a.txt 写到 work 下面去；
//   4) 没装第二圈时必须逐字退回旧行为 —— 装配不全的独立工具链靠这一条；
//   5) 危险根不许当圈 —— 圈是直接交给文件工具的前缀，绑成盘根等于把整块盘交出去。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// twoCircle 造一枚「工作目录 + work 圈」的上下文，两枚都真存在（写入类用例要建父目录）。
func twoCircle(t *testing.T) (ctx *ToolContext, wd, work string) {
	t.Helper()
	base := t.TempDir()
	wd = filepath.Join(base, "ws")
	work = filepath.Join(base, "work")
	for _, p := range []string{wd, filepath.Join(work, "uploads"), filepath.Join(work, "template")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}
	ctx = New(wd, "", "", nil, nil, nil)
	ctx.SetWorkRoot(work)
	return ctx, wd, work
}

// TestResolveAcceptsWorkRootCircle work 圈内的绝对路径必须放行，且逐字回原路径。
func TestResolveAcceptsWorkRootCircle(t *testing.T) {
	ctx, _, work := twoCircle(t)
	target := filepath.Join(work, "uploads", "up_1.pdf")
	got, err := ctx.Resolve(target)
	if err != nil {
		t.Fatalf("work 圈内的路径被拒了：%v", err)
	}
	if want := filepath.Clean(target); got != want {
		t.Errorf("Resolve=%q，想要=%q", got, want)
	}
	// 模板库那一棵也在同一圈里：面板列得出、节点读不到的那种分家，这次改动必须一次消掉。
	if _, err := ctx.Resolve(filepath.Join(work, "template", "内置", "swiss.html")); err != nil {
		t.Errorf("模板库路径被拒：%v", err)
	}
}

// TestResolveRejectsOutsideBothCircles 两圈之外一律拒绝，且消息必须带上分类器吃的那段字样。
//
// 字样不是文案装饰：tool/impl 的错误出口按 SandboxRejectPrefix 认出「这是沙箱拦的」，
// 换成给模型看的人话。改了措辞不改分类器，模型收到的就不再是「只能访问圈内」这条可执行的纠正。
func TestResolveRejectsOutsideBothCircles(t *testing.T) {
	ctx, _, _ := twoCircle(t)
	elsewhere := filepath.Join(t.TempDir(), "secret.txt")
	_, err := ctx.Resolve(elsewhere)
	if err == nil {
		t.Fatalf("两圈之外的路径未被拒绝：%s", elsewhere)
	}
	if !strings.Contains(err.Error(), SandboxRejectPrefix) {
		t.Errorf("拒绝消息没带分类器吃的字样，得到：%v", err)
	}
}

// TestResolveRelativeStillAnchorsAtWorkingDir 相对路径的锚点永远是工作目录，不是第二圈。
func TestResolveRelativeStillAnchorsAtWorkingDir(t *testing.T) {
	ctx, wd, work := twoCircle(t)
	got, err := ctx.Resolve("notes/a.txt")
	if err != nil {
		t.Fatalf("相对路径被拒：%v", err)
	}
	if want := filepath.Join(wd, "notes", "a.txt"); got != want {
		t.Errorf("相对路径锚点跑到了 %q，想要=%q（锚点被 work 圈抢走＝模型写丢文件）", got, want)
	}
	if strings.HasPrefix(got, work) {
		t.Errorf("相对路径落进了 work 圈：%q", got)
	}
}

// TestResolveWithoutWorkRootKeepsSingleCircle 没装第二圈时必须逐字退回「只有工作目录」的旧行为。
func TestResolveWithoutWorkRootKeepsSingleCircle(t *testing.T) {
	base := t.TempDir()
	wd := filepath.Join(base, "ws")
	work := filepath.Join(base, "work")
	for _, p := range []string{wd, work} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := New(wd, "", "", nil, nil, nil)
	if ctx.WorkRoot() != "" {
		t.Fatalf("新建上下文的第二圈默认应是空的，得到 %q", ctx.WorkRoot())
	}
	if _, err := ctx.Resolve(filepath.Join(work, "a.txt")); err == nil {
		t.Error("没装第二圈却放行了 work 下的路径——装配缺省应当等价于旧行为，而不是多开门")
	}
	// SetWorkRoot("") 必须真的把圈收回去（运行中刷新配置时用的就是这一支）。
	ctx.SetWorkRoot(work)
	if ctx.WorkRoot() != filepath.Clean(work) {
		t.Fatalf("装圈后 WorkRoot=%q，想要=%q", ctx.WorkRoot(), filepath.Clean(work))
	}
	ctx.SetWorkRoot("")
	if ctx.WorkRoot() != "" {
		t.Errorf("收圈失败：%q", ctx.WorkRoot())
	}
}

// TestSetWorkRootRejectsForbiddenRoot 危险数据根不给装圈。
//
// 这一格是这次改动里唯一「放大合法域」的入口，判据复用员工工作目录那一条
// （common.IsForbiddenWorkingDir）：Windows 上取 SystemRoot，其它平台取文件系统根。
func TestSetWorkRootRejectsForbiddenRoot(t *testing.T) {
	wd := t.TempDir()
	dangerous := []string{string(filepath.Separator)}
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		dangerous = append(dangerous, sysRoot) // 典型 C:\Windows
	}
	if vol := filepath.VolumeName(wd); vol != "" {
		dangerous = append(dangerous, vol+string(filepath.Separator)) // 盘符根 C:\
	}
	for _, root := range dangerous {
		ctx := New(wd, "", "", nil, nil, nil)
		ctx.SetWorkRoot(root)
		if ctx.WorkRoot() != "" {
			t.Fatalf("危险根被装成了沙箱圈：%q", ctx.WorkRoot())
		}
		// 探针必须带卷名：Windows 上 "\hosts" 会被 CleanUserPath 当成**相对**路径，
		// 拼回工作目录后本来就合法，那条「拒装后还放行」的检查会空转。
		abs, err := filepath.Abs(root)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ctx.Resolve(filepath.Join(abs, "hosts")); err == nil {
			t.Errorf("危险根 %s 被拒装后仍放行了它下面的路径", abs)
		}
	}
}

// TestResolveForWriteCreatesParentInsideCircle 「在圈内建文件」这条承诺得连建父目录一起成立，
// 否则模型拿到的是「路径合法但目录不存在」。
func TestResolveForWriteCreatesParentInsideCircle(t *testing.T) {
	ctx, _, work := twoCircle(t)
	target := filepath.Join(work, "template", "我的模板", "v1.html")
	got, err := ctx.ResolveForWrite(target)
	if err != nil {
		t.Fatalf("圈内写入路径被拒：%v", err)
	}
	if got != filepath.Clean(target) {
		t.Errorf("ResolveForWrite=%q，想要=%q", got, filepath.Clean(target))
	}
	if !dirExists(filepath.Join(work, "template", "我的模板")) {
		t.Error("父目录没被建出来")
	}
}

// dirExists 目录此刻在不在盘上（用例里只用来验「建出来了」）。
func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
